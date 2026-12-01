package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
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
