package service

import (
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound2P0_01_SiteOwnerCannotVoidCoveredViaDisableOrFreezeSettlement(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteReferralRate{},
		&model.AdtySiteReferralAuditLog{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	now := time.Now().Unix()

	for _, u := range []model.User{
		{Id: 51001, Username: "r2_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 51002, Username: "r2_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 51003, Username: "r2_inviter", SiteId: 5101, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 51004, Username: "r2_invitee_clean", SiteId: 5101, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 51005, Username: "r2_invitee_risk", SiteId: 5101, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	site := model.AdtySite{Id: 5101, OwnerUserId: 51002, Subdomain: "r2p01", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: site.Id, UserId: 51003}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: site.Id, UserId: 51004}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: site.Id, UserId: 51005}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(40),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(50),
	}).Error)

	require.NoError(t, db.Create(&model.ReferralAffiliate{
		SiteId: site.Id, UserId: 51003, Status: model.AdtySiteAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: 51003, InviteeUserId: 51004, RiskFlag: "",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: 51003, InviteeUserId: 51005, RiskFlag: "batch_register",
	}).Error)

	cleanCovered := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 51003, InviteeId: 51004, TradeNo: "r2-p01-clean",
		AmountUSD: decimal.NewFromInt(15), CoveredUSD: decimal.NewFromInt(15),
		EarningsHoldUSD: decimal.NewFromInt(15), Status: model.AdtySiteCommissionCovered,
		ObservationDays: 7, CoveredAt: now - 3600, AvailableAt: now + 6*86400, CreatedAt: now - 3600,
	})
	maturedCovered := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 51003, InviteeId: 51004, TradeNo: "r2-p01-matured",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered,
		ObservationDays: 7, CoveredAt: now - 8*86400, AvailableAt: now - 86400, CreatedAt: now - 8*86400,
	})
	riskCovered := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 51003, InviteeId: 51005, TradeNo: "r2-p01-sysrisk",
		AmountUSD: decimal.NewFromInt(15), CoveredUSD: decimal.NewFromInt(15),
		EarningsHoldUSD: decimal.NewFromInt(15), Status: model.AdtySiteCommissionCovered,
		ObservationDays: 7, CoveredAt: now - 3600, AvailableAt: now + 6*86400, CreatedAt: now - 3600,
	})
	require.NoError(t, db.Create(&cleanCovered).Error)
	require.NoError(t, db.Create(&maturedCovered).Error)
	require.NoError(t, db.Create(&riskCovered).Error)

	// 1. Owner disables affiliate then attempts to void normal covered row -> MUST fail!
	require.NoError(t, UpdateAdtyOwnerSiteReferralAffiliate(site.Id, site.OwnerUserId, 51003, AdtySiteAffiliateUpdateInput{
		Action: "disable", Reason: "malicious disable",
	}, "127.0.0.1", "test"))
	err := VoidSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(cleanCovered.Id), "steal via disable", "127.0.0.1", "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Normal commissions in freeze period cannot be voided by site owner")

	// 2. Owner restores affiliate, freezes settlement, then attempts to void normal covered row -> MUST fail!
	require.NoError(t, UpdateAdtyOwnerSiteReferralAffiliate(site.Id, site.OwnerUserId, 51003, AdtySiteAffiliateUpdateInput{
		Action: "restore",
	}, "127.0.0.1", "test"))
	require.NoError(t, UpdateAdtyOwnerSiteReferralAffiliate(site.Id, site.OwnerUserId, 51003, AdtySiteAffiliateUpdateInput{
		Action: "freeze_settlement", Reason: "malicious freeze",
	}, "127.0.0.1", "test"))
	err = VoidSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(cleanCovered.Id), "steal via freeze", "127.0.0.1", "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Normal commissions in freeze period cannot be voided by site owner")

	var checkClean model.ReferralCommission
	require.NoError(t, db.First(&checkClean, cleanCovered.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, checkClean.Status)
	assert.True(t, checkClean.EarningsHoldUSD.Equal(decimal.NewFromInt(15)))

	// 3. Matured covered row can still be released by site owner (even while settlement is frozen).
	require.NoError(t, ReleaseSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(maturedCovered.Id), "matured release", "127.0.0.1", "test"))
	var checkMatured model.ReferralCommission
	require.NoError(t, db.First(&checkMatured, maturedCovered.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, checkMatured.Status)

	// 4. System risk-flagged binding (binding.RiskFlag != "") covered row IS still voidable by owner.
	require.NoError(t, VoidSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(riskCovered.Id), "system risk void", "127.0.0.1", "test"))
	var checkRisk model.ReferralCommission
	require.NoError(t, db.First(&checkRisk, riskCovered.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, checkRisk.Status)
	assert.True(t, checkRisk.EarningsHoldUSD.IsZero())

	var earnW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	assert.True(t, earnW.FrozenUSD.Equal(decimal.NewFromInt(25)), "only $15 risk row hold released (40-15=25), got %s", earnW.FrozenUSD)

	// 5. Platform admin fallback VoidClosedSiteInviteCommissionForActor still works on closed site covered rows.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("status", model.AdtySiteStatusClosed).Error)
	require.NoError(t, VoidClosedSiteInviteCommissionForActor(int64(cleanCovered.Id), 51001, common.RoleRootUser, false, "closed fallback", "127.0.0.1", "test"))
	require.NoError(t, db.First(&checkClean, cleanCovered.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, checkClean.Status)
	assert.True(t, checkClean.EarningsHoldUSD.IsZero())
}

func TestRound2P1_08_SiteInviteRefundClawbackMaturedOffsetAndFallback(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteReferralRate{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyAnomalyDisposition{},
	)
	now := time.Now().Unix()
	site := model.AdtySite{Id: 5201, OwnerUserId: 52001, Subdomain: "r2sinv", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 52001, Username: "r2s_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 52002, Username: "r2s_inviter", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 52003, Username: "r2s_invitee1", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 52004, Username: "r2s_invitee2", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySiteReferralRate{
		SiteId: site.Id, Enabled: true, Rate: decimal.RequireFromString("0.10"),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: 52002, InviteeUserId: 52003,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: 52002, InviteeUserId: 52004,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(200), FrozenUSD: decimal.NewFromInt(22), // 6 (cov1) + 6 (pc1) + 10 (matured)
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(4), // 4 (cov1)
	}).Error)

	// Unreleased rows for pair (5201, 52002, 52003): covered ($10), pending_coverage ($10, $6 covered), risk_held ($5).
	// Plus one already-available row ($10) so overflow writes to adty_commission_offsets.
	availRow := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52003, TradeNo: "r2s-avail",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		Status: model.AdtySiteCommissionAvailable, AvailableAt: now - 3600, CreatedAt: now - 8*86400,
	})
	covRow := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52003, TradeNo: "r2s-cov",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(6), MarginHoldUSD: decimal.NewFromInt(4),
		Status: model.AdtySiteCommissionCovered, ObservationDays: 7, CoveredAt: now - 3600, AvailableAt: now + 6*86400, CreatedAt: now - 3600,
	})
	pcRow := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52003, TradeNo: "r2s-pc",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(6),
		EarningsHoldUSD: decimal.NewFromInt(6), Status: model.AdtySiteCommissionPendingCoverage,
		ObservationDays: 7, CreatedAt: now - 1800,
	})
	rhRow := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52003, TradeNo: "r2s-rh",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(5),
		Status: model.AdtySiteCommissionRiskHeld, ObservationDays: 7, CreatedAt: now - 900,
	})
	require.NoError(t, db.Create(&availRow).Error)
	require.NoError(t, db.Create(&covRow).Error)
	require.NoError(t, db.Create(&pcRow).Error)
	require.NoError(t, db.Create(&rhRow).Error)

	// Refund -$220 @ 10% = -$22:
	// id DESC: rhRow (-$5 -> clawed_back), pcRow (-$10 -> clawed_back & $6 earnings released),
	// covRow (-$7 -> ClawedUSD=7, CoveredUSD=3, $7 hold released proportionally: $4.2 earn + $2.8 margin).
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2s-ref-1", Direction: "refund",
		SiteId: site.Id, UserId: 52003, AmountUSD: decimal.NewFromInt(-220), CreatedAt: now - 10, Settled: false,
	}).Error)
	_, err := settleSiteInviteConsumeHourTx("2026-08-01T10", now, now, site.Id)
	require.NoError(t, err)

	var gotRH, gotPC, gotCov model.ReferralCommission
	require.NoError(t, db.First(&gotRH, rhRow.Id).Error)
	require.NoError(t, db.First(&gotPC, pcRow.Id).Error)
	require.NoError(t, db.First(&gotCov, covRow.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotRH.Status)
	assert.True(t, gotRH.ClawedUSD.Equal(decimal.NewFromInt(5)))
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotPC.Status)
	assert.True(t, gotPC.ClawedUSD.Equal(decimal.NewFromInt(10)))
	assert.True(t, gotPC.CoveredUSD.IsZero())
	assert.True(t, gotPC.EarningsHoldUSD.IsZero())
	assert.Equal(t, model.AdtySiteCommissionCovered, gotCov.Status)
	assert.True(t, gotCov.ClawedUSD.Equal(decimal.NewFromInt(7)))
	assert.True(t, gotCov.CoveredUSD.Equal(decimal.NewFromInt(3)))
	assert.True(t, gotCov.EarningsHoldUSD.Add(gotCov.MarginHoldUSD).Equal(decimal.NewFromInt(3)))

	negAfter1, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 52002)
	require.NoError(t, err)
	assert.True(t, negAfter1.IsZero(), "full $22 absorbed by unreleased rows, got offset=%s", negAfter1)

	// Next refund -$90 (-$9): absorbs remaining $3 of covRow (-> clawed_back), leaves $6 in adty_commission_offsets!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2s-ref-2", Direction: "refund",
		SiteId: site.Id, UserId: 52003, AmountUSD: decimal.NewFromInt(-90), CreatedAt: now - 5, Settled: false,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-08-01T11", now, now, site.Id)
	require.NoError(t, err)

	require.NoError(t, db.First(&gotCov, covRow.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotCov.Status)
	assert.True(t, gotCov.CoveredUSD.IsZero())
	assert.True(t, gotCov.EarningsHoldUSD.IsZero())
	assert.True(t, gotCov.MarginHoldUSD.IsZero())

	negAfter2, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 52002)
	require.NoError(t, err)
	assert.True(t, negAfter2.Equal(decimal.NewFromInt(6)), "overflow $6 should be written to offset, got %s", negAfter2)

	// Matured covered row ($10 from invitee 52004, $10 earnings hold) released via ReleaseAdtySiteInviteCommissions:
	// MUST net $6 cross-bucket debt, release $6 owner hold back, leaving $4 available!
	maturedOther := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52004, TradeNo: "r2s-matured-2",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered,
		ObservationDays: 7, CoveredAt: now - 8*86400, AvailableAt: now - 60, CreatedAt: now - 8*86400,
	})
	require.NoError(t, db.Create(&maturedOther).Error)

	require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(now, 0)))

	var gotMatured model.ReferralCommission
	require.NoError(t, db.First(&gotMatured, maturedOther.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, gotMatured.Status)
	assert.True(t, gotMatured.ClawedUSD.Equal(decimal.NewFromInt(6)), "expected $6 offset applied, got %s", gotMatured.ClawedUSD)
	assert.True(t, gotMatured.CoveredUSD.Equal(decimal.NewFromInt(4)), "expected $4 net covered, got %s", gotMatured.CoveredUSD)
	assert.True(t, gotMatured.EarningsHoldUSD.Equal(decimal.NewFromInt(4)), "expected $4 hold remaining, got %s", gotMatured.EarningsHoldUSD)

	negAfterRel, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 52002)
	require.NoError(t, err)
	assert.True(t, negAfterRel.IsZero(), "matured release must clear $6 offset, got %s", negAfterRel)

	var earnW, marginW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&marginW).Error)
	assert.True(t, earnW.FrozenUSD.Equal(decimal.NewFromInt(4)), "only $4 earnings hold should remain, got %s", earnW.FrozenUSD)
	assert.True(t, marginW.FrozenUSD.IsZero(), "all margin holds should be released, got %s", marginW.FrozenUSD)

	// Historical fallback when site referral is disabled MUST include pending_coverage and risk_held!
	require.NoError(t, db.Model(&model.AdtySiteReferralRate{}).Where("site_id = ?", site.Id).Update("enabled", false).Error)
	pcDisabled := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52004, TradeNo: "r2s-pc-dis",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(8),
		Status: model.AdtySiteCommissionPendingCoverage, ObservationDays: 7, CreatedAt: now - 100,
	})
	rhDisabled := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 52002, InviteeId: 52004, TradeNo: "r2s-rh-dis",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(5),
		Status: model.AdtySiteCommissionRiskHeld, ObservationDays: 7, CreatedAt: now - 50,
	})
	require.NoError(t, db.Create(&pcDisabled).Error)
	require.NoError(t, db.Create(&rhDisabled).Error)

	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2s-ref-disabled", Direction: "refund",
		SiteId: site.Id, UserId: 52004, AmountUSD: decimal.NewFromInt(-130), CreatedAt: now - 2, Settled: false,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-08-01T12", now, now, site.Id)
	require.NoError(t, err)

	var gotPCDis, gotRHDis model.ReferralCommission
	require.NoError(t, db.First(&gotPCDis, pcDisabled.Id).Error)
	require.NoError(t, db.First(&gotRHDis, rhDisabled.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotRHDis.Status)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotPCDis.Status)
}

func TestRound2P1_08_MainReferralFreezeRefundClawbackAndSettlementOffset(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	setTestReferralFreezeDays(t, 7)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	now := time.Now().Unix()
	for _, u := range []model.User{
		{Id: 53001, Username: "r2m_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 53002, Username: "r2m_inv1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 53003, Username: "r2m_inv2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	rate10 := common.NewDecimalNumberPtr(decimal.NewFromInt(10))
	aff := &model.ReferralAffiliate{
		Id: 5301, SiteId: 0, UserId: 53001, InviteCode: "R2MAFF",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate10,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5301,
		Kind: model.AdtyAccountKindCommission, UserId: 53001, Currency: "USD",
		PendingUSD: decimal.NewFromInt(15), Balance: decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5301, InviterUserId: 53001, InviteeUserId: 53002}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5301, InviterUserId: 53001, InviteeUserId: 53003}).Error)

	// Existing rows for invitee 53002: available ($10), pending ($10), risk_held ($5).
	cAvail := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53002,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-avail",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10), Status: model.ReferralCommissionStatusAvailable,
	}
	cPend := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53002,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-pend",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10),
		Status: model.ReferralCommissionStatusPending, SettleAt: now + 6*86400,
	}
	cRH := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53002,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-rh",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(5),
		Status: model.ReferralCommissionStatusRiskHeld, SettleAt: now + 6*86400,
	}
	require.NoError(t, db.Create(&cAvail).Error)
	require.NoError(t, db.Create(&cPend).Error)
	require.NoError(t, db.Create(&cRH).Error)

	// 1. Refund -$120 (-$12): absorbs cRH ($5 -> clawed_back) and $7 of cPend ($10 -> $3), PendingUSD: 15 -> 3, offset: 0.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2m-ref-1", Direction: "refund",
		SiteId: 0, UserId: 53002, AmountUSD: decimal.NewFromInt(-120), CreatedAt: now - 20, Settled: false,
	}).Error)
	_, err := settleMainReferralConsumeHourTx("2026-08-01T10", now, now)
	require.NoError(t, err)

	var gotRH, gotPend model.ReferralCommission
	require.NoError(t, db.First(&gotRH, cRH.Id).Error)
	require.NoError(t, db.First(&gotPend, cPend.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusClawedBack, gotRH.Status)
	assert.Equal(t, model.ReferralCommissionStatusPending, gotPend.Status)
	assert.True(t, gotPend.CommissionAmount.Equal(decimal.NewFromInt(3)))

	acc, err := model.FindReferralCommissionAccount(db, 5301)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.Equal(decimal.NewFromInt(3)), "PendingAmount must drop 15->3, got %s", acc.PendingAmount)
	neg, err := GetAdtyMainReferralPendingNegativeUSD(5301)
	require.NoError(t, err)
	assert.True(t, neg.IsZero())

	// 2. Refund -$90 (-$9): absorbs remaining $3 of cPend (-> clawed_back, Pending=0), writes $6 overflow to mref offset!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2m-ref-2", Direction: "refund",
		SiteId: 0, UserId: 53002, AmountUSD: decimal.NewFromInt(-90), CreatedAt: now - 10, Settled: false,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-08-01T11", now, now)
	require.NoError(t, err)

	require.NoError(t, db.First(&gotPend, cPend.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusClawedBack, gotPend.Status)
	acc, err = model.FindReferralCommissionAccount(db, 5301)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.IsZero())
	neg, err = GetAdtyMainReferralPendingNegativeUSD(5301)
	require.NoError(t, err)
	assert.True(t, neg.Equal(decimal.NewFromInt(6)), "expected $6 offset, got %s", neg)

	// 3. Due pending settlement MUST net mref offset before crediting AvailableAmount:
	// Add two due pending rows for invitee 53003 ($4 and $10; PendingAmount += $14).
	due1 := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53003,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-due-1",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(4),
		Status: model.ReferralCommissionStatusPending, SettleAt: now - 10,
	}
	due2 := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53003,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-due-2",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10),
		Status: model.ReferralCommissionStatusPending, SettleAt: now - 5,
	}
	require.NoError(t, db.Create(&due1).Error)
	require.NoError(t, db.Create(&due2).Error)
	require.NoError(t, db.Model(&model.AdtyAccount{}).Where("owner_id = ? AND domain = ?", 5301, model.AdtyAccountDomainMainReferral).
		Update("pending_usd", decimal.NewFromInt(14)).Error)

	settled, _, err := RunReferralSettlementOnceBatchForSite(now, 10, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, settled)

	var gotDue1, gotDue2 model.ReferralCommission
	require.NoError(t, db.First(&gotDue1, due1.Id).Error)
	require.NoError(t, db.First(&gotDue2, due2.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusClawedBack, gotDue1.Status, "due1 ($4) must be fully offset to clawed_back")
	assert.Equal(t, model.ReferralCommissionStatusAvailable, gotDue2.Status, "due2 ($10 - $2 = $8) must become available")
	assert.True(t, gotDue2.CommissionAmount.Equal(decimal.NewFromInt(8)))

	acc, err = model.FindReferralCommissionAccount(db, 5301)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.IsZero())
	assert.True(t, acc.AvailableAmount.Equal(decimal.NewFromInt(18)), "available = 10 + 8 = 18, got %s", acc.AvailableAmount)
	neg, err = GetAdtyMainReferralPendingNegativeUSD(5301)
	require.NoError(t, err)
	assert.True(t, neg.IsZero())

	// 4. Historical fallback when disabled MUST include risk_held!
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"}))
	cRHDis := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5301, AffiliateUserId: 53001, InviteeUserId: 53003,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2m-rh-dis",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(7),
		Status: model.ReferralCommissionStatusRiskHeld, SettleAt: now + 6*86400,
	}
	require.NoError(t, db.Create(&cRHDis).Error)
	require.NoError(t, db.Model(&model.AdtyAccount{}).Where("owner_id = ? AND domain = ?", 5301, model.AdtyAccountDomainMainReferral).
		Update("pending_usd", decimal.NewFromInt(7)).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2m-ref-dis", Direction: "refund",
		SiteId: 0, UserId: 53003, AmountUSD: decimal.NewFromInt(-70), CreatedAt: now - 1, Settled: false,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-08-01T12", now, now)
	require.NoError(t, err)

	var gotRHDis model.ReferralCommission
	require.NoError(t, db.First(&gotRHDis, cRHDis.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusClawedBack, gotRHDis.Status)
	acc, err = model.FindReferralCommissionAccount(db, 5301)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.IsZero())
}

func TestRound2P1_09_LiveRateRefundEnforcesLifetimeNetCapForMainAndSite(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteReferralRate{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	setTestReferralFreezeDays(t, 7)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	now := time.Now().Unix()
	// Main referral setup (liveEligible == true).
	for _, u := range []model.User{
		{Id: 54001, Username: "r2cap_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 54002, Username: "r2cap_void_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 54003, Username: "r2cap_lim_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 5401, SiteId: 0, UserId: 54001, InviteCode: "R2CAPM",
		Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5401,
		Kind: model.AdtyAccountKindCommission, UserId: 54001, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5401, InviterUserId: 54001, InviteeUserId: 54002}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5401, InviterUserId: 54001, InviteeUserId: 54003}).Error)

	// 54002 only had a voided commission; 54003 had $5 available commission.
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5401, AffiliateUserId: 54001, InviteeUserId: 54002,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2cap-m-void",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(50), Status: model.ReferralCommissionStatusVoid,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5401, AffiliateUserId: 54001, InviteeUserId: 54003,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2cap-m-ok",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(5), Status: model.ReferralCommissionStatusAvailable,
	}).Error)

	// Live-rate refunds: -$200 for 54002 (cap=0 -> 0 debt), -$200 for 54003 (raw -$20 capped to -$5!).
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2cap-m-r1", Direction: "refund",
		SiteId: 0, UserId: 54002, AmountUSD: decimal.NewFromInt(-200), CreatedAt: now - 10, Settled: false,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2cap-m-r2", Direction: "refund",
		SiteId: 0, UserId: 54003, AmountUSD: decimal.NewFromInt(-200), CreatedAt: now - 10, Settled: false,
	}).Error)
	_, err := settleMainReferralConsumeHourTx("2026-08-02T10", now, now)
	require.NoError(t, err)

	negMain, err := GetAdtyMainReferralPendingNegativeUSD(5401)
	require.NoError(t, err)
	assert.True(t, negMain.Equal(decimal.NewFromInt(5)), "main live-rate refund must cap at $5 (0 for voided + 5 for lim), got %s", negMain)

	// Second refund for 54003 -> remainingCap = 5 - 5 = 0 -> debt must stay $5!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2cap-m-r3", Direction: "refund",
		SiteId: 0, UserId: 54003, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 5, Settled: false,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-08-02T11", now, now)
	require.NoError(t, err)
	negMain, err = GetAdtyMainReferralPendingNegativeUSD(5401)
	require.NoError(t, err)
	assert.True(t, negMain.Equal(decimal.NewFromInt(5)))

	// Subsite invite setup (liveEligible == true).
	site := model.AdtySite{Id: 5402, OwnerUserId: 54010, Subdomain: "r2caps", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 54010, Username: "r2caps_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 54011, Username: "r2caps_inviter", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 54012, Username: "r2caps_void_inv", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 54013, Username: "r2caps_lim_inv", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Create(&model.AdtySiteReferralRate{
		SiteId: site.Id, Enabled: true, Rate: decimal.RequireFromString("0.10"),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 54011, InviteeUserId: 54012}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 54011, InviteeUserId: 54013}).Error)

	sVoid := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 54011, InviteeId: 54012, TradeNo: "r2cap-s-void",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(50), Status: model.ReferralCommissionStatusVoid,
	})
	sLim := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 54011, InviteeId: 54013, TradeNo: "r2cap-s-ok",
		Rate: decimal.RequireFromString("0.10"), AmountUSD: decimal.NewFromInt(10), ClawedUSD: decimal.NewFromInt(5),
		CoveredUSD: decimal.NewFromInt(5), Status: model.AdtySiteCommissionAvailable,
	})
	require.NoError(t, db.Create(&sVoid).Error)
	require.NoError(t, db.Create(&sLim).Error)

	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2cap-s-r1", Direction: "refund",
		SiteId: site.Id, UserId: 54012, AmountUSD: decimal.NewFromInt(-200), CreatedAt: now - 10, Settled: false,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2cap-s-r2", Direction: "refund",
		SiteId: site.Id, UserId: 54013, AmountUSD: decimal.NewFromInt(-200), CreatedAt: now - 10, Settled: false,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-08-02T10", now, now, site.Id)
	require.NoError(t, err)

	negSite, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 54011)
	require.NoError(t, err)
	assert.True(t, negSite.Equal(decimal.NewFromInt(5)), "subsite live-rate refund must cap at net $5, got %s", negSite)
}

func TestRound2P2_04_And_P2_05_RiskReleasePreservesFreezeAndFreezeDaysClamped(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteReferralRate{},
		&model.AdtySiteReferralAuditLog{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	oldFreeze := adty_setting.GetReferralSetting().FreezeDays
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{
			"adty_referral_setting.enabled":     "false",
			"adty_referral_setting.freeze_days": strconv.Itoa(oldFreeze),
		})
	})

	// P2-05: Freeze days clamped to [0, 90] across EffectiveReferralFreezeDays and AdtyPublicReferralInfoForSite.
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
		"adty_referral_setting.freeze_days":  "150",
	}))
	assert.Equal(t, 90, adty_setting.EffectiveReferralFreezeDays())
	assert.Equal(t, 90, AdtyPublicReferralInfoForSite(0).FreezeDays)

	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.freeze_days": "-5",
	}))
	assert.Equal(t, 0, adty_setting.EffectiveReferralFreezeDays())
	assert.Equal(t, 0, AdtyPublicReferralInfoForSite(0).FreezeDays)

	// P2-04 Main referral: risk_held records target SettleAt = now + freezeDays*86400;
	// releasing before SettleAt transitions to pending (NOT available) and preserves PendingAmount!
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.freeze_days": "7",
	}))
	now := time.Now().Unix()
	for _, u := range []model.User{
		{Id: 55000, Username: "r2p2_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 55001, Username: "r2p2_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 55002, Username: "r2p2_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 5501, SiteId: 0, UserId: 55001, InviteCode: "R2P204",
		Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: false, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5501,
		Kind: model.AdtyAccountKindCommission, UserId: 55001, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5501, InviterUserId: 55001, InviteeUserId: 55002}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:5501:55002", PendingNegativeUSD: decimal.NewFromInt(3),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r2p2-m-1", Direction: "spend",
		SiteId: 0, UserId: 55002, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 10, Settled: false,
	}).Error)

	_, err := settleMainReferralConsumeHourTx("2026-08-03T10", now, now)
	require.NoError(t, err)

	var mainRH model.ReferralCommission
	require.NoError(t, db.Where("affiliate_id = ? AND invitee_user_id = ?", 5501, 55002).First(&mainRH).Error)
	assert.Equal(t, model.ReferralCommissionStatusRiskHeld, mainRH.Status)
	assert.Equal(t, now+7*86400, mainRH.SettleAt, "risk_held must record target SettleAt = now + 7d")

	require.NoError(t, ReleaseMainReferralRiskHeldCommissionForActor(mainRH.Id, 55000, common.RoleRootUser, false, "cleared", "", ""))
	require.NoError(t, db.First(&mainRH, mainRH.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, mainRH.Status, "unexpired risk_held release must enter pending, not available")
	assert.Equal(t, now+7*86400, mainRH.SettleAt, "SettleAt must stay preserved")
	assert.True(t, mainRH.CommissionAmount.Equal(decimal.NewFromInt(10)), "unexpired release must NOT prematurely burn $3 offset; full $10 stays pending, got %s", mainRH.CommissionAmount)
	negStillHeld, negErr := GetAdtyMainReferralPendingNegativeUSD(5501)
	require.NoError(t, negErr)
	assert.True(t, negStillHeld.Equal(decimal.NewFromInt(3)), "PendingNegativeUSD must stay $3 until maturity, got %s", negStillHeld)

	acc, err := model.FindReferralCommissionAccount(db, 5501)
	require.NoError(t, err)
	assert.True(t, acc.AvailableAmount.IsZero(), "must not credit AvailableAmount before SettleAt")
	assert.True(t, acc.PendingAmount.Equal(decimal.NewFromInt(10)), "PendingAmount must equal full pending $10, got %s", acc.PendingAmount)

	// Matured main risk_held row (SettleAt <= now) nets $3 PendingNegativeUSD at maturity and credits $9 to available!
	maturedMainRH := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 5501, AffiliateUserId: 55001, InviteeUserId: 55002,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "r2p2-m-matured",
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(12),
		Status: model.ReferralCommissionStatusRiskHeld, SettleAt: now - 60,
	}
	require.NoError(t, db.Create(&maturedMainRH).Error)
	require.NoError(t, db.Model(&model.AdtyAccount{}).Where("owner_id = ? AND domain = ?", 5501, model.AdtyAccountDomainMainReferral).
		Update("pending_usd", decimal.NewFromInt(22)).Error)
	require.NoError(t, ReleaseMainReferralRiskHeldCommissionForActor(maturedMainRH.Id, 55000, common.RoleRootUser, false, "matured", "", ""))
	require.NoError(t, db.First(&maturedMainRH, maturedMainRH.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusAvailable, maturedMainRH.Status)
	assert.True(t, maturedMainRH.CommissionAmount.Equal(decimal.NewFromInt(9)), "matured release nets $3 offset -> $9 available, got %s", maturedMainRH.CommissionAmount)
	negAfterMature, negErr := GetAdtyMainReferralPendingNegativeUSD(5501)
	require.NoError(t, negErr)
	assert.True(t, negAfterMature.IsZero(), "PendingNegativeUSD must be netted to 0 on maturity, got %s", negAfterMature)
	acc, err = model.FindReferralCommissionAccount(db, 5501)
	require.NoError(t, err)
	assert.True(t, acc.AvailableAmount.Equal(decimal.NewFromInt(9)))
	assert.True(t, acc.PendingAmount.Equal(decimal.NewFromInt(10)))

	// P2-04 Subsite invite: releasing risk_held preserves original observation_days and target maturity.
	obs7 := int64(7)
	site := model.AdtySite{
		Id: 5502, OwnerUserId: 55010, Subdomain: "r2p2s", Status: model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{ObservationDays: &obs7},
	}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 55010, Username: "r2p2s_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 55011, Username: "r2p2s_inviter", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 55012, Username: "r2p2s_invitee", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(50),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		SiteId: site.Id, UserId: 55011, Status: model.AdtySiteAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: false, WithdrawalEnabled: true,
	}).Error)

	// Risk release is coverage. The 7-day clock starts now, not at row creation.
	createdUnexpired := now - 2*86400
	subUnexpired := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 55011, InviteeId: 55012, TradeNo: fmt.Sprintf("r2p2-s-unexp-%d", now),
		AmountUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionRiskHeld,
		ObservationDays: 7, CreatedAt: createdUnexpired,
	})
	require.NoError(t, db.Create(&subUnexpired).Error)
	releaseStart := time.Now().Unix()
	require.NoError(t, ReleaseSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(subUnexpired.Id), "clear unexp", "127.0.0.1", "test"))

	var afterSubUnexp model.ReferralCommission
	require.NoError(t, db.First(&afterSubUnexp, subUnexpired.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, afterSubUnexp.Status, "unexpired subsite risk_held release must stay covered")
	assert.Equal(t, int64(7), afterSubUnexp.ObservationDays, "must preserve observation_days=7")
	assert.GreaterOrEqual(t, afterSubUnexp.CoveredAt, releaseStart)
	assert.LessOrEqual(t, afterSubUnexp.CoveredAt, time.Now().Unix())
	assert.Equal(t, afterSubUnexp.CoveredAt+7*86400, afterSubUnexp.AvailableAt, "observation starts when the hold is released")

	// A row created 8 days ago still waits 7 days after the hold is released.
	createdMatured := now - 8*86400
	subMatured := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 55011, InviteeId: 55012, TradeNo: fmt.Sprintf("r2p2-s-mat-%d", now),
		AmountUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionRiskHeld,
		ObservationDays: 7, CreatedAt: createdMatured,
	})
	require.NoError(t, db.Create(&subMatured).Error)
	releaseStart = time.Now().Unix()
	require.NoError(t, ReleaseSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(subMatured.Id), "clear matured", "127.0.0.1", "test"))

	var afterSubMat model.ReferralCommission
	require.NoError(t, db.First(&afterSubMat, subMatured.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, afterSubMat.Status, "late risk release must stay covered until the new observation clock ends")
	assert.GreaterOrEqual(t, afterSubMat.CoveredAt, releaseStart)
	assert.LessOrEqual(t, afterSubMat.CoveredAt, time.Now().Unix())
	assert.Equal(t, afterSubMat.CoveredAt+7*86400, afterSubMat.AvailableAt)
	assert.Equal(t, int64(7), afterSubMat.ObservationDays)
}

func TestModeF_P0_03_CrossInviteeOffsetConservationMainAndSiteInvite(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.BillingOperation{},
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteReferralRate{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	setTestReferralFreezeDays(t, 0)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	now := time.Now().Unix()

	// === Part 1: Main Referral infinite-drain exploit & reverse rate-increase double-clawback ===
	for _, u := range []model.User{
		{Id: 56001, Username: "p03_maff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56002, Username: "p03_mu1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56003, Username: "p03_mu2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	rate10 := common.NewDecimalNumberPtr(decimal.NewFromInt(10))
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 5601, SiteId: 0, UserId: 56001, InviteCode: "P03MAFF",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate10,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5601,
		Kind: model.AdtyAccountKindCommission, UserId: 56001, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5601, InviterUserId: 56001, InviteeUserId: 56002}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5601, InviterUserId: 56001, InviteeUserId: 56003}).Error)

	// 1. U1 consumes $100 -> +$10 available.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03m-u1-spend", Direction: "spend",
		SiteId: 0, UserId: 56002, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 40,
	}).Error)
	_, err := settleMainReferralConsumeHourTx("2026-09-01T01", now, now)
	require.NoError(t, err)
	// 2. U1 refunds -$100 -> mref:5601:56002 = $10.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03m-u1-ref", Direction: "refund",
		SiteId: 0, UserId: 56002, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 30,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-01T02", now, now)
	require.NoError(t, err)
	// 3. U2 consumes $100 -> wipes U1's $10 debt (effective=$0, offsetApplied=$10).
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03m-u2-spend", Direction: "spend",
		SiteId: 0, UserId: 56003, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 20,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-01T03", now, now)
	require.NoError(t, err)
	negMid, err := GetAdtyMainReferralPendingNegativeUSD(5601)
	require.NoError(t, err)
	require.True(t, negMid.IsZero(), "U2 spend must clear U1 $10 debt")
	// 4. U2 refunds -$100 -> net spend across U1+U2 is $0 while aff holds $10 available -> MUST write $10 debt!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03m-u2-ref", Direction: "refund",
		SiteId: 0, UserId: 56003, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-01T04", now, now)
	require.NoError(t, err)
	negAfter, err := GetAdtyMainReferralPendingNegativeUSD(5601)
	require.NoError(t, err)
	assert.True(t, negAfter.Equal(decimal.NewFromInt(10)), "NEW-P0-03 main_referral: U2 refund must restore $10 debt, got %s", negAfter)

	// 5. Reverse bug check (rate increase 5% -> 10% + cross-invitee offset): U1 cannot be double-clawed after U2 wiped U1's debt!
	require.NoError(t, db.Create(&model.User{Id: 56011, Username: "p03_maff2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 56012, Username: "p03_mu3", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 56013, Username: "p03_mu4", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	rate5 := common.NewDecimalNumberPtr(decimal.NewFromInt(5))
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 5602, SiteId: 0, UserId: 56011, InviteCode: "P03MAFF2",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate5,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5602,
		Kind: model.AdtyAccountKindCommission, UserId: 56011, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5602, InviterUserId: 56011, InviteeUserId: 56012}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5602, InviterUserId: 56011, InviteeUserId: 56013}).Error)
	// U3 spends $100 @ 5% = $5.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03r-u3-sp", Direction: "spend",
		SiteId: 0, UserId: 56012, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 40,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-02T01", now, now)
	require.NoError(t, err)
	// Rate increases to 10%.
	require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 5602).Update("rate_override", decimal.NewFromInt(10)).Error)
	// U3 refunds half the original 5% charge, incurring $2.50 debt.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03r-u3-ref1", Direction: "refund",
		SiteId: 0, UserId: 56012, AmountUSD: decimal.NewFromInt(-50), CreatedAt: now - 30,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-02T02", now, now)
	require.NoError(t, err)
	// U4 earns $5, clearing U3's first $2.50 of debt.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03r-u4-sp", Direction: "spend",
		SiteId: 0, UserId: 56013, AmountUSD: decimal.NewFromInt(50), CreatedAt: now - 20,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-02T03", now, now)
	require.NoError(t, err)
	// The remaining half reverses the other $2.50 despite the rate increase.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03r-u3-ref2", Direction: "refund",
		SiteId: 0, UserId: 56012, AmountUSD: decimal.NewFromInt(-50), CreatedAt: now - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-02T04", now, now)
	require.NoError(t, err)
	negRev, err := GetAdtyMainReferralPendingNegativeUSD(5602)
	require.NoError(t, err)
	assert.True(t, negRev.Equal(decimal.RequireFromString("2.5")), "second partial refund debt=%s", negRev)
	var lifetime decimal.Decimal
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "mref:5602:56012").Pluck("total_negative_usd", &lifetime).Error)
	assert.True(t, lifetime.Equal(decimal.NewFromInt(5)), "both partial refunds together must reverse the original $5, got %s", lifetime)

	// === Part 2: Subsite Invite infinite-drain exploit (accrual-time + maturity-time) ===
	site := model.AdtySite{Id: 5601, OwnerUserId: 56021, Subdomain: "p03sinv", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 56021, Username: "p03_sowner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56022, Username: "p03_sinviter", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56023, Username: "p03_su1", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56024, Username: "p03_su2", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(200),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("observation_days", int64(0)).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{SiteId: site.Id, Enabled: true, Rate: decimal.RequireFromString("0.10")}))
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 56022, InviteeUserId: 56023}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 56022, InviteeUserId: 56024}).Error)

	// U1 spends $100 -> covered, then ReleaseAdtySiteInviteCommissions moves it to available (+$10).
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03s-u1-sp", Direction: "spend",
		SiteId: site.Id, UserId: 56023, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 40,
	}).Error)
	cnt1, err := settleSiteInviteConsumeHourTx("2026-09-03T01", now, now, site.Id)
	require.NoError(t, err)
	require.Equal(t, 1, cnt1, "setup: U1 spend must settle 1 site_invite commission")
	var u1Comms []model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, site.Id, 56023).Find(&u1Comms).Error)
	require.Len(t, u1Comms, 1)
	require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(now, 0)))
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, site.Id, 56023).Find(&u1Comms).Error)
	require.Equal(t, model.AdtySiteCommissionAvailable, u1Comms[0].Status, "setup: U1 row must be available, got status=%s covered=%s amount=%s", u1Comms[0].Status, u1Comms[0].CoveredUSD, u1Comms[0].CommissionAmount)
	// U1 refunds -$100 -> sinv:5601:56022:56023 = $10.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03s-u1-ref", Direction: "refund",
		SiteId: site.Id, UserId: 56023, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 30,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-03T02", now, now, site.Id)
	require.NoError(t, err)
	siteNegAfterU1Ref, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56022)
	require.NoError(t, err)
	require.True(t, siteNegAfterU1Ref.Equal(decimal.NewFromInt(10)), "setup: U1 refund must create $10 debt, got %s", siteNegAfterU1Ref)
	// U2 spends $100 -> wipes U1's $10 debt at accrual.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03s-u2-sp", Direction: "spend",
		SiteId: site.Id, UserId: 56024, AmountUSD: decimal.NewFromInt(100), CreatedAt: now - 20,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-03T03", now, now, site.Id)
	require.NoError(t, err)
	siteNegAfterU2Sp, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56022)
	require.NoError(t, err)
	require.True(t, siteNegAfterU2Sp.IsZero(), "setup: U2 spend must offset U1 debt to 0, got %s", siteNegAfterU2Sp)
	// U2 refunds -$100 -> MUST restore $10 debt!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03s-u2-ref", Direction: "refund",
		SiteId: site.Id, UserId: 56024, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 10,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-03T04", now, now, site.Id)
	require.NoError(t, err)
	siteNegAfter, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56022)
	require.NoError(t, err)
	assert.True(t, siteNegAfter.Equal(decimal.NewFromInt(10)), "NEW-P0-03 site_invite: U2 refund must restore $10 debt, got %s", siteNegAfter)

	// U2 second refund (-$100) must NOT double-claw beyond U2's $10 earned!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03s-u2-ref2", Direction: "refund",
		SiteId: site.Id, UserId: 56024, AmountUSD: decimal.NewFromInt(-100), CreatedAt: now - 5,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-03T05", now, now, site.Id)
	require.NoError(t, err)
	siteNegAfterDoubleRef, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56022)
	require.NoError(t, err)
	assert.True(t, siteNegAfterDoubleRef.Equal(decimal.NewFromInt(10)), "NEW-P0-03 site_invite reverse: U2 must not be double-clawed beyond $10, got %s", siteNegAfterDoubleRef)

	// === Part 3: Maturity-time cross-invitee offset conservation (main_referral freezeDays=7 & site_invite observationDays=7) ===
	setTestReferralFreezeDays(t, 7)
	require.NoError(t, db.Create(&model.User{Id: 56031, Username: "p03m_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 56032, Username: "p03m_u1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 56033, Username: "p03m_u2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 5603, SiteId: 0, UserId: 56031, InviteCode: "P03M01",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate10,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 5603,
		Kind: model.AdtyAccountKindCommission, UserId: 56031, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5603, InviterUserId: 56031, InviteeUserId: 56032}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 5603, InviterUserId: 56031, InviteeUserId: 56033}).Error)
	// t0: U1 spends $100 (pending, settles at t0+7d), U2 spends $100 at t0+1d (pending, settles at t0+8d).
	t0 := now - 10*86400
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03mat-u1-sp", Direction: "spend",
		SiteId: 0, UserId: 56032, AmountUSD: decimal.NewFromInt(100), CreatedAt: t0 - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-04T01", t0, t0)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03mat-u2-sp", Direction: "spend",
		SiteId: 0, UserId: 56033, AmountUSD: decimal.NewFromInt(100), CreatedAt: t0 + 86400 - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-05T01", t0+86400, t0+86400)
	require.NoError(t, err)
	// t0+7d: U1 matures -> available ($10).
	mainSiteZero := 0
	_, _, err = RunReferralSettlementOnceBatchForSite(t0+7*86400, 100, &mainSiteZero, nil)
	require.NoError(t, err)
	// t0+7d+1h: U1 refunds -$100 -> debt $10.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03mat-u1-ref", Direction: "refund",
		SiteId: 0, UserId: 56032, AmountUSD: decimal.NewFromInt(-100), CreatedAt: t0 + 7*86400 + 100,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-11T02", t0+7*86400+3600, t0+7*86400+3600)
	require.NoError(t, err)
	// t0+8d: U2 matures -> offsets U1's $10 debt!
	_, _, err = RunReferralSettlementOnceBatchForSite(t0+8*86400, 100, &mainSiteZero, nil)
	require.NoError(t, err)
	mNegAfterMature, err := GetAdtyMainReferralPendingNegativeUSD(5603)
	require.NoError(t, err)
	require.True(t, mNegAfterMature.IsZero(), "setup: U2 maturity must offset U1 debt, got %s", mNegAfterMature)
	// t0+9d: U2 refunds -$100 -> MUST restore $10 debt!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03mat-u2-ref", Direction: "refund",
		SiteId: 0, UserId: 56033, AmountUSD: decimal.NewFromInt(-100), CreatedAt: t0 + 9*86400 - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-09-13T01", t0+9*86400, t0+9*86400)
	require.NoError(t, err)
	mNegFinal, err := GetAdtyMainReferralPendingNegativeUSD(5603)
	require.NoError(t, err)
	assert.True(t, mNegFinal.Equal(decimal.NewFromInt(10)), "NEW-P0-03 main maturity: U2 refund must restore $10 debt, got %s", mNegFinal)

	// Site invite maturity-time (observationDays=7)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("observation_days", int64(7)).Error)
	for _, u := range []model.User{
		{Id: 56041, Username: "p03sm_inv", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56042, Username: "p03sm_u1", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 56043, Username: "p03sm_u2", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 56041, InviteeUserId: 56042}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 56041, InviteeUserId: 56043}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03sm-u1-sp", Direction: "spend",
		SiteId: site.Id, UserId: 56042, AmountUSD: decimal.NewFromInt(100), CreatedAt: t0 - 10,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-04T01", t0, t0, site.Id)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03sm-u2-sp", Direction: "spend",
		SiteId: site.Id, UserId: 56043, AmountUSD: decimal.NewFromInt(100), CreatedAt: t0 + 86400 - 10,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-05T01", t0+86400, t0+86400, site.Id)
	require.NoError(t, err)
	require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(t0+7*86400, 0)))
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03sm-u1-ref", Direction: "refund",
		SiteId: site.Id, UserId: 56042, AmountUSD: decimal.NewFromInt(-100), CreatedAt: t0 + 7*86400 + 100,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-11T02", t0+7*86400+3600, t0+7*86400+3600, site.Id)
	require.NoError(t, err)
	require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(t0+8*86400, 0)))
	smNegAfterMature, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56041)
	require.NoError(t, err)
	require.True(t, smNegAfterMature.IsZero(), "setup: site invite U2 maturity must offset U1 debt, got %s", smNegAfterMature)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "p03sm-u2-ref", Direction: "refund",
		SiteId: site.Id, UserId: 56043, AmountUSD: decimal.NewFromInt(-100), CreatedAt: t0 + 9*86400 - 10,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-09-13T01", t0+9*86400, t0+9*86400, site.Id)
	require.NoError(t, err)
	smNegFinal, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 56041)
	require.NoError(t, err)
	assert.True(t, smNegFinal.Equal(decimal.NewFromInt(10)), "NEW-P0-03 site_invite maturity: U2 refund must restore $10 debt, got %s", smNegFinal)
}
