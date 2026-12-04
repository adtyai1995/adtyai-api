package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setTestBEpusdtConfig(t *testing.T, enabled bool, baseURL, secret string, tradeTypes []string) {
	t.Helper()
	prev := setting.GetBEpusdtSetting()
	apply := func(en bool, base, sec string, chains []string) {
		rawChains, err := common.Marshal(chains)
		require.NoError(t, err)
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			setting.BEpusdtOptionKeyEnabled:    strconv.FormatBool(en),
			setting.BEpusdtOptionKeyBaseURL:    base,
			setting.BEpusdtOptionKeySecret:     sec,
			setting.BEpusdtOptionKeyTradeTypes: string(rawChains),
		}))
	}
	apply(enabled, baseURL, secret, tradeTypes)
	t.Cleanup(func() {
		apply(prev.Enabled, prev.BaseURL, prev.Secret, prev.TradeTypes)
	})
}

func TestCreateBEpusdtOrderContextVerifyOrderAndTimeoutBounds(t *testing.T) {
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	var lastTimeout float64
	var respData map[string]any
	infoMethod := AdtyMethodUSDTTRC20

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/pay/info" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "data": map[string]any{
				"trade_id": "TR1001", "order_id": "EPU20261126001", "status": 1,
				"trade_type": infoMethod, "fiat": "USD", "money": "10",
				"actual_amount": "10.0001", "token": "TReceiverAddr1",
			}})
			return
		}
		require.Equal(t, "/api/v1/order/create-transaction", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var reqMap map[string]any
		require.NoError(t, json.Unmarshal(body, &reqMap))
		lastTimeout, _ = reqMap["timeout"].(float64)

		w.Header().Set("Content-Type", "application/json")
		raw, err := json.Marshal(map[string]any{
			"status_code": 200,
			"message":     "success",
			"data":        respData,
		})
		require.NoError(t, err)
		_, _ = w.Write(raw)
	}))
	defer server.Close()

	origClient := bepusdtHTTPClient
	bepusdtHTTPClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() { bepusdtHTTPClient = origClient })

	setTestBEpusdtConfig(t, true, server.URL, "test-secret", []string{AdtyMethodUSDTTRC20, AdtyMethodUSDTBEP20})

	baseReq := BEpusdtCreateRequest{
		VerifyOrder: true,
		OrderID:     "EPU20261126001",
		AmountUSD:   decimal.RequireFromString("10"),
		TradeType:   AdtyMethodUSDTTRC20,
		NotifyURL:   "https://shop.example.com/api/user/bepusdt/notify",
		RedirectURL: "https://shop.example.com/wallet",
		Timeout:     600,
	}

	t.Run("VerifyOrder accepts v1.23 response omitting trade_type and fiat", func(t *testing.T) {
		respData = map[string]any{
			"order_id":        "EPU20261126001",
			"amount":          10,
			"trade_id":        "TR1001",
			"actual_amount":   "10.0001",
			"token":           "TReceiverAddr1",
			"expiration_time": 600,
			"payment_url":     "https://pay.example.com/pay/TR1001",
		}
		order, err := CreateBEpusdtOrderContext(context.Background(), baseReq)
		require.NoError(t, err)
		assert.Equal(t, "TR1001", order.TradeId)
		assert.Equal(t, "TReceiverAddr1", order.Address)
		assert.True(t, order.ActualAmount.Equal(decimal.RequireFromString("10.0001")))
		assert.Equal(t, float64(600), lastTimeout)
		infoMethod = AdtyMethodUSDTBEP20
		_, err = CreateBEpusdtOrderContext(context.Background(), baseReq)
		require.Error(t, err)
		infoMethod = AdtyMethodUSDTTRC20
	})

	t.Run("VerifyOrder rejects mismatched non-empty trade_type or fiat", func(t *testing.T) {
		respData = map[string]any{
			"order_id":      "EPU20261126001",
			"trade_type":    AdtyMethodUSDTBEP20,
			"fiat":          "USD",
			"amount":        10,
			"trade_id":      "TR1002",
			"actual_amount": "10.0001",
			"token":         "TReceiverAddr1",
		}
		_, err := CreateBEpusdtOrderContext(context.Background(), baseReq)
		require.Error(t, err)

		respData["trade_type"] = AdtyMethodUSDTTRC20
		respData["fiat"] = "CNY"
		_, err = CreateBEpusdtOrderContext(context.Background(), baseReq)
		require.Error(t, err)
	})

	t.Run("timeout clamps below 180 to default 900 and above 3600 to 3600", func(t *testing.T) {
		respData = map[string]any{
			"order_id":      "EPU20261126001",
			"trade_type":    AdtyMethodUSDTTRC20,
			"fiat":          "USD",
			"amount":        10,
			"trade_id":      "TR1003",
			"actual_amount": "10.0001",
			"token":         "TReceiverAddr1",
		}
		lowReq := baseReq
		lowReq.Timeout = 120
		_, err := CreateBEpusdtOrder(lowReq)
		require.NoError(t, err)
		assert.Equal(t, float64(bepusdtTimeoutSeconds), lastTimeout)

		highReq := baseReq
		highReq.Timeout = 7200
		_, err = CreateBEpusdtOrderContext(context.Background(), highReq)
		require.NoError(t, err)
		assert.Equal(t, float64(3600), lastTimeout)
	})

	t.Run("CreateBEpusdtOrderContext honors canceled caller context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := CreateBEpusdtOrderContext(ctx, baseReq)
		require.Error(t, err)
	})

	t.Run("CreateBEpusdtOrderContext enforces actual_amount floor and ceiling", func(t *testing.T) {
		for _, badActual := range []string{"0.01", "9.9999", "20.0001", "999"} {
			respData = map[string]any{
				"order_id":        "EPU20261126001",
				"trade_type":      AdtyMethodUSDTTRC20,
				"fiat":            "USD",
				"amount":          10,
				"trade_id":        "TR_BAD_" + badActual,
				"actual_amount":   badActual,
				"token":           "TReceiverAddr1",
				"expiration_time": 600,
			}
			_, err := CreateBEpusdtOrderContext(context.Background(), baseReq)
			require.Error(t, err, "expected actual_amount=%s to be rejected", badActual)
			assert.Contains(t, err.Error(), "out-of-range actual_amount")
		}
		for _, okActual := range []string{"10", "20"} {
			respData = map[string]any{
				"order_id":        "EPU20261126001",
				"trade_type":      AdtyMethodUSDTTRC20,
				"fiat":            "USD",
				"amount":          10,
				"trade_id":        "TR_OK_" + okActual,
				"actual_amount":   okActual,
				"token":           "TReceiverAddr1",
				"expiration_time": 600,
			}
			order, err := CreateBEpusdtOrderContext(context.Background(), baseReq)
			require.NoError(t, err, "expected boundary actual_amount=%s to be accepted", okActual)
			assert.True(t, order.ActualAmount.Equal(decimal.RequireFromString(okActual)))
		}
	})
}

func TestBEpusdtPaymentDetectedIgnoresNegatedPhrases(t *testing.T) {
	for _, msg := range []string{
		"order is unpaid",
		"order is not paid",
		"not yet paid",
		"unpaid order cannot be processed",
		"no transfer found",
		"订单未支付",
		"用户未转账",
		"没有转账记录",
	} {
		assert.False(t, bepusdtPaymentDetected(BEpusdtGatewayError{StatusCode: 400, Message: msg}), "should not match: %q", msg)
	}
	for _, msg := range []string{
		"order already paid",
		"payment paid",
		"transfer detected on chain",
		"订单已支付",
		"检测到转账",
		"支付成功",
	} {
		assert.True(t, bepusdtPaymentDetected(BEpusdtGatewayError{StatusCode: 400, Message: msg}), "should match: %q", msg)
	}
}

func TestCancelBEpusdtOrderDecoupledFromEnabledAndStatusFallback(t *testing.T) {
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	var infoStatus atomic.Int32
	var cancelMsg atomic.Value
	cancelMsg.Store("当前订单(TR900)状态不允许取消")

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/order/cancel-transaction":
			msg := cancelMsg.Load().(string)
			if msg == "" {
				_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{}}`))
				return
			}
			raw, _ := json.Marshal(map[string]any{"status_code": 400, "message": msg})
			_, _ = w.Write(raw)
		case "/api/v1/pay/info":
			st := int(infoStatus.Load())
			raw, _ := json.Marshal(map[string]any{
				"status_code": 200,
				"message":     "success",
				"data": map[string]any{
					"trade_id": "TR900",
					"status":   st,
				},
			})
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsServer.Close()

	origClient := bepusdtHTTPClient
	bepusdtHTTPClient = func() *http.Client { return tlsServer.Client() }
	t.Cleanup(func() { bepusdtHTTPClient = origClient })

	// Explicitly disable new checkouts: CancelBEpusdtOrder must STILL work.
	setTestBEpusdtConfig(t, false, tlsServer.URL, "cancel-secret", []string{AdtyMethodUSDTTRC20})

	t.Run("cancel succeeds even when cfg.Enabled is false", func(t *testing.T) {
		cancelMsg.Store("")
		require.NoError(t, CancelBEpusdtOrder("TR900"))
	})

	t.Run("status disallows cancel resolves via verified HTTPS /api/v1/pay/info", func(t *testing.T) {
		cancelMsg.Store("当前订单(TR900)状态不允许取消")

		for _, paidStatus := range []int32{2, 5} {
			infoStatus.Store(paidStatus)
			err := CancelBEpusdtOrder("TR900")
			require.ErrorIs(t, err, ErrAdtyPaymentDetected, "remote status %d must return ErrAdtyPaymentDetected", paidStatus)
		}

		for _, terminalUnpaid := range []int32{3, 4, 6} {
			infoStatus.Store(terminalUnpaid)
			require.NoError(t, CancelBEpusdtOrder("TR900"), "remote status %d must return nil", terminalUnpaid)
		}

		// Remote status 1 (still waiting) fails closed.
		infoStatus.Store(1)
		err := CancelBEpusdtOrder("TR900")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrAdtyPaymentDetected)

		// Uppercase HTTPS scheme is accepted consistently via fetchBEpusdtPayInfo.
		upperURL := "HTTPS" + tlsServer.URL[len("https"):]
		setTestBEpusdtConfig(t, false, upperURL, "cancel-secret", []string{AdtyMethodUSDTTRC20})
		infoStatus.Store(4)
		require.NoError(t, CancelBEpusdtOrder("TR900"))
		setTestBEpusdtConfig(t, false, tlsServer.URL, "cancel-secret", []string{AdtyMethodUSDTTRC20})
	})

	t.Run("plain HTTP gateway fails closed on status disallows cancel without trusting unsigned pay/info", func(t *testing.T) {
		var infoCalled atomic.Bool
		httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/pay/info" {
				infoCalled.Store(true)
				_, _ = w.Write([]byte(`{"status_code":200,"data":{"trade_id":"TR900","status":4}}`))
				return
			}
			_, _ = w.Write([]byte(`{"status_code":400,"message":"当前订单(TR900)状态不允许取消"}`))
		}))
		defer httpServer.Close()

		bepusdtHTTPClient = func() *http.Client { return httpServer.Client() }
		setTestBEpusdtConfig(t, false, httpServer.URL, "cancel-secret", []string{AdtyMethodUSDTTRC20})

		err := CancelBEpusdtOrder("TR900")
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrAdtyPaymentDetected)
		assert.False(t, infoCalled.Load(), "must not query unsigned HTTP /api/v1/pay/info")
	})

	t.Run("CreateBEpusdtOrderContext still requires cfg.Enabled=true", func(t *testing.T) {
		setTestBEpusdtConfig(t, false, tlsServer.URL, "cancel-secret", []string{AdtyMethodUSDTTRC20})
		_, err := CreateBEpusdtOrderContext(context.Background(), BEpusdtCreateRequest{
			OrderID:   "EPU_DISABLED",
			AmountUSD: decimal.NewFromInt(10),
			TradeType: AdtyMethodUSDTTRC20,
		})
		require.ErrorIs(t, err, errBEpusdtNotConfigured)
	})
}

// BEpusdt 的取消接口在查不到订单时也会回「订单不存在」（官方实现里数据库读取失败同样表现为查不到），
// 所以这类文案只能算一面之词：必须再经 /api/v1/pay/info 核到终态 3/4/6 才算确认未付。
func TestCancelBEpusdtOrderGatewayAbsentMessageRequiresPayInfoConfirmation(t *testing.T) {
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	var infoStatus atomic.Int32
	var infoFails atomic.Bool
	var infoCalls atomic.Int32
	var cancelMsg atomic.Value

	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/order/cancel-transaction":
			raw, _ := json.Marshal(map[string]any{"status_code": 400, "message": cancelMsg.Load().(string)})
			_, _ = w.Write(raw)
		case "/api/v1/pay/info":
			infoCalls.Add(1)
			if infoFails.Load() {
				_, _ = w.Write([]byte(`{"status_code":400,"message":"order not found"}`))
				return
			}
			raw, _ := json.Marshal(map[string]any{
				"status_code": 200,
				"message":     "success",
				"data":        map[string]any{"trade_id": "TR901", "status": int(infoStatus.Load())},
			})
			_, _ = w.Write(raw)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsServer.Close()

	origClient := bepusdtHTTPClient
	bepusdtHTTPClient = func() *http.Client { return tlsServer.Client() }
	t.Cleanup(func() { bepusdtHTTPClient = origClient })
	setTestBEpusdtConfig(t, true, tlsServer.URL, "cancel-secret", []string{AdtyMethodUSDTTRC20})

	for _, msg := range []string{"订单不存在", "order not found", "订单已关闭", "order closed", "order expired", "already canceled"} {
		cancelMsg.Store(msg)

		for _, terminalUnpaid := range []int32{3, 4, 6} {
			infoFails.Store(false)
			infoStatus.Store(terminalUnpaid)
			infoCalls.Store(0)
			require.NoError(t, CancelBEpusdtOrder("TR901"), "msg %q status %d is a confirmed unpaid terminal state", msg, terminalUnpaid)
			assert.EqualValues(t, 1, infoCalls.Load(), "msg %q must be confirmed through pay/info", msg)
		}

		for _, paidStatus := range []int32{2, 5} {
			infoFails.Store(false)
			infoStatus.Store(paidStatus)
			err := CancelBEpusdtOrder("TR901")
			require.ErrorIs(t, err, ErrAdtyPaymentDetected, "msg %q status %d must keep the order pending", msg, paidStatus)
		}

		// Still waiting (1) or gateway cannot answer: unknown state, keep the reserve.
		infoFails.Store(false)
		infoStatus.Store(1)
		err := CancelBEpusdtOrder("TR901")
		require.Error(t, err, "msg %q with status 1 must fail closed", msg)
		assert.NotErrorIs(t, err, ErrAdtyPaymentDetected)

		infoFails.Store(true)
		err = CancelBEpusdtOrder("TR901")
		require.Error(t, err, "msg %q with failing pay/info must fail closed", msg)
		assert.NotErrorIs(t, err, ErrAdtyPaymentDetected)
	}
}

func TestBEpusdtDefaultClientEnforcesTimeoutSSRFAndHTTPS(t *testing.T) {
	client := defaultBEpusdtHTTPClient()
	require.NotNil(t, client)
	assert.Greater(t, client.Timeout, time.Duration(0))
	require.NotNil(t, client.CheckRedirect)
	assert.ErrorIs(t, client.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse)

	for _, badURL := range []string{
		"http://pay.example.com",
		"https://127.0.0.1:8443",
		"https://169.254.169.254",
		"https://10.0.0.5",
	} {
		setTestBEpusdtConfig(t, true, badURL, "prod-secret", []string{AdtyMethodUSDTTRC20})
		_, err := CreateBEpusdtOrderContext(context.Background(), BEpusdtCreateRequest{
			OrderID:   "EPU_SSRF_BLOCK",
			AmountUSD: decimal.NewFromInt(10),
			TradeType: AdtyMethodUSDTTRC20,
		})
		require.Error(t, err, "expected production default client to reject %s", badURL)
	}
}

func TestNormalizeBEpusdtPaymentURLUpgradesSameOriginHTTPToHTTPS(t *testing.T) {
	assert.Equal(t,
		"https://pay.example.com/pay/checkout-counter/TR1",
		normalizeBEpusdtPaymentURL("http://pay.example.com/pay/checkout-counter/TR1", "https://pay.example.com"),
	)
	assert.Equal(t,
		"https://pay.example.com/sub/pay/checkout-counter/TR1",
		normalizeBEpusdtPaymentURL("http://pay.example.com/sub/pay/checkout-counter/TR1", "https://pay.example.com/sub"),
	)
	// Different host is left untouched.
	assert.Equal(t,
		"http://other.example.com/pay/TR1",
		normalizeBEpusdtPaymentURL("http://other.example.com/pay/TR1", "https://pay.example.com"),
	)
}
