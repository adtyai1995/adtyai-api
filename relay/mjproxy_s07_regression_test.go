package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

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

	callImageProxy := func(mjID, host string) int {
		signedPath, err := service.MidjourneyImagePath(mjID, time.Now())
		if err != nil {
			t.Fatalf("sign path: %v", err)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+signedPath, nil)
		c.Request.Host = host
		c.Params = gin.Params{{Key: "id", Value: mjID}}
		RelayMidjourneyImage(c)
		return w.Code
	}

	// 2. Disabled owner must receive 404 even on their own site's API domain.
	if code := callImageProxy(taskDisabled.MjId, "api.mja.custom"); code != http.StatusNotFound {
		t.Fatalf("disabled owner expected 404, got %d", code)
	}
	// 3. Cross-subsite API host must receive 404.
	if code := callImageProxy(taskActive.MjId, "api.mjb.custom"); code != http.StatusNotFound {
		t.Fatalf("cross-subsite host expected 404, got %d", code)
	}
	// 4. Main-site API host must receive 404 for subsite A's task.
	if code := callImageProxy(taskActive.MjId, "api.main.example.com"); code != http.StatusNotFound {
		t.Fatalf("main-site host for subsite task expected 404, got %d", code)
	}
	// 5. Enabled owner on their own site's API domain passes the owner/host guard (and hits downstream SSRF guard 400).
	if code := callImageProxy(taskActive.MjId, "api.mja.custom"); code == http.StatusNotFound {
		t.Fatalf("enabled owner on own site API domain must pass owner/host guard, got 404")
	}
}
