package service

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const fundedSiteInviteSource = "site_invite_funded"
const legacyFrozenSiteInviteSource = "site_invite_legacy_frozen"

var errRetrySiteInviteFundingPreLock = errors.New("retry site invite funding billing operation pre-lock")

// preLockSiteInviteFundingOperationsTx locks the billing operations whose
// site_invite_funding JSON may be updated during hourly settlement in strict
// ascending operation_key order right after AdtySite and BEFORE acquiring any
// User, AdtyOperatingPrincipalEvent, ReferralCommission, or AdtySiteWallet
// locks, keeping the global lock order acyclic with ApplyBillingSettlement.
func preLockSiteInviteFundingOperationsTx(tx *gorm.DB, siteID, userID int, windowEnd int64, extraKeys []string) (map[string]struct{}, error) {
	hasOps, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil || !hasOps {
		return nil, err
	}
	var eventKeys []string
	if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
		Distinct("operation_key").
		Where("event_type = ? AND site_id = ? AND user_id = ? AND settled = ? AND created_at < ? AND direction = 'spend'",
			model.AdtyPrincipalEventTypeConsume, siteID, userID, false, windowEnd).
		Pluck("operation_key", &eventKeys).Error; err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(eventKeys)+len(extraKeys))
	for _, key := range eventKeys {
		if key != "" {
			keys = append(keys, key)
		}
	}
	for _, key := range extraKeys {
		if key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	var rootKeys []string
	for start := 0; start < len(keys); start += 1000 {
		var chunkRoots []string
		if err := tx.Model(&model.BillingOperation{}).
			Distinct("earning_root_key").
			Where("user_id = ? AND site_id = ? AND operation_key IN ? AND earning_root_key <> ''",
				userID, siteID, keys[start:min(start+1000, len(keys))]).
			Pluck("earning_root_key", &chunkRoots).Error; err != nil {
			return nil, err
		}
		rootKeys = append(rootKeys, chunkRoots...)
	}
	for _, rootKey := range rootKeys {
		if rootKey != "" {
			keys = append(keys, rootKey)
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	locked := make(map[string]struct{}, len(keys))
	for start := 0; start < len(keys); start += 1000 {
		var rows []struct {
			OperationKey string
		}
		if err := model.AdtyLockForUpdate(tx).
			Model(&model.BillingOperation{}).
			Select("operation_key").
			Where("user_id = ? AND site_id = ? AND operation_key IN ?",
				userID, siteID, keys[start:min(start+1000, len(keys))]).
			Order("operation_key ASC").
			Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			locked[row.OperationKey] = struct{}{}
		}
	}
	return locked, nil
}

func unprelockedSiteInviteFundingRoots(funded map[string]fundedSiteInviteSpend, locked map[string]struct{}) []string {
	var missing []string
	for _, decision := range funded {
		if !decision.legacyEntitlement && !decision.funded {
			continue
		}
		key := decision.operation.OperationKey
		if key == "" {
			continue
		}
		if _, ok := locked[key]; !ok {
			missing = append(missing, key)
		}
	}
	if len(missing) > 1 {
		slices.Sort(missing)
		missing = slices.Compact(missing)
	}
	return missing
}

// Resolve children to their accepted request. Read only so estimators stay
// lock-free; settleSiteInviteConsumeHourTx pre-locks root operations in
// operation_key ASC order right after AdtySite and before payer/wallet locks.
func siteInviteFundingOperationsTx(tx *gorm.DB, siteID, userID int, events []deliveredReferralEvent) (map[string]model.BillingOperation, error) {
	byKey := make(map[string]model.BillingOperation)
	keys := make([]string, 0, len(events))
	for _, event := range events {
		if event.Direction == "spend" {
			keys = append(keys, event.OperationKey)
		}
	}
	for start := 0; start < len(keys); start += 1000 {
		var rows []model.BillingOperation
		if err := tx.Where("operation_key IN ? AND user_id = ? AND site_id = ?", keys[start:min(start+1000, len(keys))], userID, siteID).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			byKey[row.OperationKey] = row
		}
	}
	var missing []string
	for _, row := range byKey {
		if row.EarningRootKey != "" && row.EarningRootKey != row.OperationKey {
			if _, ok := byKey[row.EarningRootKey]; !ok {
				missing = append(missing, row.EarningRootKey)
			}
		}
	}
	for start := 0; start < len(missing); start += 1000 {
		var rows []model.BillingOperation
		if err := tx.Where("operation_key IN ? AND user_id = ? AND site_id = ?", missing[start:min(start+1000, len(missing))], userID, siteID).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			byKey[row.OperationKey] = row
		}
	}
	return byKey, nil
}

type fundedSiteInviteSpend struct {
	operation         model.BillingOperation
	eligible          bool
	funded            bool
	legacyEntitlement bool
}

func splitSiteInviteFundingTx(tx *gorm.DB, site *model.AdtySite, inviteeID int, events []deliveredReferralEvent) ([]deliveredReferralEvent, map[string]fundedSiteInviteSpend, error) {
	ops, err := siteInviteFundingOperationsTx(tx, site.Id, inviteeID, events)
	if err != nil {
		return nil, nil, err
	}
	legacy := make([]deliveredReferralEvent, 0, len(events))
	funded := make(map[string]fundedSiteInviteSpend)
	for _, event := range events {
		if event.Direction == "refund" {
			legacy = append(legacy, event)
			continue
		}
		op := ops[event.OperationKey]
		root := op
		if r, ok := ops[op.EarningRootKey]; ok {
			root = r
		}
		snapshot := root.SiteInviteFunding.Data
		if snapshot != nil && snapshot.Version == model.SiteInviteFundingLegacy {
			if !snapshot.TermsCaptured {
				if site.InviteFundingStartedAtUS > 0 {
					return nil, nil, fmt.Errorf("%w: pre-deployment site invite request %s has no acceptance terms", errReferralRefundNeedsReview, root.OperationKey)
				}
				legacy = append(legacy, event)
				continue
			}
			eligible := snapshot.Eligible
			if eligible {
				cutoff, err := teamReferralCutoff(tx, snapshot.InviterID, inviteeID)
				if err != nil {
					return nil, nil, err
				}
				eligible = cutoff == 0 || event.DeliveryAt < cutoff
			}
			funded[event.OperationKey] = fundedSiteInviteSpend{
				operation: root, eligible: eligible, legacyEntitlement: true,
			}
			continue
		}
		if snapshot == nil {
			if site.InviteFundingStartedAtUS == 0 {
				legacy = append(legacy, event)
				continue
			}
			return nil, nil, fmt.Errorf("%w: site invite request %s has no persisted acceptance decision", errReferralRefundNeedsReview, root.OperationKey)
		}
		if snapshot.Version != model.SiteInviteFundingV1 {
			return nil, nil, fmt.Errorf("unknown site invite funding version %d for %s", snapshot.Version, root.OperationKey)
		}
		decision := fundedSiteInviteSpend{operation: root, funded: snapshot.Reason == ""}
		if decision.funded {
			if root.State != model.BillingSettled || (root.OperationKey != event.OperationKey && (!root.TaskDeliveryRequired || op.Kind != "task")) {
				return nil, nil, model.ErrBillingOperationConflict
			}
			cutoff, err := teamReferralCutoff(tx, snapshot.InviterID, inviteeID)
			if err != nil {
				return nil, nil, err
			}
			decision.eligible = cutoff == 0 || event.DeliveryAt < cutoff
		}
		funded[event.OperationKey] = decision
	}
	return legacy, funded, nil
}

func postFundedSiteInviteSpendsTx(tx *gorm.DB, spends []model.AdtyOperatingPrincipalEvent, funded map[string]fundedSiteInviteSpend, slot string, now int64, effects *referralPostingEffects) ([]model.AdtyOperatingPrincipalEvent, error) {
	if len(funded) == 0 {
		return spends, nil
	}
	legacy := make([]model.AdtyOperatingPrincipalEvent, 0, len(spends))
	type promiseSpends struct {
		decision fundedSiteInviteSpend
		spends   []model.AdtyOperatingPrincipalEvent
	}
	var promises []promiseSpends
	byRoot := make(map[string]int)
	for _, spend := range spends {
		decision, ok := funded[spend.OperationKey]
		if !ok {
			legacy = append(legacy, spend)
			continue
		}
		index, exists := byRoot[decision.operation.OperationKey]
		if !exists {
			index = len(promises)
			byRoot[decision.operation.OperationKey] = index
			promises = append(promises, promiseSpends{decision: decision})
		}
		if promises[index].decision.eligible != decision.eligible {
			return nil, model.ErrBillingOperationConflict
		}
		promises[index].spends = append(promises[index].spends, spend)
	}
	for _, promise := range promises {
		decision := promise.decision
		spend := promise.spends[0]
		spend.OperationKey = decision.operation.OperationKey
		spend.Quota, spend.AmountUSD = 0, decimal.Zero
		parts := make([]decimal.Decimal, len(promise.spends))
		for _, part := range promise.spends {
			spend.Quota += part.Quota
			spend.AmountUSD = spend.AmountUSD.Add(part.AmountUSD)
		}
		if decision.eligible && spend.Quota > 0 {
			var prior decimal.Decimal
			snapshot := decision.operation.SiteInviteFunding.Data
			if err := tx.Model(&model.ReferralCommission{}).
				Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND rate = ? AND hour_slot = ? AND (status NOT IN ? OR offset_applied_usd > 0)",
					model.ReferralProgramSiteInvite, spend.SiteId, snapshot.InviterID,
					spend.UserId, snapshot.Rate, slot,
					[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid}).
				Select("COALESCE(SUM(base_amount), 0)").Scan(&prior).Error; err != nil {
				return nil, err
			}
			for i, part := range promise.spends {
				next := prior.Add(part.AmountUSD)
				parts[i] = next.Mul(snapshot.Rate).Round(8).Sub(prior.Mul(snapshot.Rate).Round(8))
				prior = next
			}
		}
		var basis referralSpendBasis
		if decision.legacyEntitlement {
			if err := postLegacySiteInviteSpendTx(tx, spend, &decision.operation, decision.eligible, slot, now, &basis, effects); err != nil {
				return nil, err
			}
		} else if decision.funded {
			if err := postFundedSiteInviteSpendTx(tx, spend, &decision.operation, decision.eligible, slot, now, &basis, effects); err != nil {
				return nil, err
			}
		}
		// A task's root charge and upward adjustments share one promise and
		// one hold. Keep each original spend's exact share for later refunds.
		var allocated decimal.Decimal
		for _, part := range parts {
			allocated = allocated.Add(part)
		}
		if len(parts) > 0 && !allocated.Equal(basis.Gross) {
			return nil, model.ErrBillingOperationConflict
		}
		for i, part := range promise.spends {
			var previous referralSpendBasis
			if part.Metadata != "" {
				if err := common.UnmarshalJsonStr(part.Metadata, &previous); err != nil {
					return nil, err
				}
			}
			if err := saveReferralBasisTx(tx, part.Id, referralSpendBasis{
				TradeNo: basis.TradeNo, Gross: parts[i], Quota: part.Quota,
				ExternalReversed: previous.ExternalReversed, ExternalAbsorbed: previous.ExternalReversed,
			}); err != nil {
				return nil, err
			}
			if err := markReferralBatchTx(tx, []int64{part.Id}, slot); err != nil {
				return nil, err
			}
		}
	}
	return legacy, nil
}

func postLegacySiteInviteSpendTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent, op *model.BillingOperation, eligible bool, slot string, now int64, basis *referralSpendBasis, effects *referralPostingEffects) error {
	snapshot := op.SiteInviteFunding.Data
	var gross decimal.Decimal
	if eligible && spend.Quota > 0 {
		var prior decimal.Decimal
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND rate = ? AND hour_slot = ? AND (status NOT IN ? OR offset_applied_usd > 0)",
				model.ReferralProgramSiteInvite, spend.SiteId, snapshot.InviterID, spend.UserId, snapshot.Rate, slot,
				[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid}).
			Select("COALESCE(SUM(base_amount), 0)").Scan(&prior).Error; err != nil {
			return err
		}
		gross = prior.Add(spend.AmountUSD).Mul(snapshot.Rate).Round(8).Sub(prior.Mul(snapshot.Rate).Round(8))
	}
	if eligible && spend.Quota > 0 {
		tradeNo := "site_invite_legacy:" + op.OperationKey
		if snapshot.Posted {
			tradeNo = compactSiteInviteHoldIdemBase("site_invite_legacy", fmt.Sprintf("%s:%s:%d", op.OperationKey, slot, spend.Id))
		}
		status := model.AdtySiteCommissionPendingCoverage
		if gross.IsZero() {
			status = model.AdtySiteCommissionAvailable
		} else if snapshot.RiskHeld {
			status = model.AdtySiteCommissionRiskHeld
		}
		row := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
			SiteId: spend.SiteId, InviterId: snapshot.InviterID, InviteeId: spend.UserId, TradeNo: tradeNo,
			FaceUSD: spend.AmountUSD, Rate: snapshot.Rate, AmountUSD: gross, Status: status,
			PendingCoverageCap: snapshot.PendingCoverageCap, ObservationDays: snapshot.ObservationDays, CreatedAt: now,
		})
		row.SourceType = legacyFrozenSiteInviteSource
		row.HourSlot = slot
		row.RefundableCommissionUSD = &gross
		row.SettlementBaseAmount = spend.AmountUSD
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if status == model.AdtySiteCommissionPendingCoverage {
			marginChanged, err := coverAdtySiteInviteCommissionTx(tx, int64(row.Id), time.Unix(now, 0), false)
			if err != nil {
				return err
			}
			effects.marginChanged = effects.marginChanged || marginChanged
		}
		basis.TradeNo, basis.Gross = tradeNo, gross
		effects.settled = effects.settled || gross.IsPositive()
	}
	snapshot.Posted = true
	return tx.Model(op).Update("site_invite_funding", op.SiteInviteFunding).Error
}

func postFundedSiteInviteSpendTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent, op *model.BillingOperation, eligible bool, slot string, now int64, basis *referralSpendBasis, effects *referralPostingEffects) error {
	snapshot := op.SiteInviteFunding.Data
	var gross decimal.Decimal
	if eligible && spend.Quota > 0 {
		var prior decimal.Decimal
		if err := tx.Model(&model.ReferralCommission{}).
			Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND invitee_user_id = ? AND rate = ? AND hour_slot = ? AND (status NOT IN ? OR offset_applied_usd > 0)",
				model.ReferralProgramSiteInvite, spend.SiteId, snapshot.InviterID, spend.UserId, snapshot.Rate, slot,
				[]string{model.AdtySiteCommissionClawedBack, model.ReferralCommissionStatusVoid}).
			Select("COALESCE(SUM(base_amount), 0)").Scan(&prior).Error; err != nil {
			return err
		}
		gross = prior.Add(spend.AmountUSD).Mul(snapshot.Rate).Round(8).Sub(prior.Mul(snapshot.Rate).Round(8))
	}
	if err := reduceSiteInviteFundingTx(tx, op, gross, "posting"); err != nil {
		return err
	}

	if eligible && spend.Quota > 0 {
		ref := compactSiteInviteHoldIdemBase("invite", op.OperationKey)
		row := model.AdtySiteInviteCommission{
			SiteId: spend.SiteId, InviterId: snapshot.InviterID, InviteeId: spend.UserId, TradeNo: ref,
			FaceUSD: spend.AmountUSD, Rate: snapshot.Rate, AmountUSD: gross,
			EarningsHoldUSD: snapshot.EarningsUSD, MarginHoldUSD: snapshot.MarginUSD, CoveredUSD: gross,
			ObservationDays: snapshot.ObservationDays, Status: model.AdtySiteCommissionCovered, CreatedAt: now,
		}
		switch {
		case gross.IsZero():
			row.Status = model.AdtySiteCommissionAvailable
		case snapshot.RiskHeld:
			row.Status = model.AdtySiteCommissionRiskHeld
		default:
			row.CoveredAt = now
			row.AvailableAt = now + snapshot.ObservationDays*86400
		}
		raw := model.FromAdtySiteInviteCommission(row)
		raw.SourceType = fundedSiteInviteSource
		raw.HourSlot = slot
		raw.RefundableCommissionUSD = &gross
		raw.SettlementBaseAmount = spend.AmountUSD
		if err := tx.Create(&raw).Error; err != nil {
			return err
		}
		row.Id = int64(raw.Id)
		if row.Status == model.AdtySiteCommissionCovered && snapshot.ObservationDays == 0 {
			if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
				return err
			}
			marginChanged, err := markSiteCommissionCovered(tx, &row, time.Unix(now, 0), 0)
			if err != nil {
				return err
			}
			effects.marginChanged = effects.marginChanged || marginChanged
		}
		basis.TradeNo, basis.Gross = ref, gross
		effects.settled = effects.settled || gross.IsPositive()
	}

	// The hold now belongs to the commission, or has been released. Keep
	// the original acceptance facts available to future refund processing.
	snapshot.Posted = true
	return tx.Model(op).Update("site_invite_funding", op.SiteInviteFunding).Error
}

// Split exact reversals before the legacy relationship-wide clawback. An
// already delivered amount goes to the original relationship's offset;
// an unspent hold can only be released from the named commission.
func reverseFundedSiteInviteCommissionsTx(tx *gorm.DB, siteID, inviteeID int, batch *referralConsumeBatch, marginChanged *bool) (*referralConsumeBatch, error) {
	if len(batch.byTrade) == 0 {
		return batch, nil
	}
	keys := make([]string, 0, len(batch.byTrade))
	for key := range batch.byTrade {
		keys = append(keys, key)
	}
	var rows []model.ReferralCommission
	if err := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND source_type = ? AND site_id = ? AND invitee_user_id = ? AND source_trade_no IN ?",
		model.ReferralProgramSiteInvite, fundedSiteInviteSource, siteID, inviteeID, keys).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return batch, nil
	}
	if err := preLockAdtySiteWalletsTx(tx, siteID, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
		return nil, err
	}
	legacy := *batch
	legacy.byTrade = maps.Clone(batch.byTrade)
	for _, raw := range rows {
		take, allowance := refundableReferralCommission(raw, batch.byTrade[raw.SourceTradeNo])
		delete(legacy.byTrade, raw.SourceTradeNo)
		if !take.IsPositive() {
			continue
		}
		row := raw.ToAdtySiteInviteCommission()
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{
			SiteID:    siteID,
			AccountID: row.InviterId,
		}); err != nil {
			return nil, err
		}
		release := decimal.Min(take, siteInviteCommissionFree(&row), decimal.Max(decimal.Zero, row.AmountUSD.Sub(row.ClawedUSD)))
		beforeMargin := row.MarginHoldUSD
		if release.IsPositive() {
			idem := compactSiteInviteHoldIdemBase("funded-refund", fmt.Sprint(batch.ids))
			if err := consumeSiteCommissionHoldTx(tx, &row, release, true, idem); err != nil {
				return nil, err
			}
		}
		*marginChanged = *marginChanged || row.MarginHoldUSD.LessThan(beforeMargin)
		if remainder := take.Sub(release); remainder.IsPositive() {
			if _, _, err := applySiteInviteCrossBucketOffsetTx(tx, siteID, row.InviterId, row.InviteeId, remainder.Neg()); err != nil {
				return nil, err
			}
		}
		clawed := row.ClawedUSD.Add(release)
		updates := map[string]any{
			"clawed_usd": clawed, "covered_usd": decimal.Max(decimal.Zero, row.CoveredUSD.Sub(release)),
			"refundable_commission_usd": allowance,
		}
		if clawed.GreaterThanOrEqual(row.AmountUSD) {
			updates["status"] = model.AdtySiteCommissionClawedBack
		}
		if err := tx.Model(&raw).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	return &legacy, nil
}
