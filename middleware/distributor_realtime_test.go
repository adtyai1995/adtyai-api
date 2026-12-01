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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
