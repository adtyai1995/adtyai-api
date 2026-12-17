package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_18_MainSiteBonusMethodsRespectMainAudienceAndTxCheck(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtyEpayChannel{})

	subsiteOnlyScenes := []model.AdtyPaymentScene{
		{
			Key:       "subsite_usdt",
			Name:      "Subsite USDT",
			Enabled:   true,
			Business:  model.AdtyBusinessWalletTopup,
			Providers: []string{model.PaymentProviderAdtyBEpusdt},
			Methods:   []string{"usdt.trc20"},
			SiteScope: "all_sites",
			UserTypes: []string{"site_customer"},
		},
	}
	assert.Empty(t, enabledMainSiteBonusMethodsFromScenes(subsiteOnlyScenes),
		"subsite-only USDT scene must not enable main-site bonus methods")

	payload, err := common.Marshal(subsiteOnlyScenes)
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{
		ID:      1,
		Version: 1,
		Payload: string(payload),
	}))
	err = EnsureMainSiteBonusMethodEnabledTx(db, "usdt")
	assert.ErrorIs(t, err, ErrAdtyBonusMethodNotEnabled)
}

func TestModeF_P2_21_ManualDisabledTierCanTransferEarningsToMargin(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AuditLog{},
	)

	ownerManual := model.User{Id: 9201, Username: "p221_manual", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerAuto := model.User{Id: 9202, Username: "p221_auto", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&ownerManual).Error)
	require.NoError(t, db.Create(&ownerAuto).Error)

	cf := decimal.RequireFromString("0.8")
	disabledTier := model.AdtySiteTier{
		Code:       "legacy_vip",
		Name:       "Legacy VIP",
		DepositUSD: decimal.NewFromInt(100),
		CostFactor: &cf,
		Enabled:    false,
	}
	require.NoError(t, db.Create(&disabledTier).Error)

	manualSite := model.AdtySite{
		Id: 921, Subdomain: "p221-manual", OwnerUserId: ownerManual.Id,
		Status: model.AdtySiteStatusActive, TierCode: "legacy_vip", TierMode: AdtySiteTierModeManual,
	}
	autoSite := model.AdtySite{
		Id: 922, Subdomain: "p221-auto", OwnerUserId: ownerAuto.Id,
		Status: model.AdtySiteStatusActive, TierCode: "legacy_vip", TierMode: AdtySiteTierModeAuto,
	}
	require.NoError(t, db.Create(&manualSite).Error)
	require.NoError(t, db.Create(&autoSite).Error)
	for _, s := range []model.AdtySite{manualSite, autoSite} {
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			Domain: model.AdtyAccountDomainSiteOwner, SiteId: s.Id, OwnerId: int64(s.Id),
			Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(50),
		}).Error)
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			Domain: model.AdtyAccountDomainSiteOwner, SiteId: s.Id, OwnerId: int64(s.Id),
			Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100), RequiredBalance: decimal.NewFromInt(100),
		}).Error)
	}

	require.NoError(t, TransferAdtyEarningToMargin(manualSite.Id, ownerManual.Id, decimal.NewFromInt(10), "p221-manual-ok"))
	err := TransferAdtyEarningToMargin(autoSite.Id, ownerAuto.Id, decimal.NewFromInt(10), "p221-auto-reject")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Margin tier is not configured")
}

func TestModeF_P2_22_SettlementSheetIncludesExternalReversalInAdjustments(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.PaymentOrder{},
		&model.AdtySite{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteWithdrawal{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAccountLedger{},
		&model.AdtyVoucher{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyAnomalyDisposition{},
	)

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain:         model.AdtyAccountDomainSiteOwner,
		SiteId:         925,
		OwnerId:        925,
		WalletKind:     model.AdtySiteWalletEarnings,
		Type:           "external_reversal",
		Delta:          decimal.RequireFromString("-12.50"),
		IdempotencyKey: "p222-ext-rev-1",
		CreatedAt:      now,
	}).Error)
	// Operating wallet rows must remain excluded from AdjustmentUSD.
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain:         model.AdtyAccountDomainSiteOwner,
		SiteId:         925,
		OwnerId:        925,
		WalletKind:     model.AdtySiteWalletOperating,
		Type:           "external_reversal",
		Delta:          decimal.RequireFromString("-5.00"),
		IdempotencyKey: "p222-ext-rev-op",
		CreatedAt:      now,
	}).Error)

	sheet, err := summarizeAdtySiteSettlementTx(db, 925, time.Unix(now, 0).UTC().Format("2006-01-02"), now-60, now+60)
	require.NoError(t, err)
	assert.True(t, sheet.AdjustmentUSD.Equal(decimal.RequireFromString("-12.50")),
		"expected AdjustmentUSD=-12.50, got %s", sheet.AdjustmentUSD.String())
}

func TestModeF_P2_23_CloseIncrementsOwnerAuthVersionAndImmediateReplayExecutes(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.UserSession{},
		&model.Token{},
		&model.UserAccessToken{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyCommissionOffset{},
		&model.AdtyVoucher{},
		&model.AdtyOutboxDelivery{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyGiftFulfillment{},
		&model.AdtySiteDomain{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AuditLog{},
	)

	now := time.Now().Unix()
	owner := model.User{Id: 9231, Username: "p223_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&owner).Error)

	site := model.AdtySite{
		Id:             923,
		Subdomain:      "p223-site",
		OwnerUserId:    owner.Id,
		Status:         model.AdtySiteStatusClosing,
		CloseExecuteAt: now - 10,
	}
	require.NoError(t, db.Create(&site).Error)
	// Seed revision 1 (superseded) and revision 2 (latest emergency schedule) while site remained closing.
	b1 := model.FromAdtySiteCloseMailBatch(model.AdtySiteCloseMailBatch{
		SiteId: site.Id, Revision: 1, ExecuteAt: now + 86400, RetryStatus: model.AdtySiteCloseMailRetryNone, CreatedAt: now - 100, UpdatedAt: now - 100,
	})
	b2 := model.FromAdtySiteCloseMailBatch(model.AdtySiteCloseMailBatch{
		SiteId: site.Id, Revision: 2, PreviousExecuteAt: now + 86400, ExecuteAt: now - 10, RetryStatus: model.AdtySiteCloseMailRetryNone, CreatedAt: now - 10, UpdatedAt: now - 10,
	})
	require.NoError(t, db.Create(&b1).Error)
	require.NoError(t, db.Create(&b2).Error)

	closedSite, _, replay, err := ScheduleAdtySiteCloseWithAudit(site.Id, 1, AdtySiteClosePlan{
		Immediate: true,
		Reason:    "retry emergency close",
	})
	require.NoError(t, err)
	assert.True(t, replay)
	require.NotNil(t, closedSite)
	assert.Equal(t, model.AdtySiteStatusClosed, closedSite.Status, "immediate replay while still closing must execute closure")
	assert.Equal(t, b2.Id, closedSite.CloseMailBatchId, "replay must return latest revision receipt, not stale revision 1")

	var reloadedOwner model.User
	require.NoError(t, db.First(&reloadedOwner, owner.Id).Error)
	assert.Greater(t, reloadedOwner.AuthVersion, int64(1), "site closure must increment owner auth_version")
}

func TestModeF_P2_24_LegacyNullSiteBatchIgnoresClosedSite(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
	)

	closedSite := model.AdtySite{Id: 924, Subdomain: "p224-closed", OwnerUserId: 9240, Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&closedSite).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "p224-trade-1",
		UserId:  9241,
		SiteId:  closedSite.Id,
		Status:  common.TopUpStatusSuccess,
	}).Error)

	batch := &model.AdtyFundBatch{
		UserId: 9241,
		Source: "p224-trade-1",
		Kind:   model.AdtyFundBatchKindPrincipal,
		SiteId: nil, // legacy NULL site_id
	}
	siteID, err := adtyBatchSiteIDTx(db, batch)
	require.NoError(t, err)
	assert.Equal(t, 0, siteID, "legacy site_id=NULL batch pointing to a closed site must resolve to main site (0)")
}
