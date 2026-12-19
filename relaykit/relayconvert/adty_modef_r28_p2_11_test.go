package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeFR28_P2_11_OneSidedPreserveThinkingSuffixKeepsExtractedReasoningState(t *testing.T) {
	budget := 4096
	opts := &convmeta.Options{
		PreserveThinkingSuffix: func(modelName string) bool {
			return modelName == "vendor-native-thinking"
		},
		Gemini: convmeta.GeminiOptions{ThinkingAdapterEnabled: true},
		Claude: convmeta.ClaudeOptions{ThinkingAdapterEnabled: true},
	}

	t.Run("Claude target keeps origin @thinking:4096 when mapped model is in PreserveThinkingSuffix", func(t *testing.T) {
		meta := &convmeta.Values{
			OriginModelName:     "claude-sonnet-4-5@thinking:4096",
			UpstreamModelName:   "vendor-native-thinking",
			ChannelMetaAttached: true,
			ReasoningConversion: reasoning.StateFromIntent(reasoning.Intent{
				Mode:         reasoning.ModeEnabled,
				BudgetTokens: &budget,
				Source:       reasoning.SourceSuffix,
			}),
			Options: opts,
		}
		oaiReq := &dto.GeneralOpenAIRequest{
			Model:     "vendor-native-thinking",
			MaxTokens: lo.ToPtr(uint(8192)),
			Messages:  []dto.Message{{Role: "user", Content: "hi"}},
		}
		res, err := ConvertRequest(context.Background(), meta, types.RelayFormatClaude, oaiReq)
		require.NoError(t, err)
		claudeReq := res.Value.(*dto.ClaudeRequest)
		require.NotNil(t, claudeReq.Thinking, "extracted ReasoningState from non-preserved origin must not be erased")
		assert.Equal(t, "enabled", claudeReq.Thinking.Type)
		require.NotNil(t, claudeReq.Thinking.BudgetTokens)
		assert.Equal(t, 4096, *claudeReq.Thinking.BudgetTokens)
	})

	t.Run("Gemini->OpenAI pivot keeps mapped @thinking:4096 when origin is in PreserveThinkingSuffix", func(t *testing.T) {
		meta := &convmeta.Values{
			OriginModelName:     "vendor-native-thinking",
			UpstreamModelName:   "gpt-5",
			ChannelMetaAttached: true,
			ReasoningConversion: reasoning.StateFromIntent(reasoning.Intent{
				Mode:         reasoning.ModeEnabled,
				BudgetTokens: &budget,
				Source:       reasoning.SourceSuffix,
			}),
			Options: opts,
		}
		gemReq := &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		}
		res, err := ConvertRequest(context.Background(), meta, types.RelayFormatOpenAI, gemReq)
		require.NoError(t, err)
		oaiReq := res.Value.(*dto.GeneralOpenAIRequest)
		assert.Equal(t, "medium", oaiReq.ReasoningEffort, "extracted ReasoningState from non-preserved mapped model must survive")
	})
}
