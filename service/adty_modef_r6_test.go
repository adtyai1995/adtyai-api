package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openModeFR6TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	prevOptMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
	})
	return setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtySiteReferralAuditLog{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
}

func TestModeF_R6_P0_01_NoPrematureCrossBucketOffsetDuringFreezeWindow(t *testing.T) {
	db := openModeFR6TestDB(t)
	now := time.Now().Unix()

	// === Track 1: main_referral with freeze_days=7 ===
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
		"adty_referral_setting.freeze_days":  "7",
	}))
	for _, u := range []model.User{
		{Id: 96001, Username: "r6_main_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96002, Username: "r6_main_u1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96003, Username: "r6_main_u2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 9601, SiteId: 0, UserId: 96001, InviteCode: "R6P001M",
		Status: model.ReferralAffiliateStatusApproved,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 9601,
		Kind: model.AdtyAccountKindCommission, UserId: 96001, Currency: "USD",
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 9601, InviterUserId: 96001, InviteeUserId: 96002}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 9601, InviterUserId: 96001, InviteeUserId: 96003}).Error)
	// Existing $40 debt from U1 refund.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:9601:96002",
		PendingNegativeUSD: decimal.NewFromInt(40), TotalNegativeUSD: decimal.NewFromInt(40),
	}).Error)

	// Day 0: U2 spends $400 -> $40 commission MUST enter pending without burning U1's $40 debt!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r6-m-u2-sp", Direction: "spend",
		SiteId: 0, UserId: 96003, AmountUSD: decimal.NewFromInt(400), CreatedAt: now - 10,
	}).Error)
	_, err := settleMainReferralConsumeHourTx("2026-10-01T01", now, now)
	require.NoError(t, err)

	mainNegDay0, err := GetAdtyMainReferralPendingNegativeUSD(9601)
	require.NoError(t, err)
	assert.True(t, mainNegDay0.Equal(decimal.NewFromInt(40)), "Track 1 Day-0 unmatured spend must NOT burn PendingNegativeUSD, got %s", mainNegDay0)

	var mainComm model.ReferralCommission
	require.NoError(t, db.Where("affiliate_id = ? AND invitee_user_id = ?", 9601, 96003).First(&mainComm).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, mainComm.Status)
	assert.True(t, mainComm.CommissionAmount.Equal(decimal.NewFromInt(40)))
	assert.True(t, mainComm.OffsetAppliedUSD.IsZero())

	// Day 7 maturity: RunReferralSettlementOnceBatchForSite nets $40 debt atomically!
	mainSiteZero := 0
	_, _, err = RunReferralSettlementOnceBatchForSite(now+7*86400, 100, &mainSiteZero, nil)
	require.NoError(t, err)
	mainNegDay7, err := GetAdtyMainReferralPendingNegativeUSD(9601)
	require.NoError(t, err)
	assert.True(t, mainNegDay7.IsZero(), "Track 1 Day-7 maturity must net PendingNegativeUSD to 0, got %s", mainNegDay7)

	// === Track 2: site_invite with observation_days=7 ===
	obs7 := int64(7)
	site := model.AdtySite{
		Id: 9602, OwnerUserId: 96010, Subdomain: "r6p0s", Status: model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{ObservationDays: &obs7},
	}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 96010, Username: "r6_s_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96011, Username: "r6_s_inv", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96012, Username: "r6_s_u1", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96013, Username: "r6_s_u2", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(200),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{SiteId: site.Id, Enabled: true, Rate: decimal.RequireFromString("0.10")}))
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 96011, InviteeUserId: 96012}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 96011, InviteeUserId: 96013}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:9602:96011:96012",
		PendingNegativeUSD: decimal.NewFromInt(40), TotalNegativeUSD: decimal.NewFromInt(40),
	}).Error)

	// Day 0: U2 spends $400 -> $40 covered commission stays in 7d observation; $40 debt MUST stay intact!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r6-s-u2-sp", Direction: "spend",
		SiteId: site.Id, UserId: 96013, AmountUSD: decimal.NewFromInt(400), CreatedAt: now - 10,
	}).Error)
	_, err = settleSiteInviteConsumeHourTx("2026-10-01T01", now, now, site.Id)
	require.NoError(t, err)

	siteNegDay0, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 96011)
	require.NoError(t, err)
	assert.True(t, siteNegDay0.Equal(decimal.NewFromInt(40)), "Track 2 Day-0 unmatured spend must NOT burn PendingNegativeUSD, got %s", siteNegDay0)

	var siteComm model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND invitee_user_id = ?", model.ReferralProgramSiteInvite, site.Id, 96013).First(&siteComm).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, siteComm.Status)
	assert.True(t, siteComm.OffsetAppliedUSD.IsZero())
	assert.True(t, siteComm.EarningsHoldUSD.Equal(decimal.NewFromInt(40)))

	// Day 7 maturity: ReleaseAdtySiteInviteCommissions nets $40 debt and releases $40 hold back to earnings!
	require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(now+7*86400, 0)))
	siteNegDay7, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 96011)
	require.NoError(t, err)
	assert.True(t, siteNegDay7.IsZero(), "Track 2 Day-7 maturity must net PendingNegativeUSD to 0, got %s", siteNegDay7)
	var earnings model.AdtySiteWallet
	require.NoError(t, db.Where("domain = ? AND owner_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).First(&earnings).Error)
	assert.True(t, earnings.FrozenUSD.IsZero(), "owner $40 hold must be released on maturity offset, got frozen=%s", earnings.FrozenUSD)
}

func TestModeF_R6_P1_01_DelayedCoverageMaturityNetsPendingNegativeAndReleasesHold(t *testing.T) {
	db := openModeFR6TestDB(t)
	now := time.Now().Unix()
	day0 := now - 8*86400

	obs7 := int64(7)
	site := model.AdtySite{
		Id: 9603, OwnerUserId: 96020, Subdomain: "r6p1s", Status: model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{ObservationDays: &obs7},
	}
	require.NoError(t, db.Create(&site).Error)
	for _, u := range []model.User{
		{Id: 96020, Username: "r6p1_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96021, Username: "r6p1_inv", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96022, Username: "r6p1_u1", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 96023, Username: "r6p1_u2", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	// Site starts with $0 earnings on Day 0, then receives $60 earnings by Day 8.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(60),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero,
	}).Error)

	// Day 0 pending_coverage commission ($50, 7d observation -> already matured on Day 8).
	comm := &model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  96021,
		InviteeUserId:    96023,
		SourceType:       model.ReferralSourceConsume,
		SourceTradeNo:    "r6p1-c2",
		Rate:             decimal.RequireFromString("0.1"),
		CommissionAmount: decimal.NewFromInt(50),
		Status:           model.AdtySiteCommissionPendingCoverage,
		ObservationDays:  7,
		CreatedAt:        day0,
	}
	require.NoError(t, db.Create(comm).Error)

	// Day 3: $40 PendingNegativeUSD from invitee U1.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:9603:96021:96022",
		PendingNegativeUSD: decimal.NewFromInt(40), TotalNegativeUSD: decimal.NewFromInt(40),
	}).Error)

	// Day 8: ResumeAdtySiteInviteCoverage covers C2 AND immediately nets $40 debt + releases $40 hold!
	require.NoError(t, ResumeAdtySiteInviteCoverage(site.Id, time.Unix(now, 0)))

	negAfter, err := GetAdtySiteInvitePendingNegativeUSD(site.Id, 96021)
	require.NoError(t, err)
	assert.True(t, negAfter.IsZero(), "matured delayed coverage MUST net $40 PendingNegativeUSD to 0, got %s", negAfter)

	var gotComm model.ReferralCommission
	require.NoError(t, db.First(&gotComm, comm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, gotComm.Status)
	assert.True(t, gotComm.OffsetAppliedUSD.Equal(decimal.NewFromInt(40)), "expected offset_applied_usd=40, got %s", gotComm.OffsetAppliedUSD)
	assert.True(t, gotComm.ClawedUSD.Equal(decimal.NewFromInt(40)), "expected clawed_usd=40, got %s", gotComm.ClawedUSD)
	assert.True(t, gotComm.EarningsHoldUSD.Equal(decimal.NewFromInt(10)), "only net $10 hold should remain frozen, got %s", gotComm.EarningsHoldUSD)

	var earnings model.AdtySiteWallet
	require.NoError(t, db.Where("domain = ? AND owner_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).First(&earnings).Error)
	assert.True(t, earnings.FrozenUSD.Equal(decimal.NewFromInt(10)), "owner wallet frozen_usd must release $40 leaving $10, got %s", earnings.FrozenUSD)
}
