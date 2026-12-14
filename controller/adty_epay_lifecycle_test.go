package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEpayLifecycleTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)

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
		&model.AdtyEpayChannel{},
		&model.AdtyEpayChannelMethod{},
		&model.AdtyPaymentSceneConfig{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyOrderPaymentEvent{},
		&model.PaymentOrphanEvent{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyGiftFulfillment{},
		&model.Log{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMem := common.MemoryCacheEnabled
	oldPrice := operation_setting.GetPrice()
	oldMinTopUp := operation_setting.GetMinTopUp()
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	model.DB = db
	model.LOG_DB = db
	operation_setting.SetPrice(7.0)
	operation_setting.SetMinTopUp(1)
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMem
		operation_setting.SetPrice(oldPrice)
		operation_setting.SetMinTopUp(oldMinTopUp)
		_ = sqlDB.Close()
	})
	return db
}

func seedTestPaymentScenes(t *testing.T, db *gorm.DB) {
	t.Helper()
	scenes := []model.AdtyPaymentScene{
		{
			Key: "wallet_topup", Name: "Wallet", Business: model.AdtyBusinessWalletTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyBEpusdt, model.PaymentProviderAdtyEpay},
			Methods:   []string{"alipay", "usdt.trc20"}, SiteScope: "all",
			MinUSD: decimal.NewFromInt(1), MaxUSD: decimal.NewFromInt(10000),
		},
		{
			Key: "owner_margin_topup", Name: "Margin", Business: model.AdtyBusinessOwnerMarginTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyBEpusdt, model.PaymentProviderAdtyEpay},
			Methods:   []string{"alipay", "usdt.trc20"}, SiteScope: "all",
			MinUSD: decimal.NewFromInt(1), MaxUSD: decimal.NewFromInt(10000),
		},
		{
			Key: "team_topup", Name: "Team", Business: model.AdtyBusinessTeamTopup, Enabled: true,
			Providers: []string{model.PaymentProviderAdtyBEpusdt, model.PaymentProviderAdtyEpay},
			Methods:   []string{"alipay", "usdt.trc20"}, SiteScope: "all",
			MinUSD: decimal.NewFromInt(1), MaxUSD: decimal.NewFromInt(10000),
		},
	}
	raw, err := common.Marshal(scenes)
	require.NoError(t, err)
	require.NoError(t, model.SaveAdtyPaymentSceneConfig(db, &model.AdtyPaymentSceneConfig{
		ID:      1,
		Version: 1,
		Payload: string(raw),
	}))
}

func TestCompleteAdtyEpayCallbackRejectsEmptyGatewayTradeNo(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	now := time.Now().Unix()

	channel := &model.AdtyEpayChannel{
		Name:        "Epay-CB",
		GatewayURL:  "https://pay.example.com",
		MerchantId:  "2001",
		MerchantKey: "cb-secret",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeSubmit,
		Status:      model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{
			Method:   "alipay",
			TypeCode: "alipay",
			Enabled:  true,
		}},
	}
	require.NoError(t, db.Create(channel).Error)

	require.NoError(t, db.Create(&model.User{
		Id:       51,
		Username: "epay_buyer",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}).Error)
	seedPendingTopup(t, db, 51, "EPY_CB_NOTRADE", model.PaymentProviderAdtyEpay, "alipay", "wallet_topup",
		decimal.NewFromInt(10), decimal.Zero, decimal.NewFromInt(70), "CNY", now+600, channel.Id, "", "https://pay.example.com/submit")

	params := map[string]string{
		"pid":          "2001",
		"trade_no":     "   ",
		"out_trade_no": "EPY_CB_NOTRADE",
		"type":         "alipay",
		"money":        "70.00",
		"trade_status": "TRADE_SUCCESS",
	}
	err := completeAdtyEpayCallback(channel, "EPY_CB_NOTRADE", params, "{}", "127.0.0.1")
	assert.ErrorIs(t, err, model.ErrPaymentMethodMismatch)

	// Full HTTP notify with empty trade_no queues orphan review and replies success (never credits).
	signed, err := service.EpaySignChannelParams(channel, map[string]string{
		"out_trade_no": "EPY_CB_NOTRADE",
		"type":         "alipay",
		"money":        "70.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	q := url.Values{}
	for k, v := range signed {
		q.Set(k, v)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+q.Encode(), nil)
	c.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "success", w.Body.String())

	var top model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_CB_NOTRADE").First(&top).Error)
	assert.Equal(t, common.TopUpStatusPending, top.Status)
	var orphanCount int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("reference_id = ?", "EPY_CB_NOTRADE").Count(&orphanCount).Error)
	assert.Equal(t, int64(1), orphanCount)
}

func TestAdtyEpayNotifyPOSTQueryFallbackAmpersandAndIsolatedTestOrder(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	now := time.Now().Unix()

	channel := &model.AdtyEpayChannel{
		Name: "Epay-POST-FB", GatewayURL: "https://pay.example.com", MerchantId: "2002", MerchantKey: "post-secret",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 52, Username: "epay_post_buyer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	seedPendingTopup(t, db, 52, "EPY_POST_QUERY_1", model.PaymentProviderAdtyEpay, "alipay", "wallet_topup",
		decimal.NewFromInt(10), decimal.Zero, decimal.NewFromInt(70), "CNY", now+600, channel.Id, "", "https://pay.example.com/p")

	// C2-P1-02: Signing rejects '&' in outbound/callback values to prevent parameter boundary injection.
	_, ampErr := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_POST_Q1",
		"out_trade_no": "EPY_POST_QUERY_1",
		"type":         "alipay",
		"name":         "VIP&Pro Top-up",
		"money":        "70.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.ErrorIs(t, ampErr, service.ErrInvalidEpayParams)

	// POST with empty body and signed params in URL query credits cleanly.
	signed, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_POST_Q1",
		"out_trade_no": "EPY_POST_QUERY_1",
		"type":         "alipay",
		"name":         "VIP Pro Top-up",
		"money":        "70.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	q := url.Values{}
	for k, v := range signed {
		q.Set(k, v)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+q.Encode(), nil)
	c.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(c)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "success", w.Body.String())

	var top model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_POST_QUERY_1").First(&top).Error)
	assert.Equal(t, common.TopUpStatusSuccess, top.Status)

	// R2-P0-03: Channel test callback is recognized strictly by signed ADTYTEST_ out_trade_no prefix
	// (never by unsigned query params such as ?adty_test=1).
	testSigned, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_TEST_999",
		"out_trade_no": "ADTYTEST_1_123456",
		"type":         "alipay",
		"money":        "1.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	tq := url.Values{}
	for k, v := range testSigned {
		tq.Set(k, v)
	}
	wt := httptest.NewRecorder()
	ct, _ := gin.CreateTestContext(wt)
	ct.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+tq.Encode(), nil)
	ct.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(ct)
	assert.Equal(t, http.StatusOK, wt.Code)
	assert.Equal(t, "success", wt.Body.String())

	var testOrphans int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("reference_id = ?", "ADTYTEST_1_123456").Count(&testOrphans).Error)
	assert.Zero(t, testOrphans)

	// R2-P0-03 security regression: appending unsigned ?adty_test=1 to a real order callback
	// must NOT bypass crediting or orphan handling; GET fails signature verification and POST still credits.
	unsignedBypassSigned, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_BYPASS_1",
		"out_trade_no": "EPY_REAL_NOT_TEST_1",
		"type":         "alipay",
		"money":        "1.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	bq := url.Values{}
	for k, v := range unsignedBypassSigned {
		bq.Set(k, v)
	}
	bq.Set("adty_test", "1")
	wb := httptest.NewRecorder()
	cb, _ := gin.CreateTestContext(wb)
	cb.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+bq.Encode(), nil)
	cb.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(cb)
	assert.Equal(t, "fail", wb.Body.String())

	// P3-1 HPP defense: duplicate parameter keys in GET query or POST form are rejected outright.
	seedPendingTopup(t, db, 52, "EPY_HPP_1", model.PaymentProviderAdtyEpay, "alipay", "wallet_topup",
		decimal.NewFromInt(10), decimal.Zero, decimal.NewFromInt(70), "CNY", now+600, channel.Id, "", "https://pay.example.com/p")
	hppSigned, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_HPP_1",
		"out_trade_no": "EPY_HPP_1",
		"type":         "alipay",
		"money":        "70.00",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	hppQ := url.Values{}
	for k, v := range hppSigned {
		hppQ.Set(k, v)
	}
	hppQ.Add("money", "0.01") // duplicate key
	whpp := httptest.NewRecorder()
	chpp, _ := gin.CreateTestContext(whpp)
	chpp.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+hppQ.Encode(), nil)
	chpp.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(chpp)
	assert.Equal(t, "fail", whpp.Body.String())

	whppPost := httptest.NewRecorder()
	chppPost, _ := gin.CreateTestContext(whppPost)
	chppPost.Request = httptest.NewRequest(http.MethodPost, "/api/user/epay/notify/"+strconv.Itoa(channel.Id), strings.NewReader(hppQ.Encode()))
	chppPost.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	chppPost.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
	AdtyEpayNotify(chppPost)
	assert.Equal(t, "fail", whppPost.Body.String())

	var hppOrder model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_HPP_1").First(&hppOrder).Error)
	assert.Equal(t, common.TopUpStatusPending, hppOrder.Status)

	// P3-1 deterministic orphan EventID: re-delivering a verified mismatched callback reuses one orphan row.
	mismatch1, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_MISMATCH_DET",
		"out_trade_no": "EPY_HPP_1",
		"type":         "alipay",
		"money":        "1.00",
		"name":         "attempt-1",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	mismatch2, err := service.EpaySignChannelParams(channel, map[string]string{
		"trade_no":     "GW_MISMATCH_DET",
		"out_trade_no": "EPY_HPP_1",
		"type":         "alipay",
		"money":        "1.00",
		"name":         "attempt-2",
		"trade_status": "TRADE_SUCCESS",
	})
	require.NoError(t, err)
	for _, payloadMap := range []map[string]string{mismatch1, mismatch2} {
		mq := url.Values{}
		for k, v := range payloadMap {
			mq.Set(k, v)
		}
		wm := httptest.NewRecorder()
		cm, _ := gin.CreateTestContext(wm)
		cm.Request = httptest.NewRequest(http.MethodGet, "/api/user/epay/notify/"+strconv.Itoa(channel.Id)+"?"+mq.Encode(), nil)
		cm.Params = gin.Params{{Key: "channelId", Value: strconv.Itoa(channel.Id)}}
		AdtyEpayNotify(cm)
		assert.Equal(t, "success", wm.Body.String())
	}
	var detOrphans []model.PaymentOrphanEvent
	require.NoError(t, db.Where("reference_id = ?", "EPY_HPP_1").Find(&detOrphans).Error)
	require.Len(t, detOrphans, 1)
	assert.Equal(t, "epay-callback:"+strconv.Itoa(channel.Id)+":EPY_HPP_1:GW_MISMATCH_DET", detOrphans[0].EventID)
}

func TestRequestAdtyEpayPayAutoPickDailyLimitFallbackAndOwnerMarginQuotaBypass(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	now := time.Now().Unix()

	require.NoError(t, db.Create(&model.Option{
		Key:   adty_setting.EpaySettingKeyChannelTimeout,
		Value: "5",
	}).Error)
	require.NoError(t, db.Create(&model.Option{
		Key:   adty_setting.EpaySettingKeyTotalTimeout,
		Value: "15",
	}).Error)

	seedTestPaymentScenes(t, db)

	ch1 := &model.AdtyEpayChannel{
		Name:        "Ch1-Full",
		GatewayURL:  "https://ch1.example.com",
		MerchantId:  "1001",
		MerchantKey: "k1",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeSubmit,
		Priority:    100,
		Weight:      1,
		Status:      model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{
			Method:        "alipay",
			TypeCode:      "alipay",
			DailyLimitCNY: decimal.NewFromInt(100),
			DisplayName:   "Alipay-1",
			Enabled:       true,
		}},
	}
	ch2 := &model.AdtyEpayChannel{
		Name:        "Ch2-Open",
		GatewayURL:  "https://ch2.example.com",
		MerchantId:  "1002",
		MerchantKey: "k2",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeSubmit,
		Priority:    50,
		Weight:      1,
		Status:      model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{
			Method:        "alipay",
			TypeCode:      "alipay",
			DailyLimitCNY: decimal.NewFromInt(1000),
			DisplayName:   "Alipay-2",
			Enabled:       true,
		}},
	}
	require.NoError(t, db.Create(ch1).Error)
	require.NoError(t, db.Create(ch2).Error)

	// Fill ch1's daily room with an unexpired pending order of 80 CNY (room left = 20 CNY, order is 70 CNY).
	// Even if PickAdtyEpayChannel returned ch1 in a race, RequestAdtyEpayPay retries ch2 on ErrAdtyEpayDailyLimit.
	require.NoError(t, db.Create(&model.User{
		Id:       60,
		Username: "buyer60",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}).Error)
	seedPendingTopup(t, db, 999, "EPY_FILL_CH1", model.PaymentProviderAdtyEpay, "alipay", "wallet_topup",
		decimal.NewFromInt(12), decimal.Zero, decimal.NewFromInt(80), "CNY", now+600, ch1.Id, "", "https://ch1.example.com/x")

	t.Run("auto-pick succeeds on ch2 when ch1 daily room is full", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/epay/pay", strings.NewReader(`{"amount":10,"method":"alipay","device":"pc"}`))
		c.Request = c.Request.WithContext(context.Background())
		c.Set("id", 60)
		RequestAdtyEpayPay(c)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Success bool                   `json:"success"`
			Data    model.PaymentOrderView `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.Success, w.Body.String())
		require.NotNil(t, resp.Data.Ext)
		assert.Equal(t, ch2.Id, resp.Data.Ext.ChannelId)
	})

	t.Run("owner_margin_topup skips personal ValidateTopUpQuotaCapacity even at MaxWalletQuota", func(t *testing.T) {
		require.NoError(t, db.Create(&model.User{
			Id:       61,
			Username: "owner61",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Quota:    common.MaxWalletQuota,
		}).Error)
		site := &model.AdtySite{
			Id:          10,
			Subdomain:   "ownersite",
			OwnerUserId: 61,
			Status:      model.AdtySiteStatusActive,
		}
		require.NoError(t, db.Create(site).Error)

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/epay/pay", strings.NewReader(`{"business":"owner_margin_topup","amount":10,"method":"alipay","channel_id":`+strconv.Itoa(ch2.Id)+`}`))
		c.Set("id", 61)
		RequestAdtyEpayPay(c)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp struct {
			Success bool                   `json:"success"`
			Message string                 `json:"message"`
			Data    model.PaymentOrderView `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.Success, w.Body.String())
		require.NotNil(t, resp.Data.Ext)
		assert.Equal(t, model.AdtyBusinessOwnerMarginTopup, resp.Data.Ext.Business)
	})
}

// An owner margin top-up may be created and credited while the site is in its close notice period (the
// service allows active and closing), so reading the order back must keep its checkout details then.
// Only a closed site, someone else's site, or an owner mismatch strips them.
func TestPendingOwnerMarginOrderKeepsCheckoutDuringCloseNotice(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	owner := model.User{Username: "margin_notice_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	other := model.User{Username: "margin_notice_other", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&other).Error)

	cases := []struct {
		name      string
		status    string
		siteOwner int
		readBy    int
		wantKept  bool
	}{
		{"active site", model.AdtySiteStatusActive, owner.Id, owner.Id, true},
		{"site in its close notice period", model.AdtySiteStatusClosing, owner.Id, owner.Id, true},
		{"closed site", model.AdtySiteStatusClosed, owner.Id, owner.Id, false},
		{"another user reads it", model.AdtySiteStatusClosing, owner.Id, other.Id, false},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			site := model.AdtySite{OwnerUserId: tc.siteOwner, Status: tc.status, Subdomain: "marginnotice" + strconv.Itoa(i)}
			require.NoError(t, db.Create(&site).Error)
			view := &model.PaymentOrderView{Status: common.TopUpStatusPending, Ext: &model.PaymentOrder{
				TradeNo: "MN" + strconv.Itoa(i), Business: model.AdtyBusinessOwnerMarginTopup, SiteId: site.Id, SiteOwnerUserId: tc.siteOwner,
				ExpireAt: time.Now().Add(time.Hour).Unix(), PayURL: "https://pay.example/checkout", QRCode: "qr", PayAddress: "addr",
			}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/topup/order", nil)
			c.Set("id", tc.readBy)

			sanitizePendingAdtyTopUpView(c, view, false)

			if tc.wantKept {
				assert.Equal(t, "https://pay.example/checkout", view.Ext.PayURL)
				assert.Equal(t, "qr", view.Ext.QRCode)
			} else {
				assert.Empty(t, view.Ext.PayURL)
				assert.Empty(t, view.Ext.QRCode)
				assert.Empty(t, view.Ext.PayAddress)
			}
		})
	}
}

func TestEpayCallbackRequiresUniqueWellFormedFields(t *testing.T) {
	for _, tc := range []struct {
		method, query, body string
		want                map[string]string
	}{
		{"GET", "label=example", "", map[string]string{"label": "example"}},
		{"POST", "marker=1", "label=example", map[string]string{"label": "example"}},
		{"POST", "label=example", "", map[string]string{"label": "example"}},
		{"POST", "label=a", "label=b", nil},
		{"POST", "marker=a&marker=b", "label=c", nil},
		{"POST", "marker=1", "label=a&label=b", nil},
		{"POST", "marker=1", "label=%zz", nil},
		{"GET", "label=%zz&marker=1", "", nil},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(tc.method, "/?"+tc.query, strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		got, ok := adtyEpayCallbackParams(c)
		require.Equal(t, tc.want != nil, ok)
		require.Equal(t, tc.want, got)
	}
}
