package router

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupAuthMatrixTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	return useAuthMatrixDB(t, db, common.DatabaseTypeSQLite)
}

func useAuthMatrixDB(t *testing.T, db *gorm.DB, dbType common.DatabaseType) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevMain, prevLog := common.MainDatabaseType(), common.LogDatabaseType()
	prevRedis, prevRDB := common.RedisEnabled, common.RDB
	prevServerAddr := system_setting.ServerAddress

	model.DB = db
	model.LOG_DB = db
	common.SetDatabaseTypes(dbType, dbType)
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
	return dashboardBearerOnSite(t, user.Id, 0)
}

func dashboardBearerOnSite(t *testing.T, userID, siteID int) string {
	t.Helper()
	bundle, err := service.CreateLoginSessionOnSite(userID, siteID, "password", "127.0.0.1", "auth-matrix-test")
	require.NoError(t, err)
	require.NotEmpty(t, bundle.AccessToken)
	return "Bearer " + bundle.AccessToken
}

func TestRouterAuthGuardMatrix(t *testing.T) {
	db := setupAuthMatrixTestDB(t)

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
		"/api/option/monitor",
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
		"/api/option/monitor",
		"/api/adty/admin/notice-templates",
		"/api/plugin/task",
	} {
		resp := doReq(http.MethodGet, path, commonBearer)
		assert.Equal(t, http.StatusForbidden, resp.Code, "common user GET %s should return 403: %s", path, resp.Body.String())
	}

	// 3. Admin user is forbidden from Root-only routes.
	for _, path := range []string{
		"/api/option/",
		"/api/option/monitor",
		"/api/adty/admin/notice-templates",
		"/api/plugin/task",
	} {
		resp := doReq(http.MethodGet, path, adminBearer)
		assert.Equal(t, http.StatusForbidden, resp.Code, "admin user GET %s should return 403: %s", path, resp.Body.String())
	}

	// 4. Root user passes RootAuth guard on Root-only routes.
	rootOptResp := doReq(http.MethodGet, "/api/option/", rootBearer)
	assert.Equal(t, http.StatusOK, rootOptResp.Code, "root user GET /api/option/ failed: %s", rootOptResp.Body.String())

	assert.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/option/monitor", rootBearer).Code)
	assert.Equal(t, http.StatusForbidden, doReq(http.MethodPatch, "/api/option/monitor", adminBearer).Code)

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
		{http.MethodDelete, "DELETE /api/adty/admin/sites/domains/:id", "/api/adty/admin/sites/domains/1"},
		{http.MethodDelete, "DELETE /api/adty/admin/sites/:id/notice", "/api/adty/admin/sites/1/notice"},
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

func setupTicketHTTPTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("ADTY_TEST_PG_DSN")
	if dsn == "" {
		return setupAuthMatrixTestDB(t)
	}
	schema := fmt.Sprintf("adty_ticket_http_%d", time.Now().UnixNano())
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.RuntimeParams["search_path"] = schema
	conn := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}))
	require.NoError(t, err)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() { assert.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
	return useAuthMatrixDB(t, db, common.DatabaseTypePostgreSQL)
}

func TestAdtyComplaintHTTP(t *testing.T) {
	t.Chdir(t.TempDir()) // Ticket images are stored relative to the working directory.
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "")
	t.Cleanup(authz.AdtyClearAdminBaseline())
	authz.AdtyRegisterResources()
	db := setupTicketHTTPTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteStaff{}, &model.AuthzPolicy{}, &model.AdtyTicket{},
		&model.AdtyTicketMessage{}, &model.AdtyTicketImage{}, &model.AdtyNotificationPublication{},
		&model.AdtyUserInboxState{}, &model.AdtyTranslationHead{}, &model.AuditIntent{}, &model.AuditLog{}))
	enabled := adty_setting.GetResellerSetting().Enabled
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": "true"}))
	t.Cleanup(func() {
		assert.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_reseller_setting.enabled": strconv.FormatBool(enabled)}))
	})

	newUser := func(name string, role, siteID, staffSiteID int) int {
		t.Helper()
		user := model.User{Username: name, Role: role, SiteId: siteID, StaffSiteId: staffSiteID, Status: common.UserStatusEnabled, AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		return user.Id
	}
	ownerID := newUser("owner", common.RoleCommonUser, 0, 0)
	site := model.AdtySite{OwnerUserId: ownerID, Subdomain: "alpha", RootDomain: "adtyai.test", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	customerID := newUser("customer", common.RoleCommonUser, site.Id, 0)
	staffID := newUser("staff", common.RoleCommonUser, site.Id, site.Id)
	platformID := newUser("platform", common.RoleAdminUser, 0, 0)
	require.NoError(t, db.Create(&model.AdtySiteStaff{SiteId: site.Id, OwnerUserId: ownerID, UserId: staffID, Role: "support",
		Permissions: common.GetJsonString([]string{service.AdtyStaffTicketManage}), Status: "enabled"}).Error)
	require.NoError(t, db.Create(&model.AuthzPolicy{Subject: authz.UserSubject(platformID),
		Resource: authz.AdtyTicketManage.Resource, Action: authz.AdtyTicketManage.Action}).Error)

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	SetApiRouter(engine)
	type viewer struct{ origin, bearer, scope string }
	const subsite = "https://alpha.adtyai.test"
	customer := viewer{subsite, dashboardBearerOnSite(t, customerID, site.Id), "personal"}
	platform := viewer{system_setting.ServerAddress, dashboardBearerOnSite(t, platformID, 0), "platform"}
	owner := viewer{subsite, dashboardBearerOnSite(t, ownerID, site.Id), "owner"}
	staff := viewer{subsite, dashboardBearerOnSite(t, staffID, site.Id), "staff"}
	const tickets = "/api/adty/tickets"
	const notices = "/api/adty/notifications"
	request := func(v viewer, path string, body gin.H, grant string) *httptest.ResponseRecorder {
		t.Helper()
		method := http.MethodGet
		var payload []byte
		if body != nil {
			method = http.MethodPost
			var err error
			payload, err = common.Marshal(body)
			require.NoError(t, err)
		}
		req := httptest.NewRequest(method, v.origin+path, bytes.NewReader(payload))
		if strings.HasPrefix(path, tickets) && (method == http.MethodGet || path != tickets) {
			query := req.URL.Query()
			query.Set("scope", v.scope)
			req.URL.RawQuery = query.Encode()
		}
		req.Header.Set("Authorization", v.bearer)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", v.scope+":"+req.URL.Path)
		}
		if grant != "" {
			req.Header.Set("X-Ticket-Image-Grant", grant)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "%s %s %s", v.scope, method, path)
		return rec
	}
	api := func(v viewer, path string, body gin.H, out any) {
		t.Helper()
		res := struct {
			Success bool
			Message string
			Data    any
		}{Data: out}
		require.NoError(t, common.Unmarshal(request(v, path, body, "").Body.Bytes(), &res))
		require.True(t, res.Success, "%s %s: %s", v.scope, path, res.Message)
	}

	const complaint = "请平台核查订单 ORD-7。"
	var created model.AdtyTicket
	api(customer, tickets, gin.H{"type": "complaint", "audience": "personal", "title": "Site complaint", "body": complaint}, &created)
	require.Positive(t, created.Id)
	require.Positive(t, created.InitialMessageId)
	assert.Equal(t, site.Id, created.SiteId)
	require.NotNil(t, created.HandlingSiteId)
	assert.Zero(t, *created.HandlingSiteId)
	assert.False(t, created.TeamShared)
	var replayed model.AdtyTicket
	api(customer, tickets, gin.H{"type": "complaint", "audience": "personal", "title": "Site complaint", "body": complaint}, &replayed)
	assert.Equal(t, created.Id, replayed.Id)
	var ticketCount int64
	require.NoError(t, db.Model(&model.AdtyTicket{}).Count(&ticketCount).Error)
	assert.EqualValues(t, 1, ticketCount)
	path := fmt.Sprintf("%s/%d", tickets, created.Id)
	var screenshot bytes.Buffer
	require.NoError(t, png.Encode(&screenshot, image.NewRGBA(image.Rect(0, 0, 3, 2))))
	var upload struct{ ID int64 }
	api(customer, path+"/images?initial=1", gin.H{"message_id": created.InitialMessageId, "visibility": "public",
		"data": base64.StdEncoding.EncodeToString(screenshot.Bytes()), "initial": true}, &upload)
	require.Positive(t, upload.ID)
	imagePath := fmt.Sprintf("%s/images/%d", path, upload.ID)

	var queue service.AdtyTicketList
	api(platform, tickets+"?type=complaint", nil, &queue)
	require.Len(t, queue.Tickets, 1)
	assert.Equal(t, created.Id, queue.Tickets[0].Id)
	type detail struct {
		service.AdtyTicketDetail
		ImageGrants map[int64]string `json:"image_grants"`
	}
	var main detail
	api(platform, path, nil, &main)
	require.Len(t, main.Messages, 1)
	assert.Equal(t, complaint, main.Messages[0].Body)
	require.Len(t, main.Images, 1)
	assert.Equal(t, created.InitialMessageId, main.Images[0].MessageId)
	grant := main.ImageGrants[upload.ID]
	require.NotEmpty(t, grant)
	file := request(platform, imagePath, nil, grant)
	require.Equal(t, "image/png", file.Header().Get("Content-Type"))
	decoded, err := png.Decode(bytes.NewReader(file.Body.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 3, 2), decoded.Bounds())

	api(platform, path+"/notes", gin.H{"body": "Internal only"}, nil)
	var beforeReply service.AdtyNotificationInbox
	api(customer, notices, nil, &beforeReply)
	require.Len(t, beforeReply.Announcements, 1) // Creation only, not the internal note.
	const reply = "已核对订单，请确认处理结果。"
	api(platform, path+"/replies", gin.H{"body": reply}, nil)

	for _, local := range []viewer{staff, owner} {
		var list service.AdtyTicketList
		api(local, tickets, nil, &list)
		require.True(t, list.CanManage, local.scope)
		assert.Empty(t, list.Tickets, local.scope)
		assert.Zero(t, list.Total, local.scope)
		assert.Zero(t, list.Badges, local.scope)
		var inbox service.AdtyNotificationInbox
		api(local, notices, nil, &inbox)
		assert.Empty(t, inbox.Announcements, local.scope)
		assert.Zero(t, inbox.UnreadPublications, local.scope)
		// Even the grant that just served the PNG to platform support is viewer-bound.
		for _, tc := range []struct {
			target, grant string
			wantErr       error
		}{
			{path, "", gorm.ErrRecordNotFound},
			{imagePath + "?action=grant", "", gorm.ErrRecordNotFound},
			{imagePath, grant, service.ErrAdtyTicketForbidden},
		} {
			var denied struct {
				Success bool
				Message string
				Data    common.RawMessage
			}
			resp := request(local, tc.target, nil, tc.grant)
			require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &denied), "%s %s", local.scope, tc.target)
			assert.False(t, denied.Success, "%s %s", local.scope, tc.target)
			assert.Equal(t, tc.wantErr.Error(), denied.Message, "%s %s", local.scope, tc.target)
			assert.Empty(t, denied.Data, "%s %s", local.scope, tc.target)
		}
	}

	var inbox service.AdtyNotificationInbox
	api(customer, notices, nil, &inbox)
	require.Len(t, inbox.Announcements, 2)
	assert.Equal(t, int64(2), inbox.UnreadPublications)
	for _, item := range inbox.Announcements {
		assert.Equal(t, fmt.Sprintf("/support#case-%d", created.Id), item["ticket_path"])
	}
	var mine detail
	api(customer, path, nil, &mine)
	require.Len(t, mine.Messages, 2)
	assert.Equal(t, complaint, mine.Messages[0].Body)
	assert.Equal(t, reply, mine.Messages[1].Body)
	assert.Equal(t, "support", mine.Messages[1].AuthorRole)
	assert.Equal(t, model.AdtyTicketWaitingUser, mine.Ticket.Status)
	assert.Contains(t, mine.Actions, "resolve")
	require.NotEmpty(t, mine.ImageGrants[upload.ID])
	customerImage := request(customer, imagePath, nil, mine.ImageGrants[upload.ID])
	assert.Equal(t, "image/png", customerImage.Header().Get("Content-Type"))
	assert.Equal(t, file.Body.Bytes(), customerImage.Body.Bytes())

	api(customer, path+"/status", gin.H{"status": "resolve"}, nil)
	var personal service.AdtyTicketList
	api(customer, tickets, nil, &personal)
	require.Len(t, personal.Tickets, 1)
	assert.Equal(t, created.Id, personal.Tickets[0].Id)
	assert.Equal(t, model.AdtyTicketResolved, personal.Tickets[0].Status)
}

func TestTelegramWebhookHasNoRequestRateLimit(t *testing.T) {
	_ = setupAuthMatrixTestDB(t)
	t.Setenv("ADTY_TELEGRAM_ALLOW_NETWORK", "1")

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

	// Ensure zero passkey, ollama, or physically deleted fake-403 routes remain registered in the Gin route table.
	deletedFake403 := map[string]bool{
		"POST /api/adty/site/apply":                true,
		"PUT /api/adty/site/customers/:id/pricing": true,
		"GET /api/adty/site/orders/summary":        true,
		"POST /api/adty/teams":                     true,
		"POST /api/adty/teams/:id/transfer":        true,
	}
	for _, ri := range engine.Routes() {
		lowerPath := strings.ToLower(ri.Path)
		assert.NotContains(t, lowerPath, "passkey", "retired passkey route must not be registered: %s %s", ri.Method, ri.Path)
		assert.NotContains(t, lowerPath, "ollama", "retired ollama route must not be registered: %s %s", ri.Method, ri.Path)
		assert.False(t, deletedFake403[ri.Method+" "+ri.Path], "deleted fake-403 route must not be registered: %s %s", ri.Method, ri.Path)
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
		// Retired fake-403 routes physically deleted under GAP-P2-14 (must return 404)
		{http.MethodPost, "/api/adty/site/apply"},
		{http.MethodPut, "/api/adty/site/customers/1/pricing"},
		{http.MethodPost, "/api/adty/teams"},
		{http.MethodPost, "/api/adty/teams/1/transfer"},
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
		{http.MethodGet, "/v1beta/models/gemini-example"},
	}

	for _, rt := range activeRoutes {
		resp := doReq(rt.method, rt.path)
		assert.NotEqual(t, http.StatusNotFound, resp.Code, "active route %s %s must remain registered", rt.method, rt.path)
	}
}

func TestVerifyRouteNotThrottledByCriticalRateLimit(t *testing.T) {
	db := setupAuthMatrixTestDB(t)
	bearer := issueTestDashboardBearer(t, db, "verify-root", common.RoleRootUser)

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
