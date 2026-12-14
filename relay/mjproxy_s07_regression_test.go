package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// An upstream outcome that cannot be told apart from "accepted" (a body that stops mid-way) must keep
// the charge and leave a task row and a consume log, for the normal submit and for face swap alike.
// Face swap used to return before inserting anything: the money was taken with nothing to reconcile.
func TestMidjourneyAmbiguousSubmitPersistsTaskAndCharge(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		body      string
		model     string
		mode      int
		action    string
		handle    func(*gin.Context, *relaycommon.RelayInfo) *appdto.MidjourneyResponse
		wantQuota int
	}{
		{"imagine", "/mj/submit/imagine", `{"prompt":"cat"}`, "mj_imagine", relayconstant.RelayModeMidjourneyImagine, constant.MjActionImagine, RelayMidjourneySubmit, 50_000},
		{"swap face", "/mj/insight-face/swap", `{"sourceBase64":"AAAA","targetBase64":"BBBB"}`, "mj_swap_face", relayconstant.RelayModeSwapFace, constant.MjActionSwapFace, RelaySwapFace, 25_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkMidjourneyAmbiguousSubmit(t, tc.path, tc.body, tc.model, tc.mode, tc.action, tc.handle, tc.wantQuota)
		})
	}
}

func checkMidjourneyAmbiguousSubmit(t *testing.T, path, body, modelName string, mode int, action string,
	handle func(*gin.Context, *relaycommon.RelayInfo) *appdto.MidjourneyResponse, wantQuota int) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	var dialector gorm.Dialector = sqlite.Open("file:" + t.Name() + "?mode=memory&cache=shared")
	if dsn := os.Getenv("ADTY_TEST_PG_DSN"); dsn != "" {
		base, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		sqlBase, err := base.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlBase.Close() })
		var version int
		require.NoError(t, base.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		schema := fmt.Sprintf("adty_mj_submit_%d", time.Now().UnixNano())
		require.NoError(t, base.Exec("CREATE SCHEMA "+schema).Error)
		t.Cleanup(func() { _ = base.Exec("DROP SCHEMA " + schema + " CASCADE").Error })
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dialector = postgres.Open(dsn + sep + "search_path=" + schema)
	}
	db, err := gorm.Open(dialector, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMemory := common.RedisEnabled, common.MemoryCacheEnabled
	oldLog, oldBatch := common.LogConsumeEnabled, common.BatchUpdateEnabled
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	common.LogConsumeEnabled, common.BatchUpdateEnabled = true, false
	if dialector.Name() == "postgres" {
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	}
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldMemory
		common.LogConsumeEnabled, common.BatchUpdateEnabled = oldLog, oldBatch
	})
	require.NoError(t, db.AutoMigrate(
		&model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{},
		&model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.AdtyBalanceLedger{},
		&model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyOperatingPrincipalEvent{}, &model.PaymentOrder{},
		&model.AdtySite{}, &model.AdtySiteCustomer{}, &model.AdtySiteEarningEvent{}, &model.AdtyAnomalyDisposition{},
	))
	user := model.User{Username: "ambiguous_mj", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 1_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mj-test-key", Group: "default", Status: common.TokenStatusEnabled, RemainQuota: 1_000_000}
	require.NoError(t, db.Create(&token).Error)
	channel := model.Channel{Type: constant.ChannelTypeMidjourney, Name: "mj-test", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "mj-test-funds", 1_000_000, 0))
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"code":1`)
	}))
	defer upstream.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("base_url", upstream.URL)
	c.Set("channel_id", channel.Id)
	c.Set("token_name", "mj-test")
	c.Set("username", user.Username)
	common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMidjourney)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, appdto.ChannelSettings{})
	info := &relaycommon.RelayInfo{
		UserId: user.Id, TokenId: token.Id, OriginModelName: modelName, UsingGroup: "default",
		RelayMode: mode, StartTime: time.Now(),
	}
	response := handle(c, info)
	require.NotNil(t, response)
	assert.Equal(t, "read_response_body_failed", response.Description)
	assert.Equal(t, int32(1), calls.Load())
	var tasks []model.Task
	require.NoError(t, db.Where("platform = ? AND user_id = ?", constant.TaskPlatformMidjourney, user.Id).Find(&tasks).Error)
	require.Len(t, tasks, 1, "an ambiguous charge must retain its task for manual reconciliation")
	assert.Equal(t, model.TaskStatus("AMBIGUOUS"), tasks[0].Status)
	assert.Equal(t, "100%", tasks[0].Progress)
	assert.Equal(t, "ambiguous_upstream_submit", tasks[0].FailReason)
	assert.Empty(t, model.GetAllUnFinishTasks())
	assert.False(t, model.HasUnfinishedMidjourneyTasks())
	var operations []model.BillingOperation
	require.NoError(t, db.Where("user_id = ?", user.Id).Find(&operations).Error)
	require.Len(t, operations, 1)
	assert.Equal(t, model.BillingSettled, operations[0].State)
	assert.Equal(t, int64(tasks[0].ID), operations[0].ReferenceId)
	assert.Equal(t, wantQuota, operations[0].AppliedQuota)
	var logs []model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1, "the charge must leave a consume log")
	assert.Equal(t, wantQuota, logs[0].Quota)
	assert.Equal(t, service.CovertMjpActionToModelName(action), logs[0].ModelName)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 1_000_000-wantQuota, user.Quota)
}

func TestShouldSkipMidjourneyQuota_RequiresActionOriginMode(t *testing.T) {
	cases := []struct {
		name            string
		originRelayMode int
		action          string
		wantSkip        bool
	}{
		{
			name:            "action_inpaint_allowed",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionInPaint,
			wantSkip:        true,
		},
		{
			name:            "action_custom_zoom_allowed",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionCustomZoom,
			wantSkip:        true,
		},
		{
			name:            "action_upscale_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyAction,
			action:          constant.MjActionUpscale,
			wantSkip:        false,
		},
		{
			name:            "direct_change_inpaint_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyChange,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
		{
			name:            "direct_change_custom_zoom_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyChange,
			action:          constant.MjActionCustomZoom,
			wantSkip:        false,
		},
		{
			name:            "simple_change_inpaint_spoof_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneySimpleChange,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
		{
			name:            "modal_inpaint_must_bill",
			originRelayMode: relayconstant.RelayModeMidjourneyModal,
			action:          constant.MjActionInPaint,
			wantSkip:        false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldSkipMidjourneyQuota(tc.originRelayMode, tc.action); got != tc.wantSkip {
				t.Fatalf("shouldSkipMidjourneyQuota(%d, %q) = %v, want %v", tc.originRelayMode, tc.action, got, tc.wantSkip)
			}
		})
	}
}

func TestRewriteMidjourneyResponseCode_OnlyModifiesTopLevelCode(t *testing.T) {
	raw := []byte(`{"code": 21, "description": "example literal \"code\":21 should stay intact", "result": "task-1"}`)
	updated := rewriteMidjourneyResponseCode(raw, 21, 1)
	if gjson.GetBytes(updated, "code").Int() != 1 {
		t.Fatalf("expected top-level code rewritten to 1, got %s", string(updated))
	}
	if got := gjson.GetBytes(updated, "description").String(); got != `example literal "code":21 should stay intact` {
		t.Fatalf("expected description text untouched, got %q", got)
	}

	unchanged := rewriteMidjourneyResponseCode([]byte(`{"code": 22, "description": "queued"}`), 21, 1)
	if gjson.GetBytes(unchanged, "code").Int() != 22 {
		t.Fatalf("expected non-matching code untouched, got %s", string(unchanged))
	}
}

func TestModeF_P1_05_CoverMidjourneyTaskDtoUsesSiteAPIBaseURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Option{}, &model.AdtySite{}, &model.AdtySiteDomain{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	oldAddr := system_setting.ServerAddress
	oldFwd := setting.MjForwardUrlEnabled
	oldAPIBase := adty_setting.GetSiteSetting().APIBaseURL
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	system_setting.ServerAddress = "https://main-secret.example.com"
	setting.MjForwardUrlEnabled = true
	service.InvalidateAdtySiteCache()
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_site_setting.api_base_url": oldAPIBase})
		model.DB = oldDB
		system_setting.ServerAddress = oldAddr
		setting.MjForwardUrlEnabled = oldFwd
		service.InvalidateAdtySiteCache()
	})

	site := &model.AdtySite{
		Id: 8801, OwnerUserId: 88001, Subdomain: "mjshop", RootDomain: "sites.test", Status: model.AdtySiteStatusActive,
	}
	if err := db.Create(site).Error; err != nil {
		t.Fatalf("create site: %v", err)
	}
	if err := db.Create(&model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "api.mjshop.custom", Role: model.AdtySiteDomainRoleBaseURL,
		ManagedBy: "owner", Status: model.AdtySiteDomainActive, DesiredState: "serve", AutomationState: "ready",
	}).Error; err != nil {
		t.Fatalf("create domain: %v", err)
	}
	service.InvalidateAdtySiteCache()

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/mj/task/mj-task-1/fetch", nil)
	c.Set(service.AdtySiteContextKey, site)

	origin := &model.Midjourney{
		MjId:     "mj-task-1",
		Status:   "SUCCESS",
		ImageUrl: "https://cdn.upstream.invalid/pic.png",
	}
	got := coverMidjourneyTaskDto(c, origin)
	if got.ImageUrl == "" {
		t.Fatalf("expected non-empty subsite MJ image URL")
	}
	if !gjson.Valid(`"` + got.ImageUrl + `"`) {
		t.Fatalf("unexpected url: %q", got.ImageUrl)
	}
	if got.ImageUrl[:len("https://api.mjshop.custom/")] != "https://api.mjshop.custom/" {
		t.Fatalf("NEW-P1-05: expected subsite API base URL, got %q", got.ImageUrl)
	}

	// Main-site request with unset APIBaseURL must NOT leak ServerAddress.
	if err := model.ApplyOptionValues(map[string]string{"adty_site_setting.api_base_url": ""}); err != nil {
		t.Fatalf("clear api_base_url: %v", err)
	}
	cMain, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMain.Request = httptest.NewRequest(http.MethodGet, "/mj/task/mj-task-1/fetch", nil)
	gotMain := coverMidjourneyTaskDto(cMain, origin)
	if gotMain.ImageUrl != "" {
		t.Fatalf("NEW-P1-05: expected empty ImageUrl when main APIBaseURL is unset, got %q", gotMain.ImageUrl)
	}
}

func TestModeF_R2_P1_02_MidjourneyImageProxyOwnerAndHostIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Option{}, &model.User{}, &model.Task{}, &model.AdtySite{}, &model.AdtySiteDomain{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	oldAddr := system_setting.ServerAddress
	oldFwd := setting.MjForwardUrlEnabled
	oldSecret := common.CryptoSecret
	oldAPIBase := adty_setting.GetSiteSetting().APIBaseURL
	oldResellerEnabled := adty_setting.GetResellerSetting().Enabled
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	system_setting.ServerAddress = "https://main.example.com"
	setting.MjForwardUrlEnabled = true
	common.CryptoSecret = "test-mj-secret-for-modef-r2"
	if err := model.ApplyOptionValues(map[string]string{
		"adty_site_setting.api_base_url": "https://api.main.example.com",
		"adty_reseller_setting.enabled":  "true",
	}); err != nil {
		t.Fatalf("apply options: %v", err)
	}
	service.InvalidateAdtySiteCache()
	t.Cleanup(func() {
		resellerFlag := "false"
		if oldResellerEnabled {
			resellerFlag = "true"
		}
		_ = model.ApplyOptionValues(map[string]string{
			"adty_site_setting.api_base_url": oldAPIBase,
			"adty_reseller_setting.enabled":  resellerFlag,
		})
		model.DB = oldDB
		system_setting.ServerAddress = oldAddr
		setting.MjForwardUrlEnabled = oldFwd
		common.CryptoSecret = oldSecret
		service.InvalidateAdtySiteCache()
	})

	siteA := &model.AdtySite{
		Id: 8901, OwnerUserId: 89001, Subdomain: "mja", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	siteB := &model.AdtySite{
		Id: 8902, OwnerUserId: 89002, Subdomain: "mjb", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	for _, s := range []*model.AdtySite{siteA, siteB} {
		if err := db.Create(s).Error; err != nil {
			t.Fatalf("create site %d: %v", s.Id, err)
		}
	}
	for _, d := range []*model.AdtySiteDomain{
		{
			SiteId: siteA.Id, Hostname: "api.mja.custom", Role: model.AdtySiteDomainRoleBaseURL,
			ManagedBy: "owner", Status: model.AdtySiteDomainActive, DesiredState: "serve", AutomationState: "ready",
		},
		{
			SiteId: siteB.Id, Hostname: "api.mjb.custom", Role: model.AdtySiteDomainRoleBaseURL,
			ManagedBy: "owner", Status: model.AdtySiteDomainActive, DesiredState: "serve", AutomationState: "ready",
		},
	} {
		if err := db.Create(d).Error; err != nil {
			t.Fatalf("create domain %s: %v", d.Hostname, err)
		}
	}
	service.InvalidateAdtySiteCache()

	ownerEnabled := &model.User{
		Id: 89101, Username: "mja_customer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, SiteId: siteA.Id,
	}
	ownerDisabled := &model.User{
		Id: 89102, Username: "mja_disabled", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusDisabled, SiteId: siteA.Id,
	}
	for _, u := range []*model.User{ownerEnabled, ownerDisabled} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", u.Id, err)
		}
	}
	taskActive := &model.Midjourney{
		UserId:   ownerEnabled.Id,
		MjId:     "mj-r2-active",
		Status:   "SUCCESS",
		ImageUrl: "http://127.0.0.1:1/blocked.png",
	}
	taskDisabled := &model.Midjourney{
		UserId:   ownerDisabled.Id,
		MjId:     "mj-r2-disabled",
		Status:   "SUCCESS",
		ImageUrl: "http://127.0.0.1:1/blocked.png",
	}
	for _, task := range []*model.Midjourney{taskActive, taskDisabled} {
		if err := task.Insert(); err != nil {
			t.Fatalf("insert task %s: %v", task.MjId, err)
		}
	}

	// 1. Even on a main-site request context (e.g. admin listing), coverMidjourneyTaskDto anchors to task owner's site API domain.
	cMain, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMain.Request = httptest.NewRequest(http.MethodGet, "https://api.main.example.com/mj/task/mj-r2-active/fetch", nil)
	dtoTask := coverMidjourneyTaskDto(cMain, taskActive)
	if !strings.HasPrefix(dtoTask.ImageUrl, "https://api.mja.custom/mj/image/mj-r2-active?") {
		t.Fatalf("expected owner subsite A API base URL, got %q", dtoTask.ImageUrl)
	}

	callImageProxy := func(task *model.Midjourney, host string) int {
		signedPath, err := service.MidjourneyImagePath(task.Id, task.MjId, time.Now())
		if err != nil {
			t.Fatalf("sign path: %v", err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+signedPath, nil)
		c.Request.Host = host
		c.Params = gin.Params{{Key: "id", Value: task.MjId}}
		RelayMidjourneyImage(c)
		return w.Code
	}

	// 2. Disabled owner must receive 404 even on their own site's API domain.
	if code := callImageProxy(taskDisabled, "api.mja.custom"); code != http.StatusNotFound {
		t.Fatalf("disabled owner expected 404, got %d", code)
	}
	// 3. Cross-subsite API host must receive 404.
	if code := callImageProxy(taskActive, "api.mjb.custom"); code != http.StatusNotFound {
		t.Fatalf("cross-subsite host expected 404, got %d", code)
	}
	// 4. Main-site API host must receive 404 for subsite A's task.
	if code := callImageProxy(taskActive, "api.main.example.com"); code != http.StatusNotFound {
		t.Fatalf("main-site host for subsite task expected 404, got %d", code)
	}
	// 5. Enabled owner on their own site's API domain passes the owner/host guard (and hits downstream SSRF guard 400).
	if code := callImageProxy(taskActive, "api.mja.custom"); code == http.StatusNotFound {
		t.Fatalf("enabled owner on own site API domain must pass owner/host guard, got 404")
	}
	// Upstream IDs are not globally unique. A customer's signed image must
	// select that exact task, even if another site has the same upstream ID.
	otherOwner := &model.User{Id: 89103, Username: "mjb_customer", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: siteB.Id}
	if err := db.Create(otherOwner).Error; err != nil {
		t.Fatal(err)
	}
	duplicate := &model.Midjourney{UserId: otherOwner.Id, MjId: taskActive.MjId, Status: "SUCCESS", ImageUrl: "http://127.0.0.1:1/other.png"}
	if err := duplicate.Insert(); err != nil {
		t.Fatal(err)
	}
	imageURL, err := url.Parse(coverMidjourneyTaskDto(cMain, duplicate).ImageUrl)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"api.mja.custom", "api.mjb.custom"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+imageURL.RequestURI(), nil)
		c.Params = gin.Params{{Key: "id", Value: strings.TrimPrefix(imageURL.Path, "/mj/image/")}}
		RelayMidjourneyImage(c)
		if host == "api.mja.custom" && w.Code != http.StatusNotFound {
			t.Errorf("duplicate upstream ID must not authorize the other site's image: %d", w.Code)
		}
		if host == "api.mjb.custom" && w.Code == http.StatusNotFound {
			t.Errorf("duplicate upstream ID must still select the authorized task on its own site")
		}
	}

	// Links issued before the task row was part of the signature carry no row id.
	// They must not guess between two tasks that share the upstream ID...
	callLegacyImageProxy := func(mjID, host string) int {
		signedPath, err := service.MidjourneyImagePath(0, mjID, time.Now())
		if err != nil {
			t.Fatalf("sign legacy path: %v", err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+signedPath, nil)
		c.Params = gin.Params{{Key: "id", Value: mjID}}
		RelayMidjourneyImage(c)
		return w.Code
	}
	for _, host := range []string{"api.mja.custom", "api.mjb.custom"} {
		if code := callLegacyImageProxy(taskActive.MjId, host); code != http.StatusNotFound {
			t.Errorf("legacy link with a duplicated upstream ID must be refused on %s, got %d", host, code)
		}
	}
	// ...but keep working while the upstream ID identifies exactly one task.
	legacyUnique := &model.Midjourney{UserId: taskActive.UserId, MjId: "mj-r2-legacy-unique", Status: "SUCCESS", ImageUrl: "http://127.0.0.1:1/legacy.png"}
	if err := legacyUnique.Insert(); err != nil {
		t.Fatal(err)
	}
	if code := callLegacyImageProxy(legacyUnique.MjId, "api.mja.custom"); code == http.StatusNotFound {
		t.Errorf("legacy link with a unique upstream ID must keep working")
	}
	// A task row id that does not belong to the signed upstream ID must not resolve.
	wrongRowPath, err := service.MidjourneyImagePath(duplicate.Id, legacyUnique.MjId, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wrongRow := httptest.NewRecorder()
	cWrong, _ := gin.CreateTestContext(wrongRow)
	cWrong.Request = httptest.NewRequest(http.MethodGet, "https://api.mja.custom"+wrongRowPath, nil)
	cWrong.Params = gin.Params{{Key: "id", Value: legacyUnique.MjId}}
	RelayMidjourneyImage(cWrong)
	if wrongRow.Code != http.StatusNotFound {
		t.Errorf("a row id from a different upstream ID must not resolve, got %d", wrongRow.Code)
	}
}
