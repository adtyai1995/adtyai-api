package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPaymentSceneBonusTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.PaymentOrder{},
		&model.AdtyPaymentSceneConfig{},
		&model.AdtyEpayChannel{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteTier{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditIntent{},
		&model.AuditLog{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldOptionMap := common.OptionMap
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	model.LOG_DB = db
	adty_setting.SetAuthoritativeBonusDB(db)
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		adty_setting.SetAuthoritativeBonusDB(oldDB)
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		_ = sqlDB.Close()
	})
	return db
}

func TestCreateAdtyPaymentOrderSkipsBonusForPausedAndClosingSubsites(t *testing.T) {
	db := setupPaymentSceneBonusTestDB(t)

	oldBEpusdt := setting.GetBEpusdtSetting()
	oldTradeTypes, _ := common.Marshal(oldBEpusdt.TradeTypes)
	t.Cleanup(func() {
		enabledStr := "false"
		if oldBEpusdt.Enabled {
			enabledStr = "true"
		}
		_ = model.ApplyOptionValues(map[string]string{
			setting.BEpusdtOptionKeyEnabled:    enabledStr,
			setting.BEpusdtOptionKeyBaseURL:    oldBEpusdt.BaseURL,
			setting.BEpusdtOptionKeySecret:     oldBEpusdt.Secret,
			setting.BEpusdtOptionKeyTradeTypes: string(oldTradeTypes),
		})
	})
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		setting.BEpusdtOptionKeyEnabled:    "true",
		setting.BEpusdtOptionKeyBaseURL:    "https://bepusdt.example.com",
		setting.BEpusdtOptionKeySecret:     "bepusdt-test-secret",
		setting.BEpusdtOptionKeyTradeTypes: `["usdt.trc20"]`,
	}))

	scenesPayload, err := common.Marshal([]model.AdtyPaymentScene{
		{
			Key:        model.AdtyBusinessWalletTopup,
			Name:       "Wallet Top-Up",
			Business:   model.AdtyBusinessWalletTopup,
			Enabled:    true,
			MinUSD:     decimal.NewFromInt(1),
			MaxUSD:     decimal.NewFromInt(10000),
			Providers:  []string{model.PaymentProviderAdtyBEpusdt, model.PaymentProviderAdtyEpay},
			Methods:    []string{AdtyMethodUSDTTRC20, AdtyMethodAlipay},
			Currencies: []string{"USDT", "CNY"},
			SiteScope:  "all",
		},
	})
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{
		ID:      1,
		Version: 1,
		Payload: string(scenesPayload),
	}))

	channel := &model.AdtyEpayChannel{
		Name:        "epay-1",
		GatewayURL:  "https://pay.example.com",
		MerchantId:  "1001",
		MerchantKey: "secret",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{
			Method:      AdtyMethodAlipay,
			TypeCode:    "alipay",
			DisplayName: "Alipay",
			Enabled:     true,
			MinCNY:      decimal.NewFromInt(1),
			MaxCNY:      decimal.NewFromInt(100000),
		}},
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.First(channel, channel.Id).Error)

	// Seed site method bonus (both USDT and legacy Alipay) for sites 1 (active), 2 (paused), 3 (closing).
	require.NoError(t, db.Create(&model.Option{
		Key:   adty_setting.TopupSettingKeySiteMethodBonus,
		Value: `{"1":{"usdt":{"enabled":true,"rate":"0.1"},"alipay":{"enabled":true,"rate":"0.1"}},"2":{"usdt":{"enabled":true,"rate":"0.1"}},"3":{"usdt":{"enabled":true,"rate":"0.1"}}}`,
	}).Error)

	cases := []struct {
		name           string
		siteID         int
		ownerID        int
		customerID     int
		status         string
		expectBonusUSD decimal.Decimal
		expectReserved decimal.Decimal
	}{
		{
			name:           "active subsite applies USDT bonus and reserves gift",
			siteID:         1,
			ownerID:        101,
			customerID:     201,
			status:         model.AdtySiteStatusActive,
			expectBonusUSD: decimal.NewFromInt(10),
			expectReserved: decimal.NewFromInt(10),
		},
		{
			name:           "closed subsite gets zero USDT bonus and zero reserve",
			siteID:         2,
			ownerID:        102,
			customerID:     202,
			status:         model.AdtySiteStatusClosed,
			expectBonusUSD: decimal.Zero,
			expectReserved: decimal.Zero,
		},
		{
			name:           "closing subsite gets zero USDT bonus and zero reserve",
			siteID:         3,
			ownerID:        103,
			customerID:     203,
			status:         model.AdtySiteStatusClosing,
			expectBonusUSD: decimal.Zero,
			expectReserved: decimal.Zero,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Create(&model.User{
				Id: tc.ownerID, Username: "owner_" + tc.status, Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
			}).Error)
			require.NoError(t, db.Create(&model.User{
				Id: tc.customerID, Username: "cust_" + tc.status, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: tc.siteID,
			}).Error)
			require.NoError(t, db.Create(&model.AdtySite{
				Id: tc.siteID, OwnerUserId: tc.ownerID, Status: tc.status, Subdomain: "sub_" + tc.status,
			}).Error)
			require.NoError(t, EnsureAdtySiteWallets(tc.siteID))
			_, err := ApplyAdtySiteWalletChange(tc.siteID, model.AdtySiteWalletEarnings, decimal.NewFromInt(100), AdtySiteWalletChange{
				Type: "seed", RefType: "test", RefID: tc.status, IdempotencyKey: "seed:" + tc.status,
			})
			require.NoError(t, err)

			tradeNo := "ORD_" + strings.ToUpper(tc.status)
			ext := &model.PaymentOrder{
				Business:    model.AdtyBusinessWalletTopup,
				TradeNo:     tradeNo,
				UserId:      tc.customerID,
				SiteId:      tc.siteID,
				Provider:    model.PaymentProviderAdtyBEpusdt,
				Method:      AdtyMethodUSDTTRC20,
				FaceUSD:     decimal.NewFromInt(100),
				PayAmount:   decimal.NewFromInt(100),
				PayCurrency: "USDT",
				CreatedAt:   time.Now().Unix(),
				ExpireAt:    time.Now().Unix() + 900,
				Status:      common.TopUpStatusPending,
			}
			err = CreateAdtyPaymentOrder(ext, model.AdtyBusinessWalletTopup)
			require.NoError(t, err)

			assert.True(t, ext.BonusUSD.Equal(tc.expectBonusUSD), "expected BonusUSD=%s got=%s", tc.expectBonusUSD, ext.BonusUSD)
			assert.True(t, ext.GiftReserveEarning.Equal(tc.expectReserved), "expected GiftReserveEarning=%s got=%s", tc.expectReserved, ext.GiftReserveEarning)

			var earn model.AdtySiteWallet
			require.NoError(t, db.Where("site_id = ? AND kind = ?", tc.siteID, model.AdtySiteWalletEarnings).First(&earn).Error)
			assert.True(t, earn.FrozenUSD.Equal(tc.expectReserved), "expected wallet FrozenUSD=%s got=%s", tc.expectReserved, earn.FrozenUSD)
		})
	}

	t.Run("active subsite grants zero bonus for Alipay even if legacy rule exists", func(t *testing.T) {
		tradeNo := "ORD_ALIPAY_NO_BONUS"
		ext := &model.PaymentOrder{
			Business:    model.AdtyBusinessWalletTopup,
			TradeNo:     tradeNo,
			UserId:      201,
			SiteId:      1,
			Provider:    model.PaymentProviderAdtyEpay,
			Method:      AdtyMethodAlipay,
			ChannelId:   channel.Id,
			FaceUSD:     decimal.NewFromInt(100),
			PayAmount:   decimal.NewFromInt(700),
			PayCurrency: "CNY",
			CreatedAt:   time.Now().Unix(),
			ExpireAt:    time.Now().Unix() + 900,
			Status:      common.TopUpStatusPending,
		}
		require.NoError(t, CreateAdtyPaymentOrder(ext, model.AdtyBusinessWalletTopup, channel))
		assert.Empty(t, ext.BonusMethod)
		assert.True(t, ext.BonusRate.IsZero())
		assert.True(t, ext.BonusUSD.IsZero())
		assert.True(t, ext.GiftReserveEarning.IsZero())
	})

	t.Run("C-P2-08 EnforceQuoteSnapshot rejects order when bonus rate or Epay price changed mid-checkout", func(t *testing.T) {
		// Site 1 currently has 0.10 USDT bonus; submit stale snapshot claiming 0.20 bonus.
		staleBonusExt := &model.PaymentOrder{
			Business: model.AdtyBusinessWalletTopup, TradeNo: "ORD_STALE_BONUS", UserId: 201, SiteId: 1,
			Status: common.TopUpStatusPending, CreatedAt: time.Now().Unix(),
			Provider: model.PaymentProviderAdtyBEpusdt, Method: AdtyMethodUSDTTRC20,
			FaceUSD: decimal.NewFromInt(100), BonusRate: decimal.RequireFromString("0.2"),
			BonusUSD: decimal.NewFromInt(20), CreditQuota: decimal.NewFromInt(120).Mul(common.QuotaPerUnitDecimal()).IntPart(),
			PayAmount: decimal.NewFromInt(100), PayCurrency: "USDT", ExpireAt: time.Now().Unix() + 900,
			EnforceQuoteSnapshot: true,
		}
		err := CreateAdtyPaymentOrder(staleBonusExt, model.AdtyBusinessWalletTopup)
		require.ErrorIs(t, err, ErrAdtyQuoteChanged)

		// Epay order quoted at price=7.0 -> 700 CNY, but current price is 8.0 -> rejected.
		oldPrice := operation_setting.GetPrice()
		operation_setting.SetPrice(8.0)
		t.Cleanup(func() { operation_setting.SetPrice(oldPrice) })
		stalePriceExt := &model.PaymentOrder{
			Business: model.AdtyBusinessWalletTopup, TradeNo: "ORD_STALE_PRICE", UserId: 201, SiteId: 1,
			Status: common.TopUpStatusPending, CreatedAt: time.Now().Unix(),
			Provider: model.PaymentProviderAdtyEpay, Method: AdtyMethodAlipay, ChannelId: channel.Id,
			FaceUSD: decimal.NewFromInt(100), CreditQuota: decimal.NewFromInt(100).Mul(common.QuotaPerUnitDecimal()).IntPart(),
			PayAmount: decimal.NewFromInt(700), PayCurrency: "CNY", TopupGroupRatio: decimal.NewFromInt(1),
			ExpireAt: time.Now().Unix() + 900, EnforceQuoteSnapshot: true,
		}
		err = CreateAdtyPaymentOrder(stalePriceExt, model.AdtyBusinessWalletTopup, channel)
		require.ErrorIs(t, err, ErrAdtyQuoteChanged)
	})
}

func TestSaveAdtyPaymentScenesDedupsAndValidatesTeamIDsInTransaction(t *testing.T) {
	db := setupPaymentSceneBonusTestDB(t)

	root := &model.User{Id: 1, Username: "scene_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{
		ID: 1, Version: 1, Payload: `[]`,
	}))

	mainTeamA := &model.AdtyTeam{Id: 10, Name: "MainTeamA", LeaderUserId: 1, SiteId: 0}
	mainTeamB := &model.AdtyTeam{Id: 20, Name: "MainTeamB", LeaderUserId: 1, SiteId: 0}
	subsiteTeam := &model.AdtyTeam{Id: 30, Name: "SubsiteTeam", LeaderUserId: 1, SiteId: 5}
	require.NoError(t, db.Create(mainTeamA).Error)
	require.NoError(t, db.Create(mainTeamB).Error)
	require.NoError(t, db.Create(subsiteTeam).Error)

	// Duplicate valid main-site team IDs are deduplicated and accepted inside the transaction.
	saved, err := SaveAdtyPaymentScenes(root.Id, 1, []model.AdtyPaymentScene{{
		Key:       "team_vip",
		Name:      "VIP Teams",
		Business:  model.AdtyBusinessTeamTopup,
		Enabled:   true,
		Providers: []string{model.PaymentProviderAdtyEpay},
		SiteScope: "main",
		TeamIDs:   []int64{10, 20, 10, 20},
	}}, model.AuditLog{})
	require.NoError(t, err)
	require.Len(t, saved.Scenes, 1)
	assert.Equal(t, []int64{10, 20}, saved.Scenes[0].TeamIDs)
	assert.Equal(t, int64(2), saved.Version)

	// Subsite team ID (site_id > 0) and nonexistent team ID are rejected.
	for _, badIDs := range [][]int64{{30}, {10, 30}, {999}, {0}, {-1}} {
		_, err = SaveAdtyPaymentScenes(root.Id, 2, []model.AdtyPaymentScene{{
			Key:       "team_bad",
			Name:      "Bad Teams",
			Business:  model.AdtyBusinessTeamTopup,
			Enabled:   true,
			Providers: []string{model.PaymentProviderAdtyEpay},
			SiteScope: "main",
			TeamIDs:   badIDs,
		}}, model.AuditLog{})
		require.Error(t, err, "expected error for team_ids=%v", badIDs)
	}
}
