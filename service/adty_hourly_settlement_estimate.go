package service

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type ReferralHourEstimate struct {
	PendingHourUSD         string `json:"pending_hour_usd,omitempty"`
	PendingHourNeedsReview bool   `json:"pending_hour_needs_review,omitempty"`
}

// ReferralProfileEstimate leaves the amount unset when a historical refund cannot be attributed.
func ReferralProfileEstimate(amount decimal.Decimal, err error) (ReferralHourEstimate, error) {
	if errors.Is(err, errReferralRefundNeedsReview) {
		return ReferralHourEstimate{PendingHourNeedsReview: true}, nil
	}
	if err != nil {
		return ReferralHourEstimate{}, err
	}
	return ReferralHourEstimate{PendingHourUSD: decimal.Max(decimal.Zero, amount).Round(8).String()}, nil
}

// GetAdtySiteCurrentHourEstimate returns the real-time unsettled revenue, supply cost, and site earning spread.
func GetAdtySiteCurrentHourEstimate(siteID int) (AdtySiteHourEstimate, error) {
	return getAdtySiteCurrentHourEstimateScoped(siteID, 0, time.Now())
}

func getAdtySiteCurrentHourEstimateScoped(siteID, ownerID int, now time.Time) (AdtySiteHourEstimate, error) {
	var est AdtySiteHourEstimate
	if siteID <= 0 || model.DB == nil {
		return est, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasTable {
		return est, err
	}
	hourStart := now.Truncate(time.Hour).Unix()
	delivery, err := billingDeliveryTimeTx(model.DB, "e.created_at * 1000000")
	if err != nil {
		return est, err
	}
	const batchSize = 500
	lastOpKey := ""
	for {
		q := model.DB.Table("adty_site_earning_events AS e").Where("site_id = ? AND projected = ? AND (review_status <> ? OR review_status IS NULL) AND operation_key > ?",
			siteID, false, model.AdtyEarningNeedsReview, lastOpKey)
		if ownerID > 0 {
			q = q.Scopes(model.AdtyFinancialOwnerScope(siteID, ownerID))
		}
		var rows []adtyEarningDeliveryRow
		if err := q.Select("e.*, ? AS delivery_at", delivery).Order("operation_key ASC").Limit(batchSize).Find(&rows).Error; err != nil {
			return est, err
		}
		if len(rows) == 0 {
			break
		}
		lastOpKey = rows[len(rows)-1].OperationKey
		events, err := adtyDeliveredEstimateEvents(model.DB, rows)
		if err != nil {
			return est, err
		}
		opsByKey, err := adtyBatchLoadBillingOpsTx(model.DB, events)
		if err != nil {
			return est, err
		}
		for i := range events {
			ev := &events[i]
			var opPtr *model.BillingOperation
			if op, found := opsByKey[ev.OperationKey]; found {
				opCopy := op
				opPtr = &opCopy
			}
			revenue, platform, earning, err := adtyDurableEarningSplitWithOp(ev, opPtr)
			if err != nil {
				return est, err
			}
			if !model.AdtyEarningIsSkipped(ev.ReviewStatus) {
				est.allPendingEarningUSD = est.allPendingEarningUSD.Add(earning)
			}
			if ev.CreatedAt < hourStart || ev.CreatedAt >= hourStart+3600 {
				continue
			}
			est.PendingRevenueUSD = est.PendingRevenueUSD.Add(revenue)
			est.PendingPlatformUSD = est.PendingPlatformUSD.Add(platform)
			if !model.AdtyEarningIsSkipped(ev.ReviewStatus) {
				est.PendingEarningUSD = est.PendingEarningUSD.Add(earning)
			}
		}
		if len(rows) < batchSize {
			break
		}
	}
	est.allPendingEarningUSD = est.allPendingEarningUSD.Round(8)
	est.PendingRevenueUSD = est.PendingRevenueUSD.Round(8)
	est.PendingPlatformUSD = est.PendingPlatformUSD.Round(8)
	est.PendingEarningUSD = est.PendingEarningUSD.Round(8)
	return est, nil
}

const adtyEstimateInChunkSize = 1000

func adtyReadCommissionOffsetPending(scope, ownerKey string) (decimal.Decimal, error) {
	if model.DB == nil || scope == "" || ownerKey == "" {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyCommissionOffset{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	var row model.AdtyCommissionOffset
	res := model.DB.Select("pending_negative_usd").
		Where("scope = ? AND owner_key = ?", scope, ownerKey).
		Limit(1).
		Find(&row)
	if res.Error != nil {
		return decimal.Zero, res.Error
	}
	if res.RowsAffected == 0 || !row.PendingNegativeUSD.IsPositive() {
		return decimal.Zero, nil
	}
	return row.PendingNegativeUSD.Round(8), nil
}

// GetAdtySitePartnerPendingHourUSD returns the estimated partner referral commission pending
// hourly settlement for referrerSiteID (total and per referred site), aligning with
// settlement eligibility windows (bound/stop/close cutoffs, original root consumption
// timestamp for refunds) and already-locked hour-slot commission rates.
func GetAdtySitePartnerPendingHourUSD(referrerSiteID int) (decimal.Decimal, map[int]decimal.Decimal, error) {
	bySite := make(map[int]decimal.Decimal)
	if referrerSiteID <= 0 || model.DB == nil {
		return decimal.Zero, bySite, nil
	}
	hasEventTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasEventTable {
		return decimal.Zero, bySite, err
	}
	hasCommTable, err := model.AdtyTableExists(model.DB, &model.ReferralCommission{})
	if err != nil {
		return decimal.Zero, bySite, err
	}
	loc, _, err := loadAdtyBusinessLocation()
	if err != nil {
		return decimal.Zero, bySite, err
	}
	var referrerSite model.AdtySite
	res := model.DB.Select("id", "status", "closed_at").Where("id = ?", referrerSiteID).Limit(1).Find(&referrerSite)
	if res.Error != nil {
		return decimal.Zero, bySite, res.Error
	}
	if res.RowsAffected == 0 || referrerSite.Status == model.AdtySiteStatusClosed || referrerSite.Status == model.AdtySiteStatusDeleting {
		return decimal.Zero, bySite, nil
	}

	var referredSites []model.AdtySite
	if err := model.DB.Select("id", "tier_code", "referrer_rate", "referrer_inheritance_basis", "referrer_bound_at", "referrer_stopped_at").
		Where("referrer_site_id = ? AND id <> ?", referrerSiteID, referrerSiteID).
		Find(&referredSites).Error; err != nil {
		return decimal.Zero, bySite, err
	}
	if len(referredSites) == 0 {
		return decimal.Zero, bySite, nil
	}

	total := decimal.Zero
	usedOwn := decimal.Zero
	delivery, err := billingDeliveryTimeTx(model.DB, "e.created_at * 1000000")
	if err != nil {
		return decimal.Zero, bySite, err
	}
	for i := range referredSites {
		child := referredSites[i]
		liveRatePercent, _, rateErr := resolveAdtyPartnerRatePercentTx(model.DB, &child)
		if rateErr != nil {
			return decimal.Zero, bySite, rateErr
		}
		stopCutoff := child.ReferrerStoppedAt
		if referrerSite.ClosedAt > 0 && (stopCutoff == 0 || referrerSite.ClosedAt < stopCutoff) {
			stopCutoff = referrerSite.ClosedAt
		}
		supplyBySlot := make(map[string]decimal.Decimal)
		const batchSize = 500
		lastOpKey := ""
		for {
			q := model.DB.Table("adty_site_earning_events AS e").Where("site_id = ? AND projected = ? AND (review_status IS NULL OR review_status NOT IN ?) AND operation_key > ?",
				child.Id, false, []string{model.AdtyEarningNeedsReview, model.AdtyEarningOriginalSkipped, model.AdtyEarningTaskUnearned}, lastOpKey)
			var rows []adtyEarningDeliveryRow
			if err := q.Select("e.*, ? AS delivery_at", delivery).Order("operation_key ASC").Limit(batchSize).Find(&rows).Error; err != nil {
				return decimal.Zero, bySite, err
			}
			if len(rows) == 0 {
				break
			}
			lastOpKey = rows[len(rows)-1].OperationKey
			events, err := adtyDeliveredEstimateEvents(model.DB, rows)
			if err != nil {
				return decimal.Zero, bySite, err
			}
			opsByKey, err := adtyBatchLoadBillingOpsTx(model.DB, events)
			if err != nil {
				return decimal.Zero, bySite, err
			}
			rootCreated, err := adtyBatchLoadPartnerRootCreatedAtTx(model.DB, events)
			if err != nil {
				return decimal.Zero, bySite, err
			}
			for j := range events {
				ev := &events[j]
				partnerAt := adtyPartnerCutoffTime(ev, rootCreated)
				if child.ReferrerBoundAt > 0 && partnerAt < child.ReferrerBoundAt {
					continue
				}
				if stopCutoff > 0 && partnerAt > stopCutoff {
					continue
				}
				var opPtr *model.BillingOperation
				if op, found := opsByKey[ev.OperationKey]; found {
					opCopy := op
					opPtr = &opCopy
				}
				_, platform, _, err := adtyDurableEarningSplitWithOp(ev, opPtr)
				if err != nil {
					return decimal.Zero, bySite, err
				}
				eligible := adtyPartnerEligibleSupplyUSD(ev, platform)
				if eligible.IsZero() {
					continue
				}
				slot := strings.TrimSpace(ev.HourSlot)
				if slot == "" && ev.CreatedAt > 0 {
					slot = time.Unix(ev.CreatedAt, 0).In(loc).Format("2006-01-02T15")
				}
				supplyBySlot[slot] = supplyBySlot[slot].Add(eligible)
			}
			if len(rows) < batchSize {
				break
			}
		}
		if len(supplyBySlot) == 0 {
			continue
		}
		slots := make([]string, 0, len(supplyBySlot))
		for s := range supplyBySlot {
			slots = append(slots, s)
		}
		slices.Sort(slots)

		lockedBySlot := make(map[string]model.ReferralCommission)
		if hasCommTable {
			nonEmptySlots := make([]string, 0, len(slots))
			for _, s := range slots {
				if s != "" {
					nonEmptySlots = append(nonEmptySlots, s)
				}
			}
			for start := 0; start < len(nonEmptySlots); start += adtyEstimateInChunkSize {
				end := min(start+adtyEstimateInChunkSize, len(nonEmptySlots))
				var rows []model.ReferralCommission
				if err := model.DB.Select("hour_slot", "rate", "status", "commission_amount", "offset_applied_usd", "credited_usd", "clawed_usd").
					Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot IN ?",
						model.ReferralProgramSitePartner, referrerSiteID, child.Id, nonEmptySlots[start:end]).
					Find(&rows).Error; err != nil {
					return decimal.Zero, bySite, err
				}
				for _, r := range rows {
					lockedBySlot[r.HourSlot] = r
				}
			}
		}

		gross := decimal.Zero
		for _, slot := range slots {
			slotSupply := supplyBySlot[slot].Round(8)
			if slotSupply.IsZero() {
				continue
			}
			if locked, ok := lockedBySlot[slot]; ok {
				if locked.Status == model.ReferralCommissionStatusVoid {
					if slotSupply.IsPositive() {
						continue
					}
					if locked.Rate.IsPositive() {
						slotDelta := slotSupply.Mul(locked.Rate).Div(decimal.NewFromInt(100)).Round(8)
						voidedResidual := locked.CommissionAmount.Sub(locked.OffsetAppliedUSD).Sub(locked.CreditedUSD).Sub(locked.ClawedUSD).Round(8)
						if voidedResidual.IsNegative() {
							voidedResidual = decimal.Zero
						}
						excess := slotDelta.Abs().Sub(voidedResidual).Round(8)
						if excess.IsPositive() {
							gross = gross.Sub(excess)
						}
					}
					continue
				}
				if locked.Rate.IsPositive() {
					gross = gross.Add(slotSupply.Mul(locked.Rate).Div(decimal.NewFromInt(100)).Round(8))
				}
				continue
			}
			if liveRatePercent.IsPositive() {
				gross = gross.Add(slotSupply.Mul(liveRatePercent).Div(decimal.NewFromInt(100)).Round(8))
			}
		}
		gross = gross.Round(8)
		if !gross.IsPositive() {
			continue
		}
		pendingNeg, err := adtyReadCommissionOffsetPending(
			model.AdtyCommissionOffsetScopeSitePartner,
			fmt.Sprintf("partner:%d:%d", referrerSiteID, child.Id),
		)
		if err != nil {
			return decimal.Zero, bySite, err
		}
		usedOwn = usedOwn.Add(decimal.Min(gross, pendingNeg)).Round(8)
		eff := gross.Sub(pendingNeg).Round(8)
		if eff.IsPositive() {
			bySite[child.Id] = eff
			total = total.Add(eff)
		}
	}
	// Apply cross-bucket site-owner PendingNegativeUSD (site:<ref> + other partner:<ref>:* buckets)
	// matching real hourly settlement cross-bucket offset behavior (R5-P2-03 / P2-03).
	if total.IsPositive() {
		totalOwnerNeg, negErr := adtySiteOwnerPendingNegativeTx(model.DB, referrerSiteID, false)
		if negErr != nil {
			return decimal.Zero, bySite, negErr
		}
		childIDs := make([]int, 0, len(bySite))
		for cid := range bySite {
			childIDs = append(childIDs, cid)
		}
		sort.Ints(childIDs)
		crossNeg := totalOwnerNeg.Sub(usedOwn).Round(8)
		if crossNeg.IsPositive() {
			total = decimal.Zero
			for _, cid := range childIDs {
				rem := bySite[cid]
				if crossNeg.IsPositive() {
					if rem.LessThanOrEqual(crossNeg) {
						crossNeg = crossNeg.Sub(rem).Round(8)
						delete(bySite, cid)
						continue
					}
					rem = rem.Sub(crossNeg).Round(8)
					crossNeg = decimal.Zero
					bySite[cid] = rem
				}
				total = total.Add(rem)
			}
		}
	}
	return total.Round(8), bySite, nil
}

// GetAdtyMainReferralPendingHourUSD returns the estimated main-site referral commission
// pending hourly settlement for affiliateID.
func GetAdtyMainReferralPendingHourUSD(affiliateID int) (decimal.Decimal, error) {
	if affiliateID <= 0 || model.DB == nil || !Referral.IsEnabled() {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	var affiliate model.ReferralAffiliate
	if err := model.DB.Where("id = ?", affiliateID).Limit(1).Find(&affiliate).Error; err != nil {
		return decimal.Zero, err
	}
	if affiliate.Id == 0 || affiliate.Status != model.ReferralAffiliateStatusApproved || affiliate.SiteOwnerSince > 0 {
		return decimal.Zero, nil
	}
	var inviter model.User
	if err := model.DB.Select("id", "site_id", "status", "role").Where("id = ?", affiliate.UserId).Limit(1).Find(&inviter).Error; err != nil {
		return decimal.Zero, err
	}
	if inviter.Id == 0 || inviter.Status != common.UserStatusEnabled || inviter.SiteId != 0 || inviter.Role >= common.RoleAdminUser {
		return decimal.Zero, nil
	}
	rate, ok := AffiliateRate(&affiliate)
	if !ok || !rate.IsPositive() {
		return decimal.Zero, nil
	}
	var bindings []model.ReferralBinding
	if err := model.DB.Where("site_id = 0 AND affiliate_id = ? AND (risk_flag IS NULL OR risk_flag <> ?)",
		affiliateID, model.ReferralRiskSelfInvite).Find(&bindings).Error; err != nil {
		return decimal.Zero, err
	}
	if len(bindings) == 0 {
		return decimal.Zero, nil
	}
	candidateIDs := make([]int, 0, len(bindings))
	for _, b := range bindings {
		if b.InviteeUserId > 0 && b.InviteeUserId != affiliate.UserId {
			candidateIDs = append(candidateIDs, b.InviteeUserId)
		}
	}
	if len(candidateIDs) == 0 {
		return decimal.Zero, nil
	}
	return pendingReferralCommission(0, affiliate.UserId, affiliateID, candidateIDs, rate)
}

// GetAdtySiteInvitePendingHourUSD returns the estimated subsite customer invite commission
// pending hourly settlement for (siteID, inviterID).
func GetAdtySiteInvitePendingHourUSD(siteID, inviterID int) (decimal.Decimal, error) {
	if siteID <= 0 || inviterID <= 0 || model.DB == nil {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyOperatingPrincipalEvent{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	active, amount, err := estimateFundedSiteInvite(siteID, inviterID)
	if active || err != nil {
		return amount, err
	}
	legacyAmount, legacyErr := estimateLegacySiteInvite(siteID, inviterID)
	// The legacy internals own a separate read snapshot. If the irreversible
	// cutover happened during that read, do not return a live-rate estimate
	// that may include newly accepted, unfunded requests.
	if active, amount, err := estimateFundedSiteInvite(siteID, inviterID); active || err != nil {
		return amount, err
	}
	return legacyAmount, legacyErr
}

func estimateLegacySiteInvite(siteID, inviterID int) (decimal.Decimal, error) {
	siteRate, rateFound, rateErr := model.GetAdtySiteReferralRate(model.DB, siteID)
	if rateErr != nil {
		return decimal.Zero, rateErr
	}
	if !rateFound || !siteRate.Enabled {
		return decimal.Zero, nil
	}
	activeReferrer, err := isActiveSiteReferrerUserTx(model.DB, siteID, inviterID)
	if err != nil || !activeReferrer {
		return decimal.Zero, err
	}
	aff, affFound, err := loadSiteReferralAffiliateTx(model.DB, siteID, inviterID)
	if err != nil {
		return decimal.Zero, err
	}
	if affFound && aff.Status == model.AdtySiteAffiliateStatusDisabled {
		return decimal.Zero, nil
	}
	rate := siteRate.Rate
	if affFound && aff.RateOverride != nil {
		override := *aff.RateOverride
		if override.IsNegative() {
			override = decimal.Zero
		} else if override.GreaterThan(adtySiteMaxReferralRate) {
			override = adtySiteMaxReferralRate
		}
		rate = override
	}
	if !rate.IsPositive() {
		return decimal.Zero, nil
	}
	var invites []model.ReferralBinding
	if err := model.DB.Select("invitee_user_id").
		Where("site_id = ? AND inviter_user_id = ? AND (risk_flag IS NULL OR risk_flag <> ?)",
			siteID, inviterID, model.ReferralRiskSelfInvite).
		Find(&invites).Error; err != nil {
		return decimal.Zero, err
	}
	if len(invites) == 0 {
		return decimal.Zero, nil
	}
	inviteeIDs := make([]int, 0, len(invites))
	for _, inv := range invites {
		if inv.InviteeUserId > 0 && inv.InviteeUserId != inviterID {
			inviteeIDs = append(inviteeIDs, inv.InviteeUserId)
		}
	}
	if len(inviteeIDs) == 0 {
		return decimal.Zero, nil
	}
	return pendingReferralCommission(siteID, inviterID, inviterID, inviteeIDs, rate)
}

func estimateFundedSiteInvite(siteID, inviterID int) (active bool, amount decimal.Decimal, err error) {
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := tx.Select("id", "invite_funding_started_at_us").Where("id = ?", siteID).Limit(1).Find(&site).Error; err != nil {
			return err
		}
		hasCapturedTerms := site.InviteFundingStartedAtUS > 0
		if !hasCapturedTerms {
			var err error
			hasCapturedTerms, err = hasPendingLegacySiteInviteTermsTx(tx, &site, inviterID)
			if err != nil {
				return err
			}
		}
		if !hasCapturedTerms {
			return nil
		}
		active = true
		var err error
		amount, err = estimateFundedSiteInviteTx(tx, &site, inviterID)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return active, amount, err
}

func hasPendingLegacySiteInviteTermsTx(tx *gorm.DB, site *model.AdtySite, inviterID int) (bool, error) {
	hasBillingTable, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil || !hasBillingTable {
		return false, err
	}
	delivery, err := referralDeliveryTimeTx(tx)
	if err != nil {
		return false, err
	}
	bindings := tx.Model(&model.ReferralBinding{}).Select("invitee_user_id").
		Where("site_id = ? AND inviter_user_id = ? AND invitee_user_id <> ?", site.Id, inviterID, inviterID)
	const batchSize = 500
	lastOperationKey := ""
	for {
		var events []deliveredReferralEvent
		// The delivery expression is selected as an alias; repeat it as a bound
		// SQL expression because PostgreSQL does not allow SELECT aliases in WHERE.
		query := tx.Table("adty_operating_principal_events AS e").
			Select("e.*, ? AS delivery_at", delivery).
			Where("e.event_type = ? AND e.site_id = ? AND e.settled = ? AND e.direction <> ? AND e.operation_key > ?",
				model.AdtyPrincipalEventTypeConsume, site.Id, false, "refund", lastOperationKey).
			Where("(?) <> 0", delivery).
			Where("e.user_id IN (?)", bindings).
			Order("e.operation_key ASC").Limit(batchSize)
		if err := query.Find(&events).Error; err != nil {
			return false, err
		}
		if len(events) == 0 {
			return false, nil
		}
		lastOperationKey = events[len(events)-1].OperationKey
		byUser := make(map[int][]deliveredReferralEvent)
		for _, event := range events {
			byUser[event.UserId] = append(byUser[event.UserId], event)
		}
		for uid, userEvents := range byUser {
			ops, err := siteInviteFundingOperationsTx(tx, site.Id, uid, userEvents)
			if err != nil {
				return false, err
			}
			for _, event := range userEvents {
				operation := ops[event.OperationKey]
				if root, ok := ops[operation.EarningRootKey]; ok {
					operation = root
				}
				snapshot := operation.SiteInviteFunding.Data
				if snapshot != nil && snapshot.Version == model.SiteInviteFundingLegacy &&
					snapshot.TermsCaptured && snapshot.InviterID == inviterID {
					return true, nil
				}
			}
		}
		if len(events) < batchSize {
			return false, nil
		}
	}
}

func estimateFundedSiteInviteTx(tx *gorm.DB, site *model.AdtySite, inviterID int) (decimal.Decimal, error) {
	delivery, err := referralDeliveryTimeTx(tx)
	if err != nil {
		return decimal.Zero, err
	}
	bindings := tx.Model(&model.ReferralBinding{}).Select("invitee_user_id").
		Where("site_id = ? AND inviter_user_id = ? AND invitee_user_id <> ?", site.Id, inviterID, inviterID)
	principal := tx.Table("adty_operating_principal_events AS e").Select("e.*, ? AS delivery_at", delivery).
		Where("e.event_type = ? AND e.site_id = ? AND e.settled = ?", model.AdtyPrincipalEventTypeConsume, site.Id, false).
		Where("e.user_id IN (?)", bindings)
	var rows []deliveredReferralEvent
	if err := tx.Table("(?) AS p", principal).Where("p.delivery_at <> 0").Order("p.id").Find(&rows).Error; err != nil {
		return decimal.Zero, err
	}
	byUser := make(map[int][]deliveredReferralEvent)
	for _, row := range rows {
		if row.DeliveryAt < 0 {
			if row.Direction != "refund" {
				continue
			}
			posted, err := failedTaskRefundHasPosting(tx, row.AdtyOperatingPrincipalEvent)
			if err != nil {
				return decimal.Zero, err
			}
			if !posted {
				continue
			}
		}
		byUser[row.UserId] = append(byUser[row.UserId], row)
	}
	var total decimal.Decimal
	for inviteeID, delivered := range byUser {
		increment, err := estimateFundedSiteInviteeTx(tx, site, inviterID, inviteeID, delivered)
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(increment)
	}
	if total.IsPositive() {
		debt, err := adtySiteInvitePendingNegativeTx(tx, site.Id, inviterID, false)
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Sub(debt)
	}
	return decimal.Max(decimal.Zero, total.Round(8)), nil
}

func estimateFundedSiteInviteeTx(tx *gorm.DB, site *model.AdtySite, inviterID, inviteeID int, delivered []deliveredReferralEvent) (decimal.Decimal, error) {
	legacy, decisions, err := splitSiteInviteFundingTx(tx, site, inviteeID, delivered)
	if err != nil {
		return decimal.Zero, err
	}
	for _, row := range legacy {
		if row.Direction != "refund" {
			// Do not reprice a pre-cutover spend with a new policy.
			return decimal.Zero, fmt.Errorf("%w: pre-cutover site invite spend %d", errReferralRefundNeedsReview, row.Id)
		}
	}
	clocks := make(map[int64]int64, len(delivered))
	events := make([]model.AdtyOperatingPrincipalEvent, 0, len(delivered))
	for _, row := range delivered {
		clocks[row.Id] = absReferralDeliveryClock(row.DeliveryAt)
		events = append(events, row.AdtyOperatingPrincipalEvent)
	}
	batches, err := allocateReferralBatchesTx(tx, events, referralEstimateBases{}.reverse)
	if err != nil {
		return decimal.Zero, err
	}
	type rateHour struct {
		hour int64
		rate string
	}
	const hourMicros = int64(time.Hour / time.Microsecond)
	base := make(map[rateHour]decimal.Decimal)
	fractions := make(map[rateHour]decimal.Decimal)
	for _, group := range batches.timeline {
		if len(group.refunds.ids) > 0 {
			return decimal.Zero, fmt.Errorf("%w: refund without an original site invite charge", errReferralRefundNeedsReview)
		}
		for _, spend := range group.spends {
			decision := decisions[spend.OperationKey]
			if (!decision.funded && !decision.legacyEntitlement) || !decision.eligible {
				continue
			}
			snapshot := decision.operation.SiteInviteFunding.Data
			if snapshot.InviterID != inviterID {
				continue
			}
			key := rateHour{hour: clocks[spend.Id] / hourMicros, rate: snapshot.Rate.String()}
			base[key] = base[key].Add(spend.AmountUSD)
			fractions[key] = snapshot.Rate
		}
	}
	var amount decimal.Decimal
	for key, total := range base {
		increment, err := estimateReferralChargeIncrementTx(tx, site.Id, inviterID, inviteeID, key.hour*hourMicros, total, fractions[key])
		if err != nil {
			return decimal.Zero, err
		}
		amount = amount.Add(increment)
	}
	refunds, err := estimatePostedReferralRefundTx(tx, site.Id, inviterID, inviterID, inviteeID, batches, decimal.Zero, clocks)
	return amount.Sub(refunds), err
}
