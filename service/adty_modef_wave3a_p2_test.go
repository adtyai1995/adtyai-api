package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_01_SaveSiteTiersDepositIncreaseRaisesCycleTier(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	cf := decimal.RequireFromString("0.85")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "pro", Name: "Pro", Enabled: true, SortOrder: 1,
		DepositUSD: decimal.NewFromInt(500), MinPrincipalUSD: decimal.Zero, CostFactor: &cf,
	}).Error)
	owner := model.User{Id: 97001, Username: "p201_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{
		Id: 9701, OwnerUserId: owner.Id, Subdomain: "p201site", Status: model.AdtySiteStatusActive,
		TierCode: "pro", TierMode: AdtySiteTierModeManual, TierCostFactor: &cf,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(1200), RequiredBalance: decimal.NewFromInt(500),
		CycleNumber: 1, CycleTierUSD: decimal.NewFromInt(500), CycleUsedUSD: decimal.NewFromInt(100),
	}).Error)

	// Increase Pro tier deposit from $500 -> $1000.
	require.NoError(t, UpdateAdtySiteTiers([]model.AdtySiteTier{
		{
			Code: "pro", Name: "Pro", Enabled: true, SortOrder: 1,
			DepositUSD: decimal.NewFromInt(1000), MinPrincipalUSD: decimal.Zero, CostFactor: &cf,
		},
	}))

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.True(t, w.RequiredBalance.Equal(decimal.NewFromInt(1000)))
	assert.True(t, w.CycleTierUSD.Equal(decimal.NewFromInt(1000)), "NEW-P2-01: cycle_tier_usd must increase to 1000, got %s", w.CycleTierUSD)
	assert.True(t, w.CycleUsedUSD.Equal(decimal.NewFromInt(100)), "cycle_used_usd must remain preserved")
}

func TestModeF_P2_02_OpenSiteRejectsUnearnedAutoTier(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralAffiliate{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	prevReseller := *adty_setting.GetResellerSetting()
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
		"enabled":      "true",
		"root_domains": `["adtyai-fz.top"]`,
	}))
	t.Cleanup(func() {
		en := "false"
		if prevReseller.Enabled {
			en = "true"
		}
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
			"enabled": en,
		})
	})

	cf0 := decimal.RequireFromString("0.90")
	cf1 := decimal.RequireFromString("0.80")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "starter", Name: "Starter", Enabled: true, SortOrder: 1,
		DepositUSD: decimal.Zero, MinPrincipalUSD: decimal.Zero, CostFactor: &cf0,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "vip", Name: "VIP", Enabled: true, SortOrder: 2,
		DepositUSD: decimal.NewFromInt(500), MinPrincipalUSD: decimal.Zero, CostFactor: &cf1,
	}).Error)

	// 1. Unearned VIP with tierMode=auto & InitialMargin=0 MUST be rejected.
	_, _, _, err := OpenAdtySiteWithAudit(0, "p202auto", model.AdtySiteOpenedByAdmin, AdtySitePreset{
		OperatorId: 1,
		TierCode:   "vip",
		TierMode:   AdtySiteTierModeAuto,
		NewOwner:   &AdtyNewOwnerInput{Username: "p202_owner1", Password: "Password123!"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Auto mode requires")

	// 2. Manual pin of VIP with InitialMargin=0 MUST succeed.
	siteManual, _, _, err := OpenAdtySiteWithAudit(0, "p202man", model.AdtySiteOpenedByAdmin, AdtySitePreset{
		OperatorId: 1,
		TierCode:   "vip",
		TierMode:   AdtySiteTierModeManual,
		NewOwner:   &AdtyNewOwnerInput{Username: "p202_owner2", Password: "Password123!"},
	})
	require.NoError(t, err)
	assert.Equal(t, "vip", siteManual.TierCode)
	assert.Equal(t, AdtySiteTierModeManual, siteManual.TierMode)

	// 3. Auto VIP with InitialMargin=$500 (earned!) MUST succeed.
	m500 := decimal.NewFromInt(500)
	siteEarned, _, _, err := OpenAdtySiteWithAudit(0, "p202earn", model.AdtySiteOpenedByAdmin, AdtySitePreset{
		OperatorId:       1,
		TierCode:         "vip",
		TierMode:         AdtySiteTierModeAuto,
		InitialMarginUSD: &m500,
		NewOwner:         &AdtyNewOwnerInput{Username: "p202_owner3", Password: "Password123!"},
	})
	require.NoError(t, err)
	assert.Equal(t, "vip", siteEarned.TierCode)
	assert.Equal(t, AdtySiteTierModeAuto, siteEarned.TierMode)
}

func TestModeF_P2_03_ArchivedSiteOwnerRejectedFromTeamMembership(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
	)
	archivedOwner := model.User{Id: 97301, Username: "p203_arch_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&archivedOwner).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 9731, OwnerUserId: archivedOwner.Id, Subdomain: "p203closed", Status: model.AdtySiteStatusClosed,
	}).Error)

	err := rejectTeamStaffOrOwnerIdentityTx(db, archivedOwner.Id)
	assert.ErrorIs(t, err, ErrAdtyTeamForbidden, "NEW-P2-03: archived closed-site owner must remain forbidden from main-site team membership")
}

func TestModeF_P2_06_PartnerCommissionReleaseResumesInviteCoverage(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.ReferralCommission{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyAnomalyDisposition{},
	)
	now := time.Now().Unix()
	owner := model.User{Id: 97601, Username: "p206_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 97602, Username: "p206_inviter", SiteId: 9761, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	invitee := model.User{Id: 97603, Username: "p206_invitee", SiteId: 9761, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{owner, inviter, invitee} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 9761, OwnerUserId: owner.Id, Subdomain: "p206ref", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero,
	}).Error)

	// Pending-coverage site_invite commission waiting for earnings ($8).
	invComm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: inviter.Id, InviteeId: invitee.Id, TradeNo: "p206-inv-1",
		AmountUSD: decimal.NewFromInt(8), Status: model.AdtySiteCommissionPendingCoverage,
		ObservationDays: 7, CreatedAt: now - 3600,
	})
	require.NoError(t, db.Create(&invComm).Error)

	// Matured partner commission ($15) due for release into site's earnings wallet.
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSitePartner,
		SiteId:           site.Id,
		ReferredSiteId:   9762,
		HourSlot:         "2026-09-10T01",
		SourceType:       "site_partner",
		SourceTradeNo:    "p206-partner-1",
		Status:           model.ReferralCommissionStatusPending,
		CommissionAmount: decimal.NewFromInt(15),
		AvailableAt:      now - 10,
	}).Error)

	released, err := ReleaseAdtySitePartnerCommissions(now)
	require.NoError(t, err)
	assert.Equal(t, 1, released)

	var invAfter model.ReferralCommission
	require.NoError(t, db.First(&invAfter, invComm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, invAfter.Status, "NEW-P2-06: partner release must immediately resume pending site-invite coverage")
	assert.True(t, invAfter.CoveredUSD.Equal(decimal.NewFromInt(8)))
}
