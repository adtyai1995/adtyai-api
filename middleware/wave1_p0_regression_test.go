package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCriticalRateLimitForIsolatesScopesAndReturnsJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldEnable := common.CriticalRateLimitEnable
	oldNum := common.CriticalRateLimitNum
	oldDuration := common.CriticalRateLimitDuration
	oldRedis := common.RedisEnabled
	t.Cleanup(func() {
		common.CriticalRateLimitEnable = oldEnable
		common.CriticalRateLimitNum = oldNum
		common.CriticalRateLimitDuration = oldDuration
		common.RedisEnabled = oldRedis
	})

	common.RedisEnabled = false
	common.CriticalRateLimitEnable = true
	common.CriticalRateLimitNum = 1
	common.CriticalRateLimitDuration = 60

	r := gin.New()
	r.POST("/login", CriticalRateLimitFor("wave1-test-login"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.POST("/refresh", CriticalRateLimitFor("wave1-test-refresh"), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	// First request to login passes.
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/login", nil)
	req1.RemoteAddr = "198.51.100.42:12345"
	r.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusOK, w1.Code)

	// Second request to login is rate-limited with JSON body and Retry-After header.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/login", nil)
	req2.RemoteAddr = "198.51.100.42:12345"
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusTooManyRequests, w2.Code)
	assert.NotEmpty(t, w2.Header().Get("Retry-After"))
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &payload))
	assert.Equal(t, false, payload["success"])
	assert.NotEmpty(t, payload["message"])

	// Independent scope /refresh for the SAME IP is unaffected by /login exhaustion.
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/refresh", nil)
	req3.RemoteAddr = "198.51.100.42:12345"
	r.ServeHTTP(w3, req3)
	require.Equal(t, http.StatusOK, w3.Code)
}
