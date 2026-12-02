package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound8P2_02_SanitizePublicHomePageContentBlocksCustomAndPlatformBaseHosts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtySiteDomain{}))
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = origDB
		service.InvalidateAdtySiteCache()
	})

	require.NoError(t, db.Create(&model.AdtySite{
		Id: 8910, Subdomain: "alpha", RootDomain: "resell.example", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 8910, Hostname: "shop.custom-partner.example", Role: model.AdtySiteDomainRoleSite, Status: model.AdtySiteDomainActive,
	}).Error)
	service.InvalidateAdtySiteCache()

	oldRes := adty_setting.GetResellerSetting()
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			"adty_reseller_setting.edge_main_site_host":    oldRes.EdgeMainSiteHost,
			"adty_reseller_setting.fallback_origin":        oldRes.FallbackOrigin,
			"adty_reseller_setting.cname_target":           oldRes.CnameTarget,
			"adty_reseller_setting.domain_mainland_target": oldRes.DomainMainlandTarget,
		})
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"adty_reseller_setting.edge_main_site_host":    "edge-main.platform.example",
		"adty_reseller_setting.fallback_origin":        "fallback.platform.example",
		"adty_reseller_setting.cname_target":           "cname.platform.example",
		"adty_reseller_setting.domain_mainland_target": "cn-edge.platform.example",
	}))

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "https://alpha.resell.example/api/home_page_content", nil)
	c.Request.Host = "alpha.resell.example"

	blockedURLs := []string{
		"https://shop.custom-partner.example/landing",
		"https://edge-main.platform.example/",
		"https://sub.fallback.platform.example/",
		"https://cname.platform.example/home",
		"https://cn-edge.platform.example/",
		"https://adtyai.com/",
		"https://portal.adtyai-fz.top/",
		"https://node.adtyaicf.top/",
	}
	for _, raw := range blockedURLs {
		assert.Equal(t, "", sanitizePublicHomePageContent(c, nil, raw), "expected blocked URL: %s", raw)
	}

	allowed := "https://external-brand.example/home"
	assert.Equal(t, allowed, sanitizePublicHomePageContent(c, nil, allowed))
}
