package router

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Exercise the actual dashboard and relay middleware on distinct site hosts.
// Only the model endpoint is local. No paid request or external credentials.
func TestMonitorRequestThroughBothSitesPG18(t *testing.T) {
	socket := os.Getenv("ADTY_TEST_REDIS_SOCKET")
	if os.Getenv("ADTY_TEST_PG_DSN") == "" || socket == "" {
		t.Skip("requires isolated PostgreSQL 18 and Redis socket")
	}
	t.Cleanup(model.InitColumnNames)
	db := setupTicketHTTPTestDB(t)
	model.InitColumnNames()
	require.NoError(t, db.AutoMigrate(&model.AdtySitePrice{}, &model.AdtyGroup{}, &model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtyOperatingPrincipalEvent{}, &model.AdtyAnomalyDisposition{}, &model.Log{}, &model.AdtySiteStaff{}, &model.AdtyBalanceLedger{}, &model.AdtyWithdrawal{}, &model.Model{}, &model.Vendor{}, &model.AuditLog{}, &model.AuditIntent{}, &model.TwoFA{}, &model.AuthFlow{}))
	require.NoError(t, db.AutoMigrate(model.ReferralTables()...))
	siteConfig := config.GlobalConfig.Get("adty_site_setting").(*adty_setting.SiteSetting)
	prevAPI, prevReseller := siteConfig.APIBaseURL, adty_setting.GetResellerSetting().Enabled
	prevCfg, prevOptions := console_setting.GetConsoleSetting(), common.OptionMap
	oldMemory, oldBatch, oldLog := common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	t.Cleanup(func() {
		siteConfig.APIBaseURL = prevAPI
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": common.GetJsonString(prevReseller)}))
		common.OptionMapRWMutex.Lock()
		*config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting) = *prevCfg
		common.OptionMap = prevOptions
		common.OptionMapRWMutex.Unlock()
		common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = oldMemory, oldBatch, oldLog
		controller.InvalidateUptimeStatusCache()
	})
	common.OptionMap = map[string]string{}
	common.RedisEnabled = true
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket})
	t.Cleanup(func() { _ = client.Close() })
	common.RDB = client
	require.NoError(t, client.Ping(t.Context()).Err())
	common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = false, false, false
	service.InitHttpClient()
	siteConfig.APIBaseURL = "https://api.adtyai.test"
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": "true"}))
	root := issueTestDashboardBearer(t, db, "monitor-root", common.RoleRootUser)
	owner := model.User{Username: "monitor-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&owner).Error)
	factor := decimal.NewFromInt(1)
	sub := model.AdtySite{CostFactor: &factor, OwnerUserId: owner.Id, Subdomain: "alpha", RootDomain: "adtyai.test", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, db.Create(&model.AdtySitePrice{SiteId: sub.Id, Markup: decimal.NewFromFloat(1.2)}).Error)
	service.InvalidateAdtySiteCache()
	subHost := strings.TrimPrefix(service.AdtySiteAPIBaseURL(&sub), "https://")
	require.NotEmpty(t, subHost)
	customer := func(name string, site int) (string, string) {
		user := model.User{Username: name, Group: "default", SiteId: site, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 10000000, AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		token := model.Token{UserId: user.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1, Group: "default"}
		require.NoError(t, db.Create(&token).Error)
		require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(site), name, 10000000, 0))
		return dashboardBearerOnSite(t, user.Id, site), "Bearer " + token.Key
	}
	mainSession, mainToken := customer("monitor-main", 0)
	subSession, subToken := customer("monitor-sub", sub.Id)
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/images/generations" {
			_, _ = w.Write([]byte(`{"data":[],"usage":{"input_tokens":100,"output_tokens":450,"total_tokens":550,"input_tokens_details":{"text_tokens":100,"image_tokens":0},"output_tokens_details":{"image_tokens":450}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"chatcmpl-local","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "default", Names: model.AdtyLangText{"en": "Test"}, Descs: model.AdtyLangText{}}).Error)
	cost := 1.0
	ch := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "local-monitor", Key: "synthetic", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.AdtySiteContext())
	SetApiRouter(engine)
	SetRelayRouter(engine)
	SetTaskPluginProtocolRouter(engine)
	call := func(method, host, path, auth, body string, want int) gjson.Result {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = host
		req.RemoteAddr = "198.51.100.10:12345"
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, want, w.Code, "%s %s", method, path)
		return gjson.GetBytes(w.Body.Bytes(), "data")
	}
	const mainHost = "www.adtyai.test"
	opts := call("GET", mainHost, "/api/option/monitor", root, "", 200)
	data, err := common.Marshal(gin.H{"expected_version": opts.Get("version").String(), "values": gin.H{
		"console_setting.traffic_enabled": "true", "console_setting.uptime_kuma_enabled": "true",
		"console_setting.uptime_kuma_groups": `[{"groupId":"default","enabled":true,"monitorMode":"traffic","probeModel":"gpt-4o","trafficScope":"group"}]`,
	}})
	require.NoError(t, err)
	call("PATCH", mainHost, "/api/option/monitor", root, string(data), 200)
	send := func(host, token, name string, status int) {
		t.Helper()
		call("POST", host, "/v1/chat/completions", token, `{"model":"`+name+`","messages":[{"role":"user","content":"hello"}],"max_tokens":1}`, status)
	}
	send("api.adtyai.test", mainToken, "gpt-4o", 200)
	for range 3 {
		send("api.adtyai.test", mainToken, "unassigned-typo", 503)
	}
	require.NoError(t, db.Model(&ch).Update("status", common.ChannelStatusManuallyDisabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", ch.Id).Update("enabled", false).Error)
	// Even the last disabled route must remain in the monitoring catalog.
	// Acquiring a SQL lock must not delay this cached route miss or an
	// unassigned typo while the distributor prepares its 503 response.
	common.MemoryCacheEnabled = true
	require.NoError(t, model.InitChannelCache())
	func() {
		locked := db.Begin()
		require.NoError(t, locked.Error)
		defer locked.Rollback()
		require.NoError(t, locked.Exec("LOCK TABLE abilities IN ACCESS EXCLUSIVE MODE").Error)
		for _, name := range []string{"gpt-4o", "unassigned-typo"} {
			request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+name+`","messages":[{"role":"user","content":"hello"}]}`))
			request.Host, request.RemoteAddr = subHost, "198.51.100.10:12345"
			request.Header.Set("Authorization", subToken)
			request.Header.Set("Content-Type", "application/json")
			result := make(chan int, 1)
			go func() { w := httptest.NewRecorder(); engine.ServeHTTP(w, request); result <- w.Code }()
			select {
			case code := <-result:
				require.Equal(t, http.StatusServiceUnavailable, code)
			case <-time.After(2 * time.Second):
				locked.Rollback()
				<-result
				t.Fatal("traffic classification blocked a cached 503 on the ability table")
			}
		}
	}()
	common.MemoryCacheEnabled = false
	for range 4 {
		send(subHost, subToken, "gpt-4o", 503)
	}
	require.Eventually(t, func() bool {
		rows, err := service.ReadMonitorTraffic(t.Context(), sub.Id, "default", "", time.Now().Unix())
		if err != nil {
			return false
		}
		var failed int64
		for _, row := range rows {
			failed += row.Failure
		}
		return failed == 5
	}, 4*time.Second, 20*time.Millisecond)
	rootRows := call("GET", mainHost, "/api/uptime/statistics", root, "", 200)
	require.Equal(t, int64(1), rootRows.Get("0.success").Int())
	require.Equal(t, int64(0), rootRows.Get("0.failure").Int())
	call("GET", mainHost, "/api/uptime/statistics", mainSession, "", 403)
	for _, tc := range []struct {
		host, session, health string
		ratio                 float64
	}{{mainHost, mainSession, "unknown", 1}, {"alpha.adtyai.test", subSession, "major_outage", 1.2}, {mainHost, mainSession, "unknown", 1}} {
		item := call("GET", tc.host, "/api/uptime/status", tc.session, "", 200).Get("0")
		require.Equal(t, tc.health, item.Get("health").String())
		require.InDelta(t, tc.ratio, item.Get("groupRatio").Float(), 1e-5)
		require.False(t, item.Get("success").Exists() || item.Get("failure").Exists())
	}
	require.Equal(t, int32(1), hits.Load())

	// A usage-bearing empty image response must not leave either a debit
	// or a success sample. Query through both dashboard roles after retries.
	image := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "local-image", Key: "synthetic", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-image-1", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	require.NoError(t, db.Create(&image).Error)
	require.NoError(t, image.AddAbilities(db))
	opts = call("GET", mainHost, "/api/option/monitor", root, "", 200)
	data, err = common.Marshal(gin.H{"expected_version": opts.Get("version").String(), "values": gin.H{
		"console_setting.status_min_samples": "1",
		"console_setting.uptime_kuma_groups": `[{"groupId":"default","enabled":true,"monitorMode":"traffic","probeModel":"gpt-image-1","trafficScope":"model"}]`,
	}})
	require.NoError(t, err)
	call("PATCH", mainHost, "/api/option/monitor", root, string(data), 200)
	balance := func() int {
		var u model.User
		require.NoError(t, db.Where("username = ?", "monitor-main").First(&u).Error)
		return u.Quota + u.QuotaPending
	}
	before := balance()
	call("POST", "api.adtyai.test", "/v1/images/generations", mainToken, `{"model":"gpt-image-1","prompt":"a pear","n":1,"size":"1024x1024"}`, http.StatusInternalServerError)
	require.Greater(t, hits.Load(), int32(1))
	require.Equal(t, before, balance())
	require.Eventually(t, func() bool {
		rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", "gpt-image-1", time.Now().Unix())
		return err == nil && len(rows) == 1 && rows[0].Failure == 1
	}, 4*time.Second, 20*time.Millisecond)
	rootRows = call("GET", mainHost, "/api/uptime/statistics", root, "", 200)
	require.Equal(t, int64(1), rootRows.Get("0.failure").Int())
	require.Zero(t, rootRows.Get("0.success").Int())
	item := call("GET", mainHost, "/api/uptime/status", mainSession, "", 200).Get("0")
	require.Equal(t, "available", item.Get("trafficDataStatus").String())
	require.Equal(t, "0", item.Get("uptime").Raw)
	require.False(t, item.Get("avgPingMs").Exists())
	// Simulate independent eviction while the previous result is still fresh.
	enc := base64.RawURLEncoding
	key := "adty:traffic:v3:{0:" + enc.EncodeToString([]byte("default")) + "}:" + enc.EncodeToString([]byte("gpt-image-1"))
	require.Equal(t, int64(1), client.Del(t.Context(), key).Val())
	item = call("GET", mainHost, "/api/uptime/status", mainSession, "", 200).Get("0")
	require.Equal(t, "unavailable", item.Get("trafficDataStatus").String())
	require.Equal(t, "unknown", item.Get("health").String())
	require.Equal(t, "null", item.Get("uptime").Raw)
}
