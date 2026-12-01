package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAuthMatrixTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLog := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis, prevRDB := common.RedisEnabled, common.RDB
	prevServerAddr := system_setting.ServerAddress

	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.RDB = nil
	system_setting.ServerAddress = "https://www.adtyai.test"
	service.InvalidateAdtySiteCache()

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.SetDatabaseTypes(prevMain, prevLog)
		common.RedisEnabled = prevRedis
		common.RDB = prevRDB
		system_setting.ServerAddress = prevServerAddr
		service.InvalidateAdtySiteCache()
		assert.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSession{},
		&model.UserAccessToken{},
		&model.Token{},
		&model.Option{},
		&model.Channel{},
		&model.Ability{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTelegramBot{},
		&model.AdtyTelegramBinding{},
	))
	return db
}

func issueTestDashboardBearer(t *testing.T, db *gorm.DB, username string, role int) string {
	t.Helper()
	user := model.User{
		Username:    username,
		DisplayName: username,
		Role:        role,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		Quota:       1000,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	bundle, err := service.CreateLoginSessionOnSite(user.Id, 0, "password", "127.0.0.1", "auth-matrix-test")
	require.NoError(t, err)
	require.NotEmpty(t, bundle.AccessToken)
	return "Bearer " + bundle.AccessToken
}

func TestRouterAuthGuardMatrix(t *testing.T) {
	db := setupAuthMatrixTestDB(t)

	prevGlobalAPI := common.GlobalApiRateLimitEnable
	common.GlobalApiRateLimitEnable = false
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = prevGlobalAPI
	})

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	SetApiRouter(engine)

	commonBearer := issueTestDashboardBearer(t, db, "matrix-common", common.RoleCommonUser)
	adminBearer := issueTestDashboardBearer(t, db, "matrix-admin", common.RoleAdminUser)
	rootBearer := issueTestDashboardBearer(t, db, "matrix-root", common.RoleRootUser)

	doReq := func(method, path, authHeader string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://www.adtyai.test"+path, nil)
		req.Host = "www.adtyai.test"
		req.RemoteAddr = "198.51.100.10:12345"
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// 1. Anonymous requests must be rejected with 401 on protected routes.
	for _, path := range []string{
		"/api/user/self",
		"/api/channel/",
		"/api/option/",
		"/api/adty/admin/notice-templates",
		"/api/plugin/task",
	} {
		resp := doReq(http.MethodGet, path, "")
		assert.Equal(t, http.StatusUnauthorized, resp.Code, "anonymous GET %s should return 401: %s", path, resp.Body.String())
	}

	// 2. Common user may access user-level routes, but is forbidden from admin/root routes.
	selfResp := doReq(http.MethodGet, "/api/user/groups", commonBearer)
	assert.Equal(t, http.StatusOK, selfResp.Code, "common user GET /api/user/groups failed: %s", selfResp.Body.String())

	for _, path := range []string{
		"/api/channel/",
		"/api/user/",
		"/api/option/",
		"/api/adty/admin/notice-templates",
		"/api/plugin/task",
	} {
		resp := doReq(http.MethodGet, path, commonBearer)
		assert.Equal(t, http.StatusForbidden, resp.Code, "common user GET %s should return 403: %s", path, resp.Body.String())
	}

	// 3. Admin user is forbidden from Root-only routes.
	for _, path := range []string{
		"/api/option/",
		"/api/adty/admin/notice-templates",
		"/api/plugin/task",
	} {
		resp := doReq(http.MethodGet, path, adminBearer)
		assert.Equal(t, http.StatusForbidden, resp.Code, "admin user GET %s should return 403: %s", path, resp.Body.String())
	}

	// 4. Root user passes RootAuth guard on Root-only routes.
	rootOptResp := doReq(http.MethodGet, "/api/option/", rootBearer)
	assert.Equal(t, http.StatusOK, rootOptResp.Code, "root user GET /api/option/ failed: %s", rootOptResp.Body.String())

	// 5. P1-10: High-risk control-plane write routes must require a browser session and reject PATs.
	sessionOnlyRoutes := []struct {
		method string
		rule   string
		path   string
	}{
		{http.MethodPost, "POST /api/plugin/task", "/api/plugin/task"},
		{http.MethodPut, "PUT /api/plugin/task", "/api/plugin/task"},
		{http.MethodPost, "POST /api/plugin/task/:key/activate", "/api/plugin/task/demo/activate"},
		{http.MethodPost, "POST /api/adty/admin/vouchers", "/api/adty/admin/vouchers"},
		{http.MethodPost, "POST /api/adty/admin/sites", "/api/adty/admin/sites"},
		{http.MethodDelete, "DELETE /api/adty/admin/sites/:id", "/api/adty/admin/sites/1"},
	}
	for _, rt := range sessionOnlyRoutes {
		rule, ok := middleware.AccessTokenRouteRule(rt.rule)
		require.True(t, ok, "route rule %s must be declared", rt.rule)
		assert.Equal(t, "session", rule.Kind(), "route %s must enforce session-only access", rt.rule)
	}
	_, hasRetiredTopupRule := middleware.AccessTokenRouteRule("GET /api/user/topup")
	assert.False(t, hasRetiredTopupRule, "deleted route GET /api/user/topup must not keep an access token rule")

	var rootUser model.User
	require.NoError(t, db.Where("username = ?", "matrix-root").First(&rootUser).Error)
	rawPAT := model.AccessTokenPrefix + "matrix-root-control-plane-token"
	patRow := model.UserAccessToken{
		UserId:       rootUser.Id,
		Name:         "root-pat",
		TokenHash:    model.AccessTokenFingerprint(rawPAT),
		TokenHint:    rawPAT[len(rawPAT)-4:],
		ScopeVersion: model.AccessTokenScopeVersion,
		CreatedAt:    common.GetTimestamp(),
	}
	patRow.SetScopes([]string{"plugin:write", "option:write", "adty_site:create", "adty_site:delete", "adty_site:adjust"})
	require.NoError(t, db.Create(&patRow).Error)
	patBearer := "Bearer " + rawPAT
	for _, rt := range sessionOnlyRoutes {
		resp := doReq(rt.method, rt.path, patBearer)
		assert.Equal(t, http.StatusForbidden, resp.Code, "PAT must be rejected on %s %s: %s", rt.method, rt.path, resp.Body.String())
		assert.Contains(t, resp.Body.String(), "AUTH_SESSION_REQUIRED")
	}
}

func TestTelegramWebhookHasNoRequestRateLimit(t *testing.T) {
	_ = setupAuthMatrixTestDB(t)
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "1")

	prevGlobalAPI := common.GlobalApiRateLimitEnable
	prevCriticalEnable := common.CriticalRateLimitEnable
	prevCriticalNum := common.CriticalRateLimitNum
	prevCriticalDur := common.CriticalRateLimitDuration
	prevTGNum := middleware.TelegramWebhookRateLimitNum
	prevTGDur := middleware.TelegramWebhookRateLimitDuration

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 3
	common.CriticalRateLimitDuration = 60
	middleware.TelegramWebhookRateLimitNum = 8
	middleware.TelegramWebhookRateLimitDuration = 60

	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = prevGlobalAPI
		common.CriticalRateLimitEnable = prevCriticalEnable
		common.CriticalRateLimitNum = prevCriticalNum
		common.CriticalRateLimitDuration = prevCriticalDur
		middleware.TelegramWebhookRateLimitNum = prevTGNum
		middleware.TelegramWebhookRateLimitDuration = prevTGDur
	})

	engine := gin.New()
	SetApiRouter(engine)

	doWebhook := func(path, remoteIP string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://www.adtyai.test"+path, strings.NewReader(`{}`))
		req.Host = "www.adtyai.test"
		req.RemoteAddr = remoteIP + ":54321"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// Exceed both historical request limits.
	for i := 1; i <= 9; i++ {
		resp := doWebhook("/api/adty/telegram/webhook/notify", "198.51.100.42")
		assert.NotEqual(t, http.StatusNotFound, resp.Code, "telegram webhook route must remain registered")
		assert.NotEqual(t, http.StatusTooManyRequests, resp.Code, "attempt %d should reach the webhook handler", i)
	}

	// Legacy path-secret route is retired to prevent secret leakage into URL logs.
	legacySecretResp := doWebhook("/api/adty/telegram/webhook/notify/test-secret", "198.51.100.43")
	assert.Equal(t, http.StatusNotFound, legacySecretResp.Code)
}

func TestPublicWebEndpointsHaveNoRequestRateLimit(t *testing.T) {
	_ = setupAuthMatrixTestDB(t)

	prevWebEnable := common.GlobalWebRateLimitEnable
	prevWebNum := common.GlobalWebRateLimitNum
	prevWebDur := common.GlobalWebRateLimitDuration
	common.GlobalWebRateLimitEnable = true
	common.GlobalWebRateLimitNum = 2
	common.GlobalWebRateLimitDuration = 60
	t.Cleanup(func() {
		common.GlobalWebRateLimitEnable = prevWebEnable
		common.GlobalWebRateLimitNum = prevWebNum
		common.GlobalWebRateLimitDuration = prevWebDur
	})

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	SetAdtyWebRoutes(engine)

	endpoints := []struct {
		name string
		path string
		ip   string
	}{
		{name: "pay result root", path: "/pay/result", ip: "203.0.113.11"},
		{name: "pay result token", path: "/pay/result/dummy-token", ip: "203.0.113.12"},
		{name: "robots.txt", path: "/robots.txt", ip: "203.0.113.13"},
		{name: "sitemap.xml", path: "/sitemap.xml", ip: "203.0.113.14"},
		{name: "site asset", path: "/uploads/site-assets/nonexistent.png", ip: "203.0.113.15"},
	}

	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			for attempt := 1; attempt <= 3; attempt++ {
				req := httptest.NewRequest(http.MethodGet, "https://www.adtyai.test"+ep.path, nil)
				req.Host = "www.adtyai.test"
				req.RemoteAddr = ep.ip + ":12000"
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				assert.NotEqual(t, http.StatusTooManyRequests, w.Code, "%s attempt %d should reach the handler", ep.path, attempt)
			}

		})
	}
}

func TestRetiredPasskeyAndOllamaRoutesReturn404AndActiveRoutesKept(t *testing.T) {
	_ = setupAuthMatrixTestDB(t)
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "")

	prevGlobalAPI := common.GlobalApiRateLimitEnable
	common.GlobalApiRateLimitEnable = false
	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = prevGlobalAPI
	})

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	SetApiRouter(engine)
	SetRelayRouter(engine)

	doReq := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://www.adtyai.test"+path, nil)
		req.Host = "www.adtyai.test"
		req.RemoteAddr = "198.51.100.88:34567"
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// Ensure zero passkey or ollama routes remain registered in the Gin route table.
	for _, ri := range engine.Routes() {
		lowerPath := strings.ToLower(ri.Path)
		assert.NotContains(t, lowerPath, "passkey", "retired passkey route must not be registered: %s %s", ri.Method, ri.Path)
		assert.NotContains(t, lowerPath, "ollama", "retired ollama route must not be registered: %s %s", ri.Method, ri.Path)
	}

	retiredRoutes := []struct {
		method string
		path   string
	}{
		// Retired Passkey routes (Plan 5a)
		{http.MethodPost, "/api/user/login/passkey/begin"},
		{http.MethodPost, "/api/user/login/passkey/finish"},
		{http.MethodPost, "/api/user/passkey/register/begin"},
		{http.MethodPost, "/api/user/passkey/register/finish"},
		{http.MethodPost, "/api/user/passkey/verify/begin"},
		{http.MethodPost, "/api/user/passkey/verify/finish"},
		{http.MethodDelete, "/api/user/1/reset_passkey"},
		{http.MethodPut, "/api/option/passkey/domains"},
		// Retired Ollama channel routes (Plan 6a)
		{http.MethodPost, "/api/channel/ollama/pull"},
		{http.MethodPost, "/api/channel/ollama/pull/stream"},
		{http.MethodDelete, "/api/channel/ollama/delete"},
		{http.MethodGet, "/api/channel/ollama/version/1"},
		// Retired user-limits and staff customer password-reset routes (10.2 #12)
		{http.MethodGet, "/api/adty/admin/users/1/limits"},
		{http.MethodPut, "/api/adty/admin/users/1/limits"},
		{http.MethodPost, "/api/adty/staff/customers/1/password-reset"},
		// Deferred Telegram routes unmounted by default (A.18.4 / G.10)
		{http.MethodPost, "/api/adty/telegram/webhook/notify"},
		{http.MethodGet, "/api/adty/telegram/me"},
		{http.MethodGet, "/api/adty/site/telegram"},
		{http.MethodGet, "/api/adty/admin/telegram/bots"},
	}

	for _, rt := range retiredRoutes {
		resp := doReq(rt.method, rt.path)
		assert.Equal(t, http.StatusNotFound, resp.Code, "retired route %s %s must return 404", rt.method, rt.path)
	}

	// Active routes that MUST stay registered (anonymous hits auth/secret checks, never 404).
	activeRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/mj/task/test-task/fetch"},
		{http.MethodPost, "/mj/submit/imagine"},
		{http.MethodGet, "/v1/realtime?model=gpt-4o-realtime-preview"},
	}

	for _, rt := range activeRoutes {
		resp := doReq(rt.method, rt.path)
		assert.NotEqual(t, http.StatusNotFound, resp.Code, "active route %s %s must remain registered", rt.method, rt.path)
	}
}

func TestVerifyRouteNotThrottledByCriticalRateLimit(t *testing.T) {
	db := setupAuthMatrixTestDB(t)
	bearer := issueTestDashboardBearer(t, db, "verify-root", common.RoleRootUser)

	prevGlobalAPI := common.GlobalApiRateLimitEnable
	prevCriticalEnable := common.CriticalRateLimitEnable
	prevCriticalNum := common.CriticalRateLimitNum
	prevCriticalDur := common.CriticalRateLimitDuration

	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 2
	common.CriticalRateLimitDuration = 60

	t.Cleanup(func() {
		common.GlobalApiRateLimitEnable = prevGlobalAPI
		common.CriticalRateLimitEnable = prevCriticalEnable
		common.CriticalRateLimitNum = prevCriticalNum
		common.CriticalRateLimitDuration = prevCriticalDur
	})

	engine := gin.New()
	SetApiRouter(engine)

	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "https://www.adtyai.test/api/verify", strings.NewReader(`{}`))
		req.Host = "www.adtyai.test"
		req.RemoteAddr = "198.51.100.77:54321"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", bearer)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.NotEqual(t, http.StatusTooManyRequests, w.Code, "POST /api/verify attempt %d must not hit CriticalRateLimit", i)
	}
}

func TestManualTopUpRefundRoutesRetired(t *testing.T) {
	engine := gin.New()
	api := engine.Group("/api")
	registerAdtyResellerRoutes(api)
	registerAdtyFinanceRoutes(api)

	for _, route := range engine.Routes() {
		assert.False(t, strings.HasPrefix(route.Path, "/api/adty/site/orders/:trade_no/refund") ||
			strings.HasPrefix(route.Path, "/api/adty/admin/topup/:trade_no/refund"), "%s %s", route.Method, route.Path)
	}
	for _, path := range []string{"/api/adty/admin/topup/order/refund", "/api/adty/admin/topup/order/refunds/id/approve", "/api/adty/site/orders/order/refunds"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			assert.Equal(t, http.StatusNotFound, rec.Code, "%s %s", method, path)
		}
	}
}
