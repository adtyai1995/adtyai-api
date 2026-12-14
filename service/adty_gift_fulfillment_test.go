package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupGiftFulfillmentFixTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	tables := []any{
		&model.Option{},
		&model.User{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyEpayChannel{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyManualRefund{},
		&model.AdtyBalanceLedger{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteTier{},
	}
	require.NoError(t, db.AutoMigrate(tables...))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldOptionMap := common.OptionMap
	oldBepURL := setting.GetBEpusdtSetting().BaseURL

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{setting.BEpusdtOptionKeyBaseURL: oldBepURL})
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		_ = sqlDB.Close()
	})
	return db
}

func TestPendingGiftWaitsForExternalReversalReview(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyManualRefund{}))
	user := model.User{Username: "gift_reversal_customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	root := model.User{Username: "gift_reversal_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	for _, path := range []string{"retry", "approve"} {
		t.Run(path, func(t *testing.T) {
			require.NoError(t, db.First(&user, user.Id).Error)
			initialQuota := user.Quota
			order := model.PaymentOrder{
				TradeNo: "gift-reversal-" + path, UserId: user.Id, Provider: model.PaymentProviderAdtyBEpusdt,
				Business: model.AdtyBusinessWalletTopup, Status: common.TopUpStatusSuccess,
				FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10), CreditQuota: 55_000_000,
				PaidAmount: decimal.NewFromInt(100), PaidCurrency: "USDT", GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending,
			}
			require.NoError(t, db.Create(&order).Error)
			gift := model.AdtyGiftFulfillment{
				TradeNo: order.TradeNo, UserId: user.Id, BonusUSD: decimal.NewFromInt(10), BonusQuota: 5_000_000,
				Status: model.AdtyGiftFulfillmentPending,
			}
			if path == "approve" {
				gift.Status = model.AdtyGiftFulfillmentPendingReview
			}
			require.NoError(t, db.Create(&gift).Error)
			orphan := model.PaymentOrphanEvent{
				EventID: "review-" + path, Provider: model.PaymentProviderAdtyBEpusdt,
				ReferenceID: order.TradeNo, EventType: "payment_query", Status: model.PaymentOrphanStatusPendingReview,
			}
			require.NoError(t, db.Create(&orphan).Error)
			_, err := model.ResolvePaymentOrphanReviewForActor(orphan.ID, root.Id, common.RoleRootUser, false, model.PaymentOrphanReviewRequest{
				Status: model.PaymentOrphanStatusPendingReview, TradeNo: order.TradeNo, ExternalAmount: "40", ExternalCurrency: "USDT",
				Proof: "provider-review-reference", Note: "external reversal awaiting reconciliation",
			})
			require.NoError(t, err)
			var fulfilled bool
			if path == "approve" {
				_, fulfilled, _, err = ReviewAdtyGiftFulfillmentWithAudit(gift.Id, "approve", "verified payment", root.Id)
				assert.Error(t, err, "manual approval cannot release a disputed gift")
			} else {
				fulfilled, err = fulfillPendingAdtyGiftFulfillment(order.TradeNo)
				require.NoError(t, err)
			}
			assert.False(t, fulfilled)
			var stored model.AdtyGiftFulfillment
			require.NoError(t, db.First(&stored, gift.Id).Error)
			assert.Equal(t, gift.Status, stored.Status)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, initialQuota, user.Quota)
			var bonusBatches int64
			require.NoError(t, db.Model(&model.AdtyFundBatch{}).Where("source = ? AND kind = ?", order.TradeNo, model.AdtyFundBatchKindBonus).Count(&bonusBatches).Error)
			assert.Zero(t, bonusBatches)
			_, err = model.ResolvePaymentOrphanReviewForActor(orphan.ID, root.Id, common.RoleRootUser, false, model.PaymentOrphanReviewRequest{
				Status: model.PaymentOrphanStatusDismissed, TradeNo: order.TradeNo, DismissalReason: "reversal_canceled",
				Proof: "provider-clearance-reference", Note: "provider confirmed the reversal was canceled",
			})
			require.NoError(t, err)
			if path == "approve" {
				_, fulfilled, _, err = ReviewAdtyGiftFulfillmentWithAudit(gift.Id, "approve", "verified payment", root.Id)
			} else {
				fulfilled, err = fulfillPendingAdtyGiftFulfillment(order.TradeNo)
			}
			require.NoError(t, err)
			assert.True(t, fulfilled)
			again, err := fulfillPendingAdtyGiftFulfillment(order.TradeNo)
			require.NoError(t, err)
			assert.False(t, again)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, initialQuota+5_000_000, user.Quota)
		})
	}
}

func TestScheduledGiftRetryReachesSecondPage(t *testing.T) {
	db := setupGiftFulfillmentFixTestDB(t)
	// Pending rows without a matching order cannot progress.
	for i := 0; i < adtyGiftFulfillmentResumeLimit; i++ {
		require.NoError(t, db.Create(&model.AdtyGiftFulfillment{TradeNo: fmt.Sprintf("blocked-%d", i), Status: model.AdtyGiftFulfillmentPending}).Error)
	}
	// The last row belongs to a deleted customer and can be closed independently.
	last := model.AdtyGiftFulfillment{TradeNo: "resolvable", UserId: 41, Status: model.AdtyGiftFulfillmentPending}
	require.NoError(t, db.Create(&last).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: last.TradeNo, UserId: last.UserId}).Error)
	require.NoError(t, retryScheduledGiftFulfillments(context.Background(), 0))
	require.NoError(t, db.First(&last, last.Id).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentCanceled, last.Status)
}

func TestConfirmTopUpUnpaidBeforeExpire_BEpusdtAndEpayFixes(t *testing.T) {
	db := setupGiftFulfillmentFixTestDB(t)
	expireAt := int64(1_700_000_000)

	t.Run("ordinary payment dispute holds reserve until reviewed", func(t *testing.T) {
		require.NoError(t, model.ApplyOptionValues(map[string]string{setting.BEpusdtOptionKeyBaseURL: "https://bep.example.com"}))
		order := &model.PaymentOrder{TradeNo: "gift-dispute", Provider: model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "gift-id", PayAddress: "address", CheckoutGateway: "https://bep.example.com",
			GiftReserveEarning: decimal.NewFromInt(2), ExpireAt: expireAt}
		dispute := model.PaymentOrphanEvent{ReferenceID: order.TradeNo, Provider: order.Provider,
			EventID: "callback-dispute", EventType: "payment_callback", Status: model.PaymentOrphanStatusPendingReview}
		require.NoError(t, db.Create(&dispute).Error)
		canRelease, err := confirmTopUpUnpaidBeforeExpireTx(db, order, expireAt+120)
		require.NoError(t, err)
		assert.False(t, canRelease)
	})

	t.Run("BEpusdt host mismatch or cleared BaseURL queues unconfirmable orphan until Root resolves", func(t *testing.T) {
		ext := &model.PaymentOrder{
			TradeNo:        "BEP_HOST_CHG",
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW-1",
			PayAddress:     "TAddr123",
			PayURL:         "https://old-bep.example.com/pay/GW-1",
			ExpireAt:       expireAt,
		}
		require.NoError(t, model.ApplyOptionValues(map[string]string{
			setting.BEpusdtOptionKeyBaseURL: "https://new-bep.example.com",
		}))
		allow, err := confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "switched BEpusdt BaseURL with created remote payment must queue manual review orphan")
		var orphan model.PaymentOrphanEvent
		require.NoError(t, db.Where("event_id = ?", "unconfirmable-expire:BEP_HOST_CHG").First(&orphan).Error)
		assert.Equal(t, "channel_deleted_unknown", orphan.EventType)
		assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)

		// Once Root marks the orphan never_credited, expiry may proceed even when BaseURL is cleared.
		require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("id = ?", orphan.ID).Update("status", model.PaymentOrphanStatusNeverCredited).Error)
		require.NoError(t, model.ApplyOptionValues(map[string]string{
			setting.BEpusdtOptionKeyBaseURL: "",
		}))
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+120)
		require.NoError(t, err)
		assert.True(t, allow, "resolved manual-review orphan should allow expiry")
	})

	t.Run("BEpusdt matching host blocks expiry on query or callback confirming even past 24h cap", func(t *testing.T) {
		require.NoError(t, model.ApplyOptionValues(map[string]string{
			setting.BEpusdtOptionKeyBaseURL: "https://bep.example.com",
		}))
		ext := &model.PaymentOrder{
			TradeNo:        "BEP_CONFIRMING",
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW-2",
			PayAddress:     "TAddr456",
			PayURL:         "https://bep.example.com/pay/GW-2",
			ExpireAt:       expireAt,
			PaymentEvents: []model.AdtyOrderPaymentEvent{{
				Id:        1,
				TradeNo:   "BEP_CONFIRMING",
				Provider:  model.PaymentProviderAdtyBEpusdt,
				Source:    model.AdtyPaymentSourceQuery,
				Outcome:   "confirming",
				CreatedAt: expireAt + 10,
			}},
		}

		allow, err := confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "confirming outcome must block expiry")

		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+25*3600)
		require.NoError(t, err)
		assert.False(t, allow, "confirming outcome must remain blocked even past 24h cap")

		// R3-P1-14: Callback status=5 confirming must also block expiry.
		extCb := &model.PaymentOrder{
			TradeNo:        "BEP_CB_CONFIRMING",
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW-2B",
			PayAddress:     "TAddr456B",
			PayURL:         "https://bep.example.com/pay/GW-2B",
			ExpireAt:       expireAt,
			PaymentEvents: []model.AdtyOrderPaymentEvent{{
				Id:        2,
				TradeNo:   "BEP_CB_CONFIRMING",
				Provider:  model.PaymentProviderAdtyBEpusdt,
				Source:    model.AdtyPaymentSourceCallback,
				Outcome:   "confirming",
				CreatedAt: expireAt + 10,
			}},
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extCb, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "callback confirming outcome must block expiry")
	})

	t.Run("BEpusdt matching host allows expiry on post-expiry unpaid and queues orphan after 24h failed queries", func(t *testing.T) {
		require.NoError(t, model.ApplyOptionValues(map[string]string{
			setting.BEpusdtOptionKeyBaseURL: "https://bep.example.com",
		}))
		ext := &model.PaymentOrder{
			TradeNo:        "BEP_FAILED_CAP",
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW-3",
			PayAddress:     "TAddr789",
			PayURL:         "https://bep.example.com/pay/GW-3",
			ExpireAt:       expireAt,
			PaymentEvents: []model.AdtyOrderPaymentEvent{{
				Id:        1,
				TradeNo:   "BEP_FAILED_CAP",
				Provider:  model.PaymentProviderAdtyBEpusdt,
				Source:    model.AdtyPaymentSourceQuery,
				Outcome:   "failed",
				CreatedAt: expireAt + 10,
			}},
		}

		allow, err := confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "failed query within 24h should still block expiry")

		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+24*3600)
		require.NoError(t, err)
		assert.False(t, allow, "persistently failing BEpusdt queries past 24h cap must queue manual review orphan")
		var capOrphan model.PaymentOrphanEvent
		require.NoError(t, db.Where("event_id = ?", "unconfirmable-expire:BEP_FAILED_CAP").First(&capOrphan).Error)
		assert.Equal(t, model.PaymentOrphanStatusPendingReview, capOrphan.Status)
		require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("id = ?", capOrphan.ID).Update("status", model.PaymentOrphanStatusDismissed).Error)
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, ext, expireAt+24*3600)
		require.NoError(t, err)
		assert.True(t, allow, "dismissed manual-review orphan allows expiry")

		extUnpaid := &model.PaymentOrder{
			TradeNo:        "BEP_UNPAID_OK",
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW-4",
			PayAddress:     "TAddr999",
			PayURL:         "https://bep.example.com/pay/GW-4",
			ExpireAt:       expireAt,
			PaymentEvents: []model.AdtyOrderPaymentEvent{{
				Id:        1,
				TradeNo:   "BEP_UNPAID_OK",
				Provider:  model.PaymentProviderAdtyBEpusdt,
				Source:    model.AdtyPaymentSourceQuery,
				Outcome:   "unpaid",
				CreatedAt: expireAt + 5,
			}},
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extUnpaid, expireAt+120)
		require.NoError(t, err)
		assert.True(t, allow)
	})

	t.Run("Epay disabled, maintenance, revoked, and 24h unconfirmable orphan enforcement", func(t *testing.T) {
		chDisabled := &model.AdtyEpayChannel{
			Name: "disabled", GatewayURL: "https://epay.example.com", MerchantId: "1001",
			MerchantKey: "secret", SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusDisabled,
		}
		chMaint := &model.AdtyEpayChannel{
			Name: "maint", GatewayURL: "https://epay.example.com", MerchantId: "1002",
			MerchantKey: "secret", SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusMaintenance,
		}
		chRevoked := &model.AdtyEpayChannel{
			Name: "revoked", GatewayURL: "https://epay.example.com", MerchantId: "1004",
			MerchantKey: "", SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusRevoked,
		}
		chEnabled := &model.AdtyEpayChannel{
			Name: "enabled", GatewayURL: "https://epay.example.com", MerchantId: "1003",
			MerchantKey: "secret", SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusEnabled,
		}
		require.NoError(t, db.Create(chDisabled).Error)
		require.NoError(t, db.Create(chMaint).Error)
		require.NoError(t, db.Create(chRevoked).Error)
		require.NoError(t, db.Create(chEnabled).Error)

		// Disabled channel with valid credentials STILL requires remote unpaid confirmation
		// (both zero-gift and gift-reserved orders) and queues an orphan past the 24h cap.
		extDisabled := &model.PaymentOrder{
			TradeNo: "EPY_DISABLED", Provider: model.PaymentProviderAdtyEpay, ChannelId: chDisabled.Id,
			GiftReserveEarning: decimal.NewFromInt(5), ExpireAt: expireAt,
		}
		allow, err := confirmTopUpUnpaidBeforeExpireTx(db, extDisabled, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "disabled epay channel with valid creds must require remote unpaid confirmation")

		extDisabledZero := &model.PaymentOrder{
			TradeNo: "EPY_DISABLED_ZERO", Provider: model.PaymentProviderAdtyEpay, ChannelId: chDisabled.Id,
			ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extDisabledZero, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "disabled epay channel zero-gift order must still require remote unpaid confirm")

		// Revoked channel cannot be verified remotely: MUST queue channel_deleted_unknown
		// orphan and hold until Root resolves it (never silently expire).
		extRevokedZero := &model.PaymentOrder{
			TradeNo: "EPY_REVOKED_ZERO", Provider: model.PaymentProviderAdtyEpay, ChannelId: chRevoked.Id,
			ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extRevokedZero, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "revoked epay channel order must queue manual_review orphan instead of silently expiring")
		var revokedOrphan model.PaymentOrphanEvent
		require.NoError(t, db.Where("event_id = ?", "unconfirmable-expire:EPY_REVOKED_ZERO").First(&revokedOrphan).Error)
		assert.Equal(t, "channel_deleted_unknown", revokedOrphan.EventType)
		assert.Equal(t, model.PaymentOrphanStatusPendingReview, revokedOrphan.Status)
		require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("id = ?", revokedOrphan.ID).Update("status", model.PaymentOrphanStatusNeverCredited).Error)
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extRevokedZero, expireAt+120)
		require.NoError(t, err)
		assert.True(t, allow, "once Root marks unconfirmable orphan never_credited, expiry may proceed")

		// Maintenance channel with valid credentials STILL requires remote unpaid confirm.
		extMaintZero := &model.PaymentOrder{
			TradeNo: "EPY_MAINT_ZERO", Provider: model.PaymentProviderAdtyEpay, ChannelId: chMaint.Id,
			ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extMaintZero, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "maintenance epay channel with valid creds must require remote unpaid confirm")

		extMaintGift := &model.PaymentOrder{
			TradeNo: "EPY_MAINT_GIFT", Provider: model.PaymentProviderAdtyEpay, ChannelId: chMaint.Id,
			GiftReserveEarning: decimal.NewFromInt(2), ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extMaintGift, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "maintenance epay channel with site gift reserve should still confirm within 24h")

		// Enabled channel zero-gift: MUST NOT silently expire at 30m or 24h without confirmed unpaid;
		// past 24h cap it queues channel_deleted_unknown for manual review.
		extEnabledZero := &model.PaymentOrder{
			TradeNo: "EPY_EN_ZERO", Provider: model.PaymentProviderAdtyEpay, ChannelId: chEnabled.Id,
			ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledZero, expireAt+120)
		require.NoError(t, err)
		assert.False(t, allow, "enabled epay zero-gift within 30m still requires remote unpaid confirm")

		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledZero, expireAt+30*60)
		require.NoError(t, err)
		assert.False(t, allow, "enabled epay zero-gift at 30m must not silently expire without remote unpaid confirm")

		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledZero, expireAt+24*3600)
		require.NoError(t, err)
		assert.False(t, allow, "enabled epay zero-gift past 24h cap must queue manual review orphan")
		var zeroCapOrphan model.PaymentOrphanEvent
		require.NoError(t, db.Where("event_id = ?", "unconfirmable-expire:EPY_EN_ZERO").First(&zeroCapOrphan).Error)
		assert.Equal(t, model.PaymentOrphanStatusPendingReview, zeroCapOrphan.Status)

		// Enabled channel with site gift reserve: blocked at 30m AND past 24h cap
		// until confirmed unpaid remotely or resolved via manual review orphan.
		extEnabledGift := &model.PaymentOrder{
			TradeNo: "EPY_EN_GIFT", Provider: model.PaymentProviderAdtyEpay, ChannelId: chEnabled.Id,
			GiftReserveMargin: decimal.NewFromInt(3), ExpireAt: expireAt,
		}
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledGift, expireAt+30*60)
		require.NoError(t, err)
		assert.False(t, allow, "enabled epay with site gift reserve must stay protected at 30m")

		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledGift, expireAt+24*3600)
		require.NoError(t, err)
		assert.False(t, allow, "enabled epay with site gift reserve must queue manual review past 24h cap instead of silently releasing")
		var capOrphan model.PaymentOrphanEvent
		require.NoError(t, db.Where("event_id = ?", "unconfirmable-expire:EPY_EN_GIFT").First(&capOrphan).Error)
		assert.Equal(t, model.PaymentOrphanStatusPendingReview, capOrphan.Status)
		require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("id = ?", capOrphan.ID).Update("status", model.PaymentOrphanStatusDismissed).Error)
		allow, err = confirmTopUpUnpaidBeforeExpireTx(db, extEnabledGift, expireAt+24*3600)
		require.NoError(t, err)
		assert.True(t, allow, "dismissing manual review orphan allows expiry and reserve release")
	})
}

func TestSiteGiftSpendReverseAndAdjustmentReversalFixes(t *testing.T) {
	db := setupGiftFulfillmentFixTestDB(t)
	now := time.Now().Unix()

	owner := model.User{Id: 10, Username: "owner10", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	customer := model.User{Id: 20, Username: "cust20", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 1}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&customer).Error)
	site := model.AdtySite{Id: 1, OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "sub1"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, EnsureAdtySiteWallets(site.Id))

	// Fund site earnings wallet with $50.
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(50), AdtySiteWalletChange{
		Type: "seed", RefType: "test", RefID: "seed-1", IdempotencyKey: "seed:earn:1",
	})
	require.NoError(t, err)

	// P2-7: Deferred gift shrunk on partial refund from $10 (5M quota) to $5 (2.5M quota), then fulfilled.
	tradeNo := "SHRUNK_GIFT_ORDER"
	siteIDPtr := site.Id
	ext := model.PaymentOrder{
		TradeNo:               tradeNo,
		UserId:                customer.Id,
		SiteId:                site.Id,
		SiteOwnerUserId:       owner.Id,
		FaceUSD:               decimal.NewFromInt(100),
		BonusUSD:              decimal.NewFromInt(10),
		CreditQuota:           55_000_000,
		GiftFulfillmentStatus: model.AdtyGiftFulfillmentFulfilled,
		CreatedAt:             now,
	}
	require.NoError(t, db.Create(&ext).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo:    tradeNo,
		SiteId:     site.Id,
		UserId:     customer.Id,
		Status:     model.AdtyGiftFulfillmentFulfilled,
		BonusUSD:   decimal.NewFromInt(5),
		BonusQuota: 2_500_000,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId:       customer.Id,
		SiteId:       &siteIDPtr,
		Kind:         model.AdtyFundBatchKindBonus,
		GiftCategory: model.AdtyGiftCategoryPermanent,
		Source:       tradeNo,
		Original:     2_500_000,
		Remaining:    1_250_000, // 1.25M (50% of shrunk 2.5M) already spent
		Status:       model.AdtyFundBatchStatusActive,
	}).Error)
	// Hold $5 on earnings wallet matching the shrunk fulfilled guarantee.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_reserve", RefType: "topup", RefID: tradeNo, IdempotencyKey: "gift:" + tradeNo + ":earn",
			HoldDelta: decimal.NewFromInt(5),
		})
		return err
	}))

	// Spend 1.25M (50% of shrunk 2.5M basis) -> must spend $2.50, not $1.25.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return applySiteGiftSpendForSourceTx(tx, customer.Id, tradeNo, 1_250_000)
	}))
	var earnWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnWallet).Error)
	assert.True(t, earnWallet.Balance.Equal(decimal.RequireFromString("47.5")), "expected 47.5 after $2.50 gift_spend, got %s", earnWallet.Balance)
	assert.True(t, earnWallet.FrozenUSD.Equal(decimal.RequireFromString("2.5")), "expected 2.5 frozen after $2.50 gift_spend, got %s", earnWallet.FrozenUSD)

	// Reverse 625k (25% of shrunk 2.5M basis) -> must restore $1.25.
	require.NoError(t, db.Model(&model.AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind = ?", customer.Id, tradeNo, model.AdtyFundBatchKindBonus).
		Update("remaining", 1_875_000).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reverseSiteGiftSpendForSourceTx(tx, customer.Id, "op-rev-1", tradeNo, 625_000)
	}))
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnWallet).Error)
	assert.True(t, earnWallet.Balance.Equal(decimal.RequireFromString("48.75")), "expected 48.75 after $1.25 restore, got %s", earnWallet.Balance)
	assert.True(t, earnWallet.FrozenUSD.Equal(decimal.RequireFromString("3.75")), "expected 3.75 frozen after $1.25 restore, got %s", earnWallet.FrozenUSD)

	// P2-11: Direct Root bonus adjustment release books AdtySiteEarningBonusReversal for released guarantee.
	adjTrade := "ADJ_BONUS_ORDER"
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo:         adjTrade,
		UserId:          customer.Id,
		SiteId:          site.Id,
		SiteOwnerUserId: owner.Id,
		FaceUSD:         decimal.NewFromInt(100),
		BonusUSD:        decimal.NewFromInt(10),
		CreditQuota:     55_000_000,
		CreatedAt:       now,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId:       customer.Id,
		SiteId:       &siteIDPtr,
		Kind:         model.AdtyFundBatchKindBonus,
		GiftCategory: model.AdtyGiftCategoryPermanent,
		Source:       adjTrade,
		Original:     5_000_000,
		Remaining:    5_000_000,
		Status:       model.AdtyFundBatchStatusActive,
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.Zero, AdtySiteWalletChange{
			Type: "gift_reserve", RefType: "topup", RefID: adjTrade, IdempotencyKey: "gift:" + adjTrade + ":earn",
			HoldDelta: decimal.NewFromInt(10),
		})
		return err
	}))

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.ReduceAdtyAdjustmentBatchTx(tx, customer.Id, site.Id, adjTrade, model.AdtyFundBatchKindBonus, 2_500_000)
	}))

	var reversals []model.AdtySiteEarningDaily
	require.NoError(t, db.Where("site_id = ? AND user_id = ? AND kind = ?", site.Id, customer.Id, model.AdtySiteEarningBonusReversal).Find(&reversals).Error)
	require.Len(t, reversals, 1)
	assert.True(t, reversals[0].Earning.Equal(decimal.NewFromInt(5)), "expected +5 bonus_reversal on direct adjustment release, got %s", reversals[0].Earning)

	// P3-2: Reusing an exhausted non-expired bonus batch during deferred gift fulfillment resets status back to active.
	exhaustedSource := "EXHAUSTED_GIFT_REUSE"
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId:       customer.Id,
		SiteId:       &siteIDPtr,
		Kind:         model.AdtyFundBatchKindBonus,
		GiftCategory: model.AdtyGiftCategoryPermanent,
		Source:       exhaustedSource,
		Original:     500_000,
		Remaining:    0,
		Status:       model.AdtyFundBatchStatusExhausted,
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return addAdtyGiftFulfilledBonusTx(tx, customer.Id, site.Id, exhaustedSource, 250_000)
	}))
	var reused model.AdtyFundBatch
	require.NoError(t, db.Where("user_id = ? AND source = ? AND kind = ?", customer.Id, exhaustedSource, model.AdtyFundBatchKindBonus).First(&reused).Error)
	assert.Equal(t, int64(750_000), reused.Original)
	assert.Equal(t, int64(250_000), reused.Remaining)
	assert.Equal(t, model.AdtyFundBatchStatusActive, reused.Status)
}

func TestPrepareTopUpGiftOnCreditExactExpireBoundary(t *testing.T) {
	db := setupGiftFulfillmentFixTestDB(t)
	expireAt := int64(1_700_000_000)

	t.Run("PaidAt == ExpireAt on expired main-site order withholds bonus and marks canceled", func(t *testing.T) {
		ext := &model.PaymentOrder{
			TradeNo:     "GIFT_EXACT_EXP_MAIN",
			UserId:      101,
			SiteId:      0,
			FaceUSD:     decimal.NewFromInt(10),
			BonusUSD:    decimal.NewFromInt(2),
			CreditQuota: 6_000_000, // 5M face + 1M bonus
			ExpireAt:    expireAt,
			Status:      common.TopUpStatusExpired,
		}
		require.NoError(t, db.Create(ext).Error)

		var granted int64
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var err error
			granted, err = prepareTopUpGiftOnCreditTx(tx, ext, common.TopUpStatusExpired, model.AdtyPaymentFacts{
				PaidAt:           expireAt,
				PaidTimeVerified: true,
			})
			return err
		}))
		assert.Equal(t, int64(0), granted, "PaidAt == ExpireAt must not grant bonus")
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, ext.GiftFulfillmentStatus)

		var reloaded model.PaymentOrder
		require.NoError(t, db.First(&reloaded, ext.Id).Error)
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, reloaded.GiftFulfillmentStatus)
	})

	t.Run("PaidAt == ExpireAt on pending main-site order withholds bonus and marks canceled", func(t *testing.T) {
		futureExpire := time.Now().Unix() + 600
		ext := &model.PaymentOrder{
			TradeNo:     "GIFT_EXACT_PEND_MAIN",
			UserId:      102,
			SiteId:      0,
			FaceUSD:     decimal.NewFromInt(10),
			BonusUSD:    decimal.NewFromInt(2),
			CreditQuota: 6_000_000,
			ExpireAt:    futureExpire,
			Status:      common.TopUpStatusPending,
		}
		require.NoError(t, db.Create(ext).Error)

		var granted int64
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var err error
			granted, err = prepareTopUpGiftOnCreditTx(tx, ext, common.TopUpStatusPending, model.AdtyPaymentFacts{
				PaidAt:           futureExpire,
				PaidTimeVerified: true,
			})
			return err
		}))
		assert.Equal(t, int64(0), granted, "pending order with PaidAt == ExpireAt must not grant bonus")
		assert.Equal(t, model.AdtyGiftFulfillmentCanceled, ext.GiftFulfillmentStatus)
	})

	t.Run("PaidAt == ExpireAt-1 on expired main-site order grants full bonus", func(t *testing.T) {
		ext := &model.PaymentOrder{
			TradeNo:     "GIFT_BEFORE_EXP_MAIN",
			UserId:      103,
			SiteId:      0,
			FaceUSD:     decimal.NewFromInt(10),
			BonusUSD:    decimal.NewFromInt(2),
			CreditQuota: 6_000_000,
			ExpireAt:    expireAt,
			Status:      common.TopUpStatusExpired,
		}
		require.NoError(t, db.Create(ext).Error)

		var granted int64
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var err error
			granted, err = prepareTopUpGiftOnCreditTx(tx, ext, common.TopUpStatusExpired, model.AdtyPaymentFacts{
				PaidAt:           expireAt - 1,
				PaidTimeVerified: true,
			})
			return err
		}))
		assert.Equal(t, int64(1_000_000), granted, "PaidAt < ExpireAt must preserve on-time bonus")
	})
}

func TestPG18GiftGuaranteeCheckUsesFulfilledPromise(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	order := model.PaymentOrder{TradeNo: "gift-small-shrunk", SiteId: 1, UserId: 1, FaceUSD: decimal.RequireFromString("0.0001"), BonusUSD: decimal.RequireFromString("0.000009"), CreditQuota: 54, Status: common.TopUpStatusSuccess, GiftFulfillmentStatus: model.AdtyGiftFulfillmentFulfilled}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{TradeNo: order.TradeNo, SiteId: 1, UserId: 1, Status: model.AdtyGiftFulfillmentFulfilled, BonusUSD: decimal.RequireFromString("0.00000810"), BonusQuota: 4}).Error)
	required, err := currentRequiredGiftGuaranteeUSD(db, &order, order.Status, giftBatchRemainingInfo{Original: 4, Remaining: 4}, true)
	require.NoError(t, err)
	assert.Equal(t, "0.0000081", required.String(), "an exact, fully funded fulfillment must not create a false guarantee shortfall")
}

func TestPG18GiftRefundOnlyReleasesItsOriginalCycleUse(t *testing.T) {
	for _, tc := range []struct {
		name, source    string
		legacy, partial bool
	}{
		{name: "old cycle", source: "old-cycle-task"},
		{name: "current cycle", source: "new-cycle-task"},
		{name: "old cycle partial refunds", source: "old-cycle-task", partial: true},
		{name: "current cycle partial refunds", source: "new-cycle-task", partial: true},
		{name: "unattributed historical spend", source: "old-cycle-task", legacy: true},
		{name: "unattributed current spend stays conservative", source: "new-cycle-task", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			var version int
			require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			t.Logf("PostgreSQL server_version_num=%d", version)
			oldSpend, oldRefund := model.AdtyAfterBonusSpentTx, model.AdtyAfterBonusRefundedTx
			model.AdtyAfterBonusSpentTx, model.AdtyAfterBonusRefundedTx = applySiteGiftSpendOnBonusTx, reverseSiteGiftSpendOnBonusTx
			t.Cleanup(func() { model.AdtyAfterBonusSpentTx, model.AdtyAfterBonusRefundedTx = oldSpend, oldRefund })
			owner, site := createR37SiteWithOwner(t, db, "gift_cycle_source")
			require.NoError(t, db.Model(&owner).Update("role", common.RoleCommonUser).Error)
			user := model.User{Username: "gift_cycle_customer", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 5_000_000}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).Update("balance", 0).Error)
			require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).Updates(map[string]any{
				"balance": 100, "required_balance": 100, "cycle_tier_usd": 100, "cycle_number": 1,
			}).Error)
			order := model.PaymentOrder{TradeNo: "gift-cycle-order", UserId: user.Id, SiteId: site.Id, SiteOwnerUserId: owner.Id, Business: model.AdtyBusinessWalletTopup, Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10), CreditQuota: 55_000_000}
			require.NoError(t, db.Create(&order).Error)
			require.NoError(t, db.Create(&model.AdtyFundBatch{UserId: user.Id, SiteId: &site.Id, Kind: model.AdtyFundBatchKindBonus, GiftCategory: model.AdtyGiftCategoryPermanent, Source: order.TradeNo, Original: 5_000_000, Remaining: 5_000_000, Status: model.AdtyFundBatchStatusActive}).Error)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, decimal.Zero, AdtySiteWalletChange{Type: "gift_reserve", RefType: "topup", RefID: order.TradeNo, IdempotencyKey: "gift-cycle-reserve", HoldDelta: decimal.NewFromInt(10)})
				return err
			}))
			settle := func(operation string, balanceBefore int64) {
				t.Helper()
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					if err := model.AllocateAdtyFundAllocationsTx(tx, user.Id, operation, 2_500_000, balanceBefore); err != nil {
						return err
					}
					_, err := model.SettleAdtyFundAllocationsTx(tx, user.Id, operation, 2_500_000, balanceBefore)
					return err
				}))
			}
			settle("old-cycle-task", 5_000_000)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(10), AdtySiteWalletChange{Type: "margin_topup", RefType: "test", RefID: "cycle-two", IdempotencyKey: "gift-cycle-topup", OpenMarginCycle: true, OperatorID: owner.Id})
				return err
			}))
			settle("new-cycle-task", 2_500_000)
			if tc.legacy {
				// Recreate the pre-upgrade schema without inventing attribution for
				// historical immutable rows; migration must restore empty defaults.
				require.NoError(t, db.Migrator().DropColumn(&model.AdtySiteWalletLedger{}, "GiftOperationID"))
				require.NoError(t, db.Migrator().DropColumn(&model.AdtySiteWalletLedger{}, "GiftQuotaDelta"))
			}
			var ledgerCount int64
			require.NoError(t, db.Model(&model.AdtySiteWalletLedger{}).Count(&ledgerCount).Error)
			require.NoError(t, db.AutoMigrate(&model.AdtySiteWalletLedger{}))
			require.NoError(t, db.AutoMigrate(&model.AdtySiteWalletLedger{}))
			var migratedCount int64
			require.NoError(t, db.Model(&model.AdtySiteWalletLedger{}).Count(&migratedCount).Error)
			assert.Equal(t, ledgerCount, migratedCount, "repeated migration preserves immutable ledger rows")
			var before model.AdtySiteWallet
			require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&before).Error)
			require.EqualValues(t, 2, before.CycleNumber)
			require.Equal(t, "5", before.CycleUsedUSD.String())
			if tc.partial {
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return model.ReverseSettledAdtyFundAllocationsTx(tx, user.Id, tc.source, "refund-first-half", 1_250_000)
				}))
				var middle model.AdtySiteWallet
				require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&middle).Error)
				assert.Equal(t, "2.5", middle.FrozenUSD.String())
				wantUsed := "5"
				if tc.source == "new-cycle-task" {
					wantUsed = "2.5"
				}
				assert.Equal(t, wantUsed, middle.CycleUsedUSD.String())
			}
			lastQuota := int64(2_500_000)
			if tc.partial {
				lastQuota /= 2
			}
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return model.ReverseSettledAdtyFundAllocationsTx(tx, user.Id, tc.source, "refund-task", lastQuota)
			}))
			var after model.AdtySiteWallet
			require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&after).Error)
			assert.Equal(t, "5", after.FrozenUSD.String(), "the refunded source's guarantee must be restored")
			wantUsed, wantRoom := "5", "80"
			if tc.source == "new-cycle-task" && !tc.legacy {
				wantUsed, wantRoom = "0", "85"
			}
			assert.Equal(t, wantUsed, after.CycleUsedUSD.String(), "refund may only reverse cycle use recorded for that original task")
			room := AdtyMarginNewDraw(AdtyMarginDrawInput{TierUSD: after.CycleTierUSD, Balance: after.Balance, Used: after.CycleUsedUSD, Frozen: after.FrozenUSD})
			assert.Equal(t, wantRoom, room.String(), "an old-cycle refund must not enlarge this cycle's new funding allowance")
		})
	}
}
