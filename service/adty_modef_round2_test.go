package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R2_01_MidjourneySiteInviteFundingReleasesOnFailureAndZeroPrincipalSuccess(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.Task{},
		&model.Channel{},
		&model.Log{},
		&model.PaymentOrder{},
		&model.BillingOperation{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyWithdrawal{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyCommissionOffset{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAnomalyDisposition{},
	)
	oldReserveHook := model.AdtyReserveSiteInviteFundingTx
	oldFinalizeHook := model.AdtyFinalizeSiteInviteFundingTx
	model.AdtyReserveSiteInviteFundingTx = reserveAdtySiteInviteFundingTx
	model.AdtyFinalizeSiteInviteFundingTx = finalizeAdtySiteInviteFundingTx
	t.Cleanup(func() {
		model.AdtyReserveSiteInviteFundingTx = oldReserveHook
		model.AdtyFinalizeSiteInviteFundingTx = oldFinalizeHook
	})

	nowUS := time.Now().UnixMicro()
	owner := model.User{Id: 9601, Username: "r2_mj_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9602, Username: "r2_mj_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 960}
	customer := model.User{Id: 9603, Username: "r2_mj_cust", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 960, Quota: 10000000}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&customer).Error)

	site := model.AdtySite{
		Id:                       960,
		Subdomain:                "r2-mj-site",
		OwnerUserId:              owner.Id,
		Status:                   model.AdtySiteStatusActive,
		InviteFundingStartedAtUS: nowUS - 1000,
		ReferralRateConfig: model.AdtyJSONObject[model.AdtySiteReferralRateStored]{
			Data: &model.AdtySiteReferralRateStored{
				Enabled: true,
				Rate:    decimal.RequireFromString("0.1"),
			},
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		OwnerId: int64(site.Id),
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		OwnerId: int64(site.Id),
		Kind:    model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId:        site.Id,
		InviterUserId: inviter.Id,
		InviteeUserId: customer.Id,
	}).Error)

	// Bonus batch so Midjourney spend has 0 qualified operating principal (paidQuota == 0).
	siteID := site.Id
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   int64(customer.Id),
		UserId:    customer.Id,
		SiteId:    &siteID,
		Source:    "R2_MJ_BONUS",
		Kind:      model.AdtyFundBatchKindBonus,
		Original:  10000000,
		Remaining: 10000000,
	}).Error)

	gin.SetMode(gin.TestMode)
	ctx := context.Background()

	// --- Case A: Submitted Midjourney task -> inviter deletion blocked & reserved_funding_usd reported -> FAILURE releases hold ---
	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	c1.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	failTask := &model.Midjourney{
		UserId:                 customer.Id,
		ChannelId:              1,
		MjId:                   "mj-fail-r2-1",
		Action:                 constant.MjActionImagine,
		Status:                 model.TaskStatusSubmitted,
		Quota:                  500000,
		BillingOperationKey:    "mj:r2-fail-1",
		BillingChargePending:   true,
		BillingSiteId:          site.Id,
		BillingSiteMarkup:      1.0,
		BillingSiteOwnerUserId: owner.Id,
	}
	require.NoError(t, reserveMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, failTask, 500000, c1))
	require.NoError(t, failTask.Insert())
	_, err := SettleMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, failTask, true)
	require.NoError(t, err)

	// Persisted mj_charge MUST keep its funding hold and appear in reserved_funding_usd.
	var persistedOp model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", failTask.BillingOperationKey).First(&persistedOp).Error)
	assert.Equal(t, "mj_charge", persistedOp.Kind)
	require.NotNil(t, persistedOp.SiteInviteFunding.Data)
	assert.Equal(t, "0.1", persistedOp.SiteInviteFunding.Data.EarningsUSD.String())
	refView, err := LoadAdtyOwnerSiteReferral(site.Id, owner.Id)
	require.NoError(t, err)
	assert.Equal(t, "0.1", refView.ReservedFundingUSD, "reserved_funding_usd must include mj_charge holds")

	// Transition to FAILURE and refund -> mj_refund must release the frozen owner hold back to 0.
	failNext := *failTask
	failNext.Status = model.TaskStatusFailure
	failNext.Progress = "100%"
	failNext.FailReason = "upstream failed"
	require.NoError(t, ApplyMidjourneyUpdate(ctx, failTask, failNext, "upstream failed"))

	var earningsAfterFail model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earningsAfterFail).Error)
	assert.True(t, earningsAfterFail.FrozenUSD.IsZero(), "failed Midjourney task must release site-invite FrozenUSD, got %s", earningsAfterFail.FrozenUSD)

	// --- Case B: 100% bonus-paid Midjourney task reaches SUCCESS -> releases hold immediately ---
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	succTask := &model.Midjourney{
		UserId:                 customer.Id,
		ChannelId:              1,
		MjId:                   "mj-succ-r2-2",
		Action:                 constant.MjActionImagine,
		Status:                 model.TaskStatusSubmitted,
		Quota:                  500000,
		BillingOperationKey:    "mj:r2-succ-2",
		BillingChargePending:   true,
		BillingSiteId:          site.Id,
		BillingSiteMarkup:      1.0,
		BillingSiteOwnerUserId: owner.Id,
	}
	require.NoError(t, reserveMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, succTask, 500000, c2))
	require.NoError(t, succTask.Insert())
	_, err = SettleMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, succTask, true)
	require.NoError(t, err)

	succNext := *succTask
	succNext.Status = model.TaskStatusSuccess
	succNext.Progress = "100%"
	succNext.ImageUrl = "https://cdn.example.com/mj-succ-r2-2.png"
	require.NoError(t, ApplyMidjourneyUpdate(ctx, succTask, succNext, ""))

	var earningsAfterSuccess model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earningsAfterSuccess).Error)
	assert.True(t, earningsAfterSuccess.FrozenUSD.IsZero(), "100%% bonus-paid Midjourney SUCCESS must release site-invite FrozenUSD, got %s", earningsAfterSuccess.FrozenUSD)

	var taskRow model.Task
	require.NoError(t, db.First(&taskRow, succTask.Id).Error)
	assert.False(t, taskRow.BillingPending, "billing_pending must be cleared after site-invite finalization")
}

func TestModeF_R2_02_HasPendingLegacySiteInviteTermsChecksAllInvitees(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.ReferralBinding{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.Task{},
	)
	site := model.AdtySite{Id: 961, Subdomain: "r2-legacy-est", OwnerUserId: 9610, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	inviterID := 9611
	inviteeA, inviteeB := 9612, 9613
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: inviterID, InviteeUserId: inviteeA}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: inviterID, InviteeUserId: inviteeB}).Error)

	// Event for inviteeA sorts BEFORE inviteeB by operation_key and has NO legacy terms.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeConsume,
		SiteId:       site.Id,
		UserId:       inviteeA,
		OperationKey: "a_op_no_terms",
		Direction:    "spend",
		Quota:        500000,
		Settled:      false,
	}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "a_op_no_terms",
		UserId:       inviteeA,
		SiteId:       site.Id,
		Kind:         "request",
		State:        model.BillingSettled,
	}).Error)

	// Event for inviteeB sorts AFTER inviteeA and HAS captured legacy terms.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeConsume,
		SiteId:       site.Id,
		UserId:       inviteeB,
		OperationKey: "z_op_with_terms",
		Direction:    "spend",
		Quota:        500000,
		Settled:      false,
	}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "z_op_with_terms",
		UserId:       inviteeB,
		SiteId:       site.Id,
		Kind:         "request",
		State:        model.BillingSettled,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:       model.SiteInviteFundingLegacy,
				InviterID:     inviterID,
				TermsCaptured: true,
				Eligible:      true,
				Rate:          decimal.RequireFromString("0.1"),
			},
		},
	}).Error)

	hasTerms, err := hasPendingLegacySiteInviteTermsTx(db, &site, inviterID)
	require.NoError(t, err)
	assert.True(t, hasTerms, "must detect captured legacy terms on inviteeB even when events[0] belongs to inviteeA")
}

func TestModeF_R2_03_OpenSiteWithInitialMarginOpensMarginCycleOne(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteDomain{},
		&model.ReferralAffiliate{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	prevReseller := *adty_setting.GetResellerSetting()
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
		"enabled":      "true",
		"root_domains": `["resell-r2.example.com"]`,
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

	root := model.User{Id: 9620, Username: "r2_open_root", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)

	cf0 := decimal.RequireFromString("0.9")
	cf1 := decimal.RequireFromString("0.8")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "r2_t0", Name: "Starter", Enabled: true, DepositUSD: decimal.Zero, MinPrincipalUSD: decimal.Zero, CostFactor: &cf0, SortOrder: 1,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "r2_t1", Name: "Growth", Enabled: true, DepositUSD: decimal.NewFromInt(100), MinPrincipalUSD: decimal.Zero, CostFactor: &cf1, SortOrder: 2,
	}).Error)

	initMargin := decimal.NewFromInt(100)
	site, _, _, err := OpenAdtySiteWithAudit(0, "r2-cycle1", model.AdtySiteOpenedByAdmin, AdtySitePreset{
		OperatorId:       root.Id,
		TierMode:         AdtySiteTierModeAuto,
		InitialMarginUSD: &initMargin,
		NewOwner: &AdtyNewOwnerInput{
			Username: "r2_cycle1_owner",
			Password: "StrongPassword123!",
			Email:    "r2-cycle1@example.com",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, site)
	assert.Equal(t, "r2_t1", site.TierCode)

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.Equal(t, int64(1), margin.CycleNumber, "opening with initial margin qualifying for auto tier must open Margin Cycle #1")
	assert.True(t, margin.CycleTierUSD.Equal(decimal.NewFromInt(100)), "cycle_tier_usd must match upgraded tier deposit, got %s", margin.CycleTierUSD)
}

func TestModeF_R2_04_VoidClosedSitePendingCoverageChecksFundWriteRestriction(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	root := model.User{Id: 9630, Username: "r2_void_root", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9631, Username: "r2_void_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&inviter).Error)

	site := model.AdtySite{Id: 963, Subdomain: "r2-void-closed", OwnerUserId: 9632, Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&site).Error)
	comm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  inviter.Id,
		CommissionAmount: decimal.NewFromInt(10),
		CoveredUSD:       decimal.NewFromInt(4),
		Status:           model.AdtySiteCommissionPendingCoverage,
	}
	require.NoError(t, db.Create(&comm).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyOperatingShortfall,
		Ref:    "r2-void-anom",
		SiteId: site.Id,
		Status: "reviewing",
	}).Error)

	err := VoidClosedSiteInviteCommissionForActor(int64(comm.Id), root.Id, common.RoleRootUser, false, "test void", "127.0.0.1", "test-ua")
	require.Error(t, err)
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestAdtyPG18ModeF_R2_01_MidjourneyChargeBlocksInviterDeletion(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}))
	inviterID := 9642
	siteID := 964
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "mj:r2-pg18-inviter-block",
		UserId:       9643,
		SiteId:       siteID,
		Kind:         "mj_charge",
		State:        model.BillingSettled,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:      model.SiteInviteFundingV1,
				InviterID:    inviterID,
				Rate:         decimal.RequireFromString("0.1"),
				QuotaCeiling: common.FixedQuotaPerUnit,
				EarningsUSD:  decimal.RequireFromString("0.1"),
			},
		},
	}).Error)

	blocked, err := model.HasPendingSiteInviteFundingForInviterTx(db, inviterID)
	require.NoError(t, err)
	assert.True(t, blocked, "persisted mj_charge hold must block inviter deletion on PG18")

	sites, err := model.PendingSiteInviteFundingSitesTx(db, inviterID)
	require.NoError(t, err)
	assert.Equal(t, []int{siteID}, sites, "PendingSiteInviteFundingSitesTx must include mj_charge site on PG18")
}
