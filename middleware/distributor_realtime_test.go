package middleware

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetModelRequestRealtimeQueryBypassesJSONBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("GET realtime extracts model from query without JSON body", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01", nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		c.Request = req

		modelReq, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err)
		require.NotNil(t, modelReq)
		assert.True(t, shouldSelectChannel)
		assert.Equal(t, "gpt-4o-realtime-preview-2024-10-01", modelReq.Model)
	})

	t.Run("GET realtime without model query still bypasses JSON body parsing", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)

		modelReq, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err)
		require.NotNil(t, modelReq)
		assert.True(t, shouldSelectChannel)
		assert.Empty(t, modelReq.Model)
	})
}

func TestGetModelRequestJSONValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("valid JSON extracts model and preserves reusable body", func(t *testing.T) {
		body := `{"model":"gpt-4o-mini","group":"vip","messages":[{"role":"user","content":"hi"}]}`
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req

		modelReq, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err)
		require.NotNil(t, modelReq)
		assert.True(t, shouldSelectChannel)
		assert.Equal(t, "gpt-4o-mini", modelReq.Model)

		reread, readErr := io.ReadAll(c.Request.Body)
		require.NoError(t, readErr)
		assert.Equal(t, body, string(reread))
	})

	invalidCases := []struct {
		name        string
		contentType string
		body        string
	}{
		{
			name:        "malformed JSON",
			contentType: "application/json",
			body:        `{"model": "gpt-4o"`,
		},
		{
			name:        "duplicate billing sensitive model key",
			contentType: "application/json",
			body:        `{"model":"gpt-4o-mini","model":"gpt-4o"}`,
		},
		{
			name:        "non-canonical folded billing sensitive key",
			contentType: "application/json",
			body:        `{"MODEL":"gpt-4o"}`,
		},
		{
			name:        "non-string model field",
			contentType: "application/json",
			body:        `{"model":12345}`,
		},
		{
			name:        "form-urlencoded rejected for JSON endpoint",
			contentType: gin.MIMEPOSTForm,
			body:        `model=gpt-4o`,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			c.Request = req

			modelReq, _, err := getModelRequest(c)
			require.Error(t, err)
			assert.Nil(t, modelReq)
		})
	}
}

func TestTaskArtifactAccessLimiterRateMapCapAndEviction(t *testing.T) {
	limiter := newTaskArtifactAccessLimiter(system_setting.TaskArtifactAccessLimits{
		GlobalConcurrency:    16,
		IPConcurrency:        4,
		ObjectConcurrency:    4,
		InvalidRatePerMinute: 2,
	})

	baseTime := time.Unix(1700000000, 0)
	overflow := 25
	total := maxTaskArtifactRateEntries + overflow
	for i := 0; i < total; i++ {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		// Advance by 1ms per IP so all entries stay inside the 1-minute window
		// while preserving strict windowStart ordering for deterministic eviction.
		allowed := limiter.invalidAttempt(baseTime.Add(time.Duration(i)*time.Millisecond), ip)
		require.True(t, allowed, "first invalid attempt for %s should be allowed", ip)
	}

	limiter.mutex.Lock()
	mapLen := len(limiter.rates)
	_, oldestPresent := limiter.rates["10.0.0.0"]
	newestIP := fmt.Sprintf("10.%d.%d.%d", ((total-1)>>16)&0xff, ((total-1)>>8)&0xff, (total-1)&0xff)
	_, newestPresent := limiter.rates[newestIP]
	limiter.mutex.Unlock()

	assert.LessOrEqual(t, mapLen, maxTaskArtifactRateEntries)
	assert.Equal(t, maxTaskArtifactRateEntries, mapLen)
	assert.False(t, oldestPresent, "oldest IP entry should be evicted once capacity is exceeded")
	assert.True(t, newestPresent, "most recent IP entry should remain tracked")

	// Per-IP rate limit still enforced for tracked entry.
	recentTime := baseTime.Add(time.Duration(total) * time.Millisecond)
	assert.True(t, limiter.invalidAttempt(recentTime, newestIP), "second attempt within limit should pass")
	assert.False(t, limiter.invalidAttempt(recentTime, newestIP), "third attempt exceeding limit should be blocked")

	// Advancing past the 1-minute window from the newest entry purges all expired entries cleanly.
	afterWindow := recentTime.Add(taskArtifactAccessRateWindow + 5*time.Second)
	assert.True(t, limiter.invalidAttempt(afterWindow, "192.0.2.1"))
	limiter.mutex.Lock()
	afterPurgeLen := len(limiter.rates)
	limiter.mutex.Unlock()
	assert.Equal(t, 1, afterPurgeLen)
}

func TestAdtyKeyTPMLogTokensSingleflight(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	prevLogDB := model.LOG_DB
	prevLogConsume := common.GetLogConsumeEnabled()
	prevReadyDB := adtyKeyTPMLogsReadyDB.Load()
	model.LOG_DB = db
	common.OptionMapRWMutex.Lock()
	common.LogConsumeEnabled = true
	common.OptionMapRWMutex.Unlock()
	adtyKeyTPMLogsReadyDB.Store(nil)
	t.Cleanup(func() {
		model.LOG_DB = prevLogDB
		common.OptionMapRWMutex.Lock()
		common.LogConsumeEnabled = prevLogConsume
		common.OptionMapRWMutex.Unlock()
		adtyKeyTPMLogsReadyDB.Store(prevReadyDB)
		assert.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.Exec(`
		CREATE TABLE logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			token_id INTEGER NOT NULL,
			prompt_tokens INTEGER NOT NULL,
			completion_tokens INTEGER NOT NULL,
			created_at INTEGER NOT NULL
		)
	`).Error)

	now := time.Unix(1700000120, 0) // aligned minute boundary
	require.NoError(t, db.Exec(
		`INSERT INTO logs (token_id, prompt_tokens, completion_tokens, created_at) VALUES (77, 120, 80, ?), (77, 100, 50, ?), (77, 999, 999, ?)`,
		now.Unix()+5, now.Unix()+30, now.Unix()-60,
	).Error)

	// Mark logs table ready so the query counter measures only the SUM query.
	adtyKeyTPMLogsReadyDB.Store(db)

	var queryCount atomic.Int32
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:count_tpm_sum", func(tx *gorm.DB) {
		if tx.Statement != nil && tx.Statement.Table == "logs" {
			queryCount.Add(1)
			time.Sleep(40 * time.Millisecond)
		}
	}))

	const concurrency = 16
	results := make([]int64, concurrency)
	errs := make([]error, concurrency)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = adtyKeyTPMLogTokens(77, now.Add(10*time.Second))
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < concurrency; i++ {
		require.NoError(t, errs[i])
		assert.Equal(t, int64(350), results[i])
	}
	assert.Equal(t, int32(1), queryCount.Load(), "concurrent TPM log backfills for the same token/minute should coalesce via singleflight")
}

func TestAdtyKeyLimitRespectsContextTimeoutAndCancellation(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	prevRedisEnabled, prevRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled = true
	common.RDB = client
	t.Cleanup(func() {
		common.RedisEnabled = prevRedisEnabled
		common.RDB = prevRDB
	})

	now := time.Unix(1700000300, 0)

	// Cancelled parent context must fail fast instead of hanging on Redis.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	allowed, err := adtyKeyRateAllowWithContext(canceledCtx, 901, 5, now)
	assert.False(t, allowed)
	assert.ErrorIs(t, err, context.Canceled)

	allowed, err = adtyKeyTPMAllowWithContext(canceledCtx, 901, 1000, now)
	assert.False(t, allowed)
	assert.ErrorIs(t, err, context.Canceled)

	// Normal context enforces RPM limit accurately.
	for i := 1; i <= 2; i++ {
		ok, rateErr := adtyKeyRateAllowWithContext(context.Background(), 902, 2, now)
		require.NoError(t, rateErr)
		assert.True(t, ok, "request %d should be allowed", i)
	}
	ok, rateErr := adtyKeyRateAllowWithContext(context.Background(), 902, 2, now)
	require.NoError(t, rateErr)
	assert.False(t, ok, "3rd request should exceed per-minute limit of 2")

	// Normal context enforces TPM limit using Redis bucket.
	require.NoError(t, RecordAdtyKeyTPM(902, 600, now))
	ok, tpmErr := adtyKeyTPMAllowWithContext(context.Background(), 902, 1000, now)
	require.NoError(t, tpmErr)
	assert.True(t, ok)

	require.NoError(t, RecordAdtyKeyTPM(902, 400, now))
	ok, tpmErr = adtyKeyTPMAllowWithContext(context.Background(), 902, 1000, now)
	require.NoError(t, tpmErr)
	assert.False(t, ok, "used=1000 should reach tpmLimit=1000")
}

func TestI18nRefreshLanguageUsesUserSetting(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	var beforeAuthLang, afterAuthLang string
	engine := gin.New()
	engine.Use(I18n())
	engine.GET("/lang-check", func(c *gin.Context) {
		beforeAuthLang = c.GetString(string(constant.ContextKeyLanguage))
		user := &model.UserBase{
			Id:       42,
			Username: "lang-user",
			Role:     common.RoleCommonUser,
			Status:   common.UserStatusEnabled,
			Group:    "default",
			Setting:  `{"language":"zh-CN"}`,
		}
		user.WriteContext(c)
		refreshRequestLanguage(c)
		afterAuthLang = c.GetString(string(constant.ContextKeyLanguage))
		if setting, ok := common.GetContextKeyType[dto.UserSetting](c, constant.ContextKeyUserSetting); ok {
			assert.Equal(t, "zh-CN", setting.Language)
		}
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/lang-check", nil)
	req.Header.Set("Accept-Language", "en-US")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, i18n.OfficialLanguage("en-US"), beforeAuthLang)
	assert.Equal(t, i18n.OfficialLanguage("zh-CN"), afterAuthLang)
}
