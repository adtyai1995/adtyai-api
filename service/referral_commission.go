package service

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 计佣、结算、退款作废和扣回（任务 6.3）。

func prepareAdtyReferralSnapshotTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	// R-49: Top-up orders no longer snapshot referral commissions; commissions accrue hourly from real consumption.
	if ext != nil {
		ext.ReferralAffiliateId, ext.ReferralRate = 0, decimal.Zero
	}
	return nil
}

// adtyReferralAfterCreditTx is a clean no-op: top-up credits no longer enqueue recharge commission jobs (R-49).
func adtyReferralAfterCreditTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	return nil
}

// ProcessAdtyTopUpCommission is retired by R-49 hourly consumption settlement.
func ProcessAdtyTopUpCommission(tradeNo string) error {
	return common.NewMessage("Top-up commission jobs have been replaced by hourly consumption settlement")
}

// ReferralSettlementCursor tracks keyset pagination over (settle_at, id) so
// poison-pill rows at the head of the queue never starve later due settlements.
type ReferralSettlementCursor struct {
	SettleAt int64
	ID       int
	Active   bool
}

// RunReferralSettlementOnce settles due pending commissions into available balance.
func RunReferralSettlementOnce(now int64, limit int) (int, error) {
	return RunReferralSettlementOnceForSite(now, limit, nil)
}

// RunReferralSettlementOnceForSite runs pending settlement, optionally restricted to one user site.
// It advances a (settle_at, id) keyset cursor across batches so poison-pill rows
// at the front of the queue never starve subsequent due commissions.
func RunReferralSettlementOnceForSite(now int64, limit int, siteID *int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	const maxBatches = 20
	var cursor ReferralSettlementCursor
	totalSettled := 0
	var firstErr error
	for range maxBatches {
		batchLimit := limit - totalSettled
		if batchLimit <= 0 {
			break
		}
		batchSettled, scanned, batchErr := RunReferralSettlementOnceBatchForSite(now, batchLimit, siteID, &cursor)
		totalSettled += batchSettled
		if batchErr != nil && firstErr == nil {
			firstErr = batchErr
		}
		if batchErr != nil && scanned == 0 {
			break
		}
		if scanned < batchLimit || totalSettled >= limit {
			break
		}
	}
	return totalSettled, firstErr
}

// RunReferralSettlementOnceBatchForSite scans one keyset-paginated batch of due
// pending main-site referral commissions ordered by (settle_at, id), advancing
// cursor past every scanned row and returning (settled, scanned, firstErr).
func RunReferralSettlementOnceBatchForSite(now int64, limit int, siteID *int, cursor *ReferralSettlementCursor) (int, int, error) {
	if model.DB == nil {
		return 0, 0, nil
	}
	if ok, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{}); err != nil || !ok {
		return 0, 0, err
	}
	if ok, err := model.AdtyTableExists(model.DB, &model.ReferralAffiliate{}); err != nil || !ok {
		return 0, 0, err
	}
	if limit <= 0 {
		limit = 200
	}
	commQuery := model.DB.Table("referral_commissions AS c").Select("c.*").
		Joins("JOIN referral_affiliates a ON a.id = c.affiliate_id").
		Where("c.program_kind IN ('', ?) AND c.status = ? AND c.settle_at <= ? AND a.settlement_enabled = ?", model.ReferralProgramMain, model.ReferralCommissionStatusPending, now, true)
	if siteID != nil {
		commQuery = commQuery.Where("c.affiliate_user_id IN (?)", model.DB.Model(&model.User{}).Select("id").Where("site_id = ?", *siteID))
	}
	if cursor != nil && cursor.Active {
		commQuery = commQuery.Where("(c.settle_at > ?) OR (c.settle_at = ? AND c.id > ?)", cursor.SettleAt, cursor.SettleAt, cursor.ID)
	}
	var due []model.ReferralCommission
	if err := commQuery.Order("c.settle_at ASC, c.id ASC").Limit(limit).Scan(&due).Error; err != nil {
		return 0, 0, err
	}
	scanned := len(due)
	if cursor != nil && scanned > 0 {
		last := due[scanned-1]
		cursor.SettleAt = last.SettleAt
		cursor.ID = last.Id
		cursor.Active = true
	}
	settled := 0
	var firstErr error
	for _, item := range due {
		didSettle := false
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			didSettle = false
			// Canonical referral lock order: Affiliate -> Commission -> Account -> AdtyCommissionOffset (R12-026).
			var affiliate model.ReferralAffiliate
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", item.AffiliateId).First(&affiliate).Error; err != nil {
				return err
			}
			if !affiliate.SettlementEnabled {
				return nil
			}
			var commission model.ReferralCommission
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", item.Id).First(&commission).Error; err != nil {
				return err
			}
			if commission.Status != model.ReferralCommissionStatusPending || commission.AffiliateId != affiliate.Id || commission.SettleAt > now {
				return nil
			}
			account, err := lockReferralAccountTx(tx, commission.AffiliateId)
			if err != nil {
				return err
			}
			amount := normalizeReferralMoney(commission.CommissionAmount)
			effective := amount
			offsetApplied := decimal.Zero
			if amount.IsPositive() {
				var offErr error
				effective, offsetApplied, offErr = applyMainReferralCrossBucketOffsetFlexibleTx(tx, affiliate.Id, commission.InviteeUserId, amount)
				if offErr != nil {
					return offErr
				}
				effective = normalizeReferralMoney(effective)
				offsetApplied = normalizeReferralMoney(amount.Sub(effective))
			}
			refType := strings.TrimSpace(commission.SourceType)
			if refType == "" {
				refType = model.ReferralSourceTopup
			}
			if amount.IsPositive() && !effective.IsPositive() {
				if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(map[string]any{
					"status":             model.ReferralCommissionStatusClawedBack,
					"offset_applied_usd": normalizeReferralMoney(commission.OffsetAppliedUSD.Add(offsetApplied)),
				}).Error; err != nil {
					return err
				}
				if err := AdjustAccountTx(tx, account, amount.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					CommissionId: commission.Id, Type: "commission_settle", RefType: refType, RefId: commission.SourceTradeNo,
					ExternalRefId: fmt.Sprintf("settle:%d", commission.Id), Remark: "commission settled and fully offset against negative balance",
				}); err != nil {
					return err
				}
				didSettle = true
				return nil
			}
			updates := map[string]any{
				"status":       model.ReferralCommissionStatusAvailable,
				"available_at": now,
			}
			remark := "commission settled"
			if offsetApplied.IsPositive() {
				updates["commission_amount"] = effective
				updates["offset_applied_usd"] = normalizeReferralMoney(commission.OffsetAppliedUSD.Add(offsetApplied))
				remark = "commission settled (offset applied)"
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(updates).Error; err != nil {
				return err
			}
			if amount.IsPositive() {
				if err := AdjustAccountTx(tx, account, amount.Neg(), effective, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					CommissionId: commission.Id, Type: "commission_settle", RefType: refType, RefId: commission.SourceTradeNo,
					ExternalRefId: fmt.Sprintf("settle:%d", commission.Id), Remark: remark,
				}); err != nil {
					return err
				}
			}
			didSettle = true
			return nil
		})
		if err != nil {
			common.SysError(common.LogText("referral settle commission %d: %s", item.Id, err.Error()))
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if didSettle {
			settled++
		}
	}
	return settled, scanned, firstErr
}

// referralRefundClawback 是退款要扣回的佣金：佣金 × 退掉的本金比例，8 位小数向下取整。计佣任务和退款钩子共用。
func referralRefundClawback(commission, ratio decimal.Decimal) decimal.Decimal {
	if !ratio.IsPositive() || !commission.IsPositive() {
		return decimal.Zero
	}
	return commission.Mul(ratio).RoundFloor(8)
}

// referralCommissionRefundBalanceTx reconstructs the entitlement still held as cash or paid allocation.
// The accrual ledger preserves the initial net credit even after pending refunds reduce CommissionAmount.
func referralCommissionRefundBalanceTx(tx *gorm.DB, commission *model.ReferralCommission) (accrued, remaining, recovered decimal.Decimal, err error) {
	var rawEntries []model.AdtyAccountLedger
	if err = tx.Where("domain = ? AND commission_id = ? AND type IN ?", model.AdtyAccountDomainMainReferral, commission.Id,
		[]string{"commission_accrue", "commission_clawback_partial", "commission_clawback", "commission_void", "withdraw_reject_clawback"}).Order("id").Find(&rawEntries).Error; err != nil {
		return
	}
	entries := make([]model.ReferralCommissionLedger, 0, len(rawEntries))
	for _, raw := range rawEntries {
		entries = append(entries, raw.ToReferralCommissionLedger())
	}
	accrued = normalizeReferralMoney(commission.CommissionAmount)
	for _, entry := range entries {
		if entry.Type == "commission_accrue" {
			accrued = normalizeReferralMoney(entry.DeltaPending)
			break
		}
	}
	remaining = accrued
	for _, entry := range entries {
		if entry.Type != "commission_accrue" {
			remaining = remaining.Add(normalizeReferralMoney(entry.DeltaPending)).Add(normalizeReferralMoney(entry.DeltaAvailable)).Add(normalizeReferralMoney(entry.DeltaFrozen))
		}
	}
	extRecovered, cvtRecovered, err := referralCommissionRecoveriesByKindTx(tx, commission.Id)
	if err != nil {
		return
	}
	cvtClawed, err := referralCommissionConvertedClawedTx(tx, commission.Id)
	if err != nil {
		return
	}
	pendingClaw, err := commissionPendingClawbackTx(tx, commission.Id)
	if err != nil {
		return
	}
	recovered = extRecovered.Add(cvtRecovered).Add(cvtClawed).Add(pendingClaw)
	remaining = decimal.Max(remaining.Sub(recovered), decimal.Zero)
	return
}

func commissionPendingClawbackTx(tx *gorm.DB, commissionID int) (decimal.Decimal, error) {
	if tx == nil || commissionID <= 0 {
		return decimal.Zero, nil
	}
	withdrawals, err := listMainReferralWithdrawalsByCommissionTx(tx, commissionID, model.ReferralWithdrawalStatusPending, model.ReferralWithdrawalStatusApproved)
	if err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for _, w := range withdrawals {
		for _, item := range w.Items {
			if int(item.CommissionId) != commissionID || item.Status != model.ReferralWithdrawalItemStatusFrozen {
				continue
			}
			amt := normalizeReferralMoney(item.PendingClawbackAmount)
			if amt.IsPositive() {
				total = total.Add(amt)
			}
		}
	}
	return total, nil
}

func referralCommissionRecoveriesByKindTx(tx *gorm.DB, commissionID int) (externalRecovered, convertedRecovered decimal.Decimal, err error) {
	var rows []model.ReferralCommission
	if err = tx.Where("program_kind = ? AND parent_commission_id = ? AND source_type IN ?", model.ReferralProgramRecovery, commissionID, []string{adtyReferralCommissionRecoveryKind, adtyReferralConvertedRecoveryKind}).Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		switch row.SourceType {
		case adtyReferralConvertedRecoveryKind:
			convertedRecovered = convertedRecovered.Add(row.CommissionAmount)
		default:
			externalRecovered = externalRecovered.Add(row.CommissionAmount)
		}
	}
	return
}

func referralCommissionConvertedClawedTx(tx *gorm.DB, commissionID int) (decimal.Decimal, error) {
	hasLedgerTable, err := model.AdtyTableExists(tx, &model.AdtyBalanceLedger{})
	if err != nil {
		return decimal.Zero, err
	}
	if !hasLedgerTable {
		return decimal.Zero, nil
	}
	var sumQuota int64
	err = tx.Model(&model.AdtyBalanceLedger{}).
		Select("COALESCE(SUM(-delta_quota), 0)").
		Where("type = ? AND ref_type = ? AND ref_id = ? AND delta_quota < 0",
			model.AdtyLedgerTypeCommissionTransfer, "referral_commission_clawback", strconv.Itoa(commissionID)).
		Scan(&sumQuota).Error
	if err != nil || sumQuota <= 0 {
		return decimal.Zero, err
	}
	return decimal.NewFromInt(sumQuota).Div(common.QuotaPerUnitDecimal()), nil
}

// adtyReferralAfterRefundTx 在退款事务里按累计退掉的本金比例 ratio = P ÷ F 处理佣金（赠金不退，用户花掉的部分照样计佣）。
//   - ratio = 1：整笔处理。pending 作废并扣掉待结算；已经可提现或仍冻结的按实有余额冲回，不为负；
//     已经提现的记 AdtyCommissionRecovery 追偿责任，不伪造可提现扣回。还没计佣时，计佣任务标 skipped。
//   - 0 < ratio < 1：用原始面额和比例快照算累计应扣，只收回尚未扣过的差额，记 commission_clawback_partial。
//     pending 的佣金额随扣回减少，结算时只转剩下的；可提现或冻结按实有余额冲回；已提现记追偿。
//     还没计佣时任务不动，计佣任务按 (1 − ratio) 计佣。
//   - ratio = 0：什么都不做。
//
// 先锁计佣任务行：计佣任务处理时也先锁它，两边串行，不会漏扣或多计。
func adtyReferralAfterRefundTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	if tx == nil || ext == nil {
		return nil
	}
	ratio := ext.RefundRatio()
	if !ratio.IsPositive() {
		return nil
	}
	// S04-P1-01: Pre-read associated affiliate user IDs without locks and acquire
	// users(affiliate_user_id) in ascending id order BEFORE locking any
	// ReferralCommissionJob / ReferralCommission / ReferralWithdrawal / Account rows
	// to match the canonical withdrawal lock order and prevent AB-BA deadlocks.
	var affUserIDs []int
	if err := tx.Model(&model.ReferralCommission{}).
		Where("program_kind IN ('', ?) AND source_type = ? AND source_trade_no = ? AND affiliate_user_id > 0", model.ReferralProgramMain, model.ReferralSourceTopup, ext.TradeNo).
		Distinct("affiliate_user_id").Pluck("affiliate_user_id", &affUserIDs).Error; err != nil {
		return err
	}
	if len(affUserIDs) > 0 {
		filteredUserIDs := make([]int, 0, len(affUserIDs))
		for _, uid := range affUserIDs {
			if uid > 0 && uid != ext.UserId {
				filteredUserIDs = append(filteredUserIDs, uid)
			}
		}
		if len(filteredUserIDs) > 0 {
			slices.Sort(filteredUserIDs)
			filteredUserIDs = slices.Compact(filteredUserIDs)
			var lockedUsers []model.User
			if err := model.AdtyLockForUpdate(tx).Where("id IN ?", filteredUserIDs).Order("id ASC").Find(&lockedUsers).Error; err != nil {
				return err
			}
		}
	}
	full := ratio.GreaterThanOrEqual(decimal.NewFromInt(1))
	// R5-006: Lock ALL ReferralCommission rows that may be touched by this refund OR by
	// auto-canceling multi-commission withdrawals (same affiliate's available/frozen commissions)
	// in ascending id order BEFORE locking any ReferralWithdrawal row.
	var affiliateIDs []int
	if err := tx.Model(&model.ReferralCommission{}).
		Where("program_kind IN ('', ?) AND source_type = ? AND source_trade_no = ? AND affiliate_id > 0", model.ReferralProgramMain, model.ReferralSourceTopup, ext.TradeNo).
		Distinct("affiliate_id").Pluck("affiliate_id", &affiliateIDs).Error; err != nil {
		return err
	}
	var allLockedCommissions []model.ReferralCommission
	lockQuery := model.AdtyLockForUpdate(tx).Where("program_kind IN ('', ?) AND source_type = ? AND source_trade_no = ?", model.ReferralProgramMain, model.ReferralSourceTopup, ext.TradeNo)
	if len(affiliateIDs) > 0 {
		lockQuery = model.AdtyLockForUpdate(tx).Where(
			"program_kind IN ('', ?) AND ((source_type = ? AND source_trade_no = ?) OR (affiliate_id IN ? AND status IN ?))",
			model.ReferralProgramMain, model.ReferralSourceTopup, ext.TradeNo, affiliateIDs,
			[]string{model.ReferralCommissionStatusAvailable, model.ReferralCommissionStatusFrozen},
		)
	}
	if err := lockQuery.Order("id ASC").Find(&allLockedCommissions).Error; err != nil {
		return err
	}
	commissions := make([]model.ReferralCommission, 0, len(allLockedCommissions))
	commissionIDs := make([]int, 0, len(allLockedCommissions))
	for _, commission := range allLockedCommissions {
		if commission.SourceType == model.ReferralSourceTopup && commission.SourceTradeNo == ext.TradeNo {
			commissions = append(commissions, commission)
			commissionIDs = append(commissionIDs, commission.Id)
		}
	}
	if err := lockFrozenWithdrawalsForCommissionsTx(tx, commissionIDs); err != nil {
		return err
	}
	for _, commission := range commissions {
		accrued, remaining, _, err := referralCommissionRefundBalanceTx(tx, &commission)
		if err != nil {
			return err
		}
		gross := accrued
		if ext.FaceUSD.IsPositive() && ext.ReferralRate.IsPositive() {
			gross = ext.FaceUSD.Mul(ext.ReferralRate).Div(decimal.NewFromInt(100)).Round(8)
		}
		kept := gross.Sub(referralRefundClawback(gross, ratio))
		amount := decimal.Max(remaining.Sub(kept), decimal.Zero)
		account, err := lockReferralAccountTx(tx, commission.AffiliateId)
		if err != nil {
			return err
		}
		if !full {
			if err := clawBackCommissionPartTx(tx, account, &commission, amount, kept, ext.TradeNo); err != nil {
				return err
			}
			continue
		}
		switch commission.Status {
		case model.ReferralCommissionStatusPending:
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("status", model.ReferralCommissionStatusVoid).Error; err != nil {
				return err
			}
			if err := AdjustAccountTx(tx, account, amount.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
				CommissionId: commission.Id, Type: "commission_void", RefType: "refund", RefId: ext.TradeNo,
				ExternalRefId: fmt.Sprintf("void:%d", commission.Id), Remark: "order refunded",
			}); err != nil {
				return err
			}
		case model.ReferralCommissionStatusAvailable, model.ReferralCommissionStatusFrozen, model.ReferralCommissionStatusPaid:
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("status", model.ReferralCommissionStatusClawedBack).Error; err != nil {
				return err
			}
			if err := clawBackSettledCommissionTx(tx, account, &commission, amount, ext.TradeNo, model.ReferralCommissionLedger{
				CommissionId: commission.Id, Type: "commission_clawback", RefType: "refund", RefId: ext.TradeNo,
				ExternalRefId: fmt.Sprintf("clawback:%d", commission.Id), Remark: "order refunded",
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// clawBackCommissionPartTx 部分扣回一笔佣金（退款只退了一部分本金）：状态不改。pending 的把佣金额和待结算一起减掉；
// 可提现或冻结的按实有余额冲回（不为负）；已提现记追偿责任。void、clawed_back 不动。后续退款引用包含累计应留金额。
func clawBackCommissionPartTx(tx *gorm.DB, account *model.ReferralCommissionAccount, commission *model.ReferralCommission, part, kept decimal.Decimal, tradeNo string) error {
	if !part.IsPositive() {
		return nil
	}
	entry := model.ReferralCommissionLedger{
		CommissionId: commission.Id, Type: "commission_clawback_partial", RefType: "refund", RefId: tradeNo,
		ExternalRefId: fmt.Sprintf("clawback_partial:%d", commission.Id), Remark: "order partially refunded",
	}
	if exists, err := referralLedgerExistsTx(tx, entry.ExternalRefId); err != nil {
		return err
	} else if exists {
		entry.ExternalRefId += ":" + kept.StringFixed(8)
	}
	switch commission.Status {
	case model.ReferralCommissionStatusPending:
		if exists, err := referralLedgerExistsTx(tx, entry.ExternalRefId); err != nil {
			return err
		} else if exists {
			return nil
		}
		remainingBook := normalizeReferralMoney(commission.CommissionAmount.Sub(part))
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("commission_amount", remainingBook).Error; err != nil {
			return err
		}
		return AdjustAccountTx(tx, account, part.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, entry)
	case model.ReferralCommissionStatusAvailable, model.ReferralCommissionStatusFrozen, model.ReferralCommissionStatusPaid:
		return clawBackSettledCommissionTx(tx, account, commission, part, tradeNo, entry)
	}
	return nil
}

// adtyReferralCommissionRecoveryKind 把主站已提现邀请佣金的追偿和分站 kind=withdrawn 分开，避免 commission_id 撞号。
const (
	adtyReferralCommissionRecoveryKind = "ref_withdrawn"
	adtyReferralConvertedRecoveryKind  = "ref_converted"
)

// clawBackSettledCommissionTx 冲回已入账佣金：还在可提现或冻结里的按实有余额扣，不为负；
// 转入站内余额的优先从原提现批次回收未消费余额，仅已消费差额登记 ref_converted 追偿；
// 外部已提现的记 ref_withdrawn 追偿，不扣可提现。
// 从待处理或已审核提现里扣回的冻结占用，会同步缩减或解除对应提现单，避免后续打款或驳回再按原冻结额搬账户。
func clawBackSettledCommissionTx(tx *gorm.DB, account *model.ReferralCommissionAccount, commission *model.ReferralCommission, part decimal.Decimal, tradeNo string, entry model.ReferralCommissionLedger) error {
	if !part.IsPositive() {
		return nil
	}
	if account != nil {
		entry.AffiliateId = account.AffiliateId
		entry.UserId = account.UserId
	}
	if exists, err := referralLedgerExistsTx(tx, entry.ExternalRefId); err != nil {
		return err
	} else if exists {
		return nil
	}
	_, remaining, recovered, err := referralCommissionRefundBalanceTx(tx, commission)
	if err != nil {
		return err
	}
	frozenAlloc, convertedAlloc, externalAlloc, balanceItems, err := commissionAllocatedByChannelTx(tx, commission.Id)
	if err != nil {
		return err
	}
	extRecovered, cvtRecovered, err := referralCommissionRecoveriesByKindTx(tx, commission.Id)
	if err != nil {
		return err
	}
	cvtClawed, err := referralCommissionConvertedClawedTx(tx, commission.Id)
	if err != nil {
		return err
	}
	convertedLeft := decimal.Max(convertedAlloc.Sub(cvtClawed).Sub(cvtRecovered), decimal.Zero)
	externalLeft := decimal.Max(externalAlloc.Sub(extRecovered), decimal.Zero)
	if commission.Status == model.ReferralCommissionStatusPaid {
		// Legacy paid commissions without withdrawal_items fallback to external recovery.
		if !convertedLeft.IsPositive() && !externalLeft.IsPositive() {
			externalLeft = part
		}
		paidParts := splitDecimalByWeights(part, []decimal.Decimal{convertedLeft, externalLeft})
		if paidParts[0].IsPositive() {
			shortfall, reclaimErr := reclaimConvertedReferralCommissionTx(tx, commission, balanceItems, paidParts[0], entry.ExternalRefId)
			if reclaimErr != nil {
				return reclaimErr
			}
			if shortfall.IsPositive() {
				if err := recordReferralCommissionRecoveryByKindTx(tx, commission, adtyReferralConvertedRecoveryKind, cvtRecovered.Add(shortfall), tradeNo); err != nil {
					return err
				}
			}
		}
		if paidParts[1].IsPositive() {
			if err := recordReferralCommissionRecoveryByKindTx(tx, commission, adtyReferralCommissionRecoveryKind, extRecovered.Add(paidParts[1]), tradeNo); err != nil {
				return err
			}
		}
		return addReferralLedgerTx(tx, &entry)
	}
	frozenAlloc = decimal.Max(frozenAlloc, decimal.Zero)
	free := decimal.Max(remaining.Sub(frozenAlloc).Sub(convertedLeft).Sub(externalLeft), decimal.Zero)
	parts := splitDecimalByWeights(part, []decimal.Decimal{convertedLeft, externalLeft, frozenAlloc, free})
	if parts[0].IsPositive() {
		shortfall, reclaimErr := reclaimConvertedReferralCommissionTx(tx, commission, balanceItems, parts[0], entry.ExternalRefId)
		if reclaimErr != nil {
			return reclaimErr
		}
		if shortfall.IsPositive() {
			if err := recordReferralCommissionRecoveryByKindTx(tx, commission, adtyReferralConvertedRecoveryKind, cvtRecovered.Add(shortfall), tradeNo); err != nil {
				return err
			}
		}
	}
	if parts[1].IsPositive() {
		if err := recordReferralCommissionRecoveryByKindTx(tx, commission, adtyReferralCommissionRecoveryKind, extRecovered.Add(parts[1]), tradeNo); err != nil {
			return err
		}
	}
	actualFrozenDeduct := decimal.Zero
	if parts[2].IsPositive() {
		var shrinkErr error
		actualFrozenDeduct, shrinkErr = shrinkFrozenWithdrawalOccupancyTx(tx, commission.Id, parts[2])
		if shrinkErr != nil {
			return shrinkErr
		}
	}
	// Re-lock account after pending withdrawal cancellation/releases so frozen_amount
	// and available_amount are clamped against fresh post-release balances (R1-11).
	freshAccount, lockErr := lockReferralAccountTx(tx, account.AffiliateId)
	if lockErr != nil {
		return lockErr
	}
	account = freshAccount
	deductFrozen := clawbackLimitedToBalance(account.FrozenAmount, actualFrozenDeduct)
	deductAvailable := clawbackLimitedToBalance(account.AvailableAmount, parts[3])
	// Keep paid allocations and approved-withdrawal pending clawbacks in the book value;
	// remove only cash already clawed back from pending withdrawals or available balance.
	booked := normalizeReferralMoney(remaining.Add(recovered).Sub(deductFrozen).Sub(deductAvailable))
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("commission_amount", booked).Error; err != nil {
		return err
	}
	if !deductFrozen.IsPositive() && !deductAvailable.IsPositive() {
		return addReferralLedgerTx(tx, &entry)
	}
	return AdjustAccountTx(tx, account, decimal.Zero, deductAvailable.Neg(), deductFrozen.Neg(), decimal.Zero, entry)
}

func reclaimConvertedReferralCommissionTx(tx *gorm.DB, commission *model.ReferralCommission, balanceItems []referralConvertedWithdrawalItem, amount decimal.Decimal, idemSuffix string) (decimal.Decimal, error) {
	if !amount.IsPositive() || commission == nil || commission.AffiliateUserId <= 0 || len(balanceItems) == 0 {
		return amount, nil
	}
	exact := amount.Mul(common.QuotaPerUnitDecimal())
	wanted, err := common.WalletQuotaFromDecimalStrict(exact.Floor())
	if err != nil {
		return decimal.Zero, err
	}
	if wanted <= 0 {
		return amount, nil
	}
	var user model.User
	if err := model.AdtyLockForUpdate(tx).First(&user, commission.AffiliateUserId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return amount, nil
		}
		return decimal.Zero, err
	}
	var reclaimed int64
	left := int64(wanted)
	hasFundBatchTable, err := model.AdtyTableExists(tx, &model.AdtyFundBatch{})
	if err != nil {
		return decimal.Zero, err
	}
	if hasFundBatchTable {
		for _, item := range balanceItems {
			if left <= 0 {
				break
			}
			// R3-09: Prefer the per-commission fund batch created for this commission.
			perCommSource := fmt.Sprintf("referral-withdrawal-%d-c-%d", item.WithdrawalId, commission.Id)
			var perLot model.AdtyFundBatch
			perRes := tx.Where("user_id = ? AND source = ? AND kind = ?", commission.AffiliateUserId, perCommSource, model.AdtyFundBatchKindPrincipal).Limit(1).Find(&perLot)
			if perRes.Error != nil {
				return decimal.Zero, perRes.Error
			}
			if perRes.RowsAffected > 0 {
				if perLot.Remaining <= 0 {
					continue
				}
				got, err := model.ReclaimAdtyFundBatchesBySourceTx(tx, commission.AffiliateUserId, perCommSource, min(perLot.Remaining, left), 0)
				if err != nil {
					return decimal.Zero, err
				}
				reclaimed += got
				left -= got
				continue
			}
			// Legacy combined balance transfer lot: subtract amounts already clawed back
			// for sibling commissions on the same withdrawal so the 2nd..Nth zero-spend
			// refunds are not masked behind the original combined lot size.
			source := fmt.Sprintf("referral-withdrawal-%d", item.WithdrawalId)
			var lot model.AdtyFundBatch
			res := tx.Where("user_id = ? AND source = ? AND kind = ?", commission.AffiliateUserId, source, model.AdtyFundBatchKindPrincipal).Limit(1).Find(&lot)
			if res.Error != nil {
				return decimal.Zero, res.Error
			}
			if res.RowsAffected == 0 || lot.Remaining <= 0 {
				continue
			}
			own, err := adtyCommissionAmountToQuota(item.AllocatedAmount)
			if err != nil {
				return decimal.Zero, err
			}
			var wdRow model.AdtyWithdrawal
			if err := tx.Select("id", "items").Where("id = ? AND domain = ?", item.WithdrawalId, model.AdtyWithdrawalDomainMainReferral).Limit(1).Find(&wdRow).Error; err != nil {
				return decimal.Zero, err
			}
			var siblingItems []model.ReferralWithdrawalItem
			for _, it := range wdRow.ToReferralWithdrawalItems() {
				if it.CommissionId > 0 && it.CommissionId != commission.Id {
					siblingItems = append(siblingItems, it)
				}
			}
			var siblingCommIDs []int
			var allocThisByComm, allocOthersByComm, totalClawedByComm map[int]int64
			hasLedgerTable := false
			if len(siblingItems) > 0 {
				var tblErr error
				hasLedgerTable, tblErr = model.AdtyTableExists(tx, &model.AdtyBalanceLedger{})
				if tblErr != nil {
					return decimal.Zero, tblErr
				}
			}
			if len(siblingItems) > 0 && hasLedgerTable {
				allocThisByComm = make(map[int]int64, len(siblingItems))
				siblingCommIDs = make([]int, 0, len(siblingItems))
				sibSet := make(map[int]struct{}, len(siblingItems))
				for _, sib := range siblingItems {
					q, qErr := adtyCommissionAmountToQuota(normalizeReferralMoney(sib.AllocatedAmount))
					if qErr != nil {
						return decimal.Zero, qErr
					}
					if _, exists := allocThisByComm[sib.CommissionId]; !exists {
						siblingCommIDs = append(siblingCommIDs, sib.CommissionId)
						sibSet[sib.CommissionId] = struct{}{}
					}
					allocThisByComm[sib.CommissionId] += q
				}
				allocOthersByComm = make(map[int]int64, len(siblingCommIDs))
				var otherBalWDs []model.AdtyWithdrawal
				if err := tx.Select("id", "items").
					Where("domain = ? AND user_id = ? AND id <> ? AND method = ?",
						model.AdtyWithdrawalDomainMainReferral, commission.AffiliateUserId, item.WithdrawalId, model.ReferralWithdrawToBalance).
					Find(&otherBalWDs).Error; err != nil {
					return decimal.Zero, err
				}
				for _, ow := range otherBalWDs {
					for _, oi := range ow.Items {
						cid := int(oi.CommissionId)
						if oi.Status != model.ReferralWithdrawalItemStatusWithdrawn {
							continue
						}
						if _, ok := sibSet[cid]; !ok {
							continue
						}
						q, qErr := adtyCommissionAmountToQuota(normalizeReferralMoney(oi.AmountUSD))
						if qErr != nil {
							return decimal.Zero, qErr
						}
						allocOthersByComm[cid] += q
					}
				}
				refIDs := make([]string, 0, len(siblingCommIDs))
				for _, cid := range siblingCommIDs {
					refIDs = append(refIDs, strconv.Itoa(cid))
				}
				clawByRef, clawErr := adtyQueryCommissionClawbackByRefIDTx(tx, commission.AffiliateUserId, "referral_commission_clawback", refIDs)
				if clawErr != nil {
					return decimal.Zero, clawErr
				}
				totalClawedByComm = make(map[int]int64, len(clawByRef))
				for refID, total := range clawByRef {
					if cid, convErr := strconv.Atoi(refID); convErr == nil {
						totalClawedByComm[cid] = total
					}
				}
			}
			provable := adtyCommissionProvableMergedLotReclaim(
				lot.Original, lot.Remaining, own,
				siblingCommIDs, allocThisByComm, allocOthersByComm, totalClawedByComm,
			)
			if provable <= 0 {
				continue
			}
			got, err := model.ReclaimAdtyFundBatchesBySourceTx(tx, commission.AffiliateUserId, source, min(provable, left), 0)
			if err != nil {
				return decimal.Zero, err
			}
			reclaimed += got
			left -= got
		}
	}
	if reclaimed <= 0 {
		return amount, nil
	}
	before, debited, err := model.AdtyDebitUserQuotaTx(tx, commission.AffiliateUserId, reclaimed)
	if err != nil {
		return decimal.Zero, err
	}
	if debited != reclaimed {
		return decimal.Zero, model.ErrAdtyFundBatchShortfall
	}
	if debited > 0 {
		key := fmt.Sprintf("ref-cvt-claw:%d:%s", commission.Id, idemSuffix)
		if len(key) > 64 {
			key = fmt.Sprintf("ref-cvt-claw:%d:%s", commission.Id, common.Sha1([]byte(idemSuffix)))
		}
		if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
			UserId:         commission.AffiliateUserId,
			DeltaQuota:     -debited,
			BalanceBefore:  before,
			BalanceAfter:   before - debited,
			Type:           model.AdtyLedgerTypeCommissionTransfer,
			RefType:        "referral_commission_clawback",
			RefId:          strconv.Itoa(commission.Id),
			Reason:         "referral commission balance clawback",
			IdempotencyKey: &key,
		}); err != nil {
			return decimal.Zero, err
		}
	}
	debitedUSD := decimal.NewFromInt(debited).Div(common.QuotaPerUnitDecimal())
	shortfall := amount.Sub(debitedUSD)
	if shortfall.IsNegative() {
		return decimal.Zero, nil
	}
	return shortfall, nil
}

func clawbackLimitedToBalance(have decimal.Decimal, want decimal.Decimal) decimal.Decimal {
	if !want.IsPositive() {
		return decimal.Zero
	}
	balance := normalizeReferralMoney(have)
	if !balance.IsPositive() {
		return decimal.Zero
	}
	if want.GreaterThan(balance) {
		return balance
	}
	return want
}

func recordReferralCommissionRecoveryByKindTx(tx *gorm.DB, commission *model.ReferralCommission, kind string, target decimal.Decimal, tradeNo string) error {
	if !target.IsPositive() {
		return nil
	}
	var rows []model.ReferralCommission
	if err := tx.Where("program_kind = ? AND parent_commission_id = ? AND source_type = ?", model.ReferralProgramRecovery, commission.Id, kind).Find(&rows).Error; err != nil {
		return err
	}
	already := decimal.Zero
	for _, row := range rows {
		already = already.Add(row.CommissionAmount)
	}
	part := target.Sub(already)
	if !part.IsPositive() {
		return nil
	}
	prefix := "referral-recovery"
	if kind == adtyReferralConvertedRecoveryKind {
		prefix = "referral-cvt-recovery"
	}
	key := fmt.Sprintf("%s:%d:%s", prefix, commission.Id, target.String())
	if len(key) > 128 {
		key = fmt.Sprintf("%s:%d:%s", prefix, commission.Id, part.String())
		if len(key) > 128 {
			return fmt.Errorf("referral commission recovery key too long")
		}
	}
	row := model.FromAdtyCommissionRecovery(model.AdtyCommissionRecovery{
		SiteId: 0, CommissionId: int64(commission.Id), TradeNo: tradeNo, AmountUSD: part,
		Kind: kind, Status: "open", IdempotencyKey: key,
	})
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "program_kind"}, {Name: "site_id"}, {Name: "source_type"}, {Name: "source_trade_no"}},
		DoNothing: true,
	}).Create(&row).Error
}

func referralLedgerExistsTx(tx *gorm.DB, externalRefId string) (bool, error) {
	if externalRefId == "" {
		return false, nil
	}
	var count int64
	if err := tx.Model(&model.AdtyAccountLedger{}).Where("domain = ? AND idempotency_key = ?", model.AdtyAccountDomainMainReferral, externalRefId).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// settleMainReferralConsumeHourTx settles main-site referral commissions for one closed hour window
// based on real paid personal principal consumption (configurable freeze_days, Option A live rate, risk_held on frozen settlement).
func settleMainReferralConsumeHourTx(hourSlot string, windowEnd int64, now int64) (int, error) {
	if model.DB == nil {
		return 0, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasTable {
		return 0, err
	}
	var userIDs []int
	if err := model.DB.Model(&model.AdtyOperatingPrincipalEvent{}).
		Where("event_type = ? AND site_id = 0 AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeConsume, false, windowEnd).
		Distinct("user_id").
		Order("user_id ASC").
		Pluck("user_id", &userIDs).Error; err != nil {
		return 0, err
	}
	settledCount := 0
	var firstErr error
	for _, inviteeUserID := range userIDs {
		didSettle := false
		txErr := model.DB.Transaction(func(tx *gorm.DB) error {
			var events []model.AdtyOperatingPrincipalEvent
			if err := model.AdtyLockForUpdate(tx).
				Where("event_type = ? AND site_id = 0 AND user_id = ? AND settled = ? AND created_at < ?", model.AdtyPrincipalEventTypeConsume, inviteeUserID, false, windowEnd).
				Order("id ASC").
				Find(&events).Error; err != nil {
				return err
			}
			if len(events) == 0 {
				return nil
			}
			eventIDs := make([]int64, 0, len(events))
			netUSD := decimal.Zero
			for _, evt := range events {
				eventIDs = append(eventIDs, evt.Id)
				netUSD = netUSD.Add(evt.AmountUSD)
			}
			markSettled := func() error {
				const updateChunk = 1000
				for start := 0; start < len(eventIDs); start += updateChunk {
					end := min(start+updateChunk, len(eventIDs))
					if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
						Where("id IN ?", eventIDs[start:end]).
						Updates(map[string]any{"settled": true, "hour_slot": hourSlot}).Error; err != nil {
						return err
					}
				}
				return nil
			}
			isNegative := netUSD.IsNegative()
			if !isNegative && !Referral.IsEnabled() {
				return markSettled()
			}
			var bindings []model.ReferralBinding
			if err := tx.Where("site_id = 0 AND invitee_user_id = ?", inviteeUserID).Limit(1).Find(&bindings).Error; err != nil {
				return err
			}
			if len(bindings) == 0 || bindings[0].RiskFlag == model.ReferralRiskSelfInvite || bindings[0].AffiliateId <= 0 || bindings[0].InviterUserId == inviteeUserID {
				return markSettled()
			}
			binding := bindings[0]
			if !isNegative {
				var invitee model.User
				if err := tx.Unscoped().Select("id", "site_id", "role").Where("id = ?", inviteeUserID).First(&invitee).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return markSettled()
					}
					return err
				}
				if invitee.SiteId != 0 || invitee.Role >= common.RoleAdminUser {
					return markSettled()
				}
				var inviteeSiteOwners int64
				if err := tx.Model(&model.ReferralAffiliate{}).
					Where("site_id = 0 AND user_id = ? AND site_owner_since > 0", inviteeUserID).
					Count(&inviteeSiteOwners).Error; err != nil {
					return err
				}
				if inviteeSiteOwners > 0 {
					return markSettled()
				}
			}
			// Canonical referral lock order: Affiliate -> Account.
			var affiliate model.ReferralAffiliate
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", binding.AffiliateId).First(&affiliate).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return markSettled()
				}
				return err
			}
			if affiliate.UserId == inviteeUserID {
				return markSettled()
			}
			liveEligible := Referral.IsEnabled() && affiliate.Status == model.ReferralAffiliateStatusApproved && affiliate.SiteOwnerSince == 0
			if liveEligible {
				var inviter model.User
				if err := tx.Select("id", "site_id", "status", "role").Where("id = ?", affiliate.UserId).First(&inviter).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						liveEligible = false
					} else {
						return err
					}
				} else if inviter.Status != common.UserStatusEnabled || inviter.SiteId != 0 || inviter.Role >= common.RoleAdminUser {
					liveEligible = false
				}
			}
			// Option A live rate (percentage, e.g. 10 = 10%).
			rate := decimal.Zero
			priorSettledCap := decimal.Zero
			var lockedPriorComms []model.ReferralCommission
			if liveEligible {
				if liveRate, ok := AffiliateRate(&affiliate); ok && liveRate.IsPositive() {
					rate = liveRate
				}
			}
			if isNegative {
				// Canonical lock order: Affiliate -> ReferralCommission(id ASC) -> Account -> AdtyCommissionOffset.
				// Lock all non-void consume commissions (including offset-settled clawed_back rows)
				// so lifetime net-commission cap includes cross-invitee debt repayments tracked in
				// offset_applied_usd without losing refund liability on the repaying invitee.
				if err := model.AdtyLockForUpdate(tx).
					Where("program_kind IN ('', ?) AND source_type = ? AND affiliate_id = ? AND invitee_user_id = ? AND (status <> ? OR offset_applied_usd > 0)",
						model.ReferralProgramMain, model.ReferralSourceConsume, affiliate.Id, inviteeUserID,
						model.ReferralCommissionStatusVoid).
					Order("id ASC").
					Find(&lockedPriorComms).Error; err != nil {
					return err
				}
				latestPositiveRate := decimal.Zero
				for _, pc := range lockedPriorComms {
					delivered := decimal.Zero
					if pc.Status != model.ReferralCommissionStatusVoid && pc.Status != model.ReferralCommissionStatusClawedBack && pc.CommissionAmount.IsPositive() {
						delivered = delivered.Add(pc.CommissionAmount)
					}
					if pc.OffsetAppliedUSD.IsPositive() {
						delivered = delivered.Add(pc.OffsetAppliedUSD)
					}
					if delivered.IsPositive() {
						priorSettledCap = priorSettledCap.Add(delivered)
						if pc.Rate.IsPositive() {
							latestPositiveRate = pc.Rate
						}
					}
				}
				if !priorSettledCap.IsPositive() {
					return markSettled()
				}
				if !rate.IsPositive() {
					if !latestPositiveRate.IsPositive() {
						return markSettled()
					}
					rate = latestPositiveRate
				}
			} else if !rate.IsPositive() {
				return markSettled()
			}
			// S04-P1-02: Include the sorted event ID batch hash in source_trade_no and
			// ExternalRefId (matching Steps 1 & 2) so rerunning the same hour slot after
			// partial failures or late-committed boundary events never swallows new events.
			batchHash := adtyHourlyInt64BatchHash(eventIDs)
			tradeNo := fmt.Sprintf("consume:%s:u%d:%s", hourSlot, inviteeUserID, batchHash)
			var existingCount int64
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind IN ('', ?) AND source_type = ? AND source_trade_no = ?", model.ReferralProgramMain, model.ReferralSourceConsume, tradeNo).
				Count(&existingCount).Error; err != nil {
				return err
			}
			if existingCount > 0 {
				return markSettled()
			}
			// GAP-P1-10 / R6-P2-05: Normalize rate to column precision (decimal(10,6))
			// consistently for grouping, gross calculation, and storage so split batches
			// match a single combined batch with zero rounding or rate drift.
			rateNormalized := rate.Round(6)
			var priorRows []decimal.Decimal
			tradePrefix := fmt.Sprintf("consume:%s:u%d:", hourSlot, inviteeUserID)
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind IN ('', ?) AND source_type = ? AND affiliate_id = ? AND invitee_user_id = ? AND rate = ? AND (status NOT IN ? OR offset_applied_usd > 0) AND (hour_slot = ? OR source_trade_no LIKE ?)",
					model.ReferralProgramMain, model.ReferralSourceConsume, affiliate.Id, inviteeUserID, rateNormalized,
					[]string{model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack},
					hourSlot, tradePrefix+"%").
				Pluck("settlement_base_amount", &priorRows).Error; err != nil {
				return err
			}
			priorBase := decimal.Zero
			for _, b := range priorRows {
				priorBase = priorBase.Add(b)
			}
			priorGross := priorBase.Mul(rateNormalized).Div(decimal.NewFromInt(100)).Round(6)
			cumGross := priorBase.Add(netUSD).Mul(rateNormalized).Div(decimal.NewFromInt(100)).Round(6)
			rawComm := cumGross.Sub(priorGross)
			// Lock AdtyAccount BEFORE AdtyCommissionOffset so canonical lock order
			// Affiliate -> ReferralCommission(id ASC) -> AdtyAccount -> AdtyCommissionOffset holds.
			account, err := lockReferralAccountTx(tx, affiliate.Id)
			if err != nil {
				return err
			}
			if rawComm.IsNegative() {
				existingNeg, negErr := getAdtyCommissionOffsetTotalNegativeTx(
					tx,
					model.AdtyCommissionOffsetScopeMainReferral,
					fmt.Sprintf("mref:%d:%d", affiliate.Id, inviteeUserID),
				)
				if negErr != nil {
					return negErr
				}
				remainingCap := priorSettledCap.Sub(existingNeg)
				if !remainingCap.IsPositive() {
					rawComm = decimal.Zero
				} else if rawComm.Abs().GreaterThan(remainingCap) {
					rawComm = remainingCap.Neg().Round(6)
				}
				if rawComm.IsNegative() {
					remainingAbs, clawErr := clawBackUnreleasedMainReferralCommissionsTx(
						tx,
						account,
						lockedPriorComms,
						normalizeReferralMoney(rawComm.Abs()),
						tradeNo,
						hourSlot,
						batchHash,
					)
					if clawErr != nil {
						return clawErr
					}
					if remainingAbs.IsPositive() {
						if _, _, offErr := applyMainReferralCrossBucketOffsetTx(
							tx,
							affiliate.Id,
							inviteeUserID,
							remainingAbs.Neg(),
						); offErr != nil {
							return offErr
						}
					}
				}
				return markSettled()
			}
			var effective decimal.Decimal
			var offsetApplied decimal.Decimal
			if rawComm.IsZero() {
				effective = decimal.Zero
			} else if rawComm.IsPositive() && !affiliate.SettlementEnabled {
				// Risk-frozen affiliates must NOT consume cross-bucket PendingNegativeUSD before
				// admin review; otherwise voiding a fraudulent commission would permanently erase debt.
				effective = normalizeReferralMoney(rawComm)
			} else {
				effective, offsetApplied, err = applyMainReferralCrossBucketOffsetTx(
					tx,
					affiliate.Id,
					inviteeUserID,
					rawComm,
				)
				if err != nil {
					return err
				}
				effective = normalizeReferralMoney(effective)
				offsetApplied = normalizeReferralMoney(offsetApplied)
			}
			if !effective.IsPositive() {
				if offsetApplied.IsPositive() {
					offsetRow := &model.ReferralCommission{
						AffiliateId:          affiliate.Id,
						AffiliateUserId:      affiliate.UserId,
						InviteeUserId:        inviteeUserID,
						SourceType:           model.ReferralSourceConsume,
						SourceTradeNo:        tradeNo,
						OrderType:            "consume",
						HourSlot:             hourSlot,
						BaseAmount:           netUSD.Round(8),
						SettlementCurrency:   "USD",
						SettlementFxRate:     decimal.NewFromInt(1),
						SettlementBaseAmount: netUSD.Round(8),
						Rate:                 rateNormalized,
						CommissionAmount:     decimal.Zero,
						OffsetAppliedUSD:     offsetApplied,
						Status:               model.ReferralCommissionStatusClawedBack,
						SettleAt:             now,
						AvailableAt:          now,
					}
					if err := tx.Create(offsetRow).Error; err != nil {
						return err
					}
				}
				return markSettled()
			}
			commission := &model.ReferralCommission{
				AffiliateId:          affiliate.Id,
				AffiliateUserId:      affiliate.UserId,
				InviteeUserId:        inviteeUserID,
				SourceType:           model.ReferralSourceConsume,
				SourceTradeNo:        tradeNo,
				OrderType:            "consume",
				HourSlot:             hourSlot,
				BaseAmount:           netUSD.Round(8),
				SettlementCurrency:   "USD",
				SettlementFxRate:     decimal.NewFromInt(1),
				SettlementBaseAmount: netUSD.Round(8),
				Rate:                 rateNormalized,
				CommissionAmount:     effective,
				OffsetAppliedUSD:     offsetApplied,
			}
			freezeDays := adty_setting.EffectiveReferralFreezeDays()
			if affiliate.SettlementEnabled {
				if freezeDays > 0 {
					commission.Status = model.ReferralCommissionStatusPending
					commission.SettleAt = now + int64(freezeDays)*86400
					commission.AvailableAt = 0
					if err := tx.Create(commission).Error; err != nil {
						return err
					}
					if err := AdjustAccountTx(tx, account, effective, decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
						CommissionId:  commission.Id,
						Type:          "commission_accrue",
						RefType:       model.ReferralSourceConsume,
						RefId:         tradeNo,
						ExternalRefId: fmt.Sprintf("hourly:%s:a%d:u%d:%s", hourSlot, affiliate.Id, inviteeUserID, batchHash),
						Remark:        "hourly consumption commission (frozen)",
					}); err != nil {
						return err
					}
				} else {
					commission.Status = model.ReferralCommissionStatusAvailable
					commission.SettleAt = now
					commission.AvailableAt = now
					if err := tx.Create(commission).Error; err != nil {
						return err
					}
					if err := AdjustAccountTx(tx, account, decimal.Zero, effective, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
						CommissionId:  commission.Id,
						Type:          "commission_settle",
						RefType:       model.ReferralSourceConsume,
						RefId:         tradeNo,
						ExternalRefId: fmt.Sprintf("hourly:%s:a%d:u%d:%s", hourSlot, affiliate.Id, inviteeUserID, batchHash),
						Remark:        "hourly consumption commission",
					}); err != nil {
						return err
					}
				}
			} else {
				commission.Status = model.ReferralCommissionStatusRiskHeld
				commission.SettleAt = now + int64(freezeDays)*86400
				commission.AvailableAt = 0
				if err := tx.Create(commission).Error; err != nil {
					return err
				}
				if err := AdjustAccountTx(tx, account, effective, decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					CommissionId:  commission.Id,
					Type:          "commission_risk_hold",
					RefType:       model.ReferralSourceConsume,
					RefId:         tradeNo,
					ExternalRefId: fmt.Sprintf("hourly-hold:%s:a%d:u%d:%s", hourSlot, affiliate.Id, inviteeUserID, batchHash),
					Remark:        "held pending risk review",
				}); err != nil {
					return err
				}
			}
			if err := markSettled(); err != nil {
				return err
			}
			didSettle = true
			return nil
		})
		if txErr != nil {
			common.SysError(common.LogText("main referral hourly settle user=%d slot=%s: %s", inviteeUserID, hourSlot, txErr.Error()))
			if firstErr == nil {
				firstErr = txErr
			}
			continue
		}
		if didSettle {
			settledCount++
		}
	}
	return settledCount, firstErr
}

// GetAdtyMainReferralPendingNegativeTx returns the cross-bucket PendingNegativeUSD
// total for affiliateID inside tx (optionally acquiring FOR UPDATE locks in
// canonical scope/owner_key order after locking AdtyAccount).
func GetAdtyMainReferralPendingNegativeTx(tx *gorm.DB, affiliateID int, lock bool) (decimal.Decimal, error) {
	return adtyMainReferralPendingNegativeTx(tx, affiliateID, lock)
}

func applyMainReferralCrossBucketOffsetFlexibleTx(tx *gorm.DB, affiliateID, inviteeUserID int, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	if inviteeUserID > 0 {
		return applyMainReferralCrossBucketOffsetTx(tx, affiliateID, inviteeUserID, rawDelta)
	}
	return applyCrossBucketPrefixOffsetTx(
		tx,
		model.AdtyCommissionOffsetScopeMainReferral,
		fmt.Sprintf("mref:%d:0", affiliateID),
		fmt.Sprintf("mref:%d:%%", affiliateID),
		rawDelta,
	)
}

// clawBackUnreleasedMainReferralCommissionsTx claws back negative refund amounts
// against the pair's unreleased pending / risk_held rows in newest-first (id DESC)
// order using rows already locked in id ASC order, keeping AdtyAccount.PendingAmount
// strictly conserved and returning any unabsorbed remainder for adty_commission_offsets.
func clawBackUnreleasedMainReferralCommissionsTx(
	tx *gorm.DB,
	account *model.ReferralCommissionAccount,
	lockedPriorComms []model.ReferralCommission,
	targetAbs decimal.Decimal,
	tradeNo, hourSlot, batchHash string,
) (decimal.Decimal, error) {
	remainingAbs := normalizeReferralMoney(targetAbs)
	if !remainingAbs.IsPositive() || len(lockedPriorComms) == 0 || account == nil {
		return remainingAbs, nil
	}
	for i := len(lockedPriorComms) - 1; i >= 0 && remainingAbs.IsPositive(); i-- {
		pc := lockedPriorComms[i]
		if pc.Status != model.ReferralCommissionStatusPending && pc.Status != model.ReferralCommissionStatusRiskHeld {
			continue
		}
		rowAmt := normalizeReferralMoney(pc.CommissionAmount)
		if !rowAmt.IsPositive() {
			continue
		}
		availPending := normalizeReferralMoney(account.PendingAmount)
		if !availPending.IsPositive() {
			break
		}
		take := normalizeReferralMoney(decimal.Min(remainingAbs, decimal.Min(rowAmt, availPending)))
		if !take.IsPositive() {
			continue
		}
		newAmt := normalizeReferralMoney(rowAmt.Sub(take))
		ledgerType := "commission_clawback_partial"
		if !newAmt.IsPositive() {
			ledgerType = "commission_clawback"
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", pc.Id).Update("status", model.ReferralCommissionStatusClawedBack).Error; err != nil {
				return decimal.Zero, err
			}
		} else {
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", pc.Id).Update("commission_amount", newAmt).Error; err != nil {
				return decimal.Zero, err
			}
		}
		extRef := fmt.Sprintf("hourly-claw:%d:%s:%s", pc.Id, hourSlot, batchHash)
		if len(extRef) > 180 {
			extRef = fmt.Sprintf("hourly-claw:%d:%s", pc.Id, common.Sha1([]byte(hourSlot+":"+batchHash)))
		}
		if err := AdjustAccountTx(tx, account, take.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
			CommissionId:  pc.Id,
			Type:          ledgerType,
			RefType:       model.ReferralSourceConsume,
			RefId:         tradeNo,
			ExternalRefId: extRef,
			Remark:        "hourly consumption refund clawback",
		}); err != nil {
			return decimal.Zero, err
		}
		remainingAbs = normalizeReferralMoney(remainingAbs.Sub(take))
	}
	return remainingAbs, nil
}

// EnsureAdtyReferralCommissionScope enforces target site scope for a platform
// referral commission action (main_referral, or closed-site site_invite for
// global/main-site referral admins).
func EnsureAdtyReferralCommissionScope(siteID *int, commissionID int) error {
	if siteID == nil {
		return nil
	}
	var c model.ReferralCommission
	if err := model.DB.Select("id", "program_kind", "site_id", "affiliate_user_id").Where("id = ?", commissionID).First(&c).Error; err != nil {
		return err
	}
	if c.ProgramKind == model.ReferralProgramSiteInvite {
		if *siteID != 0 {
			return common.NewMessage("No permission to perform this action")
		}
		var site model.AdtySite
		if err := model.DB.Select("id", "status").First(&site, c.SiteId).Error; err != nil {
			return err
		}
		if site.Status != model.AdtySiteStatusClosed {
			return common.NewMessage("Only closed site invite commissions can be managed by platform admins")
		}
		return nil
	}
	if c.ProgramKind != "" && c.ProgramKind != model.ReferralProgramMain {
		return gorm.ErrRecordNotFound
	}
	return EnsureAdtyReferralTargetUserScope(siteID, c.AffiliateUserId)
}

// ReleaseAdminReferralCommissionForActor dispatches platform commission release
// to main_referral (risk_held) or closed-site site_invite (risk_held/pending_coverage).
func ReleaseAdminReferralCommissionForActor(commissionID, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	var peek model.ReferralCommission
	if err := model.DB.Select("id", "program_kind").Where("id = ?", commissionID).First(&peek).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return common.NewMessage("Commission record not found")
		}
		return err
	}
	if peek.ProgramKind == model.ReferralProgramSiteInvite {
		return ReleaseClosedSiteInviteCommissionForActor(int64(commissionID), adminID, actorRole, denyAdminTarget, reason, ip, ua)
	}
	return ReleaseMainReferralRiskHeldCommissionForActor(commissionID, adminID, actorRole, denyAdminTarget, reason, ip, ua)
}

// VoidAdminReferralCommissionForActor dispatches platform commission void
// to main_referral (risk_held) or closed-site site_invite (risk_held/pending_coverage).
func VoidAdminReferralCommissionForActor(commissionID, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	var peek model.ReferralCommission
	if err := model.DB.Select("id", "program_kind").Where("id = ?", commissionID).First(&peek).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return common.NewMessage("Commission record not found")
		}
		return err
	}
	if peek.ProgramKind == model.ReferralProgramSiteInvite {
		return VoidClosedSiteInviteCommissionForActor(int64(commissionID), adminID, actorRole, denyAdminTarget, reason, ip, ua)
	}
	return VoidMainReferralRiskHeldCommissionForActor(commissionID, adminID, actorRole, denyAdminTarget, reason, ip, ua)
}

// ReleaseMainReferralRiskHeldCommission releases one risk-held main-site referral commission into available balance.
func ReleaseMainReferralRiskHeldCommission(commissionID, adminID int, reason, ip, ua string) error {
	return ReleaseMainReferralRiskHeldCommissionForActor(commissionID, adminID, 0, false, reason, ip, ua)
}

// ReleaseMainReferralRiskHeldCommissionForActor enforces target user role hierarchy,
// anti-self-operation, PAT admin-target guards, and restricted fund-write checks (P1-08).
func ReleaseMainReferralRiskHeldCommissionForActor(commissionID, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	now := time.Now().Unix()
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var peek model.ReferralCommission
		if err := tx.Select("id", "affiliate_id", "affiliate_user_id").Where("id = ? AND program_kind IN ('', ?)", commissionID, model.ReferralProgramMain).First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		// Canonical lock order: User -> Affiliate -> Commission -> Account.
		if err := CheckReferralAdminTargetUserTx(tx, peek.AffiliateUserId, adminID, actorRole, denyAdminTarget); err != nil {
			return err
		}
		var affiliate model.ReferralAffiliate
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek.AffiliateId).First(&affiliate).Error; err != nil {
			return err
		}
		if affiliate.UserId != peek.AffiliateUserId {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: affiliate.UserId}); err != nil {
			return err
		}
		var commission model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind IN ('', ?)", commissionID, model.ReferralProgramMain).First(&commission).Error; err != nil {
			return err
		}
		if commission.AffiliateId != affiliate.Id {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		beforeStatus := commission.Status
		if beforeStatus != model.ReferralCommissionStatusRiskHeld && beforeStatus != model.ReferralCommissionStatusPending {
			return common.NewMessage("Only risk-held or matured pending commissions can be released")
		}
		if beforeStatus == model.ReferralCommissionStatusPending && commission.SettleAt > now {
			return common.NewMessage("Commissions in freeze period cannot be released early")
		}
		account, err := lockReferralAccountTx(tx, commission.AffiliateId)
		if err != nil {
			return err
		}
		amount := normalizeReferralMoney(commission.CommissionAmount)
		effective := decimal.Zero
		offsetApplied := decimal.Zero
		if amount.IsPositive() {
			var offErr error
			effective, offsetApplied, offErr = applyMainReferralCrossBucketOffsetFlexibleTx(tx, affiliate.Id, commission.InviteeUserId, amount)
			if offErr != nil {
				return offErr
			}
			effective = normalizeReferralMoney(effective)
			offsetApplied = normalizeReferralMoney(amount.Sub(effective))
		}
		remark := strings.TrimSpace(reason)
		if remark == "" {
			remark = "risk-held commission released"
		}
		refType := commission.SourceType
		if refType == "" {
			refType = model.ReferralSourceConsume
		}
		var finalStatus string
		var updates map[string]any
		if amount.IsPositive() && !effective.IsPositive() {
			finalStatus = model.ReferralCommissionStatusClawedBack
			updates = map[string]any{
				"status":             finalStatus,
				"offset_applied_usd": normalizeReferralMoney(commission.OffsetAppliedUSD.Add(offsetApplied)),
				"settle_at":          now,
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(updates).Error; err != nil {
				return err
			}
			if err := AdjustAccountTx(tx, account, amount.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
				CommissionId:  commission.Id,
				Type:          "commission_risk_release",
				RefType:       refType,
				RefId:         commission.SourceTradeNo,
				ExternalRefId: fmt.Sprintf("risk-release:%d", commission.Id),
				Remark:        truncateText(remark, 1000),
				Operator:      fmt.Sprint(adminID),
			}); err != nil {
				return err
			}
		} else if commission.SettleAt > now {
			// P2-04: Unexpired freeze period — move risk_held into pending while
			// preserving its original SettleAt and keeping PendingAmount conserved.
			finalStatus = model.ReferralCommissionStatusPending
			updates = map[string]any{
				"status": finalStatus,
			}
			if offsetApplied.IsPositive() {
				updates["commission_amount"] = effective
				updates["offset_applied_usd"] = normalizeReferralMoney(commission.OffsetAppliedUSD.Add(offsetApplied))
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(updates).Error; err != nil {
				return err
			}
			if offsetApplied.IsPositive() {
				if err := AdjustAccountTx(tx, account, offsetApplied.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					CommissionId:  commission.Id,
					Type:          "commission_risk_release",
					RefType:       refType,
					RefId:         commission.SourceTradeNo,
					ExternalRefId: fmt.Sprintf("risk-release-offset:%d", commission.Id),
					Remark:        truncateText(remark, 1000),
					Operator:      fmt.Sprint(adminID),
				}); err != nil {
					return err
				}
			}
		} else {
			finalStatus = model.ReferralCommissionStatusAvailable
			updates = map[string]any{
				"status":       finalStatus,
				"settle_at":    now,
				"available_at": now,
			}
			if offsetApplied.IsPositive() {
				updates["commission_amount"] = effective
				updates["offset_applied_usd"] = normalizeReferralMoney(commission.OffsetAppliedUSD.Add(offsetApplied))
			}
			if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Updates(updates).Error; err != nil {
				return err
			}
			if amount.IsPositive() {
				if err := AdjustAccountTx(tx, account, amount.Neg(), effective, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
					CommissionId:  commission.Id,
					Type:          "commission_risk_release",
					RefType:       refType,
					RefId:         commission.SourceTradeNo,
					ExternalRefId: fmt.Sprintf("risk-release:%d", commission.Id),
					Remark:        truncateText(remark, 1000),
					Operator:      fmt.Sprint(adminID),
				}); err != nil {
					return err
				}
			}
		}
		return recordReferralAuditTx(
			tx, "commission_risk_release", affiliate.UserId, affiliate.Id, adminID, reason, ip, ua,
			map[string]any{"commission_id": commission.Id, "status": beforeStatus, "amount": amount.String()},
			map[string]any{"commission_id": commission.Id, "status": finalStatus, "amount": effective.String(), "offset_applied": offsetApplied.String()},
		)
	})
}

// VoidMainReferralRiskHeldCommission voids one risk-held main-site referral commission and deducts pending balance.
func VoidMainReferralRiskHeldCommission(commissionID, adminID int, reason, ip, ua string) error {
	return VoidMainReferralRiskHeldCommissionForActor(commissionID, adminID, 0, false, reason, ip, ua)
}

// VoidMainReferralRiskHeldCommissionForActor enforces target user role hierarchy,
// anti-self-operation, PAT admin-target guards, and restricted fund-write checks (P1-08).
func VoidMainReferralRiskHeldCommissionForActor(commissionID, adminID, actorRole int, denyAdminTarget bool, reason, ip, ua string) error {
	if commissionID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var peek model.ReferralCommission
		if err := tx.Select("id", "affiliate_id", "affiliate_user_id").Where("id = ? AND program_kind IN ('', ?)", commissionID, model.ReferralProgramMain).First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return common.NewMessage("Commission record not found")
			}
			return err
		}
		// Canonical lock order: User -> Affiliate -> Commission -> Account.
		if err := CheckReferralAdminTargetUserTx(tx, peek.AffiliateUserId, adminID, actorRole, denyAdminTarget); err != nil {
			return err
		}
		var affiliate model.ReferralAffiliate
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek.AffiliateId).First(&affiliate).Error; err != nil {
			return err
		}
		if affiliate.UserId != peek.AffiliateUserId {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: affiliate.UserId}); err != nil {
			return err
		}
		var commission model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND program_kind IN ('', ?)", commissionID, model.ReferralProgramMain).First(&commission).Error; err != nil {
			return err
		}
		if commission.AffiliateId != affiliate.Id {
			return common.NewMessage("Commission state changed concurrently, please retry")
		}
		if commission.Status != model.ReferralCommissionStatusRiskHeld {
			return common.NewMessage("Only risk-held commissions can be voided")
		}
		account, err := lockReferralAccountTx(tx, commission.AffiliateId)
		if err != nil {
			return err
		}
		amount := normalizeReferralMoney(commission.CommissionAmount)
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("status", model.ReferralCommissionStatusVoid).Error; err != nil {
			return err
		}
		remark := strings.TrimSpace(reason)
		if remark == "" {
			remark = "risk-held commission voided"
		}
		refType := commission.SourceType
		if refType == "" {
			refType = model.ReferralSourceConsume
		}
		if amount.IsPositive() {
			if err := AdjustAccountTx(tx, account, amount.Neg(), decimal.Zero, decimal.Zero, decimal.Zero, model.ReferralCommissionLedger{
				CommissionId:  commission.Id,
				Type:          "commission_risk_void",
				RefType:       refType,
				RefId:         commission.SourceTradeNo,
				ExternalRefId: fmt.Sprintf("risk-void:%d", commission.Id),
				Remark:        truncateText(remark, 1000),
				Operator:      fmt.Sprint(adminID),
			}); err != nil {
				return err
			}
		}
		return recordReferralAuditTx(
			tx, "commission_risk_void", affiliate.UserId, affiliate.Id, adminID, reason, ip, ua,
			map[string]any{"commission_id": commission.Id, "status": model.ReferralCommissionStatusRiskHeld, "amount": amount.String()},
			map[string]any{"commission_id": commission.Id, "status": model.ReferralCommissionStatusVoid, "amount": amount.String()},
		)
	})
}
