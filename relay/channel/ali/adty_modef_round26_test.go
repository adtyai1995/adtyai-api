package ali

import (
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R26_02_AliAnthropicMessagesAppliesClaudeThinkingModifiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &Adaptor{}

	t.Run("@thinking:4096 renders Claude thinking budget", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		budget := 4096
		maxTokens := uint(8192)
		req := &dto.ClaudeRequest{
			Model:     "qwen3.5-plus",
			MaxTokens: &maxTokens,
			Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			OriginModelName: "qwen3.5-plus@thinking:4096",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "qwen3.5-plus"},
		}
		info.ReasoningConversion = reasoning.StateFromIntent(reasoning.Intent{
			Mode:         reasoning.ModeEnabled,
			BudgetTokens: &budget,
			Source:       reasoning.SourceSuffix,
		})

		converted, err := a.ConvertClaudeRequest(c, info, req)
		require.NoError(t, err)
		claudeReq, ok := converted.(*dto.ClaudeRequest)
		require.True(t, ok)
		require.NotNil(t, claudeReq.Thinking)
		assert.Equal(t, "enabled", claudeReq.Thinking.Type)
		require.NotNil(t, claudeReq.Thinking.BudgetTokens)
		assert.Equal(t, 4096, *claudeReq.Thinking.BudgetTokens)
	})

	t.Run("@thinking:off renders disabled thinking", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		maxTokens := uint(4096)
		req := &dto.ClaudeRequest{
			Model:     "qwen3.5-plus",
			MaxTokens: &maxTokens,
			Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		}
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			OriginModelName: "qwen3.5-plus@thinking:off",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "qwen3.5-plus"},
		}
		info.ReasoningConversion = reasoning.StateFromIntent(reasoning.Intent{
			Mode:   reasoning.ModeDisabled,
			Effort: reasoning.EffortNone,
			Source: reasoning.SourceSuffix,
		})

		converted, err := a.ConvertClaudeRequest(c, info, req)
		require.NoError(t, err)
		claudeReq, ok := converted.(*dto.ClaudeRequest)
		require.True(t, ok)
		require.NotNil(t, claudeReq.Thinking)
		assert.Equal(t, "disabled", claudeReq.Thinking.Type)
	})
}
