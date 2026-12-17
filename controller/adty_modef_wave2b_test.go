package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_08_AdvancedCustomPreviewDoesNotRequireRoutingConfigAndNormalizesConverter(t *testing.T) {
	baseURL := "https://api.example.com"
	rawAdv := `{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions","converter":""}]}`
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "sk-preview-key",
		BaseURL:        &baseURL,
		AdvancedCustom: &rawAdv,
	})
	require.NoError(t, err, "new unsaved advanced-custom preview must not fail ValidateRoutingConfiguration")
	require.NotNil(t, ch)
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	saved := normalizeAdvancedCustomForCompare(&dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions", Converter: "none"}},
	})
	draft := normalizeAdvancedCustomForCompare(&dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions", Converter: ""}},
	})
	assert.Equal(t, saved, draft)
}

func TestModeF_B07_AdvancedCustomPreviewKeylessAllowsOverride(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	newURL := "https://override.example.com"
	rawAdv := `{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions","converter":"none"}]}`

	keyless := model.Channel{
		Name:    "adv-keyless",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "",
		BaseURL: &origURL,
	}
	require.NoError(t, db.Create(&keyless).Error)

	withKey := model.Channel{
		Name:    "adv-with-key",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "sk-persisted-secret",
		BaseURL: &origURL,
	}
	require.NoError(t, db.Create(&withKey).Error)

	// Keyless saved channel may preview overridden endpoint/config without passing a dummy key.
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      keyless.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		BaseURL:        &newURL,
		AdvancedCustom: &rawAdv,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Empty(t, ch.Key)
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	// Saved channel with a persisted key MUST still reject override without an explicit key.
	_, _, _, err = buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      withKey.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		BaseURL:        &newURL,
		AdvancedCustom: &rawAdv,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Provide an explicit API key")
}
