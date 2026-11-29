package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelRequestRateLimitMemoryAndRedis(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origEnabled, origDuration, origCount, origSuccess := setting.GetModelRequestRateLimitConfig()
	origRedisEnabled := common.RedisEnabled
	origRDB := common.RDB
	t.Cleanup(func() {
		setting.SetModelRequestRateLimitEnabled(origEnabled)
		setting.SetModelRequestRateLimitDurationMinutes(origDuration)
		setting.SetModelRequestRateLimitCount(origCount)
		setting.SetModelRequestRateLimitSuccessCount(origSuccess)
		common.RedisEnabled = origRedisEnabled
		common.RDB = origRDB
	})

	setting.SetModelRequestRateLimitEnabled(true)
	setting.SetModelRequestRateLimitDurationMinutes(1)
	setting.SetModelRequestRateLimitCount(3)
	setting.SetModelRequestRateLimitSuccessCount(1)

	newRouter := func(userID int) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("id", userID)
			c.Next()
		})
		r.Use(ModelRequestRateLimit())
		r.GET("/fail", func(c *gin.Context) {
			c.Status(http.StatusInternalServerError)
		})
		r.GET("/ok", func(c *gin.Context) {
			c.Status(http.StatusOK)
		})
		return r
	}

	t.Run("memory", func(t *testing.T) {
		common.RedisEnabled = false
		r := newRouter(91001)

		// Failed request consumes total budget (1/3) but releases success reservation (0/1).
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/fail", nil))
		require.Equal(t, http.StatusInternalServerError, w1.Code)

		// Succeeding request consumes total (2/3) and fills success window (1/1).
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/ok", nil))
		require.Equal(t, http.StatusOK, w2.Code)

		// Next request is rejected by success limit (1/1).
		w3 := httptest.NewRecorder()
		r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/ok", nil))
		require.Equal(t, http.StatusTooManyRequests, w3.Code)
	})

	t.Run("redis", func(t *testing.T) {
		mr := miniredis.RunT(t)
		rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		t.Cleanup(func() { _ = rdb.Close() })

		common.RedisEnabled = true
		common.RDB = rdb
		r := newRouter(91002)

		// Failed request consumes token bucket (1/3) and releases Redis inflight reservation.
		w1 := httptest.NewRecorder()
		r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/fail", nil))
		require.Equal(t, http.StatusInternalServerError, w1.Code)

		// Successful request consumes token bucket (2/3) and promotes into Redis success window (1/1).
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/ok", nil))
		require.Equal(t, http.StatusOK, w2.Code)

		// Next request is rejected by Redis sliding-window success limit.
		w3 := httptest.NewRecorder()
		r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/ok", nil))
		require.Equal(t, http.StatusTooManyRequests, w3.Code)
	})
}

func TestEmailVerificationRateLimitAndShutdown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origRedis := common.RedisEnabled
	t.Cleanup(func() { common.RedisEnabled = origRedis })
	common.RedisEnabled = false

	r := gin.New()
	r.GET("/verify", EmailVerificationRateLimit(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	for i := 0; i < EmailVerificationMaxRequests; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/verify", nil)
		req.RemoteAddr = "198.51.100.99:5555"
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
	}

	wBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest(http.MethodGet, "/verify", nil)
	reqBlocked.RemoteAddr = "198.51.100.99:5555"
	r.ServeHTTP(wBlocked, reqBlocked)
	require.Equal(t, http.StatusTooManyRequests, wBlocked.Code)
	assert.NotEmpty(t, wBlocked.Header().Get("Retry-After"))

	// ShutdownRateLimiters must cleanly stop all in-memory limiters and be idempotent.
	ShutdownRateLimiters()
	ShutdownRateLimiters()
}
