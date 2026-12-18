package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R22_03_MidjourneyModePrefixAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)

	rejectedPaths := []string{
		"/../mj/submit/imagine",
		"/%2e%2e/mj/submit/imagine",
		"/%2e%2e/mj/task/12345/image-seed",
		"/evil/mj/submit/imagine",
		"/turbo/mj/submit/imagine",
		"/fast/mj/submit/imagine",
		"/relax/mj/insight-face/swap",
		"/evil/mj/image/12345",
	}
	for _, path := range rejectedPaths {
		t.Run("reject "+path, func(t *testing.T) {
			method := http.MethodPost
			if path == "/%2e%2e/mj/task/12345/image-seed" || path == "/evil/mj/image/12345" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, path, nil)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusNotFound, w.Code, "path=%s body=%s", path, w.Body.String())
		})
	}

	allowedPaths := []string{
		"/mj-fast/mj/submit/imagine",
		"/mj-relax/mj/submit/imagine",
		"/mj-turbo/mj/submit/imagine",
	}
	for _, path := range allowedPaths {
		t.Run("allow "+path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			// TokenAuth rejects unauthenticated requests with 401 (NOT 404).
			assert.Equal(t, http.StatusUnauthorized, w.Code, "path=%s body=%s", path, w.Body.String())
		})
	}
}
