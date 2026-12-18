package service

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type adtySiteReferralFunding struct {
	AvailableEarningsUSD decimal.Decimal `json:"available_earnings_usd"`
	AvailableMarginUSD   decimal.Decimal `json:"available_margin_usd"`
	AvailableFundingUSD  decimal.Decimal `json:"available_funding_usd"`
}

// A write caller must hold the site row before acquiring wallet and offset locks.
// Root also takes the site lock before changing the margin authorization, so
// reading the option here needs no lock in the opposite order.
func loadAdtySiteReferralFunding(tx *gorm.DB, siteID int, lock bool) (adtySiteReferralFunding, error) {
	var funding adtySiteReferralFunding
	if lock {
		if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return funding, err
		}
	}
	var wallets []model.AdtySiteWallet
	if err := tx.Where("domain = ? AND site_id = ? AND owner_id = ? AND kind IN ?",
		model.AdtyAccountDomainSiteOwner, siteID, siteID,
		[]string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin}).Find(&wallets).Error; err != nil {
		return funding, err
	}
	var earnings, margin model.AdtySiteWallet
	for _, wallet := range wallets {
		switch wallet.Kind {
		case model.AdtySiteWalletEarnings:
			earnings = wallet
		case model.AdtySiteWalletMargin:
			margin = wallet
		}
	}
	pending, err := adtySiteOwnerPendingNegativeTx(tx, siteID, lock)
	if err != nil {
		return funding, err
	}
	freeEarnings := decimal.Max(decimal.Zero, earnings.Balance.Sub(earnings.FrozenUSD).Sub(earnings.ExcessFrozenUSD))
	funding.AvailableEarningsUSD = decimal.Max(decimal.Zero, freeEarnings.Sub(pending))
	if margin.Balance.IsPositive() {
		var authorization model.Option
		if err := tx.Where(&model.Option{Key: commissionMarginOptionKey(siteID)}).Limit(1).Find(&authorization).Error; err != nil {
			return funding, err
		}
		if strings.TrimSpace(authorization.Value) == "1" {
			funding.AvailableMarginUSD = AdtyMarginNewDraw(AdtyMarginDrawInput{
				TierUSD: margin.CycleTierUSD, Balance: margin.Balance, Used: margin.CycleUsedUSD,
				Frozen: margin.FrozenUSD, ExcessFrozen: margin.ExcessFrozenUSD,
				UncoveredNegative: pending.Sub(freeEarnings),
			})
		}
	}
	funding.AvailableFundingUSD = funding.AvailableEarningsUSD.Add(funding.AvailableMarginUSD)
	return funding, nil
}

func reserveAdtySiteInviteFundingTx(tx *gorm.DB, site *model.AdtySite, op *model.BillingOperation, ceiling int64) error {
	if site.InviteFundingStartedAtUS == 0 {
		return captureLegacySiteInviteTermsTx(tx, site, op)
	}
	snapshot := model.SiteInviteFundingSnapshot{Version: model.SiteInviteFundingV1}
	op.SiteInviteFunding.Data = &snapshot
	if !AdtySiteServesCustomers(site) || site.ReferralRateConfig.Data == nil || !site.ReferralRateConfig.Data.Enabled {
		snapshot.Reason = "disabled"
		return nil
	}
	if op.PayerKind != model.BillingPayerPersonal {
		snapshot.Reason = "ineligible_payer"
		return nil
	}
	var binding model.ReferralBinding
	if err := tx.Where("site_id = ? AND invitee_user_id = ?", site.Id, op.UserId).Limit(1).Find(&binding).Error; err != nil {
		return err
	}
	if binding.InviterUserId <= 0 || binding.InviterUserId == op.UserId || binding.RiskFlag == model.ReferralRiskSelfInvite {
		snapshot.Reason = "ineligible_invitation"
		return nil
	}
	eligible, err := isActiveSiteReferrerUserTx(tx, site.Id, binding.InviterUserId)
	if err != nil {
		return err
	}
	cutoff, err := teamReferralCutoff(tx, binding.InviterUserId, op.UserId)
	if err != nil {
		return err
	}
	if !eligible || cutoff > 0 {
		snapshot.Reason = "ineligible_invitation"
		return nil
	}
	affiliate, found, err := loadSiteReferralAffiliateTx(tx, site.Id, binding.InviterUserId)
	if err != nil {
		return err
	}
	if found && affiliate.Status == model.AdtySiteAffiliateStatusDisabled {
		snapshot.Reason = "ineligible_invitation"
		return nil
	}
	snapshot.InviterID = binding.InviterUserId
	snapshot.Rate = site.ReferralRateConfig.Data.Rate
	if found && affiliate.RateOverride != nil {
		snapshot.Rate = *affiliate.RateOverride
	}
	snapshot.Rate = decimal.Min(adtySiteMaxReferralRate, decimal.Max(decimal.Zero, snapshot.Rate)).Round(6)
	snapshot.ObservationDays = effectiveSiteInviteObservationDays(site.MarketingPolicy)
	snapshot.RiskHeld = found && !affiliate.SettlementEnabled
	switch {
	case !snapshot.Rate.IsPositive():
		snapshot.Reason = "zero_rate"
	case ceiling <= 0 || ceiling > int64(common.MaxQuota):
		snapshot.Reason = "unproven_ceiling"
	case site.HasAdtySettlementHold():
		snapshot.Reason = "settlement_hold"
	case site.InviteFundingPaused:
		snapshot.Reason = "insufficient_funding"
	}
	if snapshot.Reason != "" {
		return nil
	}
	if snapshot.InviterID > 0 {
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    site.Id,
			AccountID: snapshot.InviterID,
		}); err != nil {
			if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
				snapshot.Reason = "settlement_hold"
				return nil
			}
			return err
		}
	}
	snapshot.QuotaCeiling = ceiling
	needed := siteInviteAmountForQuota(ceiling, snapshot.Rate).RoundCeil(8)
	funding, err := loadAdtySiteReferralFunding(tx, site.Id, true)
	if err != nil {
		return err
	}
	if funding.AvailableFundingUSD.LessThan(needed) {
		snapshot.Reason = "insufficient_funding"
		return tx.Model(site).Update("invite_funding_paused", true).Error
	}
	earnings := decimal.Min(needed, funding.AvailableEarningsUSD)
	margin := needed.Sub(earnings)
	err = tx.Transaction(func(inner *gorm.DB) error {
		ref := compactSiteInviteHoldIdemBase("invite", op.OperationKey)
		for _, item := range []struct {
			kind   string
			amount decimal.Decimal
		}{{model.AdtySiteWalletEarnings, earnings}, {model.AdtySiteWalletMargin, margin}} {
			taken, err := applySiteCommissionFreezeTx(inner, site.Id, item.kind, ref, item.amount, decimal.Zero, false)
			if err != nil {
				return err
			}
			if !taken.Equal(item.amount) {
				return ErrAdtySiteWalletInsufficient
			}
		}
		return nil
	})
	if errors.Is(err, ErrAdtySiteWalletInsufficient) {
		snapshot.Reason = "insufficient_funding"
		return tx.Model(site).Update("invite_funding_paused", true).Error
	}
	if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
		snapshot.Reason = "settlement_hold"
		return nil
	}
	if err != nil {
		return err
	}
	snapshot.EarningsUSD, snapshot.MarginUSD = earnings, margin
	return nil
}

// captureLegacySiteInviteTermsTx records acceptance-time referral terms before
// the funded cutover. It deliberately reserves no owner funds: these rows
// remain distinguishable from fully backed post-cutover promises.
func captureLegacySiteInviteTermsTx(tx *gorm.DB, site *model.AdtySite, op *model.BillingOperation) error {
	snapshot := model.SiteInviteFundingSnapshot{
		Version:       model.SiteInviteFundingLegacy,
		Reason:        "pre_cutover",
		TermsCaptured: true,
	}
	op.SiteInviteFunding.Data = &snapshot
	if !AdtySiteServesCustomers(site) || site.ReferralRateConfig.Data == nil || !site.ReferralRateConfig.Data.Enabled {
		snapshot.EligibilityReason = "disabled"
		return nil
	}
	if op.PayerKind != model.BillingPayerPersonal {
		snapshot.EligibilityReason = "ineligible_payer"
		return nil
	}
	var binding model.ReferralBinding
	if err := tx.Where("site_id = ? AND invitee_user_id = ?", site.Id, op.UserId).Limit(1).Find(&binding).Error; err != nil {
		return err
	}
	if binding.InviterUserId <= 0 || binding.InviterUserId == op.UserId || binding.RiskFlag == model.ReferralRiskSelfInvite {
		snapshot.EligibilityReason = "ineligible_invitation"
		return nil
	}
	snapshot.InviterID = binding.InviterUserId
	eligible, err := isActiveSiteReferrerUserTx(tx, site.Id, binding.InviterUserId)
	if err != nil {
		return err
	}
	cutoff, err := teamReferralCutoff(tx, binding.InviterUserId, op.UserId)
	if err != nil {
		return err
	}
	if !eligible || cutoff > 0 {
		snapshot.EligibilityReason = "ineligible_invitation"
		return nil
	}
	affiliate, found, err := loadSiteReferralAffiliateTx(tx, site.Id, binding.InviterUserId)
	if err != nil {
		return err
	}
	if found && affiliate.Status == model.AdtySiteAffiliateStatusDisabled {
		snapshot.EligibilityReason = "ineligible_invitation"
		return nil
	}
	snapshot.Rate = site.ReferralRateConfig.Data.Rate
	if found && affiliate.RateOverride != nil {
		snapshot.Rate = *affiliate.RateOverride
	}
	snapshot.Rate = decimal.Min(adtySiteMaxReferralRate, decimal.Max(decimal.Zero, snapshot.Rate)).Round(6)
	snapshot.ObservationDays = effectiveSiteInviteObservationDays(site.MarketingPolicy)
	if cap := site.MarketingPolicy.PendingCoverageCap; cap != nil {
		capSnapshot := *cap
		snapshot.PendingCoverageCap = &capSnapshot
	}
	snapshot.RiskHeld = found && !affiliate.SettlementEnabled
	if !snapshot.Rate.IsPositive() {
		snapshot.EligibilityReason = "zero_rate"
		return nil
	}
	snapshot.Eligible = true
	return nil
}

func siteInviteAmountForQuota(quota int64, rate decimal.Decimal) decimal.Decimal {
	return decimal.NewFromInt(quota).Mul(rate).Div(common.QuotaPerUnitDecimal())
}

func finalizeAdtySiteInviteFundingTx(tx *gorm.DB, op *model.BillingOperation) error {
	root := op
	if (op.Kind == "task" || op.Kind == "mj_refund") && op.EarningRootKey != "" {
		// ApplyBillingSettlement has already locked the complete task billing
		// family before its payer and wallet locks. Do not reverse that order.
		root = &model.BillingOperation{}
		if err := tx.Where("operation_key = ? AND user_id = ?", op.EarningRootKey, op.UserId).Limit(1).Find(root).Error; err != nil {
			return err
		}
	}
	snapshot := root.SiteInviteFunding.Data
	if snapshot == nil || snapshot.Posted {
		return nil
	}
	isLegacy := snapshot.Version == model.SiteInviteFundingLegacy && snapshot.TermsCaptured && snapshot.Eligible
	if !isLegacy && snapshot.Reason != "" {
		return nil
	}
	if !isLegacy && root.StreamWalletQuota != 0 {
		return model.ErrBillingOperationConflict
	}
	if isLegacy && root.StreamWalletQuota != 0 {
		// Pre-cutover streaming sessions (e.g. Realtime) settle incremental
		// direct:* chunks separately and do not reserve owner funds on root.
		return nil
	}
	taskBilling := root.TaskDeliveryRequired || root.ReferenceId > 0
	taskFailed := false
	if taskBilling && root.State != model.BillingRefunded {
		if root.ReferenceId == 0 {
			// The upstream may have accepted a task whose local insert failed.
			return nil
		}
		var task model.Task
		if err := tx.Where("id = ? AND user_id = ?", root.ReferenceId, root.UserId).First(&task).Error; err != nil {
			return err
		}
		if task.BillingPending || task.BillingInitialPending || strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" ||
			(task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure) {
			return nil
		}
		taskFailed = task.Status == model.TaskStatusFailure
	}
	var paidQuota int64
	if root.State == model.BillingSettled && !taskFailed {
		q := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
			Where("event_type = ? AND site_id = ? AND user_id = ?", model.AdtyPrincipalEventTypeConsume, root.SiteId, root.UserId)
		if taskBilling {
			family := tx.Model(&model.BillingOperation{}).Select("operation_key").
				Where("user_id = ? AND (operation_key = ? OR earning_root_key = ?)", root.UserId, root.OperationKey, root.OperationKey)
			q = q.Where("operation_key IN (?)", family)
		} else {
			q = q.Where("operation_key = ? AND direction = 'spend'", root.OperationKey)
		}
		if err := q.Select("COALESCE(SUM(quota), 0)").Scan(&paidQuota).Error; err != nil {
			return err
		}
	}
	if isLegacy {
		if root.State == model.BillingRefunded || taskFailed || paidQuota <= 0 {
			snapshot.Posted = true
			return tx.Model(root).Update("site_invite_funding", root.SiteInviteFunding).Error
		}
		return nil
	}
	if paidQuota < 0 || paidQuota > snapshot.QuotaCeiling {
		return model.ErrBillingOperationConflict
	}
	keep := siteInviteAmountForQuota(paidQuota, snapshot.Rate).RoundCeil(8)
	if err := reduceSiteInviteFundingTx(tx, root, keep, "final"); err != nil {
		return err
	}
	// Manual resolution can clear the final review gate after the operation
	// already settled. Persist its reduced hold in that same transaction too.
	return tx.Model(root).Update("site_invite_funding", root.SiteInviteFunding).Error
}

// Release the unused margin first so the remaining promise uses earnings first.
func reduceSiteInviteFundingTx(tx *gorm.DB, op *model.BillingOperation, keep decimal.Decimal, stage string) error {
	snapshot := op.SiteInviteFunding.Data
	if keep.IsNegative() || keep.GreaterThan(snapshot.EarningsUSD.Add(snapshot.MarginUSD)) {
		return model.ErrBillingOperationConflict
	}
	earnings := decimal.Min(keep, snapshot.EarningsUSD)
	margin := keep.Sub(earnings)
	if earnings.Equal(snapshot.EarningsUSD) && margin.Equal(snapshot.MarginUSD) {
		return nil
	}
	if err := preLockAdtySiteWalletsTx(tx, op.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return err
	}
	ref := compactSiteInviteHoldIdemBase("invite", op.OperationKey)
	for _, item := range []struct {
		kind    string
		release decimal.Decimal
	}{
		{model.AdtySiteWalletEarnings, snapshot.EarningsUSD.Sub(earnings)},
		{model.AdtySiteWalletMargin, snapshot.MarginUSD.Sub(margin)},
	} {
		if !item.release.IsPositive() {
			continue
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, op.SiteId, item.kind, decimal.Zero, AdtySiteWalletChange{
			Type: "commission_release", RefType: "site_invite", RefID: ref,
			IdempotencyKey: "commission:" + ref + ":" + item.kind + ":" + stage, HoldDelta: item.release.Neg(),
			AllowOperatingShortfallReview: stage == "final",
		}); err != nil {
			return err
		}
	}
	snapshot.EarningsUSD, snapshot.MarginUSD = earnings, margin
	return nil
}
