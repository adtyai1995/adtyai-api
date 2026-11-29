package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiChatResponseUnmarshalPreservesModelVersionAndUsageFlag(t *testing.T) {
	raw := []byte(`{
		"candidates": [{"content": {"role": "model", "parts": [{"text": "hello"}]}}],
		"modelVersion": "gemini-2.5-pro-preview-06-05",
		"usageMetadata": {"promptTokenCount": 12, "candidatesTokenCount": 5, "totalTokenCount": 17}
	}`)
	var resp GeminiChatResponse
	require.NoError(t, kitutil.Unmarshal(raw, &resp))
	assert.Equal(t, "gemini-2.5-pro-preview-06-05", resp.ModelVersion)
	assert.True(t, resp.HasUsageMetadata)
	assert.Equal(t, 12, resp.UsageMetadata.PromptTokenCount)
	assert.Equal(t, 5, resp.UsageMetadata.CandidatesTokenCount)

	var noUsage GeminiChatResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"candidates":[],"modelVersion":"gemini-2.5-flash"}`), &noUsage))
	assert.Equal(t, "gemini-2.5-flash", noUsage.ModelVersion)
	assert.False(t, noUsage.HasUsageMetadata)
}
