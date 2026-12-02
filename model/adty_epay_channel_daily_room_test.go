package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEpayChannelDailyRoomTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&Option{},
		&PaymentOrder{},
		&AdtyEpayChannel{},
	))

	oldDB := DB
	DB = db
	t.Cleanup(func() {
		DB = oldDB
		_ = sqlDB.Close()
	})
	return db
}

func TestSumAdtyEpayCommittedTodayAndLockDailyRoom(t *testing.T) {
	db := setupEpayChannelDailyRoomTestDB(t)
	now := time.Now().Unix()
	dayStart := adtyEpayDayStart(db, now)
	yesterday := dayStart - 3600

	channel := &AdtyEpayChannel{
		Name:        "Alipay-Cap",
		GatewayURL:  "https://pay.example.com",
		MerchantId:  "1001",
		MerchantKey: "secret",
		SignType:    AdtyEpaySignTypeMD5,
		OrderMode:   AdtyEpayOrderModeAPI,
		Status:      AdtyEpayStatusEnabled,
		Methods: []AdtyEpayChannelMethod{{
			Method:        "alipay",
			TypeCode:      "alipay",
			DailyLimitCNY: decimal.NewFromInt(100),
			Enabled:       true,
		}},
	}
	require.NoError(t, db.Create(channel).Error)

	seedOrder := func(tradeNo, status string, amount int64, createTime, completeTime, expireAt int64) {
		require.NoError(t, db.Create(&PaymentOrder{
			UserId:       1,
			FaceUSD:      decimal.NewFromInt(amount),
			TradeNo:      tradeNo,
			Provider:     PaymentProviderAdtyEpay,
			Method:       "alipay",
			CreatedAt:    createTime,
			CompleteTime: completeTime,
			Status:       status,
			ChannelId:    channel.Id,
			PayAmount:    decimal.NewFromInt(amount),
			PayCurrency:  "CNY",
			ExpireAt:     expireAt,
		}).Error)
	}

	// Counted: today's success (30) + today's unexpired pending (25) + today's pending with expire_at=0 (10) = 65.
	seedOrder("EPY_OK_TODAY", common.TopUpStatusSuccess, 30, dayStart+60, dayStart+120, dayStart+660)
	seedOrder("EPY_PEND_ACTIVE", common.TopUpStatusPending, 25, dayStart+100, 0, now+300)
	seedOrder("EPY_PEND_NOEXP", common.TopUpStatusPending, 10, dayStart+120, 0, 0)

	// NOT counted: expired-but-unswept pending (40), canceled (50), failed (50), expired (50), yesterday success (80), yesterday pending (80).
	seedOrder("EPY_PEND_EXPIRED_UNSWEPT", common.TopUpStatusPending, 40, dayStart+50, 0, now-5)
	seedOrder("EPY_CANCELED", TopUpStatusCanceled, 50, dayStart+70, 0, now+300)
	seedOrder("EPY_FAILED", common.TopUpStatusFailed, 50, dayStart+80, 0, now+300)
	seedOrder("EPY_EXPIRED", common.TopUpStatusExpired, 50, dayStart+90, 0, now-10)
	seedOrder("EPY_YEST_OK", common.TopUpStatusSuccess, 80, yesterday, yesterday+60, yesterday+600)
	seedOrder("EPY_YEST_PEND", common.TopUpStatusPending, 80, yesterday, 0, now+300)

	committed, err := SumAdtyEpayCommittedToday(channel.Id, "alipay", now)
	require.NoError(t, err)
	assert.True(t, committed.Equal(decimal.NewFromInt(65)), "expected 65 committed today, got %s", committed.String())

	// Room left is 100 - 65 = 35: 35 fits, 36 fails with ErrAdtyEpayDailyLimit.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return lockAdtyEpayDailyRoom(tx, channel.Id, "alipay", decimal.NewFromInt(35), now)
	}))
	err = db.Transaction(func(tx *gorm.DB) error {
		return lockAdtyEpayDailyRoom(tx, channel.Id, "alipay", decimal.NewFromInt(36), now)
	})
	assert.ErrorIs(t, err, ErrAdtyEpayDailyLimit)

	// P2-4: SumAdtyEpayCommittedTodayBatch matches single-channel aggregation and respects merchant/gateway scope.
	otherChannel := &AdtyEpayChannel{
		Name: "Alipay-Other", GatewayURL: "https://other.example.com", MerchantId: "2002", MerchantKey: "secret2",
		SignType: AdtyEpaySignTypeMD5, OrderMode: AdtyEpayOrderModeAPI, Status: AdtyEpayStatusEnabled,
		Methods: []AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", DailyLimitCNY: decimal.NewFromInt(200), Enabled: true}},
	}
	require.NoError(t, db.Create(otherChannel).Error)
	// Matching order on otherChannel (45 CNY) and mismatched-merchant order on otherChannel (99 CNY, ignored).
	require.NoError(t, db.Create(&PaymentOrder{
		UserId: 1, FaceUSD: decimal.NewFromInt(45), TradeNo: "EPY_OTHER_MATCH",
		Provider: PaymentProviderAdtyEpay, Method: "alipay", CreatedAt: dayStart + 60,
		CompleteTime: dayStart + 90, Status: common.TopUpStatusSuccess, ChannelId: otherChannel.Id,
		ProviderMerchantId: "2002", CheckoutGateway: "https://other.example.com",
		PayAmount: decimal.NewFromInt(45), PayCurrency: "CNY",
	}).Error)
	require.NoError(t, db.Create(&PaymentOrder{
		UserId: 1, FaceUSD: decimal.NewFromInt(99), TradeNo: "EPY_OTHER_OLD_MERCH",
		Provider: PaymentProviderAdtyEpay, Method: "alipay", CreatedAt: dayStart + 60,
		CompleteTime: dayStart + 90, Status: common.TopUpStatusSuccess, ChannelId: otherChannel.Id,
		ProviderMerchantId: "OLD_MERCH", CheckoutGateway: "https://other.example.com",
		PayAmount: decimal.NewFromInt(99), PayCurrency: "CNY",
	}).Error)

	batch, err := SumAdtyEpayCommittedTodayBatch([]AdtyEpayChannel{*channel, *otherChannel}, "alipay", now)
	require.NoError(t, err)
	assert.True(t, batch[channel.Id].Equal(decimal.NewFromInt(65)), "expected 65 for channel 1, got %s", batch[channel.Id].String())
	assert.True(t, batch[otherChannel.Id].Equal(decimal.NewFromInt(45)), "expected 45 for otherChannel, got %s", batch[otherChannel.Id].String())
}

func TestUpdateAdtyEpayMethodByNameAndConfigVersion(t *testing.T) {
	db := setupEpayChannelDailyRoomTestDB(t)
	ch := &AdtyEpayChannel{
		Name: "MethodUpdateCh", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "secret",
		SignType: AdtyEpaySignTypeMD5, OrderMode: AdtyEpayOrderModeAPI, Status: AdtyEpayStatusEnabled,
		ConfigVersion: 4,
		Methods: []AdtyEpayChannelMethod{
			{Method: "wxpay", TypeCode: "wxpay", Enabled: true},
			{Method: "alipay", TypeCode: "alipay", Enabled: true},
		},
	}
	require.NoError(t, db.Create(ch).Error)

	// Stale config_version must not mutate return_type or enabled.
	require.NoError(t, UpdateAdtyEpayMethodReturnType(ch.Id, "alipay", 3, "qrcode"))
	require.NoError(t, SetAdtyEpayMethodEnabled(ch.Id, "wxpay", 3, false))
	got, err := GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Empty(t, got.MethodFor("alipay").ReturnType)
	assert.NotNil(t, got.MethodFor("wxpay"))

	// Matching methodName + config_version updates only the targeted method regardless of slice order.
	require.NoError(t, UpdateAdtyEpayMethodReturnType(ch.Id, "alipay", 4, "qrcode"))
	require.NoError(t, SetAdtyEpayMethodEnabled(ch.Id, "wxpay", 4, false))
	got, err = GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	require.NotNil(t, got.MethodFor("alipay"))
	assert.Equal(t, "qrcode", got.MethodFor("alipay").ReturnType)
	assert.Nil(t, got.MethodFor("wxpay"))
}

func TestModeF_R2_P2_02_EpayDailyCapCountsSameDayRefundedGrossReceipts(t *testing.T) {
	db := setupEpayChannelDailyRoomTestDB(t)
	now := time.Now().Unix()
	dayStart := adtyEpayDayStart(db, now)

	ch := &AdtyEpayChannel{
		Name: "Alipay-GrossCap", GatewayURL: "https://pay.example.com", MerchantId: "3003", MerchantKey: "secret3",
		SignType: AdtyEpaySignTypeMD5, OrderMode: AdtyEpayOrderModeAPI, Status: AdtyEpayStatusEnabled,
		Methods: []AdtyEpayChannelMethod{{
			Method: "alipay", TypeCode: "alipay", DailyLimitCNY: decimal.NewFromInt(100), Enabled: true,
		}},
	}
	require.NoError(t, db.Create(ch).Error)

	// Same-day paid (40) + same-day fully reversed/refunded (50) = 90 gross CNY receipts today.
	for _, ord := range []PaymentOrder{
		{
			UserId: 1, FaceUSD: decimal.NewFromInt(40), TradeNo: "EPY_GROSS_OK",
			Provider: PaymentProviderAdtyEpay, Method: "alipay", CreatedAt: dayStart + 60,
			CompleteTime: dayStart + 120, Status: common.TopUpStatusSuccess, ChannelId: ch.Id,
			ProviderMerchantId: "3003", CheckoutGateway: "https://pay.example.com",
			PayAmount: decimal.NewFromInt(40), PayCurrency: "CNY",
		},
		{
			UserId: 1, FaceUSD: decimal.NewFromInt(50), TradeNo: "EPY_GROSS_REFUNDED",
			Provider: PaymentProviderAdtyEpay, Method: "alipay", CreatedAt: dayStart + 80,
			CompleteTime: dayStart + 140, Status: TopUpStatusRefunded, ChannelId: ch.Id,
			ProviderMerchantId: "3003", CheckoutGateway: "https://pay.example.com",
			PayAmount: decimal.NewFromInt(50), PayCurrency: "CNY",
		},
		// Yesterday refunded order must NOT count toward today's cap.
		{
			UserId: 1, FaceUSD: decimal.NewFromInt(70), TradeNo: "EPY_YEST_REFUNDED",
			Provider: PaymentProviderAdtyEpay, Method: "alipay", CreatedAt: dayStart - 3600,
			CompleteTime: dayStart - 3500, Status: TopUpStatusRefunded, ChannelId: ch.Id,
			ProviderMerchantId: "3003", CheckoutGateway: "https://pay.example.com",
			PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		},
	} {
		require.NoError(t, db.Create(&ord).Error)
	}

	committed, err := SumAdtyEpayCommittedToday(ch.Id, "alipay", now)
	require.NoError(t, err)
	assert.True(t, committed.Equal(decimal.NewFromInt(90)), "expected 90 committed today (incl. refunded), got %s", committed.String())

	committedBatch, err := SumAdtyEpayCommittedTodayBatch([]AdtyEpayChannel{*ch}, "alipay", now)
	require.NoError(t, err)
	assert.True(t, committedBatch[ch.Id].Equal(decimal.NewFromInt(90)), "expected 90 batch committed, got %s", committedBatch[ch.Id].String())

	paid, err := SumAdtyEpayPaidToday(ch.Id, "alipay", dayStart)
	require.NoError(t, err)
	assert.True(t, paid.Equal(decimal.NewFromInt(90)), "expected 90 paid today (incl. refunded), got %s", paid.String())

	paidBatch, err := SumAdtyEpayPaidTodayBatch([]AdtyEpayChannel{*ch}, dayStart)
	require.NoError(t, err)
	assert.True(t, paidBatch[ch.Id]["alipay"].Equal(decimal.NewFromInt(90)), "expected 90 batch paid, got %s", paidBatch[ch.Id]["alipay"].String())

	// Remaining room is 100 - 90 = 10: 10 fits, 11 exceeds cap.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return lockAdtyEpayDailyRoom(tx, ch.Id, "alipay", decimal.NewFromInt(10), now)
	}))
	err = db.Transaction(func(tx *gorm.DB) error {
		return lockAdtyEpayDailyRoom(tx, ch.Id, "alipay", decimal.NewFromInt(11), now)
	})
	assert.ErrorIs(t, err, ErrAdtyEpayDailyLimit)
}
