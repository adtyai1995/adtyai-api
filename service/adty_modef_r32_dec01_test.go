package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeFR32_DEC01_ClosedSubsiteLateTopUpCancelsUnreservedGiftAndCreditsPrincipalToMainSite(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteCustomer{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyManualRefund{},
	))

	root := model.User{Username: "r32_dec01_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "r32_dec01_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "r32_dec01_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&customer).Error)

	closedSite := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r32-closed-gift",
		Status:      model.AdtySiteStatusClosed,
	}
	require.NoError(t, db.Create(&closedSite).Error)
	// Even if the closed subsite still has unwithdrawn pre-close settled earnings in
	// site_earnings, Option 1A must never debit the closed site or create a pending row.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId:  closedSite.Id,
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(200),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId:  closedSite.Id,
		Kind:    model.AdtySiteWalletMargin,
		Balance: decimal.Zero,
	}).Error)

	const oneUSD = int64(500_000)
	now := common.GetTimestamp()

	t.Run("expired_order_verified_ontime_payment_after_site_closed", func(t *testing.T) {
		order := model.PaymentOrder{
			TradeNo:         "R32_CLOSED_ONTIME_1",
			UserId:          customer.Id,
			SiteId:          closedSite.Id,
			SiteOwnerUserId: owner.Id,
			Provider:        model.PaymentProviderAdtyBEpusdt,
			Business:        model.AdtyBusinessWalletTopup,
			Status:          common.TopUpStatusExpired,
			FaceUSD:         decimal.NewFromInt(100),
			BonusUSD:        decimal.NewFromInt(10),
			CreditQuota:     110 * oneUSD,
			PayAmount:       decimal.NewFromInt(100),
			PayCurrency:     "USDT",
			CreatedAt:       now - 3600,
			ExpireAt:        now - 1800,
		}
		require.NoError(t, db.Create(&order).Error)

		var credited int
		err := db.Transaction(func(tx *gorm.DB) error {
			var txErr error
			_, credited, _, txErr = model.CompleteAdtyTopUpTx(tx, order.TradeNo, model.AdtyPaymentFacts{
				Provider:         model.PaymentProviderAdtyBEpusdt,
				Source:           model.AdtyPaymentSourceManual,
				OperatorId:       root.Id,
				PaidAmount:       decimal.NewFromInt(100),
				PaidCurrency:     "USDT",
				TxHash:           "0xr32closedontime1",
				PaidAt:           order.ExpireAt - 120,
				PaidTimeVerified: true,
			})
			return txErr
		})
		require.NoError(t, err)
		assert.Equal(t, int(100*oneUSD), credited, "only 100%% paid principal must be credited")

		var reloadedOrder model.PaymentOrder
		require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&reloadedOrder).Error)
		assert.Equal(t, common.TopUpStatusSuccess, reloadedOrder.Status)
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, reloadedOrder.GiftFulfillmentStatus)

		var gf model.AdtyGiftFulfillment
		require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&gf).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, gf.Status)
		assert.Contains(t, gf.Reason, "closed")

		var batches []model.AdtyFundBatch
		require.NoError(t, db.Where("source = ?", order.TradeNo).Find(&batches).Error)
		require.Len(t, batches, 1)
		assert.Equal(t, model.AdtyFundBatchKindPrincipal, batches[0].Kind)
		assert.Equal(t, 100*oneUSD, batches[0].Remaining)
		if assert.NotNil(t, batches[0].SiteId) {
			assert.Equal(t, 0, *batches[0].SiteId, "principal batch must be credited to main site (site_id=0)")
		}

		var earningWallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", closedSite.Id, model.AdtySiteWalletEarnings).First(&earningWallet).Error)
		assert.True(t, earningWallet.Balance.Equal(decimal.NewFromInt(200)), "closed site earnings wallet must remain untouched")
		assert.True(t, earningWallet.FrozenUSD.IsZero(), "closed site earnings frozen_usd must remain zero")

		var bonusEarningCount int64
		require.NoError(t, db.Model(&model.AdtySiteEarningDaily{}).
			Where("site_id = ? AND kind = ?", closedSite.Id, model.AdtySiteEarningBonus).
			Count(&bonusEarningCount).Error)
		assert.Zero(t, bonusEarningCount, "canceled closed-site gift must not book negative bonus earning")

		var auditCount int64
		require.NoError(t, db.Model(&model.AuditIntent{}).
			Where("payload LIKE ? AND payload LIKE ?", "%adty.gift.fulfillment.cancel%", "%"+order.TradeNo+"%").
			Count(&auditCount).Error)
		assert.Equal(t, int64(1), auditCount, "must record official closed-site gift cancel audit intent")
	})

	t.Run("canceled_order_manual_completion_without_verified_timestamp_after_site_closed", func(t *testing.T) {
		order := model.PaymentOrder{
			TradeNo:         "R32_CLOSED_UNVERIFIED_2",
			UserId:          customer.Id,
			SiteId:          closedSite.Id,
			SiteOwnerUserId: owner.Id,
			Provider:        model.PaymentProviderAdtyBEpusdt,
			Business:        model.AdtyBusinessWalletTopup,
			Status:          model.TopUpStatusCanceled,
			FaceUSD:         decimal.NewFromInt(50),
			BonusUSD:        decimal.NewFromInt(5),
			CreditQuota:     55 * oneUSD,
			PayAmount:       decimal.NewFromInt(50),
			PayCurrency:     "USDT",
			CreatedAt:       now - 3600,
			ExpireAt:        now - 900,
		}
		require.NoError(t, db.Create(&order).Error)

		var credited int
		err := db.Transaction(func(tx *gorm.DB) error {
			var txErr error
			_, credited, _, txErr = model.CompleteAdtyTopUpTx(tx, order.TradeNo, model.AdtyPaymentFacts{
				Provider:         model.PaymentProviderAdtyBEpusdt,
				Source:           model.AdtyPaymentSourceManual,
				OperatorId:       root.Id,
				PaidAmount:       decimal.NewFromInt(50),
				PaidCurrency:     "USDT",
				PaidTimeVerified: false,
			})
			return txErr
		})
		require.NoError(t, err)
		assert.Equal(t, int(50*oneUSD), credited)

		var gf model.AdtyGiftFulfillment
		require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&gf).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, gf.Status, "must directly cancel instead of entering pending_review")
	})
}

func TestModeFR32_DEC01_RootCanRejectClosedSiteLegacyPendingGiftAndBackgroundNeverDebitsClosedSite(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyCommissionOffset{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyManualRefund{},
	))

	root := model.User{Username: "r32_dec01_rev_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "r32_dec01_rev_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	customer := model.User{Username: "r32_dec01_rev_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&customer).Error)

	closedSite := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r32-closed-legacy",
		Status:      model.AdtySiteStatusClosed,
	}
	activeSite := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r32-active-legacy",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&closedSite).Error)
	require.NoError(t, db.Create(&activeSite).Error)

	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId:  closedSite.Id,
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId:  closedSite.Id,
		Kind:    model.AdtySiteWalletMargin,
		Balance: decimal.Zero,
	}).Error)

	const oneUSD = int64(500_000)

	// 1. Legacy status=pending row on an already-closed site:
	legacyOrder := model.PaymentOrder{
		TradeNo:               "R32_LEGACY_PENDING_CLOSED",
		UserId:                customer.Id,
		SiteId:                closedSite.Id,
		SiteOwnerUserId:       owner.Id,
		Provider:              model.PaymentProviderAdtyBEpusdt,
		Business:              model.AdtyBusinessWalletTopup,
		Status:                common.TopUpStatusSuccess,
		FaceUSD:               decimal.NewFromInt(100),
		BonusUSD:              decimal.NewFromInt(10),
		CreditQuota:           110 * oneUSD,
		PaidAmount:            decimal.NewFromInt(100),
		PaidCurrency:          "USDT",
		GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending,
	}
	require.NoError(t, db.Create(&legacyOrder).Error)
	legacyGift := model.AdtyGiftFulfillment{
		TradeNo:    legacyOrder.TradeNo,
		UserId:     customer.Id,
		SiteId:     closedSite.Id,
		BonusUSD:   decimal.NewFromInt(10),
		BonusQuota: 10 * oneUSD,
		Status:     model.AdtyGiftFulfillmentPending,
		Reason:     "legacy unfunded pending before fix",
	}
	require.NoError(t, db.Create(&legacyGift).Error)

	// Background ResumePendingAdtyGiftFulfillments must NOT debit the closed site's wallet!
	resumed, err := ResumePendingAdtyGiftFulfillments(closedSite.Id)
	require.NoError(t, err)
	assert.Zero(t, resumed)
	var earningWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", closedSite.Id, model.AdtySiteWalletEarnings).First(&earningWallet).Error)
	assert.True(t, earningWallet.Balance.Equal(decimal.NewFromInt(100)), "background resume must never debit closed site earnings")

	// Approving a closed-site pending row is still forbidden.
	_, _, _, err = ReviewAdtyGiftFulfillmentWithAudit(legacyGift.Id, "approve", "should fail", root.Id)
	require.Error(t, err)

	// Active-site pending row cannot be rejected via ReviewAdtyGiftFulfillmentWithAudit (still pending_review only).
	activeGift := model.AdtyGiftFulfillment{
		TradeNo:    "R32_ACTIVE_PENDING",
		UserId:     customer.Id,
		SiteId:     activeSite.Id,
		BonusUSD:   decimal.NewFromInt(5),
		BonusQuota: 5 * oneUSD,
		Status:     model.AdtyGiftFulfillmentPending,
	}
	require.NoError(t, db.Create(&activeGift).Error)
	_, _, _, err = ReviewAdtyGiftFulfillmentWithAudit(activeGift.Id, "reject", "not closed", root.Id)
	require.Error(t, err)

	// Legacy pending_review row on a closed site without active reserve cannot be approved into a pending deadlock.
	closedPendingReviewOrder := model.PaymentOrder{
		TradeNo:               "R32_CLOSED_PENDING_REVIEW",
		UserId:                customer.Id,
		SiteId:                closedSite.Id,
		SiteOwnerUserId:       owner.Id,
		Provider:              model.PaymentProviderAdtyBEpusdt,
		Business:              model.AdtyBusinessWalletTopup,
		Status:                common.TopUpStatusSuccess,
		FaceUSD:               decimal.NewFromInt(40),
		BonusUSD:              decimal.NewFromInt(4),
		CreditQuota:           44 * oneUSD,
		PaidAmount:            decimal.NewFromInt(40),
		PaidCurrency:          "USDT",
		GiftFulfillmentStatus: model.AdtyGiftFulfillmentPendingReview,
	}
	require.NoError(t, db.Create(&closedPendingReviewOrder).Error)
	closedPendingReviewGift := model.AdtyGiftFulfillment{
		TradeNo:    closedPendingReviewOrder.TradeNo,
		UserId:     customer.Id,
		SiteId:     closedSite.Id,
		BonusUSD:   decimal.NewFromInt(4),
		BonusQuota: 4 * oneUSD,
		Status:     model.AdtyGiftFulfillmentPendingReview,
	}
	require.NoError(t, db.Create(&closedPendingReviewGift).Error)
	_, _, _, err = ReviewAdtyGiftFulfillmentWithAudit(closedPendingReviewGift.Id, "approve", "cannot fund closed site", root.Id)
	require.Error(t, err, "approving unfunded closed-site pending_review must be blocked so it cannot deadlock in pending")

	// Root rejecting the closed-site legacy pending row with audit reason succeeds and terminates it!
	reviewed, fulfilled, eventID, err := ReviewAdtyGiftFulfillmentWithAudit(legacyGift.Id, "reject", "closed subsite residual pending cleanup", root.Id)
	require.NoError(t, err)
	assert.False(t, fulfilled)
	assert.NotEmpty(t, eventID)
	require.NotNil(t, reviewed)
	assert.Equal(t, model.AdtyGiftFulfillmentCanceled, reviewed.Status)

	var reloadedLegacyOrder model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", legacyOrder.TradeNo).First(&reloadedLegacyOrder).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentCanceled, reloadedLegacyOrder.GiftFulfillmentStatus)
}
