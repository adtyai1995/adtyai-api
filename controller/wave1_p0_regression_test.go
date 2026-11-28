package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSanitizeAndRestoreRedactedChannelSecrets(t *testing.T) {
	// B1-P0-11: Proxy credentials and sensitive HeaderOverride values must be redacted
	// on read and transparently preserved when echoed back as [redacted] on update.
	origSetting := `{"proxy":"http://alice:super-secret-pass@proxy.example.com:8080","force_format":true}`
	origHeaders := `{"Authorization":"Bearer sk-live-secret-999","X-Api-Key":"{api_key}","X-Custom-Header":"public-value"}`

	origin := &model.Channel{
		Id:             42,
		Setting:        &origSetting,
		HeaderOverride: &origHeaders,
	}

	copiedSetting := origSetting
	copiedHeaders := origHeaders
	view := &model.Channel{
		Id:             42,
		Setting:        &copiedSetting,
		HeaderOverride: &copiedHeaders,
	}
	sanitizeChannelForRead(view)

	require.NotNil(t, view.Setting)
	assert.NotContains(t, *view.Setting, "super-secret-pass")
	assert.Contains(t, *view.Setting, "proxy.example.com:8080")

	require.NotNil(t, view.HeaderOverride)
	var sanitizedHeaders map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*view.HeaderOverride, &sanitizedHeaders))
	assert.Equal(t, channelSecretPlaceholder, sanitizedHeaders["Authorization"])
	assert.Equal(t, "{api_key}", sanitizedHeaders["X-Api-Key"])
	assert.Equal(t, "public-value", sanitizedHeaders["X-Custom-Header"])

	// Simulate an admin editing an unrelated field and sending back the redacted strings.
	editedSetting := *view.Setting
	editedHeaders := *view.HeaderOverride
	patch := &PatchChannel{
		Channel: model.Channel{
			Id:             42,
			Setting:        &editedSetting,
			HeaderOverride: &editedHeaders,
		},
	}
	restoreRedactedChannelSecrets(patch, origin, map[string]any{
		"setting":         editedSetting,
		"header_override": editedHeaders,
	})

	require.NotNil(t, patch.Setting)
	var restoredSetting map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*patch.Setting, &restoredSetting))
	assert.Equal(t, "http://alice:super-secret-pass@proxy.example.com:8080", restoredSetting["proxy"])

	require.NotNil(t, patch.HeaderOverride)
	var restoredHeaders map[string]any
	require.NoError(t, common.UnmarshalJsonStr(*patch.HeaderOverride, &restoredHeaders))
	assert.Equal(t, "Bearer sk-live-secret-999", restoredHeaders["Authorization"])
	assert.Equal(t, "{api_key}", restoredHeaders["X-Api-Key"])
	assert.Equal(t, "public-value", restoredHeaders["X-Custom-Header"])
}
