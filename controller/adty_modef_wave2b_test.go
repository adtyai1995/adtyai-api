package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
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
