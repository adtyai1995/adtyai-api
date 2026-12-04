package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestModeF_R2_P2_01_MidjourneyTimeoutSweep(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Task{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	oldTimeout := constant.TaskTimeoutMinutes
	model.DB = db
	constant.TaskTimeoutMinutes = 4320
	t.Cleanup(func() {
		model.DB = oldDB
		constant.TaskTimeoutMinutes = oldTimeout
	})

	nowMs := time.Now().UnixMilli()
	oldSubmitMs := nowMs - int64(constant.TaskTimeoutMinutes+5)*60*1000
	recentSubmitMs := nowMs - 10*60*1000

	staleTask := &model.Midjourney{
		UserId: 95001, MjId: "mj-stale-72h", Status: "IN_PROGRESS", Progress: "30%",
		SubmitTime: oldSubmitMs, Quota: 0,
	}
	freshTask := &model.Midjourney{
		UserId: 95001, MjId: "mj-fresh-10m", Status: "IN_PROGRESS", Progress: "50%",
		SubmitTime: recentSubmitMs, Quota: 0,
	}
	doneTask := &model.Midjourney{
		UserId: 95001, MjId: "mj-done-old", Status: "SUCCESS", Progress: "100%",
		SubmitTime: oldSubmitMs, Quota: 0,
	}
	for _, task := range []*model.Midjourney{staleTask, freshTask, doneTask} {
		if err := task.Insert(); err != nil {
			t.Fatalf("insert %s: %v", task.MjId, err)
		}
	}

	sweepTimedOutMidjourneyTasks(context.Background(), model.GetAllUnFinishTasks())

	gotStale := model.GetByOnlyMJId("mj-stale-72h")
	if gotStale == nil || gotStale.Status != "FAILURE" || gotStale.Progress != "100%" || gotStale.FailReason != "Task timed out" {
		t.Fatalf("R2-P2-01: expected stale >72h MJ task to be CAS-failed, got %+v", gotStale)
	}
	gotFresh := model.GetByOnlyMJId("mj-fresh-10m")
	if gotFresh == nil || gotFresh.Status != "IN_PROGRESS" {
		t.Fatalf("expected fresh MJ task untouched, got %+v", gotFresh)
	}
	gotDone := model.GetByOnlyMJId("mj-done-old")
	if gotDone == nil || gotDone.Status != "SUCCESS" {
		t.Fatalf("expected SUCCESS MJ task immutable, got %+v", gotDone)
	}
}

func TestModeF_R2_P2_03_OwnerEarningsAndExportStripPartnerOverlap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyCommissionOffset{},
		&model.AdtyWithdrawal{},
	); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	owner := &model.User{
		Id: 96001, Username: "owner_p203", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}
	cust := &model.User{
		Id: 96002, Username: "cust_p203", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 96101,
	}
	for _, u := range []*model.User{owner, cust} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", u.Id, err)
		}
	}
	site := &model.AdtySite{
		Id: 96101, OwnerUserId: owner.Id, Subdomain: "p203site", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	if err := db.Create(site).Error; err != nil {
		t.Fatalf("create site: %v", err)
	}
	for _, w := range []*model.AdtySiteWallet{
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(10)},
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(10)},
	} {
		if err := db.Create(w).Error; err != nil {
			t.Fatalf("create wallet: %v", err)
		}
	}

	rows := []model.AdtySiteEarningDaily{
		{SiteId: site.Id, SiteOwnerUserId: owner.Id, Day: "2026-12-03", UserId: cust.Id, Kind: "usage", Reason: model.AdtySiteRiskPartnerOverlap, Revenue: decimal.NewFromInt(10), Earning: decimal.NewFromInt(2), Status: "settled"},
		{SiteId: site.Id, SiteOwnerUserId: owner.Id, Day: "2026-12-02", UserId: cust.Id, Kind: "skipped", Reason: model.AdtySiteRiskSelfUse, Revenue: decimal.NewFromInt(5), Earning: decimal.Zero, Status: "settled"},
		{SiteId: site.Id, SiteOwnerUserId: owner.Id, Day: "2026-12-01", UserId: cust.Id, Kind: "skipped", Reason: model.AdtySiteRiskMigration, Revenue: decimal.NewFromInt(4), Earning: decimal.Zero, Status: "settled"},
	}
	for i := range rows {
		if err := db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("create earning row %d: %v", i, err)
		}
	}

	// 1. JSON earnings endpoint must strip partner_overlap while preserving self_use and migration.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/site/earnings?p=1&page_size=20", nil)
	c.Set("id", owner.Id)
	c.Set(service.AdtySiteContextKey, site)
	GetAdtyOwnerEarnings(c)
	if w.Code != http.StatusOK {
		t.Fatalf("GetAdtyOwnerEarnings HTTP %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "partner_overlap") {
		t.Fatalf("R2-P2-03: GetAdtyOwnerEarnings leaked partner_overlap: %s", body)
	}
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Page struct {
				Items []struct {
					Day    string `json:"day"`
					Reason string `json:"reason"`
				} `json:"items"`
			} `json:"page"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal earnings response: %v", err)
	}
	byDay := map[string]string{}
	for _, it := range resp.Data.Page.Items {
		byDay[it.Day] = it.Reason
	}
	if byDay["2026-12-03"] != "" || byDay["2026-12-02"] != model.AdtySiteRiskSelfUse || byDay["2026-12-01"] != model.AdtySiteRiskMigration {
		t.Fatalf("unexpected sanitized reasons in JSON: %+v", byDay)
	}

	// 2. CSV earnings export must also strip partner_overlap while preserving self_use and migration.
	wCSV := httptest.NewRecorder()
	cCSV, _ := gin.CreateTestContext(wCSV)
	cCSV.Request = httptest.NewRequest(http.MethodGet, "/api/adty/site/export?kind=earnings", nil)
	cCSV.Set("id", owner.Id)
	cCSV.Set(service.AdtySiteContextKey, site)
	GetAdtyOwnerExport(cCSV)
	if wCSV.Code != http.StatusOK {
		t.Fatalf("GetAdtyOwnerExport HTTP %d: %s", wCSV.Code, wCSV.Body.String())
	}
	csvBody := wCSV.Body.String()
	if strings.Contains(csvBody, "partner_overlap") {
		t.Fatalf("R2-P2-03: GetAdtyOwnerExport leaked partner_overlap: %s", csvBody)
	}
	if !strings.Contains(csvBody, `,"self_use",`) || !strings.Contains(csvBody, `,"migration",`) {
		t.Fatalf("expected self_use and migration preserved in CSV export: %s", csvBody)
	}
}

// rules/02 §6: an async task is judged only by the upstream result or the 72 hour
// sweep. A Midjourney task still running upstream after one hour (relax queue) must
// not be failed and refunded by polling.
func TestMidjourneyPollKeepsSlowTaskRunningPastOneHour(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Task{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"mj-slow-2h","status":"IN_PROGRESS","progress":"50%"}]`))
	}))
	t.Cleanup(upstream.Close)

	submitMs := time.Now().Add(-2 * time.Hour).UnixMilli()
	slow := &model.Midjourney{UserId: 95002, MjId: "mj-slow-2h", ChannelId: 1, Code: 1, Status: "IN_PROGRESS", Progress: "10%", SubmitTime: submitMs}
	if err := slow.Insert(); err != nil {
		t.Fatalf("insert: %v", err)
	}

	channel := &model.Channel{Id: 1, Key: "sk-test", BaseURL: common.GetPointer(upstream.URL)}
	pollMidjourneyTaskBucket(context.Background(), channel, upstream.URL+"/mj/task/list-by-condition", "sk-test", []string{"mj-slow-2h"},
		map[string]*model.Midjourney{"mj-slow-2h": slow})

	got := model.GetByOnlyMJId("mj-slow-2h")
	if got == nil || got.Status != "IN_PROGRESS" || got.Progress != "50%" || got.FailReason != "" {
		t.Fatalf("expected the slow task to keep running with the upstream progress, got %+v", got)
	}
}
