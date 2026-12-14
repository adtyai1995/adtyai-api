package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOptionBEpusdtTestDB(t *testing.T, usePG18 ...bool) *gorm.DB {
	t.Helper()
	if len(usePG18) > 0 && usePG18[0] {
		return setupOptionTestDB(t, setupTopUpAdminTestDB(t, true))
	}
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	return setupOptionTestDB(t, db)
}

func setupOptionTestDB(t *testing.T, db *gorm.DB) *gorm.DB {
	t.Helper()
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	setupOptionControllerTest(t, db)
	return db
}

func setupOptionControllerTest(t *testing.T, db *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditLog{}, &model.AuditIntent{}, &model.User{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldOptionMap := common.OptionMap
	oldBEpusdt := setting.GetBEpusdtSetting()
	oldTopup := adty_setting.GetTopupSetting()
	oldSessionSecret := common.SessionSecret

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-bepusdt-option"
	}
	optionMap := map[string]string{
		setting.BEpusdtOptionKeyEnabled:              "false",
		setting.BEpusdtOptionKeyBaseURL:              "",
		setting.BEpusdtOptionKeySecret:               "",
		setting.BEpusdtOptionKeyTradeTypes:           `["usdt.trc20"]`,
		adty_setting.TopupSettingKeyUSDTOrderMinutes: "15",
		adty_setting.TopupSettingKeyEpayOrderMinutes: "10",
		"PasswordLoginEnabled":                       "true",
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap = optionMap
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, config.GlobalConfig.LoadFromDB(optionMap))
	model.DB = db
	model.LOG_DB = db

	rootPassHash, err := common.HashAccountPassword("RootOptionPass123!")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.User{
		Id:          1,
		Username:    "bepusdt_opt_root",
		Password:    rootPassHash,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}).Error)
	bundle, err := service.CreateLoginSessionOnSite(1, 0, "password", "127.0.0.1", "option-bepusdt-test")
	require.NoError(t, err)
	testSessionIdentity, _, err := service.ParseDashboardAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	optionBEpusdtTestIdentity = testSessionIdentity

	t.Cleanup(func() {
		optionBEpusdtTestIdentity = service.AuthIdentity{}
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSessionSecret
		rawChains, _ := common.Marshal(oldBEpusdt.TradeTypes)
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			setting.BEpusdtOptionKeyEnabled:              "false",
			setting.BEpusdtOptionKeyBaseURL:              oldBEpusdt.BaseURL,
			setting.BEpusdtOptionKeySecret:               oldBEpusdt.Secret,
			setting.BEpusdtOptionKeyTradeTypes:           string(rawChains),
			adty_setting.TopupSettingKeyUSDTOrderMinutes: "15",
			adty_setting.TopupSettingKeyEpayOrderMinutes: "10",
		})
		if oldBEpusdt.Enabled {
			_ = config.GlobalConfig.LoadFromDB(map[string]string{setting.BEpusdtOptionKeyEnabled: "true"})
		}
		_ = oldTopup
	})
}

var optionBEpusdtTestIdentity service.AuthIdentity

func prepareOptionUpdate(t *testing.T, key string, val any, withProof bool, version ...string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	request := map[string]any{"key": key, "value": val}
	if len(version) > 0 {
		request["expected_version"] = version[0]
	}
	body, err := common.Marshal(request)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(body))
	identity := optionBEpusdtTestIdentity
	c.Set("id", identity.UserID)
	c.Set("role", common.RoleRootUser)
	c.Set("session_id", identity.SessionID)
	c.Set("auth_version", identity.UserAuthVersion)
	c.Set("session_version", identity.SessionVersion)
	if withProof && service.IsSecurityBoundaryOptionKey(key) {
		op := service.OptionSecurityUpdateOperation(key)
		proof, err := service.VerifySecurityInput(identity, service.VerificationInput{
			Method:   service.VerificationMethodPassword,
			Password: "RootOptionPass123!",
			Scope:    op.Scope,
			Context:  op.Context,
		})
		require.NoError(t, err)
		c.Request.Header.Set("X-Security-Proof", proof.ProofToken)
	}
	return c, rec
}

func callUpdateOptionWithProof(t *testing.T, key string, val any, withProof bool, version ...string) (int, map[string]any) {
	t.Helper()
	c, rec := prepareOptionUpdate(t, key, val, withProof, version...)
	UpdateOption(c)
	var resp map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	return rec.Code, resp
}

func callUpdateOption(t *testing.T, key string, val any) (int, map[string]any) {
	return callUpdateOptionWithProof(t, key, val, true)
}

func TestGroupRatioSaveUsesLockedVersionAndCanonicalIDs(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}))
	for _, group := range []string{"a", "b"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: group, Names: model.AdtyLangText{}, Descs: model.AdtyLangText{}}).Error)
	}
	previous := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous)) })
	// Start with a fresh installation that has not persisted its defaults yet.
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"a":1,"b":1}`))
	readVersion := func() string {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
		GetOptions(c)
		var result struct {
			Data []model.Option `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		for _, item := range result.Data {
			if item.Key == "GroupRatioVersion" {
				return item.Value
			}
		}
		return ""
	}
	version := readVersion()
	require.NotEmpty(t, version)
	for _, invalid := range []string{`{" a":1,"b":1}`, `{"a":1,"a ":2,"b":1}`, `{"a":1,"a":2,"b":1}`} {
		_, resp := callUpdateOptionWithProof(t, "GroupRatio", invalid, true, version)
		require.Equal(t, false, resp["success"])
	}
	status, missing := callUpdateOption(t, "GroupRatio", `{"a":2,"b":1}`)
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, false, missing["success"])
	_, first := callUpdateOptionWithProof(t, "GroupRatio", `{"a":1.5,"b":1}`, true, version)
	require.Equal(t, true, first["success"], first)
	next := readVersion()
	require.NotEqual(t, version, next)
	require.Equal(t, next, first["version"])
	status, _ = callUpdateOptionWithProof(t, "GroupRatio", `{"a":1,"b":2}`, true, version)
	require.Equal(t, http.StatusConflict, status)
	require.Equal(t, next, readVersion())
	require.Equal(t, 1.5, ratio_setting.GetGroupRatio("a"))
	_, saved := callUpdateOptionWithProof(t, "GroupRatio", `{"a":1.5,"b":0}`, true, next)
	require.Equal(t, true, saved["success"], saved)
	require.Zero(t, ratio_setting.GetGroupRatio("b"))

	usable := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(usable)) })
	previousVersion := readVersion()
	_, err := model.CreateAdtyGroup("Extra", "")
	require.NoError(t, err)
	latest := readVersion()
	require.NotEqual(t, previousVersion, latest)
	status, _ = callUpdateOptionWithProof(t, "GroupRatio", `{"a":2,"b":0}`, true, previousVersion)
	require.Equal(t, http.StatusConflict, status)
	status, incomplete := callUpdateOptionWithProof(t, "GroupRatio", `{"a":2,"b":0}`, true, latest)
	require.NotEqual(t, http.StatusConflict, status)
	require.Equal(t, false, incomplete["success"])
	require.Equal(t, latest, readVersion())
}

func TestGroupRatioPG18ChecksVersionAfterConcurrentCommit(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	setupOptionControllerTest(t, db)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "a", Names: model.AdtyLangText{}, Descs: model.AdtyLangText{}}).Error)
	previous := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous)) })
	require.NoError(t, model.UpdateOption("GroupRatio", `{"a":1}`))
	c, rec := prepareOptionUpdate(t, "GroupRatio", `{"a":3}`, true, groupRatioVersion(currentGroupRatioDocument()))
	var before, after int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Count(&before).Error)

	// Another replica writes the same option while the editor holds its draft.
	hold := db.Begin()
	require.NoError(t, hold.Error)
	defer hold.Rollback()
	var pid int
	require.NoError(t, hold.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	require.NoError(t, model.SaveOptionsTx(hold, map[string]string{"GroupRatio": `{"a":2}`}))
	done := make(chan struct{})
	go func() {
		defer close(done)
		UpdateOption(c)
	}()
	assert.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "option update must wait for the other writer")
	commitErr := hold.Commit().Error
	<-done
	require.NoError(t, commitErr)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	require.Equal(t, `{"a":2}`, currentGroupRatioDocument())
	require.NoError(t, db.Model(&model.AuditIntent{}).Count(&after).Error)
	require.Equal(t, before, after)
}

func TestUsableGroupSecurityBoundaryRequiresProof(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "default", Names: model.AdtyLangText{}, Descs: model.AdtyLangText{}}).Error)
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous)) })
	code, response := callUpdateOptionWithProof(t, "UserUsableGroups", `{"default":"Default"}`, false)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, false, response["success"])
	var count int64
	require.NoError(t, db.Model(&model.Option{}).Where("key = ?", "UserUsableGroups").Count(&count).Error)
	assert.Zero(t, count)
	code, response = callUpdateOptionWithProof(t, "UserUsableGroups", `{"default":"Default"}`, true)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, response["success"], response)
}

func TestOptionSMTPPortAndTurnstileNormalization(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	oldPort, oldSite, oldSecret, oldEnabled := common.SMTPPort, common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled
	t.Cleanup(func() {
		common.SMTPPort, common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled = oldPort, oldSite, oldSecret, oldEnabled
	})
	common.TurnstileCheckEnabled = false
	for _, invalid := range []string{"", " ", "0", "-1", "65536", "2.5", "abc"} {
		_, response := callUpdateOption(t, "SMTPPort", invalid)
		assert.Equal(t, false, response["success"], "invalid port %q must not persist", invalid)
	}
	for _, valid := range []string{"1", "587", "65535"} {
		_, response := callUpdateOption(t, "SMTPPort", valid)
		assert.Equal(t, true, response["success"], response)
	}
	_, response := callUpdateOption(t, "TurnstileSiteKey", "  synthetic-public-key  ")
	require.Equal(t, true, response["success"], response)
	var stored model.Option
	require.NoError(t, db.Where("key = ?", "TurnstileSiteKey").First(&stored).Error)
	assert.Equal(t, "synthetic-public-key", stored.Value)
	assert.Equal(t, "synthetic-public-key", common.TurnstileSiteKey)
}

func TestOptionPG18NormalizedSettingsPersistAndReload(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t, true)
	oldPort, oldSite, oldSecret, oldEnabled := common.SMTPPort, common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled
	oldServer, oldTask, oldAPI := system_setting.GetServerAddress(), system_setting.GetTaskPublicAddress(), adty_setting.GetSiteSetting().APIBaseURL
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.SMTPPort, common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled = oldPort, oldSite, oldSecret, oldEnabled
		system_setting.ServerAddress, system_setting.TaskPublicAddress = oldServer, oldTask
		common.OptionMapRWMutex.Unlock()
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"adty_site_setting.api_base_url": oldAPI}))
	})
	storedValue := func(key string) string {
		t.Helper()
		var row model.Option
		require.NoError(t, db.Where("key = ?", key).Take(&row).Error)
		return row.Value
	}

	t.Run("SMTP port survives invalid updates and reload", func(t *testing.T) {
		_, response := callUpdateOption(t, "SMTPPort", " 587 ")
		require.Equal(t, true, response["success"], response)
		assert.Equal(t, "587", storedValue("SMTPPort"))
		assert.Equal(t, 587, common.SMTPPort)
		for _, invalid := range []string{"", " ", "0", "65536", "2.5"} {
			_, response = callUpdateOption(t, "SMTPPort", invalid)
			require.Equal(t, false, response["success"], "port %q", invalid)
			assert.Equal(t, "587", storedValue("SMTPPort"))
			assert.Equal(t, 587, common.SMTPPort)
		}
		common.SMTPPort = 25
		model.InitOptionMap()
		assert.Equal(t, 587, common.SMTPPort)
	})

	t.Run("Turnstile public key normalizes without exposing or replacing secret", func(t *testing.T) {
		common.TurnstileCheckEnabled = false
		require.NoError(t, model.UpdateOption("TurnstileSiteKey", "  historical-public-site-key  "))
		const turnstileSecret = " fixture-turnstile-secret "
		_, response := callUpdateOption(t, "TurnstileSecretKey", turnstileSecret)
		require.Equal(t, true, response["success"], response)
		assert.Equal(t, turnstileSecret, common.TurnstileSecretKey)
		sealedBefore := storedValue("TurnstileSecretKey")
		require.NotEqual(t, turnstileSecret, sealedBefore)
		_, response = callUpdateOption(t, "TurnstileSiteKey", "historical-public-site-key")
		require.Equal(t, true, response["success"], response)
		assert.Equal(t, "historical-public-site-key", storedValue("TurnstileSiteKey"))
		assert.Equal(t, sealedBefore, storedValue("TurnstileSecretKey"))
		_, response = callUpdateOption(t, "TurnstileCheckEnabled", true)
		require.Equal(t, true, response["success"], response)
		_, response = callUpdateOption(t, "TurnstileSiteKey", " ")
		assert.Equal(t, false, response["success"], response)
		assert.Equal(t, "historical-public-site-key", storedValue("TurnstileSiteKey"))
		common.TurnstileSiteKey, common.TurnstileSecretKey, common.TurnstileCheckEnabled = "", "", false
		model.InitOptionMap()
		assert.Equal(t, "historical-public-site-key", common.TurnstileSiteKey)
		assert.Equal(t, turnstileSecret, common.TurnstileSecretKey)
		assert.True(t, common.TurnstileCheckEnabled)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
		GetOptions(c)
		assert.NotContains(t, rec.Body.String(), "fixture-turnstile-secret")
		var responseBody struct {
			Success bool           `json:"success"`
			Data    []model.Option `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &responseBody))
		require.True(t, responseBody.Success)
		public := map[string]string{}
		for _, row := range responseBody.Data {
			public[row.Key] = row.Value
		}
		assert.Equal(t, "historical-public-site-key", public["TurnstileSiteKey"])
		assert.Equal(t, "true", public["TurnstileSecretConfigured"])
		assert.NotContains(t, public, "TurnstileSecretKey")
	})

	t.Run("task artifact address stays on dedicated API host after reload", func(t *testing.T) {
		require.NoError(t, model.UpdateOption("ServerAddress", "https://console.settings.example"))
		require.NoError(t, model.UpdateOption("adty_site_setting.api_base_url", "https://api.settings.example"))
		_, response := callUpdateOption(t, "TaskPublicAddress", "https://api.settings.example/artifacts")
		require.Equal(t, true, response["success"], response)
		assert.Equal(t, "https://api.settings.example/artifacts", storedValue("TaskPublicAddress"))
		for _, invalid := range []string{"https://console.settings.example", "https://media.settings.example", "https://subsite.settings.example"} {
			_, response = callUpdateOption(t, "TaskPublicAddress", invalid)
			require.Equal(t, false, response["success"], "address %q", invalid)
			assert.Equal(t, "https://api.settings.example/artifacts", storedValue("TaskPublicAddress"))
		}
		_, response = callUpdateOption(t, "TaskPublicAddress", "")
		require.Equal(t, true, response["success"], response)
		assert.Empty(t, storedValue("TaskPublicAddress"))
		system_setting.TaskPublicAddress = "https://stale.settings.example"
		model.InitOptionMap()
		base, err := service.ResolveTaskArtifactBaseURL(0)
		require.NoError(t, err)
		assert.Equal(t, "https://api.settings.example", base)
		require.NoError(t, model.UpdateOption("adty_site_setting.api_base_url", ""))
		model.InitOptionMap()
		_, err = service.ResolveTaskArtifactBaseURL(0)
		assert.Error(t, err, "website address must not be used as an artifact fallback")
	})
}

func getOptionsForTest(t *testing.T) map[string]string {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(c)
	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Success bool `json:"success"`
		Data    []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	out := map[string]string{}
	for _, item := range resp.Data {
		out[item.Key] = item.Value
	}
	return out
}

func TestGetOptionsExposesBEpusdtSecretConfigured(t *testing.T) {
	_ = setupOptionBEpusdtTestDB(t)

	opts := getOptionsForTest(t)
	assert.Equal(t, "false", opts["BEpusdtSecretConfigured"])
	assert.NotContains(t, opts, setting.BEpusdtOptionKeySecret)

	// P1-10: Updating BEpusdt gateway options without step-up proof must be rejected.
	statusCode, noProofResp := callUpdateOptionWithProof(t, setting.BEpusdtOptionKeySecret, "super-secret-token", false)
	assert.Equal(t, http.StatusForbidden, statusCode)
	assert.Equal(t, false, noProofResp["success"])
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", noProofResp["code"])

	_, resp := callUpdateOption(t, setting.BEpusdtOptionKeySecret, "super-secret-token")
	assert.Equal(t, true, resp["success"])

	opts = getOptionsForTest(t)
	assert.Equal(t, "true", opts["BEpusdtSecretConfigured"])
	assert.NotContains(t, opts, setting.BEpusdtOptionKeySecret)

	// Read-only computed option cannot be written.
	_, resp = callUpdateOption(t, "BEpusdtSecretConfigured", "true")
	assert.Equal(t, false, resp["success"])
}

func TestUpdateOptionBEpusdtAndTopupOrderMinutesValidation(t *testing.T) {
	_ = setupOptionBEpusdtTestDB(t)

	// usdt_order_minutes must be in [3, 60].
	for _, bad := range []any{0, 2, 61, "abc"} {
		_, resp := callUpdateOption(t, adty_setting.TopupSettingKeyUSDTOrderMinutes, bad)
		assert.Equal(t, false, resp["success"], "usdt_order_minutes=%v should fail", bad)
	}
	for _, good := range []any{3, 15, 60} {
		_, resp := callUpdateOption(t, adty_setting.TopupSettingKeyUSDTOrderMinutes, good)
		assert.Equal(t, true, resp["success"], "usdt_order_minutes=%v should succeed", good)
	}

	// epay_order_minutes must be in [1, 120].
	for _, bad := range []any{0, -1, 121, "abc"} {
		_, resp := callUpdateOption(t, adty_setting.TopupSettingKeyEpayOrderMinutes, bad)
		assert.Equal(t, false, resp["success"], "epay_order_minutes=%v should fail", bad)
	}
	for _, good := range []any{1, 10, 120} {
		_, resp := callUpdateOption(t, adty_setting.TopupSettingKeyEpayOrderMinutes, good)
		assert.Equal(t, true, resp["success"], "epay_order_minutes=%v should succeed", good)
	}

	// base_url validation.
	for _, bad := range []string{
		"ftp://pay.example.com",
		"https://",
		"https://user:pass@pay.example.com",
		"https://pay.example.com?a=1",
		"https://pay.example.com#frag",
		"not-a-url",
	} {
		_, resp := callUpdateOption(t, setting.BEpusdtOptionKeyBaseURL, bad)
		assert.Equal(t, false, resp["success"], "base_url=%q should fail", bad)
	}
	_, resp := callUpdateOption(t, setting.BEpusdtOptionKeyBaseURL, "  https://pay.example.com  ")
	assert.Equal(t, true, resp["success"])
	assert.Equal(t, "https://pay.example.com", setting.GetBEpusdtSetting().BaseURL)

	// trade_types validation & deduplication.
	for _, bad := range []string{`not-json`, `{}`, `["usdt.invalid"]`, `["usdt.trc20","btc"]`} {
		_, resp := callUpdateOption(t, setting.BEpusdtOptionKeyTradeTypes, bad)
		assert.Equal(t, false, resp["success"], "trade_types=%q should fail", bad)
	}
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyTradeTypes, `["usdt.trc20","usdt.erc20","usdt.bep20","usdt.trc20"]`)
	assert.Equal(t, true, resp["success"])
	assert.Equal(t, []string{"usdt.trc20", "usdt.erc20", "usdt.bep20"}, setting.GetBEpusdtSetting().TradeTypes)

	// Enabling BEpusdt without secret must fail.
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyEnabled, true)
	assert.Equal(t, false, resp["success"])

	// Set secret, then enabling succeeds.
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeySecret, "valid-secret")
	assert.Equal(t, true, resp["success"])
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyEnabled, true)
	assert.Equal(t, true, resp["success"])

	// Clearing required fields while enabled must fail.
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyBaseURL, "")
	assert.Equal(t, false, resp["success"])
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeySecret, "")
	assert.Equal(t, false, resp["success"])
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyTradeTypes, `[]`)
	assert.Equal(t, false, resp["success"])

	// Disabling first allows clearing.
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyEnabled, false)
	assert.Equal(t, true, resp["success"])
	_, resp = callUpdateOption(t, setting.BEpusdtOptionKeyBaseURL, "")
	assert.Equal(t, true, resp["success"])
}
