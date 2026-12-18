package service

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 主节点按业务日结算已确认的站长收益；待核查的正收益保留至复核。

// adtySettleCutoffDay returns the current day (confirmed site earnings settle immediately without freeze_days delay).
func adtySettleCutoffDay(now time.Time) string {
	return now.Format("2006-01-02")
}

// adtyEarningDayOf 去掉槽位后缀（"2026-10-31+1" → "2026-10-31"）。
func adtyEarningDayOf(day string) string {
	base, _, _ := strings.Cut(day, "+")
	return base
}

// RunAdtySiteSettlementOnce 结算到期的站长收益，返回结算了几个站。
func RunAdtySiteSettlementOnce(now time.Time) (int, error) {
	var first error
	hourlySettled := 0
	if summary, err := RunAdtyHourlySettlement(now); err != nil {
		common.SysError(common.LogText("hourly settlement in site settlement fallback failed: %s", err.Error()))
		first = err
	} else if summary != nil {
		hourlySettled = summary.SitesSettled
	}
	loc, _, err := loadAdtyBusinessLocation()
	if err != nil {
		return hourlySettled, err
	}
	cutoff := adtySettleCutoffDay(now.In(loc))
	var siteIds []int
	if err := model.DB.Model(&model.AdtySiteEarningDaily{}).Distinct("site_id").
		Where("status IN ? AND kind NOT IN ?",
			[]string{model.AdtySiteEarningPending, model.AdtySiteEarningAvailable},
			[]string{model.AdtySiteEarningTrial, model.AdtySiteEarningSkipped}).
		Pluck("site_id", &siteIds).Error; err != nil {
		return hourlySettled, err
	}
	// 钩子失败可能一行都没写上。这种站也要进对账，否则漏记的正收益不会被拦住。
	var failedSites []int
	if err := model.DB.Model(&model.AdtySite{}).Where("earning_hook_failures > 0").Pluck("id", &failedSites).Error; err != nil {
		return hourlySettled, err
	}
	var pendingCoverageSites []int
	hasCommTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		return hourlySettled, err
	}
	if hasCommTable {
		if err := model.DB.Model(&model.ReferralCommission{}).Distinct("site_id").
			Where("program_kind = ? AND site_id > 0 AND status = ?", model.ReferralProgramSiteInvite, model.AdtySiteCommissionPendingCoverage).
			Pluck("site_id", &pendingCoverageSites).Error; err != nil {
			return hourlySettled, err
		}
	}
	var pendingGiftSites []int
	hasGiftTable, err := model.AdtyTableExists(model.DB, &model.AdtyGiftFulfillment{})
	if err != nil {
		return hourlySettled, err
	}
	if hasGiftTable {
		if err := model.DB.Model(&model.AdtyGiftFulfillment{}).Distinct("site_id").
			Where("site_id > 0 AND status = ?", model.AdtyGiftFulfillmentPending).
			Pluck("site_id", &pendingGiftSites).Error; err != nil {
			return hourlySettled, err
		}
	}
	pendingGiftSet := make(map[int]struct{}, len(pendingGiftSites))
	for _, siteId := range pendingGiftSites {
		pendingGiftSet[siteId] = struct{}{}
	}
	pendingCoverageSet := make(map[int]struct{}, len(pendingCoverageSites))
	for _, siteId := range pendingCoverageSites {
		pendingCoverageSet[siteId] = struct{}{}
	}
	seen := make(map[int]struct{}, len(siteIds))
	for _, siteId := range siteIds {
		seen[siteId] = struct{}{}
	}
	for _, siteId := range failedSites {
		if _, ok := seen[siteId]; !ok {
			seen[siteId] = struct{}{}
			siteIds = append(siteIds, siteId)
		}
	}
	for _, siteId := range pendingCoverageSites {
		if _, ok := seen[siteId]; !ok {
			seen[siteId] = struct{}{}
			siteIds = append(siteIds, siteId)
		}
	}
	for _, siteId := range pendingGiftSites {
		if _, ok := seen[siteId]; !ok {
			seen[siteId] = struct{}{}
			siteIds = append(siteIds, siteId)
		}
	}
	settled := hourlySettled
	for _, siteId := range siteIds {
		ok, err := settleAdtySite(siteId, cutoff, now.Unix())
		if err != nil {
			common.SysError(common.LogText("settle site earnings failed site=%d: %s", siteId, err.Error()))
			if first == nil {
				first = err
			}
			continue
		}
		_, hasPendingCoverage := pendingCoverageSet[siteId]
		_, hasPendingGift := pendingGiftSet[siteId]
		if ok || hasPendingCoverage || hasPendingGift {
			if ok {
				settled++
			}
			if _, err := ResumePendingAdtyGiftFulfillments(siteId); err != nil {
				common.SysError(common.LogText("resume site gift fulfillments failed site=%d: %s", siteId, err.Error()))
			}
			if err := ResumeAdtySiteInviteCoverage(siteId, now); err != nil {
				common.SysError(common.LogText("resume site invite coverage failed site=%d: %s", siteId, err.Error()))
			}
		}
	}
	return settled, first
}

// settlePendingAdtySiteEarningDailies settles any legacy/converted pending rows in
// adty_site_earning_dailies (kind usage/refund) for siteID (or all sites when siteID == 0),
// ensuring converted-skipped or fallback daily rows are never stranded or block archived margin refunds.
// Callers must already hold acquireAdtyHourlySettlementLock().
func settlePendingAdtySiteEarningDailies(siteID int, now time.Time) error {
	if model.DB == nil {
		return nil
	}
	hasDaily, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningDaily{})
	if err != nil || !hasDaily {
		return err
	}
	loc, _, err := loadAdtyBusinessLocation()
	if err != nil {
		return err
	}
	cutoff := adtySettleCutoffDay(now.In(loc))
	query := model.DB.Model(&model.AdtySiteEarningDaily{}).Distinct("site_id").
		Where("status IN ? AND kind IN ?",
			[]string{model.AdtySiteEarningPending, model.AdtySiteEarningAvailable},
			[]string{model.AdtySiteEarningUsage, model.AdtySiteEarningRefund})
	if siteID > 0 {
		query = query.Where("site_id = ?", siteID)
	}
	var siteIDs []int
	if err := query.Order("site_id ASC").Pluck("site_id", &siteIDs).Error; err != nil {
		return err
	}
	var firstErr error
	nowUnix := now.Unix()
	for _, sid := range siteIDs {
		if _, sErr := settleAdtySiteLocked(sid, cutoff, nowUnix); sErr != nil {
			common.SysError(common.LogText("settle pending daily earnings failed site=%d: %s", sid, sErr.Error()))
			firstErr = mergeHourlySettleErr(firstErr, sErr)
		}
	}
	return firstErr
}

// settleAdtySite 结算一个站：先在锁外完成对账预检（避免持有 adty_sites 行锁期间扫描日志/事件），
// 再锁站点和收益账户，汇总到期的行。
func settleAdtySite(siteId int, cutoff string, now int64) (bool, error) {
	return settleAdtySiteWithLock(siteId, cutoff, now, false)
}

func settleAdtySiteLocked(siteId int, cutoff string, now int64) (bool, error) {
	return settleAdtySiteWithLock(siteId, cutoff, now, true)
}

func settleAdtySiteWithLock(siteId int, cutoff string, now int64, holdingSettlementLock bool) (bool, error) {
	// Unlocked pre-check: reconcile usage earnings without holding FOR UPDATE lock on adty_sites.
	var preSite model.AdtySite
	if err := model.DB.Select("id", "status", "settle_hold_reason", "settle_holds").Where("id = ?", siteId).First(&preSite).Error; err != nil {
		return false, err
	}
	var preUnresolved int64
	if err := model.DB.Model(&model.AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", siteId, model.AdtyEarningNeedsReview).Count(&preUnresolved).Error; err != nil {
		return false, err
	}
	reconcileMismatch := false
	{
		var recErr error
		if model.DB.Dialector != nil && model.DB.Dialector.Name() == "postgres" {
			recErr = model.DB.Transaction(func(snapTx *gorm.DB) error {
				var err error
				reconcileMismatch, _, err = adtyUsageReconcileMismatch(snapTx, preSite.Id, cutoff)
				return err
			}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		} else {
			reconcileMismatch, _, recErr = adtyUsageReconcileMismatch(model.DB, preSite.Id, cutoff)
		}
		if recErr != nil {
			return false, recErr
		}
	}

	settled := false
	clearedReviewHold := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			return err
		}
		var unresolved int64
		if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", siteId, model.AdtyEarningNeedsReview).Count(&unresolved).Error; err != nil {
			return err
		}
		if unresolved == 0 {
			_, hadReviewHold := site.AdtySettlementHolds()[model.AdtyHoldEarningReview]
			if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldEarningReview, ""); err != nil {
				return err
			}
			clearedReviewHold = hadReviewHold && !site.HasAdtySettlementHold()
		} else if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldEarningReview, model.AdtyEarningReviewHoldReason); err != nil {
			return err
		}
		holdPositive := site.Status == model.AdtySiteStatusPending || site.HasAdtySettlementHold() || unresolved > 0
		if reconcileMismatch {
			// Re-verify under the AdtySite FOR UPDATE lock so a concurrent hourly
			// settlement commit during the unlocked pre-check never causes a false hold.
			confirmedMismatch, confirmedReason, confErr := adtyUsageReconcileMismatch(tx, site.Id, cutoff)
			if confErr != nil {
				return confErr
			}
			if confirmedMismatch {
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldUsageMismatch, confirmedReason); err != nil {
					return err
				}
				holdPositive = true
			}
		}
		// R9-P2-03: Ensure the site owner's ReferralAffiliate row exists BEFORE locking
		// AdtySiteWallet / AdtySiteEarningDaily to preserve Canonical Lock Order #8.
		if site.OwnerUserId > 0 {
			if err := ensureAdtyOwnerAffiliateTx(tx, site.OwnerUserId); err != nil {
				return err
			}
		}
		// R7-004 / R9-P2-03: Pre-lock earnings (and margin for closed sites so residual
		// negative settlement can settle against unoccupied margin) BEFORE AdtySiteEarningDaily.
		walletKinds := []string{model.AdtySiteWalletEarnings}
		if site.Status == model.AdtySiteStatusClosed {
			walletKinds = append(walletKinds, model.AdtySiteWalletMargin)
		}
		if err := preLockAdtySiteWalletsTx(tx, siteId, walletKinds...); err != nil {
			return err
		}
		var rows []model.AdtySiteEarningDaily
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND status = ? AND kind NOT IN ?",
			siteId, model.AdtySiteEarningPending, []string{model.AdtySiteEarningTrial, model.AdtySiteEarningSkipped}).
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		eligible := make([]model.AdtySiteEarningDaily, 0, len(rows))
		for _, row := range rows {
			negative := row.Earning.IsNegative()
			// 待审或对账暂停时只结负收益，正收益留着等恢复。
			if holdPositive && !negative {
				continue
			}
			eligible = append(eligible, row)
		}
		groups, err := adtySiteEarningsByOwnerTx(tx, site.Id, eligible)
		if err != nil {
			return err
		}
		for _, group := range groups {
			walletTotal := decimal.Zero
			ids := make([]int64, 0, len(group.Rows))
			for _, row := range group.Rows {
				// Gift funding is already held as a wallet freeze. Settling the
				// bonus reporting rows must not spend the same money again,
				// and must not reduce the parallel commission book either.
				// Skipped rows are finance-excluded and must never credit the earnings wallet.
				if row.Kind != model.AdtySiteEarningBonus && row.Kind != model.AdtySiteEarningBonusReversal && row.Kind != model.AdtySiteEarningSkipped {
					walletTotal = walletTotal.Add(row.Earning)
				}
				ids = append(ids, row.Id)
			}
			if !walletTotal.IsZero() {
				ownerAcctID := group.OwnerID
				if ownerAcctID <= 0 {
					ownerAcctID = site.OwnerUserId
				}
				if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
					SiteID:    site.Id,
					AccountID: ownerAcctID,
				}); err != nil {
					return err
				}
				// **只记站点收益钱包一处**（`ISS-R4-0111`）。
				//
				// 这个钱包本身就能提现（`POST /api/adty/site/withdrawals`）。修前还在
				// 下面把同一个 walletTotal 记进 referral 佣金账户，于是站长有了两个都能
				// 提现的余额，各提一次就是双份现金。`docs/adty/features.md:216` 原文：
				// 「站长收益提现不走这套 `referral_*` 账户」。
				//
				// **不加「站长一律拒绝 referral 提现」那道拦截**：`SiteOwnerSince` 记的是
				// **开站时间**，不是**这笔钱的来源**。开站前挣的邀请佣金是合法保留的
				// （features.md 同段），按开站时间一律拦截会把合法佣金静默锁死——比双提
				// 更糟。防复发靠 `TestSiteEarningSettlementDoesNotCreditReferralAccountPG`。
				//
				// A later callback/review may produce another batch on the same
				// cutoff. Its rows, rather than its date or amount, identify it.
				slices.Sort(ids)
				batchKey := fmt.Sprintf("site-earnings:%d:%d:%x", site.Id, group.OwnerID, sha256.Sum256([]byte(fmt.Sprint(ids))))
				ownerKey := fmt.Sprintf("site:%d", site.Id)
				if walletTotal.IsPositive() {
					effective, offsetApplied, offErr := applySiteOwnerCrossBucketOffsetTx(tx, site.Id, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, walletTotal)
					if offErr != nil {
						return offErr
					}
					if effective.IsPositive() {
						if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, effective, AdtySiteWalletChange{
							Type: "site_earning_settlement", RefType: "site_earning", RefID: cutoff,
							Reason: fmt.Sprintf("site earnings up to %s", cutoff), AccountID: ownerAcctID, IdempotencyKey: batchKey, AllowOverdraft: false,
						}); err != nil {
							return err
						}
					}
					if site.Status == model.AdtySiteStatusClosed && (offsetApplied.IsPositive() || effective.IsPositive()) {
						if recErr := reconcileClosedSiteNegativeAnomalyTx(tx, &site, fmt.Sprintf("legacy-positive-%d-%x", site.Id, sha256.Sum256([]byte(batchKey)))); recErr != nil {
							return recErr
						}
					}
				} else {
					deficit := walletTotal.Neg().Round(8)
					var earnWallet model.AdtySiteWallet
					if err := model.AdtyLockForUpdate(tx).
						Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
						First(&earnWallet).Error; err != nil {
						return err
					}
					avail := earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
					if avail.IsNegative() {
						avail = decimal.Zero
					}
					deduct := decimal.Min(avail, deficit).Round(8)
					if deduct.IsPositive() {
						if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, deduct.Neg(), AdtySiteWalletChange{
							Type: "site_earning_settlement", RefType: "site_earning", RefID: cutoff,
							Reason: fmt.Sprintf("site earnings up to %s", cutoff), AccountID: ownerAcctID, IdempotencyKey: batchKey, AllowOverdraft: false,
						}); err != nil {
							return err
						}
					}
					carry := deficit.Sub(deduct).Round(8)
					if carry.IsPositive() {
						if err := addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSiteEarning, ownerKey, carry); err != nil {
							return err
						}
						if site.Status == model.AdtySiteStatusClosed {
							if err := settleAdtySiteCloseResidualNegativeTx(tx, &site, fmt.Sprintf("legacy-settle:%d:%x", site.Id, sha256.Sum256([]byte(batchKey)))); err != nil {
								return err
							}
						}
					}
				}
			}
			if err := tx.Model(&model.AdtySiteEarningDaily{}).Where("id IN ?", ids).Updates(map[string]any{
				"status": model.AdtySiteEarningAvailable, "settled_at": now,
			}).Error; err != nil {
				return err
			}
			settled = true
		}
		return nil
	})
	if err == nil && clearedReviewHold {
		var recErr error
		if holdingSettlementLock {
			_, recErr = reconcileDeferredPartnerHoursForReferrerLocked(siteId, now)
		} else {
			_, recErr = reconcileDeferredPartnerHoursForReferrer(siteId, now)
		}
		if recErr != nil {
			common.SysError(common.LogText("daily site settlement deferred partner reconciliation failed site=%d: %s", siteId, recErr.Error()))
		}
	}
	return settled, err
}

type adtySiteOwnerEarnings struct {
	OwnerID int
	Rows    []model.AdtySiteEarningDaily
}

// Group before taking account locks; every settlement/close uses ascending owner
// order even when the same former owners have earnings in several sites.
func adtySiteEarningsByOwnerTx(tx *gorm.DB, siteID int, rows []model.AdtySiteEarningDaily) ([]adtySiteOwnerEarnings, error) {
	byOwner := map[int][]model.AdtySiteEarningDaily{}
	legacyOwner := 0
	for _, row := range rows {
		ownerID := row.SiteOwnerUserId
		if ownerID == 0 {
			if legacyOwner == 0 {
				var err error
				legacyOwner, err = model.ResolveAdtySiteFinancialOwnerTx(tx, siteID, 0)
				if err != nil {
					return nil, err
				}
			}
			ownerID = legacyOwner
		}
		byOwner[ownerID] = append(byOwner[ownerID], row)
	}
	ownerIDs := make([]int, 0, len(byOwner))
	for id := range byOwner {
		ownerIDs = append(ownerIDs, id)
	}
	slices.Sort(ownerIDs)
	groups := make([]adtySiteOwnerEarnings, 0, len(ownerIDs))
	for _, id := range ownerIDs {
		groups = append(groups, adtySiteOwnerEarnings{OwnerID: id, Rows: byOwner[id]})
	}
	return groups, nil
}

// adtyUsageReconcileMismatch reconciles due usage earnings using an incremental
// window anchored at the earliest pending / unverified day (rather than scanning
// full history on every tick), batch-loads billing_operations, and only scans
// legacy non-durable logs when pending legacy non-+op daily rows exist (S05-P1-08).
func adtyUsageReconcileMismatch(tx *gorm.DB, siteId int, cutoff string) (bool, string, error) {
	return adtyUsageReconcileMismatchScope(tx, siteId, cutoff, false)
}

// adtyUsageReconcileMismatchScope is adtyUsageReconcileMismatch with an explicit scope. The daily
// check keeps the cheap seven-day lookback; fullHistory re-verifies every recorded durable day and
// is used when a usage_reconcile_mismatch hold is being lifted, because the difference that raised
// the hold may be older than the window.
func adtyUsageReconcileMismatchScope(tx *gorm.DB, siteId int, cutoff string, fullHistory bool) (bool, string, error) {
	nextDay, err := adtyEarningDayEndExclusive(cutoff)
	if err != nil {
		return false, "", err
	}
	const reconcileBatchSize = 500
	earningKinds := []string{model.AdtySiteEarningUsage, model.AdtySiteEarningRefund, model.AdtySiteEarningSkipped}
	activeStatuses := []string{model.AdtySiteEarningPending, model.AdtySiteEarningAvailable}

	// Determine incremental start day for durable (+op) reconciliation.
	var opRange struct {
		MinPendingDay string
		MinDay        string
		MaxDay        string
	}
	if err := tx.Model(&model.AdtySiteEarningDaily{}).
		Select("COALESCE(MIN(CASE WHEN status = ? THEN day END), '') AS min_pending_day, COALESCE(MIN(day), '') AS min_day, COALESCE(MAX(day), '') AS max_day", model.AdtySiteEarningPending).
		Where("site_id = ? AND day LIKE ? AND day < ? AND kind IN ? AND status IN ?", siteId, "%+op%", nextDay, earningKinds, activeStatuses).
		Scan(&opRange).Error; err != nil {
		return false, "", err
	}
	windowStart := normalizeAdtyEarningDay(opRange.MinPendingDay)
	if fullHistory {
		windowStart = normalizeAdtyEarningDay(opRange.MinDay)
	} else if windowStart == "" && strings.TrimSpace(opRange.MaxDay) != "" {
		// No pending +op rows remain; keep a bounded 7-day incremental lookback
		// from cutoff (or last settlement sheet watermark) instead of full history.
		if t, err := time.Parse("2006-01-02", cutoff); err == nil {
			windowStart = t.AddDate(0, 0, -7).Format("2006-01-02")
		} else {
			windowStart = cutoff
		}
	}

	if windowStart != "" {
		expected := decimal.Zero
		hasEvents := false
		lastOpKey := ""
		for {
			var events []model.AdtySiteEarningEvent
			if err := tx.Where("site_id = ? AND projected = ? AND day >= ? AND day <= ? AND operation_key > ?", siteId, true, windowStart, cutoff, lastOpKey).
				Order("operation_key ASC").
				Limit(reconcileBatchSize).
				Find(&events).Error; err != nil {
				return false, "", err
			}
			if len(events) == 0 {
				break
			}
			hasEvents = true
			lastOpKey = events[len(events)-1].OperationKey
			opsByKey, err := adtyBatchLoadBillingOpsTx(tx, events)
			if err != nil {
				return false, "", err
			}
			for i := range events {
				if events[i].ReviewStatus == model.AdtyEarningNeedsReview {
					continue
				}
				var opPtr *model.BillingOperation
				if op, found := opsByKey[events[i].OperationKey]; found {
					opCopy := op
					opPtr = &opCopy
				}
				_, _, earning, err := adtyDurableEarningSplitWithOp(&events[i], opPtr)
				if err != nil {
					return false, "", err
				}
				expected = expected.Add(earning)
			}
			if len(events) < reconcileBatchSize {
				break
			}
		}
		if hasEvents {
			var recorded struct{ Total decimal.Decimal }
			if err := tx.Model(&model.AdtySiteEarningDaily{}).Select("COALESCE(SUM(earning),0) AS total").
				Where("site_id = ? AND day LIKE ? AND day >= ? AND day < ? AND kind IN ? AND status IN ?",
					siteId, "%+op%", windowStart, nextDay, earningKinds, activeStatuses).
				Scan(&recorded).Error; err != nil {
				return false, "", err
			}
			if !expected.Round(8).Equal(recorded.Total.Round(8)) {
				return true, fmt.Sprintf("usage earnings %s do not match durable events %s (through %s, difference %s USD)", recorded.Total.StringFixed(8), expected.StringFixed(8), cutoff, expected.Sub(recorded.Total).Abs().StringFixed(8)), nil
			}
		}
	}

	if model.LOG_DB == nil {
		return false, "", nil
	}
	// S05-P1-08: Only scan legacy non-durable logs when this site actually has pending
	// legacy (non-+op) daily rows, and bound the log scan strictly to [minLegacyDay, cutoff].
	var legacyRange struct {
		MinDay string
	}
	if err := tx.Model(&model.AdtySiteEarningDaily{}).
		Select("COALESCE(MIN(day), '') AS min_day").
		Where("site_id = ? AND kind IN ? AND status = ? AND day < ? AND day NOT LIKE '%+op%'",
			siteId, earningKinds, model.AdtySiteEarningPending, nextDay).
		Scan(&legacyRange).Error; err != nil {
		return false, "", err
	}
	legacyStartDay := normalizeAdtyEarningDay(legacyRange.MinDay)
	if legacyStartDay == "" {
		return false, "", nil
	}
	loc, _, err := loadAdtyBusinessLocationTx(tx)
	if err != nil {
		return false, "", err
	}
	start, err := time.ParseInLocation("2006-01-02", legacyStartDay, loc)
	if err != nil {
		return false, "", err
	}
	end, err := time.ParseInLocation("2006-01-02", cutoff, loc)
	if err != nil {
		return false, "", err
	}
	end = end.AddDate(0, 0, 1)
	logDB := model.LOG_DB
	if logDB == model.DB {
		logDB = tx
	} else if model.DB != nil {
		if logSQL, err1 := logDB.DB(); err1 == nil && logSQL != nil {
			if mainSQL, err2 := model.DB.DB(); err2 == nil && logSQL == mainSQL {
				logDB = tx
			}
		}
	}
	logTotal := decimal.Zero
	hadLogs := false
	lastLogID := 0
	for {
		var logs []model.Log
		if err := logDB.Select("id", "type", "quota", "other").
			Where("id > ? AND type IN ? AND created_at >= ? AND created_at < ? AND other LIKE ? AND other NOT LIKE ?",
				lastLogID, []int{model.LogTypeConsume, model.LogTypeRefund}, start.Unix(), end.Unix(), `%"site_id"%`, `%"billing_operation_key"%`).
			Order("id ASC").
			Limit(reconcileBatchSize).
			Find(&logs).Error; err != nil {
			return false, "", err
		}
		if len(logs) == 0 {
			break
		}
		lastLogID = logs[len(logs)-1].Id
		for _, row := range logs {
			earning, ok := adtyLogUsageEarning(row, siteId)
			if !ok {
				continue
			}
			hadLogs = true
			logTotal = logTotal.Add(earning)
		}
		if len(logs) < reconcileBatchSize {
			break
		}
	}
	if !hadLogs {
		return false, "", nil
	}
	var recorded struct{ Total decimal.Decimal }
	if err := tx.Model(&model.AdtySiteEarningDaily{}).Select("COALESCE(SUM(earning),0) AS total").
		Where("site_id = ? AND kind IN ? AND status IN ? AND day >= ? AND day < ? AND day NOT LIKE '%+op%'",
			siteId, earningKinds, activeStatuses, legacyStartDay, nextDay).
		Scan(&recorded).Error; err != nil {
		return false, "", err
	}
	logTotal = logTotal.Round(8)
	rowTotal := recorded.Total.Round(8)
	if logTotal.Equal(rowTotal) {
		return false, "", nil
	}
	return true, fmt.Sprintf("usage earnings %s do not match consume logs %s", rowTotal.StringFixed(8), logTotal.StringFixed(8)), nil
}

func adtyLogUsageEarning(row model.Log, siteId int) (decimal.Decimal, bool) {
	parsed, err := common.DecodeJsonObjectUseNumber(row.Other)
	if err != nil {
		return decimal.Zero, false
	}
	info, _ := parsed["admin_info"].(map[string]any)
	if info["billing_operation_key"] != nil {
		return decimal.Zero, false
	}
	if adtyAnyInt(info["site_id"]) != siteId {
		return decimal.Zero, false
	}
	kDec, kOK := adtyAnyDecimal(info["site_markup"])
	dDec, dOK := adtyAnyDecimal(info["site_cost_factor"])
	if !kOK || !dOK || !kDec.IsPositive() || !dDec.IsPositive() {
		return decimal.Zero, false
	}
	charged := int64(row.Quota) - int64(adtyAnyInt(info["shortfall_quota"]))
	if charged <= 0 {
		return decimal.Zero, true
	}
	_, _, earning := AdtySiteEarningSplit(charged, kDec, dDec)
	if row.Type == model.LogTypeRefund {
		earning = earning.Neg()
	}
	return earning, true
}

func adtyAnyDecimal(value any) (decimal.Decimal, bool) {
	switch typed := value.(type) {
	case common.Number:
		d, err := decimal.NewFromString(strings.TrimSpace(typed.String()))
		return d, err == nil
	case string:
		d, err := decimal.NewFromString(strings.TrimSpace(typed))
		return d, err == nil
	case int:
		return decimal.NewFromInt(int64(typed)), true
	case int64:
		return decimal.NewFromInt(typed), true
	case float64:
		d, err := decimal.NewFromString(strconv.FormatFloat(typed, 'f', -1, 64))
		return d, err == nil
	default:
		return decimal.Zero, false
	}
}

func adtyAnyInt(value any) int {
	switch typed := value.(type) {
	case common.Number:
		if n, err := typed.Int64(); err == nil {
			return int(n)
		}
		if f, err := typed.Float64(); err == nil {
			return int(f)
		}
		return 0
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	case string:
		n, _ := strconv.Atoi(typed)
		return n
	default:
		return 0
	}
}

// ResumeAdtySiteSettlement 清掉对账暂停并立刻再结一次。数字还是对不上会重新暂停。
func ResumeAdtySiteSettlement(siteId, operatorId int, now time.Time) (*model.AdtySite, error) {
	site, _, err := ResumeAdtySiteSettlementWithAudit(siteId, operatorId, now)
	return site, err
}

func ResumeAdtySiteSettlementWithAudit(siteId, operatorId int, now time.Time) (*model.AdtySite, string, error) {
	return ResumeAdtySiteSettlementWithAuditForActor(siteId, operatorId, 0, false, now)
}

type AdtySettlementHoldRelease struct {
	HoldCode string `json:"hold_code"`
	Reason   string `json:"reason"`
}

func ResumeAdtySiteSettlementWithAuditForActor(siteId, operatorId, actorRole int, denyAdminTarget bool, now time.Time, selection ...AdtySettlementHoldRelease) (*model.AdtySite, string, error) {
	if actorRole > 0 && actorRole != common.RoleRootUser {
		return nil, "", model.ErrUserQuotaPermission
	}
	loc, _, err := loadAdtyBusinessLocation()
	if err != nil {
		return nil, "", err
	}
	cutoff := adtySettleCutoffDay(now.In(loc))
	var site model.AdtySite
	var auditEvent *model.AuditLog
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			return err
		}
		if err := checkAdtySiteTargetActorTx(tx, &site, operatorId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if site.Status == model.AdtySiteStatusDeleting {
			return ErrAdtySiteStatus
		}
		if !site.HasAdtySettlementHold() {
			return common.NewMessage("This site is not on settlement hold")
		}
		chosen := AdtySettlementHoldRelease{HoldCode: model.AdtySettlementHoldCode(site.SettleHoldReason)}
		if len(selection) > 0 {
			chosen = selection[0]
		}
		chosen.HoldCode, chosen.Reason = strings.TrimSpace(chosen.HoldCode), strings.TrimSpace(chosen.Reason)
		holds := site.AdtySettlementHolds()
		if _, ok := holds[chosen.HoldCode]; !ok {
			return common.NewMessage("Invalid parameters")
		}
		if len(selection) > 0 && chosen.HoldCode == model.AdtyHoldEarningReview {
			return ErrAdtySiteSettlementHeld
		}
		if chosen.HoldCode == model.AdtyHoldLegacyManual && len(selection) > 0 && chosen.Reason == "" {
			return common.NewMessage("A reason is required")
		}
		before := site.AdtySettlementHolds()
		// Never allow manually clearing an earning_needs_review hold while unresolved
		// needs_review earning events remain; those must be adjudicated via the earning review flow.
		if hasEarn, eErr := model.AdtyTableExists(tx, &model.AdtySiteEarningEvent{}); eErr != nil {
			return eErr
		} else if hasEarn {
			var pendingReviews int64
			if err := tx.Model(&model.AdtySiteEarningEvent{}).
				Where("site_id = ? AND review_status = ?", site.Id, model.AdtyEarningNeedsReview).
				Count(&pendingReviews).Error; err != nil {
				return err
			}
			if pendingReviews > 0 {
				if chosen.HoldCode == model.AdtyHoldEarningReview || len(selection) == 0 {
					return ErrAdtySiteSettlementHeld
				}
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldEarningReview, model.AdtyEarningReviewHoldReason); err != nil {
					return err
				}
			}
		}
		// Always require open/reviewing operating_shortfall anomaly dispositions to be
		// reconciled and resolved before resuming settlement, even if settle_hold_reason
		// previously held a different string (R5-P1-08 / R6-P1-02).
		if hasAnom, aErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{}); aErr != nil {
			return aErr
		} else if hasAnom {
			var openShortfalls int64
			if err := tx.Model(&model.AdtyAnomalyDisposition{}).
				Where("site_id = ? AND kind = ? AND status IN ?", site.Id, AdtyAnomalyOperatingShortfall, []string{"open", "reviewing"}).
				Count(&openShortfalls).Error; err != nil {
				return err
			}
			if openShortfalls > 0 {
				if chosen.HoldCode == model.AdtyHoldOperatingShortfall || len(selection) == 0 {
					return ErrAdtySiteShortfallUnresolved
				}
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldOperatingShortfall, AdtyAnomalyOperatingShortfall); err != nil {
					return err
				}
			}
		}
		// Keep the hold visible to hourly payouts until reconciliation succeeds. A site that is
		// on a usage_reconcile_mismatch hold is re-verified over every recorded day, not only the
		// seven-day window: the difference that raised the hold may be older than that.
		_, heldForUsage := holds[model.AdtyHoldUsageMismatch]
		_, reason, err := adtyUsageReconcileMismatchScope(tx, site.Id, cutoff, heldForUsage)
		if err != nil {
			return err
		}
		if chosen.HoldCode == model.AdtyHoldUsageMismatch {
			if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldUsageMismatch, reason); err != nil {
				return err
			}
		} else {
			if err := model.SetAdtySettlementHoldTx(tx, &site, chosen.HoldCode, ""); err != nil {
				return err
			}
			if reason != "" {
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldUsageMismatch, reason); err != nil {
					return err
				}
			}
		}
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, site.Id, "settlement_resume", operatorId,
			map[string]any{"settle_holds": before}, map[string]any{"settle_holds": site.AdtySettlementHolds(), "hold_code": chosen.HoldCode}, chosen.Reason)
		return auditErr
	})
	if err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if site.HasAdtySettlementHold() {
		return &site, eventID, nil
	}
	if _, err := settleAdtySite(siteId, cutoff, now.Unix()); err != nil {
		return nil, eventID, err
	}
	if _, err := RunAdtyHourlySettlement(now); err != nil {
		common.SysError(common.LogText("resume site hourly settlement failed site=%d: %s", siteId, err.Error()))
	}
	if _, err := reconcileDeferredPartnerHoursForReferrer(siteId, now.Unix()); err != nil {
		common.SysError(common.LogText("resume site partner reconciliation failed site=%d: %s", siteId, err.Error()))
	}
	if _, err := ResumePendingAdtyGiftFulfillments(siteId); err != nil {
		common.SysError(common.LogText("resume site gift fulfillments failed site=%d: %s", siteId, err.Error()))
	}
	if err := ResumeAdtySiteInviteCoverage(siteId, now); err != nil {
		common.SysError(common.LogText("resume site invite coverage failed site=%d: %s", siteId, err.Error()))
	}
	if err := model.DB.First(&site, siteId).Error; err != nil {
		return nil, eventID, err
	}
	return &site, eventID, nil
}

// ensureAdtyOwnerAffiliateTx ensures the site owner has a main-site ReferralAffiliate
// row (setting SiteOwnerSince as the referral-commission stop marker) without locking
// any ReferralCommissionAccount wallet rows, so callers can invoke it BEFORE locking
// AdtySiteWallet / AdtySiteEarningDaily under Canonical Lock Order #8 (R9-P2-03).
func ensureAdtyOwnerAffiliateTx(tx *gorm.DB, ownerUserId int) error {
	if tx == nil || ownerUserId <= 0 {
		return nil
	}
	hasAff, tblErr := model.AdtyTableExists(tx, &model.ReferralAffiliate{})
	if tblErr != nil || !hasAff {
		return tblErr
	}
	var affiliates []model.ReferralAffiliate
	if err := tx.Where("site_id = 0 AND user_id = ?", ownerUserId).Limit(1).Find(&affiliates).Error; err != nil {
		return err
	}
	if len(affiliates) > 0 {
		return nil
	}
	code, err := newInviteCode()
	if err != nil {
		return err
	}
	affiliate := model.ReferralAffiliate{
		UserId: ownerUserId, InviteCode: code, Status: model.ReferralAffiliateStatusApproved, SourceType: "site",
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true, ApprovedAt: time.Now().Unix(), SiteOwnerSince: time.Now().Unix(),
	}
	if err := tx.Create(&affiliate).Error; err != nil {
		return err
	}
	return model.CreateReferralCommissionAccountTx(tx, &model.ReferralCommissionAccount{AffiliateId: affiliate.Id, UserId: ownerUserId, SettlementCurrency: "USD"})
}

// adtyOwnerAccountTx 锁站长的佣金账户；还没有推广员记录时建一个（开站前用户可能没走过 P6）。
func adtyOwnerAccountTx(tx *gorm.DB, ownerUserId int) (*model.ReferralCommissionAccount, error) {
	var affiliates []model.ReferralAffiliate
	if err := tx.Where("site_id = 0 AND user_id = ?", ownerUserId).Limit(1).Find(&affiliates).Error; err != nil {
		return nil, err
	}
	if len(affiliates) == 0 {
		code, err := newInviteCode()
		if err != nil {
			return nil, err
		}
		affiliate := model.ReferralAffiliate{
			UserId: ownerUserId, InviteCode: code, Status: model.ReferralAffiliateStatusApproved, SourceType: "site",
			AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true, ApprovedAt: time.Now().Unix(), SiteOwnerSince: time.Now().Unix(),
		}
		if err := tx.Create(&affiliate).Error; err != nil {
			return nil, err
		}
		if err := model.CreateReferralCommissionAccountTx(tx, &model.ReferralCommissionAccount{AffiliateId: affiliate.Id, UserId: ownerUserId, SettlementCurrency: "USD"}); err != nil {
			return nil, err
		}
		affiliates = append(affiliates, affiliate)
	}
	return lockReferralAccountTx(tx, affiliates[0].Id)
}
