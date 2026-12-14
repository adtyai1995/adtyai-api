package controller

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestValidateAdtyChatConfig(t *testing.T) {
	maxProject := "project_1_2_" + strings.Repeat("3", 84)
	for _, tc := range []struct {
		provider, project, property, widget string
		valid                               bool
	}{
		{"", "", "", "", true},
		{"", "", "legacy", "", true},
		{"off", "project_1_2_3", "", "", true},
		{"tawk", "", "a-b_9", "widget", true},
		{"salesmartly", maxProject, "", "", true},
		{"unknown", "", "", "", false},
		{"salesmartly", "", "p", "w", false},
		{"salesmartly", maxProject + "3", "", "", false},
		{"off", "project_1_2_3.js", "", "", false},
		{"salesmartly", "project_1_2_a", "", "", false},
		{"tawk", "", " ", "widget", false},
		{"tawk", "", "p", "", false},
		{"salesmartly", "project_1_2_3", "p/path", "w", false},
		{"off", "", "", strings.Repeat("x", 65), false},
	} {
		err := service.ValidateAdtyChatConfig(tc.provider, tc.project, tc.property, tc.widget)
		assert.Equal(t, tc.valid, err == nil, "%+v: %v", tc, err)
	}
}

func TestSiteChatOption(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		checkSiteChatOption(t, setupOptionBEpusdtTestDB(t))
	})
	t.Run("PG18", func(t *testing.T) {
		dsn := os.Getenv("ADTY_TEST_PG_DSN")
		if dsn == "" {
			t.Skip("ADTY_TEST_PG_DSN not set")
		}
		schema := fmt.Sprintf("adty_chat_%d", time.Now().UnixNano())
		cfg, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		cfg.RuntimeParams["search_path"] = schema
		db, err := gorm.Open(postgres.New(postgres.Config{Conn: stdlib.OpenDB(*cfg)}))
		require.NoError(t, err)
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		t.Logf("PostgreSQL server_version_num=%d", version)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
		defer func() { assert.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) }()
		mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		t.Cleanup(func() { common.SetDatabaseTypes(mainType, logType) })
		checkSiteChatOption(t, setupOptionTestDB(t, db))
	})
}

func checkSiteChatOption(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtySiteDomain{}))
	const prefix = "adty_site_setting."
	const key = prefix + "chat"
	const sale = `{"chat_provider":"salesmartly","salesmartly_project":"project_1_2_3","tawk_property_id":"p","tawk_widget_id":"w"}`
	const tawk = `{"chat_provider":"tawk","salesmartly_project":"","tawk_property_id":"prop","tawk_widget_id":"widget"}`
	old := adty_setting.GetSiteSetting()
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			prefix + "chat_provider": old.ChatProvider, prefix + "salesmartly_project": old.SalesmartlyProject,
			prefix + "tawk_property_id": old.TawkPropertyID, prefix + "tawk_widget_id": old.TawkWidgetID,
		}))
	})
	code, resp := callUpdateOptionWithProof(t, key, sale, false)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", resp["code"])
	for _, field := range []string{"chat_provider", "salesmartly_project"} {
		code, resp = callUpdateOptionWithProof(t, prefix+field, "off", false)
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Equal(t, false, resp["success"])
	}
	initialVersion := getOptionsForTest(t)["SiteChatVersion"]
	require.NotEmpty(t, initialVersion)
	for _, raw := range []any{
		map[string]string{"chat_provider": "off"},
		`{"chat_provider":"off"}`,
		strings.Replace(sale, `"p"`, `null`, 1),
		strings.Replace(sale, "salesmartly", "", 1),
		strings.Replace(sale, "project_1_2_3", "project_1_2_3.js", 1),
	} {
		_, resp = callUpdateOptionWithProof(t, key, raw, true, initialVersion)
		assert.Equal(t, false, resp["success"], raw)
	}
	var count int64
	require.NoError(t, db.Model(&model.Option{}).Count(&count).Error)
	assert.Zero(t, count)
	for _, id := range []string{"1e3", "1000"} {
		_, resp = callUpdateOption(t, prefix+"tawk_property_id", "  "+id+"  ")
		require.Equal(t, true, resp["success"], resp)
		require.Equal(t, id, getOptionsForTest(t)[prefix+"tawk_property_id"])
	}
	var legacyAudit model.AuditLog
	require.NoError(t, db.Where("action = ?", "option.update").Last(&legacyAudit).Error)
	assert.Equal(t, "1e3", legacyAudit.BeforeValue)
	assert.Equal(t, "1000", legacyAudit.AfterValue)
	_, resp = callUpdateOption(t, prefix+"tawk_property_id", "legacy")
	require.Equal(t, true, resp["success"], resp)
	_, resp = callUpdateOption(t, prefix+"tawk_widget_id", "")
	require.Equal(t, true, resp["success"], resp)
	assert.Empty(t, adty_setting.GetSiteSetting().ChatProvider)
	version := getOptionsForTest(t)["SiteChatVersion"]
	require.NotEqual(t, initialVersion, version)
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.net")
	code, resp = callUpdateOption(t, key, sale)
	require.Equal(t, http.StatusConflict, code, resp)
	for _, origin := range []string{"", "https://example.com", "http://chat.example.org"} {
		t.Setenv("ADTY_CHAT_ORIGIN", origin)
		_, resp = callUpdateOptionWithProof(t, key, sale, true, version)
		require.Equal(t, false, resp["success"], resp)
		require.Contains(t, resp["message"], "HTTPS chat origin")
	}
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.example.net")
	_, resp = callUpdateOptionWithProof(t, key, sale, true, version)
	require.Equal(t, true, resp["success"], resp)
	opts := getOptionsForTest(t)
	assert.NotContains(t, opts, key)
	assert.Equal(t, opts["SiteChatVersion"], resp["version"])
	code, resp = callUpdateOptionWithProof(t, key, tawk, true, version)
	require.Equal(t, http.StatusConflict, code, resp)
	require.Equal(t, opts["SiteChatVersion"], getOptionsForTest(t)["SiteChatVersion"])
	assert.Equal(t, "salesmartly", opts[prefix+"chat_provider"])
	assert.Equal(t, "project_1_2_3", opts[prefix+"salesmartly_project"])
	assert.Equal(t, "p", opts[prefix+"tawk_property_id"])
	assert.Equal(t, "w", opts[prefix+"tawk_widget_id"])
	var audit model.AuditLog
	require.NoError(t, db.Where("action = ?", "option.update").Last(&audit).Error)
	assert.JSONEq(t, `{"chat_provider":"","salesmartly_project":"","tawk_property_id":"legacy","tawk_widget_id":""}`, audit.BeforeValue)
	assert.JSONEq(t, sale, audit.AfterValue)
	_, resp = callUpdateOptionWithProof(t, key, tawk, true, opts["SiteChatVersion"])
	require.Equal(t, true, resp["success"], resp)
	_, resp = callUpdateOption(t, prefix+"tawk_widget_id", "")
	assert.Equal(t, false, resp["success"])

	// Reject the last option upsert after the provider and project were written.
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX chat_ids_test ON options(value) WHERE key IN ('adty_site_setting.tawk_property_id','adty_site_setting.tawk_widget_id')`).Error)
	_, resp = callUpdateOptionWithProof(t, key, strings.Replace(sale, `"w"`, `"p"`, 1), true, getOptionsForTest(t)["SiteChatVersion"])
	assert.Equal(t, false, resp["success"])
	var rows []model.Option
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 4)
	stored := map[string]string{}
	for _, row := range rows {
		stored[strings.TrimPrefix(row.Key, prefix)] = row.Value
	}
	encoded, err := common.Marshal(stored)
	require.NoError(t, err)
	assert.JSONEq(t, tawk, string(encoded))
	site := adty_setting.GetSiteSetting()
	assert.Equal(t, "tawk", site.ChatProvider)
	assert.Empty(t, site.SalesmartlyProject)
	assert.Equal(t, "prop", site.TawkPropertyID)
	assert.Equal(t, "widget", site.TawkWidgetID)
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "option.update").Count(&count).Error)
	assert.Equal(t, int64(6), count)
	code, resp = callUpdateOption(t, prefix+"tawk_property_id", "stale-id")
	require.Equal(t, http.StatusConflict, code, resp)
	require.Equal(t, "prop", getOptionsForTest(t)[prefix+"tawk_property_id"])
	t.Run("DomainSeparation", func(t *testing.T) { checkChatDomainSeparation(t, db, sale) })
	t.Run("LegacyRepair", func(t *testing.T) {
		// A legacy form can only repair one ID per request. Never publish
		// the half-repaired pair or normalize the other field in storage.
		const host = "console.business.net"
		require.NoError(t, model.SaveOptionsTx(db, map[string]string{
			"ServerAddress":          "https://" + host,
			prefix + "chat_provider": "", prefix + "salesmartly_project": "",
			prefix + "tawk_property_id": "old/prop", prefix + "tawk_widget_id": "old/widget",
		}))
		_, result := callUpdateOption(t, prefix+"tawk_property_id", "bad/id")
		require.Equal(t, false, result["success"])
		_, result = callUpdateOption(t, prefix+"tawk_property_id", "  new-prop  ")
		require.Equal(t, true, result["success"], result)
		saved := getOptionsForTest(t)
		assert.Equal(t, "new-prop", saved[prefix+"tawk_property_id"])
		assert.Equal(t, "old/widget", saved[prefix+"tawk_widget_id"])
		public := func() map[string]any {
			c, rec := makeR37GinContext(http.MethodGet, "/api/adty/site", nil, nil)
			c.Request.Host = host
			GetAdtySite(c)
			return decodeStatusResponse(t, rec)
		}
		half := public()
		assert.Empty(t, half["tawk_property_id"])
		assert.Empty(t, half["tawk_widget_id"])
		_, result = callUpdateOption(t, prefix+"tawk_widget_id", "  new-widget  ")
		require.Equal(t, true, result["success"], result)
		complete := public()
		assert.Equal(t, "new-prop", complete["tawk_property_id"])
		assert.Equal(t, "new-widget", complete["tawk_widget_id"])
	})
}

// A second API node can commit after GET and before our provider row lock.
func TestSiteChatVersionAfterConcurrentCommitPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	setupOptionControllerTest(t, db)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{"adty_site_setting.chat_provider": "tawk"}))
	version := getOptionsForTest(t)["SiteChatVersion"]
	raw := `{"chat_provider":"tawk","salesmartly_project":"","tawk_property_id":"edited","tawk_widget_id":"widget"}`
	c, rec := prepareOptionUpdate(t, model.SiteChatOptionKey, raw, true, version)
	hold := db.Begin()
	require.NoError(t, hold.Error)
	defer hold.Rollback()
	var pid int
	require.NoError(t, hold.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	require.NoError(t, model.SaveOptionsTx(hold, map[string]string{"adty_site_setting.chat_provider": "off"}))
	done := make(chan struct{})
	go func() { defer close(done); UpdateOption(c) }()
	assert.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "the old form must wait on the provider row")
	err := hold.Commit().Error
	<-done
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	current := getOptionsForTest(t)
	require.Equal(t, "off", current["adty_site_setting.chat_provider"])
	require.NotEqual(t, version, current["SiteChatVersion"])
	require.NotEqual(t, "edited", current["adty_site_setting.tawk_property_id"])
}

func checkChatDomainSeparation(t *testing.T, db *gorm.DB, sale string) {
	t.Helper()
	const apiKey = "adty_site_setting.api_base_url"
	const projectKey = "adty_site_setting.salesmartly_project"
	const providerKey = "adty_site_setting.chat_provider"
	const chat = "ADTY_CHAT_ORIGIN"
	// Persisted options must win even before this node receives a reload.
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		"ServerAddress": "https://console.business.net:8443", apiKey: "https://api.business.net",
		"adty_reseller_setting.edge_main_site_host":    "edge.business.net",
		"adty_reseller_setting.edge_main_site_enabled": "true",
	}))
	other := model.AdtySite{Id: 71, OwnerUserId: 71, Subdomain: "other", RootDomain: "shops.business.net", Status: model.AdtySiteStatusActive}
	own := model.AdtySite{Id: 72, OwnerUserId: 72, Subdomain: "own", RootDomain: other.RootDomain, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, db.Create(&own).Error)
	for _, domain := range []model.AdtySiteDomain{
		{SiteId: other.Id, Hostname: "store.business.org", Role: model.AdtySiteDomainRoleSite, Status: model.AdtySiteDomainActive},
		{SiteId: other.Id, Hostname: "api.business.org", Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainActive},
		{SiteId: other.Id, Hostname: "pending.business.org", Status: model.AdtySiteDomainPending},
		{SiteId: other.Id, Hostname: "failed.business.org", Status: model.AdtySiteDomainFailed},
		{SiteId: other.Id, Hostname: "retired.business.org", Status: model.AdtySiteDomainRemoved},
		{SiteId: other.Id, Hostname: "api-s72.shops.business.net", Role: model.AdtySiteDomainRoleSite, Status: model.AdtySiteDomainActive},
	} {
		require.NoError(t, db.Create(&domain).Error)
	}
	version := getOptionsForTest(t)["SiteChatVersion"]
	baseline := map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "", "tawk_widget_id": ""}
	patch := map[string]string{"chat_provider": "salesmartly", "salesmartly_project": "project_1_2_3"}
	for _, host := range []string{
		"console.business.net", "api.business.net", "edge.business.net", "OTHER.shops.business.net", "api-s71.shops.business.net",
		"api-s72-1.shops.business.net", "store.business.org", "API.business.org", "pending.business.org", "failed.business.org",
	} {
		t.Setenv(chat, "https://"+host)
		require.Empty(t, service.AdtyChatOrigin("own.shops.business.net"), host)
		_, resp := callUpdateOptionWithProof(t, model.SiteChatOptionKey, sale, true, version)
		require.Equal(t, false, resp["success"], host)
		require.Contains(t, resp["message"], "HTTPS chat origin", host)
		require.ErrorIs(t, service.SaveAdtyBrandPatch(own.Id, own.OwnerUserId, patch, baseline, nil), service.ErrAdtyChatUnavailable, host)
	}
	require.Equal(t, version, getOptionsForTest(t)["SiteChatVersion"])
	require.NoError(t, db.First(&own, own.Id).Error)
	assert.Empty(t, own.Brand)

	// The same host can be used after removal. A subsequent uncommitted
	// rebind must be visible to the caller's transaction, not the site cache.
	t.Setenv(chat, "https://RETIRED.business.org")
	require.Equal(t, "https://retired.business.org", service.AdtyChatOrigin("example.com"))
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.AdtySiteDomain{}).Where("hostname = ?", "retired.business.org").Update("status", model.AdtySiteDomainPending).Error; err != nil {
			return err
		}
		return service.ValidateAdtyChatOriginTx(tx, "example.com")
	})
	require.ErrorIs(t, err, service.ErrAdtyChatUnavailable)
	_, resp := callUpdateOptionWithProof(t, model.SiteChatOptionKey, sale, true, version)
	require.Equal(t, true, resp["success"], resp)
	version = resp["version"].(string)
	t.Setenv(chat, "https://store.business.org")
	_, resp = callUpdateOptionWithProof(t, model.SiteChatOptionKey, strings.Replace(sale, "project_1_2_3", "project_4_5_6", 1), true, version)
	require.Equal(t, false, resp["success"], resp)
	// Disabling and saving IDs for later must not require a usable origin.
	off := strings.Replace(sale, `"salesmartly"`, `"off"`, 1)
	_, resp = callUpdateOptionWithProof(t, model.SiteChatOptionKey, off, true, version)
	require.Equal(t, true, resp["success"], resp)
	options := getOptionsForTest(t)
	assert.Equal(t, "off", options[providerKey])
	assert.Equal(t, "project_1_2_3", options[projectKey])
	draft := strings.Replace(off, "project_1_2_3", "project_4_5_6", 1)
	_, resp = callUpdateOptionWithProof(t, model.SiteChatOptionKey, draft, true, options["SiteChatVersion"])
	require.Equal(t, true, resp["success"], resp)
	assert.Equal(t, "project_4_5_6", getOptionsForTest(t)[projectKey])
	for _, key := range []string{"ServerAddress", apiKey} {
		_, resp = callUpdateOption(t, key, "https://STORE.business.org.:8443/")
		require.Equal(t, false, resp["success"], resp)
		require.Contains(t, resp["message"], "HTTPS chat origin")
	}
	t.Setenv(chat, "https://independent.business.org")
	// The Edge state committed on a different node supersedes local memory.
	_, resp = callUpdateOption(t, "ServerAddress", "https://next.business.net")
	require.Equal(t, false, resp["success"], resp)
	require.Contains(t, resp["message"], "main site hostname")
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{"adty_reseller_setting.edge_main_site_enabled": "false"}))
	for _, key := range []string{"ServerAddress", apiKey} {
		for _, host := range []string{"store.business.org", "pending.business.org", "other.shops.business.net", "api-s71-1.shops.business.net"} {
			_, resp = callUpdateOption(t, key, "https://"+host)
			require.Equal(t, false, resp["success"], resp)
			require.Contains(t, resp["message"], "used by another site")
		}
	}
}

func TestSiteChatDomainReservation(t *testing.T) {
	db, root := setupWave2ControlPlaneTestDB(t)
	cfg := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	old := *cfg
	cfg.Enabled, cfg.CustomDomainEnabled = true, true
	cfg.RootDomains = []string{"shops.business.net"}
	cfg.AliyunDomain, cfg.CnameTarget = cfg.RootDomains[0], "edge.business.net"
	cfg.CloudflareApiToken, cfg.CloudflareZoneId = "test", "test"
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*cfg = old
		common.OptionMapRWMutex.Unlock()
	})
	cost := decimal.RequireFromString("0.80")
	require.NoError(t, db.Create(&model.AdtySiteTier{Code: "std", Name: "Standard", CostFactor: &cost, Enabled: true}).Error)
	owner := &service.AdtyNewOwnerInput{Username: "domain_owner", Password: "OwnerPass123!"}
	for _, tc := range []struct {
		host, label string
		managed     bool
	}{
		{"help", "help", false},
		{"api-s1", "", false},
		{"api-s1", "other", true},
	} {
		common.OptionMapRWMutex.Lock()
		cfg.DomainAutomationEnabled = tc.managed
		common.OptionMapRWMutex.Unlock()
		t.Setenv("ADTY_CHAT_ORIGIN", "https://"+tc.host+".shops.business.net")
		_, _, _, err := service.OpenAdtySiteWithAudit(0, tc.label, model.AdtySiteOpenedByAdmin, service.AdtySitePreset{OperatorId: root.user.Id, NewOwner: owner})
		require.ErrorIs(t, err, service.ErrAdtySiteSubdomainUsed, tc.host)
	}
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.business.org")
	for _, managed := range []bool{false, true} {
		common.OptionMapRWMutex.Lock()
		cfg.DomainAutomationEnabled = managed
		common.OptionMapRWMutex.Unlock()
		require.NoError(t, model.SaveOptionsTx(db, map[string]string{"ServerAddress": "https://console.shops.business.net"}))
		_, _, _, err := service.OpenAdtySiteWithAudit(0, "console", model.AdtySiteOpenedByAdmin, service.AdtySitePreset{OperatorId: root.user.Id, NewOwner: owner})
		require.ErrorIs(t, err, service.ErrAdtySiteSubdomainUsed)
	}
	var count int64
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", owner.Username).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&model.AdtySite{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Create(&model.AdtySite{OwnerUserId: 42, Subdomain: "shop", RootDomain: "shops.business.net", Status: model.AdtySiteStatusActive}).Error)
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.business.org")
	for _, role := range []string{model.AdtySiteDomainRoleSite, model.AdtySiteDomainRoleBaseURL} {
		_, err := service.AddAdtySiteDomainWithRole(t.Context(), 42, "CHAT.business.org.", role)
		require.ErrorIs(t, err, service.ErrAdtyCustomDomainInvalid)
	}
	_, err := service.AddAdtySiteDomainPair(t.Context(), 42, "shop.business.org", "chat.business.org")
	require.ErrorIs(t, err, service.ErrAdtyCustomDomainInvalid)
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Count(&count).Error)
	assert.Zero(t, count)
}
