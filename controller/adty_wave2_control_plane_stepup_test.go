package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupWave2ControlPlaneTestDB(t *testing.T) (*gorm.DB, epayAdminRootAuth) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service.InitAdtyHooks()

	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	tables := []any{
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.Token{},
		&model.TaskPlugin{},
		&model.Model{},
		&model.Channel{},
		&model.Ability{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.AdtyVoucher{},
		&model.AdtyVoucherLiability{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteDomain{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySitePrice{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyNotificationPublication{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyOutboxDelivery{},
	}
	tables = append(tables, model.ReferralTables()...)
	require.NoError(t, db.AutoMigrate(tables...))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldSecret := common.SessionSecret
	oldPassLogin := common.PasswordLoginEnabled
	oldOptionMap := common.OptionMap
	oldReseller := adty_setting.GetResellerSetting()
	oldResellerRootDomains, _ := common.Marshal(oldReseller.RootDomains)

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.PasswordLoginEnabled = true
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-wave2-control-plane"
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()

	model.DB = db
	model.LOG_DB = db
	adty_setting.SetAuthoritativeBonusDB(db)
	service.InvalidateAdtySiteCache()
	service.InvalidateAdtySiteOwnerCache(0)

	t.Cleanup(func() {
		_ = db.Where("1 = 1").Delete(&model.TaskPlugin{}).Error
		_ = syncTaskPluginsOnceContext(context.Background())

		_ = model.ApplyOptionValues(map[string]string{
			"adty_reseller_setting.enabled":                   strconv.FormatBool(oldReseller.Enabled),
			"adty_reseller_setting.root_domains":              string(oldResellerRootDomains),
			"adty_reseller_setting.domain_automation_enabled": strconv.FormatBool(oldReseller.DomainAutomationEnabled),
			"adty_reseller_setting.freeze_days":               strconv.Itoa(oldReseller.FreezeDays),
		})
		adty_setting.SetAuthoritativeBonusDB(oldDB)
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeyMethodBonus, "{}")
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeySiteMethodBonus, "{}")
		_ = adty_setting.ApplyMethodBonusOption(adty_setting.TopupSettingKeySiteBonusMarginFill, "{}")

		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()

		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSecret
		common.PasswordLoginEnabled = oldPassLogin
		service.InvalidateAdtySiteCache()
		service.InvalidateAdtySiteOwnerCache(0)
		_ = sqlDB.Close()
	})

	rootAuth := seedEpayAdminRootAuth(t, db)
	return db, rootAuth
}

func wave2MinimalTaskPluginJS(key, version string) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: "Wave2 StepUp Plugin",
  version: %q,
  author: { name: "Wave2" },
  models: ["wave2-model-%s"],
  fetchMode: "per_task",
  allowedHosts: [],
  routes: [
    { method: "POST", path: "/%s/v1/tasks", type: "submit", decode: "decode", render: "render" },
    { method: "GET", path: "/%s/v1/tasks/:task_id", type: "query", render: "render" }
  ],
  protocols: []
};
export const native = {
  decode: function () { return { kind: "submit", model: "wave2-model-%s", requestBody: {} }; },
  render: function () { return {}; }
};
export function buildSubmitRequest(ctx) { return { url: ctx.baseUrl + "/submit", method: "POST", headers: {}, body: {} }; }
export function parseSubmitResponse() { return { taskId: "t1", taskData: {} }; }
export function buildQueryRequest(ctx) { return { url: ctx.baseUrl + "/q/" + ctx.taskId, method: "GET", headers: {} }; }
export function parseTaskResult() { return { status: "SUCCESS" }; }
`, key, version, key, key, key, key)
}

func assertSecurityCode(t *testing.T, rec *httptest.ResponseRecorder, expectedCode string) {
	t.Helper()
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	var resp struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.False(t, resp.Success)
	assert.Equal(t, expectedCode, resp.Code)
}

func TestWave2ControlPlaneStepUp_TaskPluginWrite(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)

	v1Source := wave2MinimalTaskPluginJS("wave2plug", "1.0.0")
	v1SHA := fmt.Sprintf("%x", sha256.Sum256([]byte(v1Source)))
	v1Body, err := json.Marshal(map[string]any{
		"source": v1Source,
		"remark": "initial upload",
	})
	require.NoError(t, err)
	v2Source := wave2MinimalTaskPluginJS("wave2plug", "1.0.1")
	v2SHA := fmt.Sprintf("%x", sha256.Sum256([]byte(v2Source)))
	v2Body, err := json.Marshal(map[string]any{
		"source": v2Source,
		"remark": "second upload",
	})
	require.NoError(t, err)

	// 1. POST /api/plugin/task (create): missing proof -> 403, no DB write.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", strings.NewReader(string(v1Body)))
		rootAuth.apply(c, "")
		UploadTaskPlugin(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		var count int64
		require.NoError(t, db.Model(&model.TaskPlugin{}).Where("key = ?", "wave2plug").Count(&count).Error)
		assert.Equal(t, int64(0), count)
	}

	// 2. POST /api/plugin/task (create): wrong action ("update") or wrong sha256 -> 403 context mismatch.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", strings.NewReader(string(v1Body)))
		rootAuth.apply(c, rootAuth.issueProof(t, service.TaskPluginUploadOperation("update", v1SHA)))
		UploadTaskPlugin(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recWrongHash := httptest.NewRecorder()
		cWrongHash, _ := gin.CreateTestContext(recWrongHash)
		cWrongHash.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", strings.NewReader(string(v1Body)))
		rootAuth.apply(cWrongHash, rootAuth.issueProof(t, service.TaskPluginUploadOperation("create", v2SHA)))
		UploadTaskPlugin(cWrongHash)
		assertSecurityCode(t, recWrongHash, "SECURITY_PROOF_CONTEXT_MISMATCH")
	}

	// 3. POST /api/plugin/task (create): valid proof -> 200, stored; replay -> 403 consumed.
	createProof := rootAuth.issueProof(t, service.TaskPluginUploadOperation("create", v1SHA))
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", strings.NewReader(string(v1Body)))
		rootAuth.apply(c, createProof)
		UploadTaskPlugin(c)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"success":true`)

		recReplay := httptest.NewRecorder()
		cReplay, _ := gin.CreateTestContext(recReplay)
		cReplay.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", strings.NewReader(string(v1Body)))
		rootAuth.apply(cReplay, createProof)
		UploadTaskPlugin(cReplay)
		assertSecurityCode(t, recReplay, "SECURITY_PROOF_CONSUMED")
	}

	// 4. PUT /api/plugin/task (update): missing proof -> 403; wrong action ("create") -> 403; valid ("update") -> 200.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/plugin/task", strings.NewReader(string(v2Body)))
		rootAuth.apply(c, "")
		UploadTaskPlugin(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPut, "/api/plugin/task", strings.NewReader(string(v2Body)))
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.TaskPluginUploadOperation("create", v2SHA)))
		UploadTaskPlugin(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/plugin/task", strings.NewReader(string(v2Body)))
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.TaskPluginUploadOperation("update", v2SHA)))
		UploadTaskPlugin(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"success":true`)
	}

	// 5. POST /api/plugin/task/:key/activate: missing proof -> 403; wrong key/version -> 403; valid key+version -> 200.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task/wave2plug/activate", strings.NewReader(`{"version":"1.0.0"}`))
		c.Params = gin.Params{{Key: "key", Value: "wave2plug"}}
		rootAuth.apply(c, "")
		ActivateTaskPlugin(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task/wave2plug/activate", strings.NewReader(`{"version":"1.0.0"}`))
		cWrong.Params = gin.Params{{Key: "key", Value: "wave2plug"}}
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.TaskPluginVersionOperation("activate", "otherplug", "1.0.0")))
		ActivateTaskPlugin(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recWrongVer := httptest.NewRecorder()
		cWrongVer, _ := gin.CreateTestContext(recWrongVer)
		cWrongVer.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task/wave2plug/activate", strings.NewReader(`{"version":"1.0.0"}`))
		cWrongVer.Params = gin.Params{{Key: "key", Value: "wave2plug"}}
		rootAuth.apply(cWrongVer, rootAuth.issueProof(t, service.TaskPluginVersionOperation("activate", "wave2plug", "1.0.1")))
		ActivateTaskPlugin(cWrongVer)
		assertSecurityCode(t, recWrongVer, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task/wave2plug/activate", strings.NewReader(`{"version":"1.0.0"}`))
		cOK.Params = gin.Params{{Key: "key", Value: "wave2plug"}}
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.TaskPluginVersionOperation("activate", "wave2plug", "1.0.0")))
		ActivateTaskPlugin(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"success":true`)

		active, err := model.GetTaskPluginVersion("wave2plug", "")
		require.NoError(t, err)
		assert.Equal(t, "1.0.0", active.Version)
	}
}

func TestWave2ControlPlaneStepUp_AdminVoucherIssue(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)
	require.NoError(t, service.SetAdtyVoucherIssuanceLimit(rootAuth.user.Id, decimal.NewFromInt(10000)))

	body := `{"purpose":"main_user","amount_usd":"25","count":1,"reason":"wave2 stepup","intent_key":"w2-vch-1"}`

	// Missing proof -> 403 and no voucher issued.
	recNoProof := httptest.NewRecorder()
	cNoProof, _ := gin.CreateTestContext(recNoProof)
	cNoProof.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/vouchers", strings.NewReader(body))
	rootAuth.apply(cNoProof, "")
	PostAdtyAdminVoucher(cNoProof)
	assertSecurityCode(t, recNoProof, "SECURITY_PROOF_REQUIRED")

	var count int64
	require.NoError(t, db.Model(&model.AdtyVoucher{}).Count(&count).Error)
	assert.Equal(t, int64(0), count)

	// Wrong scope proof -> 403 scope mismatch.
	recWrong := httptest.NewRecorder()
	cWrong, _ := gin.CreateTestContext(recWrong)
	cWrong.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/vouchers", strings.NewReader(body))
	rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminResellerSettingsOperation()))
	PostAdtyAdminVoucher(cWrong)
	assertSecurityCode(t, recWrong, "SECURITY_PROOF_SCOPE_MISMATCH")

	// Wrong amount context -> 403 context mismatch.
	recWrongAmt := httptest.NewRecorder()
	cWrongAmt, _ := gin.CreateTestContext(recWrongAmt)
	cWrongAmt.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/vouchers", strings.NewReader(body))
	rootAuth.apply(cWrongAmt, rootAuth.issueProof(t, service.AdtyAdminVoucherIssueOperation("main_user", "99", 1, 0, 0)))
	PostAdtyAdminVoucher(cWrongAmt)
	assertSecurityCode(t, recWrongAmt, "SECURITY_PROOF_CONTEXT_MISMATCH")

	// Valid proof -> 200 and voucher persisted; replay -> 403 consumed.
	proof := rootAuth.issueProof(t, service.AdtyAdminVoucherIssueOperation("main_user", "25", 1, 0, 0))
	recOK := httptest.NewRecorder()
	cOK, _ := gin.CreateTestContext(recOK)
	cOK.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/vouchers", strings.NewReader(body))
	rootAuth.apply(cOK, proof)
	PostAdtyAdminVoucher(cOK)
	require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
	assert.Contains(t, recOK.Body.String(), `"success":true`)

	require.NoError(t, db.Model(&model.AdtyVoucher{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	recReplay := httptest.NewRecorder()
	cReplay, _ := gin.CreateTestContext(recReplay)
	cReplay.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/vouchers", strings.NewReader(`{"purpose":"main_user","amount_usd":"25","count":1,"reason":"wave2 stepup","intent_key":"w2-vch-2"}`))
	rootAuth.apply(cReplay, proof)
	PostAdtyAdminVoucher(cReplay)
	assertSecurityCode(t, recReplay, "SECURITY_PROOF_CONSUMED")
}

func TestWave2ControlPlaneStepUp_SiteLifecycle(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)

	// Configure reseller setting & default enabled site tier so CreateAdtyAdminSite can open a site.
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.enabled":                   "true",
		"adty_reseller_setting.root_domains":              `["sites.wave2.example.com"]`,
		"adty_reseller_setting.domain_automation_enabled": "false",
	}))
	costFactor := decimal.RequireFromString("0.80")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code:            "std",
		Name:            "Standard",
		SortOrder:       1,
		CostFactor:      &costFactor,
		MinPrincipalUSD: decimal.Zero,
		Enabled:         true,
	}).Error)

	createBody := `{"owner_username":"w2owner1","owner_password":"OwnerPass123!","subdomain":"w2shop","root_domain":"sites.wave2.example.com","tier_code":"std","tier_mode":"auto"}`

	// 1. CreateAdtyAdminSite: missing proof -> 403; wrong action proof -> 403; valid proof -> 200.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites", strings.NewReader(createBody))
		rootAuth.apply(c, "")
		CreateAdtyAdminSite(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites", strings.NewReader(createBody))
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminSiteCreateOperation(service.AdtyAdminSiteCreateContext{
			OwnerUsername: "w2owner1",
			Subdomain:     "tampered-sub",
			RootDomain:    "sites.wave2.example.com",
			TierCode:      "std",
			TierMode:      "auto",
		})))
		CreateAdtyAdminSite(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPost, "/api/adty/admin/sites", strings.NewReader(createBody))
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminSiteCreateOperation(service.AdtyAdminSiteCreateContext{
			OwnerUsername: "w2owner1",
			Subdomain:     "w2shop",
			RootDomain:    "sites.wave2.example.com",
			TierCode:      "std",
			TierMode:      "auto",
		})))
		CreateAdtyAdminSite(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"success":true`)
	}

	var createdSite model.AdtySite
	require.NoError(t, db.Where("subdomain = ?", "w2shop").First(&createdSite).Error)
	require.Greater(t, createdSite.Id, 0)

	// 2. SetAdtyAdminSiteStatus (close): missing proof -> 403; wrong site_id/action -> 403; valid proof -> 200.
	closeBody := `{"status":"closed","immediate":true,"reason":"wave2 close test"}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id)+"/status", strings.NewReader(closeBody))
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(c, "")
		SetAdtyAdminSiteStatus(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrongID := httptest.NewRecorder()
		cWrongID, _ := gin.CreateTestContext(recWrongID)
		cWrongID.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id)+"/status", strings.NewReader(closeBody))
		cWrongID.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(cWrongID, rootAuth.issueProof(t, service.AdtyAdminSiteLifecycleOperation(createdSite.Id+1, "close")))
		SetAdtyAdminSiteStatus(cWrongID)
		assertSecurityCode(t, recWrongID, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recWrongAction := httptest.NewRecorder()
		cWrongAction, _ := gin.CreateTestContext(recWrongAction)
		cWrongAction.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id)+"/status", strings.NewReader(closeBody))
		cWrongAction.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(cWrongAction, rootAuth.issueProof(t, service.AdtyAdminSiteLifecycleOperation(createdSite.Id, "delete")))
		SetAdtyAdminSiteStatus(cWrongAction)
		assertSecurityCode(t, recWrongAction, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id)+"/status", strings.NewReader(closeBody))
		cOK.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminSiteLifecycleOperation(createdSite.Id, "close")))
		SetAdtyAdminSiteStatus(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"success":true`)
	}

	// 3. DeleteAdtyAdminSite: missing proof -> 403; wrong action/site_id -> 403; valid proof -> 200.
	delBody := `{"reason":"wave2 delete test"}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodDelete, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id), strings.NewReader(delBody))
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(c, "")
		DeleteAdtyAdminSite(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodDelete, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id), strings.NewReader(delBody))
		cWrong.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminSiteLifecycleOperation(createdSite.Id, "close")))
		DeleteAdtyAdminSite(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodDelete, "/api/adty/admin/sites/"+strconv.Itoa(createdSite.Id), strings.NewReader(delBody))
		cOK.Params = gin.Params{{Key: "id", Value: strconv.Itoa(createdSite.Id)}}
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminSiteLifecycleOperation(createdSite.Id, "delete")))
		DeleteAdtyAdminSite(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"deleted":true`)
	}
}

func TestWave2ControlPlaneStepUp_ResellerAndWithdrawSettings(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)

	// 4. PUT /api/adty/admin/reseller/settings
	resellerBody := `{"freeze_days":14}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/reseller/settings", strings.NewReader(resellerBody))
		rootAuth.apply(c, "")
		UpdateAdtyResellerSettings(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/reseller/settings", strings.NewReader(resellerBody))
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminWithdrawSettingsOperation()))
		UpdateAdtyResellerSettings(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_SCOPE_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/reseller/settings", strings.NewReader(resellerBody))
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminResellerSettingsOperation()))
		UpdateAdtyResellerSettings(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"freeze_days":14`)
	}

	// 5. PUT /api/adty/admin/site-withdrawals/rules
	withdrawBody := `{"min_usd":"20","networks":["TRC20"],"usdt_network_fees":{"TRC20":"1.5"}}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/site-withdrawals/rules", strings.NewReader(withdrawBody))
		rootAuth.apply(c, "")
		PutAdtySiteWithdrawRules(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/site-withdrawals/rules", strings.NewReader(withdrawBody))
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminResellerSettingsOperation()))
		PutAdtySiteWithdrawRules(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_SCOPE_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/site-withdrawals/rules", strings.NewReader(withdrawBody))
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminWithdrawSettingsOperation()))
		PutAdtySiteWithdrawRules(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"saved":true`)

		stale := httptest.NewRecorder()
		cStale, _ := gin.CreateTestContext(stale)
		cStale.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/site-withdrawals/rules",
			strings.NewReader(`{"min_usd":"30","networks":["TRC20"],"expected_revision":0}`))
		rootAuth.apply(cStale, rootAuth.issueProof(t, service.AdtyAdminWithdrawSettingsOperation()))
		PutAdtySiteWithdrawRules(cStale)
		require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())

		var optCount int64
		require.NoError(t, db.Model(&model.Option{}).Where("key = ?", model.AdtyStoreOptionPrefix+"site_withdraw.rules").Count(&optCount).Error)
		assert.Greater(t, optCount, int64(0))

		legacy := httptest.NewRecorder()
		cLegacy, _ := gin.CreateTestContext(legacy)
		cLegacy.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/site-withdrawals/rules",
			strings.NewReader(`{"min_usd":"99","fee_usd":"3","usdt_usd_rate":"0.98"}`))
		rootAuth.apply(cLegacy, rootAuth.issueProof(t, service.AdtyAdminWithdrawSettingsOperation()))
		PutAdtySiteWithdrawRules(cLegacy)
		require.Equal(t, http.StatusBadRequest, legacy.Code, legacy.Body.String())
		assert.Contains(t, legacy.Body.String(), "1 USD = 1 USDT")
		rules, err := service.LoadAdtySiteWithdrawRules()
		require.NoError(t, err)
		assert.Equal(t, "20", rules.MinUSD)
		assert.Equal(t, "1.5", rules.USDTNetworkFees["TRC20"])
	}
}

func TestWave2ControlPlaneStepUp_BonusMethodWrite(t *testing.T) {
	db, rootAuth := setupWave2ControlPlaneTestDB(t)

	owner := model.User{Username: "w2_bonus_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "w2bonus", RootDomain: "sites.wave2.example.com", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)

	// 6a. PUT /api/adty/admin/bonus-methods (main_rates, site_id=0)
	mainBody := `{"method":"usdt","enabled":true,"rate":"0.05"}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(mainBody))
		rootAuth.apply(c, "")
		PutAdtyMainMethodBonus(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrong := httptest.NewRecorder()
		cWrong, _ := gin.CreateTestContext(recWrong)
		cWrong.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(mainBody))
		rootAuth.apply(cWrong, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(site.Id, "margin_fill")))
		PutAdtyMainMethodBonus(cWrong)
		assertSecurityCode(t, recWrong, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/bonus-methods", strings.NewReader(mainBody))
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(0, "main_rates")))
		PutAdtyMainMethodBonus(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"rate":"0.05"`)
	}

	// 6b. PUT /api/adty/admin/sites/:id/bonus-margin-fill (margin_fill, site_id=:id)
	fillBody := `{"enabled":true}`
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/bonus-margin-fill", strings.NewReader(fillBody))
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		rootAuth.apply(c, "")
		PutAdtySiteBonusMarginFill(c)
		assertSecurityCode(t, rec, "SECURITY_PROOF_REQUIRED")

		recWrongAction := httptest.NewRecorder()
		cWrongAction, _ := gin.CreateTestContext(recWrongAction)
		cWrongAction.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/bonus-margin-fill", strings.NewReader(fillBody))
		cWrongAction.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		rootAuth.apply(cWrongAction, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(0, "main_rates")))
		PutAdtySiteBonusMarginFill(cWrongAction)
		assertSecurityCode(t, recWrongAction, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recWrongSite := httptest.NewRecorder()
		cWrongSite, _ := gin.CreateTestContext(recWrongSite)
		cWrongSite.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/bonus-margin-fill", strings.NewReader(fillBody))
		cWrongSite.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		rootAuth.apply(cWrongSite, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(site.Id+1, "margin_fill")))
		PutAdtySiteBonusMarginFill(cWrongSite)
		assertSecurityCode(t, recWrongSite, "SECURITY_PROOF_CONTEXT_MISMATCH")

		recOK := httptest.NewRecorder()
		cOK, _ := gin.CreateTestContext(recOK)
		cOK.Request = httptest.NewRequest(http.MethodPut, "/api/adty/admin/sites/"+strconv.Itoa(site.Id)+"/bonus-margin-fill", strings.NewReader(fillBody))
		cOK.Params = gin.Params{{Key: "id", Value: strconv.Itoa(site.Id)}}
		rootAuth.apply(cOK, rootAuth.issueProof(t, service.AdtyAdminBonusMethodWriteOperation(site.Id, "margin_fill")))
		PutAdtySiteBonusMarginFill(cOK)
		require.Equal(t, http.StatusOK, recOK.Code, recOK.Body.String())
		assert.Contains(t, recOK.Body.String(), `"enabled":true`)
		assert.True(t, adty_setting.SiteBonusMarginFillAllowed(site.Id))
	}
}
