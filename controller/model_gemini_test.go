package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGeminiCatalogDetailRespectsGroupAndToken(t *testing.T) {
	db := setupVoucherControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Ability{}, &model.Channel{}))
	for _, a := range []model.Ability{
		{Group: "default", Model: "gemini-a", Enabled: true, ChannelId: 1},
		{Group: "default", Model: "gemini-b", Enabled: true, ChannelId: 1},
		{Group: "other", Model: "gemini-c", Enabled: true, ChannelId: 1},
	} {
		require.NoError(t, db.Create(&a).Error)
	}
	old := operation_setting.GetSelfUseModeEnabled()
	operation_setting.SetSelfUseModeEnabled(true)
	t.Cleanup(func() { operation_setting.SetSelfUseModeEnabled(old) })
	for _, name := range []string{"", "gemini-a", "gemini-b", "gemini-c", "missing"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "/v1beta/models/"+name, nil)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"gemini-a": true, "gemini-c": true})
		if name == "" {
			ListModels(c, constant.ChannelTypeGemini)
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), "models/gemini-a")
			require.NotContains(t, w.Body.String(), "gemini-b")
			require.NotContains(t, w.Body.String(), "gemini-c")
			continue
		}
		c.Params = gin.Params{{Key: "model", Value: name}}
		RetrieveModel(c, constant.ChannelTypeGemini)
		if name == "gemini-a" {
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), "models/gemini-a")
		} else {
			require.Equal(t, 404, w.Code)
			require.Contains(t, w.Body.String(), "NOT_FOUND")
		}
	}
}
