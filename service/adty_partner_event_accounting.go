package service

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func saveAdtyPartnerEventFactsTx(tx *gorm.DB, event *model.AdtySiteEarningEvent) error {
	return tx.Model(&model.AdtySiteEarningEvent{}).Where("operation_key = ?", event.OperationKey).
		Update("partner_accounting", event.PartnerAccounting).Error
}

func originalPartnerSale(event model.AdtySiteEarningEvent) model.AdtySiteEarningEvent {
	if facts := event.PartnerAccounting.Data; facts != nil {
		originalFacts := *facts
		originalFacts.ExternalReversal = nil
		event.PartnerAccounting.Data = &originalFacts
	}
	return event
}

func originalPartnerReversalGross(basis *model.AdtyPartnerSpendBasis, beforeEligible, eligible int64) decimal.Decimal {
	remainingEligible := basis.EligibleQuota - basis.AbsorbedEligible
	if remainingEligible <= 0 {
		return decimal.Zero
	}
	liveGross := decimal.Max(basis.GrossUSD.Sub(basis.AbsorbedGrossUSD).Sub(basis.VoidedGrossUSD), decimal.Zero)
	before := max(beforeEligible-basis.AbsorbedEligible, 0)
	portion := func(q int64) decimal.Decimal {
		return liveGross.Mul(decimal.NewFromInt(q)).Div(decimal.NewFromInt(remainingEligible)).Round(8)
	}
	return portion(before + eligible).Sub(portion(before))
}

func restorePartnerReversedGross(basis *model.AdtyPartnerSpendBasis, beforeEligible int64) error {
	if basis.ReversedGrossUSD != nil {
		return nil
	}
	reversed := decimal.Zero
	prior := max(beforeEligible-basis.AbsorbedEligible, 0)
	if prior > 0 {
		// Old rows stored returned quota without a gross cursor. Before any
		// void, their cumulative original-rate amount can still be proved.
		if basis.VoidedGrossUSD.IsPositive() {
			return errReferralRefundNeedsReview
		}
		reversed = originalPartnerReversalGross(basis, basis.AbsorbedEligible, prior)
	}
	basis.ReversedGrossUSD = &reversed
	return nil
}

func postedPartnerReversalGross(basis *model.AdtyPartnerSpendBasis, beforeEligible, eligible int64) (decimal.Decimal, error) {
	if err := restorePartnerReversedGross(basis, beforeEligible); err != nil {
		return decimal.Zero, err
	}
	absorbed := min(basis.AbsorbedEligible, basis.EligibleQuota)
	beforePosted := max(beforeEligible-absorbed, 0)
	baseEligible := basis.EligibleQuota - absorbed - basis.VoidReversedEligible
	if baseEligible <= 0 || eligible <= 0 {
		return decimal.Zero, nil
	}
	baseGross := decimal.Max(basis.PostedGrossUSD.Sub(basis.VoidReversedGrossUSD).Sub(basis.VoidedGrossUSD), decimal.Zero)
	before := max(beforePosted-basis.VoidReversedEligible, 0)
	portion := func(q int64) decimal.Decimal {
		return baseGross.Mul(decimal.NewFromInt(min(q, baseEligible))).Div(decimal.NewFromInt(baseEligible)).Round(8)
	}
	wanted := portion(before + eligible).Sub(portion(before))
	remainingGross := decimal.Max(basis.PostedGrossUSD.Sub(*basis.ReversedGrossUSD).Sub(basis.VoidedGrossUSD), decimal.Zero)
	return decimal.Min(wanted, remainingGross), nil
}

// The caller owns the original event and commission locks. This records only
// provider attribution and the original commission liability; the enclosing
// financial adjustment applies the returned amounts to its original wallets.
func applyPartnerConsumeReversalTx(tx *gorm.DB, original *model.AdtySiteEarningEvent, commission *model.ReferralCommission, cause model.ReferralReversalCause, quota, excluded int64) (decimal.Decimal, decimal.Decimal, error) {
	if cause != model.ReferralReversalVerifiedProvider || original == nil || original.Quota <= 0 || quota <= 0 || excluded < 0 || excluded > quota {
		return decimal.Zero, decimal.Zero, model.ErrBillingOperationConflict
	}
	facts := original.PartnerAccounting.Data
	if original.Projected && (facts == nil || facts.Basis == nil) {
		if commission == nil || commission.ProgramKind != model.ReferralProgramSitePartner ||
			commission.ReferredSiteId != original.SiteId || commission.HourSlot != original.HourSlot ||
			commission.Status == model.ReferralCommissionStatusVoid {
			return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
		}
		if err := restoreAdtyPartnerHourBasisTx(tx, commission.SiteId, original.SiteId, original.HourSlot, map[string]bool{}); err != nil {
			return decimal.Zero, decimal.Zero, err
		}
		if err := tx.First(original, "operation_key = ?", original.OperationKey).Error; err != nil {
			return decimal.Zero, decimal.Zero, err
		}
		facts = original.PartnerAccounting.Data
		if facts == nil || facts.Basis == nil {
			return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
		}
	}
	if facts == nil {
		facts = &model.AdtyPartnerEventAccounting{Version: 1}
		original.PartnerAccounting.Data = facts
	}
	if facts.ExternalReversal == nil {
		facts.ExternalReversal = &model.AdtyEarningExternalReversal{}
	}
	external := facts.ExternalReversal
	returned, returnedEligible := int64(0), int64(0)
	if facts.Basis != nil {
		returned, returnedEligible = facts.Basis.ReturnedQuota, facts.Basis.ReturnedEligible
	}
	eligible := quota - excluded
	beforeQuota := returned + external.Quota
	beforeEligible := returnedEligible + external.Quota - external.ExcludedQuota
	if quota > int64(original.Quota)-beforeQuota || eligible > int64(original.Quota)-original.PartnerExcludedQuota-beforeEligible ||
		excluded > original.PartnerExcludedQuota-(beforeQuota-beforeEligible) {
		return decimal.Zero, decimal.Zero, model.ErrBillingOperationConflict
	}
	var gross, supply decimal.Decimal
	if facts.Settled {
		basis := facts.Basis
		if basis == nil || commission == nil || basis.CommissionID != commission.Id ||
			commission.ProgramKind != model.ReferralProgramSitePartner || commission.ReferredSiteId != original.SiteId ||
			!commission.Rate.Equal(basis.RatePercent) {
			return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
		}
		if basis.EligibleQuota > 0 {
			proportion := func(amount decimal.Decimal, q int64) decimal.Decimal {
				return amount.Mul(decimal.NewFromInt(q)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8)
			}
			var err error
			gross, err = postedPartnerReversalGross(basis, beforeEligible, eligible)
			if err != nil {
				return decimal.Zero, decimal.Zero, err
			}
			supply = proportion(basis.SupplyUSD, beforeEligible+eligible).Sub(proportion(basis.SupplyUSD, beforeEligible))
		}
		allowance := decimal.Max(commission.CommissionAmount, decimal.Zero)
		if commission.RefundableCommissionUSD != nil {
			allowance = *commission.RefundableCommissionUSD
		} else if commission.Status == model.ReferralCommissionStatusVoid {
			// Legacy pre-upgrade voided row never recorded refundable_commission_usd:
			// only already credited, offset-applied, or clawed amounts stay reversible.
			delivered := decimal.Max(commission.CreditedUSD.Add(commission.OffsetAppliedUSD).Add(commission.ClawedUSD), decimal.Zero)
			allowance = decimal.Min(allowance, delivered)
		}
		gross = decimal.Max(decimal.Zero, decimal.Min(gross, allowance))
		if basis.EligibleQuota > 0 {
			reversed := basis.ReversedGrossUSD.Add(gross).Round(8)
			basis.ReversedGrossUSD = &reversed
		}
		remaining := allowance.Sub(gross)
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", commission.Id).Update("refundable_commission_usd", remaining).Error; err != nil {
			return decimal.Zero, decimal.Zero, err
		}
		commission.RefundableCommissionUSD = &remaining
	} else if original.Projected && facts.Basis == nil {
		return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
	}
	external.Quota += quota
	external.ExcludedQuota += excluded
	return gross, supply, saveAdtyPartnerEventFactsTx(tx, original)
}

func adtyPartnerHourCommissionTx(tx *gorm.DB, parent, child int, slot string) (model.ReferralCommission, error) {
	var commission model.ReferralCommission
	err := tx.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, parent, child, slot).Limit(1).Find(&commission).Error
	return commission, err
}

// voidPendingPartnerCommissionRowTx cancels only the unreleased part of one
// pending site_partner hour row. Money already credited or applied against debt
// stays reversible by the refunds of the sales that earned it, so the refund
// allowance drops by exactly the cancelled amount and the cancelled amount is
// recorded on the sales it belonged to. Sales posted last are treated as the
// unreleased ones, because earlier postings are the ones released first.
func voidPendingPartnerCommissionRowTx(tx *gorm.DB, row model.ReferralCommission) (decimal.Decimal, error) {
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).
		Update("status", model.ReferralCommissionStatusVoid).Error; err != nil {
		return decimal.Zero, err
	}
	voided := row.CommissionAmount.Sub(row.OffsetAppliedUSD).Sub(row.CreditedUSD).Sub(row.ClawedUSD).Round(8)
	if !voided.IsPositive() {
		return decimal.Zero, nil
	}
	allowance := decimal.Max(row.CommissionAmount, decimal.Zero)
	if row.RefundableCommissionUSD != nil {
		allowance = *row.RefundableCommissionUSD
	}
	allowance = decimal.Max(allowance.Sub(voided), decimal.Zero)
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).
		Update("refundable_commission_usd", allowance).Error; err != nil {
		return decimal.Zero, err
	}
	var events []model.AdtySiteEarningEvent
	if err := model.AdtyLockForUpdate(tx).
		Where("site_id = ? AND projected = ? AND hour_slot = ? AND quota > 0", row.ReferredSiteId, true, row.HourSlot).
		Order("operation_key ASC").Find(&events).Error; err != nil {
		return decimal.Zero, err
	}
	// Apply LIFO cancellation in memory (newest sales first), then persist
	// modified rows in canonical ascending operation_key order to prevent row-lock deadlocks.
	lifoOrder := make([]int, len(events))
	for i := range events {
		lifoOrder[i] = i
	}
	slices.SortFunc(lifoOrder, func(a, b int) int {
		if c := cmp.Compare(events[b].CreatedAt, events[a].CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(events[b].OperationKey, events[a].OperationKey)
	})
	modified := make([]bool, len(events))
	remaining := voided
	for _, idx := range lifoOrder {
		if !remaining.IsPositive() {
			break
		}
		data := events[idx].PartnerAccounting.Data
		if data == nil || data.Basis == nil || data.Basis.CommissionID != row.Id {
			continue
		}
		beforeEligible := data.Basis.ReturnedEligible
		if data.ExternalReversal != nil {
			beforeEligible += data.ExternalReversal.Quota - data.ExternalReversal.ExcludedQuota
		}
		if err := restorePartnerReversedGross(data.Basis, beforeEligible); err != nil {
			return decimal.Zero, err
		}
		room := data.Basis.PostedGrossUSD.Sub(*data.Basis.ReversedGrossUSD).Sub(data.Basis.VoidedGrossUSD)
		if !room.IsPositive() {
			continue
		}
		take := decimal.Min(room, remaining)
		data.Basis.VoidedGrossUSD = data.Basis.VoidedGrossUSD.Add(take).Round(8)
		data.Basis.VoidReversedEligible = max(beforeEligible-data.Basis.AbsorbedEligible, 0)
		data.Basis.VoidReversedGrossUSD = *data.Basis.ReversedGrossUSD
		remaining = remaining.Sub(take)
		modified[idx] = true
	}
	for i := range events {
		if !modified[i] {
			continue
		}
		if err := saveAdtyPartnerEventFactsTx(tx, &events[i]); err != nil {
			return decimal.Zero, err
		}
	}
	return voided, nil
}

// Reconstruct only an intact, positive-only historical hour. Its saved rate,
// base and gross must agree with the durable events; unknown is never zero.
func restoreAdtyPartnerHourBasisTx(tx *gorm.DB, parent, child int, slot string, fresh map[string]bool) error {
	commission, err := adtyPartnerHourCommissionTx(tx, parent, child, slot)
	if err != nil || commission.Id == 0 {
		return err
	}
	var events []model.AdtySiteEarningEvent
	if err := tx.Where("site_id = ? AND projected = ? AND hour_slot = ?", child, true, slot).
		Order("created_at ASC, operation_key ASC").Find(&events).Error; err != nil {
		return err
	}
	ops, err := adtyBatchLoadBillingOpsTx(tx, events)
	if err != nil {
		return err
	}
	var prior, gross decimal.Decimal
	var restored []model.AdtySiteEarningEvent
	for index, event := range events {
		if fresh[event.OperationKey] {
			continue
		}
		if model.AdtyEarningIsSkipped(event.ReviewStatus) || event.ReviewStatus == model.AdtyEarningNeedsReview {
			continue
		}
		if event.Quota < 0 {
			return nil
		}
		if facts := event.PartnerAccounting.Data; facts != nil && facts.Settled {
			if facts.Basis == nil {
				return nil
			}
			prior = prior.Add(facts.Basis.PostedSupplyUSD)
			gross = gross.Add(facts.Basis.PostedGrossUSD)
			continue
		}
		var op *model.BillingOperation
		if value, ok := ops[event.OperationKey]; ok {
			op = &value
		}
		original := originalPartnerSale(event)
		_, platform, _, err := adtyDurableEarningSplitWithOp(&original, op)
		if err != nil {
			return err
		}
		supply := adtyPartnerEligibleSupplyUSD(&original, platform)
		next := prior.Add(supply)
		share := next.Mul(commission.Rate).Div(decimal.NewFromInt(100)).Round(8).
			Sub(prior.Mul(commission.Rate).Div(decimal.NewFromInt(100)).Round(8))
		facts := event.PartnerAccounting.Data
		if facts == nil {
			facts = &model.AdtyPartnerEventAccounting{Version: 1}
		}
		facts.Settled = true
		facts.Basis = &model.AdtyPartnerSpendBasis{CommissionID: commission.Id, Quota: int64(event.Quota),
			EligibleQuota: int64(event.Quota) - event.PartnerExcludedQuota, SupplyUSD: supply, GrossUSD: share,
			RatePercent: commission.Rate, PostedSupplyUSD: supply, PostedGrossUSD: share}
		event.PartnerAccounting.Data = facts
		restored = append(restored, event)
		prior, gross = next, gross.Add(share)
		// A late catch-up may have appended additional events. Only a complete
		// chronological prefix exactly matching the stored hour proves its basis.
		if prior.Equal(commission.BaseAmount) && gross.Equal(commission.CommissionAmount) {
			for i := range restored {
				if err := saveAdtyPartnerEventFactsTx(tx, &restored[i]); err != nil {
					return err
				}
			}
			// The original aggregate proves exactly this prefix was paid.
			// Later projection timestamps prove the remaining rows are catch-up,
			// even when created_at predates the original hour's posting.
			for _, later := range events[index+1:] {
				if later.PartnerAccounting.Data == nil && later.SettledAt > commission.SettleAt {
					fresh[later.OperationKey] = true
				}
			}
			return nil
		}
	}
	if prior.Equal(commission.BaseAmount) && gross.Equal(commission.CommissionAmount) {
		for i := range restored {
			if err := saveAdtyPartnerEventFactsTx(tx, &restored[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func adtyPartnerRefundSourcesTx(tx *gorm.DB, event model.AdtySiteEarningEvent) ([]model.AdtyPartnerRefundSource, error) {
	if facts := event.PartnerAccounting.Data; facts != nil && facts.SourcesKnown {
		var total, excluded, overlap, overlapExcluded int64
		seen := make(map[string]bool)
		for _, source := range facts.Sources {
			if source.Quota <= 0 || source.ExcludedQuota < 0 || source.ExcludedQuota > source.Quota || source.OperationKey == "" || seen[source.OperationKey] {
				return nil, model.ErrBillingOperationConflict
			}
			if source.ExternalOverlapQuota < 0 || source.ExternalOverlapQuota > source.Quota || source.ExternalOverlapExcludedQuota < 0 ||
				source.ExternalOverlapExcludedQuota > source.ExcludedQuota || source.ExternalOverlapExcludedQuota > source.ExternalOverlapQuota ||
				source.ExternalOverlapQuota-source.ExternalOverlapExcludedQuota > source.Quota-source.ExcludedQuota {
				return nil, model.ErrBillingOperationConflict
			}
			seen[source.OperationKey] = true
			if source.Quota > -int64(event.Quota)-total {
				return nil, model.ErrBillingOperationConflict
			}
			total += source.Quota
			excluded += source.ExcludedQuota
			overlap += source.ExternalOverlapQuota
			overlapExcluded += source.ExternalOverlapExcludedQuota
		}
		if total != -int64(event.Quota) || excluded != -event.PartnerExcludedQuota ||
			overlap != facts.ExternalOverlapQuota || overlapExcluded != facts.ExternalOverlapExcludedQuota {
			return nil, model.ErrBillingOperationConflict
		}
		return facts.Sources, nil
	}
	root := strings.TrimSpace(event.RootOperationKey)
	if root == "" || root == event.OperationKey {
		return nil, nil
	}
	var originals []model.AdtySiteEarningEvent
	if err := tx.Where("site_id = ? AND user_id = ? AND quota > 0 AND created_at <= ? AND (operation_key = ? OR root_operation_key = ?)",
		event.SiteId, event.UserId, event.CreatedAt, root, root).Limit(2).Find(&originals).Error; err != nil {
		return nil, err
	}
	if len(originals) != 1 {
		return nil, nil
	}
	return []model.AdtyPartnerRefundSource{{OperationKey: originals[0].OperationKey,
		Quota: -int64(event.Quota), ExcludedQuota: -event.PartnerExcludedQuota}}, nil
}

// Both hourly posting and catch-up use event facts under the same two-site and
// wallet locks. The wallet keeps one hourly net posting, even when its supply
// nets to zero and refunds reverse a different rate from this hour's sales.
func settleAdtyPartnerEventsTx(tx *gorm.DB, parent, child *model.AdtySite, slot string, freshKeys []string, now int64) (bool, error) {
	if parent.Status == model.AdtySiteStatusDeleting || child.ReferrerSiteId != parent.Id {
		return false, nil
	}
	fresh := make(map[string]bool, len(freshKeys))
	for _, key := range freshKeys {
		fresh[key] = true
	}
	if err := restoreAdtyPartnerHourBasisTx(tx, parent.Id, child.Id, slot, fresh); err != nil {
		return false, err
	}
	commission, err := adtyPartnerHourCommissionTx(tx, parent.Id, child.Id, slot)
	if err != nil {
		return false, err
	}
	rate, _, err := resolveAdtyPartnerRatePercentTx(tx, child)
	if err != nil {
		return false, err
	}
	if commission.Id > 0 {
		rate = commission.Rate
	}
	var events []model.AdtySiteEarningEvent
	if err := tx.Where("site_id = ? AND projected = ? AND hour_slot = ?", child.Id, true, slot).
		Order("created_at ASC, operation_key ASC").Find(&events).Error; err != nil {
		return false, err
	}
	ops, err := adtyBatchLoadBillingOpsTx(tx, events)
	if err != nil {
		return false, err
	}
	roots, err := adtyBatchLoadPartnerRootCreatedAtTx(tx, events)
	if err != nil {
		return false, err
	}
	var prior decimal.Decimal
	for _, event := range events {
		if data := event.PartnerAccounting.Data; data != nil && data.Basis != nil {
			prior = prior.Add(data.Basis.SupplyUSD)
			if commission.Id == 0 {
				rate = data.Basis.RatePercent
			}
		}
	}
	held, err := adtySiteSettlementPositiveHeldTx(tx, parent.Id)
	if err != nil {
		return false, err
	}
	slices.SortStableFunc(events, func(a, b model.AdtySiteEarningEvent) int {
		// Establish same-batch sale bases before processing their refunds.
		if (a.Quota < 0) != (b.Quota < 0) {
			if a.Quota < 0 {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.OperationKey, b.OperationKey))
	})
	updated := make(map[string]model.AdtySiteEarningEvent)
	allowances := make(map[int]decimal.Decimal)
	sourceDeficits := make(map[int]decimal.Decimal)
	directPendingClaws := make(map[int]decimal.Decimal)
	pendingUnreleased := make(map[int]decimal.Decimal)
	newSales := make(map[string]bool)
	slotVoid := commission.Id > 0 && commission.Status == model.ReferralCommissionStatusVoid
	var supply, gross, newAllowance decimal.Decimal
	var keys []string
	for _, event := range events {
		if model.AdtyEarningIsSkipped(event.ReviewStatus) || event.ReviewStatus == model.AdtyEarningNeedsReview {
			continue
		}
		if data := event.PartnerAccounting.Data; data != nil && data.Settled {
			continue
		}
		// A pre-upgrade hour whose recorded aggregate could not be restored
		// is unknown, never proof that these old events have not been paid.
		if commission.Id > 0 && event.PartnerAccounting.Data == nil && !fresh[event.OperationKey] {
			continue
		}
		at := adtyPartnerCutoffTime(&event, roots)
		if at < child.ReferrerBoundAt || child.ReferrerStoppedAt > 0 && at > child.ReferrerStoppedAt || parent.ClosedAt > 0 && at > parent.ClosedAt {
			continue
		}
		data := event.PartnerAccounting.Data
		if data == nil {
			data = &model.AdtyPartnerEventAccounting{Version: 1}
			event.PartnerAccounting.Data = data
		}
		if event.Quota >= 0 {
			// Basis amounts describe the immutable original sale, while the
			// initial payout separately absorbs any pre-projection reversal.
			original := originalPartnerSale(event)
			var op *model.BillingOperation
			if value, ok := ops[event.OperationKey]; ok {
				op = &value
			}
			_, platform, _, err := adtyDurableEarningSplitWithOp(&original, op)
			if err != nil {
				return false, err
			}
			if data.Basis == nil {
				base := adtyPartnerEligibleSupplyUSD(&original, platform)
				share := prior.Add(base).Mul(rate).Div(decimal.NewFromInt(100)).Round(8).
					Sub(prior.Mul(rate).Div(decimal.NewFromInt(100)).Round(8))
				prior = prior.Add(base)
				data.Basis = &model.AdtyPartnerSpendBasis{Quota: int64(event.Quota), EligibleQuota: int64(event.Quota) - event.PartnerExcludedQuota,
					SupplyUSD: base, GrossUSD: share, RatePercent: rate}
				if err := saveAdtyPartnerEventFactsTx(tx, &event); err != nil {
					return false, err
				}
			}
			if held {
				continue
			}
			basis := data.Basis
			base, share := basis.SupplyUSD, basis.GrossUSD
			if basis.EligibleQuota > 0 {
				reversed := basis.ReturnedEligible
				if data.ExternalReversal != nil {
					reversed += data.ExternalReversal.Quota - data.ExternalReversal.ExcludedQuota
				}
				base = base.Sub(basis.SupplyUSD.Mul(decimal.NewFromInt(reversed)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8))
				share = share.Sub(basis.GrossUSD.Mul(decimal.NewFromInt(reversed)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8))
			}
			newSales[event.OperationKey] = true
			supply = supply.Add(base)
			if !slotVoid {
				// Late positive sales on an already-voided partner hour slot are never paid;
				// keep them out of gross/newAllowance so they cannot offset refund clawbacks.
				newAllowance = newAllowance.Add(share)
				gross = gross.Add(share)
			}
		} else {
			sources, err := adtyPartnerRefundSourcesTx(tx, event)
			if err != nil {
				return false, err
			}
			if len(sources) == 0 {
				continue
			}
			originals := make(map[string]model.AdtySiteEarningEvent)
			nextAllowances := maps.Clone(allowances)
			nextSourceDeficits := maps.Clone(sourceDeficits)
			nextDirectPendingClaws := maps.Clone(directPendingClaws)
			nextPendingUnreleased := maps.Clone(pendingUnreleased)
			nextNewAllowance := newAllowance
			var refundSupply, refundGross, netRefundGross decimal.Decimal
			complete := true
			for _, source := range sources {
				quota := source.Quota - source.ExternalOverlapQuota
				excluded := source.ExcludedQuota - source.ExternalOverlapExcludedQuota
				if quota == 0 {
					continue
				}
				original, ok := updated[source.OperationKey]
				if !ok {
					if err := tx.Where("operation_key = ? AND site_id = ? AND user_id = ? AND quota > 0", source.OperationKey, child.Id, event.UserId).First(&original).Error; err != nil {
						return false, err
					}
				}
				if original.CreatedAt > event.CreatedAt || original.SiteId != event.SiteId || original.UserId != event.UserId || original.SiteOwnerUserId != event.SiteOwnerUserId {
					return false, model.ErrBillingOperationConflict
				}
				if model.AdtyEarningIsSkipped(original.ReviewStatus) {
					continue
				}
				if original.PartnerAccounting.Data == nil || original.PartnerAccounting.Data.Basis == nil {
					if err := restoreAdtyPartnerHourBasisTx(tx, parent.Id, child.Id, original.HourSlot, fresh); err != nil {
						return false, err
					}
					if err := tx.Where("operation_key = ?", source.OperationKey).First(&original).Error; err != nil {
						return false, err
					}
				}
				facts := original.PartnerAccounting.Data
				if facts == nil || facts.Basis == nil {
					complete = false
					break
				}
				copyFacts, basis := *facts, *facts.Basis
				copyFacts.Basis = &basis
				original.PartnerAccounting.Data = &copyFacts
				eligible := quota - excluded
				reversedQuota, reversedEligible := basis.ReturnedQuota, basis.ReturnedEligible
				if external := facts.ExternalReversal; external != nil {
					reversedQuota += external.Quota
					reversedEligible += external.Quota - external.ExcludedQuota
				}
				if quota > basis.Quota-reversedQuota || eligible > basis.EligibleQuota-reversedEligible || excluded > basis.Quota-basis.EligibleQuota-(reversedQuota-reversedEligible) {
					return false, model.ErrBillingOperationConflict
				}
				var take decimal.Decimal
				var sourceSupply decimal.Decimal
				if basis.EligibleQuota > 0 {
					// Initial netting and later voids never created paid responsibility.
					if newSales[source.OperationKey] {
						if !slotVoid {
							take = originalPartnerReversalGross(&basis, reversedEligible, eligible)
						}
					} else {
						var err error
						take, err = postedPartnerReversalGross(&basis, reversedEligible, eligible)
						if err != nil {
							return false, err
						}
					}
					sourceSupply = basis.SupplyUSD.Mul(decimal.NewFromInt(reversedEligible + eligible)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8).
						Sub(basis.SupplyUSD.Mul(decimal.NewFromInt(reversedEligible)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8))
				}
				directClaw := decimal.Zero
				if !facts.Settled && !newSales[source.OperationKey] {
					// No commission was paid: cancel its future base, without
					// creating debt or taking another order's money.
					take, sourceSupply = decimal.Zero, decimal.Zero
				} else if newSales[source.OperationKey] {
					if !slotVoid {
						nextNewAllowance = nextNewAllowance.Sub(take)
					}
				} else if basis.CommissionID > 0 {
					var originalCommission model.ReferralCommission
					if err := tx.Where("id = ? AND program_kind = ? AND site_id = ? AND referred_site_id = ?", basis.CommissionID, model.ReferralProgramSitePartner, parent.Id, child.Id).First(&originalCommission).Error; err != nil {
						return false, err
					}
					allowance, found := nextAllowances[basis.CommissionID]
					if !found {
						allowance = decimal.Max(originalCommission.CommissionAmount, decimal.Zero)
						if originalCommission.RefundableCommissionUSD != nil {
							allowance = *originalCommission.RefundableCommissionUSD
						} else if originalCommission.Status == model.ReferralCommissionStatusVoid {
							// Legacy pre-upgrade voided row never recorded refundable_commission_usd:
							// only already credited, offset-applied, or clawed amounts stay reversible.
							paid := decimal.Max(originalCommission.CreditedUSD.Add(originalCommission.OffsetAppliedUSD).Add(originalCommission.ClawedUSD), decimal.Zero)
							allowance = decimal.Min(allowance, paid)
						}
					}
					take = decimal.Max(decimal.Zero, decimal.Min(take, allowance))
					nextAllowances[basis.CommissionID] = allowance.Sub(take)
					if take.IsPositive() {
						// Cross-hour refunds targeting a still-pending earlier commission row must
						// directly cancel that row's unreleased balance rather than netting against
						// this hour's new sales (preserves per-row refundable conservation and freeze windows).
						if basis.CommissionID != commission.Id && originalCommission.Status == model.ReferralCommissionStatusPending {
							remPending, ok := nextPendingUnreleased[basis.CommissionID]
							if !ok {
								remPending = decimal.Max(
									originalCommission.CommissionAmount.Sub(originalCommission.OffsetAppliedUSD).Sub(originalCommission.CreditedUSD).Sub(originalCommission.ClawedUSD).Round(8),
									decimal.Zero,
								)
							}
							if remPending.IsPositive() {
								directClaw = decimal.Min(take, remPending).Round(8)
								nextPendingUnreleased[basis.CommissionID] = remPending.Sub(directClaw).Round(8)
								nextDirectPendingClaws[basis.CommissionID] = nextDirectPendingClaws[basis.CommissionID].Add(directClaw).Round(8)
							}
						}
						if residualTake := take.Sub(directClaw).Round(8); residualTake.IsPositive() {
							nextSourceDeficits[basis.CommissionID] = nextSourceDeficits[basis.CommissionID].Add(residualTake).Round(8)
						}
					}
				} else if take.IsPositive() {
					complete = false
					break
				}
				if basis.EligibleQuota > 0 && !newSales[source.OperationKey] {
					reversed := basis.ReversedGrossUSD.Add(take).Round(8)
					basis.ReversedGrossUSD = &reversed
				}
				basis.ReturnedQuota += quota
				basis.ReturnedEligible += eligible
				originals[source.OperationKey] = original
				refundGross = refundGross.Sub(take)
				netRefundGross = netRefundGross.Sub(take.Sub(directClaw))
				refundSupply = refundSupply.Sub(sourceSupply)
			}
			if !complete {
				continue
			}
			maps.Copy(updated, originals)
			allowances, sourceDeficits, newAllowance = nextAllowances, nextSourceDeficits, nextNewAllowance
			directPendingClaws, pendingUnreleased = nextDirectPendingClaws, nextPendingUnreleased
			data.SourcesKnown, data.Sources, data.RefundGross, data.RefundSupply = true, sources, refundGross, refundSupply
			supply, gross = supply.Add(refundSupply), gross.Add(netRefundGross)
		}
		data.Settled = true
		updated[event.OperationKey] = event
		keys = append(keys, event.OperationKey)
	}
	if len(keys) == 0 {
		return false, nil
	}
	ok, err := settleSitePartnerHourTxWithCutoff(tx, parent, child, slot, supply.Round(8), adtyHourlyStringBatchHash(keys), now, true, adtyPartnerHourSnapshot{
		GrossUSD: gross.Round(8), RatePercent: rate, PreferredTargets: sourceDeficits, DirectPendingClaws: directPendingClaws,
	})
	if err != nil || !ok {
		return false, err
	}
	posted, err := adtyPartnerHourCommissionTx(tx, parent.Id, child.Id, slot)
	if err != nil {
		return false, err
	}
	if posted.Id == 0 {
		return false, model.ErrBillingOperationConflict
	}
	allowance, found := allowances[posted.Id]
	if !found {
		allowance = decimal.Max(commission.CommissionAmount, decimal.Zero)
		if commission.RefundableCommissionUSD != nil {
			allowance = *commission.RefundableCommissionUSD
		} else if commission.Status == model.ReferralCommissionStatusVoid {
			paid := decimal.Max(commission.CreditedUSD.Add(commission.OffsetAppliedUSD).Add(commission.ClawedUSD), decimal.Zero)
			allowance = decimal.Min(allowance, paid)
		}
	}
	if commission.Status == model.ReferralCommissionStatusVoid {
		// The hour's late positive facts are retained without paying them.
		// They therefore add no reversible liability to the old paid sales.
		newAllowance = decimal.Zero
	}
	allowances[posted.Id] = allowance.Add(newAllowance)
	for key := range newSales {
		event := updated[key]
		basis := event.PartnerAccounting.Data.Basis
		basis.CommissionID = posted.Id
		basis.PostedSupplyUSD, basis.PostedGrossUSD = basis.SupplyUSD, basis.GrossUSD
		if basis.EligibleQuota > 0 {
			reversed := basis.ReturnedEligible
			if facts := event.PartnerAccounting.Data.ExternalReversal; facts != nil {
				reversed += facts.Quota - facts.ExcludedQuota
			}
			basis.PostedSupplyUSD = basis.SupplyUSD.Sub(basis.SupplyUSD.Mul(decimal.NewFromInt(reversed)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8))
			basis.PostedGrossUSD = basis.GrossUSD.Sub(basis.GrossUSD.Mul(decimal.NewFromInt(reversed)).Div(decimal.NewFromInt(basis.EligibleQuota)).Round(8))
			basis.AbsorbedEligible = reversed
			basis.AbsorbedGrossUSD = basis.GrossUSD.Sub(basis.PostedGrossUSD)
		}
		if commission.Status == model.ReferralCommissionStatusVoid {
			basis.VoidedGrossUSD = basis.PostedGrossUSD
		}
		updated[key] = event
	}
	for _, id := range slices.Sorted(maps.Keys(allowances)) {
		if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", id).Update("refundable_commission_usd", allowances[id]).Error; err != nil {
			return false, err
		}
	}
	rows := slices.SortedFunc(maps.Values(updated), func(a, b model.AdtySiteEarningEvent) int { return cmp.Compare(a.OperationKey, b.OperationKey) })
	if err := tx.Select("OperationKey", "SiteId", "UserId", "PartnerAccounting").
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "operation_key"}}, DoUpdates: clause.AssignmentColumns([]string{"partner_accounting"})}).
		CreateInBatches(&rows, 500).Error; err != nil {
		return false, err
	}
	return true, nil
}
