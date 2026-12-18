package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R5_03_ManualCommissionReleaseAndVoidRespectOrderAndInviteeReviewingAnomalies(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.ReferralCommissionLedger{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyCommissionOffset{},
		&model.AuditIntent{},
	)

	now := time.Now().Unix()

	// Seed users: Root admin (95001), closed-site owner (95002), active-site owner (95003),
	// inviter (95010), invitee (95011).
	for _, u := range []model.User{
		{Id: 95001, Username: "r5_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 95002, Username: "r5_closed_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 95003, Username: "r5_active_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 95010, Username: "r5_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 95011, Username: "r5_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	closedSite := model.AdtySite{Id: 9511, Subdomain: "r5-closed", OwnerUserId: 95002, Status: model.AdtySiteStatusClosed}
	activeSite := model.AdtySite{Id: 9512, Subdomain: "r5-active", OwnerUserId: 95003, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&closedSite).Error)
	require.NoError(t, db.Create(&activeSite).Error)

	// 1. Closed-site pending_coverage (CoveredUSD == 0) + reviewing closed_site_commission_shortfall (OrderRef = tradeNo)
	// MUST be blocked by VoidClosedSiteInviteCommissionForActor and MUST NOT flip reviewing -> resolved.
	closedPendingComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           closedSite.Id,
		AffiliateUserId:  95010,
		InviteeUserId:    95011,
		SourceTradeNo:    "r5-closed-pending-order-1",
		CommissionAmount: decimal.NewFromInt(20),
		CoveredUSD:       decimal.Zero,
		ObservationDays:  7,
		Status:           model.AdtySiteCommissionPendingCoverage,
	}
	require.NoError(t, db.Create(&closedPendingComm).Error)
	shortfallRef := fmt.Sprintf("site:%d:comm:%d", closedSite.Id, closedPendingComm.Id)
	shortfallAnom := model.AdtyAnomalyDisposition{
		Kind:      "closed_site_commission_shortfall",
		Ref:       shortfallRef,
		SiteId:    closedSite.Id,
		AccountId: 95010,
		OrderRef:  closedPendingComm.SourceTradeNo,
		Status:    "reviewing",
	}
	require.NoError(t, db.Create(&shortfallAnom).Error)

	err := VoidClosedSiteInviteCommissionForActor(int64(closedPendingComm.Id), 95001, common.RoleRootUser, false, "test void", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	var reloadedAnom model.AdtyAnomalyDisposition
	require.NoError(t, db.First(&reloadedAnom, shortfallAnom.Id).Error)
	assert.Equal(t, "reviewing", reloadedAnom.Status, "reviewing closed_site_commission_shortfall must remain reviewing")

	// Direct check: resolveClosedSiteCommissionShortfallAnomalyTx leaves reviewing untouched, resolves open.
	require.NoError(t, resolveClosedSiteCommissionShortfallAnomalyTx(db, closedSite.Id, int64(closedPendingComm.Id), 95001, "direct"))
	require.NoError(t, db.First(&reloadedAnom, shortfallAnom.Id).Error)
	assert.Equal(t, "reviewing", reloadedAnom.Status)

	openRef := fmt.Sprintf("site:%d:comm:%d", closedSite.Id, 999888)
	openAnom := model.AdtyAnomalyDisposition{
		Kind:   "closed_site_commission_shortfall",
		Ref:    openRef,
		SiteId: closedSite.Id,
		Status: "open",
	}
	require.NoError(t, db.Create(&openAnom).Error)
	require.NoError(t, resolveClosedSiteCommissionShortfallAnomalyTx(db, closedSite.Id, 999888, 95001, "resolved"))
	require.NoError(t, db.First(&openAnom, openAnom.Id).Error)
	assert.Equal(t, "resolved", openAnom.Status)

	// 2. Closed-site zero-hold risk_held + order-scoped reviewing anomaly blocked on both Void and Release.
	closedRiskComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           closedSite.Id,
		AffiliateUserId:  95010,
		InviteeUserId:    95011,
		SourceTradeNo:    "r5-closed-risk-order-2",
		CommissionAmount: decimal.NewFromInt(10),
		ClawedUSD:        decimal.NewFromInt(10), // rowNet == 0 for Release path
		Status:           model.AdtySiteCommissionRiskHeld,
	}
	require.NoError(t, db.Create(&closedRiskComm).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:     "external_reversal_shortfall",
		Ref:      "order:r5-closed-risk-order-2",
		SiteId:   closedSite.Id,
		OrderRef: closedRiskComm.SourceTradeNo,
		Status:   "reviewing",
	}).Error)
	err = VoidClosedSiteInviteCommissionForActor(int64(closedRiskComm.Id), 95001, common.RoleRootUser, false, "void zero-hold", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
	err = ReleaseClosedSiteInviteCommissionForActor(int64(closedRiskComm.Id), 95001, common.RoleRootUser, false, "release zero-net", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 3. Active-site owner Release/Void risk_held blocked by order-scoped reviewing anomaly (even with zero holds).
	activeRiskComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           activeSite.Id,
		AffiliateUserId:  95010,
		InviteeUserId:    95011,
		SourceTradeNo:    "r5-active-risk-order-3",
		CommissionAmount: decimal.NewFromInt(15),
		Status:           model.AdtySiteCommissionRiskHeld,
	}
	require.NoError(t, db.Create(&activeRiskComm).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:     "external_reversal_shortfall",
		Ref:      "order:r5-active-risk-order-3",
		SiteId:   activeSite.Id,
		OrderRef: activeRiskComm.SourceTradeNo,
		Status:   "reviewing",
	}).Error)
	err = ReleaseSiteInviteRiskHeldCommission(activeSite.Id, 95003, int64(activeRiskComm.Id), "owner release", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
	err = VoidSiteInviteRiskHeldCommission(activeSite.Id, 95003, int64(activeRiskComm.Id), "owner void zero-hold", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 4. Main-site Release/Void risk_held and matured pending blocked by invitee-scoped & order-scoped reviewing anomalies.
	mainAff := model.ReferralAffiliate{SiteId: 0, UserId: 95010, InviteCode: "R5MAIN", Status: "active", SettlementEnabled: true}
	require.NoError(t, db.Create(&mainAff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain:     model.AdtyAccountDomainMainReferral,
		SiteId:     0,
		OwnerId:    int64(mainAff.Id),
		UserId:     mainAff.UserId,
		Kind:       "",
		PendingUSD: decimal.NewFromInt(30),
	}).Error)

	mainOrderComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramMain,
		SiteId:           0,
		AffiliateId:      mainAff.Id,
		AffiliateUserId:  95010,
		InviteeUserId:    95011,
		SourceTradeNo:    "r5-main-order-4",
		CommissionAmount: decimal.NewFromInt(15),
		Status:           model.ReferralCommissionStatusPending,
		SettleAt:         now - 3600,
	}
	require.NoError(t, db.Create(&mainOrderComm).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:     "external_reversal_shortfall",
		Ref:      "order:r5-main-order-4",
		SiteId:   0,
		OrderRef: mainOrderComm.SourceTradeNo,
		Status:   "reviewing",
	}).Error)
	err = ReleaseMainReferralRiskHeldCommissionForActor(mainOrderComm.Id, 95001, common.RoleRootUser, false, "release order-restricted", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	mainInviteeComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramMain,
		SiteId:           0,
		AffiliateId:      mainAff.Id,
		AffiliateUserId:  95010,
		InviteeUserId:    95011,
		SourceTradeNo:    "r5-main-invitee-order-5",
		CommissionAmount: decimal.NewFromInt(15),
		Status:           model.ReferralCommissionStatusRiskHeld,
		SettleAt:         now - 3600,
	}
	require.NoError(t, db.Create(&mainInviteeComm).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      "balance_ledger_gap",
		Ref:       "user:95011",
		SiteId:    0,
		AccountId: 95011,
		Status:    "reviewing",
	}).Error)
	err = ReleaseMainReferralRiskHeldCommissionForActor(mainInviteeComm.Id, 95001, common.RoleRootUser, false, "release invitee-restricted", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
	err = VoidMainReferralRiskHeldCommissionForActor(mainInviteeComm.Id, 95001, common.RoleRootUser, false, "void invitee-restricted", "127.0.0.1", "test")
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_R5_04_PartnerReleaseSiteScopedAndSkipsFundWriteRestricted(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyGiftFulfillment{},
	)

	now := time.Now().Unix()

	for _, u := range []model.User{
		{Id: 96001, Username: "r5_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96002, Username: "r5_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96003, Username: "r5_owner_d", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96004, Username: "r5_owner_e", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	// Site B: site-level reviewing anomaly (no settle_holds) + matured partner commission.
	siteB := model.AdtySite{Id: 9611, Subdomain: "r5-site-b", OwnerUserId: 96001, Status: model.AdtySiteStatusActive}
	// Site C: completely clean site + matured partner commission.
	siteC := model.AdtySite{Id: 9612, Subdomain: "r5-site-c", OwnerUserId: 96002, Status: model.AdtySiteStatusActive}
	// Site D: owner-account-scoped reviewing anomaly + matured partner commission.
	siteD := model.AdtySite{Id: 9613, Subdomain: "r5-site-d", OwnerUserId: 96003, Status: model.AdtySiteStatusActive}
	// Site E: site-level reviewing anomaly + offset-only (effective == 0) matured partner commission.
	siteE := model.AdtySite{Id: 9614, Subdomain: "r5-site-e", OwnerUserId: 96004, Status: model.AdtySiteStatusClosed}
	for _, s := range []model.AdtySite{siteB, siteC, siteD, siteE} {
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			Domain:  model.AdtyAccountDomainSiteOwner,
			SiteId:  s.Id,
			OwnerId: int64(s.Id),
			Kind:    model.AdtySiteWalletEarnings,
			Balance: decimal.Zero,
		}).Error)
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			Domain:  model.AdtyAccountDomainSiteOwner,
			SiteId:  s.Id,
			OwnerId: int64(s.Id),
			Kind:    model.AdtySiteWalletMargin,
			Balance: decimal.Zero,
		}).Error)
	}

	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    "site:9611:gap",
		SiteId: siteB.Id,
		Status: "reviewing",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "user:96003:gap",
		SiteId:    siteD.Id,
		AccountId: siteD.OwnerUserId,
		Status:    "reviewing",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    fmt.Sprintf("site:%d:close-negative", siteE.Id),
		SiteId: siteE.Id,
		Status: "reviewing",
	}).Error)
	offsetEKey := fmt.Sprintf("partner:%d:%d", siteE.Id, 9699)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSitePartner,
		OwnerKey:           offsetEKey,
		PendingNegativeUSD: decimal.NewFromInt(12),
	}).Error)

	mkComm := func(siteID, referredID int, amount int64, slot string) model.ReferralCommission {
		c := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
			HourSlot:           slot,
			ReferrerSiteId:     siteID,
			ReferredSiteId:     referredID,
			SupplyNetUSD:       decimal.NewFromInt(amount * 10),
			RatePercent:        decimal.NewFromInt(10),
			GrossCommissionUSD: decimal.NewFromInt(amount),
			Status:             model.ReferralCommissionStatusPending,
			AvailableAt:        now - 60,
		})
		require.NoError(t, db.Create(&c).Error)
		return c
	}
	commB := mkComm(siteB.Id, 9691, 10, "2026-12-18T01")
	commC := mkComm(siteC.Id, 9692, 15, "2026-12-18T01")
	commD := mkComm(siteD.Id, 9693, 8, "2026-12-18T01")
	commE := mkComm(siteE.Id, 9699, 12, "2026-12-18T01")

	// 1. Site-scoped flush for clean Site C succeeds without touching Site B/D/E.
	releasedC, err := releaseAdtySitePartnerCommissionsForSite(now, siteC.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, releasedC)

	var afterC model.ReferralCommission
	require.NoError(t, db.First(&afterC, commC.Id).Error)
	assert.Equal(t, "settled", afterC.Status)
	assert.True(t, afterC.CreditedUSD.Equal(decimal.NewFromInt(15)))

	// 2. Global release skips restricted Site B, owner-restricted Site D, and offset-only Site E cleanly with err == nil.
	releasedGlobal, err := ReleaseAdtySitePartnerCommissions(now)
	require.NoError(t, err, "restricted sites must be skipped without aborting global partner release")
	assert.Equal(t, 0, releasedGlobal)

	for _, id := range []int{commB.Id, commD.Id, commE.Id} {
		var row model.ReferralCommission
		require.NoError(t, db.First(&row, id).Error)
		assert.Equal(t, model.ReferralCommissionStatusPending, row.Status, "restricted partner commission id=%d must remain pending", id)
		assert.True(t, row.CreditedUSD.IsZero())
		assert.True(t, row.OffsetAppliedUSD.IsZero())
	}

	var offsetE model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSitePartner, offsetEKey).First(&offsetE).Error)
	assert.True(t, offsetE.PendingNegativeUSD.Equal(decimal.NewFromInt(12)), "restricted offset-only partner commission must not consume offset")

	var anomE model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("ref = ?", fmt.Sprintf("site:%d:close-negative", siteE.Id)).First(&anomE).Error)
	assert.Equal(t, "reviewing", anomE.Status, "restricted closed site anomaly must not be auto-resolved")
}
