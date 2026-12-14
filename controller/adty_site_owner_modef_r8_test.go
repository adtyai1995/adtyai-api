package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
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
