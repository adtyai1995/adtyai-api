package claudemessages

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R13_07_ClaudeStreamBillingUsageHandlesMessageStartAndForeignDialect(t *testing.T) {
	t.Run("abort after message_start output_tokens=1 raises BillingUsage to estimated completion", func(t *testing.T) {
		info := &ClaudeResponseInfo{
			Usage: &dto.Usage{PromptTokens: 100, CompletionTokens: 1},
			Done:  false,
		}
		startUsage := &dto.ClaudeUsage{
			InputTokens:  100,
			OutputTokens: 1,
			BillingUsage: dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
				InputTokens:  100,
				OutputTokens: 1,
			}),
		}
		updateClaudeStreamBillingUsage(startUsage, info, false)

		// Stream aborted before message_delta; host estimates 5000 completion tokens.
		info.Usage.CompletionTokens = 5000
		info.Usage.TotalTokens = 5100
		FinalizeClaudeStreamBillingUsage(info)

		require.NotNil(t, info.Usage.BillingUsage)
		assert.True(t, info.Usage.BillingUsage.Estimated)
		canon, ok := info.Usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 100, canon.PromptTokens)
		assert.Equal(t, 5000, canon.CompletionTokens)
	})

	t.Run("message_delta without wire billing_usage updates message_start wire BillingUsage", func(t *testing.T) {
		info := &ClaudeResponseInfo{
			Usage: &dto.Usage{PromptTokens: 120, CompletionTokens: 4},
			Done:  true,
		}
		startUsage := &dto.ClaudeUsage{
			InputTokens:  120,
			OutputTokens: 4,
			BillingUsage: dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
				InputTokens:  120,
				OutputTokens: 4,
			}),
		}
		updateClaudeStreamBillingUsage(startUsage, info, false)

		info.Usage.CompletionTokens = 3200
		updateClaudeStreamBillingUsage(&dto.ClaudeUsage{OutputTokens: 3200}, info, true)

		require.NotNil(t, info.Usage.BillingUsage)
		assert.False(t, info.Usage.BillingUsage.Estimated)
		canon, ok := info.Usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 120, canon.PromptTokens)
		assert.Equal(t, 3200, canon.CompletionTokens)
	})

	t.Run("foreign wire billing_usage dialect preserved across message_delta without billing_usage", func(t *testing.T) {
		info := &ClaudeResponseInfo{
			Usage: &dto.Usage{PromptTokens: 80, CompletionTokens: 0},
			Done:  true,
		}
		foreign := dto.NewOpenAIChatBillingUsage(&dto.Usage{
			PromptTokens:     80,
			CompletionTokens: 0,
			TotalTokens:      80,
		})
		updateClaudeStreamBillingUsage(&dto.ClaudeUsage{
			InputTokens:  80,
			OutputTokens: 0,
			BillingUsage: foreign,
		}, info, false)

		info.Usage.CompletionTokens = 450
		updateClaudeStreamBillingUsage(&dto.ClaudeUsage{OutputTokens: 450}, info, true)

		require.NotNil(t, info.Usage.BillingUsage)
		assert.Equal(t, dto.BillingUsageSourceOAIChat, info.Usage.BillingUsage.Source, "must preserve foreign upstream dialect")
		require.NotNil(t, info.Usage.BillingUsage.OpenAIUsage)
		canon, ok := info.Usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 80, canon.PromptTokens)
		assert.Equal(t, 450, canon.CompletionTokens)
	})
}
