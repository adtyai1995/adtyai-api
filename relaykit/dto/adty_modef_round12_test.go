package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R12_01_CloneBillingUsageWithEstimatedPrompt(t *testing.T) {
	t.Run("claude missing input tokens", func(t *testing.T) {
		orig := NewClaudeMessagesBillingUsage(&ClaudeUsage{InputTokens: 0, OutputTokens: 25})
		require.NotNil(t, orig)

		patched := CloneBillingUsageWithEstimatedPrompt(orig, 42)
		require.NotNil(t, patched)
		assert.True(t, patched.Estimated)
		assert.Equal(t, 0, orig.ClaudeUsage.InputTokens, "original must not be mutated")

		canon, ok := patched.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 42, canon.PromptTokens)
		assert.Equal(t, 25, canon.CompletionTokens)
	})

	t.Run("claude with cache read tokens keeps zero uncached input", func(t *testing.T) {
		orig := NewClaudeMessagesBillingUsage(&ClaudeUsage{InputTokens: 0, CacheReadInputTokens: 100, OutputTokens: 10})
		require.NotNil(t, orig)

		patched := CloneBillingUsageWithEstimatedPrompt(orig, 42)
		require.NotNil(t, patched)
		assert.False(t, patched.Estimated)
		assert.Equal(t, 0, patched.ClaudeUsage.InputTokens)
	})

	t.Run("openai missing prompt tokens", func(t *testing.T) {
		orig := NewOpenAIResponsesBillingUsage(&Usage{InputTokens: 0, OutputTokens: 18, TotalTokens: 18})
		require.NotNil(t, orig)

		patched := CloneBillingUsageWithEstimatedPrompt(orig, 30)
		require.NotNil(t, patched)
		assert.True(t, patched.Estimated)

		canon, ok := patched.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 30, canon.PromptTokens)
		assert.Equal(t, 18, canon.CompletionTokens)
		assert.Equal(t, 48, canon.TotalTokens)
	})

	t.Run("gemini missing prompt with candidates", func(t *testing.T) {
		orig := NewGeminiChatBillingUsage(&GeminiUsageMetadata{PromptTokenCount: 0, CandidatesTokenCount: 20, TotalTokenCount: 20})
		require.NotNil(t, orig)

		patched := CloneBillingUsageWithEstimatedPrompt(orig, 35)
		require.NotNil(t, patched)
		assert.True(t, patched.Estimated)

		canon, ok := patched.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 35, canon.PromptTokens)
		assert.Equal(t, 20, canon.CompletionTokens)
		assert.Equal(t, 55, canon.TotalTokens)
	})

	t.Run("gemini missing prompt with total only preserves total for derived completion", func(t *testing.T) {
		orig := NewGeminiChatBillingUsage(&GeminiUsageMetadata{PromptTokenCount: 0, CandidatesTokenCount: 0, TotalTokenCount: 100})
		require.NotNil(t, orig)

		patched := CloneBillingUsageWithEstimatedPrompt(orig, 40)
		require.NotNil(t, patched)
		assert.True(t, patched.Estimated)

		canon, ok := patched.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 40, canon.PromptTokens)
		assert.Equal(t, 60, canon.CompletionTokens)
		assert.Equal(t, 100, canon.TotalTokens)
	})
}
