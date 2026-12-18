package geminichat

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R12_02_UsageFromGeminiMetadataPatchedBillingUsagePrompt(t *testing.T) {
	t.Run("synthesized gemini billing usage gets fallback prompt", func(t *testing.T) {
		meta := &dto.GeminiUsageMetadata{
			PromptTokenCount:     0,
			CandidatesTokenCount: 25,
			TotalTokenCount:      25,
		}
		usage := UsageFromGeminiMetadata(meta, 40)
		require.NotNil(t, usage)
		assert.Equal(t, 40, usage.PromptTokens)
		assert.Equal(t, 25, usage.CompletionTokens)
		assert.Equal(t, 65, usage.TotalTokens)
		require.NotNil(t, usage.BillingUsage)
		assert.True(t, usage.BillingUsage.Estimated)

		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 40, canon.PromptTokens)
		assert.Equal(t, 25, canon.CompletionTokens)
		assert.Equal(t, 65, canon.TotalTokens)
	})

	t.Run("total only metadata derives completion after fallback prompt", func(t *testing.T) {
		meta := &dto.GeminiUsageMetadata{
			PromptTokenCount:     0,
			CandidatesTokenCount: 0,
			TotalTokenCount:      100,
		}
		usage := UsageFromGeminiMetadata(meta, 40)
		require.NotNil(t, usage)
		assert.Equal(t, 40, usage.PromptTokens)
		assert.Equal(t, 60, usage.CompletionTokens)
		assert.Equal(t, 100, usage.TotalTokens)
		require.NotNil(t, usage.BillingUsage)

		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 40, canon.PromptTokens)
		assert.Equal(t, 60, canon.CompletionTokens)
		assert.Equal(t, 100, canon.TotalTokens)
	})

	t.Run("carried upstream billing usage also gets fallback prompt", func(t *testing.T) {
		meta := &dto.GeminiUsageMetadata{
			PromptTokenCount:     0,
			CandidatesTokenCount: 15,
			TotalTokenCount:      15,
			BillingUsage: dto.NewOpenAIChatBillingUsage(&dto.Usage{
				PromptTokens:     0,
				CompletionTokens: 15,
				TotalTokens:      15,
			}),
		}
		usage := UsageFromGeminiMetadata(meta, 33)
		require.NotNil(t, usage)
		require.NotNil(t, usage.BillingUsage)
		assert.True(t, usage.BillingUsage.Estimated)

		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 33, canon.PromptTokens)
		assert.Equal(t, 15, canon.CompletionTokens)
	})
}
