package service

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func initGiftFulfillmentHooks() {
	model.AdtyPrepareTopUpGiftOnCreditTx = prepareTopUpGiftOnCreditTx
	model.AdtyAfterTopUpCreditCommitted = notifyPendingGiftFulfillmentAfterCredit
	model.AdtyAfterBonusSpentTx = applySiteGiftSpendOnBonusTx
	model.AdtyAfterBonusReleasedTx = releaseSiteGiftGuaranteeOnBonusReductionTx
	model.AdtyAfterBonusRefundedTx = reverseSiteGiftSpendOnBonusTx
	model.AdtyBeforeExpireReleaseTx = confirmTopUpUnpaidBeforeExpireTx
}

// effectiveSiteGiftBasisTx returns the actual granted site gift USD and quota
// basis for refund guarantee release and daily bonus reversal (R6-019). For
// deferred gifts shrunk by an earlier partial refund before fulfillment, it uses
// the fulfilled AdtyGiftFulfillment row rather than the unshrunk order fields.
func effectiveSiteGiftBasisTx(tx *gorm.DB, ext *model.PaymentOrder) (decimal.Decimal, int64, error) {
	siteBonus := adtyBonusUSDForSite(ext)
	totalBonusQuota, err := siteGiftBonusQuota(ext)
	if err != nil {
		return decimal.Zero, 0, err
	}
	if tx != nil && ext != nil && ext.GiftFulfillmentStatus == model.AdtyGiftFulfillmentFulfilled {
		hasGiftTable, err := model.AdtyTableExists(tx, &model.AdtyGiftFulfillment{})
		if err != nil {
			return decimal.Zero, 0, err
		}
		if hasGiftTable {
			var row model.AdtyGiftFulfillment
			if err := tx.Where("trade_no = ? AND status = ?", ext.TradeNo, model.AdtyGiftFulfillmentFulfilled).Limit(1).Find(&row).Error; err != nil {
				return decimal.Zero, 0, err
			}
			if row.Id > 0 && row.BonusUSD.IsPositive() && row.BonusQuota > 0 {
				return row.BonusUSD, row.BonusQuota, nil
			}
		}
	}
	return siteBonus, totalBonusQuota, nil
}

// releaseUnusedSiteGiftGuaranteeTx releases the unused portion of a paid
// order's site-gift guarantee back to the original earning and/or margin
// wallets. The unused amount follows the official reclaim: site gift ×
// min(G, R) ÷ G. A full reclaim clears any remaining net hold, including a
// hold re-acquired after cancel or expiry. Idempotent for one official refund.
func releaseUnusedSiteGiftGuaranteeTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	if tx == nil || ext == nil || ext.SiteId <= 0 {
		return nil
	}
	siteBonus, totalBonusQuota, err := effectiveSiteGiftBasisTx(tx, ext)
	if err != nil {
		return err
	}
	hasRows, _, cumReclaimed, err := adtyCompletedManualRefundBonusStatsTx(tx, ext)
	if err != nil {
		return err
	}
	var bonusBatchCount int64
	var remainingBonusQuota int64
	hasFundBatchTable, err := model.AdtyTableExists(tx, &model.AdtyFundBatch{})
	if err != nil {
		return err
	}
	if hasFundBatchTable {
		if err := tx.Model(&model.AdtyFundBatch{}).
			Where("user_id = ? AND source = ? AND kind = ?", ext.UserId, ext.TradeNo, "bonus").
			Count(&bonusBatchCount).Error; err != nil {
			return err
		}
		if bonusBatchCount > 0 {
			if err := tx.Model(&model.AdtyFundBatch{}).
				Where("user_id = ? AND source = ? AND kind = ?", ext.UserId, ext.TradeNo, "bonus").
				Select("COALESCE(SUM(remaining), 0)").
				Scan(&remainingBonusQuota).Error; err != nil {
				return err
			}
		}
	}
	bonusBatchDepleted := bonusBatchCount > 0 && remainingBonusQuota <= 0
	var unusedUSD decimal.Decimal
	var key string
	var reclaimedForCancel int64
	var denomForCancel int64
	var fullRelease bool
	if hasRows {
		denom := totalBonusQuota
		if denom <= 0 {
			denom = cumReclaimed
		}
		denomForCancel = denom
		reclaimedForCancel = cumReclaimed
		if !siteBonus.IsPositive() || cumReclaimed <= 0 {
			return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, reclaimedForCancel, denomForCancel)
		}
		cumTarget := adtyProportionalGiftUSD(siteBonus, cumReclaimed, denom)
		var ledgers []model.AdtySiteWalletLedger
		if err := tx.Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ? AND idempotency_key LIKE ?",
			ext.SiteId, "topup", ext.TradeNo, "gift_release", "%:refund-release").Find(&ledgers).Error; err != nil {
			return err
		}
		alreadyReleased := decimal.Zero
		for _, l := range ledgers {
			if l.HoldDelta.IsNegative() {
				alreadyReleased = alreadyReleased.Add(l.HoldDelta.Neg())
			}
		}
		unusedUSD = cumTarget.Sub(alreadyReleased)
		key = "gift:" + ext.TradeNo + ":refund-" + strconv.FormatInt(cumReclaimed, 10)
		fullRelease = (totalBonusQuota > 0 && cumReclaimed >= totalBonusQuota) || bonusBatchDepleted
	} else {
		bonusQuota := ext.RefundBonusQuota
		if bonusQuota <= 0 {
			return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, 0, totalBonusQuota)
		}
		denom := totalBonusQuota
		if denom <= 0 {
			denom = bonusQuota
		}
		reclaimed := min(denom, min(bonusQuota, max(ext.RefundDeductedQuota, 0)))
		reclaimedForCancel = reclaimed
		denomForCancel = denom
		if !siteBonus.IsPositive() || reclaimed <= 0 {
			return nil
		}
		unusedUSD = adtyProportionalGiftUSD(siteBonus, reclaimed, denom)
		key = "gift:" + ext.TradeNo
		fullRelease = reclaimed == denom || bonusBatchDepleted
	}
	if !unusedUSD.IsPositive() && !fullRelease {
		return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, reclaimedForCancel, denomForCancel)
	}
	heldEarning, heldMargin, err := netGiftHoldByKindTx(tx, ext.SiteId, ext.TradeNo)
	if err != nil {
		return err
	}
	held := heldEarning.Add(heldMargin)
	if !held.IsPositive() {
		return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, reclaimedForCancel, denomForCancel)
	}
	toRelease := unusedUSD
	if toRelease.GreaterThan(held) || fullRelease {
		toRelease = held
	}
	if !toRelease.IsPositive() {
		return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, reclaimedForCancel, denomForCancel)
	}
	relEarning := decimal.Zero
	if held.IsPositive() && heldEarning.IsPositive() {
		relEarning = toRelease.Mul(heldEarning).Div(held).RoundFloor(8)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	relMargin := toRelease.Sub(relEarning)
	if relMargin.GreaterThan(heldMargin) {
		relMargin = heldMargin
		relEarning = toRelease.Sub(relMargin)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	already, err := adtyWalletIdempotencyExists(tx, key+":earn:refund-release", key+":margin:refund-release")
	if err != nil {
		return err
	}
	// R6-018: Ensure canonical earnings -> margin lock order even for margin-only reserves.
	if relMargin.IsPositive() && !relEarning.IsPositive() {
		hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
		if err != nil {
			return err
		}
		if hasWalletTable {
			var prelockEarnings model.AdtySiteWallet
			if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", ext.SiteId, model.AdtySiteWalletEarnings).Limit(1).Find(&prelockEarnings).Error; err != nil {
				return err
			}
		}
	}
	if relEarning.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_release", RefType: "topup", RefID: ext.TradeNo, IdempotencyKey: key + ":earn:refund-release",
			HoldDelta: relEarning.Neg(),
		}); err != nil {
			return err
		}
	}
	if relMargin.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_release", RefType: "topup", RefID: ext.TradeNo, IdempotencyKey: key + ":margin:refund-release",
			HoldDelta: relMargin.Neg(),
		}); err != nil {
			return err
		}
	}
	if !already && (relEarning.IsPositive() || relMargin.IsPositive()) {
		if _, err := appendAdtyGiftOfficialAuditTx(tx, ext.UserId, ext.SiteId, ext.TradeNo, "adty.gift.release", "unused gift guarantee released on refund",
			map[string]any{"earning": heldEarning.String(), "margin": heldMargin.String()},
			map[string]any{
				"trade_no": ext.TradeNo, "earning": relEarning.String(), "margin": relMargin.String(),
				"phase": "refund",
			}); err != nil {
			return err
		}
	}
	return cancelPendingGiftFulfillmentOnFullRefundTx(tx, ext, reclaimedForCancel, denomForCancel)
}

func netGiftHoldByKindTx(tx *gorm.DB, siteID int, tradeNo string) (earning, margin decimal.Decimal, err error) {
	var rows []model.AdtySiteWalletLedger
	if err = tx.Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type IN ?",
		siteID, "topup", tradeNo, adtyGiftNetHoldTypes()).
		Find(&rows).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	for _, row := range rows {
		switch row.WalletKind {
		case model.AdtySiteWalletEarnings:
			earning = earning.Add(row.HoldDelta)
		case model.AdtySiteWalletMargin:
			margin = margin.Add(row.HoldDelta)
		}
	}
	if earning.IsNegative() {
		earning = decimal.Zero
	}
	if margin.IsNegative() {
		margin = decimal.Zero
	}
	return earning, margin, nil
}

func cancelPendingGiftFulfillmentOnFullRefundTx(tx *gorm.DB, ext *model.PaymentOrder, reclaimed, bonusQuota int64) error {
	if ext == nil {
		return nil
	}
	fullPrincipal := ext.FaceQuota() > 0 && ext.RefundQuota >= ext.FaceQuota()
	fullGift := bonusQuota > 0 && reclaimed >= bonusQuota
	if !fullPrincipal && !fullGift {
		if ext.FaceQuota() <= 0 || ext.RefundQuota <= 0 {
			return nil
		}
		hasGiftTable, err := model.AdtyTableExists(tx, &model.AdtyGiftFulfillment{})
		if err != nil {
			return err
		}
		if !hasGiftTable {
			return nil
		}
		var row model.AdtyGiftFulfillment
		if err := model.AdtyLockForUpdate(tx).
			Where("trade_no = ? AND status IN ?", ext.TradeNo, []string{model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview}).
			Limit(1).Find(&row).Error; err != nil {
			return err
		}
		if row.Id == 0 {
			return nil
		}
		// R4-015: Support main-site (SiteId == 0) pending_review bonus shrinkage on partial refund.
		origBonusUSD := adtyBonusUSDForSite(ext)
		if ext.SiteId <= 0 {
			origBonusUSD = decimal.Max(ext.BonusUSD, decimal.Zero)
		}
		refundedUSD := decimal.NewFromInt(ext.RefundQuota).Div(common.QuotaPerUnitDecimal())
		reclaimedUSD := model.CumulativeGiftReclaim(origBonusUSD, ext.FaceUSD, decimal.Zero, refundedUSD)
		shrunkUSD := origBonusUSD.Sub(reclaimedUSD)
		if shrunkUSD.IsNegative() {
			shrunkUSD = decimal.Zero
		}
		shrunkQuotaDec, err := common.WalletQuotaFromDecimalStrict(shrunkUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
		if err != nil {
			return err
		}
		shrunkQuota := int64(shrunkQuotaDec)
		if shrunkQuota <= 0 || !shrunkUSD.IsPositive() {
			if err := tx.Model(&model.AdtyGiftFulfillment{}).
				Where("id = ?", row.Id).
				Updates(map[string]any{"status": model.AdtyGiftFulfillmentCanceled, "reason": "partial refund left no remaining gift"}).Error; err != nil {
				return err
			}
			ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentCanceled
			return tx.Model(&model.PaymentOrder{}).
				Where("id = ?", ext.Id).
				Update("gift_fulfillment_status", model.AdtyGiftFulfillmentCanceled).Error
		}
		if shrunkUSD.LessThan(row.BonusUSD) || shrunkQuota < row.BonusQuota {
			history := adtyGiftFulfillmentHistory(row.History, map[string]any{
				"at":           time.Now().Unix(),
				"action":       "shrunk_on_partial_refund",
				"bonus_usd":    shrunkUSD.String(),
				"bonus_quota":  shrunkQuota,
				"refund_quota": ext.RefundQuota,
			})
			return tx.Model(&model.AdtyGiftFulfillment{}).Where("id = ?", row.Id).Updates(map[string]any{
				"bonus_usd":   shrunkUSD,
				"bonus_quota": shrunkQuota,
				"history":     history,
			}).Error
		}
		return nil
	}
	res := tx.Model(&model.AdtyGiftFulfillment{}).
		Where("trade_no = ? AND status IN ?", ext.TradeNo, []string{model.AdtyGiftFulfillmentPending, model.AdtyGiftFulfillmentPendingReview}).
		Updates(map[string]any{"status": model.AdtyGiftFulfillmentCanceled, "reason": "full refund cancelled pending fulfillment"})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return nil
	}
	if err := tx.Model(&model.PaymentOrder{}).Where("id = ?", ext.Id).Update("gift_fulfillment_status", model.AdtyGiftFulfillmentCanceled).Error; err != nil {
		return err
	}
	ext.GiftFulfillmentStatus = model.AdtyGiftFulfillmentCanceled
	return nil
}

// preLockGiftSpendSiteWalletsTx locks all involved site earnings wallets in site_id ASC
// order followed by all involved site margin wallets in site_id ASC order (R6-008).
func preLockGiftSpendSiteWalletsTx(tx *gorm.DB, userID int, items []model.AdtyBonusSpend) error {
	if tx == nil || userID <= 0 || len(items) == 0 {
		return nil
	}
	hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
	if err != nil {
		return err
	}
	if !hasWalletTable {
		return nil
	}
	sources := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.Source == "" {
			continue
		}
		if _, ok := seen[item.Source]; !ok {
			seen[item.Source] = struct{}{}
			sources = append(sources, item.Source)
		}
	}
	if len(sources) == 0 {
		return nil
	}
	var siteIDs []int
	if err := tx.Model(&model.PaymentOrder{}).
		Distinct("site_id").
		Where("user_id = ? AND trade_no IN ? AND site_id > 0", userID, sources).
		Pluck("site_id", &siteIDs).Error; err != nil {
		return err
	}
	if len(siteIDs) == 0 {
		return nil
	}
	sort.Ints(siteIDs)
	var locked []model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).
		Where("site_id IN ? AND kind = ?", siteIDs, model.AdtySiteWalletEarnings).
		Order("site_id ASC").
		Find(&locked).Error; err != nil {
		return err
	}
	return model.AdtyLockForUpdate(tx).
		Where("site_id IN ? AND kind = ?", siteIDs, model.AdtySiteWalletMargin).
		Order("site_id ASC").
		Find(&locked).Error
}

func applySiteGiftSpendOnBonusTx(tx *gorm.DB, userID int, spends []model.AdtyBonusSpend) error {
	if err := preLockGiftSpendSiteWalletsTx(tx, userID, spends); err != nil {
		return err
	}
	for _, spend := range spends {
		if err := applySiteGiftSpendForSourceTx(tx, userID, spend.Source, spend.Quota, spend.OriginalOperation); err != nil {
			return err
		}
	}
	return nil
}

func applySiteGiftSpendForSourceTx(tx *gorm.DB, userID int, tradeNo string, takenQuota int64, operations ...string) error {
	if tx == nil || userID <= 0 || tradeNo == "" || takenQuota <= 0 {
		return nil
	}
	var ext model.PaymentOrder
	if err := tx.Where("trade_no = ? AND user_id = ?", tradeNo, userID).Limit(1).Find(&ext).Error; err != nil {
		return err
	}
	if ext.Id == 0 || ext.SiteId <= 0 {
		return nil
	}
	if ext.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPending || ext.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPendingReview {
		return nil
	}
	bonus, siteQuota, err := effectiveSiteGiftBasisTx(tx, &ext)
	if err != nil || !bonus.IsPositive() || siteQuota <= 0 {
		return err
	}
	heldEarning, heldMargin, err := netGiftHoldByKindTx(tx, ext.SiteId, ext.TradeNo)
	if err != nil {
		return err
	}
	held := heldEarning.Add(heldMargin)
	if !held.IsPositive() {
		return nil
	}
	var remaining int64
	if err := tx.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ?", userID, tradeNo, "bonus").
		Select("COALESCE(SUM(remaining),0)").Scan(&remaining).Error; err != nil {
		return err
	}
	toSpend := bonus.Mul(decimal.NewFromInt(takenQuota)).Div(decimal.NewFromInt(siteQuota)).RoundFloor(8)
	if remaining <= 0 || toSpend.GreaterThan(held) {
		toSpend = held
	}
	if !toSpend.IsPositive() {
		return nil
	}
	relEarning := decimal.Zero
	if heldEarning.IsPositive() {
		relEarning = toSpend.Mul(heldEarning).Div(held).RoundFloor(8)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	relMargin := toSpend.Sub(relEarning)
	if relMargin.GreaterThan(heldMargin) {
		relMargin = heldMargin
		relEarning = toSpend.Sub(relMargin)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	var spentAfter int64
	if err := tx.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ?", userID, tradeNo, "bonus").
		Select("COALESCE(SUM(original - remaining),0)").Scan(&spentAfter).Error; err != nil {
		return err
	}
	var priorRefunds int64
	if err := tx.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ? AND delta > 0", ext.SiteId, "topup", tradeNo, "gift_spend").
		Count(&priorRefunds).Error; err != nil {
		return err
	}
	key := "gift:" + tradeNo + ":spend:" + strconv.FormatInt(spentAfter, 10)
	if priorRefunds > 0 {
		key += ":r" + strconv.FormatInt(priorRefunds, 10)
	}
	already, err := adtyWalletIdempotencyExists(tx, key+":earn", key+":margin")
	if err != nil {
		return err
	}
	originalOperation := ""
	var quotaDelta int64
	if len(operations) > 0 {
		originalOperation = operations[0]
		if originalOperation != "" {
			quotaDelta = -takenQuota
		}
	}
	if relEarning.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, relEarning.Neg(), AdtySiteWalletChange{
			Type: "gift_spend", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":earn",
			HoldDelta: relEarning.Neg(), AllowOperatingShortfallReview: true,
			GiftOperationID: originalOperation, GiftQuotaDelta: quotaDelta,
		}); err != nil {
			return err
		}
		quotaDelta = 0
	}
	if relMargin.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, relMargin.Neg(), AdtySiteWalletChange{
			Type: "gift_spend", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":margin",
			HoldDelta: relMargin.Neg(), AllowOperatingShortfallReview: true,
			GiftOperationID: originalOperation, GiftQuotaDelta: quotaDelta,
		}); err != nil {
			return err
		}
		if !already {
			scheduleAdtySiteAutoTierRefreshAfterTx(tx, ext.SiteId)
		}
	}
	if !already && (relEarning.IsPositive() || relMargin.IsPositive()) {
		if _, err := appendAdtyGiftOfficialAuditTx(tx, userID, ext.SiteId, tradeNo, "adty.gift.spend", "",
			map[string]any{"earning": heldEarning.String(), "margin": heldMargin.String()},
			map[string]any{
				"trade_no": tradeNo, "earning": relEarning.String(), "margin": relMargin.String(),
				"taken_quota": takenQuota,
			}); err != nil {
			return err
		}
	}
	return nil
}

func releaseSiteGiftGuaranteeOnBonusReductionTx(tx *gorm.DB, userID int, releases []model.AdtyBonusSpend) error {
	if err := preLockGiftSpendSiteWalletsTx(tx, userID, releases); err != nil {
		return err
	}
	for _, item := range releases {
		if err := releaseSiteGiftGuaranteeForSourceTx(tx, userID, item.Source, item.Quota); err != nil {
			return err
		}
	}
	return nil
}

func releaseSiteGiftGuaranteeForSourceTx(tx *gorm.DB, userID int, tradeNo string, reducedQuota int64) error {
	if tx == nil || userID <= 0 || tradeNo == "" || reducedQuota <= 0 {
		return nil
	}
	var ext model.PaymentOrder
	if err := tx.Where("trade_no = ? AND user_id = ?", tradeNo, userID).Limit(1).Find(&ext).Error; err != nil {
		return err
	}
	if ext.Id == 0 || ext.SiteId <= 0 {
		return nil
	}
	if ext.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPending || ext.GiftFulfillmentStatus == model.AdtyGiftFulfillmentPendingReview {
		return nil
	}
	bonus, siteQuota, err := effectiveSiteGiftBasisTx(tx, &ext)
	if err != nil || !bonus.IsPositive() || siteQuota <= 0 {
		return err
	}
	heldEarning, heldMargin, err := netGiftHoldByKindTx(tx, ext.SiteId, ext.TradeNo)
	if err != nil {
		return err
	}
	held := heldEarning.Add(heldMargin)
	if !held.IsPositive() {
		return nil
	}
	var remaining int64
	if err := tx.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ?", userID, tradeNo, model.AdtyFundBatchKindBonus).
		Select("COALESCE(SUM(remaining),0)").Scan(&remaining).Error; err != nil {
		return err
	}
	toRelease := bonus.Mul(decimal.NewFromInt(reducedQuota)).Div(decimal.NewFromInt(siteQuota)).RoundFloor(8)
	if remaining <= 0 || toRelease.GreaterThan(held) {
		toRelease = held
	}
	if !toRelease.IsPositive() {
		return nil
	}
	relEarning := decimal.Zero
	if heldEarning.IsPositive() {
		relEarning = toRelease.Mul(heldEarning).Div(held).RoundFloor(8)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	relMargin := toRelease.Sub(relEarning)
	if relMargin.GreaterThan(heldMargin) {
		relMargin = heldMargin
		relEarning = toRelease.Sub(relMargin)
		if relEarning.GreaterThan(heldEarning) {
			relEarning = heldEarning
		}
	}
	var spentAfter int64
	if err := tx.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ?", userID, tradeNo, model.AdtyFundBatchKindBonus).
		Select("COALESCE(SUM(original - remaining),0)").Scan(&spentAfter).Error; err != nil {
		return err
	}
	var priorReleases int64
	if err := tx.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ?", ext.SiteId, "topup", tradeNo, "gift_release").
		Count(&priorReleases).Error; err != nil {
		return err
	}
	key := "gift:" + tradeNo + ":adjust-release:" + strconv.FormatInt(spentAfter, 10) + ":n" + strconv.FormatInt(priorReleases, 10)
	already, err := adtyWalletIdempotencyExists(tx, key+":earn", key+":margin")
	if err != nil {
		return err
	}
	if relEarning.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_release", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":earn",
			HoldDelta: relEarning.Neg(),
		}); err != nil {
			return err
		}
	}
	if relMargin.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_release", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":margin",
			HoldDelta: relMargin.Neg(),
		}); err != nil {
			return err
		}
	}
	if !already && (relEarning.IsPositive() || relMargin.IsPositive()) {
		releasedUSD := relEarning.Add(relMargin)
		if releasedUSD.IsPositive() {
			hasDailyTable, err := model.AdtyTableExists(tx, &model.AdtySiteEarningDaily{})
			if err != nil {
				return err
			}
			if hasDailyTable {
				bizLoc, err := model.AdtyBusinessLocationStrict(tx)
				if err != nil {
					return err
				}
				day := time.Now().In(bizLoc).Format("2006-01-02")
				if err := upsertAdtySiteEarningTx(tx, day, adtySiteEarningEntry{
					SiteId: ext.SiteId, SiteOwnerUserId: ext.SiteOwnerUserId, UserId: userID,
					Kind: model.AdtySiteEarningBonusReversal, Earning: releasedUSD,
				}); err != nil {
					return err
				}
			}
		}
		if _, err := appendAdtyGiftOfficialAuditTx(tx, userID, ext.SiteId, tradeNo, "adty.gift.release", "unused gift guarantee released on bonus reduction",
			map[string]any{"earning": heldEarning.String(), "margin": heldMargin.String()},
			map[string]any{
				"trade_no": tradeNo, "earning": relEarning.String(), "margin": relMargin.String(),
				"reduced_quota": reducedQuota, "phase": "adjustment_release",
			}); err != nil {
			return err
		}
	}
	return nil
}

// reverseSiteGiftSpendOnBonusTx mirrors applySiteGiftSpendOnBonusTx when a settled
// non-expiring bonus share is reversed by a task/Realtime settlement refund (R3-004).
func reverseSiteGiftSpendOnBonusTx(tx *gorm.DB, userID int, operationKey string, refunds []model.AdtyBonusSpend) error {
	if err := preLockGiftSpendSiteWalletsTx(tx, userID, refunds); err != nil {
		return err
	}
	for _, item := range refunds {
		if err := reverseSiteGiftSpendForSourceTx(tx, userID, operationKey, item.Source, item.Quota, item.OriginalOperation); err != nil {
			return err
		}
	}
	return nil
}

func reverseSiteGiftSpendForSourceTx(tx *gorm.DB, userID int, operationKey, tradeNo string, refundedQuota int64, operations ...string) error {
	if tx == nil || userID <= 0 || tradeNo == "" || refundedQuota <= 0 {
		return nil
	}
	var ext model.PaymentOrder
	if err := tx.Where("trade_no = ? AND user_id = ?", tradeNo, userID).Limit(1).Find(&ext).Error; err != nil {
		return err
	}
	if ext.Id == 0 || ext.SiteId <= 0 {
		return nil
	}
	bonus, siteQuota, err := effectiveSiteGiftBasisTx(tx, &ext)
	if err != nil || !bonus.IsPositive() || siteQuota <= 0 {
		return err
	}
	var rows []model.AdtySiteWalletLedger
	if err := tx.Where("site_id = ? AND ref_type = ? AND ref_id = ? AND type = ?", ext.SiteId, "topup", tradeNo, "gift_spend").
		Find(&rows).Error; err != nil {
		return err
	}
	originalOperation := ""
	if len(operations) > 0 {
		originalOperation = operations[0]
	}
	// Only complete attribution proves which wallet and margin cycle funded
	// this consumption. Old/mixed-version rows may still restore the source's
	// guarantee, but must not release another operation's current-cycle usage.
	attributed := false
	var operationRemaining int64
	if originalOperation != "" {
		var matched []model.AdtySiteWalletLedger
		var knownQuota int64
		for _, row := range rows {
			if row.GiftOperationID == originalOperation {
				matched = append(matched, row)
				knownQuota -= row.GiftQuotaDelta
			}
		}
		if err := tx.Model(&model.AdtyFundAllocation{}).
			Where("user_id = ? AND operation_id = ? AND source = ? AND kind = ?", userID, originalOperation, tradeNo, "bonus").
			Select("COALESCE(SUM(settled),0)").Scan(&operationRemaining).Error; err != nil {
			return err
		}
		if knownQuota > 0 && knownQuota == operationRemaining+refundedQuota {
			rows, attributed = matched, true
		}
	}
	spentEarning := decimal.Zero
	spentMargin := decimal.Zero
	for _, row := range rows {
		switch row.WalletKind {
		case model.AdtySiteWalletEarnings:
			spentEarning = spentEarning.Add(row.Delta.Neg())
		case model.AdtySiteWalletMargin:
			spentMargin = spentMargin.Add(row.Delta.Neg())
		}
	}
	if spentEarning.IsNegative() {
		spentEarning = decimal.Zero
	}
	if spentMargin.IsNegative() {
		spentMargin = decimal.Zero
	}
	totalSpent := spentEarning.Add(spentMargin)
	if !totalSpent.IsPositive() {
		return nil
	}
	netSpentQuota := operationRemaining
	if !attributed {
		if err := tx.Model(&model.AdtyFundBatch{}).
			Where("user_id = ? AND source = ? AND kind = ?", userID, tradeNo, "bonus").
			Select("COALESCE(SUM(original - remaining),0)").Scan(&netSpentQuota).Error; err != nil {
			return err
		}
	}
	toRestore := bonus.Mul(decimal.NewFromInt(refundedQuota)).Div(decimal.NewFromInt(siteQuota)).RoundFloor(8)
	if netSpentQuota <= 0 || toRestore.GreaterThan(totalSpent) {
		toRestore = totalSpent
	}
	if !toRestore.IsPositive() {
		return nil
	}
	restEarning := decimal.Zero
	if spentEarning.IsPositive() {
		restEarning = toRestore.Mul(spentEarning).Div(totalSpent).RoundFloor(8)
		if restEarning.GreaterThan(spentEarning) {
			restEarning = spentEarning
		}
	}
	restMargin := toRestore.Sub(restEarning)
	if restMargin.GreaterThan(spentMargin) {
		restMargin = spentMargin
		restEarning = toRestore.Sub(restMargin)
		if restEarning.GreaterThan(spentEarning) {
			restEarning = spentEarning
		}
	}
	identity := tradeNo + "|" + operationKey
	if originalOperation != "" {
		identity += "|" + originalOperation
	}
	sum := sha256.Sum256([]byte(identity))
	key := "gift-rev:" + hex.EncodeToString(sum[:12])
	already, err := adtyWalletIdempotencyExists(tx, key+":earn", key+":margin")
	if err != nil {
		return err
	}
	if already {
		return nil
	}
	ledgerOperation := ""
	var quotaDelta int64
	if attributed {
		ledgerOperation, quotaDelta = originalOperation, refundedQuota
	}
	if restEarning.IsPositive() {
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletEarnings, restEarning, AdtySiteWalletChange{
			Type: "gift_spend", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":earn",
			HoldDelta: restEarning, AllowOverdraft: true, AllowOperatingShortfallReview: true,
			GiftOperationID: ledgerOperation, GiftQuotaDelta: quotaDelta,
		}); err != nil {
			return err
		}
		quotaDelta = 0
	}
	if restMargin.IsPositive() {
		if !restEarning.IsPositive() {
			if err := preLockAdtySiteWalletsTx(tx, ext.SiteId, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
		}
		var releaseCycleUsed decimal.Decimal
		var marginWallet model.AdtySiteWallet
		mLookup := model.AdtyLockForUpdate(tx).Select("id", "cycle_number").
			Where("site_id = ? AND kind = ?", ext.SiteId, model.AdtySiteWalletMargin).
			Limit(1).Find(&marginWallet)
		if mLookup.Error != nil {
			return mLookup.Error
		}
		if attributed && mLookup.RowsAffected > 0 && marginWallet.CycleNumber > 0 {
			sameCycleSpent := decimal.Zero
			sameCycleReleased := decimal.Zero
			for _, r := range rows {
				if r.WalletKind != model.AdtySiteWalletMargin {
					continue
				}
				if r.Delta.IsNegative() && r.MarginCycleAfter != nil && strings.TrimSpace(*r.MarginCycleAfter) != "" {
					var afterSnap adtyMarginCycleSnapshot
					if err := common.Unmarshal([]byte(*r.MarginCycleAfter), &afterSnap); err == nil && afterSnap.CycleNumber == marginWallet.CycleNumber {
						sameCycleSpent = sameCycleSpent.Add(r.Delta.Neg())
					}
				} else if r.Delta.IsPositive() && r.MarginCycleBefore != nil && r.MarginCycleAfter != nil {
					var beforeSnap, afterSnap adtyMarginCycleSnapshot
					if err := common.Unmarshal([]byte(*r.MarginCycleBefore), &beforeSnap); err == nil {
						if err := common.Unmarshal([]byte(*r.MarginCycleAfter), &afterSnap); err == nil &&
							beforeSnap.CycleNumber == marginWallet.CycleNumber && afterSnap.CycleNumber == marginWallet.CycleNumber {
							if rel := beforeSnap.UsedUSD.Sub(afterSnap.UsedUSD); rel.IsPositive() {
								sameCycleReleased = sameCycleReleased.Add(rel)
							}
						}
					}
				}
			}
			if sameCycleNet := sameCycleSpent.Sub(sameCycleReleased); sameCycleNet.IsPositive() {
				releaseCycleUsed = decimal.Min(restMargin, sameCycleNet)
			}
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, ext.SiteId, model.AdtySiteWalletMargin, restMargin, AdtySiteWalletChange{
			Type: "gift_spend", RefType: "topup", RefID: tradeNo, IdempotencyKey: key + ":margin",
			HoldDelta: restMargin, AllowOverdraft: true, AllowOperatingShortfallReview: true, ReleaseCycleUsed: releaseCycleUsed,
			GiftOperationID: ledgerOperation, GiftQuotaDelta: quotaDelta,
		}); err != nil {
			return err
		}
		if !already {
			scheduleAdtySiteAutoTierRefreshAfterTx(tx, ext.SiteId)
		}
	}
	if !already && (restEarning.IsPositive() || restMargin.IsPositive()) {
		if _, err := appendAdtyGiftOfficialAuditTx(tx, userID, ext.SiteId, tradeNo, "adty.gift.spend_refund", "",
			map[string]any{"spent_earning": spentEarning.String(), "spent_margin": spentMargin.String()},
			map[string]any{
				"trade_no": tradeNo, "operation_key": operationKey,
				"earning": restEarning.String(), "margin": restMargin.String(),
				"refunded_quota":     refundedQuota,
				"original_operation": originalOperation, "funding_attributed": attributed,
			}); err != nil {
			return err
		}
	}
	return nil
}
