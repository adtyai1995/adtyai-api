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

func TestRound5P0_01_RiskHeldCommissionDefersCrossBucketOffsetUntilRelease(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteReferralAuditLog{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyAnomalyDisposition{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	require.NoError(t, db.Create(&model.User{Id: 9601, Username: "r5_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9602, Username: "r5_u1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9603, Username: "r5_u2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9600, Username: "r5_admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)

	rate10 := common.NewDecimalNumberPtr(decimal.NewFromInt(10))
	aff := &model.ReferralAffiliate{
		Id: 961, SiteId: 0, UserId: 9601, InviteCode: "R5AFF1",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate10,
		SettlementEnabled: false, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 961,
		Kind: model.AdtyAccountKindCommission, UserId: 9601, Currency: "USD",
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 961, InviterUserId: 9601, InviteeUserId: 9602}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 961, InviterUserId: 9601, InviteeUserId: 9603}).Error)
	// Existing $50 cross-bucket negative debt from invitee 9602.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:961:9602", PendingNegativeUSD: decimal.NewFromInt(50),
	}).Error)

	// Risk-frozen affiliate earns $80 commission from invitee 9603 ($800 consumption @ 10%).
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r5_op_1", Direction: "spend",
		SiteId: 0, UserId: 9603, Quota: 400_000_000, AmountUSD: decimal.NewFromInt(800), Settled: false, CreatedAt: now - 10,
	}).Error)

	_, err := settleMainReferralConsumeHourTx("2026-06-01T12", now, now)
	require.NoError(t, err)

	// 1. Debt MUST remain untouched ($50) while commission is risk_held for full $80!
	neg, err := GetAdtyMainReferralPendingNegativeUSD(961)
	require.NoError(t, err)
	assert.True(t, neg.Equal(decimal.NewFromInt(50)), "risk_held commission must not consume PendingNegativeUSD, got %s", neg)

	var comm model.ReferralCommission
	require.NoError(t, db.Where("affiliate_id = ? AND invitee_user_id = ?", 961, 9603).First(&comm).Error)
	assert.Equal(t, model.ReferralCommissionStatusRiskHeld, comm.Status)
	assert.True(t, comm.CommissionAmount.Equal(decimal.NewFromInt(80)))

	// 2. Releasing an unexpired risk_held commission moves it to pending without prematurely
	// burning the $50 debt during the freeze window (ModeF-R6-P0-01 / P2-04).
	require.NoError(t, ReleaseMainReferralRiskHeldCommissionForActor(comm.Id, 9600, common.RoleRootUser, false, "approved", "", ""))
	negAfter, err := GetAdtyMainReferralPendingNegativeUSD(961)
	require.NoError(t, err)
	assert.True(t, negAfter.Equal(decimal.NewFromInt(50)), "unexpired risk_held release must preserve $50 debt until maturity, got %s", negAfter)

	acct, err := model.FindReferralCommissionAccount(db, 961)
	require.NoError(t, err)
	require.NotNil(t, acct)
	assert.True(t, acct.PendingAmount.Equal(decimal.NewFromInt(80)), "full $80 should stay pending during freeze window, got %s", acct.PendingAmount)
	assert.True(t, acct.AvailableAmount.Equal(decimal.NewFromInt(100)), "available must stay $100 until freeze matures, got %s", acct.AvailableAmount)

	// 3. Once the affiliate settlement is restored and the original freeze window matures,
	// hourly settlement atomically nets the $50 debt and credits net $30 to available (100+30=130).
	require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", 961).Update("settlement_enabled", true).Error)
	_, _, err = RunReferralSettlementOnceBatchForSite(now+8*86400, 100, nil, nil)
	require.NoError(t, err)
	negFinal, err := GetAdtyMainReferralPendingNegativeUSD(961)
	require.NoError(t, err)
	assert.True(t, negFinal.IsZero(), "matured settlement must settle $50 debt to 0, got %s", negFinal)
	acct, err = model.FindReferralCommissionAccount(db, 961)
	require.NoError(t, err)
	require.NotNil(t, acct)
	assert.True(t, acct.PendingAmount.IsZero())
	assert.True(t, acct.AvailableAmount.Equal(decimal.NewFromInt(130)), "available must increase by net $30 (100+30=130), got %s", acct.AvailableAmount)
}

func TestRound5P1_05_EpayRefundedQueryWritesReversalOrphanAndBlocksLateCredit(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	ext := &model.PaymentOrder{
		TradeNo: "R5_EPAY_REF_1", UserId: 1, Provider: model.PaymentProviderAdtyEpay,
		Status: common.TopUpStatusPending, GatewayTradeId: "GW_REF_1",
	}
	require.NoError(t, db.Create(ext).Error)
	require.NoError(t, recordAdtyEpayRefundedOrphan(ext, &epayOrderRefundedError{GatewayTradeNo: "GW_REF_1"}))

	var ev model.PaymentOrphanEvent
	require.NoError(t, db.Where("reference_id = ?", "R5_EPAY_REF_1").First(&ev).Error)
	assert.Equal(t, "reversal:epay-query:R5_EPAY_REF_1", ev.EventID)
	assert.Equal(t, "payment_reversal", ev.EventType)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, ev.Status)
}

func TestRound5P1_07_SubQuotaBonusZeroesOutWithoutFreezingMargin(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.PaymentOrder{},
	)
	require.NoError(t, db.Create(&model.AdtySite{Id: 962, OwnerUserId: 9620, Subdomain: "r5bonus", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 962))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 962, model.AdtySiteWalletMargin).Update("balance", decimal.NewFromInt(100)).Error)

	// Sub-quota BonusUSD ($0.000001 * 500000 = 0.5 -> floor 0 quota) must NOT freeze margin!
	ext := &model.PaymentOrder{
		TradeNo: "R5_TINY_BONUS", SiteId: 962, SiteOwnerUserId: 9620,
		FaceUSD: decimal.NewFromInt(1), BonusUSD: decimal.RequireFromString("0.000001"),
	}
	require.NoError(t, ReserveAdtySiteGiftTx(db, ext, true))

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 962, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.FrozenUSD.IsZero(), "sub-quota bonus must not freeze margin wallet, got %s", margin.FrozenUSD)
}

func TestRound5P1_10_VoidedCommissionDoesNotGenerateHistoricalNegativeDebt(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled": "false",
	}))

	require.NoError(t, db.Create(&model.User{Id: 9631, Username: "r5_aff2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9632, Username: "r5_inv2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{Id: 963, SiteId: 0, UserId: 9631, InviteCode: "R5AFF2", Status: model.ReferralAffiliateStatusApproved}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 963,
		Kind: model.AdtyAccountKindCommission, UserId: 9631, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 963, InviterUserId: 9631, InviteeUserId: 9632}).Error)
	// Prior commission was VOIDED (never credited to affiliate).
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, SourceType: model.ReferralSourceConsume,
		AffiliateId: 963, AffiliateUserId: 9631, InviteeUserId: 9632,
		SourceTradeNo: "consume:2026-06-01T08:u9632:void1",
		Rate:          decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(100),
		Status: model.ReferralCommissionStatusVoid,
	}).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r5_void_ref_1", Direction: "refund",
		SiteId: 0, UserId: 9632, Quota: -500_000_000, AmountUSD: decimal.NewFromInt(-1000), Settled: false, CreatedAt: now - 10,
	}).Error)

	_, err := settleMainReferralConsumeHourTx("2026-06-01T13", now, now)
	require.NoError(t, err)
	neg, err := GetAdtyMainReferralPendingNegativeUSD(963)
	require.NoError(t, err)
	assert.True(t, neg.IsZero(), "voided commission must not fabricate historical negative debt, got %s", neg)
}

func TestRound5P1_12_And_P2_01_MarginRefundPendingBlockAndGiftHistoryPreserve(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.PaymentOrder{},
		&model.AdtyGiftFulfillment{},
	)
	require.NoError(t, db.Create(&model.AdtySite{Id: 964, OwnerUserId: 9640, Subdomain: "r5closed", Status: model.AdtySiteStatusClosed}).Error)
	// Unprojected earning event must block margin refund readiness check.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r5_unproj_1", SiteId: 964, UserId: 9641, Quota: -50000, Projected: false,
	}).Error)
	assert.ErrorIs(t, checkAdtySiteMarginRefundPendingSettlementTx(db, 964), ErrAdtySiteCloseBlocked)

	// P2-01: Deleted-user gift cancel preserves prior history JSON entries.
	u := &model.User{Id: 9642, Username: "r5_del_u", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Delete(u).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R5_GIFT_HIST", UserId: 9642, SiteId: 964, Provider: model.PaymentProviderAdtyBEpusdt,
		Status: common.TopUpStatusSuccess, GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo: "R5_GIFT_HIST", UserId: 9642, SiteId: 964,
		Status: model.AdtyGiftFulfillmentPending, BonusQuota: 500000, BonusUSD: decimal.NewFromInt(1),
		History: `[{"action":"review_approve","operator_id":1}]`,
	}).Error)

	_, err := fulfillPendingAdtyGiftFulfillment("R5_GIFT_HIST")
	require.NoError(t, err)
	var gf model.AdtyGiftFulfillment
	require.NoError(t, db.Where("trade_no = ?", "R5_GIFT_HIST").First(&gf).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentCanceled, gf.Status)
	assert.Contains(t, gf.History, "review_approve")
	assert.Contains(t, gf.History, "auto_cancel_deleted_user")
}
