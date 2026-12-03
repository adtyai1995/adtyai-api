package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R7_P1_02_TeamEpayConcurrentChannelEditPreservesPendingAndGatewayID(t *testing.T) {
	db := setupTeamPayLifecycleTestDB(t)

	leader := &model.User{
		Id:       201,
		Username: "r7_team_leader",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		SiteId:   0,
	}
	require.NoError(t, db.Create(leader).Error)
	team := &model.AdtyTeam{
		Id:           20,
		Name:         "R7 Concurrent Edit Team",
		LeaderUserId: leader.Id,
		SiteId:       0,
		Status:       model.AdtyTeamStatusActive,
	}
	require.NoError(t, db.Create(team).Error)

	var channelID int
	oldClient := adtyEpayHTTPClient
	t.Cleanup(func() { adtyEpayHTTPClient = oldClient })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Simulate Root disabling the Epay channel concurrently while the gateway creates the remote order.
		require.NoError(t, db.Model(&model.AdtyEpayChannel{}).Where("id = ?", channelID).
			Update("status", model.AdtyEpayStatusDisabled).Error)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"trade_no":"EPAY-GW-R7-777","payurl":"https://epay.example/pay/777"}`))
	}))
	defer srv.Close()
	adtyEpayHTTPClient = func() *http.Client { return srv.Client() }

	ch := &model.AdtyEpayChannel{
		Name:        "R7-Epay-API",
		GatewayURL:  srv.URL,
		MerchantId:  "1001",
		MerchantKey: "secret-r7",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(ch).Error)
	channelID = ch.Id

	now := time.Now().Unix()
	order := &model.PaymentOrder{
		TradeNo:              "TTEP_R7_CONCURRENT_EDIT",
		UserId:               leader.Id,
		SiteId:               0,
		TeamId:               team.Id,
		Business:             model.AdtyBusinessTeamTopup,
		Provider:             model.PaymentProviderAdtyEpay,
		Method:               "alipay",
		ChannelId:            ch.Id,
		ChannelConfigVersion: ch.ConfigVersion,
		FaceUSD:              decimal.NewFromInt(10),
		PayCurrency:          "CNY",
		PayAmount:            decimal.NewFromInt(72),
		CreditQuota:          int64(10 * common.QuotaPerUnit),
		Status:               common.TopUpStatusPending,
		CheckoutStage:        "local",
		CreatedAt:            now,
		ExpireAt:             now + 600,
	}
	require.NoError(t, db.Create(order).Error)

	_, err := ResumeAdtyTeamTopupPayment(leader.Id, team.Id, order.TradeNo, "127.0.0.1", "pc")
	require.ErrorIs(t, err, ErrAdtyEpayChosenChannelUnavailable)

	var reloaded model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&reloaded).Error)
	assert.Equal(t, common.TopUpStatusPending, reloaded.Status, "concurrent channel edit must NEVER auto-fail an in-flight pending Epay order")
	assert.NotEqual(t, "ready", reloaded.CheckoutStage, "stale checkout link must not be exposed as ready")
	assert.Equal(t, "EPAY-GW-R7-777", reloaded.GatewayTradeId, "remote gateway_trade_id must be preserved for reconciliation")
}

func TestModeF_R7_P2_01_ExecuteBEpusdtPaymentDetectedReturnsGatewayIdentityAndRecovers(t *testing.T) {
	db := setupTeamPayLifecycleTestDB(t)
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))

	leader := &model.User{
		Id:       202,
		Username: "r7_bepusdt_leader",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		SiteId:   0,
	}
	require.NoError(t, db.Create(leader).Error)
	team := &model.AdtyTeam{
		Id:           21,
		Name:         "R7 BEpusdt Recovery Team",
		LeaderUserId: leader.Id,
		SiteId:       0,
		Status:       model.AdtyTeamStatusActive,
	}
	require.NoError(t, db.Create(team).Error)

	const (
		tradeNo    = "TTBP_R7_DETECTED_01"
		gwTradeID  = "BP-DETECTED-888"
		payAddress = "TTestAddr1234567890123456789012345"
	)

	origClient := bepusdtHTTPClient
	t.Cleanup(func() { bepusdtHTTPClient = origClient })
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/order/create-transaction":
			raw, _ := json.Marshal(map[string]any{
				"status_code": 200,
				"message":     "success",
				"data": map[string]any{
					"order_id":        tradeNo,
					"trade_id":        gwTradeID,
					"trade_type":      AdtyMethodUSDTTRC20,
					"fiat":            "USD",
					"amount":          "10.00",
					"actual_amount":   "10.01",
					"token":           payAddress,
					"expiration_time": 600,
					"payment_url":     "https://bepusdt.example/pay/" + gwTradeID,
					"status":          2,
				},
			})
			_, _ = w.Write(raw)
		case "/api/v1/pay/info":
			raw, _ := json.Marshal(map[string]any{
				"status_code": 200,
				"message":     "success",
				"data": map[string]any{
					"trade_id":      gwTradeID,
					"order_id":      tradeNo,
					"trade_type":    AdtyMethodUSDTTRC20,
					"status":        2,
					"money":         "10.00",
					"actual_amount": "10.01",
					"token":         payAddress,
					"fiat":          "USD",
				},
			})
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsSrv.Close()
	bepusdtHTTPClient = func() *http.Client { return tlsSrv.Client() }
	setServiceTestBEpusdt(t, true, tlsSrv.URL, "bep-secret-r7", []string{AdtyMethodUSDTTRC20})

	now := time.Now().Unix()
	order := &model.PaymentOrder{
		TradeNo:         tradeNo,
		UserId:          leader.Id,
		SiteId:          0,
		TeamId:          team.Id,
		Business:        model.AdtyBusinessTeamTopup,
		Provider:        model.PaymentProviderAdtyBEpusdt,
		Method:          AdtyMethodUSDTTRC20,
		FaceUSD:         decimal.NewFromInt(10),
		TopupGroupRatio: decimal.NewFromInt(1),
		PayCurrency:     "USDT",
		PayAmount:       decimal.NewFromInt(10),
		CreditQuota:     int64(10 * common.QuotaPerUnit),
		Status:          common.TopUpStatusPending,
		CheckoutStage:   "submitting",
		CreatedAt:       now,
		ExpireAt:        now + 600,
	}
	require.NoError(t, db.Create(order).Error)

	// ResumeAdtyTeamTopupPayment hits ErrAdtyPaymentDetected, persists gateway identity,
	// queries /api/v1/pay/info, and credits the team order without ErrPaymentMethodMismatch or bogus orphans.
	recovered, err := ResumeAdtyTeamTopupPayment(leader.Id, team.Id, tradeNo, "127.0.0.1", "pc")
	require.NoError(t, err)
	require.NotNil(t, recovered)
	assert.Equal(t, common.TopUpStatusSuccess, recovered.Status)
	assert.Equal(t, gwTradeID, recovered.GatewayTradeId)
	assert.Equal(t, payAddress, recovered.PayAddress)

	var orphanCount int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("reference_id = ?", tradeNo).Count(&orphanCount).Error)
	assert.Equal(t, int64(0), orphanCount, "no bogus conflict orphan may be created on detected payment recovery")
}
