package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R25_06_EffortNoneThenThinkingBudgetClearsStaleEffortNone(t *testing.T) {
	parsed, err := parseExplicitModelModifiers("claude-sonnet-4-5@effort:none@thinking:16384")
	require.NoError(t, err)
	assert.True(t, parsed.hasThinking)
	assert.Equal(t, reasoning.ModeEnabled, parsed.intent.Mode)
	assert.Equal(t, reasoning.Effort(""), parsed.intent.Effort)
	require.NotNil(t, parsed.intent.BudgetTokens)
	assert.Equal(t, 16384, *parsed.intent.BudgetTokens)

	// On /v1/responses, execution reasoning.effort MUST match billing EffectiveEffort ("high"), not stale "none".
	parsedResp, err := parseExplicitModelModifiers("gpt-5@effort:none@thinking:16384")
	require.NoError(t, err)
	req := &dto.OpenAIResponsesRequest{Model: "gpt-5"}
	require.NoError(t, applyModelControls(req, parsedResp))
	require.NotNil(t, req.Reasoning)
	assert.Equal(t, "high", req.Reasoning.Effort)
}

func TestModeF_R25_07_ResponsesThinkingBudgetOverridesConflictingBodyEffort(t *testing.T) {
	t.Run("low budget overrides xhigh body effort and preserves exact budget", func(t *testing.T) {
		parsed, err := parseExplicitModelModifiers("gpt-5@thinking:1024")
		require.NoError(t, err)
		req := &dto.OpenAIResponsesRequest{
			Model:     "gpt-5",
			Reasoning: &dto.Reasoning{Effort: "xhigh"},
		}
		require.NoError(t, applyModelControls(req, parsed))
		require.NotNil(t, req.Reasoning)
		assert.Equal(t, "low", req.Reasoning.Effort)

		intent, _, err := reasoning.FromOpenAIResponses(req)
		require.NoError(t, err)
		assert.Equal(t, reasoning.Effort("low"), reasoning.EffectiveEffort(intent))
		require.NotNil(t, intent.BudgetTokens)
		assert.Equal(t, 1024, *intent.BudgetTokens)
	})

	t.Run("high budget overrides none body effort", func(t *testing.T) {
		parsed, err := parseExplicitModelModifiers("gpt-5@thinking:16384")
		require.NoError(t, err)
		req := &dto.OpenAIResponsesRequest{
			Model:     "gpt-5",
			Reasoning: &dto.Reasoning{Effort: "none"},
		}
		require.NoError(t, applyModelControls(req, parsed))
		require.NotNil(t, req.Reasoning)
		assert.Equal(t, "high", req.Reasoning.Effort)
	})

	t.Run("thinking:16384 with nil body reasoning populates effort for Codex/Ali passthrough", func(t *testing.T) {
		parsed, err := parseExplicitModelModifiers("gpt-5@thinking:16384")
		require.NoError(t, err)
		req := &dto.OpenAIResponsesRequest{Model: "gpt-5"}
		require.NoError(t, applyModelControls(req, parsed))
		require.NotNil(t, req.Reasoning)
		assert.Equal(t, "high", req.Reasoning.Effort)
	})
}
