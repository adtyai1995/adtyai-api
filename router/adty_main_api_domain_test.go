package router

import (
	"embed"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdtyMainAPIDomainServesHomeAndRelayWhileWebDomainRejectsRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)

	prevServerAddress := system_setting.GetServerAddress()
	prevSiteSetting := *adty_setting.GetSiteSetting()
	prevReseller := *adty_setting.GetResellerSetting()

	system_setting.ServerAddress = "https://www.adtyai.test"
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
		"api_base_url": "https://api.adtyai.test",
	}))
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
		"enabled": "true",
	}))
	service.InvalidateAdtySiteCache()
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddress
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
			"api_base_url": prevSiteSetting.APIBaseURL,
		})
		resellerEnabled := "false"
		if prevReseller.Enabled {
			resellerEnabled = "true"
		}
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
			"enabled": resellerEnabled,
		})
		service.InvalidateAdtySiteCache()
	})

	docsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte("<!doctype html><html><head><title>Docs</title></head><body><h1>ADTY Docs</h1></body></html>"), 0o644))
	t.Setenv("ADTY_DOCS_DIR", docsDir)

	indexHTML := []byte(`<!doctype html><html lang="en"><head><!--adty-head--><title>Default</title><!--/adty-head--></head><body><div id="root"></div></body></html>`)
	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	engine.GET("/v1/models", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	engine.GET("/api/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	SetWebRouter(engine, WebAssets{BuildFS: embed.FS{}, IndexPage: indexHTML}, func(c *gin.Context) {})

	doReq := func(host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
		req.Host = host
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// 1. Main API domain serves homepage (/ and /zh-cn), /docs/, /api/status, AND /v1/models.
	apiHome := doReq("api.adtyai.test", "/")
	assert.Equal(t, http.StatusOK, apiHome.Code)
	assert.Contains(t, apiHome.Body.String(), `<div id="root"></div>`)
	assert.Equal(t, "noindex", apiHome.Header().Get("X-Robots-Tag"))

	apiZhHome := doReq("api.adtyai.test", "/zh-cn")
	assert.Equal(t, http.StatusOK, apiZhHome.Code)
	assert.Equal(t, "noindex", apiZhHome.Header().Get("X-Robots-Tag"))

	apiDocs := doReq("api.adtyai.test", "/docs/")
	assert.Equal(t, http.StatusOK, apiDocs.Code)
	assert.Contains(t, apiDocs.Body.String(), "ADTY Docs")
	assert.Equal(t, "noindex", apiDocs.Header().Get("X-Robots-Tag"))

	apiStatus := doReq("api.adtyai.test", "/api/status")
	assert.Equal(t, http.StatusOK, apiStatus.Code)

	apiRelay := doReq("api.adtyai.test", "/v1/models")
	assert.Equal(t, http.StatusOK, apiRelay.Code)

	// 2. Main website domain serves homepage and docs, and rejects /v1/models with 403 api_domain_required.
	webHome := doReq("www.adtyai.test", "/")
	assert.Equal(t, http.StatusOK, webHome.Code)
	assert.Equal(t, "index, follow", webHome.Header().Get("X-Robots-Tag"))

	webDocs := doReq("www.adtyai.test", "/docs/")
	assert.Equal(t, http.StatusOK, webDocs.Code)

	webRelay := doReq("www.adtyai.test", "/v1/models")
	assert.Equal(t, http.StatusForbidden, webRelay.Code)
	assert.Contains(t, webRelay.Body.String(), "api_domain_required")

	// 3. Unknown host is still rejected with 404.
	unknown := doReq("unknown.adtyai.test", "/")
	assert.Equal(t, http.StatusNotFound, unknown.Code)
}

func TestAdtyFreshSetupSeedsTrustedServerAddressAndPrevents404Deadlock(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runSetupCase := func(t *testing.T, requestHost string, trustedURLs []string, wantServerAddr string) {
		t.Helper()
		db := setupAdtyDocsBrandDB(t)
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.Setup{}))

		prevServerAddress := system_setting.GetServerAddress()
		prevReseller := *adty_setting.GetResellerSetting()
		prevTrustedURLs := append([]string(nil), common.SessionCookieTrustedURLs...)
		prevSetup := constant.Setup
		common.OptionMapRWMutex.Lock()
		prevOptionMap := common.OptionMap
		common.OptionMap = map[string]string{"ServerAddress": ""}
		system_setting.ServerAddress = "http://localhost:3000"
		common.OptionMapRWMutex.Unlock()
		common.SessionCookieTrustedURLs = append([]string(nil), trustedURLs...)
		constant.Setup = false
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
			"enabled": "false",
		}))
		service.InvalidateAdtySiteCache()

		t.Cleanup(func() {
			common.OptionMapRWMutex.Lock()
			system_setting.ServerAddress = prevServerAddress
			common.OptionMap = prevOptionMap
			common.OptionMapRWMutex.Unlock()
			common.SessionCookieTrustedURLs = prevTrustedURLs
			constant.Setup = prevSetup
			resellerEnabled := "false"
			if prevReseller.Enabled {
				resellerEnabled = "true"
			}
			_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_reseller_setting"), map[string]string{
				"enabled": resellerEnabled,
			})
			service.InvalidateAdtySiteCache()
		})

		engine := gin.New()
		engine.Use(middleware.AdtySiteContext())
		engine.POST("/api/setup", controller.PostSetup)
		engine.GET("/", func(c *gin.Context) {
			c.String(http.StatusOK, "home")
		})

		t.Setenv("ADTY_SETUP_TOKEN", "setup-test-only-0123456789-abcdefgh")
		body := `{"username":"rootadmin","password":"StrongPassword!123","confirmPassword":"StrongPassword!123","SelfUseModeEnabled":false,"DemoSiteEnabled":false,"setup_token":"setup-test-only-0123456789-abcdefgh"}`
		setupReq := httptest.NewRequest(http.MethodPost, "https://"+requestHost+"/api/setup", strings.NewReader(body))
		setupReq.Host = requestHost
		setupReq.Header.Set("Content-Type", "application/json")
		setupRec := httptest.NewRecorder()
		engine.ServeHTTP(setupRec, setupReq)
		require.Equal(t, http.StatusOK, setupRec.Code, setupRec.Body.String())
		require.Contains(t, setupRec.Body.String(), `"success":true`)

		assert.Equal(t, wantServerAddr, system_setting.GetServerAddress())

		var opt model.Option
		err := db.Where(map[string]any{"key": "ServerAddress"}).First(&opt).Error
		if wantServerAddr == "http://localhost:3000" {
			assert.Error(t, err)
		} else {
			require.NoError(t, err)
			assert.Equal(t, wantServerAddr, opt.Value)
		}

		// Trusted main host must immediately serve 200 OK right after setup (no 404 deadlock).
		checkHost := "www.adtyai.test"
		if len(trustedURLs) == 0 {
			checkHost = "localhost:3000"
		}
		homeReq := httptest.NewRequest(http.MethodGet, "https://"+checkHost+"/", nil)
		homeReq.Host = checkHost
		homeRec := httptest.NewRecorder()
		engine.ServeHTTP(homeRec, homeReq)
		assert.Equal(t, http.StatusOK, homeRec.Code)

		// Untrusted host must still be rejected with 404.
		evilReq := httptest.NewRequest(http.MethodGet, "https://evil.attacker.test/", nil)
		evilReq.Host = "evil.attacker.test"
		evilRec := httptest.NewRecorder()
		engine.ServeHTTP(evilRec, evilReq)
		assert.Equal(t, http.StatusNotFound, evilRec.Code)
	}

	t.Run("setup on trusted production domain seeds ServerAddress", func(t *testing.T) {
		runSetupCase(t, "www.adtyai.test", []string{"https://admin.adtyai.test", "https://www.adtyai.test"}, "https://www.adtyai.test")
	})

	t.Run("setup over SSH localhost tunnel seeds first trusted origin", func(t *testing.T) {
		runSetupCase(t, "localhost:3000", []string{"https://www.adtyai.test"}, "https://www.adtyai.test")
	})

	t.Run("untrusted Host during setup never poisons ServerAddress", func(t *testing.T) {
		runSetupCase(t, "evil.attacker.test", []string{"https://www.adtyai.test"}, "https://www.adtyai.test")
	})

	t.Run("local dev without trusted URLs keeps default localhost ServerAddress", func(t *testing.T) {
		runSetupCase(t, "localhost:3000", nil, "http://localhost:3000")
	})

	t.Run("already-initialized default ServerAddress still allows trusted origin host", func(t *testing.T) {
		prevServerAddress := system_setting.GetServerAddress()
		prevTrustedURLs := append([]string(nil), common.SessionCookieTrustedURLs...)
		t.Cleanup(func() {
			common.OptionMapRWMutex.Lock()
			system_setting.ServerAddress = prevServerAddress
			common.OptionMapRWMutex.Unlock()
			common.SessionCookieTrustedURLs = prevTrustedURLs
		})

		common.OptionMapRWMutex.Lock()
		system_setting.ServerAddress = "http://localhost:3000"
		common.OptionMapRWMutex.Unlock()
		common.SessionCookieTrustedURLs = []string{"https://www.adtyai.test"}

		assert.True(t, service.AdtyIsMainSiteHost("www.adtyai.test"))
		assert.False(t, service.AdtyIsMainSiteHost("evil.attacker.test"))

		// Once ServerAddress is explicitly configured, only ServerAddress matches.
		common.OptionMapRWMutex.Lock()
		system_setting.ServerAddress = "https://panel.adtyai.test"
		common.OptionMapRWMutex.Unlock()
		assert.True(t, service.AdtyIsMainSiteHost("panel.adtyai.test"))
		assert.False(t, service.AdtyIsMainSiteHost("www.adtyai.test"))
	})
}
