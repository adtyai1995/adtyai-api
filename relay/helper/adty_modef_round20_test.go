package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestModeF_R20_01_NormalizeGeminiBillingBodyHandlesFoldedSnakeKeys(t *testing.T) {
	raw := []byte(`{"contents":[],"GENERATION_CONFIG":{"IMAGE_CONFIG":{"IMAGE_SIZE":"4K"},"THINKING_CONFIG":{"THINKING_BUDGET":16384}}}`)
	normalized, changed := normalizeGeminiBillingBody(raw)
	require.True(t, changed)
	assert.Equal(t, "4K", gjson.GetBytes(normalized, "generationConfig.imageConfig.imageSize").String())
	assert.Equal(t, int64(16384), gjson.GetBytes(normalized, "generationConfig.thinkingConfig.thinkingBudget").Int())
}

func TestModeF_R20_02_ClientModelModifiersProjectedIntoBillingExprInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(path, body string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		return c
	}

	t.Run("openai chat @effort overrides decoy reasoning_effort", func(t *testing.T) {
		c := makeCtx("/v1/chat/completions", `{"model":"gpt-5@effort:high","reasoning_effort":"low","messages":[{"role":"user","content":"hi"}]}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5@effort:high",
			Request:         &dto.GeneralOpenAIRequest{Model: "gpt-5@effort:high", ReasoningEffort: "low"},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "high", gjson.GetBytes(input.Body, "reasoning_effort").String())

		expr := `param("reasoning_effort") == "high" ? 10 : 1`
		_, trace, err := billingexpr.RunExprByHashWithRequest(expr, "r20-oai-chat", billingexpr.TokenParams{P: 1000000, C: 0, Len: 1000000}, input)
		require.NoError(t, err)
		assert.Equal(t, "10", trace.CostDec.String())
	})

	t.Run("openai responses @effort and legacy suffix override reasoning.effort", func(t *testing.T) {
		c := makeCtx("/v1/responses", `{"model":"gpt-5-high","reasoning":{"effort":"low"},"input":"hi"}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-5-high",
			Request:         &dto.OpenAIResponsesRequest{Model: "gpt-5-high", Reasoning: &dto.Reasoning{Effort: "low"}},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "high", gjson.GetBytes(input.Body, "reasoning.effort").String())
	})

	t.Run("claude @thinking overrides disabled decoy", func(t *testing.T) {
		maxTok := uint(64000)
		c := makeCtx("/v1/messages", `{"model":"claude-sonnet-4-5@thinking:32000","max_tokens":64000,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			OriginModelName: "claude-sonnet-4-5@thinking:32000",
			Request:         &dto.ClaudeRequest{Model: "claude-sonnet-4-5@thinking:32000", MaxTokens: &maxTok},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "enabled", gjson.GetBytes(input.Body, "thinking.type").String())
		assert.Equal(t, int64(32000), gjson.GetBytes(input.Body, "thinking.budget_tokens").Int())
	})

	t.Run("gemini @thinking overrides decoy thinkingBudget", func(t *testing.T) {
		c := makeCtx("/v1beta/models/gemini-2.5-pro@thinking:24576:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":0}}}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			RelayMode:       relayconstant.RelayModeGemini,
			OriginModelName: "gemini-2.5-pro@thinking:24576",
			Request:         &dto.GeminiChatRequest{},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, int64(24576), gjson.GetBytes(input.Body, "generationConfig.thinkingConfig.thinkingBudget").Int())
	})

	t.Run("pass-through body stays unmodified", func(t *testing.T) {
		c := makeCtx("/v1/chat/completions", `{"model":"gpt-5@effort:high","reasoning_effort":"low","messages":[]}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5@effort:high",
			Request:         &dto.GeneralOpenAIRequest{Model: "gpt-5@effort:high", ReasoningEffort: "low"},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelSetting: appdto.ChannelSettings{PassThroughBodyEnabled: true},
			},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "low", gjson.GetBytes(input.Body, "reasoning_effort").String())
	})
}
