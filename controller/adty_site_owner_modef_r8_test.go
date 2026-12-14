package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPG18OwnerEarningsFilterBeforePagination(t *testing.T) {
	db := setupTopUpAdminTestDB(t, true)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningDaily{}))
	owner := model.User{Username: "earnings-owner", Status: common.UserStatusEnabled}
	targetUser := model.User{Id: 700001, Username: "search_target", Status: common.UserStatusEnabled}
	otherUser := model.User{Username: "ordinary", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&targetUser).Error)
	require.NoError(t, db.Create(&otherUser).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "earnings-search", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	service.InvalidateAdtySiteCache()
	add := func(siteID, userID int, request, group, modelName string) {
		t.Helper()
		require.NoError(t, db.Create(&model.AdtySiteEarningDaily{SiteId: siteID, SiteOwnerUserId: owner.Id, UserId: userID,
			Day: request, Kind: model.AdtySiteEarningKindLine,
			LineMeta: model.AdtyJSONObject[model.AdtySiteEarningLineMeta]{Data: &model.AdtySiteEarningLineMeta{
				RequestId: request, Group: group, ModelName: modelName,
			}}}).Error)
	}
	add(site.Id, targetUser.Id, "target-request", "last-page", "target-model")
	for i := range 50 {
		add(site.Id, otherUser.Id, fmt.Sprintf("recent-%d", i), "standard", "ordinary-model")
	}
	add(site.Id+1, targetUser.Id, "foreign-request", "foreign-group", "target-model")
	request := func(query string) struct {
		Success bool `json:"success"`
		Data    []struct {
			RequestID string `json:"request_id"`
		} `json:"data"`
		Total  int64    `json:"total"`
		Groups []string `json:"groups"`
	} {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", owner.Id)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/site/earnings/lines?page_size=50&"+query, nil)
		GetAdtyOwnerEarningLines(c)
		var result struct {
			Success bool `json:"success"`
			Data    []struct {
				RequestID string `json:"request_id"`
			} `json:"data"`
			Total  int64    `json:"total"`
			Groups []string `json:"groups"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		require.True(t, result.Success)
		return result
	}
	for _, query := range []string{"search=target-request", "search=target-model", "search=search_target", fmt.Sprintf("search=%d", targetUser.Id), "group=last-page"} {
		result := request(query)
		assert.Equal(t, int64(1), result.Total, query)
		if assert.Len(t, result.Data, 1, query) {
			assert.Equal(t, "target-request", result.Data[0].RequestID)
		}
		assert.ElementsMatch(t, []string{"standard", "last-page"}, result.Groups)
	}
	assert.Empty(t, request("search=target%25").Data, "LIKE wildcards are literal search text")
	assert.Equal(t, int64(51), request("p=2").Total)
	assert.Len(t, request("p=2").Data, 1)
	require.NoError(t, db.Model(&targetUser).Update("username", "del700001").Error)
	require.NoError(t, db.Delete(&targetUser).Error)
	deleted := request("search=del700001")
	assert.Equal(t, int64(1), deleted.Total, "historical username search must match the displayed identity after soft deletion")
	if assert.Len(t, deleted.Data, 1) {
		assert.Equal(t, "target-request", deleted.Data[0].RequestID)
	}
	archived := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "earnings-archive", Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&archived).Error)
	archive := request(fmt.Sprintf("archived_site_id=%d&search=foreign-request", archived.Id))
	assert.Equal(t, int64(1), archive.Total)
	if assert.Len(t, archive.Data, 1) {
		assert.Equal(t, "foreign-request", archive.Data[0].RequestID)
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set("id", otherUser.Id)
	c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/adty/site/earnings/lines?archived_site_id=%d", archived.Id), nil)
	GetAdtyOwnerEarningLines(c)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestModeF_R8_P2_01_OwnerCustomersCSVExcludesSkippedEarning(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyTeamMember{},
	))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	owner := &model.User{
		Username: "r8_csv_owner",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		SiteId:   0,
	}
	require.NoError(t, db.Create(owner).Error)
	site := &model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r8-csv",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(site).Error)

	cust := &model.User{
		Username: "r8_csv_cust",
		Email:    "cust@example.com",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		SiteId:   site.Id,
	}
	require.NoError(t, db.Create(cust).Error)

	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId:          site.Id,
		SiteOwnerUserId: owner.Id,
		UserId:          cust.Id,
		Day:             "2026-12-02",
		Kind:            model.AdtySiteEarningUsage,
		Revenue:         decimal.RequireFromString("10.00"),
		Earning:         decimal.RequireFromString("2.50"),
		Status:          model.AdtySiteEarningAvailable,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId:          site.Id,
		SiteOwnerUserId: owner.Id,
		UserId:          cust.Id,
		Day:             "2026-12-02",
		Kind:            model.AdtySiteEarningSkipped,
		Revenue:         decimal.RequireFromString("20.00"),
		Earning:         decimal.RequireFromString("5.00"),
		Status:          model.AdtySiteEarningPending,
	}).Error)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/site/export?kind=customers", nil)
	c.Set("id", owner.Id)

	GetAdtyOwnerExport(c)
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, ",30.00,2.50\n", "customers CSV must include skipped revenue (30.00) while excluding skipped earning (2.50, not 7.50); got:\n%s", body)
	assert.NotContains(t, body, ",7.50")
}

// rules/04 §2.1: the owner stats keep the task-refund reduction and never show the recharge total.
func TestOwnerVisibleStatsKeepRefundAndHideTopUp(t *testing.T) {
	day := service.AdtySiteDayStats{Day: "2026-12-01", TopUpUSD: decimal.NewFromInt(50), RevenueUSD: decimal.NewFromInt(8), RefundUSD: decimal.NewFromInt(2)}
	out := adtyOwnerVisibleStats(&service.AdtySiteStats{Total: day, Series: []service.AdtySiteDayStats{day}})
	raw, err := common.Marshal(out)
	require.NoError(t, err)
	var decoded struct {
		Total  map[string]any   `json:"total"`
		Series []map[string]any `json:"series"`
	}
	require.NoError(t, common.Unmarshal(raw, &decoded))
	for _, row := range append(decoded.Series, decoded.Total) {
		assert.Equal(t, "2", row["refund_usd"])
		assert.NotContains(t, row, "topup_usd")
	}
}

func TestAdtySiteChatPublicSettings(t *testing.T) {
	db := setupR37LegalTest(t).db
	const prefix = "adty_site_setting."
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		prefix + "chat_provider": "salesmartly", prefix + "salesmartly_project": "project_1_2_3",
		prefix + "tawk_property_id": "main-prop", prefix + "tawk_widget_id": "main-widget",
	}))
	site := model.AdtySite{Id: 73, Subdomain: "public", RootDomain: "platform.test", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	get := func(current *model.AdtySite) map[string]any {
		t.Helper()
		c, rec := makeR37GinContext(http.MethodGet, "/api/adty/site", current, nil)
		if current != nil {
			c.Request.Host = service.AdtySiteDisplayHost(current)
		}
		GetAdtySite(c)
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		return decodeStatusResponse(t, rec)
	}
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.com")
	main := get(nil)
	assert.EqualValues(t, 0, main["site_id"])
	assert.Equal(t, "salesmartly", main["chat_provider"])
	assert.Equal(t, "project_1_2_3", main["salesmartly_project"])
	assert.Empty(t, main["tawk_property_id"])
	assert.Empty(t, main["tawk_widget_id"])
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{prefix + "chat_provider": "off"}))
	off := get(nil)
	assert.Equal(t, "off", off["chat_provider"])
	assert.Empty(t, off["tawk_property_id"])
	assert.Empty(t, off["tawk_widget_id"])
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{prefix + "chat_provider": "tawk"}))
	restored := get(nil)
	assert.Equal(t, "main-prop", restored["tawk_property_id"])
	assert.Equal(t, "main-widget", restored["tawk_widget_id"])
	cached := service.AdtySiteForHost("public.platform.test")
	require.NotNil(t, cached)
	for _, tc := range []struct {
		brand, provider, project, property, widget string
	}{
		{`{}`, "", "", "", ""},
		{`{"tawk_property_id":"legacy","tawk_widget_id":"widget"}`, "", "", "legacy", "widget"},
		{`{"tawk_property_id":" legacy ","tawk_widget_id":" widget "}`, "", "", "legacy", "widget"},
		{`{"tawk_property_id":"legacy"}`, "", "", "", ""},
		{`{"tawk_property_id":"bad/id","tawk_widget_id":"widget"}`, "", "", "", ""},
		{`{"chat_provider":"off","tawk_property_id":"p","tawk_widget_id":"w","salesmartly_project":"project_4_5_6","chat_origin":"https://ignored.example.com"}`, "off", "project_4_5_6", "", ""},
	} {
		require.NoError(t, db.Model(&site).Update("brand", tc.brand).Error)
		data := get(cached)
		assert.EqualValues(t, 73, data["site_id"])
		assert.Equal(t, tc.provider, data["chat_provider"])
		assert.Equal(t, tc.project, data["salesmartly_project"])
		assert.Equal(t, tc.property, data["tawk_property_id"])
		assert.Equal(t, tc.widget, data["tawk_widget_id"])
		assert.Equal(t, "https://chat.example.com", data["chat_origin"])
	}
	for _, raw := range []string{
		"", "http://chat.example.com", "https://", "https://*.example.com", "https://chat..example.com",
		"https://user@chat.example.com", "https://chat.example.com/", "https://chat.example.com/chat",
		"https://chat.example.com?", "https://chat.example.com?x=1", "https://chat.example.com#", "https://chat.example.com#chat",
	} {
		t.Setenv("ADTY_CHAT_ORIGIN", raw)
		assert.NotContains(t, get(nil), "chat_origin", raw)
	}
}

func TestAdtySiteChatPublicSettingsRecheckHost(t *testing.T) {
	db := setupR37LegalTest(t).db
	require.NoError(t, db.AutoMigrate(&model.User{}))
	checkAdtySiteChatPublicHosts(t, db)
}

func TestAdtySiteChatPublicSettingsRecheckHostPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.AdtySite{}, &model.AdtySiteDomain{}))
	checkAdtySiteChatPublicHosts(t, db)
}

func checkAdtySiteChatPublicHosts(t *testing.T, db *gorm.DB) {
	t.Helper()
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.net")
	cfg := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	settings := config.GlobalConfig.Get("adty_site_setting").(*adty_setting.SiteSetting)
	common.OptionMapRWMutex.Lock()
	wasEnabled, oldServer, oldAPI := cfg.Enabled, system_setting.ServerAddress, settings.APIBaseURL
	cfg.Enabled, system_setting.ServerAddress, settings.APIBaseURL = false, "http://localhost:3000", "https://api.main.test"
	common.OptionMapRWMutex.Unlock()
	oldTrusted := common.SessionCookieTrustedURLs
	common.SessionCookieTrustedURLs = []string{"https://panel.main.test"}
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		cfg.Enabled, system_setting.ServerAddress, settings.APIBaseURL = wasEnabled, oldServer, oldAPI
		common.OptionMapRWMutex.Unlock()
		common.SessionCookieTrustedURLs = oldTrusted
		service.InvalidateAdtySiteCache()
	})

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	engine.GET("/api/adty/site", GetAdtySite)
	get := func(host string, want int) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/adty/site", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-Host", "panel.main.test")
		engine.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, "%s: %s", host, rec.Body.String())
		if want != http.StatusOK {
			require.Empty(t, rec.Body.String())
			return nil
		}
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		return decodeStatusResponse(t, rec)
	}

	// First installation, then trusted default and separately configured API hosts.
	get("install.main.test", http.StatusOK)
	common.OptionMapRWMutex.Lock()
	cfg.Enabled = true
	common.OptionMapRWMutex.Unlock()
	get("install.main.test", http.StatusNotFound)
	get("localhost:3000", http.StatusOK)
	get("PANEL.main.test.:443", http.StatusOK)
	get("api.main.test", http.StatusOK)
	const apiKey = "adty_site_setting.api_base_url"
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		"ServerAddress": "https://www.main.test", apiKey: "https://api.main.test/",
		"adty_site_setting.chat_provider": "salesmartly", "adty_site_setting.salesmartly_project": "project_7_8_9",
	}))
	get("panel.main.test", http.StatusNotFound)
	get("localhost:3000", http.StatusNotFound)
	common.OptionMapRWMutex.Lock()
	system_setting.ServerAddress = "https://www.main.test"
	common.OptionMapRWMutex.Unlock()
	assert.Equal(t, "https://api.main.test", get("WWW.main.test.:8443", http.StatusOK)["api_base_url"])
	// A remote save changes SQL while the local host and contacts are still stale.
	before, err := model.ReadSiteChatOptions()
	require.NoError(t, err)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		"ServerAddress":                   "https://new.main.test",
		"adty_site_setting.support_email": "current@main.test",
		"adty_site_setting.telegram_url":  "https://t.me/current_support",
		"adty_site_setting.support_hours": "08:00-20:00",
	}))
	get("www.main.test", http.StatusNotFound)
	fresh := get("new.main.test", http.StatusOK)
	assert.EqualValues(t, 0, fresh["site_id"])
	assert.Equal(t, "current@main.test", fresh["support_email"])
	assert.Equal(t, "https://t.me/current_support", fresh["telegram_url"])
	assert.Equal(t, "08:00-20:00", fresh["support_hours"])
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{"adty_site_setting.telegram_url": ""}))
	assert.Empty(t, get("new.main.test", http.StatusOK)["telegram_url"])
	main := get("API.main.test:443", http.StatusOK)
	assert.EqualValues(t, 0, main["site_id"])
	assert.Equal(t, "project_7_8_9", main["salesmartly_project"])
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{"ServerAddress": "https://www.main.test", apiKey: ""}))
	get("api.main.test", http.StatusNotFound)
	assert.Empty(t, get("www.main.test", http.StatusOK)["api_base_url"])
	chat, err := model.ReadSiteChatOptions()
	require.NoError(t, err)
	assert.Equal(t, before, chat, "host changes must not affect the editor version")

	site := model.AdtySite{Subdomain: "public", RootDomain: "platform.test", Status: model.AdtySiteStatusActive,
		Brand: `{"chat_provider":"salesmartly","salesmartly_project":"project_1_2_3"}`}
	require.NoError(t, db.Create(&site).Error)
	web, api := service.AdtySiteDisplayHost(&site), fmt.Sprintf("api-s%d.platform.test", site.Id)
	engine.GET("/", GetHomePageContent)
	engine.GET("/api/notice", GetNotice)
	request := func(host, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
		require.Equal(t, want, rec.Code, "%s%s: %s", host, path, rec.Body.String())
		if want != http.StatusFound {
			assert.Empty(t, rec.Header().Get("Location"))
		}
		return rec
	}
	service.InvalidateAdtySiteCache()
	for _, host := range []string{web, api} {
		assert.EqualValues(t, site.Id, get(host, http.StatusOK)["site_id"])
	}
	domains := []model.AdtySiteDomain{
		{SiteId: site.Id, Hostname: "custom.example.net", Role: "site"},
		{SiteId: site.Id, Hostname: "api.example.net", Role: "base_url"},
		{SiteId: site.Id, Hostname: web, ManagedBy: "platform", Role: "site"},
		{SiteId: site.Id, Hostname: api, ManagedBy: "platform", Role: "base_url"},
	}
	for i := range domains {
		domains[i].Status = model.AdtySiteDomainPending
		require.NoError(t, db.Create(&domains[i]).Error)
	}
	// The previous snapshot still knows both generated names. Neither can
	// bypass a pending binding, but the activation probe must keep working.
	get(web, http.StatusNotFound)
	get(api, http.StatusNotFound)
	service.InvalidateAdtySiteCache()
	for _, d := range domains {
		get(d.Hostname, http.StatusNotFound)
		require.Nil(t, service.AdtySiteForHost(d.Hostname))
		rec := request(d.Hostname, service.AdtyDomainProbePath, http.StatusOK)
		var probe service.AdtyDomainProbeIdentity
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &probe))
		assert.Equal(t, service.AdtyDomainProbeIdentity{SiteID: site.Id, Role: d.Role, Hostname: d.Hostname}, probe)
	}
	// Force a real empty string in SQL instead of GORM's create default of serve.
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("site_id = ?", site.Id).
		Updates(map[string]any{"status": model.AdtySiteDomainActive, "desired_state": ""}).Error)
	service.InvalidateAdtySiteCache()
	for _, d := range domains {
		data := get(d.Hostname, http.StatusOK)
		assert.Equal(t, "project_1_2_3", data["salesmartly_project"])
		request(d.Hostname, "/", http.StatusOK)
		request(d.Hostname, "/api/notice", http.StatusOK)
		request(d.Hostname, service.AdtyDomainProbePath, http.StatusOK)
		assert.Equal(t, d.Role == model.AdtySiteDomainRoleBaseURL, service.AdtyHostAllowsRelay(d.Hostname))
		if d.Role == model.AdtySiteDomainRoleBaseURL {
			assert.Equal(t, "https://"+d.Hostname, data["api_base_url"])
		}
		// Only SQL changes on the remote writer. Neither the hot snapshot
		// nor an active certificate can authorize these paths afterward.
		require.NoError(t, db.Model(&d).Update("desired_state", "removed").Error)
		get(d.Hostname, http.StatusNotFound)
		request(d.Hostname, "/", http.StatusNotFound)
		request(d.Hostname, "/api/notice", http.StatusNotFound)
		request(d.Hostname, service.AdtyDomainProbePath, http.StatusNotFound)
		assert.False(t, service.AdtyHostAllowsRelay(d.Hostname))
		assert.Equal(t, http.StatusNotFound, service.AdtyAPIKeyHostStatus(site.Id, d.Hostname))
		service.InvalidateAdtySiteCache()
		require.Nil(t, service.AdtySiteForHost(d.Hostname))
		get(d.Hostname, http.StatusNotFound)
	}
	custom := &domains[0]
	require.NoError(t, db.Model(custom).Update("desired_state", "serve").Error)
	service.InvalidateAdtySiteCache()
	get(custom.Hostname, http.StatusOK)
	require.NoError(t, db.Model(custom).Update("site_id", site.Id+1).Error)
	get(custom.Hostname, http.StatusNotFound)
	require.NoError(t, db.Model(custom).Update("site_id", site.Id).Error)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosing).Error)
	get(custom.Hostname, http.StatusOK)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
	get(custom.Hostname, http.StatusForbidden)
	require.NoError(t, db.Model(custom).Update("desired_state", "redirect_only").Error)
	get(custom.Hostname, http.StatusForbidden)
	service.InvalidateAdtySiteCache()
	get(custom.Hostname, http.StatusForbidden)
	get(web, http.StatusNotFound)
	redirect := request(custom.Hostname, "/", http.StatusFound)
	assert.Equal(t, "https://www.main.test/", redirect.Header().Get("Location"))
	request(custom.Hostname, "/api/notice", http.StatusForbidden)
	require.NoError(t, db.Model(custom).Update("desired_state", "removed").Error)
	get(custom.Hostname, http.StatusNotFound)
	request(custom.Hostname, "/", http.StatusNotFound)
	request(custom.Hostname, "/api/notice", http.StatusNotFound)

	// A warm site cache cannot substitute for an interrupted SQL check.
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusActive).Error)
	require.NoError(t, db.Model(custom).Update("desired_state", "serve").Error)
	service.InvalidateAdtySiteCache()
	get(custom.Hostname, http.StatusOK)
	// Only the advertised endpoint lookup fails; don't silently replace it
	// with an empty address or a cached platform name.
	require.NoError(t, db.Migrator().RenameColumn(&model.AdtySiteDomain{}, "automation_state", "unavailable_state"))
	request(custom.Hostname, "/", http.StatusOK)
	get(custom.Hostname, http.StatusServiceUnavailable)
	require.NoError(t, db.Migrator().DropTable(&model.AdtySiteDomain{}))
	get(custom.Hostname, http.StatusServiceUnavailable)
	request(custom.Hostname, "/", http.StatusServiceUnavailable)
	request(custom.Hostname, "/api/notice", http.StatusServiceUnavailable)
	request(custom.Hostname, service.AdtyDomainProbePath, http.StatusServiceUnavailable)
	get("www.main.test", http.StatusServiceUnavailable)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{"adty_site_setting.chat_provider": "off"}))
	get("www.main.test", http.StatusOK)
	require.NoError(t, db.Migrator().DropTable(&model.AdtySite{}, &model.Option{}))
	service.InvalidateAdtySiteCache()
	get(custom.Hostname, http.StatusServiceUnavailable)
	get("www.main.test", http.StatusServiceUnavailable)
}

func TestAdtySiteChatDomainRemovalPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AdtySite{}, &model.AdtySiteDomain{}))
	cfg := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	wasEnabled := cfg.Enabled
	cfg.Enabled = true
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		cfg.Enabled = wasEnabled
		common.OptionMapRWMutex.Unlock()
	})
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.net")
	site := model.AdtySite{OwnerUserId: 7, Subdomain: "public", RootDomain: "shops.test", Status: model.AdtySiteStatusActive,
		Brand: `{"chat_provider":"salesmartly","salesmartly_project":"project_1_2_3"}`}
	require.NoError(t, db.Create(&site).Error)
	domain := model.AdtySiteDomain{SiteId: site.Id, Hostname: "store.customer.test", Status: model.AdtySiteDomainActive, AutomationState: "ready"}
	require.NoError(t, db.Create(&domain).Error)
	service.InvalidateAdtySiteCache()
	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	engine.GET("/api/adty/site", GetAdtySite)
	get := func(host string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/adty/site", nil)
		req.Host = host
		engine.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, "salesmartly", decodeStatusResponse(t, get(domain.Hostname))["chat_provider"])
	// Simulate a remote commit without publishing a cache invalidation.
	require.NoError(t, db.Model(&site).Update("brand", `{"chat_provider":"off"}`).Error)
	assert.Equal(t, "off", decodeStatusResponse(t, get(domain.Hostname))["chat_provider"])
	assert.Equal(t, "off", decodeStatusResponse(t, get(fmt.Sprintf("api-s%d.shops.test", site.Id)))["chat_provider"])
	require.NoError(t, service.RemoveAdtySiteDomain(t.Context(), site.OwnerUserId, domain.Id))
	require.NoError(t, db.First(&domain, domain.Id).Error)
	require.Equal(t, "removed", domain.DesiredState)
	require.Equal(t, model.AdtySiteDomainActive, domain.Status)
	assert.Equal(t, http.StatusNotFound, get(domain.Hostname).Code)
	assert.Equal(t, "off", decodeStatusResponse(t, get("public.shops.test"))["chat_provider"])
}

func TestAdtySiteChatLegacySupportPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtySiteDomain{}, &model.User{}, &model.AuditIntent{}, &model.AuditLog{}))
	t.Setenv("ADTY_CHAT_ORIGIN", "")
	owner := model.User{Username: "legacy_chat_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	root := model.User{Username: "legacy_chat_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&root).Error)
	const original = `{"tawk_property_id":"p","tawk_widget_id":"w","support_contact":"first","docs_url":"https://docs.adtyai.com","legacy_meta":{"n":7}}`
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "legacy", RootDomain: "shops.test", Status: model.AdtySiteStatusActive, Brand: original}
	require.NoError(t, db.Create(&site).Error)
	public := func() map[string]any {
		c, rec := makeR37GinContext(http.MethodGet, "/api/adty/site", &site, nil)
		c.Request.Host = service.AdtySiteDisplayHost(&site)
		GetAdtySite(c)
		return decodeStatusResponse(t, rec)
	}
	base := map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "p", "tawk_widget_id": "w"}
	off := map[string]string{"chat_provider": "off"}
	// Historical documentation may now point at a platform domain. A support
	// edit must neither resubmit that URL nor discard unrecognized metadata.
	base["docs_url"] = "https://docs.adtyai.com"
	mixed := map[string]string{"chat_provider": "off", "docs_url": "http://docs.example.net"}
	require.ErrorContains(t, service.SaveAdtyBrandPatch(site.Id, owner.Id, mixed, base, nil), "Documentation link")
	delete(base, "docs_url")
	require.NoError(t, service.SaveAdtyBrandPatch(site.Id, owner.Id, off, base, nil))
	assert.Empty(t, public()["tawk_property_id"])
	admin := func(change, expected map[string]string) error {
		_, _, err := service.AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, service.AdtySiteAdjust{
			Brand: change, ExpectedBrand: expected, Reason: "Live chat handoff",
		})
		return err
	}
	require.ErrorContains(t, admin(map[string]string{"tawk_widget_id": "stale"}, nil), "Setting changed")
	base["chat_provider"] = "off"
	require.NoError(t, admin(map[string]string{"chat_provider": "tawk"}, base))
	require.NoError(t, service.SaveAdtyBrandPatch(site.Id, owner.Id, map[string]string{"support_contact": "second"}, map[string]string{"support_contact": "first"}, nil))
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosing).Error)
	assert.Equal(t, "w", public()["tawk_widget_id"])
	require.ErrorContains(t, admin(off, base), "Setting changed")
	base["chat_provider"] = "tawk"
	require.NoError(t, admin(off, base))
	disabled := public()
	assert.Equal(t, "off", disabled["chat_provider"])
	assert.Empty(t, disabled["tawk_property_id"])
	assert.Empty(t, disabled["tawk_widget_id"])
	assert.Equal(t, "second", disabled["support_contact"])
	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "adty.site.adjust").Last(&audit).Error)
	assert.Equal(t, root.Role, audit.ActorRole)
	assert.Equal(t, "Live chat handoff", audit.Reason)
	stored, err := service.GetAdtySite(site.Id)
	require.NoError(t, err)
	assert.JSONEq(t, `{"chat_provider":"off","tawk_property_id":"p","tawk_widget_id":"w","support_contact":"second","docs_url":"https://docs.adtyai.com","legacy_meta":{"n":7}}`, stored.Brand)
}

func TestAdtySiteChatOwnerAndAdminPatches(t *testing.T) {
	db, root := setupWave2ControlPlaneTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyEpayChannel{}, &model.AdtyGroup{}))
	owner := model.User{Username: "chat_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{
		OwnerUserId: owner.Id, Subdomain: "chat-owner", RootDomain: "example.com", Status: model.AdtySiteStatusActive,
		Brand: `{"name":"Cloud","tawk_property_id":"bad/prop","tawk_widget_id":"bad/widget"}`,
	}
	require.NoError(t, db.Create(&site).Error)
	host := service.AdtySiteDisplayHost(&site)
	require.NotNil(t, service.AdtySiteForHost(host)) // Prime the snapshot before either writer runs.

	put := func(admin bool, patch, expected map[string]string, wantError string) map[string]any {
		t.Helper()
		body := gin.H{"brand": patch}
		if expected != nil {
			body["expected_brand"] = expected
		}
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		if admin {
			id := strconv.Itoa(site.Id)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+id, bytes.NewReader(raw))
			c.Params = gin.Params{{Key: "id", Value: id}}
			root.apply(c, root.issueProof(t, service.AdtyAdminSiteAdjustOperation(site.Id, "adjust")))
			AdjustAdtyAdminSite(c)
		} else {
			c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/self", bytes.NewReader(raw))
			c.Set("id", owner.Id)
			PutAdtyOwnerSite(c)
		}
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var result struct {
			Success bool           `json:"success"`
			Message string         `json:"message"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		require.Equal(t, wantError == "", result.Success, rec.Body.String())
		if wantError != "" {
			require.Contains(t, result.Message, wantError)
			return nil
		}
		if !admin {
			brand, ok := result.Data["brand"].(map[string]any)
			require.True(t, ok, "owner response must include a brand object")
			return brand
		}
		encoded, ok := result.Data["brand"].(string)
		require.True(t, ok, "admin response must keep brand as a JSON string")
		var brand map[string]any
		require.NoError(t, common.UnmarshalJsonStr(encoded, &brand))
		return brand
	}

	// Legacy Tawk clients patch a single field, with no admin baseline.
	partial := put(false, map[string]string{"tawk_property_id": "p"}, map[string]string{"tawk_property_id": "bad/prop"}, "")
	assert.Equal(t, "bad/widget", partial["tawk_widget_id"])
	put(true, map[string]string{"tawk_widget_id": "widget"}, nil, "")
	base := map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "p", "tawk_widget_id": "widget"}
	put(false, map[string]string{"chat_provider": "off"}, map[string]string{"chat_provider": ""}, "Setting changed since editing began")
	require.NoError(t, db.Create(&model.AdtySiteDomain{SiteId: site.Id, Hostname: "custom.example.net", Status: model.AdtySiteDomainActive, Role: model.AdtySiteDomainRoleSite}).Error)
	for _, origin := range []string{"", "https://" + host, "https://custom.example.net", "https://api-s" + strconv.Itoa(site.Id) + "." + site.RootDomain} {
		t.Setenv("ADTY_CHAT_ORIGIN", origin)
		put(false, map[string]string{"chat_provider": "salesmartly", "salesmartly_project": "project_1_2_3"}, base, "HTTPS chat origin")
	}
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.net")
	updated := put(false, map[string]string{"chat_provider": "salesmartly", "salesmartly_project": "project_1_2_3"}, base, "")
	assert.Equal(t, "salesmartly", updated["chat_provider"])
	assert.Equal(t, "project_1_2_3", updated["salesmartly_project"])
	assert.Equal(t, "salesmartly", service.AdtyBrandFor(service.AdtySiteForHost(host)).ChatProvider)
	put(true, map[string]string{"tawk_widget_id": "stale", "name": "lost"}, base, "Setting changed since editing began")
	put(true, map[string]string{"tawk_widget_id": "legacy-edit"}, nil, "Setting changed since editing began")

	base["chat_provider"], base["salesmartly_project"] = "salesmartly", "project_1_2_3"
	put(true, map[string]string{"salesmartly_project": "project_1_2_3.js"}, base, "salesmartly_project")
	put(false, map[string]string{"salesmartly_project": "project_1_2_3 "}, base, "salesmartly_project")
	put(false, map[string]string{"chat_origin": "https://not-allowed.example.com"}, nil, service.ErrAdtySiteBrandInvalid.Error())
	put(true, map[string]string{"logo_url": ""}, nil, service.ErrAdtySiteBrandInvalid.Error())
	updated = put(true, map[string]string{"salesmartly_project": "project_4_5_6"}, base, "")
	assert.Equal(t, "Cloud", updated["name"])
	assert.Equal(t, "salesmartly", updated["chat_provider"])
	assert.Equal(t, "project_4_5_6", updated["salesmartly_project"])
	assert.Equal(t, "widget", updated["tawk_widget_id"])
	put(false, map[string]string{"chat_provider": "off"}, base, "Setting changed since editing began")
	cached := service.AdtyBrandFor(service.AdtySiteForHost(host))
	assert.Equal(t, "salesmartly", cached.ChatProvider)
	assert.Equal(t, "project_4_5_6", cached.SalesmartlyProject)
	// A stale chat snapshot does not block an unrelated brand edit.
	updated = put(false, map[string]string{"notice": "hello"}, base, "")
	assert.Equal(t, "project_4_5_6", updated["salesmartly_project"])
	ownerAudits, err := model.CountAdtySiteAuditActions(db, site.Id, "brand_update", owner.Id, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 3, ownerAudits)
	adminAudits, err := model.CountAdtySiteAuditActions(db, site.Id, "adjust", root.user.Id, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 2, adminAudits)
	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "adty.site.adjust").Last(&audit).Error)
	require.Contains(t, audit.BeforeValue, "project_1_2_3")
	require.Contains(t, audit.AfterValue, "project_4_5_6")
	put(false, map[string]string{"support_contact": "first"}, map[string]string{"support_contact": ""}, "")
	put(true, map[string]string{"support_contact": "wrong"}, map[string]string{"support_contact": ""}, "Setting changed since editing began")
	put(true, map[string]string{"support_contact": "second"}, map[string]string{"support_contact": "first"}, "")
	base["salesmartly_project"] = "project_4_5_6"
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("brand", `{"name":"Cloud","chat_provider":"salesmartly","salesmartly_project":"project_4_5_6","tawk_property_id":"p","tawk_widget_id":"widget","support_contact":"second","docs_url":"https://retired-chat-docs.example.net/docs","legacy_meta":{"source":"old-admin","value":7}}`).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{SiteId: site.Id, Hostname: "retired-chat-docs.example.net", Status: model.AdtySiteDomainRemoved, Role: model.AdtySiteDomainRoleSite}).Error)
	off := service.AdtySiteAdjust{Brand: map[string]string{"chat_provider": "off"}, ExpectedBrand: base, Reason: "Emergency disable"}
	adjust := func(role int, change service.AdtySiteAdjust) error {
		_, _, err := service.AdjustAdtySiteWithAuditForActor(site.Id, root.user.Id, role, false, change)
		return err
	}
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusPending).Error)
	require.ErrorIs(t, adjust(common.RoleRootUser, off), service.ErrAdtySiteStatus)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosing).Error)
	require.ErrorIs(t, adjust(common.RoleAdminUser, off), service.ErrAdtySiteStatus)
	bad := off
	bad.Reason = " "
	require.ErrorIs(t, adjust(common.RoleRootUser, bad), service.ErrAdtySiteStatus)
	bad = off
	bad.Brand = map[string]string{"chat_provider": "off", "name": "changed"}
	require.ErrorIs(t, adjust(common.RoleRootUser, bad), service.ErrAdtySiteStatus)
	bad.Brand = map[string]string{"chat_provider": "tawk"}
	require.ErrorIs(t, adjust(common.RoleRootUser, bad), service.ErrAdtySiteStatus)
	// Exercise the actual closing-site route handler with and without its proof.
	raw, err := common.Marshal(gin.H{"brand": off.Brand, "expected_brand": off.ExpectedBrand, "reason": off.Reason})
	require.NoError(t, err)
	for _, withProof := range []bool{false, true} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		id := strconv.Itoa(site.Id)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+id, bytes.NewReader(raw))
		c.Params = gin.Params{{Key: "id", Value: id}}
		var proof string
		if withProof {
			proof = root.issueProof(t, service.AdtyAdminSiteAdjustOperation(site.Id, "adjust"))
		}
		root.apply(c, proof)
		AdjustAdtyAdminSite(c)
		if !withProof {
			require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "SECURITY_PROOF_REQUIRED")
			continue
		}
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"success":true`)
	}
	current, err := service.GetAdtySite(site.Id)
	require.NoError(t, err)
	result := service.AdtyBrandFor(current)
	require.Equal(t, "off", result.ChatProvider)
	require.Equal(t, "project_4_5_6", result.SalesmartlyProject)
	require.Equal(t, "second", result.SupportContact)
	var stored map[string]any
	require.NoError(t, common.UnmarshalJsonStr(current.Brand, &stored))
	assert.Equal(t, "https://retired-chat-docs.example.net/docs", stored["docs_url"])
	assert.Equal(t, map[string]any{"source": "old-admin", "value": float64(7)}, stored["legacy_meta"])
	audit = model.AuditLog{}
	require.NoError(t, db.Where("action = ?", "adty.site.adjust").Order("id DESC").First(&audit).Error)
	assert.Contains(t, audit.BeforeValue, "retired-chat-docs.example.net")
	assert.Contains(t, audit.BeforeValue, "old-admin")
	assert.Contains(t, audit.AfterValue, "retired-chat-docs.example.net")
	assert.Contains(t, audit.AfterValue, "old-admin")
}
