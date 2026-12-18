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

func TestModeF_R7_05_AdvancedCustomMultiKeyPreviewClearsMultiKeyState(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	newURL := "https://override.example.com"
	saved := model.Channel{
		Name:    "adv-multikey",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "sk-key-0\nsk-key-1",
		BaseURL: &origURL,
		ChannelInfo: model.ChannelInfo{
			IsMultiKey:         true,
			MultiKeySize:       2,
			MultiKeyStatusList: map[int]int{0: 2, 1: 1}, // key #0 disabled
			MultiKeyMode:       constant.MultiKeyModePolling,
		},
	}
	saved.SetOtherSettings(dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{
			Routes: []dto.AdvancedCustomRoute{
				{IncomingPath: "/v1/models", UpstreamPath: "/v1/models", Converter: "none"},
			},
		},
	})
	require.NoError(t, db.Create(&saved).Error)

	// 1. Key-only rotation preview with explicit key must clear IsMultiKey so disabled key #0 does not fail it.
	chRot, _, _, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
		Key:       "sk-fresh-key",
	})
	require.NoError(t, err)
	assert.False(t, chRot.ChannelInfo.IsMultiKey)
	key, _, apiErr := chRot.GetNextEnabledKey()
	assert.Nil(t, apiErr)
	assert.Equal(t, "sk-fresh-key", key)

	// 2. Endpoint override preview with explicit key must also clear IsMultiKey.
	chOvr, _, _, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
		Key:       "sk-override-key",
		BaseURL:   &newURL,
	})
	require.NoError(t, err)
	assert.False(t, chOvr.ChannelInfo.IsMultiKey)
	key2, _, apiErr2 := chOvr.GetNextEnabledKey()
	assert.Nil(t, apiErr2)
	assert.Equal(t, "sk-override-key", key2)
}

func TestModeF_R7_06_ValidateChannelRejectsInvalidStatusCodeMapping(t *testing.T) {
	cost := 1.0
	badMapping := `{"500": 99}`
	chBad := &model.Channel{
		Name:                 "bad-status-map",
		Type:                 constant.ChannelTypeOpenAI,
		Key:                  "sk-test",
		Group:                "default",
		Models:               "gpt-4o",
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
		StatusCodeMapping:    &badMapping,
	}
	err := validateChannel(chBad, true)
	require.Error(t, err)
	assert.Equal(t, "Status code mapping must use valid HTTP status codes", err.Error())

	goodMapping := `{"429": 503}`
	chGood := &model.Channel{
		Name:                 "good-status-map",
		Type:                 constant.ChannelTypeOpenAI,
		Key:                  "sk-test",
		Group:                "default",
		Models:               "gpt-4o",
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
		StatusCodeMapping:    &goodMapping,
	}
	require.NoError(t, validateChannel(chGood, true))
}
