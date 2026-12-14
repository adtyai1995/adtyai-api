package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDistributeSkipsChannelWithoutEnabledKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Model{}))
	previousDB, previousCache, previousRedis := model.DB, common.MemoryCacheEnabled, common.RedisEnabled
	previousErrorLog := constant.ErrorLogEnabled
	model.DB, common.MemoryCacheEnabled, common.RedisEnabled = db, true, false
	constant.ErrorLogEnabled = false
	service.ResetChannelCooldowns()
	t.Cleanup(func() {
		service.ResetChannelCooldowns()
		_ = db.Where("1 = 1").Delete(&model.Channel{}).Error
		_ = model.InitChannelCache()
		model.DB, common.MemoryCacheEnabled, common.RedisEnabled = previousDB, previousCache, previousRedis
		constant.ErrorLogEnabled = previousErrorLog
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	zero, lowCost, highCost := 0, 0.1, 0.2
	for _, channel := range []*model.Channel{
		{Id: 10, Type: constant.ChannelTypeOpenAI, Name: "keys-disabled", Key: "disabled-key", AutoBan: &zero,
			Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5",
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &lowCost,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}}},
		{Id: 20, Type: constant.ChannelTypeOpenAI, Name: "backup", Key: "backup-key", AutoBan: &zero,
			Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5",
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &highCost},
	} {
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, channel.AddAbilities(db))
	}
	require.NoError(t, model.InitChannelCache())

	for _, tc := range []struct {
		name   string
		pinned bool
		status int
	}{
		{name: "ordinary request switches to backup", status: http.StatusOK},
		{name: "pinned request must stop", pinned: true, status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				if tc.pinned {
					service.GetChannelConstraints(c).AddPin(dto.ChannelPin{ChannelId: 10, Source: dto.PinSourceOriginTask})
				}
			}, Distribute(), func(c *gin.Context) {
				assert.Equal(t, 20, c.GetInt("channel_id"))
				assert.Equal(t, "backup-key", common.GetContextKeyString(c, constant.ContextKeyChannelKey))
				assert.True(t, service.IsChannelFailoverSwitched(c))
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
		})
	}
}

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
