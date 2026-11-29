package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testServeFS struct {
	http.FileSystem
}

func (t *testServeFS) Exists(_ string, p string) bool {
	if p == "/" {
		return false
	}
	f, err := t.Open(p)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func newTestFrontendFS() common.ServeFileSystem {
	memFS := fstest.MapFS{
		"assets/app.js": {Data: []byte("console.log('hello adtyai frontend');")},
		"logo.png":      {Data: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}},
		"index.html":    {Data: []byte("<!doctype html><html><body>SPA</body></html>")},
	}
	return &testServeFS{FileSystem: http.FS(memFS)}
}

func TestServeFrontendFilesStaticGzipAndSPAFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fs := newTestFrontendFS()

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "max-age=604800")
		c.Next()
	})
	r.Use(ServeFrontendFiles(fs))
	r.NoRoute(func(c *gin.Context) {
		c.Header("Cache-Control", "no-cache")
		c.String(http.StatusOK, "SPA_FALLBACK:%s", c.Request.URL.Path)
	})

	// 1. Existing JS asset with gzip encoding is served precompressed with headers preserved.
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	req1.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)
	assert.Equal(t, "gzip", w1.Header().Get("Content-Encoding"))
	assert.Equal(t, "Accept-Encoding", w1.Header().Get("Vary"))
	assert.Equal(t, "max-age=604800", w1.Header().Get("Cache-Control"))
	gz, err := gzip.NewReader(bytes.NewReader(w1.Body.Bytes()))
	require.NoError(t, err)
	raw, err := io.ReadAll(gz)
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	assert.Equal(t, "console.log('hello adtyai frontend');", string(raw))

	// 2. HEAD on precompressed asset returns headers and empty body.
	wHead := httptest.NewRecorder()
	reqHead := httptest.NewRequest(http.MethodHead, "/assets/app.js", nil)
	reqHead.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(wHead, reqHead)
	require.Equal(t, http.StatusOK, wHead.Code)
	assert.Equal(t, "gzip", wHead.Header().Get("Content-Encoding"))
	assert.Empty(t, wHead.Body.Bytes())

	// 3. Client without gzip and excluded .png extension use http.FileServer directly.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Empty(t, w2.Header().Get("Content-Encoding"))
	assert.Equal(t, "console.log('hello adtyai frontend');", w2.Body.String())

	wPng := httptest.NewRecorder()
	reqPng := httptest.NewRequest(http.MethodGet, "/logo.png", nil)
	reqPng.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(wPng, reqPng)
	require.Equal(t, http.StatusOK, wPng.Code)
	assert.Empty(t, wPng.Header().Get("Content-Encoding"))

	// 4. Non-existent route and root "/" fall through to SPA fallback handler.
	for _, p := range []string{"/", "/console/billing"} {
		wFallback := httptest.NewRecorder()
		reqFallback := httptest.NewRequest(http.MethodGet, p, nil)
		r.ServeHTTP(wFallback, reqFallback)
		require.Equal(t, http.StatusOK, wFallback.Code)
		assert.Equal(t, "no-cache", wFallback.Header().Get("Cache-Control"))
		assert.Equal(t, "SPA_FALLBACK:"+p, wFallback.Body.String())
	}
}

func TestGlobalWebRateLimitSkipsStaticAssets(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldRedis := common.RedisEnabled
	oldWebEnable := common.GlobalWebRateLimitEnable
	oldWebNum := common.GlobalWebRateLimitNum
	oldWebDur := common.GlobalWebRateLimitDuration
	oldStaticEnable := common.GlobalStaticRateLimitEnable
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		common.GlobalWebRateLimitEnable = oldWebEnable
		common.GlobalWebRateLimitNum = oldWebNum
		common.GlobalWebRateLimitDuration = oldWebDur
		common.GlobalStaticRateLimitEnable = oldStaticEnable
	})

	common.RedisEnabled = false
	common.GlobalWebRateLimitEnable = true
	common.GlobalWebRateLimitNum = 1
	common.GlobalWebRateLimitDuration = 60
	common.GlobalStaticRateLimitEnable = false

	fs := newTestFrontendFS()
	r := gin.New()
	r.Use(GlobalWebRateLimit(fs))
	r.Use(ServeFrontendFiles(fs))
	r.NoRoute(func(c *gin.Context) {
		c.String(http.StatusOK, "spa")
	})

	// Static assets bypass web rate limit (never 429 across repeated hits).
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
		req.RemoteAddr = "198.51.100.77:9000"
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	}

	// SPA route consumes web rate limit: 1st passes, 2nd returns 429.
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req1.RemoteAddr = "198.51.100.77:9000"
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
	req2.RemoteAddr = "198.51.100.77:9000"
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
}

func TestMidjourneyImageRateLimitUsesScopedConcurrency(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldRedis := common.RedisEnabled
	oldNum := MidjourneyImageRateLimitNum
	oldIPConc := MidjourneyImageIPConcurrency
	oldGlobalConc := MidjourneyImageGlobalConcurrency
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		MidjourneyImageRateLimitNum = oldNum
		MidjourneyImageIPConcurrency = oldIPConc
		MidjourneyImageGlobalConcurrency = oldGlobalConc
	})

	common.RedisEnabled = false
	MidjourneyImageRateLimitNum = 100
	MidjourneyImageIPConcurrency = 1
	MidjourneyImageGlobalConcurrency = 4

	entered := make(chan struct{})
	release := make(chan struct{})

	r := gin.New()
	r.GET("/mj/image/:id", MidjourneyImageRateLimit(), func(c *gin.Context) {
		if c.Param("id") == "hold" {
			close(entered)
			<-release
		}
		c.Status(http.StatusOK)
	})

	var wg sync.WaitGroup
	wg.Add(1)
	wHold := httptest.NewRecorder()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodGet, "/mj/image/hold", nil)
		req.RemoteAddr = "198.51.100.88:4444"
		r.ServeHTTP(wHold, req)
	}()

	<-entered

	// Concurrent 2nd request from same IP hits per-IP concurrency limit (1).
	wBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest(http.MethodGet, "/mj/image/second", nil)
	reqBlocked.RemoteAddr = "198.51.100.88:4445"
	r.ServeHTTP(wBlocked, reqBlocked)
	require.Equal(t, http.StatusTooManyRequests, wBlocked.Code)

	close(release)
	wg.Wait()
	require.Equal(t, http.StatusOK, wHold.Code)

	// After release, subsequent request passes.
	wAfter := httptest.NewRecorder()
	reqAfter := httptest.NewRequest(http.MethodGet, "/mj/image/after", nil)
	reqAfter.RemoteAddr = "198.51.100.88:4446"
	r.ServeHTTP(wAfter, reqAfter)
	require.Equal(t, http.StatusOK, wAfter.Code)
}
