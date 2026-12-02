package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound4P1_01_PasswordResetCodeKeyBindsAuthVersion(t *testing.T) {
	u1 := &model.User{Id: 77, SiteId: 0, Username: "alice", Email: "alice@example.com", AuthVersion: 1}
	u2 := &model.User{Id: 77, SiteId: 0, Username: "alice", Email: "alice@example.com", AuthVersion: 2}
	k1 := model.PasswordResetCodeKey(u1)
	k2 := model.PasswordResetCodeKey(u2)
	assert.NotEmpty(t, k1)
	assert.NotEqual(t, k1, k2, "incrementing auth_version must immediately invalidate prior password reset keys")
}

func TestRound4P1_02_LimitedAPIKeyCapsOverageSettlementAndRecordsShortfall(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.BillingOperation{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
	)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	defer func() { common.BatchUpdateEnabled = oldBatch }()

	// User has $100 (50,000,000 quota), limited API Key has $1 (500,000 quota).
	user := &model.User{Id: 9501, Username: "r4_lim_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 50_000_000}
	require.NoError(t, db.Create(user).Error)
	tok := &model.Token{Id: 9501, UserId: 9501, Key: "r4limkey001", Name: "limited", Status: common.TokenStatusEnabled, UnlimitedQuota: false, RemainQuota: 500_000}
	require.NoError(t, db.Create(tok).Error)

	// Reserve $0.20 (100,000 quota) -> user becomes 49,900,000; token becomes 400,000.
	_, err := model.ReserveBillingOperation(model.BillingOperation{
		OperationKey:   "r4_lim_op1",
		Kind:           "request",
		UserId:         9501,
		TokenId:        9501,
		TokenUnlimited: false,
	}, 100_000)
	require.NoError(t, err)

	// Actual consumption is $10 (5,000,000 quota): delta = 4,900,000.
	// Limited key only has 400,000 remaining -> max additional debit = 400,000, Shortfall = 4,500,000!
	require.NoError(t, model.QueueBillingSettlement("r4_lim_op1", 5_000_000, false))
	op, _, err := model.ApplyBillingSettlement("r4_lim_op1")
	require.NoError(t, err)
	assert.Equal(t, 500_000, op.AppliedQuota, "applied quota must be capped at key's $1 total limit")
	assert.Equal(t, 500_000, op.TokenAppliedQuota)
	assert.Equal(t, 4_500_000, op.Shortfall, "uncovered overage above key limit must be recorded as Shortfall")

	var reloadedUser model.User
	require.NoError(t, db.First(&reloadedUser, 9501).Error)
	assert.Equal(t, 49_500_000, reloadedUser.Quota, "user wallet must lose at most the key's $1 limit")

	var reloadedTok model.Token
	require.NoError(t, db.First(&reloadedTok, 9501).Error)
	assert.Equal(t, 0, reloadedTok.RemainQuota, "limited key remain_quota must clamp cleanly at 0 (never negative)")
}

func TestRound4P1_03_FulfillPendingGiftCancelsDeletedUserUsingReasonColumn(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtySite{},
		&model.User{},
		&model.PaymentOrder{},
		&model.AdtyGiftFulfillment{},
	)
	// Create user then soft-delete them so the pending gift fulfillment must cancel cleanly.
	u := &model.User{Id: 9511, Username: "r4_del_gift_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Delete(u).Error)

	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R4_GIFT_DEL_1", UserId: 9511, SiteId: 10, Provider: model.PaymentProviderAdtyBEpusdt,
		Status: common.TopUpStatusSuccess, GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending,
		FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo: "R4_GIFT_DEL_1", UserId: 9511, SiteId: 10,
		Status: model.AdtyGiftFulfillmentPending, BonusQuota: 5_000_000, BonusUSD: decimal.NewFromInt(10),
	}).Error)

	_, err := fulfillPendingAdtyGiftFulfillment("R4_GIFT_DEL_1")
	require.NoError(t, err)

	var gf model.AdtyGiftFulfillment
	require.NoError(t, db.Where("trade_no = ?", "R4_GIFT_DEL_1").First(&gf).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentCanceled, gf.Status)
	assert.Contains(t, gf.Reason, "deleted")
	assert.Contains(t, gf.History, "auto_cancel_deleted_user")
}

func TestRound4P1_04_EpayOrderModeAndAddMethodPreserveConfigVersion(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtyEpayChannel{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	ch := &model.AdtyEpayChannel{
		Name: "R4Epay1", GatewayURL: "https://epay.r4.example", MerchantId: "7001", MerchantKey: "sec-7001",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(1), ch.ConfigVersion)

	// Switching OrderMode and adding wxpay preserves verification compatibility -> ConfigVersion stays 1!
	ch.OrderMode = model.AdtyEpayOrderModeSubmit
	ch.Methods = append(ch.Methods, model.AdtyEpayChannelMethod{Method: "wxpay", TypeCode: "wxpay", Enabled: true})
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(1), ch.ConfigVersion)

	// Rotating merchant key increments ConfigVersion to 2, and Query returns ErrAdtyEpayChannelConfigChanged (NOT ErrPaymentMethodMismatch).
	ch.MerchantKey = "sec-7001-rotated"
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(2), ch.ConfigVersion)

	oldOrder := &model.PaymentOrder{
		TradeNo: "R4_EPAY_OLD_1", UserId: 1, Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		ChannelId: ch.Id, ProviderMerchantId: "7001", CheckoutGateway: "https://epay.r4.example", ChannelConfigVersion: 1,
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(oldOrder).Error)
	_, qErr := (adtyEpayProvider{}).Query(context.Background(), oldOrder)
	require.ErrorIs(t, qErr, ErrAdtyEpayChannelConfigChanged)
	assert.NotErrorIs(t, qErr, model.ErrPaymentMethodMismatch)
}

func TestRound4P1_05_BEpusdtConfirmingSurvivesReceivedCallbackAndRefreshesTimestamp(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	now := time.Now().Unix()
	expireAt := now - 120
	order := &model.PaymentOrder{
		TradeNo: "R4_BEP_CONF_1", UserId: 1, Provider: model.PaymentProviderAdtyBEpusdt,
		Method: "usdt.trc20", Status: common.TopUpStatusPending,
		ExpireAt: expireAt, GatewayTradeId: "BEP_GW_1", PayAddress: "TAddr123",
		PaymentEvents: model.AdtyJSONSlice[model.AdtyOrderPaymentEvent]{
			{Id: 1, TradeNo: "R4_BEP_CONF_1", Provider: model.PaymentProviderAdtyBEpusdt, Source: model.AdtyPaymentSourceQuery, Outcome: "unpaid", CreatedAt: expireAt + 5},
			{Id: 2, TradeNo: "R4_BEP_CONF_1", Provider: model.PaymentProviderAdtyBEpusdt, Source: model.AdtyPaymentSourceCallback, Outcome: "confirming", CreatedAt: expireAt + 15},
			// Out-of-order delayed callback appends Outcome="received" AFTER confirming!
			{Id: 3, TradeNo: "R4_BEP_CONF_1", Provider: model.PaymentProviderAdtyBEpusdt, Source: model.AdtyPaymentSourceCallback, Outcome: "received", EventType: "payment.pending", CreatedAt: expireAt + 25},
		},
	}
	require.NoError(t, db.Create(order).Error)

	// LatestAdtyOrderPaymentOutcomeEvent must ignore trailing "received" and keep confirming protection active.
	allowExpire, err := confirmTopUpUnpaidBeforeExpireTx(db, order, now)
	require.NoError(t, err)
	assert.False(t, allowExpire, "trailing received callback must not erase BEpusdt confirming expiry protection")

	// Second confirming callback after a newer query/unpaid must append a fresh confirming event.
	require.NoError(t, model.AppendAdtyOrderPaymentEventRawTx(db, order, model.AdtyOrderPaymentEvent{
		Source: model.AdtyPaymentSourceQuery, Outcome: "unpaid", CreatedAt: now - 10,
	}))
	require.NoError(t, model.RecordAdtyPaymentAttempt("R4_BEP_CONF_1", model.PaymentProviderAdtyBEpusdt, model.AdtyPaymentSourceCallback, "confirming", 0))
	var reloaded model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "R4_BEP_CONF_1").First(&reloaded).Error)
	latestCb := model.LatestAdtyOrderPaymentOutcomeEvent(&reloaded, model.AdtyPaymentSourceCallback)
	require.NotNil(t, latestCb)
	assert.Equal(t, "confirming", latestCb.Outcome)
	assert.GreaterOrEqual(t, latestCb.CreatedAt, now-10)
}

func TestRound4P2_04_06_07_TelegramReenableMailTZAndHomeValidation(t *testing.T) {
	// P2-06: adtyMailWhen locks to Asia/Shanghai (UTC+8).
	// 2026-06-01 16:30:00 UTC === 2026-06-02 00:30 CST
	ts := time.Date(2026, 6, 1, 16, 30, 0, 0, time.UTC).Unix()
	formatted := adtyMailWhen(ts)
	assert.True(t, strings.HasPrefix(formatted, "2026-06-02 00:30"), "adtyMailWhen must format in Asia/Shanghai, got %q", formatted)

	// P2-07: ValidateAdtyHomePageContent rejects obfuscated dangerous schemes, http://, and >200 KiB.
	assert.Error(t, ValidateAdtyHomePageContent("\u200bjavascript:alert(1)"))
	assert.Error(t, ValidateAdtyHomePageContent("http://example.com"))
	assert.Error(t, ValidateAdtyHomePageContent(strings.Repeat("a", 200*1024+1)))
	assert.NoError(t, ValidateAdtyHomePageContent("https://docs.external.example/welcome"))

	// P2-04: SaveAdtyTelegramBot with token="" & enabled=true queries options store (no adty_telegram_bots table).
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtyOutboxDelivery{})
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	cipher, err := model.SealAdtyPurposeSecret("telegram:"+model.AdtyTelegramPurposeUser, "12345:FAKE_TOKEN")
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyTelegramBotRow(db, model.AdtyTelegramBot{
		Purpose: model.AdtyTelegramPurposeUser, TokenCipher: cipher, Username: "r4_bot", IdentityVerified: true, Enabled: false,
	}))
	saved, err := SaveAdtyTelegramBot(model.AdtyTelegramPurposeUser, "", true)
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.True(t, saved.View.Enabled)
}
