package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupSubsiteBasicAuthTestDB(t *testing.T) (*gorm.DB, *model.AdtySite) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtySiteMailConfig{},
		&model.AdtySiteAudit{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.AdtySiteStaff{},
		&model.AdtyBalanceLedger{},
		&model.Log{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMem := common.MemoryCacheEnabled
	oldEmailVerif := common.EmailVerificationEnabled
	oldReg := common.RegisterEnabled
	oldPwdLogin := common.PasswordLoginEnabled
	oldPwdReg := common.PasswordRegisterEnabled
	oldDomainRestrict := common.EmailDomainRestrictionEnabled
	oldAliasRestrict := common.EmailAliasRestrictionEnabled
	oldWhitelist := append([]string(nil), common.EmailDomainWhitelist...)
	oldSMTPServer := common.SMTPServer
	oldSMTPFrom := common.SMTPFrom
	oldSMTPAccount := common.SMTPAccount
	oldOptionMap := map[string]string{}
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	for k, v := range common.OptionMap {
		oldOptionMap[k] = v
	}
	common.OptionMapRWMutex.Unlock()
	oldAsyncSend := service.AdtySendEmailAsync
	oldSiteAsyncSend := service.AdtySendSiteEmailAsync

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	model.DB = db
	model.LOG_DB = db
	service.InvalidateAdtySiteCache()

	owner := &model.User{
		Id:          100,
		Username:    "siteowner1",
		DisplayName: "Site Owner",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(owner).Error)

	site := &model.AdtySite{
		Id:          7,
		OwnerUserId: owner.Id,
		Subdomain:   "alpha",
		RootDomain:  "sub.test",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(site).Error)
	service.InvalidateAdtySiteCache()

	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMem
		common.EmailVerificationEnabled = oldEmailVerif
		common.RegisterEnabled = oldReg
		common.PasswordLoginEnabled = oldPwdLogin
		common.PasswordRegisterEnabled = oldPwdReg
		common.EmailDomainRestrictionEnabled = oldDomainRestrict
		common.EmailAliasRestrictionEnabled = oldAliasRestrict
		common.EmailDomainWhitelist = oldWhitelist
		common.SMTPServer = oldSMTPServer
		common.SMTPFrom = oldSMTPFrom
		common.SMTPAccount = oldSMTPAccount
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		service.AdtySendEmailAsync = oldAsyncSend
		service.AdtySendSiteEmailAsync = oldSiteAsyncSend
		service.InvalidateAdtySiteCache()
		_ = sqlDB.Close()
	})

	return db, site
}

func TestSubsiteBasicAuthIsolationAndMailGuards(t *testing.T) {
	db, site := setupSubsiteBasicAuthTestDB(t)

	// Main site turns on email verification and restricts domains to mainonly.com,
	// while leaving mail transport unconfigured to test unconfigured guards too.
	func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		common.EmailVerificationEnabled = true
		common.RegisterEnabled = true
		common.PasswordLoginEnabled = true
		common.PasswordRegisterEnabled = true
		common.EmailDomainRestrictionEnabled = true
		common.EmailAliasRestrictionEnabled = true
		common.EmailDomainWhitelist = []string{"mainonly.com"}
		common.SMTPServer = ""
		common.SMTPFrom = ""
		common.SMTPAccount = ""
		common.OptionMap["EmailProvider"] = ""
		common.OptionMap["ResendApiKey"] = ""
		common.OptionMap["ResendFrom"] = ""
	}()

	t.Run("subsite status defaults email_verification to false even when main site enables it", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		c.Set("adty_site", site)
		c.Set("adty_site_id", site.Id)
		GetStatus(c)
		require.Equal(t, http.StatusOK, rec.Code)

		var resp struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.True(t, resp.Success)
		assert.Equal(t, false, resp.Data["email_verification"])
		assert.Equal(t, true, resp.Data["register_enabled"])
		assert.Equal(t, true, resp.Data["password_login_enabled"])
		assert.Equal(t, true, resp.Data["password_register_enabled"])
	})

	t.Run("unconfigured subsite and unconfigured main site both reject SendEmailVerification", func(t *testing.T) {
		// Subsite with email verification disabled by default rejects with toggle error.
		recSub := httptest.NewRecorder()
		cSub, _ := gin.CreateTestContext(recSub)
		cSub.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email=alice@example.com", nil)
		cSub.Set("adty_site", site)
		cSub.Set("adty_site_id", site.Id)
		SendEmailVerification(cSub)
		assert.Contains(t, recSub.Body.String(), `"success":false`)
		assert.Contains(t, recSub.Body.String(), "Email verification is not enabled on this site")

		// Unconfigured main site rejects instead of faking success.
		recMain := httptest.NewRecorder()
		cMain, _ := gin.CreateTestContext(recMain)
		cMain.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email=alice@mainonly.com", nil)
		SendEmailVerification(cMain)
		assert.Contains(t, recMain.Body.String(), `"success":false`)
		assert.Contains(t, recMain.Body.String(), service.ErrAdtyCustomerMailNotConfigured.Error())
	})

	t.Run("subsite cannot enable email verification before configuring mail or domain restriction with empty whitelist", func(t *testing.T) {
		_, err := service.SaveAdtySiteAuthConfig(site.OwnerUserId, model.AdtySiteAuthConfig{
			PasswordLoginEnabled:     true,
			RegisterEnabled:          true,
			PasswordRegisterEnabled:  true,
			EmailVerificationEnabled: true,
		})
		require.Error(t, err)

		_, err = service.SaveAdtySiteAuthConfig(site.OwnerUserId, model.AdtySiteAuthConfig{
			PasswordLoginEnabled:          true,
			RegisterEnabled:               true,
			PasswordRegisterEnabled:       true,
			EmailDomainRestrictionEnabled: true,
			EmailDomainWhitelist:          []string{},
		})
		require.Error(t, err)
	})

	t.Run("subsite basic auth settings take effect independently of main site", func(t *testing.T) {
		// Configure subsite mail transport in DB so email verification can be enabled.
		require.NoError(t, model.SaveAdtySiteMailConfigRowTx(db, model.AdtySiteMailConfig{
			SiteId:     site.Id,
			Provider:   model.AdtySiteMailProviderSMTP,
			SMTPServer: "smtp.sub.example",
			SMTPPort:   587,
			SMTPFrom:   "noreply@sub.example",
		}))

		saved, err := service.SaveAdtySiteAuthConfig(site.OwnerUserId, model.AdtySiteAuthConfig{
			PasswordLoginEnabled:          true,
			RegisterEnabled:               true,
			PasswordRegisterEnabled:       true,
			EmailVerificationEnabled:      true,
			EmailDomainRestrictionEnabled: true,
			EmailAliasRestrictionEnabled:  true,
			EmailDomainWhitelist:          []string{"SubSite.Example", "corp.example"},
		})
		require.NoError(t, err)
		assert.True(t, saved.MailConfigured)
		assert.True(t, saved.EmailVerificationEnabled)
		assert.Equal(t, []string{"subsite.example", "corp.example"}, saved.EmailDomainWhitelist)

		// Reload site from DB as middleware would after cache invalidation.
		var refreshedSite model.AdtySite
		require.NoError(t, db.First(&refreshedSite, site.Id).Error)

		// Status reflects subsite email_verification = true.
		recStatus := httptest.NewRecorder()
		cStatus, _ := gin.CreateTestContext(recStatus)
		cStatus.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		cStatus.Set("adty_site", &refreshedSite)
		cStatus.Set("adty_site_id", refreshedSite.Id)
		GetStatus(cStatus)
		var statusResp struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recStatus.Body.Bytes(), &statusResp))
		assert.Equal(t, true, statusResp.Data["email_verification"])

		// Mock async delivery to capture valid subsite verification emails.
		sentTo := ""
		service.AdtySendSiteEmailAsync = func(_ *model.AdtySite, _, to, _ string) {
			sentTo = to
		}

		// Subsite rejects mainonly.com (not in subsite whitelist) and alias user+1@subsite.example.
		for _, badEmail := range []string{"user@mainonly.com", "user+alias@subsite.example"} {
			recBad := httptest.NewRecorder()
			cBad, _ := gin.CreateTestContext(recBad)
			cBad.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email="+badEmail, nil)
			cBad.Set("adty_site", &refreshedSite)
			cBad.Set("adty_site_id", refreshedSite.Id)
			SendEmailVerification(cBad)
			assert.Contains(t, recBad.Body.String(), `"success":false`, "expected rejection for %s", badEmail)
		}

		// Subsite accepts allowed domain without alias.
		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email=alice@subsite.example", nil)
		cOK.Set("adty_site", &refreshedSite)
		cOK.Set("adty_site_id", refreshedSite.Id)
		SendEmailVerification(cOK)
		assert.Contains(t, recOK.Body.String(), `"success":true`, recOK.Body.String())
		assert.Equal(t, "alice@subsite.example", sentTo)

		// R2-P1-01: Disabling password_login_enabled is rejected to prevent subsite lockout.
		_, err = service.SaveAdtySiteAuthConfig(site.OwnerUserId, model.AdtySiteAuthConfig{
			PasswordLoginEnabled:    false,
			RegisterEnabled:         false,
			PasswordRegisterEnabled: true,
		})
		require.Error(t, err)

		// Disable register_enabled on subsite only while keeping password login enabled.
		_, err = service.SaveAdtySiteAuthConfig(site.OwnerUserId, model.AdtySiteAuthConfig{
			PasswordLoginEnabled:    true,
			RegisterEnabled:         false,
			PasswordRegisterEnabled: true,
		})
		require.NoError(t, err)
		require.NoError(t, db.First(&refreshedSite, site.Id).Error)

		// Subsite Login remains available (fails only on invalid credentials, not disabled toggle).
		recLogin := httptest.NewRecorder()
		cLogin, _ := gin.CreateTestContext(recLogin)
		cLogin.Request = httptest.NewRequest(http.MethodPost, "/api/user/login", bytes.NewBufferString(`{"username":"x","password":"y"}`))
		cLogin.Set("adty_site", &refreshedSite)
		cLogin.Set("adty_site_id", refreshedSite.Id)
		Login(cLogin)
		assert.NotContains(t, recLogin.Body.String(), "Password login has been disabled")

		// Subsite Register blocked.
		recReg := httptest.NewRecorder()
		cReg, _ := gin.CreateTestContext(recReg)
		cReg.Request = httptest.NewRequest(http.MethodPost, "/api/user/register", bytes.NewBufferString(`{"username":"newu","password":"Password123"}`))
		cReg.Set("adty_site", &refreshedSite)
		cReg.Set("adty_site_id", refreshedSite.Id)
		Register(cReg)
		assert.Contains(t, recReg.Body.String(), `"success":false`)
		assert.Contains(t, recReg.Body.String(), "New user registration has been disabled")

		// Main site Login is still allowed past the toggle check (fails only on invalid credentials, not disabled toggle).
		recMainLogin := httptest.NewRecorder()
		cMainLogin, _ := gin.CreateTestContext(recMainLogin)
		cMainLogin.Request = httptest.NewRequest(http.MethodPost, "/api/user/login", bytes.NewBufferString(`{"username":"nonexistent","password":"wrong"}`))
		Login(cMainLogin)
		assert.NotContains(t, recMainLogin.Body.String(), "Password login has been disabled")
	})
}

func TestPG18SiteAuthConfigRejectsStaleUpdates(t *testing.T) {
	db := setupTopUpAdminTestDB(t, true)
	auth := seedEpayAdminRootAuth(t, db)
	initial := model.AdtySiteAuthConfig{PasswordLoginEnabled: true, RegisterEnabled: true, PasswordRegisterEnabled: true,
		EmailDomainRestrictionEnabled: true, EmailDomainWhitelist: []string{"example.com"}}
	raw, err := common.Marshal(initial)
	require.NoError(t, err)
	site := model.AdtySite{OwnerUserId: auth.user.Id, Subdomain: "auth-cas", Status: model.AdtySiteStatusActive, AuthConfig: string(raw)}
	require.NoError(t, db.Create(&site).Error)
	// Historical sites have their existing JSON policy but no revision column.
	require.NoError(t, db.Migrator().DropColumn(&model.AdtySite{}, "AuthConfigRevision"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.AdtySite{}))
	}
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, string(raw), site.AuthConfig)
	service.InvalidateAdtySiteCache()
	request := func(body string, proof bool) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/auth-config", strings.NewReader(body))
		token := ""
		if proof {
			token = auth.issueProof(t, service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionAuthConfig, site.Id))
		}
		auth.apply(c, token)
		PutAdtySiteAuthConfig(c)
		return rec
	}
	first := request(`{"expected_revision":1,"password_login_enabled":true,"register_enabled":false,"password_register_enabled":true,"email_domain_restriction_enabled":true,"email_domain_whitelist":["example.com"]}`, true)
	assert.Contains(t, first.Body.String(), `"success":true`)
	stale := request(`{"expected_revision":1,"password_login_enabled":true,"register_enabled":true,"password_register_enabled":true,"email_alias_restriction_enabled":true,"email_domain_restriction_enabled":true,"email_domain_whitelist":["example.com"]}`, true)
	assert.Equal(t, http.StatusConflict, stale.Code)
	var conflict struct {
		Code string `json:"code"`
		Data struct {
			Current struct {
				RegisterEnabled bool  `json:"register_enabled"`
				Revision        int64 `json:"auth_config_revision"`
			} `json:"current"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(stale.Body.Bytes(), &conflict))
	assert.Equal(t, "AUTH_CONFIG_CONFLICT", conflict.Code)
	assert.False(t, conflict.Data.Current.RegisterEnabled)
	assert.Equal(t, int64(2), conflict.Data.Current.Revision)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.False(t, service.AdtySiteAuthConfigFor(&site).RegisterEnabled, "stale tab must not reopen registration")
	partial := request(`{"expected_revision":2,"email_alias_restriction_enabled":true}`, true)
	assert.Contains(t, partial.Body.String(), `"success":true`)
	assert.Contains(t, partial.Body.String(), `"auth_config_revision":3`)
	require.NoError(t, db.First(&site, site.Id).Error)
	saved := service.AdtySiteAuthConfigFor(&site)
	assert.False(t, saved.RegisterEnabled)
	assert.True(t, saved.EmailAliasRestrictionEnabled)
	assert.True(t, saved.PasswordLoginEnabled)
	assert.True(t, saved.PasswordRegisterEnabled)
	assert.True(t, saved.EmailDomainRestrictionEnabled)
	assert.Equal(t, []string{"example.com"}, saved.EmailDomainWhitelist)
	assert.NotContains(t, request(`{"expected_revision":3,"register_enabled":true}`, false).Body.String(), `"success":true`)
	assert.NotContains(t, request(`{"register_enabled":true}`, true).Body.String(), `"success":true`)
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:auth_audit_rollback", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.AuditIntent); ok {
			tx.AddError(fmt.Errorf("injected audit intent failure"))
		}
	}))
	failed := request(`{"expected_revision":3,"register_enabled":true}`, true)
	require.NoError(t, db.Callback().Create().Remove("test:auth_audit_rollback"))
	assert.NotContains(t, failed.Body.String(), `"success":true`)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.False(t, service.AdtySiteAuthConfigFor(&site).RegisterEnabled)
	assert.Equal(t, int64(3), site.AuthConfigRevision, "failed audit intent must roll back the policy and its revision")
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, patch := range []service.AdtySiteAuthConfigPatch{
		{ExpectedRevision: 3, RegisterEnabled: new(true)},
		{ExpectedRevision: 3, PasswordRegisterEnabled: new(false)},
	} {
		go func() {
			<-start
			_, saveErr := service.SaveAdtySiteAuthConfigPatch(auth.user.Id, patch)
			results <- saveErr
		}()
	}
	close(start)
	accepted, conflicts := 0, 0
	for range 2 {
		if saveErr := <-results; saveErr == nil {
			accepted++
		} else {
			var conflict *service.AdtySiteAuthConfigConflict
			require.ErrorAs(t, saveErr, &conflict)
			conflicts++
		}
	}
	assert.Equal(t, 1, accepted)
	assert.Equal(t, 1, conflicts)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, int64(4), site.AuthConfigRevision)
}

func openIsolatedControllerPG18DB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("ADTY_TEST_PG_DSN not set")
	}
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	baseDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlBase, err := baseDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlBase.Close() })

	var versionNum int
	require.NoError(t, baseDB.Raw("SHOW server_version_num").Scan(&versionNum).Error)
	t.Logf("PostgreSQL server_version_num=%d", versionNum)
	require.GreaterOrEqual(t, versionNum, 180000, "PostgreSQL 18 required for acceptance")
	require.Less(t, versionNum, 190000, "PostgreSQL 18 required for acceptance")

	schema := fmt.Sprintf("adty_test_controller_%d", time.Now().UnixNano())
	require.NoError(t, baseDB.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		_ = baseDB.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error
	})

	// The test runner accepts both PostgreSQL URLs and keyword DSNs. A URL
	// suffix on a keyword DSN can leave all tests using the public schema.
	schemaDSN := dsn + " search_path=" + schema
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		query := u.Query()
		query.Set("search_path", schema)
		u.RawQuery = query.Encode()
		schemaDSN = u.String()
	}
	pgDB, err := gorm.Open(postgres.Open(schemaDSN), &gorm.Config{})
	require.NoError(t, err)
	sqlPG, err := pgDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlPG.Close() })
	var currentSchema string
	require.NoError(t, pgDB.Raw("SELECT current_schema()").Scan(&currentSchema).Error)
	require.Equal(t, schema, currentSchema, "refusing to migrate outside the isolated schema")

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB = pgDB
	model.LOG_DB = pgDB
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		service.InvalidateAdtySiteCache()
	})
	return pgDB
}

func TestAdtyEpayAndSiteAuthPostgreSQL18Acceptance(t *testing.T) {
	pgDB := openIsolatedControllerPG18DB(t)
	require.NoError(t, pgDB.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.PaymentOrder{},
		&model.AuditLog{},
		&model.AuditIntent{},
	))
	// Run MigrateAdtyTablesOn twice to prove fresh + idempotent repeated migration on PostgreSQL 18.
	require.NoError(t, model.MigrateAdtyTablesOn(pgDB))
	require.NoError(t, model.MigrateAdtyTablesOn(pgDB))

	// 1. Epay channel full edit, replace, delete with orders and scenes on PG18.
	ch := &model.AdtyEpayChannel{
		Name:        "PGChannel1",
		GatewayURL:  "https://pg1.epay.example",
		MerchantId:  "5001",
		MerchantKey: "pg-secret-1",
		SignType:    model.AdtyEpaySignTypeMD5,
		OrderMode:   model.AdtyEpayOrderModeAPI,
		Status:      model.AdtyEpayStatusEnabled,
		Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(1), ch.ConfigVersion)
	require.NoError(t, pgDB.Create(&model.PaymentOrder{
		TradeNo:     "PG_EPY_1",
		UserId:      1,
		Provider:    model.PaymentProviderAdtyEpay,
		Method:      "alipay",
		ChannelId:   ch.Id,
		ChannelName: ch.Name,
	}).Error)

	// Re-run migration to confirm PostgreSQL repeated migration is idempotent and preserves frozen channel_name snapshot.
	require.NoError(t, model.MigrateAdtyTablesOn(pgDB))
	var order model.PaymentOrder
	require.NoError(t, pgDB.Where("trade_no = ?", "PG_EPY_1").First(&order).Error)
	assert.Equal(t, "PGChannel1", order.ChannelName)

	// Edit gateway + merchant + key on ordered channel.
	ch.Name = "PGChannel1Edited"
	ch.GatewayURL = "https://pg1-new.epay.example"
	ch.MerchantId = "5002"
	ch.MerchantKey = "pg-secret-2"
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(ch, model.AdtyEpayChannelSaveOptions{}))
	reloadedCh, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(2), reloadedCh.ConfigVersion)

	// Replace with new channel and delete old on PG18.
	rep, err := model.ReplaceAdtyEpayChannel(ch.Id, model.AdtyEpayChannelReplaceOptions{
		NewChannel: &model.AdtyEpayChannel{
			Name:        "PGChannel2",
			GatewayURL:  "https://pg2.epay.example",
			MerchantId:  "6001",
			MerchantKey: "pg-secret-new",
			SignType:    model.AdtyEpaySignTypeMD5,
			OrderMode:   model.AdtyEpayOrderModeAPI,
			Methods:     []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
		},
		EnableTarget: true,
		DeleteOld:    true,
		ActorID:      1,
	})
	require.NoError(t, err)
	assert.True(t, rep.DeletedOld)
	_, err = model.GetAdtyEpayChannel(ch.Id)
	assert.ErrorIs(t, err, model.ErrAdtyEpayChannelNotFound)

	delRes, err := model.DeleteAdtyEpayChannelWithActor(rep.NewID, 1)
	require.NoError(t, err)
	assert.Equal(t, "PGChannel2", delRes.Name)

	// 2. Subsite basic auth config persistence on PG18.
	owner := &model.User{Username: "pgowner", DisplayName: "PG Owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, pgDB.Create(owner).Error)
	pgSite := &model.AdtySite{OwnerUserId: owner.Id, Subdomain: "pgsub", RootDomain: "example.test", Status: model.AdtySiteStatusActive}
	require.NoError(t, pgDB.Create(pgSite).Error)
	service.InvalidateAdtySiteCache()

	// Unconfigured mail blocks enabling email_verification_enabled.
	_, err = service.SaveAdtySiteAuthConfig(owner.Id, model.AdtySiteAuthConfig{
		PasswordLoginEnabled:     true,
		RegisterEnabled:          true,
		PasswordRegisterEnabled:  true,
		EmailVerificationEnabled: true,
	})
	require.Error(t, err)

	// Configure subsite SMTP via DB, then save auth config and read back.
	require.NoError(t, model.SaveAdtySiteMailConfigRowTx(pgDB, model.AdtySiteMailConfig{
		SiteId:     pgSite.Id,
		Provider:   model.AdtySiteMailProviderSMTP,
		SMTPServer: "smtp.pgsub.example",
		SMTPPort:   587,
		SMTPFrom:   "noreply@pgsub.example",
	}))

	view, err := service.SaveAdtySiteAuthConfig(owner.Id, model.AdtySiteAuthConfig{
		PasswordLoginEnabled:          true,
		RegisterEnabled:               true,
		PasswordRegisterEnabled:       false,
		EmailVerificationEnabled:      true,
		EmailDomainRestrictionEnabled: true,
		EmailAliasRestrictionEnabled:  true,
		EmailDomainWhitelist:          []string{"pgsub.example"},
	})
	require.NoError(t, err)
	assert.True(t, view.MailConfigured)
	assert.True(t, view.EmailVerificationEnabled)
	assert.False(t, view.PasswordRegisterEnabled)

	loaded, err := service.GetAdtySiteAuthConfig(owner.Id)
	require.NoError(t, err)
	assert.Equal(t, view.AdtySiteAuthConfig, loaded.AdtySiteAuthConfig)
}

func TestSendPasswordResetEmailAmbiguousUsernameGuide(t *testing.T) {
	db, _ := setupSubsiteBasicAuthTestDB(t)

	oldSMTPPort := common.SMTPPort
	common.SMTPServer = "smtp.main.example.com"
	common.SMTPFrom = "noreply@main.example.com"
	common.SMTPAccount = "noreply@main.example.com"
	common.SMTPPort = 587
	t.Cleanup(func() { common.SMTPPort = oldSMTPPort })

	type sentMail struct {
		site    *model.AdtySite
		subject string
		to      string
		content string
	}
	var sent []sentMail
	service.AdtySendSiteEmailAsync = func(site *model.AdtySite, subject, to, content string) {
		sent = append(sent, sentMail{site: site, subject: subject, to: to, content: content})
	}

	sharedEmail := "multi-reset@example.com"
	// Two eligible normal accounts on main site (site_id = 0, distinct inherited_from_site_id).
	require.NoError(t, db.Create(&model.User{
		Id: 201, Username: "alice_main", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 0,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 202, Username: "alice_inherited", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 3,
	}).Error)
	// Restricted / ineligible accounts sharing the exact same email on main site:
	require.NoError(t, db.Create(&model.User{
		Id: 203, Username: "alice_disabled", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusDisabled, SiteId: 0, InheritedFromSiteId: 4,
	}).Error)
	softDeleted := model.User{
		Id: 204, Username: "alice_deleted", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 5,
	}
	require.NoError(t, db.Create(&softDeleted).Error)
	require.NoError(t, db.Delete(&softDeleted).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 205, Username: "alice_admin", Email: sharedEmail, Role: common.RoleAdminUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 6,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 206, Username: "alice_staff", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, StaffSiteId: 7, InheritedFromSiteId: 7,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 207, Username: "alice_active_owner", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 8,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 21, OwnerUserId: 207, Subdomain: "activeowner", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 208, Username: "alice_closing_owner", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 9,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 22, OwnerUserId: 208, Subdomain: "closingowner", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusClosing,
	}).Error)
	// Eligible user on ANOTHER site (site_id = 7) must never be exposed from main-site reset.
	require.NoError(t, db.Create(&model.User{
		Id: 209, Username: "alice_other_site", Email: sharedEmail, Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: 7,
	}).Error)

	for i := 1; i <= 205; i++ {
		require.NoError(t, db.Create(&model.User{Id: 1000 + i, Username: fmt.Sprintf("inherited_%03d", i), Email: sharedEmail,
			Role: common.RoleCommonUser, Status: common.UserStatusEnabled, InheritedFromSiteId: 1000 + i}).Error)
	}

	t.Run("ambiguous email sends bilingual username guide for eligible current-site accounts only", func(t *testing.T) {
		sent = nil
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+sharedEmail, nil)
		SendPasswordResetEmail(c)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true,"message":""}`, rec.Body.String())
		require.Len(t, sent, 1)
		assert.Equal(t, sharedEmail, sent[0].to)
		assert.Nil(t, sent[0].site)
		assert.Contains(t, sent[0].subject, "密码重置账号指引")
		assert.Contains(t, sent[0].subject, "Password reset account guide")
		assert.Contains(t, sent[0].content, "alice_main")
		assert.Contains(t, sent[0].content, "alice_inherited")
		for i := 1; i <= 205; i++ {
			require.Contains(t, sent[0].content, fmt.Sprintf("inherited_%03d", i))
		}
		for _, excluded := range []string{
			"alice_disabled", "alice_deleted", "alice_admin",
			"alice_staff", "alice_active_owner", "alice_closing_owner", "alice_other_site",
		} {
			assert.NotContains(t, sent[0].content, excluded, "restricted/other-site username %s must not be exposed", excluded)
		}
	})

	t.Run("ambiguous email where all matches are restricted stays silent with identical success response", func(t *testing.T) {
		restrictedEmail := "restricted-only@example.com"
		require.NoError(t, db.Create(&model.User{
			Id: 211, Username: "only_disabled", Email: restrictedEmail, Role: common.RoleCommonUser,
			Status: common.UserStatusDisabled, SiteId: 0, InheritedFromSiteId: 0,
		}).Error)
		require.NoError(t, db.Create(&model.User{
			Id: 212, Username: "only_admin", Email: restrictedEmail, Role: common.RoleAdminUser,
			Status: common.UserStatusEnabled, SiteId: 0, InheritedFromSiteId: 1,
		}).Error)

		sent = nil
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email="+restrictedEmail, nil)
		SendPasswordResetEmail(c)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true,"message":""}`, rec.Body.String())
		assert.Empty(t, sent, "no email should be sent when no eligible self-service accounts remain")
	})
}
