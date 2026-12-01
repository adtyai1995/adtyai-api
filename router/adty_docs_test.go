package router

import (
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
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

	// 1. Validation: accepts empty and https URLs; rejects http, platform domains, unsafe schemes, whitespace, and >500 chars.
	validCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{" https://docs.sub.example/guide?a=1 ", "https://docs.sub.example/guide?a=1"},
	}
	for _, tc := range validCases {
		got, err := service.NormalizeAdtySiteBrand(service.AdtySiteBrandInput{DocsURL: tc.in})
		require.NoError(t, err, "input=%q", tc.in)
		assert.Equal(t, tc.want, got.DocsURL)
	}

	invalidCases := []string{
		"http://help.sub.example",
		"https://s1.adtyai-fz.top/docs",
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
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId:  site.Id,
		Rate:    decimal.RequireFromString("0.15"),
		Enabled: true,
	}))

	subOn := service.AdtyPublicReferralInfoForSite(site.Id)
	assert.True(t, subOn.Enabled)
	assert.Equal(t, "15", subOn.DefaultRatePercent)
	assert.Equal(t, 5, subOn.ObservationDays)
	assert.Equal(t, "10", subOn.MinWithdrawUSD)
	assert.Equal(t, "1", subOn.USDTWithdrawFeeUSD)
	assert.Equal(t, []string{"usdt"}, subOn.WithdrawMethods)
	assert.Equal(t, []string{"TRC20", "XLAYER"}, subOn.WithdrawUSDTNetworks)

	// 4. Subsite disabled -> returns disabled summary.
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId:  site.Id,
		Rate:    decimal.RequireFromString("0.15"),
		Enabled: false,
	}))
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
	assert.NotEmpty(t, rec.Header().Get(common.RequestIdKey))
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

func TestAdtyDocsSubsiteWhiteLabelIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupAdtyDocsBrandDB(t)
	prevServerAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://www.adtyai.com"
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddr
	})

	docsDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "guides"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "zh-cn", "guides"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "assets", "chunks"), 0o755))

	siteDataJSON := `{"title":"ADTY AI","description":"ADTY AI Docs","themeConfig":{"nav":[{"text":"Guides","link":"/guides/overview"},{"text":"Subsite Partnership","link":"/guides/partner"},{"text":"Console","link":"https://www.adtyai.com"}],"sidebar":[{"text":"Platform Guides","items":[{"text":"Overview","link":"/guides/overview"},{"text":"Subsite Partnership","link":"/guides/partner"}]}]},"locales":{"zh-cn":{"title":"ADTY AI","themeConfig":{"nav":[{"text":"分站合作","link":"/zh-cn/guides/partner"},{"text":"进入控制台","link":"https://www.adtyai.com"}],"sidebar":[{"text":"平台使用指南","items":[{"text":"快速上手","link":"/zh-cn/guides/overview"},{"text":"分站合作介绍","link":"/zh-cn/guides/partner"}]}]}}}}`
	siteDataLit, err := json.Marshal(siteDataJSON)
	require.NoError(t, err)
	hashMapJSON := `{"guides_overview.md":"AAA111","guides_partner.md":"BBB222","zh-cn_guides_partner.md":"CCC333"}`
	hashMapLit, err := json.Marshal(hashMapJSON)
	require.NoError(t, err)

	indexHTML := `<!DOCTYPE html><html lang="en-US"><head><title>ADTY AI</title><link rel="modulepreload" href="/docs/assets/guides_partner.md.BBB222.js"></head><body>` +
		`<!--[--><a class="VPLink link VPNavBarMenuLink" href="/docs/guides/partner"><span>Subsite Partnership</span></a><!--]-->` +
		`<div class="VPSidebarItem level-1 is-link"><div class="item"><div class="indicator"></div><a class="VPLink link link" href="/docs/guides/partner"><p class="text">Subsite Partnership</p></a><!----></div><!----></div>` +
		`<p>Welcome to ADTY AI at https://www.adtyai.com and https://api.adtyai.com</p>` +
		`<script>window.__VP_HASH_MAP__=JSON.parse(` + string(hashMapLit) + `);window.__VP_SITE_DATA__=JSON.parse(` + string(siteDataLit) + `);</script>` +
		`</body></html>`
	notFoundHTML := `<!DOCTYPE html><html lang="en-US"><head><title>404 | ADTY AI</title></head><body><a href="/docs/guides/partner">Subsite Partnership</a><p>ADTY AI https://www.adtyai.com</p></body></html>`
	partnerHTML := `<!DOCTYPE html><html lang="en-US"><head><title>Subsite Partnership | ADTY AI</title></head><body><p>5% 佣金 老站长 分站合作</p></body></html>`
	overviewChunkJS := `const title = "Welcome to ADTY AI"; const html = "<p>Use https://api.adtyai.com and https://www.adtyai.com on ADTY AI</p>"; export { title, html };`
	partnerChunkJS := `export const text = "Subsite Partnership 5% 供货额佣金 老站长 adtyai.com";`

	searchIndexPayload := `{` +
		`"documentCount":3,"nextId":3,` +
		`"documentIds":{"0":"/docs/guides/overview#start","1":"/docs/guides/partner#subsite-partnership","2":"/docs/zh-cn/guides/partner#commission"},` +
		`"fieldIds":{"title":0,"text":1,"titles":2},` +
		`"fieldLength":{"0":[2,10,1],"1":[2,20,1],"2":[3,15,1]},` +
		`"averageFieldLength":[2.33,15,1],` +
		`"storedFields":{"0":{"title":"ADTY AI Quick Start https://api.adtyai.com","titles":["ADTY AI"]},"1":{"title":"Subsite Partnership","titles":["ADTY AI"]},"2":{"title":"分站合作 5% 佣金","titles":["老站长"]}},` +
		`"dirtCount":0,` +
		`"index":[["adtyai",{"0":{"0":1},"1":{"0":2,"1":1}}],["adty",{"0":{"0":1}}],["partner",{"0":{"1":1},"1":{"1":3}}],["老站长",{"2":{"2":1}}],["佣金",{"0":{"2":1}}],["quickstart",{"0":{"0":1}}]],` +
		`"serializationVersion":2}`
	searchIndexJS := `const e='` + strings.ReplaceAll(searchIndexPayload, `'`, `\'`) + `';export{e as default};`

	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte(indexHTML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "404.html"), []byte(notFoundHTML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "hashmap.json"), []byte(hashMapJSON), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "guides", "partner.html"), []byte(partnerHTML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "zh-cn", "guides", "partner.html"), []byte(partnerHTML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "guides_overview.md.AAA111.js"), []byte(overviewChunkJS), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "guides_partner.md.BBB222.js"), []byte(partnerChunkJS), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "guides_partner.md.BBB222.lean.js"), []byte(partnerChunkJS), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "zh-cn_guides_partner.md.CCC333.js"), []byte(partnerChunkJS), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "chunks", "@localSearchIndexroot.HASH1.js"), []byte(searchIndexJS), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "assets", "@localSearchIndexzh-cn.HASH2.js"), []byte(searchIndexJS), 0o644))

	t.Setenv("ADTY_DOCS_DIR", docsDir)

	brandA, err := common.Marshal(service.AdtySiteBrandInput{Name: `Nova "Alpha's" AI`})
	require.NoError(t, err)
	siteA := model.AdtySite{
		OwnerUserId: 1001,
		Subdomain:   "nova",
		RootDomain:  "partner-sites.example",
		Status:      model.AdtySiteStatusActive,
		Brand:       string(brandA),
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId:       siteA.Id,
		Hostname:     "api.nova.example",
		ManagedBy:    "custom",
		Role:         model.AdtySiteDomainRoleBaseURL,
		Status:       model.AdtySiteDomainActive,
		DesiredState: "serve",
	}).Error)

	brandB, err := common.Marshal(service.AdtySiteBrandInput{Name: "Orion Cloud"})
	require.NoError(t, err)
	siteB := model.AdtySite{
		OwnerUserId: 1002,
		Subdomain:   "orion",
		RootDomain:  "partner-sites.example",
		Status:      model.AdtySiteStatusActive,
		Brand:       string(brandB),
	}
	require.NoError(t, db.Create(&siteB).Error)
	service.InvalidateAdtySiteCache()

	buildRouter := func(site *model.AdtySite) *gin.Engine {
		r := gin.New()
		r.NoRoute(func(c *gin.Context) {
			if site != nil {
				c.Set(service.AdtySiteContextKey, site)
			}
			c.Next()
		}, AdtyStaticDocs())
		return r
	}

	routerA := buildRouter(&siteA)
	routerB := buildRouter(&siteB)
	routerMain := buildRouter(nil)

	// 1. Subsite HTML: brand & domains rewritten, partner nav/sidebar/hashMap stripped, Vary: Host + private cache.
	rec := httptest.NewRecorder()
	routerA.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.nova.example/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Host", rec.Header().Get("Vary"))
	assert.Contains(t, rec.Header().Get("Cache-Control"), "private")
	bodyA := rec.Body.String()
	assert.Contains(t, bodyA, "adty-is-subsite")
	assert.Contains(t, bodyA, "window.__ADTY_DOCS_SITE__=")
	assert.Contains(t, bodyA, "https://docs.nova.example")
	assert.Contains(t, bodyA, "https://api.nova.example")
	assert.NotContains(t, strings.ToLower(bodyA), "adtyai.com")
	assert.NotContains(t, bodyA, "ADTY AI")
	assert.NotContains(t, bodyA, "/guides/partner")
	assert.NotContains(t, bodyA, "guides_partner")
	assert.NotContains(t, bodyA, "Subsite Partnership")
	assert.NotContains(t, bodyA, "分站合作")

	// 2. Subsite blocks partner HTML pages and partner JS chunks (both EN and ZH-CN, full and lean).
	for _, blocked := range []string{
		"/docs/guides/partner",
		"/docs/guides/partner.html",
		"/docs/guides/partner/details",
		"/docs/zh-cn/guides/partner",
		"/docs/zh-cn/guides/partner.html",
		"/docs/assets/guides_partner.md.BBB222.js",
		"/docs/assets/guides_partner.md.BBB222.lean.js",
		"/docs/assets/zh-cn_guides_partner.md.CCC333.js",
	} {
		rec = httptest.NewRecorder()
		routerA.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.nova.example"+blocked, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, "path=%s", blocked)
		assert.Equal(t, "Host", rec.Header().Get("Vary"), "path=%s", blocked)
		assert.NotContains(t, strings.ToLower(rec.Body.String()), "adtyai.com", "path=%s", blocked)
		assert.NotContains(t, rec.Body.String(), "ADTY AI", "path=%s", blocked)
		assert.NotContains(t, rec.Body.String(), "5%", "path=%s", blocked)
		assert.NotContains(t, rec.Body.String(), "老站长", "path=%s", blocked)
		assert.NotContains(t, rec.Body.String(), "Subsite Partnership", "path=%s", blocked)
	}

	// 3. Subsite search index strips partner documents/terms and rewrites brand/domains without leaking main site.
	for _, idxPath := range []string{
		"/docs/assets/chunks/@localSearchIndexroot.HASH1.js",
		"/docs/assets/@localSearchIndexzh-cn.HASH2.js",
	} {
		rec = httptest.NewRecorder()
		routerA.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.nova.example"+idxPath, nil))
		assert.Equal(t, http.StatusOK, rec.Code, "path=%s", idxPath)
		assert.Equal(t, "Host", rec.Header().Get("Vary"), "path=%s", idxPath)
		assert.Contains(t, rec.Header().Get("Cache-Control"), "private", "path=%s", idxPath)
		idxBody := rec.Body.String()
		assert.NotContains(t, strings.ToLower(idxBody), "adtyai", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "ADTY AI", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "/guides/partner", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "Subsite Partnership", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "分站合作", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "老站长", "path=%s", idxPath)
		assert.NotContains(t, idxBody, "佣金", "path=%s", idxPath)
		assert.Contains(t, idxBody, "https://api.nova.example", "path=%s", idxPath)
		assert.Contains(t, idxBody, "quickstart", "path=%s", idxPath)

		// Verify emitted JS wraps valid MiniSearch JSON with documentCount == 1.
		require.True(t, strings.HasPrefix(idxBody, "const e="), "path=%s", idxPath)
		require.True(t, strings.HasSuffix(idxBody, ";export{e as default};"), "path=%s", idxPath)
		lit := idxBody[len("const e=") : len(idxBody)-len(";export{e as default};")]
		var inner string
		require.NoError(t, json.Unmarshal([]byte(lit), &inner), "path=%s", idxPath)
		var parsed miniSearchSerialized
		require.NoError(t, json.Unmarshal([]byte(inner), &parsed), "path=%s", idxPath)
		assert.Equal(t, 1, parsed.DocumentCount)
		assert.Contains(t, parsed.DocumentIDs, "0")
		assert.NotContains(t, parsed.DocumentIDs, "1")
		assert.NotContains(t, parsed.DocumentIDs, "2")
	}

	// 4. Subsite markdown page JS chunks rewrite brand & domains safely (even with quotes in site name).
	rec = httptest.NewRecorder()
	routerA.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.nova.example/docs/assets/guides_overview.md.AAA111.js", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Host", rec.Header().Get("Vary"))
	assert.Contains(t, rec.Header().Get("Cache-Control"), "private")
	chunkBodyA := rec.Body.String()
	assert.NotContains(t, strings.ToLower(chunkBodyA), "adtyai.com")
	assert.NotContains(t, chunkBodyA, "ADTY AI")
	assert.Contains(t, chunkBodyA, `Nova \"Alpha's\" AI`)
	assert.Contains(t, chunkBodyA, "https://api.nova.example")
	assert.Contains(t, chunkBodyA, "https://docs.nova.example")

	// 5. Subsite hashmap.json strips partner chunk mappings.
	rec = httptest.NewRecorder()
	routerA.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.nova.example/docs/hashmap.json", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "guides_overview.md")
	assert.NotContains(t, rec.Body.String(), "guides_partner")

	// 6. Cross-site cache isolation: site B gets its own brand & placeholder API domain, not site A's or main's.
	rec = httptest.NewRecorder()
	routerB.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://orion.partner-sites.example/docs/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	bodyB := rec.Body.String()
	assert.Contains(t, bodyB, "Orion Cloud")
	assert.Contains(t, bodyB, "https://orion.partner-sites.example")
	assert.NotContains(t, bodyB, "Nova")
	assert.NotContains(t, strings.ToLower(bodyB), "adtyai.com")

	// 7. Main site retains partner pages, partner chunks, and full search index with Vary: Host.
	rec = httptest.NewRecorder()
	routerMain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/guides/partner", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Host", rec.Header().Get("Vary"))
	assert.Contains(t, rec.Body.String(), "5% 佣金")

	rec = httptest.NewRecorder()
	routerMain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/assets/guides_partner.md.BBB222.js", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Host", rec.Header().Get("Vary"))
	assert.Contains(t, rec.Body.String(), "Subsite Partnership")

	rec = httptest.NewRecorder()
	routerMain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://www.adtyai.com/docs/assets/chunks/@localSearchIndexroot.HASH1.js", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "Host", rec.Header().Get("Vary"))
	assert.Contains(t, rec.Body.String(), "/guides/partner")
}

func TestAdtyDocsRequestOriginHardening(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, common.ConfigureTrustedProxies(r, nil))
	t.Cleanup(func() {
		_ = common.ConfigureTrustedProxies(gin.New(), nil)
	})

	newCtx := func(host, remoteAddr string, isTLS bool, xfp string) *gin.Context {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/docs/", nil)
		req.Host = host
		req.RemoteAddr = remoteAddr
		if isTLS {
			req.TLS = &tls.ConnectionState{}
		}
		if xfp != "" {
			req.Header.Set("X-Forwarded-Proto", xfp)
		}
		c.Request = req
		return c
	}

	// Forged X-Forwarded-Proto on public hosts must never downgrade or poison scheme.
	assert.Equal(t, "https://docs.nova.example", adtyDocsRequestOrigin(newCtx("docs.nova.example", "203.0.113.5:4321", false, "http")))
	assert.Equal(t, "https://docs.nova.example", adtyDocsRequestOrigin(newCtx("docs.nova.example", "203.0.113.5:4321", false, "javascript")))
	assert.Equal(t, "https://docs.nova.example", adtyDocsRequestOrigin(newCtx("docs.nova.example", "203.0.113.5:4321", false, "http, https")))

	// Loopback hosts retain http over plain HTTP and ignore untrusted X-Forwarded-Proto.
	assert.Equal(t, "http://localhost", adtyDocsRequestOrigin(newCtx("localhost:3000", "203.0.113.5:4321", false, "https")))
	assert.Equal(t, "http://127.0.0.1", adtyDocsRequestOrigin(newCtx("127.0.0.1:3000", "203.0.113.5:4321", false, "https")))
	assert.Equal(t, "http://[::1]", adtyDocsRequestOrigin(newCtx("[::1]:3000", "203.0.113.5:4321", false, "https")))
	assert.Equal(t, "https://localhost", adtyDocsRequestOrigin(newCtx("localhost:3000", "203.0.113.5:4321", true, "")))

	// With TRUSTED_PROXIES configured, loopback respects trusted proxy X-Forwarded-Proto,
	// while public hosts still stay pinned to https even on spoofed/bad values.
	require.NoError(t, common.ConfigureTrustedProxies(r, []string{"127.0.0.1"}))
	assert.Equal(t, "https://localhost", adtyDocsRequestOrigin(newCtx("localhost:3000", "127.0.0.1:54321", false, "https")))
	assert.Equal(t, "http://localhost", adtyDocsRequestOrigin(newCtx("localhost:3000", "127.0.0.1:54321", false, "http")))
	assert.Equal(t, "http://localhost", adtyDocsRequestOrigin(newCtx("localhost:3000", "127.0.0.1:54321", false, "javascript")))
	assert.Equal(t, "https://docs.nova.example", adtyDocsRequestOrigin(newCtx("docs.nova.example", "127.0.0.1:54321", false, "http")))
}

type zeroChunkReader struct{}

func (zeroChunkReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestAdtyDocsCacheLRUSingleflightAndNoErrorCaching(t *testing.T) {
	// 1. Failed computations must never be cached; subsequent retry succeeds and is cached.
	cache := newAdtyDocsTransformCache(4, 0)
	var calls atomic.Int32
	_, err := cache.getOrCompute("doc-err", func() ([]byte, error) {
		calls.Add(1)
		return nil, errors.New("disk read failed")
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), calls.Load())

	entry, err := cache.getOrCompute("doc-err", func() ([]byte, error) {
		calls.Add(1)
		return []byte("ok-body"), nil
	})
	require.NoError(t, err)
	assert.Equal(t, []byte("ok-body"), entry.body)
	assert.Equal(t, int32(2), calls.Load())

	entry2, err := cache.getOrCompute("doc-err", func() ([]byte, error) {
		calls.Add(1)
		return []byte("should-not-run"), nil
	})
	require.NoError(t, err)
	assert.Equal(t, entry.etag, entry2.etag)
	assert.Equal(t, int32(2), calls.Load())

	// 2. Bounded LRU evicts only the least recently used item instead of clearing all entries.
	lru := newAdtyDocsTransformCache(3, 0)
	for _, k := range []string{"k1", "k2", "k3"} {
		_, err := lru.getOrCompute(k, func() ([]byte, error) { return []byte(k), nil })
		require.NoError(t, err)
	}
	// Touch k1 so k2 becomes the LRU victim.
	_, ok := lru.get("k1")
	require.True(t, ok)

	_, err = lru.getOrCompute("k4", func() ([]byte, error) { return []byte("k4"), nil })
	require.NoError(t, err)
	_, hasK1 := lru.get("k1")
	_, hasK2 := lru.get("k2")
	_, hasK3 := lru.get("k3")
	_, hasK4 := lru.get("k4")
	assert.True(t, hasK1, "recently touched k1 must stay cached")
	assert.False(t, hasK2, "least recently used k2 must be evicted")
	assert.True(t, hasK3, "k3 must stay cached (no full clear avalanche)")
	assert.True(t, hasK4, "newly inserted k4 must be cached")

	// 3. Singleflight coalesces concurrent identical misses into one computation.
	sfCache := newAdtyDocsTransformCache(16, 0)
	var sfCalls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	const workers = 16
	var wg sync.WaitGroup
	results := make([]adtyDocsCachedEntry, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = sfCache.getOrCompute("shared-key", func() ([]byte, error) {
				if sfCalls.Add(1) == 1 {
					close(started)
				}
				<-release
				return []byte("coalesced-payload"), nil
			})
		}(i)
	}
	<-started
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()

	assert.Equal(t, int32(1), sfCalls.Load(), "concurrent misses for the same key must coalesce")
	for i := 0; i < workers; i++ {
		require.NoError(t, errs[i])
		assert.Equal(t, []byte("coalesced-payload"), results[i].body)
		assert.Equal(t, results[0].etag, results[i].etag)
	}

	// 4. Bounded read rejects files exceeding adtyDocsMaxReadBytes.
	_, err = readAdtyDocsFileBounded(io.LimitReader(zeroChunkReader{}, adtyDocsMaxReadBytes+1))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds")

	// 5. Malformed search index returns HTTP 500 with no-store and is NOT cached as 200.
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)
	docsDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(docsDir, "assets", "chunks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte("<html><title>ADTY AI</title></html>"), 0o644))
	brokenIdxPath := filepath.Join(docsDir, "assets", "chunks", "@localSearchIndexroot.BROKEN.js")
	require.NoError(t, os.WriteFile(brokenIdxPath, []byte("not-a-valid-minisearch-wrapper"), 0o644))
	t.Setenv("ADTY_DOCS_DIR", docsDir)

	subsite := &model.AdtySite{Id: 501, Subdomain: "errsite", RootDomain: "partner-sites.example", Status: model.AdtySiteStatusActive}
	r := gin.New()
	r.NoRoute(func(c *gin.Context) {
		c.Set(service.AdtySiteContextKey, subsite)
		c.Next()
	}, AdtyStaticDocs())

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.errsite.example/docs/assets/chunks/@localSearchIndexroot.BROKEN.js", nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Empty(t, rec.Header().Get("ETag"))
}

func TestAdtyDocsStripSSRPartnerLinksHardening(t *testing.T) {
	// Non-anchor /guides/partner mentions (plain text, comments) plus Unicode İ/K
	// whose ToLower changes UTF-8 byte length must not prematurely stop stripping
	// or corrupt byte offsets of subsequent partner links.
	raw := `<p>İstanbul K note mentioning /guides/partner in text</p>` +
		`<!-- /guides/partner comment -->` +
		`<a href="/docs/guides/overview">Overview</a>` +
		`<!--[--><a class="VPLink link VPNavBarMenuLink" href="/docs/guides/partner"><span>Subsite Partnership</span></a><!--]-->` +
		`<div class="VPSidebarItem level-1 is-link"><div class="item"><div class="indicator"></div><a class="VPLink link link" href="/docs/zh-cn/guides/partner"><p class="text">分站合作</p></a><!----></div><!----></div>` +
		`<A HREF="/docs/guides/partner/apply">Apply</A>` +
		`<a href="/docs/guides/support">Support</a>`

	got := stripSSRPartnerLinks(raw)
	assert.Contains(t, got, "İstanbul K note mentioning /guides/partner in text")
	assert.Contains(t, got, `<a href="/docs/guides/overview">Overview</a>`)
	assert.Contains(t, got, `<a href="/docs/guides/support">Support</a>`)
	assert.NotContains(t, got, "Subsite Partnership")
	assert.NotContains(t, got, "分站合作")
	assert.NotContains(t, got, "Apply")
	assert.NotContains(t, got, `href="/docs/guides/partner`)
	assert.NotContains(t, got, `href="/docs/zh-cn/guides/partner`)
	assert.NotContains(t, got, `HREF="/docs/guides/partner/apply`)
}

func TestAdtyDocsHTMLScriptIsolationAndNoDoubleReplace(t *testing.T) {
	siteDataJSON := `{"title":"ADTY AI","description":"Use ADTY AI at https://api.adtyai.com","themeConfig":{"nav":[{"text":"Console","link":"https://www.adtyai.com"}]}}`
	siteDataLit, err := json.Marshal(siteDataJSON)
	require.NoError(t, err)

	rawHTML := `<!DOCTYPE html><html lang="en-US"><head><title>ADTY AI</title></head><body>` +
		`<h2 id="https-api-adtyai-com-and-www-adtyai-com-adtyai-com-adty-ai">ADTY AI</h2>` +
		`<p>Welcome to ADTY AI</p>` +
		`<script>window.__VP_SITE_DATA__=JSON.parse(` + string(siteDataLit) + `);</script>` +
		`<script>const label = "ADTY AI";</script>` +
		`</body></html>`

	// Case 1: Name containing "ADTY AI" must not be double-replaced into "ADTY AI Cloud Cloud".
	profileNestedBrand := adtyDocsRenderProfile{
		IsSubsite:  false,
		IsMainSite: true,
		Name:       "ADTY AI Cloud",
		SiteURL:    "https://cloud.example.invalid",
		SiteHost:   "cloud.example.invalid",
		APIBase:    "https://api.cloud.example.invalid",
		APIHost:    "api.cloud.example.invalid",
	}
	out1 := string(transformAdtyDocsHTML([]byte(rawHTML), profileNestedBrand))
	assert.Contains(t, out1, "<title>ADTY AI Cloud</title>")
	assert.NotContains(t, out1, "ADTY AI Cloud Cloud")
	assert.Contains(t, out1, `const label = "ADTY AI Cloud";`)

	// Parse __VP_SITE_DATA__ back and confirm exact single replacement.
	marker := `window.__VP_SITE_DATA__=JSON.parse(`
	idx := strings.Index(out1, marker)
	require.GreaterOrEqual(t, idx, 0)
	litEnd, ok := scanJSONDoubleQuotedLiteral(out1, idx+len(marker))
	require.True(t, ok)
	var inner1 string
	require.NoError(t, json.Unmarshal([]byte(out1[idx+len(marker):litEnd]), &inner1))
	var parsed1 map[string]any
	require.NoError(t, json.Unmarshal([]byte(inner1), &parsed1))
	assert.Equal(t, "ADTY AI Cloud", parsed1["title"])
	assert.Equal(t, "Use ADTY AI Cloud at https://api.cloud.example.invalid", parsed1["description"])

	// Case 2: Name with &, ", <, > must be HTML-escaped in HTML body but remain raw uncorrupted JSON in <script>,
	// and hyphenated slug forms (api-adtyai-com / www-adtyai-com / adtyai-com / adty-ai) must all be replaced.
	profileSpecial := adtyDocsRenderProfile{
		IsSubsite:  true,
		IsMainSite: false,
		Name:       `Alpha & Beta "AI" </script>`,
		SiteURL:    "https://docs.alpha.example",
		SiteHost:   "docs.alpha.example",
		APIBase:    "https://api.alpha.example",
		APIHost:    "api.alpha.example",
	}
	out2 := string(transformAdtyDocsHTML([]byte(rawHTML), profileSpecial))
	assert.Contains(t, out2, `<p>Welcome to Alpha &amp; Beta &#34;AI&#34; &lt;/script&gt;</p>`)
	assert.NotContains(t, strings.ToLower(out2), "adtyai-com")
	assert.NotContains(t, strings.ToLower(out2), "adty-ai")
	assert.NotContains(t, strings.ToLower(out2), "adtyai")
	assert.Contains(t, out2, `id="https-api-alpha-example-and-docs-alpha-example-docs-alpha-example-alpha-beta-ai-script"`)
	// Inline JS script must neutralize </script> inside the string literal so HTML <script> isn't closed early.
	assert.Contains(t, out2, `const label = "Alpha & Beta \"AI\" <\/script>";`)

	idx2 := strings.Index(out2, marker)
	require.GreaterOrEqual(t, idx2, 0)
	litEnd2, ok2 := scanJSONDoubleQuotedLiteral(out2, idx2+len(marker))
	require.True(t, ok2)
	var inner2 string
	require.NoError(t, json.Unmarshal([]byte(out2[idx2+len(marker):litEnd2]), &inner2))
	var parsed2 map[string]any
	require.NoError(t, json.Unmarshal([]byte(inner2), &parsed2))
	assert.Equal(t, `Alpha & Beta "AI" </script>`, parsed2["title"])
	assert.NotContains(t, parsed2["title"], "&amp;")
	assert.NotContains(t, parsed2["title"], "&#34;")
}

func TestAdtyDocsWeakETag304(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)
	docsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(docsDir, "index.html"), []byte("<html><head><title>ADTY AI</title></head><body>Hello ADTY AI</body></html>"), 0o644))
	t.Setenv("ADTY_DOCS_DIR", docsDir)

	subsite := &model.AdtySite{Id: 502, Subdomain: "etag", RootDomain: "partner-sites.example", Status: model.AdtySiteStatusActive}
	r := gin.New()
	r.NoRoute(func(c *gin.Context) {
		c.Set(service.AdtySiteContextKey, subsite)
		c.Next()
	}, AdtyStaticDocs())

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.etag.example/docs/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	etag := rec.Header().Get("ETag")
	require.NotEmpty(t, etag)

	// Weak ETag W/"..." (as emitted by Cloudflare/Nginx gzip) must match and return 304.
	recWeak := httptest.NewRecorder()
	reqWeak := httptest.NewRequest(http.MethodGet, "https://docs.etag.example/docs/", nil)
	reqWeak.Header.Set("If-None-Match", "W/"+etag)
	r.ServeHTTP(recWeak, reqWeak)
	assert.Equal(t, http.StatusNotModified, recWeak.Code)
	assert.Empty(t, recWeak.Body.String())

	// Comma-separated If-None-Match list containing weak ETag must match and return 304.
	recList := httptest.NewRecorder()
	reqList := httptest.NewRequest(http.MethodGet, "https://docs.etag.example/docs/", nil)
	reqList.Header.Set("If-None-Match", `"other-etag", W/`+etag)
	r.ServeHTTP(recList, reqList)
	assert.Equal(t, http.StatusNotModified, recList.Code)

	// Non-matching weak ETag returns 200 with full body.
	recMiss := httptest.NewRecorder()
	reqMiss := httptest.NewRequest(http.MethodGet, "https://docs.etag.example/docs/", nil)
	reqMiss.Header.Set("If-None-Match", `W/"deadbeef"`)
	r.ServeHTTP(recMiss, reqMiss)
	assert.Equal(t, http.StatusOK, recMiss.Code)
	assert.NotEmpty(t, recMiss.Body.String())
}

func TestAdtyDocsPageJSTemplateAndLexerHardening(t *testing.T) {
	profile := adtyDocsRenderProfile{
		IsSubsite:  true,
		IsMainSite: false,
		Name:       "Cobalt Gateway",
		SiteURL:    "https://docs.cobalt.example",
		SiteHost:   "docs.cobalt.example",
		APIBase:    "https://api.cobalt.example",
		APIHost:    "api.cobalt.example",
	}

	rawJS := `// don't trip on apostrophe in comment
/* block comment with "quotes" and ` + "`backtick`" + ` */
const quoteRe = /"/g;
const ratio = a / b;
const tpl = ` + "`" + `Before https://api.adtyai.com/${fmt({ site: "https://www.adtyai.com", inner: ` + "`" + `Nested ADTY AI ${x}` + "`" + ` })} after api-adtyai-com and ADTY AI` + "`" + `;
const after = "Welcome to ADTY AI at https://www.adtyai.com (#api-adtyai-com)";
export { quoteRe, ratio, tpl, after };
`
	got := string(transformAdtyDocsPageJS([]byte(rawJS), profile))
	assert.Contains(t, got, `const quoteRe = /"/g;`)
	assert.Contains(t, got, `const ratio = a / b;`)
	assert.Contains(t, got, `Before https://api.cobalt.example/${fmt({ site: "https://docs.cobalt.example", inner: `+"`"+`Nested Cobalt Gateway ${x}`+"`"+` })} after api-cobalt-example and Cobalt Gateway`)
	assert.Contains(t, got, `const after = "Welcome to Cobalt Gateway at https://docs.cobalt.example (#api-cobalt-example)";`)
	assert.NotContains(t, strings.ToLower(got), "adtyai")
	assert.NotContains(t, got, "ADTY AI")
}

func TestAdtyDocsBuiltDistZeroWhiteLabelLeak(t *testing.T) {
	distDir := filepath.Clean(filepath.Join("..", "docs-site", "dist"))
	if _, err := os.Stat(filepath.Join(distDir, "index.html")); err != nil {
		if os.Getenv("ADTY_REQUIRE_DOCS_DIST") == "1" {
			t.Fatalf("docs-site/dist/index.html missing while ADTY_REQUIRE_DOCS_DIST=1: %v", err)
		}
		t.Skip("docs-site/dist not built in this test environment")
	}

	gin.SetMode(gin.TestMode)
	db := setupAdtyDocsBrandDB(t)
	prevServerAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://www.adtyai.com"
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddr
	})
	t.Setenv("ADTY_DOCS_DIR", distDir)

	rawBrand, err := common.Marshal(service.AdtySiteBrandInput{Name: "Cobalt Gateway"})
	require.NoError(t, err)
	subsite := model.AdtySite{
		OwnerUserId: 2001,
		Subdomain:   "cobalt",
		RootDomain:  "partner-sites.example",
		Status:      model.AdtySiteStatusActive,
		Brand:       string(rawBrand),
	}
	require.NoError(t, db.Create(&subsite).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId:       subsite.Id,
		Hostname:     "api.cobalt.example",
		ManagedBy:    "custom",
		Role:         model.AdtySiteDomainRoleBaseURL,
		Status:       model.AdtySiteDomainActive,
		DesiredState: "serve",
	}).Error)
	service.InvalidateAdtySiteCache()

	r := gin.New()
	r.NoRoute(func(c *gin.Context) {
		c.Set(service.AdtySiteContextKey, &subsite)
		c.Next()
	}, AdtyStaticDocs())

	assertNoWhiteLabelLeak := func(t *testing.T, label, body string) {
		t.Helper()
		lower := strings.ToLower(body)
		assert.NotContains(t, lower, "adtyai", "leak of adtyai in %s", label)
		assert.NotContains(t, lower, "adtyai-com", "leak of adtyai-com in %s", label)
		assert.NotContains(t, lower, "adty-ai", "leak of adty-ai in %s", label)
		assert.NotContains(t, body, "ADTY AI", "leak of ADTY AI in %s", label)
		assert.NotContains(t, lower, "/guides/partner", "leak of /guides/partner in %s", label)
		assert.NotContains(t, lower, "guides_partner", "leak of guides_partner in %s", label)
		assert.NotContains(t, body, "Subsite Partnership", "leak of Subsite Partnership in %s", label)
		assert.NotContains(t, body, "分站合作", "leak of 分站合作 in %s", label)
		assert.NotContains(t, body, "老站长", "leak of 老站长 in %s", label)
	}

	// 1. Every built search index chunk must parse cleanly as MiniSearch v2 and contain zero main-site/partner leaks.
	chunksDir := filepath.Join(distDir, "assets", "chunks")
	chunkEntries, err := os.ReadDir(chunksDir)
	require.NoError(t, err)
	searchIndexChecked := 0
	for _, entry := range chunkEntries {
		name := entry.Name()
		if !strings.Contains(strings.ToLower(name), "@localsearchindex") {
			continue
		}
		searchIndexChecked++
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.cobalt.example/docs/assets/chunks/"+name, nil))
		require.Equal(t, http.StatusOK, rec.Code, "chunk=%s", name)
		assert.Equal(t, "Host", rec.Header().Get("Vary"), "chunk=%s", name)
		body := rec.Body.String()
		assertNoWhiteLabelLeak(t, "search-chunk:"+name, body)
		assert.NotContains(t, body, "5% 供货额", "chunk=%s", name)

		require.True(t, strings.HasPrefix(body, "const e="), "chunk=%s", name)
		require.True(t, strings.HasSuffix(body, ";export{e as default};"), "chunk=%s", name)
		lit := body[len("const e=") : len(body)-len(";export{e as default};")]
		var inner string
		require.NoError(t, json.Unmarshal([]byte(lit), &inner), "chunk=%s", name)
		var parsed miniSearchSerialized
		require.NoError(t, json.Unmarshal([]byte(inner), &parsed), "chunk=%s", name)
		assert.Greater(t, parsed.DocumentCount, 100, "chunk=%s", name)
		for _, docRoute := range parsed.DocumentIDs {
			assert.NotContains(t, strings.ToLower(docRoute), "/guides/partner", "chunk=%s", name)
		}
	}
	assert.GreaterOrEqual(t, searchIndexChecked, 2)

	// 2. Every partner asset chunk in dist/assets must return 404, and every non-partner markdown JS chunk must have 0 leaks.
	assetEntries, err := os.ReadDir(filepath.Join(distDir, "assets"))
	require.NoError(t, err)
	partnerChunksBlocked := 0
	pageChunksChecked := 0
	for _, entry := range assetEntries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(strings.ToLower(name), "guides_partner") {
			partnerChunksBlocked++
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.cobalt.example/docs/assets/"+name, nil))
			assert.Equal(t, http.StatusNotFound, rec.Code, "asset=%s", name)
			assert.Equal(t, "Host", rec.Header().Get("Vary"), "asset=%s", name)
		} else if strings.Contains(strings.ToLower(name), ".md.") && strings.HasSuffix(name, ".js") {
			pageChunksChecked++
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.cobalt.example/docs/assets/"+name, nil))
			require.Equal(t, http.StatusOK, rec.Code, "asset=%s", name)
			assertNoWhiteLabelLeak(t, "page-chunk:"+name, rec.Body.String())
		}
	}
	assert.GreaterOrEqual(t, partnerChunksBlocked, 2)
	assert.GreaterOrEqual(t, pageChunksChecked, 90)

	// 3. Every built HTML page in docs-site/dist must either be blocked (partner -> 404) or render with 0 leaks.
	htmlPagesChecked := 0
	partnerHTMLBlocked := 0
	err = filepath.WalkDir(distDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".html") {
			return nil
		}
		rel, relErr := filepath.Rel(distDir, path)
		if relErr != nil {
			return relErr
		}
		relPosix := filepath.ToSlash(rel)
		var reqPath string
		switch {
		case relPosix == "404.html":
			reqPath = "/docs/does-not-exist"
		case relPosix == "index.html":
			reqPath = "/docs/"
		case strings.HasSuffix(relPosix, "/index.html"):
			reqPath = "/docs/" + strings.TrimSuffix(relPosix, "index.html")
		default:
			reqPath = "/docs/" + strings.TrimSuffix(relPosix, ".html")
		}

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.cobalt.example"+reqPath, nil))
		assert.Equal(t, "Host", rec.Header().Get("Vary"), "page=%s", reqPath)
		if isMainSiteOnlyDocPath(relPosix) {
			partnerHTMLBlocked++
			assert.Equal(t, http.StatusNotFound, rec.Code, "partner page=%s", reqPath)
		} else if relPosix == "404.html" {
			htmlPagesChecked++
			assert.Equal(t, http.StatusNotFound, rec.Code, "page=%s", reqPath)
		} else {
			htmlPagesChecked++
			assert.Equal(t, http.StatusOK, rec.Code, "page=%s", reqPath)
		}
		assertNoWhiteLabelLeak(t, "html:"+reqPath, rec.Body.String())
		return nil
	})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, partnerHTMLBlocked, 2)
	assert.GreaterOrEqual(t, htmlPagesChecked, 90)

	// 4. hashmap.json must strip partner chunks and contain 0 leaks.
	if _, statErr := os.Stat(filepath.Join(distDir, "hashmap.json")); statErr == nil {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://docs.cobalt.example/docs/hashmap.json", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		assertNoWhiteLabelLeak(t, "hashmap.json", rec.Body.String())
	}
}
