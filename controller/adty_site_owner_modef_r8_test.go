package controller

import (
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
