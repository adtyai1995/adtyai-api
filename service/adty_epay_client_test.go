package service

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEpayRSACreateRejectsUnauthenticatedBusinessErrors(t *testing.T) {
	fixedNow := time.Unix(1764000000, 0)
	setFixedEpayClock(t, fixedNow)
	merchantKeys := generateTestRSAKeyPair(t)
	platformKeys := generateTestRSAKeyPair(t)
	const message = "payment method not enabled"
	for _, tc := range []struct {
		name, merchant                       string
		tls, signed, stale, corrupt, trusted bool
	}{
		{name: "unsigned_http"},
		{name: "signed_http", signed: true, trusted: true},
		{name: "expired_http", signed: true, stale: true},
		{name: "corrupt_http", signed: true, corrupt: true},
		{name: "other_merchant_http", signed: true, merchant: "another-merchant"},
		{name: "unsigned_https", tls: true, trusted: true},
		{name: "corrupt_https", tls: true, signed: true, corrupt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{"code": -1, "msg": message}
			if tc.merchant != "" {
				payload["pid"] = tc.merchant
			}
			raw, err := common.Marshal(payload)
			require.NoError(t, err)
			if tc.signed {
				signedAt := fixedNow
				if tc.stale {
					signedAt = signedAt.Add(-EpayTimestampTolerance - time.Second)
				}
				raw = signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, signedAt, payload)
				if tc.corrupt {
					require.NoError(t, common.Unmarshal(raw, &payload))
					payload["msg"] = message + " tampered"
					raw, err = common.Marshal(payload)
					require.NoError(t, err)
				}
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(raw)
			})
			var server *httptest.Server
			if tc.tls {
				server = httptest.NewTLSServer(handler)
			} else {
				server = httptest.NewServer(handler)
			}
			defer server.Close()
			previousClient := adtyEpayHTTPClient
			adtyEpayHTTPClient = server.Client
			t.Cleanup(func() { adtyEpayHTTPClient = previousClient })
			channel := &model.AdtyEpayChannel{
				GatewayURL: server.URL, MerchantId: "merchant-1", SignType: model.AdtyEpaySignTypeRSA,
				MerchantPrivateKey: merchantKeys.pkcs8PEM, PlatformPublicKey: platformKeys.pkixPEM,
				OrderMode: model.AdtyEpayOrderModeAPI,
			}
			_, err = CreateAdtyEpayOrder(context.Background(), channel,
				&model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true},
				AdtyEpayCreateRequest{TradeNo: "test-business-error", MoneyCNY: decimal.NewFromInt(1)})
			require.Error(t, err)
			var businessError *epayRSAAPIError
			assert.Equal(t, tc.trusted, errors.As(err, &businessError), "only authenticated business messages may trigger persistent payment-method changes")
			if tc.trusted {
				assert.Contains(t, err.Error(), message)
			} else {
				assert.NotContains(t, err.Error(), message, "untrusted response text must not reach the controller's automatic-disable classifier")
			}
		})
	}
}

func signEpayPlatformPayloadForClientTest(t *testing.T, platformPrivPEM string, now time.Time, payload map[string]any) []byte {
	t.Helper()
	payload["timestamp"] = strconv.FormatInt(now.Unix(), 10)
	stringFields := make(map[string]string, len(payload))
	for k, v := range payload {
		switch val := v.(type) {
		case string:
			stringFields[k] = val
		case int:
			stringFields[k] = strconv.Itoa(val)
		}
	}
	content, err := epayRSASignContent(stringFields, true)
	require.NoError(t, err)
	priv, err := ParseEpayRSAPrivateKey(platformPrivPEM)
	require.NoError(t, err)
	digest := sha256.Sum256([]byte(content))
	sigBytes, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
	require.NoError(t, err)
	payload["sign"] = base64.StdEncoding.EncodeToString(sigBytes)
	payload["sign_type"] = "RSA"
	raw, err := common.Marshal(payload)
	require.NoError(t, err)
	return raw
}

func TestCreateAdtyEpayOrderRSAHtmlFallbackToJump(t *testing.T) {
	fixedNow := time.Unix(1764000000, 0)
	setFixedEpayClock(t, fixedNow)

	merchantKeys := generateTestRSAKeyPair(t)
	platformKeys := generateTestRSAKeyPair(t)

	var methodsSeen []string
	var outTradeNos []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/pay/create", r.URL.Path)
		require.NoError(t, r.ParseForm())
		methodParam := r.PostForm.Get("method")
		methodsSeen = append(methodsSeen, methodParam)
		outTradeNos = append(outTradeNos, r.PostForm.Get("out_trade_no"))

		w.Header().Set("Content-Type", "application/json")
		if methodParam == "web" {
			_, _ = w.Write(signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
				"code":     0,
				"trade_no": "GW_HTML_1",
				"pay_type": "html",
				"pay_info": "<form action='https://pay.example.com'></form>",
			}))
			return
		}
		_, _ = w.Write(signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
			"code":     0,
			"trade_no": "GW_HTML_1",
			"pay_type": "jump",
			"pay_info": "https://pay.example.com/pay/submit/GW_HTML_1/",
		}))
	}))
	defer server.Close()

	origClient := adtyEpayHTTPClient
	adtyEpayHTTPClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() { adtyEpayHTTPClient = origClient })

	channel := &model.AdtyEpayChannel{
		Id:                 11,
		GatewayURL:         server.URL,
		MerchantId:         "1001",
		SignType:           model.AdtyEpaySignTypeRSA,
		MerchantPrivateKey: merchantKeys.pkcs8Base64,
		PlatformPublicKey:  platformKeys.pkixBase64,
		OrderMode:          model.AdtyEpayOrderModeAPI,
		Status:             model.AdtyEpayStatusEnabled,
	}
	method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}
	req := AdtyEpayCreateRequest{
		TradeNo:   "EPY_HTML_FALLBACK",
		Name:      "Top-up",
		ClientIP:  "127.0.0.1",
		Device:    "pc",
		MoneyCNY:  decimal.RequireFromString("12.00"),
		NotifyURL: "https://shop.example.com/api/user/epay/notify/11",
		ReturnURL: "https://shop.example.com/wallet",
	}

	res, err := CreateAdtyEpayOrder(context.Background(), channel, method, req)
	require.NoError(t, err)
	assert.Equal(t, []string{"web", "jump"}, methodsSeen)
	assert.Equal(t, []string{"EPY_HTML_FALLBACK", "EPY_HTML_FALLBACK"}, outTradeNos)
	assert.Equal(t, "payurl", res.Mode)
	assert.Equal(t, "GW_HTML_1", res.GatewayTradeNo)
	assert.Equal(t, "https://pay.example.com/pay/submit/GW_HTML_1/", res.PayURL)
}

func TestEpayQueryExtendedStatusesAndNumericMD5Fields(t *testing.T) {
	fixedNow := time.Unix(1764000000, 0)
	setFixedEpayClock(t, fixedNow)

	merchantKeys := generateTestRSAKeyPair(t)
	platformKeys := generateTestRSAKeyPair(t)

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/mapi.php":
			// Unquoted numeric trade_no in MD5 create response.
			_, _ = w.Write([]byte(`{"code":1,"trade_no":202611260099,"payurl":"https://pay.example.com/p/99"}`))
		case "/api.php":
			st := r.URL.Query().Get("out_trade_no")
			switch st {
			case "STATUS_2", "STATUS_3", "STATUS_4":
				num := st[len(st)-1:]
				_, _ = w.Write([]byte(`{"code":1,"pid":1001,"trade_no":99887766,"out_trade_no":` + strconv.Quote(st) + `,"type":"alipay","money":"20.00","status":` + num + `}`))
			case "NUM_ID":
				_, _ = w.Write([]byte(`{"code":1,"pid":1001,"trade_no":202611260099,"out_trade_no":1234567890,"type":"alipay","money":"20.00","status":1,"endtime":` + strconv.FormatInt(fixedNow.Unix()+30, 10) + `}`))
			default:
				_, _ = w.Write([]byte(`{"code":1,"pid":1001,"trade_no":"GW9","out_trade_no":"UNKNOWN","type":"alipay","money":"20.00","status":9}`))
			}
		case "/api/pay/query":
			require.NoError(t, r.ParseForm())
			otn := r.PostForm.Get("out_trade_no")
			statusVal := 2
			switch otn {
			case "RSA_STATUS_3":
				statusVal = 3
			case "RSA_STATUS_4":
				statusVal = 4
			case "RSA_STATUS_9":
				statusVal = 9
			}
			_, _ = w.Write(signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
				"code":         0,
				"pid":          "1001",
				"trade_no":     "GW_RSA_ST",
				"out_trade_no": otn,
				"type":         "alipay",
				"money":        "20.00",
				"status":       statusVal,
			}))
		}
	}))
	defer server.Close()

	origClient := adtyEpayHTTPClient
	adtyEpayHTTPClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() { adtyEpayHTTPClient = origClient })

	md5Ch := &model.AdtyEpayChannel{
		Id: 1, GatewayURL: server.URL, MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
	}
	rsaCh := &model.AdtyEpayChannel{
		Id: 2, GatewayURL: server.URL, MerchantId: "1001",
		SignType: model.AdtyEpaySignTypeRSA, MerchantPrivateKey: merchantKeys.pkcs8Base64,
		PlatformPublicKey: platformKeys.pkixBase64, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
	}
	method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}

	t.Run("MD5 create accepts unquoted numeric trade_no", func(t *testing.T) {
		res, err := CreateAdtyEpayOrder(context.Background(), md5Ch, method, AdtyEpayCreateRequest{
			TradeNo: "EPY_NUM", Name: "Test", ClientIP: "127.0.0.1", Device: "pc",
			MoneyCNY: decimal.NewFromInt(20), NotifyURL: "https://shop.example.com/cb",
		})
		require.NoError(t, err)
		assert.Equal(t, "202611260099", res.GatewayTradeNo)
	})

	t.Run("MD5 query handles numeric trade_no/out_trade_no and statuses 2/3/4", func(t *testing.T) {
		qr, err := QueryAdtyEpayOrder(context.Background(), md5Ch, "NUM_ID")
		require.NoError(t, err)
		assert.True(t, qr.Paid)
		assert.False(t, qr.Refunded)
		assert.Equal(t, "1", qr.RawStatus)
		assert.Equal(t, "202611260099", qr.GatewayTradeNo)
		assert.Equal(t, "1234567890", qr.OutTradeNo)
		assert.Equal(t, fixedNow.Unix()+30, qr.PaidAt)

		for _, tc := range []struct {
			outNo    string
			expect   string
			refunded bool
		}{
			{"STATUS_2", "2", true},
			{"STATUS_3", "3", false},
			{"STATUS_4", "4", false},
		} {
			qr, err := QueryAdtyEpayOrder(context.Background(), md5Ch, tc.outNo)
			require.NoError(t, err)
			assert.False(t, qr.Paid)
			assert.Equal(t, tc.refunded, qr.Refunded)
			assert.Equal(t, tc.expect, qr.RawStatus)
			assert.Equal(t, "99887766", qr.GatewayTradeNo)
		}

		_, err = QueryAdtyEpayOrder(context.Background(), md5Ch, "UNKNOWN")
		require.Error(t, err)
	})

	t.Run("RSA query handles statuses 2/3/4 and rejects unknown status 9", func(t *testing.T) {
		for _, tc := range []struct {
			outNo    string
			expect   string
			refunded bool
		}{
			{"RSA_STATUS_2", "2", true},
			{"RSA_STATUS_3", "3", false},
			{"RSA_STATUS_4", "4", false},
		} {
			qr, err := QueryAdtyEpayOrder(context.Background(), rsaCh, tc.outNo)
			require.NoError(t, err)
			assert.False(t, qr.Paid)
			assert.Equal(t, tc.refunded, qr.Refunded)
			assert.Equal(t, tc.expect, qr.RawStatus)
		}

		_, err := QueryAdtyEpayOrder(context.Background(), rsaCh, "RSA_STATUS_9")
		require.Error(t, err)
	})
}

func TestSubmitModeDefaultReturnURLPaidTimeAndRefreshSubmitURL(t *testing.T) {
	fixedNow := time.Unix(1764000000, 0)
	setFixedEpayClock(t, fixedNow)

	origCallback := operation_setting.GetCustomCallbackAddress()
	operation_setting.SetCustomCallbackAddress("https://callback.example.com/")
	t.Cleanup(func() { operation_setting.SetCustomCallbackAddress(origCallback) })

	merchantKeys := generateTestRSAKeyPair(t)
	platformKeys := generateTestRSAKeyPair(t)

	rsaSubmitCh := &model.AdtyEpayChannel{
		Id:                 21,
		GatewayURL:         "https://gateway.example.com",
		MerchantId:         "1001",
		SignType:           model.AdtyEpaySignTypeRSA,
		MerchantPrivateKey: merchantKeys.pkcs8Base64,
		PlatformPublicKey:  platformKeys.pkixBase64,
		OrderMode:          model.AdtyEpayOrderModeSubmit,
		Status:             model.AdtyEpayStatusEnabled,
	}
	md5SubmitCh := &model.AdtyEpayChannel{
		Id:          22,
		GatewayURL:  "https://gateway.example.com",
		MerchantId:  "1001",
		MerchantKey: "secret",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeSubmit,
		Status:      model.AdtyEpayStatusEnabled,
	}
	method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}
	req := AdtyEpayCreateRequest{
		TradeNo:   "EPY_SUBMIT_1",
		Name:      "Top-up",
		Device:    "pc",
		MoneyCNY:  decimal.RequireFromString("10.00"),
		NotifyURL: "https://callback.example.com/api/user/epay/notify/21",
		ReturnURL: "", // intentionally blank
	}

	t.Run("submit mode populates fallback return_url when blank", func(t *testing.T) {
		res, err := CreateAdtyEpayOrder(context.Background(), rsaSubmitCh, method, req)
		require.NoError(t, err)
		parsed, err := url.Parse(res.PayURL)
		require.NoError(t, err)
		assert.Equal(t, "https://callback.example.com/wallet", parsed.Query().Get("return_url"))
	})

	t.Run("AdtyEpayPaidTime uses adtyEpayNow with 60s forward skew tolerance", func(t *testing.T) {
		assert.Equal(t, fixedNow.Unix()+60, AdtyEpayPaidTime(strconv.FormatInt(fixedNow.Unix()+60, 10)))
		assert.Equal(t, int64(0), AdtyEpayPaidTime(strconv.FormatInt(fixedNow.Unix()+61, 10)))
		assert.Equal(t, fixedNow.Unix()+30, AdtyEpayPaidTime(fixedNow.Add(30*time.Second).UTC().Format(time.RFC3339)))
		assert.Equal(t, int64(0), AdtyEpayPaidTime(fixedNow.Add(61*time.Second).UTC().Format(time.RFC3339)))
	})

	t.Run("RefreshAdtyEpaySubmitURL refreshes stale/missing RSA submit URLs and keeps fresh/MD5 URLs", func(t *testing.T) {
		initial, err := CreateAdtyEpayOrder(context.Background(), rsaSubmitCh, method, req)
		require.NoError(t, err)

		// 119s later: still fresh, not refreshed.
		setFixedEpayClock(t, fixedNow.Add(119*time.Second))
		got, refreshed, err := RefreshAdtyEpaySubmitURL(rsaSubmitCh, method, req, initial.PayURL)
		require.NoError(t, err)
		assert.False(t, refreshed)
		assert.Equal(t, initial.PayURL, got)

		// 120s later: stale, re-signed with new timestamp.
		later := fixedNow.Add(120 * time.Second)
		setFixedEpayClock(t, later)
		got, refreshed, err = RefreshAdtyEpaySubmitURL(rsaSubmitCh, method, req, initial.PayURL)
		require.NoError(t, err)
		assert.True(t, refreshed)
		assert.NotEqual(t, initial.PayURL, got)
		parsed, err := url.Parse(got)
		require.NoError(t, err)
		assert.Equal(t, strconv.FormatInt(later.Unix(), 10), parsed.Query().Get("timestamp"))
		queryMap := make(map[string]string, len(parsed.Query()))
		for k, v := range parsed.Query() {
			if len(v) > 0 {
				queryMap[k] = v[0]
			}
		}
		ok, err := EpayVerifyRSA(queryMap, merchantKeys.pkixPEM)
		require.NoError(t, err)
		assert.True(t, ok)

		// Missing timestamp triggers refresh.
		got, refreshed, err = RefreshAdtyEpaySubmitURL(rsaSubmitCh, method, req, "https://gateway.example.com/api/pay/submit?pid=1001")
		require.NoError(t, err)
		assert.True(t, refreshed)
		assert.Contains(t, got, "timestamp=")

		// MD5 submit channel is never refreshed.
		got, refreshed, err = RefreshAdtyEpaySubmitURL(md5SubmitCh, method, req, "https://gateway.example.com/submit.php?pid=1001")
		require.NoError(t, err)
		assert.False(t, refreshed)
		assert.Equal(t, "https://gateway.example.com/submit.php?pid=1001", got)
	})
}

func TestEpayHardeningProbePaidTimeDuplicateFallbackAndMinCNY(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	fixedNow := time.Date(2026, 11, 29, 12, 0, 0, 0, shanghai)
	setFixedEpayClock(t, fixedNow)

	t.Run("C-P1-04 AdtyEpayPaidTime parses native Rainbow Epay datetime formats in business timezone", func(t *testing.T) {
		want := time.Date(2026, 11, 29, 11, 55, 30, 0, shanghai).Unix()
		assert.Equal(t, want, AdtyEpayPaidTime("2026-11-29 11:55:30"))
		assert.Equal(t, want, AdtyEpayPaidTime("2026-11-29T11:55:30"))
		// Forward skew > 60s in native format is still rejected.
		assert.Equal(t, int64(0), AdtyEpayPaidTime("2026-11-29 12:01:05"))
	})

	t.Run("C-P1-03 ProbeAdtyEpayChannel strictly validates protocol code, merchant status, and RSA signature", func(t *testing.T) {
		merchantKeys := generateTestRSAKeyPair(t)
		platformKeys := generateTestRSAKeyPair(t)
		var md5Resp []byte
		var rsaResp []byte

		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api.php" {
				_, _ = w.Write(md5Resp)
				return
			}
			_, _ = w.Write(rsaResp)
		}))
		defer server.Close()
		origClient := adtyEpayHTTPClient
		adtyEpayHTTPClient = func() *http.Client { return server.Client() }
		t.Cleanup(func() { adtyEpayHTTPClient = origClient })

		md5Ch := &model.AdtyEpayChannel{
			Id: 31, GatewayURL: server.URL, MerchantId: "1001", MerchantKey: "sec",
			SignType: model.AdtyEpaySignTypeMD5, ProbeMode: "query", Status: model.AdtyEpayStatusEnabled,
		}
		rsaCh := &model.AdtyEpayChannel{
			Id: 32, GatewayURL: server.URL, MerchantId: "1001",
			SignType: model.AdtyEpaySignTypeRSA, MerchantPrivateKey: merchantKeys.pkcs8Base64,
			PlatformPublicKey: platformKeys.pkixBase64, ProbeMode: "query", Status: model.AdtyEpayStatusEnabled,
		}

		// MD5 code=-1 key error must FAIL probe.
		md5Resp = []byte(`{"code":-1,"msg":"商户密钥错误"}`)
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), md5Ch))
		// MD5 banned merchant (active=0) must FAIL probe.
		md5Resp = []byte(`{"code":1,"pid":1001,"active":0}`)
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), md5Ch))
		// MD5 healthy merchant succeeds.
		md5Resp = []byte(`{"code":1,"pid":1001,"active":1}`)
		require.NoError(t, ProbeAdtyEpayChannel(context.Background(), md5Ch))
		// MD5 order probe accepts explicit order-absent msg but rejects generic -1 errors.
		md5Order := *md5Ch
		md5Order.ProbeMode = "order"
		md5Resp = []byte(`{"code":-1,"msg":"签名错误"}`)
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), &md5Order))
		md5Resp = []byte(`{"code":-1,"msg":"订单不存在"}`)
		require.NoError(t, ProbeAdtyEpayChannel(context.Background(), &md5Order))

		// RSA unsigned code=0 must FAIL probe.
		rsaResp = []byte(`{"code":0,"pid":1001,"status":1}`)
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), rsaCh))
		// RSA signed banned merchant (status=0) must FAIL probe.
		rsaResp = signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
			"code": 0, "pid": "1001", "status": 0,
		})
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), rsaCh))
		// P2-3: RSA signed merchant with pay_status=0 (payment disabled) must FAIL probe.
		rsaResp = signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
			"code": 0, "pid": "1001", "status": 1, "pay_status": 0,
		})
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), rsaCh))
		// RSA signed healthy merchant with pay_status=1 succeeds.
		rsaResp = signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
			"code": 0, "pid": "1001", "status": 1, "pay_status": 1,
		})
		require.NoError(t, ProbeAdtyEpayChannel(context.Background(), rsaCh))
		// RSA order probe rejects non-absent error and accepts order-absent msg.
		rsaOrder := *rsaCh
		rsaOrder.ProbeMode = "order"
		rsaResp = []byte(`{"code":-1,"msg":"商户不存在或已封禁"}`)
		require.Error(t, ProbeAdtyEpayChannel(context.Background(), &rsaOrder))
		rsaResp = []byte(`{"code":-1,"msg":"订单不存在"}`)
		require.NoError(t, ProbeAdtyEpayChannel(context.Background(), &rsaOrder))
	})

	t.Run("C-P2-01 RSA html duplicate-order fallback to signed submit URL and MD5 pid check", func(t *testing.T) {
		merchantKeys := generateTestRSAKeyPair(t)
		platformKeys := generateTestRSAKeyPair(t)
		var callCount int
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/mapi.php" {
				_, _ = w.Write([]byte(`{"code":1,"pid":"9999","trade_no":"GW_BAD_PID","payurl":"https://pay.example.com/p"}`))
				return
			}
			require.NoError(t, r.ParseForm())
			callCount++
			if r.PostForm.Get("method") == "web" {
				_, _ = w.Write(signEpayPlatformPayloadForClientTest(t, platformKeys.pkcs8PEM, fixedNow, map[string]any{
					"code":     0,
					"pid":      "1001",
					"trade_no": "GW_DUP_FALLBACK",
					"pay_type": "html",
					"pay_info": "<form></form>",
				}))
				return
			}
			// Non-idempotent gateway rejects duplicate out_trade_no on second attempt.
			_, _ = w.Write([]byte(`{"code":-1,"msg":"商户订单号重复"}`))
		}))
		defer server.Close()
		origClient := adtyEpayHTTPClient
		adtyEpayHTTPClient = func() *http.Client { return server.Client() }
		t.Cleanup(func() { adtyEpayHTTPClient = origClient })

		rsaCh := &model.AdtyEpayChannel{
			Id: 41, GatewayURL: server.URL, MerchantId: "1001",
			SignType: model.AdtyEpaySignTypeRSA, MerchantPrivateKey: merchantKeys.pkcs8Base64,
			PlatformPublicKey: platformKeys.pkixBase64, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		}
		md5Ch := &model.AdtyEpayChannel{
			Id: 42, GatewayURL: server.URL, MerchantId: "1001", MerchantKey: "sec",
			SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		}
		method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}
		req := AdtyEpayCreateRequest{
			TradeNo: "EPY_DUP_1", Name: "Top-up", ClientIP: "127.0.0.1", Device: "pc",
			MoneyCNY: decimal.NewFromInt(10), NotifyURL: "https://shop.example.com/cb", ReturnURL: "https://shop.example.com/wallet",
		}
		res, err := CreateAdtyEpayOrder(context.Background(), rsaCh, method, req)
		require.NoError(t, err)
		assert.Equal(t, 2, callCount)
		assert.Equal(t, "submit", res.Mode)
		// C2-P1-01: Do not freeze the abandoned html attempt's trade_no onto the
		// downgraded /api/pay/submit URL, since submit may assign a fresh trade_no.
		assert.Empty(t, res.GatewayTradeNo)
		assert.Contains(t, res.PayURL, "/api/pay/submit?")

		// MD5 response with mismatched pid is rejected.
		_, err = CreateAdtyEpayOrder(context.Background(), md5Ch, method, req)
		require.ErrorIs(t, err, model.ErrPaymentMethodMismatch)
	})

	t.Run("C-P2-02 Epay quote enforces minimum 0.01 CNY payable floor", func(t *testing.T) {
		oldPrice := operation_setting.GetPrice()
		oldMin := operation_setting.GetMinTopUp()
		operation_setting.SetPrice(0.001)
		operation_setting.SetMinTopUp(1)
		t.Cleanup(func() {
			operation_setting.SetPrice(oldPrice)
			operation_setting.SetMinTopUp(oldMin)
		})
		_, err := adtyQuoteForSite(nil, "default", 1, AdtyMethodAlipay, false)
		require.ErrorIs(t, err, ErrAdtyEpayPayAmountTooSmall)
	})
}

func TestEpayMD5MapiHTMLDegradesToSignedSubmit(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/mapi.php", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"pid":"1001","trade_no":"GW_MD5_HTML_1","html":"<form action='https://evil.example.com'><script>alert(1)</script></form>"}`))
	}))
	defer server.Close()

	origClient := adtyEpayHTTPClient
	adtyEpayHTTPClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() { adtyEpayHTTPClient = origClient })

	ch := &model.AdtyEpayChannel{
		Id:          55,
		GatewayURL:  server.URL,
		MerchantId:  "1001",
		MerchantKey: "md5-html-secret",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
	}
	method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}
	res, err := CreateAdtyEpayOrder(context.Background(), ch, method, AdtyEpayCreateRequest{
		TradeNo:   "EPY_MD5_HTML_1",
		Name:      "Top-up",
		ClientIP:  "203.0.113.10",
		Device:    "pc",
		MoneyCNY:  decimal.RequireFromString("10.00"),
		NotifyURL: "https://shop.example.com/api/user/epay/notify/55",
		ReturnURL: "https://shop.example.com/wallet",
	})
	require.NoError(t, err)
	assert.Equal(t, "submit", res.Mode)
	assert.Empty(t, res.GatewayTradeNo, "must not freeze intermediate mapi trade_no on submit downgrade")
	assert.Empty(t, res.QRCode)
	assert.Empty(t, res.URLScheme)
	assert.Contains(t, res.PayURL, "/submit.php?")
	assert.NotContains(t, res.PayURL, "<form")
	parsed, err := url.Parse(res.PayURL)
	require.NoError(t, err)
	q := map[string]string{}
	for k, vals := range parsed.Query() {
		if len(vals) > 0 {
			q[k] = vals[0]
		}
	}
	assert.True(t, EpayVerify(q, ch.MerchantKey))
}

func TestEpayAlwaysOnSSRFAndUnifiedPortPolicy(t *testing.T) {
	t.Run("always_on_ssrf_ignores_global_disable_and_allow_private_ip", func(t *testing.T) {
		withAdtyFetchSetting(t, false, true, []string{"80", "443", "8080", "8443"})
		client := adtyEpayHTTPClient()
		require.NotNil(t, client)
		ssrfRT, ok := client.Transport.(*ssrfProtectedRoundTripper)
		require.True(t, ok, "epay client must stay on *ssrfProtectedRoundTripper even when global SSRF is disabled")
		assert.True(t, ssrfRT.forceVerifiedTLS)
		assert.False(t, ssrfRT.insecureSkipVerify)

		prot, enabled, err := ssrfRT.getProtection()
		require.NoError(t, err)
		assert.True(t, enabled)
		assert.False(t, prot.AllowPrivateIp)
		assert.True(t, prot.ApplyIPFilterForDomain)
		assert.Error(t, prot.ValidateNetworkTarget("127.0.0.1", 80))
		assert.Error(t, prot.ValidateNetworkTarget("169.254.169.254", 80))
		assert.NoError(t, prot.ValidateNetworkTarget("pay.example.com", 8443))
		assert.Error(t, prot.ValidateNetworkTarget("pay.example.com", 9000))

		// Actual outbound dial to loopback must be blocked even with global SSRF off + AllowPrivateIp=true.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		parsed, err := url.Parse(srv.URL)
		require.NoError(t, err)
		withAdtyFetchSetting(t, false, true, []string{parsed.Port()})
		_, reqErr := client.Get(srv.URL)
		require.Error(t, reqErr)
	})

	t.Run("validate_gateway_url_matches_runtime_port_allowlist", func(t *testing.T) {
		withAdtyFetchSetting(t, true, false, []string{"80", "443", "8080", "8443"})
		_, err := ValidateEpayGatewayURL("https://pay.example.com:8443")
		require.NoError(t, err)
		_, err = ValidateEpayGatewayURL("https://pay.example.com:9000")
		require.Error(t, err)

		withAdtyFetchSetting(t, true, false, []string{"80", "443", "9000"})
		_, err = ValidateEpayGatewayURL("https://pay.example.com:9000")
		require.NoError(t, err)
		_, err = ValidateEpayGatewayURL("https://pay.example.com:8443")
		require.Error(t, err)
	})
}
