package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ownerTransfer = "owner_self_use_transfer"

var (
	ErrAdtyOwnerWalletReview  = common.NewMessage("Contact the platform to reconcile this historical site account")
	ErrAdtySiteSettlementHeld = common.NewMessage("Site settlement is on hold pending reconciliation")
)

// ReviewAdtyPooledSiteFinance is a no-op since site ownership handovers and
// adty_site_ownerships have been permanently retired.
func ReviewAdtyPooledSiteFinance(tx *gorm.DB, siteID int) error {
	return nil
}

// adtySiteOwnerPendingNegativeTx loads and sums all positive PendingNegativeUSD
// carry-forward rows owned by siteID across both site_earning (site:<id>) and
// site_partner (partner:<id>:*) scopes in deterministic (scope ASC, owner_key ASC)
// order. Callers inside a write transaction MUST pass lock=true AFTER locking
// AdtySiteWallet so canonical lock order (Wallet -> AdtyCommissionOffset) holds.
func adtySiteOwnerPendingNegativeTx(tx *gorm.DB, siteID int, lock bool) (decimal.Decimal, error) {
	if tx == nil || siteID <= 0 {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	siteKey := fmt.Sprintf("site:%d", siteID)
	partnerPrefix := fmt.Sprintf("partner:%d:%%", siteID)
	q := tx
	if lock {
		q = model.AdtyLockForUpdate(tx)
	}
	var rows []model.AdtyCommissionOffset
	if err := q.Where(
		"((scope = ? AND owner_key = ?) OR (scope = ? AND owner_key LIKE ?)) AND pending_negative_usd > 0",
		model.AdtyCommissionOffsetScopeSiteEarning, siteKey,
		model.AdtyCommissionOffsetScopeSitePartner, partnerPrefix,
	).Order("scope ASC, owner_key ASC").Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for _, r := range rows {
		if r.PendingNegativeUSD.IsPositive() {
			total = total.Add(r.PendingNegativeUSD.Round(8))
		}
	}
	return total.Round(8), nil
}

// adtyMarginUncoveredNegativeTx computes cross-bucket PendingNegativeUSD that
// exceeds the site's current raw free earnings balance and therefore must be
// reserved against free margin before any new margin draw or freeze (R7-P0-01).
// Callers passing lockOffset=true MUST already hold AdtySiteWallet locks in
// canonical (earnings -> margin) order before locking AdtyCommissionOffset.
func adtyMarginUncoveredNegativeTx(tx *gorm.DB, siteID int, lockOffset bool) (decimal.Decimal, error) {
	if tx == nil || siteID <= 0 {
		return decimal.Zero, nil
	}
	pendingNeg, err := adtySiteOwnerPendingNegativeTx(tx, siteID, lockOffset)
	if err != nil || !pendingNeg.IsPositive() {
		return decimal.Zero, err
	}
	var earnWallet model.AdtySiteWallet
	earnRes := tx.Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).Limit(1).Find(&earnWallet)
	if earnRes.Error != nil {
		return decimal.Zero, earnRes.Error
	}
	earnRawFree := decimal.Zero
	if earnRes.RowsAffected > 0 {
		earnRawFree = earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD)
		if earnRawFree.IsNegative() {
			earnRawFree = decimal.Zero
		}
	}
	uncovered := pendingNeg.Sub(earnRawFree)
	if uncovered.IsNegative() {
		return decimal.Zero, nil
	}
	return uncovered.Round(8), nil
}

// adtyMainReferralPendingNegativeTx sums all positive PendingNegativeUSD buckets
// for affiliateID (scope='main_referral', owner_key LIKE 'mref:<affiliateID>:%')
// in deterministic (scope ASC, owner_key ASC) order.
func adtyMainReferralPendingNegativeTx(tx *gorm.DB, affiliateID int, lock bool) (decimal.Decimal, error) {
	if tx == nil || affiliateID <= 0 {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	prefix := fmt.Sprintf("mref:%d:%%", affiliateID)
	q := tx
	if lock {
		q = model.AdtyLockForUpdate(tx)
	}
	var rows []model.AdtyCommissionOffset
	if err := q.Where(
		"scope = ? AND owner_key LIKE ? AND pending_negative_usd > 0",
		model.AdtyCommissionOffsetScopeMainReferral, prefix,
	).Order("scope ASC, owner_key ASC").Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for _, r := range rows {
		if r.PendingNegativeUSD.IsPositive() {
			total = total.Add(r.PendingNegativeUSD.Round(8))
		}
	}
	return total.Round(8), nil
}

// adtySiteInvitePendingNegativeTx sums all positive PendingNegativeUSD buckets
// for (siteID, inviterID) (scope='site_invite', owner_key LIKE 'sinv:<siteID>:<inviterID>:%')
// in deterministic (scope ASC, owner_key ASC) order.
func adtySiteInvitePendingNegativeTx(tx *gorm.DB, siteID, inviterID int, lock bool) (decimal.Decimal, error) {
	if tx == nil || siteID <= 0 || inviterID <= 0 {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	prefix := fmt.Sprintf("sinv:%d:%d:%%", siteID, inviterID)
	q := tx
	if lock {
		q = model.AdtyLockForUpdate(tx)
	}
	var rows []model.AdtyCommissionOffset
	if err := q.Where(
		"scope = ? AND owner_key LIKE ? AND pending_negative_usd > 0",
		model.AdtyCommissionOffsetScopeSiteInvite, prefix,
	).Order("scope ASC, owner_key ASC").Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for _, r := range rows {
		if r.PendingNegativeUSD.IsPositive() {
			total = total.Add(r.PendingNegativeUSD.Round(8))
		}
	}
	return total.Round(8), nil
}

// GetAdtyMainReferralPendingNegativeUSD returns the unlocked cross-bucket
// PendingNegativeUSD total for affiliateID for profile/withdrawable display.
func GetAdtyMainReferralPendingNegativeUSD(affiliateID int) (decimal.Decimal, error) {
	if model.DB == nil || affiliateID <= 0 {
		return decimal.Zero, nil
	}
	return adtyMainReferralPendingNegativeTx(model.DB, affiliateID, false)
}

// GetAdtySiteInvitePendingNegativeUSD returns the unlocked cross-bucket
// PendingNegativeUSD total for (siteID, inviterID) for commission/withdrawable display.
func GetAdtySiteInvitePendingNegativeUSD(siteID, inviterID int) (decimal.Decimal, error) {
	if model.DB == nil || siteID <= 0 || inviterID <= 0 {
		return decimal.Zero, nil
	}
	return adtySiteInvitePendingNegativeTx(model.DB, siteID, inviterID, false)
}

// applySiteOwnerCrossBucketOffsetTx offsets a site-owner earnings delta against
// ALL negative carry-forward buckets owned by siteID (both site_earning 'site:<id>'
// and site_partner 'partner:<id>:*') under FOR UPDATE locks in (scope ASC, owner_key ASC)
// order. Positive deltas first offset the primary bucket and then any other
// positive buckets of the same site; negative deltas accumulate onto the primary bucket.
func applySiteOwnerCrossBucketOffsetTx(tx *gorm.DB, siteID int, primaryScope, primaryOwnerKey string, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	primaryScope = strings.TrimSpace(primaryScope)
	primaryOwnerKey = strings.TrimSpace(primaryOwnerKey)
	rawDelta = rawDelta.Round(8)
	if tx == nil || siteID <= 0 || primaryScope == "" || primaryOwnerKey == "" {
		return decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}
	if rawDelta.IsZero() {
		return decimal.Zero, decimal.Zero, nil
	}
	hasTable, tblErr := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if tblErr != nil {
		return decimal.Zero, decimal.Zero, tblErr
	}
	if !hasTable {
		if rawDelta.IsPositive() {
			return rawDelta, decimal.Zero, nil
		}
		return decimal.Zero, decimal.Zero, nil
	}
	if rawDelta.IsNegative() {
		return applyAdtyCommissionOffsetTx(tx, primaryScope, primaryOwnerKey, rawDelta)
	}

	siteKey := fmt.Sprintf("site:%d", siteID)
	partnerPrefix := fmt.Sprintf("partner:%d:%%", siteID)
	var rows []model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).Where(
		"((scope = ? AND owner_key = ?) OR (scope = ? AND owner_key LIKE ?)) AND pending_negative_usd > 0",
		model.AdtyCommissionOffsetScopeSiteEarning, siteKey,
		model.AdtyCommissionOffsetScopeSitePartner, partnerPrefix,
	).Order("scope ASC, owner_key ASC").Find(&rows).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if len(rows) == 0 {
		return rawDelta, decimal.Zero, nil
	}

	remaining := rawDelta
	applied := decimal.Zero
	applyRow := func(row *model.AdtyCommissionOffset) error {
		if !remaining.IsPositive() {
			return nil
		}
		pending := row.PendingNegativeUSD.Round(8)
		if !pending.IsPositive() {
			return nil
		}
		take := decimal.Min(remaining, pending).Round(8)
		if !take.IsPositive() {
			return nil
		}
		nextPending := pending.Sub(take).Round(8)
		if nextPending.IsNegative() {
			nextPending = decimal.Zero
		}
		if err := tx.Model(&model.AdtyCommissionOffset{}).
			Where("id = ?", row.Id).
			Update("pending_negative_usd", nextPending).Error; err != nil {
			return err
		}
		row.PendingNegativeUSD = nextPending
		remaining = remaining.Sub(take).Round(8)
		applied = applied.Add(take).Round(8)
		return nil
	}
	// First offset the primary bucket, then cross-offset all remaining site buckets in deterministic order.
	for i := range rows {
		if rows[i].Scope == primaryScope && rows[i].OwnerKey == primaryOwnerKey {
			if err := applyRow(&rows[i]); err != nil {
				return decimal.Zero, decimal.Zero, err
			}
		}
	}
	for i := range rows {
		if rows[i].Scope == primaryScope && rows[i].OwnerKey == primaryOwnerKey {
			continue
		}
		if err := applyRow(&rows[i]); err != nil {
			return decimal.Zero, decimal.Zero, err
		}
	}
	return remaining, applied, nil
}

// applyCrossBucketPrefixOffsetTx applies rawDelta (scale=8) across all
// pending_negative_usd buckets for (scope, prefixPattern) in deterministic
// owner_key ASC order, prioritizing primaryOwnerKey first. Negative deltas
// accumulate onto primaryOwnerKey.
func applyCrossBucketPrefixOffsetTx(tx *gorm.DB, scope, primaryOwnerKey, prefixPattern string, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	scope = strings.TrimSpace(scope)
	primaryOwnerKey = strings.TrimSpace(primaryOwnerKey)
	prefixPattern = strings.TrimSpace(prefixPattern)
	rawDelta = rawDelta.Round(8)
	if tx == nil || scope == "" || primaryOwnerKey == "" || prefixPattern == "" {
		return decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}
	if rawDelta.IsZero() {
		return decimal.Zero, decimal.Zero, nil
	}
	hasTable, tblErr := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if tblErr != nil {
		return decimal.Zero, decimal.Zero, tblErr
	}
	if !hasTable {
		if rawDelta.IsPositive() {
			return rawDelta, decimal.Zero, nil
		}
		return decimal.Zero, decimal.Zero, nil
	}
	if rawDelta.IsNegative() {
		return applyAdtyCommissionOffsetTx(tx, scope, primaryOwnerKey, rawDelta)
	}
	var rows []model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).Where(
		"scope = ? AND owner_key LIKE ? AND pending_negative_usd > 0",
		scope, prefixPattern,
	).Order("owner_key ASC").Find(&rows).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if len(rows) == 0 {
		return rawDelta, decimal.Zero, nil
	}
	remaining := rawDelta
	applied := decimal.Zero
	applyRow := func(row *model.AdtyCommissionOffset) error {
		if !remaining.IsPositive() {
			return nil
		}
		pending := row.PendingNegativeUSD.Round(8)
		if !pending.IsPositive() {
			return nil
		}
		take := decimal.Min(remaining, pending).Round(8)
		if !take.IsPositive() {
			return nil
		}
		nextPending := pending.Sub(take).Round(8)
		if nextPending.IsNegative() {
			nextPending = decimal.Zero
		}
		if err := tx.Model(&model.AdtyCommissionOffset{}).
			Where("id = ?", row.Id).
			Update("pending_negative_usd", nextPending).Error; err != nil {
			return err
		}
		row.PendingNegativeUSD = nextPending
		remaining = remaining.Sub(take).Round(8)
		applied = applied.Add(take).Round(8)
		return nil
	}
	for i := range rows {
		if rows[i].OwnerKey == primaryOwnerKey {
			if err := applyRow(&rows[i]); err != nil {
				return decimal.Zero, decimal.Zero, err
			}
		}
	}
	for i := range rows {
		if rows[i].OwnerKey == primaryOwnerKey {
			continue
		}
		if err := applyRow(&rows[i]); err != nil {
			return decimal.Zero, decimal.Zero, err
		}
	}
	return remaining, applied, nil
}

// applyMainReferralCrossBucketOffsetTx offsets a main referral affiliate's
// positive commission across all mref:<affiliateID>:% pending negative buckets
// (primary invitee first, then other invitees in owner_key ASC order), matching
// the cross-invitee deduction enforced at withdrawal time.
func applyMainReferralCrossBucketOffsetTx(tx *gorm.DB, affiliateID, inviteeUserID int, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	if affiliateID <= 0 || inviteeUserID <= 0 {
		return decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}
	return applyCrossBucketPrefixOffsetTx(
		tx,
		model.AdtyCommissionOffsetScopeMainReferral,
		fmt.Sprintf("mref:%d:%d", affiliateID, inviteeUserID),
		fmt.Sprintf("mref:%d:%%", affiliateID),
		rawDelta,
	)
}

// applySiteInviteCrossBucketOffsetTx offsets a subsite promoter's positive
// commission across all sinv:<siteID>:<inviterID>:% pending negative buckets
// (primary invitee first, then other invitees in owner_key ASC order), so
// churned-invitee negative offsets never permanently lock promoter payouts or
// site owner FrozenUSD.
func applySiteInviteCrossBucketOffsetTx(tx *gorm.DB, siteID, inviterID, inviteeID int, rawDelta decimal.Decimal) (effective, offsetApplied decimal.Decimal, err error) {
	if siteID <= 0 || inviterID <= 0 || inviteeID <= 0 {
		return decimal.Zero, decimal.Zero, common.NewMessage("Invalid parameters")
	}
	return applyCrossBucketPrefixOffsetTx(
		tx,
		model.AdtyCommissionOffsetScopeSiteInvite,
		fmt.Sprintf("sinv:%d:%d:%d", siteID, inviterID, inviteeID),
		fmt.Sprintf("sinv:%d:%d:%%", siteID, inviterID),
		rawDelta,
	)
}

// getAdtyCommissionOffsetPendingNegativeTx locks and reads the existing
// PendingNegativeUSD for one exact (scope, ownerKey) bucket so multi-hour
// historical-rate refund clawbacks never fabricate negative debt exceeding
// lifetime settled commissions for that pair.
func getAdtyCommissionOffsetPendingNegativeTx(tx *gorm.DB, scope, ownerKey string) (decimal.Decimal, error) {
	scope = strings.TrimSpace(scope)
	ownerKey = strings.TrimSpace(ownerKey)
	if tx == nil || scope == "" || ownerKey == "" {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	var rows []model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).
		Where("scope = ? AND owner_key = ?", scope, ownerKey).
		Limit(1).
		Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	if len(rows) == 0 || !rows[0].PendingNegativeUSD.IsPositive() {
		return decimal.Zero, nil
	}
	return rows[0].PendingNegativeUSD.Round(8), nil
}

// addSiteOwnerNegativeCarryTx adds deficitUSD (> 0) to (scope, ownerKey) in adty_commission_offsets.
func addSiteOwnerNegativeCarryTx(tx *gorm.DB, scope, ownerKey string, deficitUSD decimal.Decimal) error {
	deficitUSD = deficitUSD.Round(8)
	if tx == nil || !deficitUSD.IsPositive() {
		return nil
	}
	hasTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return err
	}
	seed := model.AdtyCommissionOffset{
		Scope:              scope,
		OwnerKey:           ownerKey,
		PendingNegativeUSD: decimal.Zero,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "scope"}, {Name: "owner_key"}},
		DoNothing: true,
	}).Create(&seed).Error; err != nil {
		return err
	}
	var row model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).
		Where("scope = ? AND owner_key = ?", scope, ownerKey).
		First(&row).Error; err != nil {
		return err
	}
	base := row.PendingNegativeUSD.Round(8)
	if base.IsNegative() {
		base = decimal.Zero
	}
	next := base.Add(deficitUSD).Round(8)
	return tx.Model(&model.AdtyCommissionOffset{}).
		Where("id = ?", row.Id).
		Update("pending_negative_usd", next).Error
}

// settleAdtySiteCloseResidualNegativeTx forcibly settles any residual site-owner
// PendingNegativeUSD (across site_earning and site_partner buckets) during site
// closure or post-close tail flush: first deducting available earnings balance,
// then deducting unencumbered margin balance (Balance - FrozenUSD - ExcessFrozenUSD,
// NEVER piercing frozen holds). Any uncovered remainder stays in adty_commission_offsets
// and opens a high-priority fund anomaly disposition.
func settleAdtySiteCloseResidualNegativeTx(tx *gorm.DB, site *model.AdtySite, refSuffix string) error {
	if tx == nil || site == nil || site.Id <= 0 {
		return nil
	}
	hasOffsetTable, err := model.AdtyTableExists(tx, &model.AdtyCommissionOffset{})
	if err != nil || !hasOffsetTable {
		return err
	}
	hasWalletTable, err := model.AdtyTableExists(tx, &model.AdtySiteWallet{})
	if err != nil || !hasWalletTable {
		return err
	}
	// Canonical lock order: AdtySite (already locked by caller) -> AdtySiteWallet(earnings -> margin) -> AdtyCommissionOffset.
	if err := preLockAdtySiteWalletsTx(tx, site.Id, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	siteKey := fmt.Sprintf("site:%d", site.Id)
	partnerPrefix := fmt.Sprintf("partner:%d:%%", site.Id)
	var rows []model.AdtyCommissionOffset
	if err := model.AdtyLockForUpdate(tx).Where(
		"((scope = ? AND owner_key = ?) OR (scope = ? AND owner_key LIKE ?)) AND pending_negative_usd > 0",
		model.AdtyCommissionOffsetScopeSiteEarning, siteKey,
		model.AdtyCommissionOffsetScopeSitePartner, partnerPrefix,
	).Order("scope ASC, owner_key ASC").Find(&rows).Error; err != nil {
		return err
	}
	totalPending := decimal.Zero
	for _, r := range rows {
		if r.PendingNegativeUSD.IsPositive() {
			totalPending = totalPending.Add(r.PendingNegativeUSD.Round(8))
		}
	}
	totalPending = totalPending.Round(8)
	if !totalPending.IsPositive() {
		return nil
	}

	remaining := totalPending
	deductedTotal := decimal.Zero
	refSuffix = strings.TrimSpace(refSuffix)
	if refSuffix == "" {
		refSuffix = "close"
	}

	var earnWallet model.AdtySiteWallet
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnWallet).Error; err != nil {
		return err
	}
	earnAvail := earnWallet.Balance.Sub(earnWallet.FrozenUSD).Sub(earnWallet.ExcessFrozenUSD).Round(8)
	if earnAvail.IsNegative() {
		earnAvail = decimal.Zero
	}
	deductEarn := decimal.Min(remaining, earnAvail).Round(8)
	if deductEarn.IsPositive() {
		earnKey := fmt.Sprintf("site-close-neg:%d:earn:%s", site.Id, refSuffix)
		var existingEarn int64
		if err := tx.Model(&model.AdtySiteWalletLedger{}).Where("idempotency_key = ?", earnKey).Count(&existingEarn).Error; err != nil {
			return err
		}
		if existingEarn > 0 {
			return ErrAdtySiteWalletIdempotencyConflict
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, deductEarn.Neg(), AdtySiteWalletChange{
			Type:           "site_close_negative_settle",
			RefType:        "site_close",
			RefID:          fmt.Sprintf("site:%d", site.Id),
			Reason:         "Site close settlement of residual pending negative balance from earnings",
			IdempotencyKey: earnKey,
			AllowOverdraft: false,
		}); err != nil {
			return err
		}
		remaining = remaining.Sub(deductEarn).Round(8)
		deductedTotal = deductedTotal.Add(deductEarn).Round(8)
	}

	deductMargin := decimal.Zero
	if remaining.IsPositive() {
		var marginWallet model.AdtySiteWallet
		if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&marginWallet).Error; err != nil {
			return err
		}
		// Never pierce FrozenUSD or ExcessFrozenUSD; unencumbered margin may cover residual close debt regardless of 0.1T floor.
		marginUnencumbered := marginWallet.Balance.Sub(marginWallet.FrozenUSD).Sub(marginWallet.ExcessFrozenUSD).Round(8)
		if marginUnencumbered.IsNegative() {
			marginUnencumbered = decimal.Zero
		}
		deductMargin = decimal.Min(remaining, marginUnencumbered).Round(8)
		if deductMargin.IsPositive() {
			marginKey := fmt.Sprintf("site-close-neg:%d:margin:%s", site.Id, refSuffix)
			var existingMargin int64
			if err := tx.Model(&model.AdtySiteWalletLedger{}).Where("idempotency_key = ?", marginKey).Count(&existingMargin).Error; err != nil {
				return err
			}
			if existingMargin > 0 {
				return ErrAdtySiteWalletIdempotencyConflict
			}
			if _, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, deductMargin.Neg(), AdtySiteWalletChange{
				Type:           "site_close_negative_settle",
				RefType:        "site_close",
				RefID:          fmt.Sprintf("site:%d", site.Id),
				Reason:         "Site close settlement of residual pending negative balance from unencumbered margin",
				IdempotencyKey: marginKey,
				AllowOverdraft: true,
			}); err != nil {
				return err
			}
			remaining = remaining.Sub(deductMargin).Round(8)
			deductedTotal = deductedTotal.Add(deductMargin).Round(8)
		}
	}

	if deductedTotal.IsPositive() {
		toApply := deductedTotal
		for i := range rows {
			if !toApply.IsPositive() {
				break
			}
			pending := rows[i].PendingNegativeUSD.Round(8)
			if !pending.IsPositive() {
				continue
			}
			take := decimal.Min(toApply, pending).Round(8)
			nextPending := pending.Sub(take).Round(8)
			if nextPending.IsNegative() {
				nextPending = decimal.Zero
			}
			if err := tx.Model(&model.AdtyCommissionOffset{}).
				Where("id = ?", rows[i].Id).
				Update("pending_negative_usd", nextPending).Error; err != nil {
				return err
			}
			toApply = toApply.Sub(take).Round(8)
		}
	}

	if remaining.IsPositive() {
		common.SysError(common.LogText(
			"site close residual negative balance uncovered site=%d ref=%s initial=%s earn=%s margin=%s uncovered=%s",
			site.Id, refSuffix, totalPending.StringFixed(8), deductEarn.StringFixed(8), deductMargin.StringFixed(8), remaining.StringFixed(8),
		))
		hasAnomalyTable, tblErr := model.AdtyTableExists(tx, &model.AdtyAnomalyDisposition{})
		if tblErr != nil {
			return tblErr
		}
		if hasAnomalyTable {
			if err := upsertOpenAdtyAnomalyDispositionTx(tx, adtyFundAnomalyItem{
				Kind:       AdtyAnomalyBalanceLedgerGap,
				Ref:        fmt.Sprintf("site:%d:close-negative", site.Id),
				OrderRef:   "",
				SiteID:     site.Id,
				AccountID:  0,
				Difference: remaining.StringFixed(8),
				Evidence: mustAnomalyEvidence(map[string]any{
					"site_id":             site.Id,
					"owner_user_id":       site.OwnerUserId,
					"ref_suffix":          refSuffix,
					"initial_pending_usd": totalPending.StringFixed(8),
					"deducted_earn_usd":   deductEarn.StringFixed(8),
					"deducted_margin_usd": deductMargin.StringFixed(8),
					"uncovered_usd":       remaining.StringFixed(8),
					"reason":              "site close residual pending_negative_usd exceeded available earnings and unencumbered margin",
				}),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func ownerEarningsWalletWithLockTx(tx *gorm.DB, siteID, ownerID int, wallet *model.AdtySiteWallet, lockOffset bool) (decimal.Decimal, decimal.Decimal, error) {
	if wallet == nil {
		return decimal.Zero, decimal.Zero, nil
	}
	pendingNeg, err := adtySiteOwnerPendingNegativeTx(tx, siteID, lockOffset)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	available := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD).Sub(pendingNeg)
	if available.IsNegative() {
		available = decimal.Zero
	}
	return available, wallet.FrozenUSD, nil
}

// ownerEarningsWalletTx returns the available and frozen balances of wallet
// after locking and deducting cross-bucket PendingNegativeUSD for siteID.
func ownerEarningsWalletTx(tx *gorm.DB, siteID, ownerID int, wallet *model.AdtySiteWallet) (decimal.Decimal, decimal.Decimal, error) {
	return ownerEarningsWalletWithLockTx(tx, siteID, ownerID, wallet, true)
}

// ownerEarningsWalletReadOnlyTx returns the available and frozen balances of
// wallet deducting cross-bucket PendingNegativeUSD without acquiring FOR UPDATE locks.
func ownerEarningsWalletReadOnlyTx(tx *gorm.DB, siteID, ownerID int, wallet *model.AdtySiteWallet) (decimal.Decimal, decimal.Decimal, error) {
	return ownerEarningsWalletWithLockTx(tx, siteID, ownerID, wallet, false)
}
