package service

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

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
	const batchSize = 500
	lastOpKey := ""
	for {
		q := model.DB.Where("site_id = ? AND projected = ? AND (review_status <> ? OR review_status IS NULL) AND operation_key > ?",
			siteID, false, model.AdtyEarningNeedsReview, lastOpKey)
		if ownerID > 0 {
			q = q.Scopes(model.AdtyFinancialOwnerScope(siteID, ownerID))
		}
		var events []model.AdtySiteEarningEvent
		if err := q.Order("operation_key ASC").Limit(batchSize).Find(&events).Error; err != nil {
			return est, err
		}
		if len(events) == 0 {
			break
		}
		lastOpKey = events[len(events)-1].OperationKey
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
			if ev.ReviewStatus != model.AdtyEarningOriginalSkipped {
				est.allPendingEarningUSD = est.allPendingEarningUSD.Add(earning)
			}
			if ev.CreatedAt < hourStart || ev.CreatedAt >= hourStart+3600 {
				continue
			}
			est.PendingRevenueUSD = est.PendingRevenueUSD.Add(revenue)
			est.PendingPlatformUSD = est.PendingPlatformUSD.Add(platform)
			if ev.ReviewStatus != model.AdtyEarningOriginalSkipped {
				est.PendingEarningUSD = est.PendingEarningUSD.Add(earning)
			}
		}
		if len(events) < batchSize {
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
	if err := model.DB.Select("id", "tier_code", "referrer_rate", "referrer_bound_at", "referrer_stopped_at").
		Where("referrer_site_id = ? AND id <> ?", referrerSiteID, referrerSiteID).
		Find(&referredSites).Error; err != nil {
		return decimal.Zero, bySite, err
	}
	if len(referredSites) == 0 {
		return decimal.Zero, bySite, nil
	}

	total := decimal.Zero
	usedOwn := decimal.Zero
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
			q := model.DB.Where("site_id = ? AND projected = ? AND (review_status IS NULL OR review_status NOT IN ?) AND operation_key > ?",
				child.Id, false, []string{model.AdtyEarningNeedsReview, model.AdtyEarningOriginalSkipped}, lastOpKey)
			var events []model.AdtySiteEarningEvent
			if err := q.Order("operation_key ASC").Limit(batchSize).Find(&events).Error; err != nil {
				return decimal.Zero, bySite, err
			}
			if len(events) == 0 {
				break
			}
			lastOpKey = events[len(events)-1].OperationKey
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
			if len(events) < batchSize {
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
	if err := model.DB.Where("affiliate_id = ? AND (risk_flag IS NULL OR risk_flag <> ?)",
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
	eligibleIDs := make([]int, 0, len(candidateIDs))
	for start := 0; start < len(candidateIDs); start += adtyEstimateInChunkSize {
		end := min(start+adtyEstimateInChunkSize, len(candidateIDs))
		var chunkUsers []model.User
		if err := model.DB.Select("id").
			Where("id IN ? AND site_id = 0 AND role < ?", candidateIDs[start:end], common.RoleAdminUser).
			Find(&chunkUsers).Error; err != nil {
			return decimal.Zero, err
		}
		for _, u := range chunkUsers {
			eligibleIDs = append(eligibleIDs, u.Id)
		}
	}
	if len(eligibleIDs) == 0 {
		return decimal.Zero, nil
	}
	siteOwners := make(map[int]struct{})
	for start := 0; start < len(eligibleIDs); start += adtyEstimateInChunkSize {
		end := min(start+adtyEstimateInChunkSize, len(eligibleIDs))
		var chunkOwnerIDs []int
		if err := model.DB.Model(&model.ReferralAffiliate{}).
			Where("site_id = 0 AND user_id IN ? AND site_owner_since > 0", eligibleIDs[start:end]).
			Pluck("user_id", &chunkOwnerIDs).Error; err != nil {
			return decimal.Zero, err
		}
		for _, uid := range chunkOwnerIDs {
			siteOwners[uid] = struct{}{}
		}
	}
	finalIDs := make([]int, 0, len(eligibleIDs))
	for _, uid := range eligibleIDs {
		if _, isOwner := siteOwners[uid]; !isOwner {
			finalIDs = append(finalIDs, uid)
		}
	}
	if len(finalIDs) == 0 {
		return decimal.Zero, nil
	}

	netByUser := make(map[int]decimal.Decimal)
	for start := 0; start < len(finalIDs); start += adtyEstimateInChunkSize {
		end := min(start+adtyEstimateInChunkSize, len(finalIDs))
		var chunkSums []struct {
			UserId int             `gorm:"column:user_id"`
			NetUSD decimal.Decimal `gorm:"column:net_usd"`
		}
		if err := model.DB.Model(&model.AdtyOperatingPrincipalEvent{}).
			Select("user_id, COALESCE(SUM(amount_usd), 0) AS net_usd").
			Where("event_type = ? AND site_id = 0 AND settled = ? AND user_id IN ?", model.AdtyPrincipalEventTypeConsume, false, finalIDs[start:end]).
			Group("user_id").
			Scan(&chunkSums).Error; err != nil {
			return decimal.Zero, err
		}
		for _, row := range chunkSums {
			netByUser[row.UserId] = netByUser[row.UserId].Add(row.NetUSD)
		}
	}

	total := decimal.Zero
	for _, netUSD := range netByUser {
		if !netUSD.IsPositive() {
			continue
		}
		// B2-P1-07: Match actual main-site settlement rounding (.Round(6) in referral_commission.go).
		total = total.Add(netUSD.Mul(rate).Div(decimal.NewFromInt(100)).Round(6))
	}
	if total.IsPositive() {
		totalNeg, negErr := adtyMainReferralPendingNegativeTx(model.DB, affiliate.Id, false)
		if negErr != nil {
			return decimal.Zero, negErr
		}
		total = total.Sub(totalNeg).Round(6)
		if total.IsNegative() {
			total = decimal.Zero
		}
	}
	return total.Round(6), nil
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
	netByUser := make(map[int]decimal.Decimal)
	for start := 0; start < len(inviteeIDs); start += adtyEstimateInChunkSize {
		end := min(start+adtyEstimateInChunkSize, len(inviteeIDs))
		var chunkSums []struct {
			UserId int             `gorm:"column:user_id"`
			NetUSD decimal.Decimal `gorm:"column:net_usd"`
		}
		if err := model.DB.Model(&model.AdtyOperatingPrincipalEvent{}).
			Select("user_id, COALESCE(SUM(amount_usd), 0) AS net_usd").
			Where("event_type = ? AND site_id = ? AND settled = ? AND user_id IN ?", model.AdtyPrincipalEventTypeConsume, siteID, false, inviteeIDs[start:end]).
			Group("user_id").
			Scan(&chunkSums).Error; err != nil {
			return decimal.Zero, err
		}
		for _, row := range chunkSums {
			netByUser[row.UserId] = netByUser[row.UserId].Add(row.NetUSD)
		}
	}

	total := decimal.Zero
	for _, netUSD := range netByUser {
		if !netUSD.IsPositive() {
			continue
		}
		total = total.Add(netUSD.Mul(rate).Round(8))
	}
	if total.IsPositive() {
		totalNeg, negErr := adtySiteInvitePendingNegativeTx(model.DB, siteID, inviterID, false)
		if negErr != nil {
			return decimal.Zero, negErr
		}
		total = total.Sub(totalNeg).Round(8)
		if total.IsNegative() {
			total = decimal.Zero
		}
	}
	return total.Round(8), nil
}
