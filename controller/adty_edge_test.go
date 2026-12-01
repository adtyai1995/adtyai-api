package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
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

func TestAdtyEdgeManifestEndpointAuthETagAndSiteContextBypass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtyEdgeCert{},
	))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	rsPtr, ok := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	require.True(t, ok && rsPtr != nil)
	common.OptionMapRWMutex.Lock()
	oldRS := *rsPtr
	nextRS := adty_setting.DefaultResellerSetting()
	nextRS.Enabled = true
	nextRS.EdgeMainlandEnabled = true
	*rsPtr = nextRS
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*rsPtr = oldRS
		common.OptionMapRWMutex.Unlock()
	})

	engine := gin.New()
	engine.Use(middleware.AdtySiteContext())
	engine.GET("/api/adty/internal/edge/manifest", GetAdtyEdgeManifest)

	// 1. Missing ADTY_EDGE_TOKEN -> 403 even on fallback origin host.
	t.Setenv("ADTY_EDGE_TOKEN", "")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	req.Host = "origin.adtyaicf.top"
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// 2. Wrong token -> 403.
	t.Setenv("ADTY_EDGE_TOKEN", "secret-edge-token-123456")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	req.Host = "origin.adtyaicf.top"
	req.Header.Set("X-Adty-Edge-Token", "wrong-token")
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// 3. Unlisted public IP -> 403 even with valid token when allowlist is empty (no fail-open).
	recUnlisted := httptest.NewRecorder()
	reqUnlisted := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqUnlisted.Host = "origin.adtyaicf.top"
	reqUnlisted.RemoteAddr = "198.51.100.7:41233"
	reqUnlisted.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recUnlisted, reqUnlisted)
	assert.Equal(t, http.StatusForbidden, recUnlisted.Code)

	// 4. Direct loopback without forwarding headers -> 200 with ETag, Cache-Control, and recorded pull state.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	req.Host = "origin.adtyaicf.top"
	req.RemoteAddr = "127.0.0.1:41234"
	req.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	etag := rec.Header().Get("ETag")
	require.NotEmpty(t, etag)

	var manifest service.AdtyEdgeManifest
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &manifest))
	assert.True(t, manifest.EdgeMainlandEnabled)
	assert.Equal(t, "cn.adtyaicf.top", manifest.DomainMainlandTarget)
	assert.Empty(t, manifest.EdgeNodeIPs)
	assert.Equal(t, `"`+manifest.Version+`"`, etag)

	pull, err := service.GetAdtyEdgeManifestPullState()
	require.NoError(t, err)
	require.NotNil(t, pull)
	assert.Equal(t, manifest.Version, pull.Version)
	assert.Greater(t, pull.PulledAt, int64(0))

	// 5. Configured edge node allowlist enforces source IP, updates manifest ETag when edge_node_ips changes,
	// tracks 304 pulls per node, rejects RFC1918 private IPs not in allowlist, and rejects proxied loopback requests.
	common.OptionMapRWMutex.Lock()
	rsPtr.EdgeNodeIPs = []string{"47.242.10.21"}
	common.OptionMapRWMutex.Unlock()

	// Previous ETag (with empty edge_node_ips) now returns 200 with updated edge_node_ips and a new ETag.
	recUpdated := httptest.NewRecorder()
	reqUpdated := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqUpdated.Host = "origin.adtyaicf.top"
	reqUpdated.RemoteAddr = "47.242.10.21:41234"
	reqUpdated.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	reqUpdated.Header.Set("If-None-Match", etag)
	engine.ServeHTTP(recUpdated, reqUpdated)
	require.Equal(t, http.StatusOK, recUpdated.Code)
	updatedETag := recUpdated.Header().Get("ETag")
	require.NotEmpty(t, updatedETag)
	assert.NotEqual(t, etag, updatedETag)
	var updatedManifest service.AdtyEdgeManifest
	require.NoError(t, common.Unmarshal(recUpdated.Body.Bytes(), &updatedManifest))
	assert.Equal(t, []string{"47.242.10.21"}, updatedManifest.EdgeNodeIPs)
	assert.Equal(t, "cn.adtyaicf.top", updatedManifest.DomainMainlandTarget)

	// Re-polling with the updated ETag returns 304 Not Modified with empty body.
	rec304 := httptest.NewRecorder()
	req304 := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	req304.Host = "origin.adtyaicf.top"
	req304.RemoteAddr = "47.242.10.21:41234"
	req304.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	req304.Header.Set("If-None-Match", updatedETag)
	engine.ServeHTTP(rec304, req304)
	assert.Equal(t, http.StatusNotModified, rec304.Code)
	assert.Empty(t, rec304.Body.Bytes())

	pullAfter, err := service.GetAdtyEdgeManifestPullState()
	require.NoError(t, err)
	require.NotNil(t, pullAfter)
	assert.Equal(t, "47.242.10.21", pullAfter.ClientIP)
	assert.Contains(t, pullAfter.Nodes, "47.242.10.21")
	assert.GreaterOrEqual(t, len(pullAfter.Nodes), 2)

	recAllowed := httptest.NewRecorder()
	reqAllowed := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqAllowed.Host = "origin.adtyaicf.top"
	reqAllowed.RemoteAddr = "47.242.10.21:41235"
	reqAllowed.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recAllowed, reqAllowed)
	assert.Equal(t, http.StatusOK, recAllowed.Code)

	recDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqDenied.Host = "origin.adtyaicf.top"
	reqDenied.RemoteAddr = "198.51.100.9:41236"
	reqDenied.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recDenied, reqDenied)
	assert.Equal(t, http.StatusForbidden, recDenied.Code)

	recProxiedLoopback := httptest.NewRecorder()
	reqProxiedLoopback := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqProxiedLoopback.Host = "origin.adtyaicf.top"
	reqProxiedLoopback.RemoteAddr = "127.0.0.1:41237"
	reqProxiedLoopback.Header.Set("X-Forwarded-For", "198.51.100.9")
	reqProxiedLoopback.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recProxiedLoopback, reqProxiedLoopback)
	assert.Equal(t, http.StatusForbidden, recProxiedLoopback.Code)

	recForwardedHeader := httptest.NewRecorder()
	reqForwardedHeader := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqForwardedHeader.Host = "origin.adtyaicf.top"
	reqForwardedHeader.RemoteAddr = "127.0.0.1:41237"
	reqForwardedHeader.Header.Set("Forwarded", "for=198.51.100.9")
	reqForwardedHeader.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recForwardedHeader, reqForwardedHeader)
	assert.Equal(t, http.StatusForbidden, recForwardedHeader.Code)

	recDirectPrivate := httptest.NewRecorder()
	reqDirectPrivate := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqDirectPrivate.Host = "origin.adtyaicf.top"
	reqDirectPrivate.RemoteAddr = "172.30.0.1:41238"
	reqDirectPrivate.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recDirectPrivate, reqDirectPrivate)
	assert.Equal(t, http.StatusForbidden, recDirectPrivate.Code)

	t.Setenv("ADTY_EDGE_ALLOW_IPS", "203.0.113.0/24")
	recCIDR := httptest.NewRecorder()
	reqCIDR := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqCIDR.Host = "origin.adtyaicf.top"
	reqCIDR.RemoteAddr = "203.0.113.42:41239"
	reqCIDR.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recCIDR, reqCIDR)
	assert.Equal(t, http.StatusOK, recCIDR.Code)

	// When ADTY_EDGE_ALLOW_IPS is explicitly configured, even loopback must be explicitly listed.
	recLoopbackLocked := httptest.NewRecorder()
	reqLoopbackLocked := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
	reqLoopbackLocked.Host = "origin.adtyaicf.top"
	reqLoopbackLocked.RemoteAddr = "127.0.0.1:41240"
	reqLoopbackLocked.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
	engine.ServeHTTP(recLoopbackLocked, reqLoopbackLocked)
	assert.Equal(t, http.StatusForbidden, recLoopbackLocked.Code)

	// Defense in depth (P0-1): requests carrying a non-empty CF-Ray header must always
	// be rejected with 403 even when the source IP matches an allowlisted edge node or CIDR.
	for _, tc := range []struct {
		name       string
		remoteAddr string
		cfRay      string
	}{
		{name: "configured edge node with CF-Ray", remoteAddr: "47.242.10.21:41241", cfRay: "8a1b2c3d4e5f6789-HKG"},
		{name: "allowlisted CIDR with CF-Ray", remoteAddr: "203.0.113.42:41242", cfRay: "9f8e7d6c5b4a3210-SJC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recCF := httptest.NewRecorder()
			reqCF := httptest.NewRequest(http.MethodGet, "/api/adty/internal/edge/manifest", nil)
			reqCF.Host = "origin.adtyaicf.top"
			reqCF.RemoteAddr = tc.remoteAddr
			reqCF.Header.Set("X-Adty-Edge-Token", "secret-edge-token-123456")
			reqCF.Header.Set("CF-Ray", tc.cfRay)
			engine.ServeHTTP(recCF, reqCF)
			assert.Equal(t, http.StatusForbidden, recCF.Code)
		})
	}
}
