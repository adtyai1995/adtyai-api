package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
)

// GetAdtySiteCurrentHourEstimate returns the real-time unsettled revenue, supply cost, and site earning spread.
func GetAdtySiteCurrentHourEstimate(siteID int) (AdtySiteHourEstimate, error) {
	return getAdtySiteCurrentHourEstimateScoped(siteID, 0)
}

func getAdtySiteCurrentHourEstimateScoped(siteID, ownerID int) (AdtySiteHourEstimate, error) {
	var est AdtySiteHourEstimate
	if siteID <= 0 || model.DB == nil {
		return est, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasTable {
		return est, err
	}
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
	est.PendingRevenueUSD = est.PendingRevenueUSD.Round(8)
	est.PendingPlatformUSD = est.PendingPlatformUSD.Round(8)
	est.PendingEarningUSD = est.PendingEarningUSD.Round(8)
	return est, nil
}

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
// hourly settlement for referrerSiteID (total and per referred site).
func GetAdtySitePartnerPendingHourUSD(referrerSiteID int) (decimal.Decimal, map[int]decimal.Decimal, error) {
	bySite := make(map[int]decimal.Decimal)
	if referrerSiteID <= 0 || model.DB == nil {
		return decimal.Zero, bySite, nil
	}
	hasEventTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteEarningEvent{})
	if err != nil || !hasEventTable {
		return decimal.Zero, bySite, err
	}
	var referrerSite model.AdtySite
	res := model.DB.Select("id", "status").Where("id = ?", referrerSiteID).Limit(1).Find(&referrerSite)
	if res.Error != nil {
		return decimal.Zero, bySite, res.Error
	}
	if res.RowsAffected == 0 || referrerSite.Status == model.AdtySiteStatusClosed || referrerSite.Status == model.AdtySiteStatusDeleting {
		return decimal.Zero, bySite, nil
	}

	var referredSites []model.AdtySite
	if err := model.DB.Select("id", "referrer_rate", "referrer_bound_at").
		Where("referrer_site_id = ? AND referrer_stopped_at = 0 AND id <> ?", referrerSiteID, referrerSiteID).
		Find(&referredSites).Error; err != nil {
		return decimal.Zero, bySite, err
	}
	if len(referredSites) == 0 {
		return decimal.Zero, bySite, nil
	}

	defaultRate := decimal.NewFromInt(5)
	if cfg := adty_setting.GetResellerSetting(); cfg != nil && cfg.PartnerReferralDefaultRate != nil {
		defaultRate = decimal.NewFromFloat(*cfg.PartnerReferralDefaultRate)
	}

	total := decimal.Zero
	for _, child := range referredSites {
		ratePercent := defaultRate
		if child.ReferrerRate != nil {
			ratePercent = *child.ReferrerRate
		}
		if !ratePercent.IsPositive() {
			continue
		}
		supplyNet := decimal.Zero
		const batchSize = 500
		lastOpKey := ""
		for {
			q := model.DB.Where("site_id = ? AND projected = ? AND (review_status IS NULL OR review_status NOT IN ?) AND operation_key > ?",
				child.Id, false, []string{model.AdtyEarningNeedsReview, model.AdtyEarningOriginalSkipped}, lastOpKey)
			if child.ReferrerBoundAt > 0 {
				q = q.Where("created_at >= ?", child.ReferrerBoundAt)
			}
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
			for i := range events {
				var opPtr *model.BillingOperation
				if op, found := opsByKey[events[i].OperationKey]; found {
					opCopy := op
					opPtr = &opCopy
				}
				_, platform, _, err := adtyDurableEarningSplitWithOp(&events[i], opPtr)
				if err != nil {
					return decimal.Zero, bySite, err
				}
				supplyNet = supplyNet.Add(adtyPartnerEligibleSupplyUSD(&events[i], platform))
			}
			if len(events) < batchSize {
				break
			}
		}
		if !supplyNet.IsPositive() {
			continue
		}
		gross := supplyNet.Mul(ratePercent).Div(decimal.NewFromInt(100)).Round(8)
		pendingNeg, err := adtyReadCommissionOffsetPending(
			model.AdtyCommissionOffsetScopeSitePartner,
			fmt.Sprintf("partner:%d:%d", referrerSiteID, child.Id),
		)
		if err != nil {
			return decimal.Zero, bySite, err
		}
		eff := gross.Sub(pendingNeg).Round(8)
		if eff.IsPositive() {
			bySite[child.Id] = eff
			total = total.Add(eff)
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
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyPrincipalConsumeEvent{})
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
	var eligibleUsers []model.User
	if err := model.DB.Select("id").
		Where("id IN ? AND site_id = 0 AND role < ?", candidateIDs, common.RoleAdminUser).
		Find(&eligibleUsers).Error; err != nil {
		return decimal.Zero, err
	}
	if len(eligibleUsers) == 0 {
		return decimal.Zero, nil
	}
	eligibleIDs := make([]int, 0, len(eligibleUsers))
	for _, u := range eligibleUsers {
		eligibleIDs = append(eligibleIDs, u.Id)
	}
	var siteOwnerUserIDs []int
	if err := model.DB.Model(&model.ReferralAffiliate{}).
		Where("user_id IN ? AND site_owner_since > 0", eligibleIDs).
		Pluck("user_id", &siteOwnerUserIDs).Error; err != nil {
		return decimal.Zero, err
	}
	siteOwners := make(map[int]struct{}, len(siteOwnerUserIDs))
	for _, uid := range siteOwnerUserIDs {
		siteOwners[uid] = struct{}{}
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

	var sums []struct {
		UserId int             `gorm:"column:user_id"`
		NetUSD decimal.Decimal `gorm:"column:net_usd"`
	}
	if err := model.DB.Model(&model.AdtyPrincipalConsumeEvent{}).
		Select("user_id, COALESCE(SUM(amount_usd), 0) AS net_usd").
		Where("site_id = 0 AND settled = ? AND user_id IN ?", false, finalIDs).
		Group("user_id").
		Scan(&sums).Error; err != nil {
		return decimal.Zero, err
	}

	total := decimal.Zero
	for _, row := range sums {
		if !row.NetUSD.IsPositive() {
			continue
		}
		rawComm := row.NetUSD.Mul(rate).Div(decimal.NewFromInt(100)).Round(8)
		pendingNeg, err := adtyReadCommissionOffsetPending(
			model.AdtyCommissionOffsetScopeMainReferral,
			fmt.Sprintf("mref:%d:%d", affiliate.Id, row.UserId),
		)
		if err != nil {
			return decimal.Zero, err
		}
		eff := rawComm.Sub(pendingNeg).Round(8)
		if eff.IsPositive() {
			total = total.Add(eff)
		}
	}
	return total.Round(8), nil
}

// GetAdtySiteInvitePendingHourUSD returns the estimated subsite customer invite commission
// pending hourly settlement for (siteID, inviterID).
func GetAdtySiteInvitePendingHourUSD(siteID, inviterID int) (decimal.Decimal, error) {
	if siteID <= 0 || inviterID <= 0 || model.DB == nil {
		return decimal.Zero, nil
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.AdtyPrincipalConsumeEvent{})
	if err != nil || !hasTable {
		return decimal.Zero, err
	}
	var siteRate model.AdtySiteReferralRate
	rateLookup := model.DB.Where("site_id = ?", siteID).Limit(1).Find(&siteRate)
	if rateLookup.Error != nil {
		return decimal.Zero, rateLookup.Error
	}
	if rateLookup.RowsAffected == 0 || !siteRate.Enabled {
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
	var invites []model.AdtySiteInvite
	if err := model.DB.Select("invitee_id").
		Where("site_id = ? AND inviter_id = ? AND (risk_flag IS NULL OR risk_flag <> ?)",
			siteID, inviterID, model.ReferralRiskSelfInvite).
		Find(&invites).Error; err != nil {
		return decimal.Zero, err
	}
	if len(invites) == 0 {
		return decimal.Zero, nil
	}
	inviteeIDs := make([]int, 0, len(invites))
	for _, inv := range invites {
		if inv.InviteeId > 0 && inv.InviteeId != inviterID {
			inviteeIDs = append(inviteeIDs, inv.InviteeId)
		}
	}
	if len(inviteeIDs) == 0 {
		return decimal.Zero, nil
	}
	var sums []struct {
		UserId int             `gorm:"column:user_id"`
		NetUSD decimal.Decimal `gorm:"column:net_usd"`
	}
	if err := model.DB.Model(&model.AdtyPrincipalConsumeEvent{}).
		Select("user_id, COALESCE(SUM(amount_usd), 0) AS net_usd").
		Where("site_id = ? AND settled = ? AND user_id IN ?", siteID, false, inviteeIDs).
		Group("user_id").
		Scan(&sums).Error; err != nil {
		return decimal.Zero, err
	}

	total := decimal.Zero
	for _, row := range sums {
		if !row.NetUSD.IsPositive() {
			continue
		}
		rawComm := row.NetUSD.Mul(rate).Round(8)
		pendingNeg, err := adtyReadCommissionOffsetPending(
			model.AdtyCommissionOffsetScopeSiteInvite,
			fmt.Sprintf("sinv:%d:%d:%d", siteID, inviterID, row.UserId),
		)
		if err != nil {
			return decimal.Zero, err
		}
		eff := rawComm.Sub(pendingNeg).Round(8)
		if eff.IsPositive() {
			total = total.Add(eff)
		}
	}
	return total.Round(8), nil
}
