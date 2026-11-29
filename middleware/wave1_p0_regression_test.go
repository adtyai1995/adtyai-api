package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

func TestP219NeutralErrorTypesAndP35AccessTokenAuditPostNext(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// P2-19: Middleware error payloads must use neutral "api_error" / "internal_error" types.
	recOpenAI := httptest.NewRecorder()
	cOpenAI, _ := gin.CreateTestContext(recOpenAI)
	cOpenAI.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	abortWithOpenAiMessage(cOpenAI, http.StatusBadRequest, "bad request")
	assert.Equal(t, http.StatusBadRequest, recOpenAI.Code)
	assert.Contains(t, recOpenAI.Body.String(), `"type":"api_error"`)
	assert.NotContains(t, recOpenAI.Body.String(), "adtyai_error")

	recMJ := httptest.NewRecorder()
	cMJ, _ := gin.CreateTestContext(recMJ)
	cMJ.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	abortWithMidjourneyMessage(cMJ, http.StatusBadRequest, 400, "invalid prompt")
	assert.Equal(t, http.StatusBadRequest, recMJ.Code)
	assert.Contains(t, recMJ.Body.String(), `"type":"api_error"`)
	assert.NotContains(t, recMJ.Body.String(), "adtyai_error")

	// P3-5: AccessTokenAudit runs post-c.Next() and audits from Gin context fields without reparsing PAT.
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.AuditIntent{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		_ = sqlDB.Close()
	})

	r := gin.New()
	r.Use(AccessTokenAudit())
	r.GET("/api/test-pat-audit", func(c *gin.Context) {
		c.Set("id", 42)
		c.Set("username", "pat-tester")
		c.Set("role", common.RoleCommonUser)
		c.Set("use_access_token", true)
		c.Set("access_token_id", 99)
		c.Set("access_token_ref", "ref-hash-99")
		c.Set("access_token_scopes", []string{"profile:read"})
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/test-pat-audit", nil)
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var logs []model.AuditLog
	require.NoError(t, db.Where("category = ? AND user_id = ?", model.AuditCategoryAccessToken, 42).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "ref-hash-99", logs[0].TokenRef)
	assert.Equal(t, http.StatusOK, logs[0].Status)
	assert.True(t, logs[0].Success)
}
