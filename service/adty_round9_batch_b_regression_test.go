package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound9P1_03_BEpusdtTerminalOrderNeverMarkedReady(t *testing.T) {
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	for _, status := range []int{3, 4, 6} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"BEP_TERM_1","order_id":"ORD_TERM_1","amount":10,"actual_amount":"10.00","token":"TDeadAddr","expiration_time":18446744073709551600,"payment_url":"https://pay.example.com/term","status":` + decimal.NewFromInt(int64(status)).String() + `,"trade_type":"usdt.trc20","fiat":"USD"}}`))
		}))
		t.Cleanup(srv.Close)

		oldClient := bepusdtHTTPClient
		oldSetting := setting.GetBEpusdtSetting()
		bepusdtHTTPClient = func() *http.Client { return srv.Client() }
		t.Cleanup(func() {
			bepusdtHTTPClient = oldClient
			_ = config.GlobalConfig.LoadFromDB(map[string]string{
				setting.BEpusdtOptionKeyEnabled:    "false",
				setting.BEpusdtOptionKeyBaseURL:    oldSetting.BaseURL,
				setting.BEpusdtOptionKeySecret:     oldSetting.Secret,
				setting.BEpusdtOptionKeyTradeTypes: `["usdt.trc20"]`,
			})
		})
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			setting.BEpusdtOptionKeyEnabled:    "true",
			setting.BEpusdtOptionKeyBaseURL:    srv.URL,
			setting.BEpusdtOptionKeySecret:     "test-secret",
			setting.BEpusdtOptionKeyTradeTypes: `["usdt.trc20"]`,
		}))

		out, err := DefaultAdtyCheckoutOrchestrator.ExecuteBEpusdt(context.Background(), AdtyBEpusdtCheckoutInput{
			TradeNo:     "ORD_TERM_1",
			Method:      "usdt.trc20",
			AmountUSD:   decimal.NewFromInt(10),
			Name:        "Team TopUp",
			RedirectURL: "https://example.com/pay",
			ExpireAt:    time.Now().Add(20 * time.Minute).Unix(),
			Replay:      true,
			VerifyOrder: true,
		})
		require.ErrorIs(t, err, ErrAdtyBEpusdtOrderTerminal, "status=%d must fail as terminal", status)
		assert.Nil(t, out)
	}
}

func TestRound9P1_04_EpayRSAAbsentRequiresAuthOverPlainHTTP(t *testing.T) {
	httpCh := &model.AdtyEpayChannel{
		GatewayURL: "http://epay.example.com",
		MerchantId: "1001",
		SignType:   model.AdtyEpaySignTypeRSA,
	}
	httpsCh := &model.AdtyEpayChannel{
		GatewayURL: "https://epay.example.com",
		MerchantId: "1001",
		SignType:   model.AdtyEpaySignTypeRSA,
	}

	unsignedAbsent := &epayRSAAPIError{
		Code:   "-1",
		Msg:    "订单不存在",
		Fields: map[string]string{"code": "-1", "msg": "订单不存在"},
	}
	// Plain http:// unsigned absent MUST be rejected fail-closed!
	require.ErrorIs(t, verifyEpayRSAErrorResponse(httpCh, unsignedAbsent), ErrInvalidEpaySignature)
	// Verified https:// unsigned absent is permitted.
	require.NoError(t, verifyEpayRSAErrorResponse(httpsCh, unsignedAbsent))

	// Mismatched pid is rejected even over https://.
	badPID := &epayRSAAPIError{
		Code:   "-1",
		Msg:    "订单不存在",
		Fields: map[string]string{"code": "-1", "msg": "订单不存在", "pid": "9999"},
	}
	require.ErrorIs(t, verifyEpayRSAErrorResponse(httpsCh, badPID), model.ErrPaymentMethodMismatch)

	// Invalid sign_type with present sign is rejected even over https://.
	badSignType := &epayRSAAPIError{
		Code:   "-1",
		Msg:    "订单不存在",
		Fields: map[string]string{"code": "-1", "msg": "订单不存在", "sign": "fake", "sign_type": "MD5"},
	}
	require.ErrorIs(t, verifyEpayRSAErrorResponse(httpsCh, badSignType), ErrInvalidEpaySignature)
}

func TestRound9P1_05_CustomDomainBlocksEdgeMainAndManifestOnlyRejectsActiveAPI(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtyEdgeCert{},
	)
	InvalidateAdtySiteCache()
	oldRes := adty_setting.GetResellerSetting()
	t.Cleanup(func() {
		InvalidateAdtySiteCache()
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			"adty_reseller_setting.edge_main_site_host":       oldRes.EdgeMainSiteHost,
			"adty_reseller_setting.edge_main_site_origin_sni": oldRes.EdgeMainSiteOriginSNI,
			"adty_reseller_setting.aliyun_domain":             oldRes.AliyunDomain,
			"adty_reseller_setting.edge_mainland_enabled":     "false",
			"adty_reseller_setting.edge_main_site_enabled":    "false",
		})
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"adty_reseller_setting.edge_main_site_host":       "www.main-edge.org",
		"adty_reseller_setting.edge_main_site_origin_sni": "origin.main-sni.org",
		"adty_reseller_setting.aliyun_domain":             "probe-root.org",
		"adty_reseller_setting.edge_mainland_enabled":     "true",
		"adty_reseller_setting.edge_main_site_enabled":    "true",
	}))

	// 1. normalizeCustomDomain MUST reject edge_main_site_host, origin_sni, and aliyun_domain subdomains!
	for _, h := range []string{"www.main-edge.org", "api.origin.main-sni.org", "adty-edge-probe.probe-root.org"} {
		_, err := normalizeCustomDomain(h)
		require.ErrorIs(t, err, ErrAdtyCustomDomainInvalid, "expected %s blocked by normalizeCustomDomain", h)
	}

	// 2. BuildAdtyEdgeManifestIfModified MUST ignore pending/failed base_url domains and NEVER reject mainHost!
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "pending-api.partner-shop.org", Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainPending,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "failed-api.partner-shop.org", Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainFailed,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "active-api.partner-shop.org", Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "www.main-edge.org", Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainActive,
	}).Error)

	manifest, _, _, err := BuildAdtyEdgeManifestIfModified(context.Background(), time.Now(), "")
	require.NoError(t, err)
	assert.Contains(t, manifest.RejectedHosts, "active-api.partner-shop.org")
	assert.NotContains(t, manifest.RejectedHosts, "pending-api.partner-shop.org")
	assert.NotContains(t, manifest.RejectedHosts, "failed-api.partner-shop.org")
	assert.NotContains(t, manifest.RejectedHosts, "www.main-edge.org")
	assert.Empty(t, manifest.MainSiteHost)
	assert.Empty(t, manifest.CustomDomains)
}
