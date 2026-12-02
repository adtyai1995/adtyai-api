package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_P1_01_DeletePrecheckIncludesClawedUSDOnVoidPartnerRows(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&ReferralCommission{}, &AdtySiteEarningEvent{}))

	now := time.Now().Unix()
	referrer := AdtySite{Id: 9101, OwnerUserId: 91001, Subdomain: "p101ref", Status: AdtySiteStatusClosed, ClosedAt: now - 100}
	child := AdtySite{Id: 9102, OwnerUserId: 91002, Subdomain: "p101ch", Status: AdtySiteStatusActive, ReferrerSiteId: referrer.Id, ReferrerStoppedAt: now - 100}
	require.NoError(t, db.Create(&referrer).Error)
	require.NoError(t, db.Create(&child).Error)

	// Historical partner commission row was partially clawed back ($4) before being voided:
	// status=void, commission_amount=10, credited_usd=0, offset_applied_usd=0, clawed_usd=4.
	require.NoError(t, db.Create(&ReferralCommission{
		ProgramKind:      ReferralProgramSitePartner,
		SiteId:           referrer.Id,
		ReferredSiteId:   child.Id,
		HourSlot:         "2026-09-01T01",
		SourceType:       "site_partner",
		SourceTradeNo:    "p101-void-clawed",
		Status:           ReferralCommissionStatusVoid,
		CommissionAmount: decimal.NewFromInt(10),
		CreditedUSD:      decimal.Zero,
		OffsetAppliedUSD: decimal.Zero,
		ClawedUSD:        decimal.NewFromInt(4),
	}).Error)

	// Unprojected child negative earning event before cutoff.
	require.NoError(t, db.Create(&AdtySiteEarningEvent{
		SiteId:           child.Id,
		UserId:           91099,
		OperationKey:     "p101-neg-1",
		RootOperationKey: "p101-orig-1",
		Quota:            -500000,
		Projected:        false,
		CreatedAt:        now - 200,
	}).Error)

	hasUnproj, err := HasAdtyEligibleUnprojectedChildNegativesTx(db, []int{referrer.Id})
	require.NoError(t, err)
	assert.True(t, hasUnproj, "NEW-P1-01: void partner row with clawed_usd > 0 must count toward positive historical cap")
}

func TestModeF_P1_06_ChannelDeletedUnknownOrphanResolvedOnCredit(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&AdtyEpayChannel{}))

	now := time.Now().Unix()
	user := User{Id: 91601, Username: "p106_u1", Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&user).Error)
	ch := AdtyEpayChannel{Id: 9161, Name: "p106_ch", Status: AdtyEpayStatusEnabled, GatewayURL: "https://pay.example.com", MerchantId: "m106"}
	require.NoError(t, db.Create(&ch).Error)

	tradeNo := "P106_CALLBACK_ORPHAN_1"
	ord := PaymentOrder{
		UserId:        user.Id,
		TradeNo:       tradeNo,
		Provider:      PaymentProviderAdtyEpay,
		Method:        "alipay",
		ChannelId:     ch.Id,
		FaceUSD:       decimal.NewFromInt(10),
		CreditQuota:   5000000,
		PayAmount:     decimal.NewFromInt(70),
		PayCurrency:   "CNY",
		Status:        common.TopUpStatusPending,
		ExpireAt:      now + 3600,
		CreatedAt:     now - 60,
		Business:      AdtyBusinessWalletTopup,
	}
	require.NoError(t, db.Create(&ord).Error)

	// Queue a channel_deleted_unknown pending-review orphan for this trade_no.
	orphan := PaymentOrphanEvent{
		EventID:     "epay-channel-unavailable:" + tradeNo,
		Provider:    PaymentProviderAdtyEpay,
		EventType:   "channel_deleted_unknown",
		ReferenceID: tradeNo,
		Status:      PaymentOrphanStatusPendingReview,
		CreateTime:  now - 30,
		UpdateTime:  now - 30,
	}
	require.NoError(t, db.Create(&orphan).Error)

	// 1. LockOrderPaymentOrphansForCreditTx MUST include channel_deleted_unknown.
	var locked []PaymentOrphanEvent
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		locked, _, err = LockOrderPaymentOrphansForCreditTx(tx, tradeNo, PaymentProviderAdtyEpay, nil)
		return err
	}))
	require.Len(t, locked, 1)
	assert.Equal(t, orphan.ID, locked[0].ID)

	// 2. Verified callback CompleteAdtyTopUp MUST resolve the channel_deleted_unknown orphan atomically.
	already, err := CompleteAdtyTopUp(tradeNo, AdtyPaymentFacts{
		Provider:       PaymentProviderAdtyEpay,
		Method:         "alipay",
		PaidAmount:     decimal.NewFromInt(70),
		PaidCurrency:   "CNY",
		GatewayTradeId: "gw-p106-1",
		Source:         AdtyPaymentSourceCallback,
	}, "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, already)

	var afterOrphan PaymentOrphanEvent
	require.NoError(t, db.First(&afterOrphan, orphan.ID).Error)
	assert.Equal(t, PaymentOrphanStatusCredited, afterOrphan.Status, "NEW-P1-06: channel_deleted_unknown orphan must transition to credited")
}
