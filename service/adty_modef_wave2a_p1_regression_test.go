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

func TestModeF_P1_02_DeleteSitePreservesDisabledOwnerAndRevokesAllSessions(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.UserSession{},
		&model.UserAccessToken{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTicket{},
		&model.AdtyVoucher{},
		&model.AdtyWithdrawal{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteSettlementSheet{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyCommissionOffset{},
		&model.AdtyPartnerLead{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	now := time.Now().Unix()

	root := model.User{Id: 92001, Username: "p102_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	disabledOwner := model.User{
		Id: 92002, Username: "p102_banned_owner", Role: common.RoleCommonUser,
		Status: common.UserStatusDisabled, SiteId: 0, AuthVersion: 1,
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&disabledOwner).Error)

	site := model.AdtySite{
		Id: 9201, OwnerUserId: disabledOwner.Id, Subdomain: "p102zero",
		Status: model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)

	// Sessions issued on BOTH main site (IssuedSiteID=0) and subsite (IssuedSiteID=site.Id).
	mainSiteZero := 0
	subSiteID := site.Id
	mainSess := model.UserSession{
		SID: "p102-main-sess", UserID: disabledOwner.Id, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, IssuedSiteID: &mainSiteZero,
		CreatedAt: now - 60, LastActiveAt: now - 60, ExpiresAt: now + 3600,
	}
	subSess := model.UserSession{
		SID: "p102-sub-sess", UserID: disabledOwner.Id, UserAuthVersion: 1,
		Status: model.UserSessionStatusActive, IssuedSiteID: &subSiteID,
		CreatedAt: now - 60, LastActiveAt: now - 60, ExpiresAt: now + 3600,
	}
	require.NoError(t, db.Create(&mainSess).Error)
	require.NoError(t, db.Create(&subSess).Error)

	mode, _, err := DeleteAdtySiteWithAudit(site.Id, root.Id, "zero-data cleanup")
	require.NoError(t, err)
	assert.Equal(t, "hard_deleted", mode)

	var ownerAfter model.User
	require.NoError(t, db.First(&ownerAfter, disabledOwner.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, ownerAfter.Status, "NEW-P1-02: disabled owner must NOT be silently re-enabled on site hard-delete")
	assert.Equal(t, 0, ownerAfter.SiteId)
	assert.Greater(t, ownerAfter.AuthVersion, int64(1))

	var mainSessAfter, subSessAfter model.UserSession
	require.NoError(t, db.Where("sid = ?", mainSess.SID).First(&mainSessAfter).Error)
	require.NoError(t, db.Where("sid = ?", subSess.SID).First(&subSessAfter).Error)
	assert.Equal(t, model.UserSessionStatusRevoked, mainSessAfter.Status, "NEW-P1-02: main-site session (issued_site_id=0) must also be revoked")
	assert.Equal(t, model.UserSessionStatusRevoked, subSessAfter.Status, "subsite session must be revoked")
}

func TestModeF_P1_03_OnlineTopUpAndMarginVoucherAtomicTierAndCycleReconcile(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteCustomer{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.PaymentOrder{},
		&model.AdtyOrderPaymentEvent{},
		&model.PaymentOrphanEvent{},
		&model.AdtyEpayChannel{},
		&model.AdtyVoucher{},
		&model.AdtyNotificationPublication{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.Log{},
	)
	oldCreditOwner := model.AdtyCreditOwnerMarginTopUpTx
	oldAfterTopup := model.AdtyAfterTopUpCompleted
	model.AdtyCreditOwnerMarginTopUpTx = creditAdtyOwnerMarginTopUpTx
	model.AdtyAfterTopUpCompleted = func(ext *model.PaymentOrder) {
		if ext != nil && ext.IsOwnerMargin() && ext.OwnerMarginTierChanged {
			InvalidateAdtySiteCache()
		}
	}
	t.Cleanup(func() {
		model.AdtyCreditOwnerMarginTopUpTx = oldCreditOwner
		model.AdtyAfterTopUpCompleted = oldAfterTopup
	})

	now := time.Now().Unix()
	cf0 := decimal.RequireFromString("0.90")
	cf1 := decimal.RequireFromString("0.80")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "t0", Name: "Starter", Enabled: true, SortOrder: 1,
		DepositUSD: decimal.Zero, MinPrincipalUSD: decimal.Zero, CostFactor: &cf0,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "t1", Name: "Pro", Enabled: true, SortOrder: 2,
		DepositUSD: decimal.NewFromInt(500), MinPrincipalUSD: decimal.Zero, CostFactor: &cf1,
	}).Error)

	// === Case 1: Online margin top-up returning from 0-tier with CycleNumber=1, CycleUsedUSD=400 ===
	owner1 := model.User{Id: 93001, Username: "p103_owner1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner1).Error)
	site1 := model.AdtySite{
		Id: 9301, OwnerUserId: owner1.Id, Subdomain: "p103online",
		Status: model.AdtySiteStatusActive, TierCode: "t0", TierMode: AdtySiteTierModeAuto, TierCostFactor: &cf0,
	}
	require.NoError(t, db.Create(&site1).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site1.Id, Kind: model.AdtySiteWalletEarnings,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site1.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.Zero, RequiredBalance: decimal.Zero,
		CycleNumber: 1, CycleTierUSD: decimal.Zero, CycleUsedUSD: decimal.NewFromInt(400),
	}).Error)

	ch := model.AdtyEpayChannel{Id: 9301, Name: "p103_ch", Status: model.AdtyEpayStatusEnabled, GatewayURL: "https://pay.example.com", MerchantId: "m9301"}
	require.NoError(t, db.Create(&ch).Error)
	ord1 := model.PaymentOrder{
		UserId: owner1.Id, SiteId: site1.Id, SiteOwnerUserId: owner1.Id,
		Business: model.AdtyBusinessOwnerMarginTopup, TradeNo: "P103_ONLINE_1",
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay", ChannelId: ch.Id,
		FaceUSD: decimal.NewFromInt(500), CreditQuota: 500 * 500000,
		PayAmount: decimal.NewFromInt(3500), PayCurrency: "CNY",
		Status: common.TopUpStatusPending, ExpireAt: now + 3600, CreatedAt: now - 30,
	}
	require.NoError(t, db.Create(&ord1).Error)

	already, err := model.CompleteAdtyTopUp(ord1.TradeNo, model.AdtyPaymentFacts{
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		PaidAmount: decimal.NewFromInt(3500), PaidCurrency: "CNY",
		GatewayTradeId: "gw-p103-1", Source: model.AdtyPaymentSourceCallback,
	}, "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, already)

	var site1After model.AdtySite
	require.NoError(t, db.First(&site1After, site1.Id).Error)
	assert.Equal(t, "t1", site1After.TierCode, "NEW-P1-03 online top-up must atomically upgrade site to t1")

	var wallet1After model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site1.Id, model.AdtySiteWalletMargin).First(&wallet1After).Error)
	assert.Equal(t, int64(2), wallet1After.CycleNumber, "NEW-P1-03 online top-up returning from 0-tier must open Cycle #2")
	assert.True(t, wallet1After.CycleTierUSD.Equal(decimal.NewFromInt(500)), "cycle_tier_usd=%s", wallet1After.CycleTierUSD)
	assert.True(t, wallet1After.CycleUsedUSD.IsZero(), "NEW-P1-03 stale cycle_used_usd must reset to 0, got %s", wallet1After.CycleUsedUSD)

	var ledger1 model.AdtySiteWalletLedger
	require.NoError(t, db.Where("idempotency_key = ?", "margin_topup:"+ord1.TradeNo).First(&ledger1).Error)
	require.NotNil(t, ledger1.MarginCycleAfter)
	assert.Contains(t, *ledger1.MarginCycleAfter, `"cycle_number":2`, "ledger MarginCycleAfter must record post-upgrade Cycle #2")

	// === Case 2: site_margin voucher returning from 0-tier with CycleNumber=1, CycleUsedUSD=400 ===
	owner2 := model.User{Id: 93002, Username: "p103_owner2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner2).Error)
	site2 := model.AdtySite{
		Id: 9302, OwnerUserId: owner2.Id, Subdomain: "p103voucher",
		Status: model.AdtySiteStatusActive, TierCode: "t0", TierMode: AdtySiteTierModeAuto, TierCostFactor: &cf0,
	}
	require.NoError(t, db.Create(&site2).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site2.Id, Kind: model.AdtySiteWalletEarnings,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site2.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.Zero, RequiredBalance: decimal.Zero,
		CycleNumber: 1, CycleTierUSD: decimal.Zero, CycleUsedUSD: decimal.NewFromInt(400),
	}).Error)
	require.NoError(t, model.SaveAdtyVoucherLiabilityTx(db, &model.AdtyVoucherLiability{
		Scope: "main", FrozenUSD: decimal.NewFromInt(500), LimitUSD: decimal.NewFromInt(10000),
	}))
	rawCode := "ADTY-P103-MARGIN-VOUCHER-001"
	require.NoError(t, db.Create(&model.AdtyVoucher{
		CodeHash: model.AdtyVoucherCodeHash(rawCode), CodeTail: "001",
		Purpose: model.AdtyVoucherPurposeSiteMargin, SourceKind: model.AdtyVoucherSourcePlatform,
		TargetSiteId: site2.Id, DesignatedOwnerId: owner2.Id,
		AmountUSD: decimal.NewFromInt(500), Quota: 500 * 500000,
		Status: model.AdtyVoucherStatusPending, CreatedAt: now - 10,
	}).Error)

	redeemed, err := RedeemAdtyVoucherWithScope(owner2.Id, site2.Id, rawCode, []string{model.AdtyVoucherPurposeSiteMargin}, "127.0.0.1")
	require.NoError(t, err)
	require.NotNil(t, redeemed)

	var site2After model.AdtySite
	require.NoError(t, db.First(&site2After, site2.Id).Error)
	assert.Equal(t, "t1", site2After.TierCode, "NEW-P1-03 margin voucher must atomically upgrade site to t1")

	var wallet2After model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site2.Id, model.AdtySiteWalletMargin).First(&wallet2After).Error)
	assert.Equal(t, int64(2), wallet2After.CycleNumber, "NEW-P1-03 margin voucher returning from 0-tier must open Cycle #2")
	assert.True(t, wallet2After.CycleTierUSD.Equal(decimal.NewFromInt(500)), "cycle_tier_usd=%s", wallet2After.CycleTierUSD)
	assert.True(t, wallet2After.CycleUsedUSD.IsZero(), "NEW-P1-03 stale cycle_used_usd must reset to 0, got %s", wallet2After.CycleUsedUSD)

	// === Case 3: Initial 0-tier site with pre-existing FrozenUSD=$500 receiving $400 online top-up ===
	owner3 := model.User{Id: 93003, Username: "p103_owner3", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner3).Error)
	site3 := model.AdtySite{
		Id: 9303, OwnerUserId: owner3.Id, Subdomain: "p103frozen",
		Status: model.AdtySiteStatusActive, TierCode: "t0", TierMode: AdtySiteTierModeAuto, TierCostFactor: &cf0,
	}
	require.NoError(t, db.Create(&site3).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site3.Id, Kind: model.AdtySiteWalletEarnings,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site3.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(600), FrozenUSD: decimal.NewFromInt(500), RequiredBalance: decimal.Zero,
		CycleNumber: 0, CycleTierUSD: decimal.Zero, CycleUsedUSD: decimal.Zero,
	}).Error)
	ord3 := model.PaymentOrder{
		UserId: owner3.Id, SiteId: site3.Id, SiteOwnerUserId: owner3.Id,
		Business: model.AdtyBusinessOwnerMarginTopup, TradeNo: "P103_ONLINE_FROZEN_3",
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay", ChannelId: ch.Id,
		FaceUSD: decimal.NewFromInt(400), CreditQuota: 400 * 500000,
		PayAmount: decimal.NewFromInt(2800), PayCurrency: "CNY",
		Status: common.TopUpStatusPending, ExpireAt: now + 3600, CreatedAt: now - 30,
	}
	require.NoError(t, db.Create(&ord3).Error)
	_, err = model.CompleteAdtyTopUp(ord3.TradeNo, model.AdtyPaymentFacts{
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		PaidAmount: decimal.NewFromInt(2800), PaidCurrency: "CNY",
		GatewayTradeId: "gw-p103-3", Source: model.AdtyPaymentSourceCallback,
	}, "127.0.0.1")
	require.NoError(t, err)

	var wallet3After model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site3.Id, model.AdtySiteWalletMargin).First(&wallet3After).Error)
	assert.Equal(t, int64(1), wallet3After.CycleNumber)
	assert.True(t, wallet3After.CycleTierUSD.Equal(decimal.NewFromInt(500)))
	assert.True(t, wallet3After.CycleCarryFrozenUSD.Equal(decimal.NewFromInt(500)), "pre-existing FrozenUSD must be carried into CycleCarryFrozenUSD, got %s", wallet3After.CycleCarryFrozenUSD)
}

func TestModeF_P1_06_RecoveredTopUpResolvesChannelDeletedUnknownAndUnblocksSiteClose(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.PaymentOrder{},
		&model.AdtyOrderPaymentEvent{},
		&model.PaymentOrphanEvent{},
		&model.AdtyEpayChannel{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyVoucher{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.Log{},
	)
	now := time.Now().Unix()
	owner := model.User{Id: 96001, Username: "p106_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 96002, Username: "p106_cust", SiteId: 9601, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&cust).Error)
	site := model.AdtySite{Id: 9601, OwnerUserId: owner.Id, Subdomain: "p106close", Status: model.AdtySiteStatusClosing}
	require.NoError(t, db.Create(&site).Error)
	ch := model.AdtyEpayChannel{Id: 9601, Name: "p106_ch", Status: model.AdtyEpayStatusEnabled, GatewayURL: "https://pay.example.com", MerchantId: "m9601"}
	require.NoError(t, db.Create(&ch).Error)

	tradeNo := "P106_REC_1"
	ord := model.PaymentOrder{
		UserId: cust.Id, SiteId: site.Id, TradeNo: tradeNo,
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay", ChannelId: ch.Id,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 5000000,
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		Status: common.TopUpStatusPending, ExpireAt: now + 3600, CreatedAt: now - 60,
		Business: model.AdtyBusinessWalletTopup,
	}
	require.NoError(t, db.Create(&ord).Error)
	orphan := model.PaymentOrphanEvent{
		EventID:     "epay-channel-unavailable:" + tradeNo,
		Provider:    model.PaymentProviderAdtyEpay,
		EventType:   "channel_deleted_unknown",
		ReferenceID: tradeNo,
		Status:      model.PaymentOrphanStatusPendingReview,
		CreateTime:  now - 30,
		UpdateTime:  now - 30,
	}
	require.NoError(t, db.Create(&orphan).Error)

	// Before recovery, site close MUST be blocked by pending payment & pending orphan.
	require.Error(t, checkAdtySiteCloseBlockersTx(db, site.Id))

	// Recovery credit resolves the channel_deleted_unknown orphan in the same tx.
	already, _, _, err := completeAdtyRecoveredTopUpWithOrphans(&ord, model.AdtyPaymentFacts{
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		PaidAmount: decimal.NewFromInt(70), PaidCurrency: "CNY",
		GatewayTradeId: "gw-p106-rec", Source: model.AdtyPaymentSourceQuery,
	}, "recovered after channel restore")
	require.NoError(t, err)
	assert.False(t, already)

	var afterOrphan model.PaymentOrphanEvent
	require.NoError(t, db.First(&afterOrphan, orphan.ID).Error)
	assert.Equal(t, model.PaymentOrphanStatusCredited, afterOrphan.Status)

	require.NoError(t, checkAdtySiteCloseBlockersTx(db, site.Id), "NEW-P1-06: resolving channel_deleted_unknown must unblock site close")
}
