package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R6_01_WriteUserDeleteBlockErrorHandlesPendingGiftFulfillment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/self", nil)

	handled := writeUserDeleteBlockError(c, model.ErrUserDeletePendingGiftFulfillment)
	require.True(t, handled, "ErrUserDeletePendingGiftFulfillment must be mapped by writeUserDeleteBlockError")
	assert.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Success    bool   `json:"success"`
		Message    string `json:"message"`
		MessageKey string `json:"message_key"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &body))
	assert.False(t, body.Success)
	assert.Equal(t, model.ErrUserDeletePendingGiftFulfillment.Error(), body.MessageKey)
}

func TestModeF_R6_04_AdvancedCustomPreviewUnmodifiedAndKeyRotation(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	savedHeader := `{"Authorization":"Bearer saved-header-secret"}`
	saved := model.Channel{
		Name:           "adv-redacted-edit",
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "sk-saved-key",
		BaseURL:        &origURL,
		HeaderOverride: &savedHeader,
	}
	saved.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{IncomingPath: "/v1/models", UpstreamPath: "/v1/models", Converter: "none"},
			},
		},
	})
	require.NoError(t, db.Create(&saved).Error)

	// 1. Unmodified preview (all 4 optional fields omitted) reuses persisted secrets cleanly.
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
	})
	require.NoError(t, err)
	assert.Equal(t, "sk-saved-key", ch.Key)
	assert.True(t, usedSaved)
	assert.False(t, unsaved)

	// 2. Key-only rotation preview (explicit key provided, other fields omitted) tests the new key.
	ch2, usedSaved2, unsaved2, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
		Key:       "sk-rotated-key",
	})
	require.NoError(t, err)
	assert.Equal(t, "sk-rotated-key", ch2.Key)
	assert.True(t, usedSaved2, "saved literal header secret is still in effect")
	assert.False(t, unsaved2)
}
