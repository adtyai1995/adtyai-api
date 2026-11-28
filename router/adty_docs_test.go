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
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAdtyDocsBrandDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtySiteDomain{}, &model.AdtySiteAudit{}))
	oldDB := model.DB
	model.DB = db
	service.InvalidateAdtySiteCache()
	t.Cleanup(func() {
		model.DB = oldDB
		service.InvalidateAdtySiteCache()
	})
	return db
}

func TestAdtySiteBrandDocsURLAndStatusOverride(t *testing.T) {
	db := setupAdtyDocsBrandDB(t)

	// 1. Validation: accepts empty and http(s) URLs; rejects unsafe schemes, whitespace, and >500 chars.
	validCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{" https://docs.sub.example/guide?a=1 ", "https://docs.sub.example/guide?a=1"},
		{"http://help.sub.example", "http://help.sub.example"},
	}
	for _, tc := range validCases {
		got, err := service.NormalizeAdtySiteBrand(service.AdtySiteBrandInput{DocsURL: tc.in})
		require.NoError(t, err, "input=%q", tc.in)
		assert.Equal(t, tc.want, got.DocsURL)
	}

	invalidCases := []string{
		"javascript:alert(1)",
		"ftp://docs.sub.example",
		"https://",
		"docs.sub.example",
		"https://docs.sub.example/has space",
		"https://docs.sub.example/" + strings.Repeat("a", 500),
	}
	for _, raw := range invalidCases {
		_, err := service.NormalizeAdtySiteBrand(service.AdtySiteBrandInput{DocsURL: raw})
		require.Error(t, err, "expected rejection for %q", raw)
	}

	// 2. SaveAdtyBrandPatch persists and clears docs_url on a site.
	site := model.AdtySite{
		OwnerUserId: 901,
		Subdomain:   "s1",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&site).Error)

	require.NoError(t, service.SaveAdtyBrandPatch(
		site.Id,
		site.OwnerUserId,
		map[string]string{"docs_url": "https://help.s1.example/"},
		map[string]string{"docs_url": ""},
		nil,
	))
	var reloaded model.AdtySite
	require.NoError(t, db.First(&reloaded, site.Id).Error)
	assert.Equal(t, "https://help.s1.example/", service.AdtyBrandFor(&reloaded).DocsURL)

	// 3. AdtyOverrideStatus exposes subsite docs_url, never leaks main site docs_link, and preserves docs_static_mounted.
	gin.SetMode(gin.TestMode)
	ctxWithCustom, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctxWithCustom.Set(service.AdtySiteContextKey, &reloaded)
	statusCustom := map[string]any{
		"docs_link":           "https://docs.adtyai.com",
		"docs_static_mounted": true,
	}
	service.AdtyOverrideStatus(ctxWithCustom, statusCustom)
	assert.Equal(t, "https://help.s1.example/", statusCustom["docs_link"])
	assert.Equal(t, true, statusCustom["docs_static_mounted"])

	// Clearing docs_url reverts subsite status.docs_link to "" (not main site's docs_link).
	require.NoError(t, service.SaveAdtyBrandPatch(
		site.Id,
		site.OwnerUserId,
		map[string]string{"docs_url": ""},
		map[string]string{"docs_url": "https://help.s1.example/"},
		nil,
	))
	require.NoError(t, db.First(&reloaded, site.Id).Error)
	ctxEmpty, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctxEmpty.Set(service.AdtySiteContextKey, &reloaded)
	statusEmpty := map[string]any{
		"docs_link":           "https://docs.adtyai.com",
		"docs_static_mounted": true,
	}
	service.AdtyOverrideStatus(ctxEmpty, statusEmpty)
	assert.Equal(t, "", statusEmpty["docs_link"])
	assert.Equal(t, true, statusEmpty["docs_static_mounted"])
}

func TestAdtyStaticDocsServingAndSubsiteOverride(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)

	parentDir := t.TempDir()
	docsDir := filepath.Join(parentDir, "docs")
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "guide", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "assets"), 0o755))

	require.NoError(t, os.WriteFile(filepath.Join(parentDir, "secret.txt"), []byte("TOP_SECRET"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte("<html><title>Docs Root</title></html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "404.html"), []byte("<html>Custom 404</html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "guide", "quickstart.html"), []byte("<html>Quickstart</html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "guide", "nested", "index.html"), []byte("<html>Nested</html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "app.hash.js"), []byte("console.log('ok')"), 0o644))
	// Best-effort symlink outside docsDir to verify os.OpenRoot containment.
	_ = os.Symlink(filepath.Join(parentDir, "secret.txt"), filepath.Join(docsDir, "escape.txt"))

	t.Setenv("ADTY_DOCS_DIR", docsDir)
	assert.True(t, service.AdtyStaticDocsMounted())

	buildRouter := func(site *model.AdtySite) *gin.Engine {
		r := gin.New()
		r.NoRoute(func(c *gin.Context) {
			if site != nil {
				c.Set(service.AdtySiteContextKey, site)
			}
			c.Next()
		}, AdtyStaticDocs(), func(c *gin.Context) {
			c.String(http.StatusOK, "SPA_FALLBACK")
		})
		return r
	}

	// Main site requests.
	mainRouter := buildRouter(nil)

	// /docs -> 301 /docs/ preserving query string.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs?lang=zh", nil)
	mainRouter.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/docs/?lang=zh", rec.Header().Get("Location"))

	// /docs/ -> 200 index.html with edge-cacheable s-maxage=300 and client must-revalidate.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Docs Root")
	assert.Equal(t, "public, max-age=0, s-maxage=300, must-revalidate", rec.Header().Get("Cache-Control"))

	// HEAD /docs/ -> 200 empty body.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.String())

	// VitePress cleanUrls: /docs/guide/quickstart -> guide/quickstart.html.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/guide/quickstart", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Quickstart")

	// Directory without trailing slash redirects to trailing slash; with trailing slash serves index.html.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/guide/nested", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	assert.Equal(t, "/docs/guide/nested/", rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/guide/nested/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Nested")

	// Hashed asset under /docs/assets/ gets immutable long-term cache.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/assets/app.hash.js", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "public, max-age=2592000, immutable", rec.Header().Get("Cache-Control"))
	assert.Contains(t, rec.Body.String(), "console.log('ok')")

	// Missing path returns 404 with custom 404.html.
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/not-found", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "Custom 404")

	// Path traversal and symlink escape are rejected and never return secret.txt.
	for _, attackPath := range []string{"/docs/../secret.txt", "/docs/guide/../../secret.txt", "/docs/escape.txt"} {
		rec = httptest.NewRecorder()
		mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com"+attackPath, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, "path=%s", attackPath)
		assert.NotContains(t, rec.Body.String(), "TOP_SECRET", "path=%s", attackPath)
	}

	// Subsite without custom docs_url and seo_index=false gets static docs + X-Robots-Tag: noindex.
	subNoSEO := &model.AdtySite{Id: 7, Subdomain: "s7", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive, SeoIndex: false}
	rec = httptest.NewRecorder()
	buildRouter(subNoSEO).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://s7.adtyai-fz.top/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))

	// Subsite with custom external docs_url redirects /docs and /docs/ to the external URL.
	rawCustomBrand, err := common.Marshal(service.AdtySiteBrandInput{Name: "Sub7", DocsURL: "https://help.sub7.example/start"})
	require.NoError(t, err)
	subCustom := &model.AdtySite{Id: 8, Subdomain: "s8", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive, Brand: string(rawCustomBrand)}
	for _, p := range []string{"/docs", "/docs/"} {
		rec = httptest.NewRecorder()
		buildRouter(subCustom).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://s8.adtyai-fz.top"+p, nil))
		assert.Equal(t, http.StatusFound, rec.Code, "path=%s", p)
		assert.Equal(t, "https://help.sub7.example/start", rec.Header().Get("Location"))
		assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	}

	// Self-redirect loop guard: subsite pointing docs_url at its own /docs/ still renders static docs cleanly.
	rawLoopBrand, err := common.Marshal(service.AdtySiteBrandInput{Name: "LoopSite", DocsURL: "https://s9.adtyai-fz.top/docs/"})
	require.NoError(t, err)
	subLoop := &model.AdtySite{Id: 9, Subdomain: "s9", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive, Brand: string(rawLoopBrand)}
	rec = httptest.NewRecorder()
	buildRouter(subLoop).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://s9.adtyai-fz.top/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Docs Root")

	// Disabling ADTY_DOCS_DIR falls through cleanly to the built-in React SPA.
	t.Setenv("ADTY_DOCS_DIR", "off")
	assert.False(t, service.AdtyStaticDocsMounted())
	rec = httptest.NewRecorder()
	mainRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "SPA_FALLBACK", rec.Body.String())
}

func TestAdtyStaticDocsBundledFallbackAndDisable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)

	bundledDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundledDir, "index.html"), []byte("<html>Bundled VitePress</html>"), 0o644))
	cleanupBundled := service.SetAdtyBundledStaticDocsDirForTest(bundledDir)
	defer cleanupBundled()

	buildRouter := func() *gin.Engine {
		r := gin.New()
		r.NoRoute(AdtyStaticDocs(), func(c *gin.Context) {
			c.String(http.StatusOK, "SPA_FALLBACK")
		})
		return r
	}

	// Default unset ADTY_DOCS_DIR falls back to bundled /app/docs when /data/docs is absent.
	t.Setenv("ADTY_DOCS_DIR", "")
	assert.True(t, service.AdtyStaticDocsMounted())
	rec := httptest.NewRecorder()
	buildRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Bundled VitePress")

	// Explicit default /data/docs also falls back to bundled docs when /data/docs has no index.html.
	t.Setenv("ADTY_DOCS_DIR", "/data/docs")
	assert.True(t, service.AdtyStaticDocsMounted())
	dir, ok := service.AdtyStaticDocsRootDir()
	assert.True(t, ok)
	assert.Equal(t, bundledDir, dir)

	// Explicit non-default custom dir overrides bundled docs when ready.
	overrideDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(overrideDir, "index.html"), []byte("<html>Hot Override</html>"), 0o644))
	t.Setenv("ADTY_DOCS_DIR", overrideDir)
	assert.True(t, service.AdtyStaticDocsMounted())
	rec = httptest.NewRecorder()
	buildRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Hot Override")

	// ADTY_DOCS_DIR=off disables BOTH external override and bundled fallback.
	t.Setenv("ADTY_DOCS_DIR", "off")
	assert.False(t, service.AdtyStaticDocsMounted())
	rec = httptest.NewRecorder()
	buildRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "SPA_FALLBACK", rec.Body.String())
}

func TestAdtyPublicReferralInfoForSite(t *testing.T) {
	db := setupAdtyDocsBrandDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteReferralRate{}, &model.AdtySiteReferralAffiliate{}))

	// Save & restore main referral options.
	prevOpts := map[string]string{}
	_ = config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "adty_referral_setting.") {
			prevOpts[key] = value
		}
		return nil
	})
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(prevOpts)
	})

	// 1. Main site disabled -> returns empty summary.
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"adty_referral_setting.enabled": "false",
	}))
	mainOff := service.AdtyPublicReferralInfoForSite(0)
	assert.False(t, mainOff.Enabled)
	assert.Empty(t, mainOff.DefaultRatePercent)
	assert.Empty(t, mainOff.WithdrawMethods)

	// 2. Main site enabled -> DefaultRate is already percentage (12.5 => "12.5").
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"adty_referral_setting.enabled":                "true",
		"adty_referral_setting.default_rate":           "12.5",
		"adty_referral_setting.freeze_days":            "7",
		"adty_referral_setting.min_withdraw_usd":       "20",
		"adty_referral_setting.usdt_withdraw_fee":      "1.5",
		"adty_referral_setting.withdraw_cny_rate":      "7.2",
		"adty_referral_setting.withdraw_methods":       `["usdt","alipay"]`,
		"adty_referral_setting.withdraw_usdt_networks": `["TRC20","BEP20"]`,
	}))
	mainOn := service.AdtyPublicReferralInfoForSite(0)
	assert.True(t, mainOn.Enabled)
	assert.Equal(t, "12.5", mainOn.DefaultRatePercent)
	assert.Equal(t, 7, mainOn.ObservationDays)
	assert.Equal(t, "20", mainOn.MinWithdrawUSD)
	assert.Equal(t, "1.5", mainOn.USDTWithdrawFeeUSD)
	assert.Equal(t, []string{"usdt", "alipay"}, mainOn.WithdrawMethods)
	assert.Equal(t, []string{"TRC20", "BEP20"}, mainOn.WithdrawUSDTNetworks)

	// 3. Subsite enabled -> fractional Rate (0.15 => "15") + observation days + usable withdraw methods.
	obs := int64(5)
	minUSD := decimal.RequireFromString("10")
	feeUSD := decimal.RequireFromString("1")
	methodsStr := `["usdt"]`
	netsStr := `["TRC20","XLAYER"]`
	site := model.AdtySite{
		OwnerUserId: 902,
		Subdomain:   "ref1",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
		MarketingPolicy: model.AdtySiteMarketingPolicy{
			ObservationDays:      &obs,
			MinUSD:               &minUSD,
			FeeUSD:               &feeUSD,
			WithdrawMethods:      &methodsStr,
			WithdrawUSDTNetworks: &netsStr,
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteReferralRate{
		SiteId:  site.Id,
		Rate:    decimal.RequireFromString("0.15"),
		Enabled: true,
	}).Error)

	subOn := service.AdtyPublicReferralInfoForSite(site.Id)
	assert.True(t, subOn.Enabled)
	assert.Equal(t, "15", subOn.DefaultRatePercent)
	assert.Equal(t, 5, subOn.ObservationDays)
	assert.Equal(t, "10", subOn.MinWithdrawUSD)
	assert.Equal(t, "1", subOn.USDTWithdrawFeeUSD)
	assert.Equal(t, []string{"usdt"}, subOn.WithdrawMethods)
	assert.Equal(t, []string{"TRC20", "XLAYER"}, subOn.WithdrawUSDTNetworks)

	// 4. Subsite disabled -> returns disabled summary.
	require.NoError(t, db.Model(&model.AdtySiteReferralRate{}).Where("site_id = ?", site.Id).Update("enabled", false).Error)
	subOff := service.AdtyPublicReferralInfoForSite(site.Id)
	assert.False(t, subOff.Enabled)
	assert.Empty(t, subOff.DefaultRatePercent)
}

// TestAdtyStaticDocsNoRedirectLoopWithFullRouter guards against Gin's radix-tree
// RedirectTrailingSlash bug triggered by the root-level /:mode/mj relay group:
// without explicit static /docs routes, GET /docs/ gets 301-redirected to /docs
// before middlewares/NoRoute run, colliding with AdtyStaticDocs's /docs -> /docs/
// redirect and causing ERR_TOO_MANY_REDIRECTS in browsers.
func TestAdtyStaticDocsNoRedirectLoopWithFullRouter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)

	docsDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "zh-cn"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte("<html><title>ADTY Docs Home</title></html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "zh-cn", "index.html"), []byte("<html><title>ADTY 中文文档</title></html>"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "app.js"), []byte("console.log('docs')"), 0o644))
	t.Setenv("ADTY_DOCS_DIR", docsDir)

	engine := gin.New()
	engine.Use(middleware.SecurityHeaders())
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	SetWebRouter(engine, WebAssets{
		BuildFS:   embed.FS{},
		IndexPage: []byte("<html><body>SPA_INDEX</body></html>"),
	}, func(c *gin.Context) {})

	// 1. /docs/ must return 200 directly (never Gin TSR 301 -> /docs) and execute global middlewares.
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "ADTY Docs Home")
	assert.NotEmpty(t, rec.Header().Get("X-Oneapi-Request-Id"))
	assert.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))

	// 2. /docs redirects once to /docs/, and following that Location reaches 200 with zero loop.
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs?from=nav", nil))
	assert.Equal(t, http.StatusMovedPermanently, rec.Code)
	loc := rec.Header().Get("Location")
	assert.Equal(t, "/docs/?from=nav", loc)

	recFollow := httptest.NewRecorder()
	engine.ServeHTTP(recFollow, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com"+loc, nil))
	assert.Equal(t, http.StatusOK, recFollow.Code)
	assert.Contains(t, recFollow.Body.String(), "ADTY Docs Home")

	// 3. HEAD /docs/ returns 200 empty body; POST /docs/ returns 405 (not 301).
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Body.String())

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "https://www.adtyai.com/docs/", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	// 4. Nested locale pages and hashed assets still work.
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/zh-cn/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "ADTY 中文文档")

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/assets/app.js", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "public, max-age=2592000, immutable", rec.Header().Get("Cache-Control"))

	// 5. Turning ADTY_DOCS_DIR=off still falls through cleanly to the built-in React SPA on both /docs and /docs/.
	t.Setenv("ADTY_DOCS_DIR", "off")
	for _, p := range []string{"/docs", "/docs/"} {
		rec = httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com"+p, nil))
		assert.Equal(t, http.StatusOK, rec.Code, "path=%s", p)
		assert.Contains(t, rec.Body.String(), "SPA_INDEX", "path=%s", p)
	}
}
