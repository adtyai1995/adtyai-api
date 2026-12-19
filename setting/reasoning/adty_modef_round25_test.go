package reasoning

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_R25_06_EffortNoneThenThinkingBudgetBillsThinkingOn(t *testing.T) {
	// @effort:none followed by @thinking:<budget> enables thinking -> MUST bill @thinking:on, NOT @thinking:off.
	assert.Equal(t, []string{"claude-sonnet-4-5@thinking:on"}, CanonicalBillingModelNames("claude-sonnet-4-5@effort:none@thinking:16384"))
	assert.Equal(t, []string{"gemini-2.5-pro@thinking:on"}, CanonicalBillingModelNames("gemini-2.5-pro@effort:none@thinking:-1"))
	assert.Equal(t, []string{"gpt-5@thinking:on"}, CanonicalBillingModelNames("gpt-5@effort:none@thinking:on"))

	// Reverse order (@thinking:16384 followed by @effort:none) disables thinking -> MUST bill @thinking:off.
	assert.Equal(t, []string{"claude-sonnet-4-5@thinking:off"}, CanonicalBillingModelNames("claude-sonnet-4-5@thinking:16384@effort:none"))

	// Non-none effort + budget keeps both effort and thinking:on.
	assert.Equal(t, []string{"claude-sonnet-4-5@effort:high@thinking:on", "claude-sonnet-4-5@thinking:on"}, CanonicalBillingModelNames("claude-sonnet-4-5@effort:high@thinking:16384"))
}
