package helper

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R26_01_OpenAIChatThinkingOnSetsEffectiveEffort(t *testing.T) {
	for _, tc := range []struct {
		model      string
		wantEffort string
		wantMode   reasoning.Mode
	}{
		{model: "gpt-5@thinking:on", wantEffort: "high", wantMode: reasoning.ModeEnabled},
		{model: "gpt-5@thinking:adaptive", wantEffort: "high", wantMode: reasoning.ModeAdaptive},
		{model: "gpt-5@thinking:off", wantEffort: "none", wantMode: reasoning.ModeDisabled},
	} {
		t.Run(tc.model, func(t *testing.T) {
			parsed, err := parseExplicitModelModifiers(tc.model)
			require.NoError(t, err)
			req := &dto.GeneralOpenAIRequest{Model: "gpt-5", ReasoningEffort: "low"}
			require.NoError(t, applyModelControls(req, parsed))
			assert.Equal(t, tc.wantEffort, req.ReasoningEffort)
			require.NotNil(t, req.ReasoningConversion)

			// Verify FromOpenAIChat preserves the underlying pivot mode (e.g. ModeAdaptive) cleanly.
			intent, _, convErr := reasoning.FromOpenAIChat(req)
			require.NoError(t, convErr)
			assert.Equal(t, tc.wantMode, intent.Mode)
		})
	}
}

func TestModeF_R26_03_BillingExprRespectsChannelPassThroughBeforeInitChannelMeta(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("channel PassThroughBodyEnabled on gin context skips modifier rewrite", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro-vip@thinking:off:generateContent", nil)
		common.SetContextKey(c, constant.ContextKeyChannelSetting, appdto.ChannelSettings{PassThroughBodyEnabled: true})

		raw := []byte(`{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":16000}}}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "gemini-2.5-pro-vip@thinking:off",
			// ChannelMeta intentionally nil (exact state during PrepareRequestBilling).
		}
		got, err := applyClientModelModifiersToBillingBody(c, raw, info)
		require.NoError(t, err)
		assert.Equal(t, string(raw), string(got))
	})

	t.Run("AdvancedCustom route-level PassThroughBodyEnabled on gin context skips modifier rewrite", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeAdvancedCustom)
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, appdto.ChannelOtherSettings{
			AdvancedCustom: &appdto.AdvancedCustomConfig{
				Routes: []appdto.AdvancedCustomRoute{{
					IncomingPath:           "/v1/chat/completions",
					PassThroughBodyEnabled: true,
				}},
			},
		})

		raw := []byte(`{"model":"gpt-5@effort:none","reasoning_effort":"high"}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5@effort:none",
		}
		got, err := applyClientModelModifiersToBillingBody(c, raw, info)
		require.NoError(t, err)
		assert.Equal(t, string(raw), string(got))
	})

	t.Run("non-passthrough channel still applies modifier rewrite to billing body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		common.SetContextKey(c, constant.ContextKeyChannelSetting, appdto.ChannelSettings{PassThroughBodyEnabled: false})

		raw := []byte(`{"model":"gpt-5@effort:none","reasoning_effort":"high"}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5@effort:none",
		}
		got, err := applyClientModelModifiersToBillingBody(c, raw, info)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, common.Unmarshal(got, &decoded))
		assert.Equal(t, "none", decoded["reasoning_effort"])
	})
}
