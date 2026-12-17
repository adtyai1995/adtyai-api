package model

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"sort"
	"strings"
	"time"
)

// ApplyBillingSettlement is safe after process death or an ambiguous commit.
// Wallet, token, task marker, operation outcome and earning event commit once.
func ApplyBillingSettlement(key string) (*BillingOperation, bool, error) {
	return applyBillingSettlementOn(DB, key, true)
}

// ApplyBillingSettlementTx shares its caller's transaction. The caller must run
// RefreshBillingSettlement and flush its tier collector only after commit.
func ApplyBillingSettlementTx(tx *gorm.DB, key string) (*BillingOperation, bool, error) {
	return applyBillingSettlementOn(tx, key, false)
}

func applyBillingSettlementOn(db *gorm.DB, key string, postCommit bool) (*BillingOperation, bool, error) {
	var row BillingOperation
	applied := false
	var reviewHoldSiteID int
	var tierCollector *AdtyPostCommitTierRefreshCollector
	err := db.Transaction(func(tx *gorm.DB) error {
		tx, tierCollector = WithAdtyPostCommitTierRefresh(tx)
		tx, teamRefundSources := withAdtyTeamRefundSources(tx)
		decisionTask, _, lockErr := LockTaskBillingReviewTx(tx, TaskBillingTarget{OperationKey: key})
		if lockErr != nil {
			return lockErr
		}
		// R9-P1-01: Pre-lock the entire request billing family (request:*, direct:*,
		// violation:*, hold:*) in strict ascending operation_key order BEFORE acquiring
		// any single row lock, matching syncAdtyBillingHoldForOperationTx to prevent
		// AB-BA deadlocks across concurrent settlements and hold backfill sweeps.
		var peek struct {
			UserId int
		}
		if err := tx.Model(&BillingOperation{}).Select("user_id").Where("operation_key = ?", key).Limit(1).Scan(&peek).Error; err != nil {
			return err
		}
		if peek.UserId > 0 {
			if reqID := billingHoldRequestIDFromOperationKey(key); reqID != "" {
				rootKey := "request:" + reqID
				holdKey := "hold:" + reqID
				directPrefix := "direct:" + reqID + ":%"
				violationPrefix := "violation:" + reqID + ":%"
				var familyPreLock []BillingOperation
				if err := lockForUpdate(tx).
					Select("operation_key").
					Where("user_id = ? AND (operation_key IN ? OR operation_key LIKE ? OR operation_key LIKE ? OR earning_root_key IN ?)",
						peek.UserId, []string{rootKey, reqID, holdKey, key}, directPrefix, violationPrefix, []string{reqID, rootKey}).
					Order("operation_key ASC").
					Find(&familyPreLock).Error; err != nil {
					return err
				}
			}
		}
		if err := lockForUpdate(tx).Where("operation_key = ?", key).First(&row).Error; err != nil {
			return err
		}
		if row.State == BillingSettled || row.State == BillingRefunded || row.State == BillingCanceled {
			return nil
		}
		if decisionTask != nil && decisionTask.BillingResolution.Data != nil {
			return ErrBillingOperationConflict
		}
		if row.State != BillingSettlePending && row.State != BillingRefundPending {
			return ErrBillingOperationConflict
		}
		if err := freezeBillingPayerTx(tx, &row, false); err != nil {
			return err
		}
		base, tokenBase := row.ReservedQuota, row.TokenReservedQuota
		if row.Kind == "request" {
			// R4-020 / R5-009: Lock Realtime direct:* chunks in ascending operation_key order.
			// Fold only already-settled chunks; atomically cancel any uncollected BillingSettlePending
			// chunks so this root request settlement itself collects (or refunds without crediting)
			// that amount and records any shortfall directly on request:<reqID>.
			var directOps []BillingOperation
			if err := lockForUpdate(tx).
				Where("user_id = ? AND kind = ? AND earning_root_key = ? AND operation_key LIKE ? AND state IN ?",
					row.UserId, "direct", row.OperationKey, "direct:%", []string{BillingSettlePending, BillingSettled}).
				Order("operation_key ASC").
				Find(&directOps).Error; err != nil {
				return err
			}
			var directWalletSum, directTokenSum int64
			for i := range directOps {
				dop := &directOps[i]
				if dop.State == BillingSettled {
					directWalletSum += int64(dop.AppliedQuota)
					directTokenSum += int64(dop.TokenAppliedQuota)
					continue
				}
				if dop.PayerKind != BillingPayerTeam {
					if err := ReleaseAdtyFundAllocationsTx(tx, dop.UserId, dop.OperationKey); err != nil {
						return err
					}
				}
				dop.State = BillingCanceled
				if err := tx.Save(dop).Error; err != nil {
					return err
				}
			}
			if directWalletSum > int64(common.MaxWalletQuota) || directTokenSum > int64(common.MaxWalletQuota) {
				return ErrBillingOperationConflict
			}
			streamUpdated := false
			if int(directWalletSum) > row.StreamWalletQuota {
				row.StreamWalletQuota = int(directWalletSum)
				streamUpdated = true
			}
			if int(directTokenSum) > row.StreamTokenQuota {
				row.StreamTokenQuota = int(directTokenSum)
				streamUpdated = true
			}
			if base > common.MaxWalletQuota-row.StreamWalletQuota || tokenBase > common.MaxWalletQuota-row.StreamTokenQuota {
				return ErrBillingOperationConflict
			}
			// P0-03: Persist folded stream totals before AdtyTeamSettleHook runs so
			// ApplyAdtyTeamFundMovementTx observes StreamWalletQuota > 0 and restores
			// team direct-chunk fund lots on downward stream refunds.
			if streamUpdated {
				if err := tx.Model(&BillingOperation{}).
					Where("operation_key = ?", row.OperationKey).
					Updates(map[string]any{
						"stream_wallet_quota": row.StreamWalletQuota,
						"stream_token_quota":  row.StreamTokenQuota,
					}).Error; err != nil {
					return err
				}
			}
			base += row.StreamWalletQuota
			tokenBase += row.StreamTokenQuota
		}
		var task Task
		var mjTask Task
		var mj *Midjourney
		// Insert failures keep the reservation under its original request key.
		// A later manual refund must reverse usage that was actually booked.
		if row.Kind == "request" && row.BillingContext != "" && strings.HasPrefix(row.OperationKey, "mj:") {
			var saved midjourneyOrphan
			if err := common.UnmarshalJsonStr(row.BillingContext, &saved); err != nil {
				return err
			}
			mj = &Midjourney{BillingChannelId: saved.ChannelID}
		}
		if row.Kind == "task" || row.Kind == "request" && row.ReferenceId > 0 {
			if err := lockForUpdate(tx).First(&task, row.ReferenceId).Error; err != nil {
				return err
			}
			if task.UserId != row.UserId {
				return ErrBillingOperationConflict
			}
			if row.Kind == "task" {
				if task.BillingInitialPending {
					return ErrBillingOperationConflict
				}
				if row.State == BillingSettlePending {
					var refunds int64
					if err := tx.Model(&BillingOperation{}).Where("operation_key = ? AND state <> ?", fmt.Sprintf("task:%d:refund", task.ID), BillingCanceled).Count(&refunds).Error; err != nil {
						return err
					}
					if refunds > 0 {
						// A failure refund is final, including when an old success
						// adjustment was queued before it and resumes after restart.
						// The refund operation gives the reserved quota back, so this
						// operation consumed nothing: release its shares without
						// touching the batches.
						if err := ReleaseAdtyFundAllocationsTx(tx, row.UserId, row.OperationKey); err != nil {
							return err
						}
						row.State = BillingCanceled
						return tx.Save(&row).Error
					}
				}
				base, tokenBase = task.Quota, 0
				if row.TokenId > 0 {
					tokenBase = task.Quota
					if task.PrivateData.TokenConsumedQuota != nil {
						tokenBase = *task.PrivateData.TokenConsumedQuota
					}
				}
			}
		}
		if row.Kind == "mj_charge" || row.Kind == "mj_refund" {
			if err := lockForUpdate(tx).First(&mjTask, row.ReferenceId).Error; err != nil {
				return err
			}
			mj = mjTask.Midjourney()
			if mj.UserId != row.UserId {
				return ErrBillingOperationConflict
			}
			if row.Kind == "mj_charge" {
				base, tokenBase = row.ReservedQuota, row.TokenReservedQuota
			} else {
				base, tokenBase = 0, 0
			}
			if row.Kind == "mj_refund" {
				// R7-08: Refuse automatic mj_refund if the paired mj_charge entered
				// dead letter so we never fabricate a refund or split the ledger.
				var deadChargeCount int64
				if err := tx.Model(&BillingOperation{}).
					Where("kind = ? AND reference_id = ? AND state = ?", "mj_charge", row.ReferenceId, BillingDead).
					Count(&deadChargeCount).Error; err != nil {
					return err
				}
				if deadChargeCount > 0 {
					return ErrBillingOperationConflict
				}
			}
			if row.Kind == "mj_refund" {
				if mj.BillingChargePending {
					return ErrBillingOperationConflict
				}
				base = mj.Quota
				if row.TokenId > 0 {
					tokenBase = mj.Quota
					if mj.BillingTokenQuota > 0 {
						tokenBase = mj.BillingTokenQuota
					}
				}
			}
			if row.Kind == "mj_charge" && !mj.BillingChargePending {
				row.State = BillingCanceled
				return tx.Save(&row).Error
			}
		}
		// A refund returns the reservation only. Realtime segments already delivered
		// and charged by direct:* children stay billed (rules/02 §7: delivered usage
		// settles at its actual amount), so the refund target is the folded stream total.
		targetQuota, targetTokenCap := row.ActualQuota, row.ActualQuota
		if row.Kind == "request" && row.State == BillingRefundPending && row.StreamWalletQuota > 0 {
			targetQuota, targetTokenCap = row.StreamWalletQuota, row.StreamTokenQuota
		}
		delta := targetQuota - base
		// 团队 Key 的差额只记团队账（`ISS-R4-0017`）。判定必须发生在动 users.quota
		// 之前，付款身份只从原操作快照读取：先按个人钱包扣（退），再让钩子去动团队余额，等于同一笔差额记了两条
		// 账——补扣是扣错人，退还更是给成员凭空加钱。
		// Strict canonical lock order: AdtyTeam -> User -> Token -> AdtySiteWallet.
		// Lock payer and token BEFORE debiting so overage settlements (delta > 0)
		// are jointly capped by both account balance and a limited API Key's
		// remaining authorization (rules/02 §7).
		teamPaid := row.PayerKind == BillingPayerTeam
		var err error
		charged := 0
		balance := 0
		var user User
		if teamPaid {
			if row.PayerTeamId > 0 && (delta != 0 || mj != nil) {
				var preTeam AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", row.PayerTeamId).Limit(1).Find(&preTeam).Error; err != nil {
					return err
				}
			}
			// R5-007: When a team task or Midjourney operation updates users.used_quota below,
			// lock User right after AdtyTeam (before Token and AdtySiteWallet) to match
			// canonical lock order AdtyTeam -> User -> Token -> AdtySiteWallet.
			if (row.Kind == "task" && delta != 0) || mj != nil {
				var usedQuotaUser User
				if err := lockForUpdate(tx).Select("id").Where("id = ?", row.UserId).Limit(1).Find(&usedQuotaUser).Error; err != nil {
					return err
				}
			}
		} else {
			if err := lockForUpdate(tx).First(&user, row.UserId).Error; err != nil {
				return err
			}
			if delta > 0 && row.PayerKind != BillingPayerOwner {
				if expired, err := ExpireOverdueAdtyGiftBatchesForUserTx(tx, row.UserId, time.Now()); err != nil {
					return err
				} else if expired > 0 {
					if err := lockForUpdate(tx).First(&user, row.UserId).Error; err != nil {
						return err
					}
				}
			}
			balance, err = userWalletBalance(user.Quota, user.QuotaPending)
			if err != nil {
				return err
			}
			balance, err = ownerScopedWallet(tx, &row, balance)
			if err != nil {
				return err
			}
		}

		// Lock Token after AdtyTeam / User and BEFORE applying wallet/team debits
		// and before locking AdtySiteWallet (canonical order: AdtyTeam -> User -> Token -> AdtySiteWallet).
		var lockedTokens []Token
		debitCap := delta
		if row.TokenId > 0 {
			if err := lockForUpdate(tx).Where("id = ?", row.TokenId).Limit(1).Find(&lockedTokens).Error; err != nil {
				return err
			}
			if len(lockedTokens) > 0 {
				if lockedTokens[0].UserId != row.UserId {
					return ErrBillingOperationConflict
				}
				if delta > 0 && (!row.TokenUnlimited || !lockedTokens[0].UnlimitedQuota) {
					tokRemain, _, tokErr := tokenQuotaBalance(&lockedTokens[0])
					if tokErr != nil {
						return tokErr
					}
					if tokRemain < 0 {
						tokRemain = 0
					}
					debitCap = min(delta, tokRemain)
				}
			} else if delta > 0 && !row.TokenUnlimited {
				// Limited API Key deleted in-flight carries 0 remaining authorization for overage debits.
				debitCap = 0
			}
		}

		if teamPaid {
			// 与 AdtyTeamReserveHook 对称的结算钩子：delta>0 从团队共享余额补扣，
			// delta<0 退回团队，并入 adty_balance_ledgers（owner_type='team'）。团队付不起的差额记 Shortfall，
			// 绝不回落成员个人钱包。
			if AdtyTeamSettleHook != nil {
				if debitCap != 0 {
					handled, applied, hookErr := AdtyTeamSettleHook(tx, row.PayerTeamId, row.UserId, debitCap, row.OperationKey)
					if hookErr != nil {
						return hookErr
					}
					if !handled {
						// 已冻结团队付款而钩子未处理：宁可让恢复任务
						// 重试，也不能挑一个钱包去扣。
						return ErrBillingOperationConflict
					}
					charged = applied
				}
				if err := tx.Model(&AdtyFundAllocation{}).Where("owner_type = ? AND owner_id = ? AND operation_id = ? AND reserved = ?", AdtyBalanceOwnerTeam, row.PayerTeamId, row.OperationKey, true).Update("reserved", false).Error; err != nil {
					return err
				}
			} else if delta != 0 {
				// 团队 Key 却没有结算钩子（构建缺了 service 的注册）：不能退回个人钱包。
				return ErrBillingOperationConflict
			}
		} else {
			charged = debitCap
			if delta > 0 {
				charged = max(0, min(balance, debitCap))
			}
			if err := applyUserQuotaDeltaTx(tx, &user, -charged, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
				return err
			}
		}
		// A.12.1/A.12.2.6：预扣阶段登记的分摊在这里转成实扣，同时把批次 remaining
		// 扣掉。两者同一事务，失败一起回滚，不会出现「余额变了批次没变」。
		// applied 是这次业务最终真正消耗的额度：预扣 base + 补扣 charged。
		//
		// 团队 Key 由团队共享余额付款，成员的个人本金批次不参与——不跳过的话，
		// 团队消费会吃掉员工自己的本金，那是「扣错人」而不是「多扣」。
		// settled 是「这笔 operation 自己消耗了多少」，也是批次账本要同步的额度：
		//
		//   - request / mj / direct：预扣 base 已经在 PreConsume 阶段从余额扣掉、
		//     但批次还没动过，所以这次要扣的是 base+charged；对应地，「这笔业务
		//     动手之前」的余额是 balance+base。
		//   - task：adjust / refund operation 的 base 就是 task.Quota，也就是
		//     **提交时那个 request operation 已经结算过的额度**——批次在那里
		//     已经扣过 base 了。再按 base+charged 扣一遍，同一笔本金会被扣第二次，
		//     而且多扣的那块会因为 balanceBefore 里也含着 base 而被补建成一条凭空
		//     出现的 legacy 批次，正好把本该记下来的漂移抹平。所以这里只结差额：
		//     往上调 = charged，往下调 = 0（批次账本没有「回补」原语，宁可让
		//     差额留在对账里可见，也不去扣一笔根本没发生的消耗）。
		//
		//   同一笔 operation 只会结算一次，这个额度同时也是站点运营钱包
		//   （AdtyAfterPrincipalSpentTx）能扣的上限：站点侧不能比用户真实消耗
		//   多付钱。
		row.TokenAppliedQuota = 0
		tokenDelta := 0
		if row.TokenId > 0 && len(lockedTokens) > 0 {
			// Deleted tokens cannot be used again. They must not prevent a wallet
			// refund; an error writing an existing token still rolls everything back.
			targetTokenQuota := tokenBase
			if delta > 0 {
				targetTokenQuota = tokenBase + charged
			} else if delta < 0 {
				targetTokenQuota = min(targetTokenCap, tokenBase)
			}
			if tokenBase != targetTokenQuota {
				if err := applyTokenQuotaDeltaTx(tx, &lockedTokens[0], tokenBase-targetTokenQuota, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
					return err
				}
			}
			row.TokenAppliedQuota = targetTokenQuota
			tokenDelta = tokenBase - targetTokenQuota
		}
		// R4-005 / R6-008: Pre-lock all involved site earnings wallets in ascending
		// site_id order BEFORE fund-batch settlement/reversal (which may lock margin
		// and operating wallets), preserving User -> Token -> earnings(ASC) -> margin(ASC) -> operating(ASC).
		hasSiteWalletTable, err := AdtyTableExists(tx, &AdtySiteWallet{})
		if err != nil {
			return err
		}
		if hasSiteWalletTable {
			earningsSiteSet := make(map[int]struct{})
			marginSiteSet := make(map[int]struct{})
			// R-49: Earnings spread now settles hourly rather than per request, so normal
			// principal requests do not contend on adty_accounts (domain='site_owner', kind='earnings'). Only pre-lock
			// earnings wallets when the user has subsite bonus batches (gift_spend lock order)
			// or an active unposted site-invite funding hold that finalizeAdtySiteInviteFundingTx
			// will release after adty_site_customers is locked.
			if !teamPaid && row.PayerKind != BillingPayerOwner {
				hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
				if err != nil {
					return err
				}
				hasOrderTable, err := AdtyTableExists(tx, &PaymentOrder{})
				if err != nil {
					return err
				}
				if hasFundBatchTable && hasOrderTable {
					var bonusSiteIDs []int
					if err := tx.Table("payment_orders").
						Distinct("payment_orders.site_id").
						Joins("JOIN adty_fund_batches ON adty_fund_batches.source = payment_orders.trade_no").
						Where("adty_fund_batches.user_id = ? AND adty_fund_batches.kind = ? AND payment_orders.site_id > 0", row.UserId, "bonus").
						Pluck("payment_orders.site_id", &bonusSiteIDs).Error; err != nil {
						return err
					}
					for _, sid := range bonusSiteIDs {
						if sid > 0 {
							earningsSiteSet[sid] = struct{}{}
						}
					}
				}
			}
			if row.SiteId > 0 && AdtyFinalizeSiteInviteFundingTx != nil && (row.SiteInviteFunding.Data != nil || row.Kind == "task" || row.Kind == "mj_refund") {
				inviteSiteID := row.SiteId
				inviteSnap := row.SiteInviteFunding.Data
				if (row.Kind == "task" || row.Kind == "mj_refund") && row.EarningRootKey != "" {
					var rootOp BillingOperation
					if err := tx.Select("site_id", "site_invite_funding").
						Where("operation_key = ? AND user_id = ?", row.EarningRootKey, row.UserId).
						Limit(1).Find(&rootOp).Error; err != nil {
						return err
					}
					if rootOp.SiteId > 0 {
						inviteSiteID = rootOp.SiteId
					}
					inviteSnap = rootOp.SiteInviteFunding.Data
				}
				if inviteSiteID > 0 && inviteSnap != nil && inviteSnap.Reason == "" && !inviteSnap.Posted &&
					(inviteSnap.EarningsUSD.IsPositive() || inviteSnap.MarginUSD.IsPositive()) {
					earningsSiteSet[inviteSiteID] = struct{}{}
					// Pre-lock margin across all involved sites (bonus origins + invite site) in
					// ascending site_id order so later gift_spend / finalizeAdtySiteInviteFundingTx
					// cannot invert margin locks or lock wallets after adty_site_customers.
					for sid := range earningsSiteSet {
						marginSiteSet[sid] = struct{}{}
					}
				}
			}
			if len(earningsSiteSet) > 0 {
				siteIDs := make([]int, 0, len(earningsSiteSet))
				for sid := range earningsSiteSet {
					siteIDs = append(siteIDs, sid)
				}
				sort.Ints(siteIDs)
				var prelockedEarnings []AdtySiteWallet
				if err := lockForUpdate(tx).
					Where("site_id IN ? AND kind = ?", siteIDs, AdtySiteWalletEarnings).
					Order("site_id ASC").
					Find(&prelockedEarnings).Error; err != nil {
					return err
				}
			}
			if len(marginSiteSet) > 0 {
				marginSiteIDs := make([]int, 0, len(marginSiteSet))
				for sid := range marginSiteSet {
					marginSiteIDs = append(marginSiteIDs, sid)
				}
				sort.Ints(marginSiteIDs)
				var prelockedMargin []AdtySiteWallet
				if err := lockForUpdate(tx).
					Where("site_id IN ? AND kind = ?", marginSiteIDs, AdtySiteWalletMargin).
					Order("site_id ASC").
					Find(&prelockedMargin).Error; err != nil {
					return err
				}
			}
		}
		settledQuota, settledBalanceBefore := int64(base+charged), int64(balance+base)
		var reversedShares []AdtyReversedFundShare
		var skippedExpiredRefundQuota int64
		if !teamPaid && row.Kind == "request" && row.StreamWalletQuota > 0 {
			// Stream child operations (direct:*) already consumed their fund batches and
			// debited operating principal; only settle the incremental delta above StreamWalletQuota.
			settledQuota = max(0, int64(row.ReservedQuota+charged))
			settledBalanceBefore = int64(balance + row.ReservedQuota)
			if returned := -(row.ReservedQuota + charged); returned > 0 {
				if row.PayerKind == BillingPayerOwner {
					shares, skipped, err := reverseOwnerPrincipalTx(tx, &row, int64(returned))
					if err != nil {
						return err
					}
					reversedShares = append(reversedShares, shares...)
					skippedExpiredRefundQuota += skipped
				} else {
					shares, skipped, err := reversePersonalStreamAllocationsTx(tx, &row, int64(returned))
					if err != nil {
						return err
					}
					reversedShares = append(reversedShares, shares...)
					skippedExpiredRefundQuota += skipped
				}
			}
		}
		if row.Kind == "task" {
			// balance 是本次补/退之前读到的余额：task 的 base 不是本笔预扣，
			// 「这笔业务动手之前」的余额就是 balance 本身。
			settledQuota, settledBalanceBefore = max(0, int64(charged)), int64(balance)
		}
		var backedByBatches int64
		if !teamPaid {
			if row.PayerKind == BillingPayerOwner && (row.Kind == "task" || row.Kind == "mj_refund") && charged < 0 {
				shares, skipped, err := reverseOwnerPrincipalTx(tx, &row, int64(-charged))
				if err != nil {
					return err
				}
				reversedShares = append(reversedShares, shares...)
				skippedExpiredRefundQuota += skipped
			} else if (row.Kind == "task" || row.Kind == "mj_refund") && charged < 0 {
				shares, skipped, err := reversePersonalStreamAllocationsTx(tx, &row, int64(-charged))
				if err != nil {
					return err
				}
				reversedShares = append(reversedShares, shares...)
				skippedExpiredRefundQuota += skipped
			} else {
				// 传的是「这次业务消耗之前」的钱包余额，不是此刻的余额：
				// 预扣的 base 已经在 PreConsume 阶段扣掉了，若把此刻余额（可能已是 0）
				// 传给「无批次时补建 legacy 批次」的分支，补出来的批次不够扣本次消耗，
				// 结算会整笔失败——老用户（升级前就有额度、从来没批次）就再也结不了账。
				scoped, err := withOwnerFundScope(tx, &row)
				if err != nil {
					return err
				}
				if settledQuota > 0 {
					// Ensure every non-team debit (including task upward adjust, ReservedQuota==0,
					// and unreserved mj_charge) creates AdtyFundAllocation rows under its own
					// operation_key so operating-principal site attribution and refunds stay exact (R3-005).
					if err := allocateAdtyFundAllocationsTx(scoped, row.UserId, row.OperationKey, settledQuota, settledBalanceBefore, row.Kind == "direct"); err != nil {
						return err
					}
				}
				backed, err := SettleAdtyFundAllocationsTx(scoped, row.UserId, row.OperationKey, settledQuota, settledBalanceBefore)
				if err != nil {
					return err
				}
				backedByBatches = backed
			}
			// If expired time-limited gift shares were skipped during reversal (S03-P1-02),
			// deduct that non-resurrectable portion back out of the wallet so users.quota
			// stays strictly conserved with fund batches.
			if skippedExpiredRefundQuota > 0 && row.PayerKind != BillingPayerOwner {
				var latestUser User
				if err := lockForUpdate(tx).First(&latestUser, row.UserId).Error; err != nil {
					return err
				}
				curBal, err := userWalletBalance(latestUser.Quota, latestUser.QuotaPending)
				if err != nil {
					return err
				}
				reclaim := min(int(skippedExpiredRefundQuota), max(0, curBal))
				if reclaim > 0 {
					if err := applyUserQuotaDeltaTx(tx, &latestUser, -reclaim, common.BatchUpdateEnabled && common.RedisEnabled); err != nil {
						return err
					}
				}
			}
			// Re-sweep overdue expiring gift lots in the same transaction so
			// post-midnight task/stream/request refunds cannot resurrect expired
			// trial credits back into spendable balance (R12-027).
			if row.PayerKind != BillingPayerOwner {
				if _, err := ExpireOverdueAdtyGiftBatchesForUserTx(tx, row.UserId, time.Now()); err != nil {
					return err
				}
			}
		}
		// 差额落库，不能只写日志：日志不可聚合，事后无法回答「这个用户漂了多少、
		// 从哪一笔开始漂」。团队 Key 由团队余额付款，个人批次不参与，gap 记 0。
		row.FundBatchGap = 0
		if !teamPaid {
			row.FundBatchGap = settledQuota - backedByBatches
		}
		row.ReservedQuota, row.TokenReservedQuota = base, tokenBase
		row.Shortfall, row.AppliedQuota = delta-charged, base+charged
		// 团队付款没有动个人钱包，流水里的钱包差额必须是 0；否则对账会把这笔差额
		// 当成成员钱包的变动，和团队流水重复计一次。
		walletDelta := -charged
		if teamPaid {
			walletDelta = 0
		}
		if err := recordBillingMovementTx(tx, &row, "apply", walletDelta, tokenDelta); err != nil {
			return err
		}
		if row.Kind == "task" || row.Kind == "request" && row.ReferenceId > 0 {
			if row.BillingContext != "" && mj == nil {
				var bc TaskBillingContext
				if err := common.UnmarshalJsonStr(row.BillingContext, &bc); err != nil {
					return err
				}
				task.PrivateData.BillingContext = &bc
			}
			task.PrivateData.TokenConsumedQuota = &row.TokenAppliedQuota
			// R4-019 / R5-02: Keep billing_pending=true only for non-terminal ambiguous
			// submissions awaiting manual review; terminal settled tasks must clear
			// billing_pending so RecoverBillingOperations never loops on LIMIT 100.
			keepPendingReview := strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" &&
				task.Status != TaskStatusSuccess &&
				task.Status != TaskStatusFailure
			if err := tx.Model(&task).Updates(map[string]any{"quota": row.AppliedQuota, "private_data": task.PrivateData, "billing_pending": keepPendingReview, "billing_initial_pending": false}).Error; err != nil {
				return err
			}
		}
		if row.Kind == "task" && delta != 0 {
			if err := tx.Model(&User{}).Where("id = ?", row.UserId).UpdateColumn("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
				return err
			}
			if task.ChannelId > 0 {
				if err := tx.Model(&Channel{}).Where("id = ?", task.ChannelId).UpdateColumn("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
					return err
				}
			}
		}
		if row.Kind == "mj_charge" || row.Kind == "mj_refund" {
			if mjTask.PrivateData.MidjourneyBilling == nil {
				mjTask.PrivateData.MidjourneyBilling = &MidjourneyBillingPrivateData{}
			}
			mjTask.PrivateData.TokenId = row.TokenId
			mjTask.PrivateData.MidjourneyBilling.TokenId = row.TokenId
			mjTask.PrivateData.MidjourneyBilling.BillingTokenQuota = row.TokenAppliedQuota
			// Recovery can settle the initial debit after delivery has already
			// failed. Preserve the refund obligation until its own commit.
			needsRefund := row.Kind == "mj_charge" && mj.Status == TaskStatusFailure && (row.AppliedQuota > 0 || row.TokenAppliedQuota > 0)
			if err := tx.Model(&mjTask).Updates(map[string]any{
				"quota": row.AppliedQuota, "private_data": mjTask.PrivateData,
				"billing_initial_pending": false, "billing_pending": needsRefund,
			}).Error; err != nil {
				return err
			}
		}
		if mj != nil {
			// The worker which commits the charge also owns usage accounting.
			// An HTTP caller may have disappeared before recovery runs.
			usage := row.AppliedQuota
			fields := map[string]any{}
			if row.Kind == "mj_refund" {
				usage = -base
			} else if row.State == BillingSettlePending {
				fields["request_count"] = gorm.Expr("request_count + 1")
			}
			if usage != 0 {
				fields["used_quota"] = gorm.Expr("used_quota + ?", usage)
			}
			if len(fields) > 0 {
				if err := tx.Model(&User{}).Where("id = ?", row.UserId).UpdateColumns(fields).Error; err != nil {
					return err
				}
			}
			if channelID := mj.GetBillingChannelId(); usage != 0 && channelID > 0 {
				if err := tx.Model(&Channel{}).Where("id = ?", channelID).UpdateColumn("used_quota", gorm.Expr("used_quota + ?", usage)).Error; err != nil {
					return err
				}
			}
		}
		stampConsumedAmountOnSnapshot(&row)
		earningQuota := charged
		if row.Kind == "request" || row.Kind == "mj_charge" {
			// A refund keeps the delivered stream total in AppliedQuota, so it books no
			// earning change here and earnings of delivered direct:* chunks stay.
			earningQuota = row.AppliedQuota - row.StreamWalletQuota
		}
		if !strings.HasPrefix(row.OperationKey, "violation:") && row.PayerKind != BillingPayerOwner && row.SiteId > 0 && BillingEarningFactorsUsable(row.SiteMarkup, row.SiteCostFactor) && earningQuota != 0 {
			if err := freezeBillingSiteOwnerTx(tx, &row, false); err != nil {
				return err
			}
			if err := freezeBillingEarningRiskTx(tx, &row); err != nil {
				return err
			}
			bizLoc, err := AdtyBusinessLocationStrict(tx)
			if err != nil {
				return err
			}
			var partnerExcludedQuota int64
			if teamPaid {
				reversedShares = *teamRefundSources
			}
			if len(reversedShares) > 0 {
				partnerExcludedQuota, err = adtyPartnerExcludedQuotaForReversalsTx(tx, reversedShares, earningQuota, teamPaid)
			} else {
				partnerExcludedQuota, err = adtyPartnerExcludedQuotaTx(tx, row.UserId, row.OperationKey, earningQuota, teamPaid)
			}
			if err != nil {
				return err
			}
			event := AdtySiteEarningEvent{OperationKey: row.OperationKey, SiteId: row.SiteId, SiteOwnerUserId: row.SiteOwnerUserId, UserId: row.UserId,
				Quota: earningQuota, PartnerExcludedQuota: partnerExcludedQuota, Markup: row.SiteMarkup, CostFactor: row.SiteCostFactor, Day: time.Now().In(bizLoc).Format("2006-01-02"),
				RootOperationKey: row.EarningRootKey, RiskFlag: row.EarningRiskFlag, ReviewStatus: row.EarningReviewStatus}
			if err := setAdtyPartnerRefundSourcesTx(tx, &event, reversedShares, teamPaid); err != nil {
				return err
			}
			var customers []AdtySiteCustomer
			if err := lockForUpdate(tx).Where("user_id = ?", row.UserId).Limit(1).Find(&customers).Error; err != nil {
				return err
			}
			if len(customers) > 0 && customers[0].SiteId == row.SiteId {
				event.RiskReleased = customers[0].EarningRiskReleased
			}
			if err := applyBillingEarningReviewTx(tx, &row, &event); err != nil {
				return err
			}
			if event.ReviewStatus == AdtyEarningNeedsReview {
				reviewHoldSiteID = row.SiteId
			}
			if err := tx.Create(&event).Error; err != nil {
				return err
			}
		}
		refunding := row.State == BillingRefundPending
		row.State = BillingSettled
		if refunding {
			row.State = BillingRefunded
		}
		if AdtyFinalizeSiteInviteFundingTx != nil && (row.SiteInviteFunding.Data != nil || row.Kind == "task" || row.Kind == "mj_refund") {
			if err := AdtyFinalizeSiteInviteFundingTx(tx, &row); err != nil {
				return err
			}
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		if row.Shortfall > 0 || row.Kind == "request" {
			if err := SyncAdtyBillingHoldForOperationTx(tx, &row); err != nil {
				return err
			}
		}
		applied = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if !postCommit {
		return &row, applied, nil
	}
	if reviewHoldSiteID > 0 {
		markAdtyEarningReviewHold(reviewHoldSiteID)
	}
	FlushAdtyPostCommitTierRefresh(tierCollector)
	refreshBillingProjections(&row)
	return &row, applied, nil
}

func RefreshBillingSettlement(row *BillingOperation) {
	if row == nil {
		return
	}
	if row.SiteId > 0 && row.EarningReviewStatus == AdtyEarningNeedsReview {
		markAdtyEarningReviewHold(row.SiteId)
	}
	refreshBillingProjections(row)
}
