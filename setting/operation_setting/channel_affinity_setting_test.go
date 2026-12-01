package operation_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetChannelAffinitySettingDeepClonesOperationsSlice(t *testing.T) {
	snap1 := GetChannelAffinitySetting()
	require.NotEmpty(t, snap1.Rules)
	ops1, ok := snap1.Rules[0].ParamOverrideTemplate["operations"].([]map[string]any)
	require.True(t, ok, "expected []map[string]any in ParamOverrideTemplate[operations]")
	require.NotEmpty(t, ops1)

	origMode := ops1[0]["mode"]
	origHeaders := append([]string(nil), ops1[0]["value"].([]string)...)

	// Mutate both the map inside []map[string]any and the nested []string slice.
	ops1[0]["mode"] = "mutated_mode"
	ops1[0]["injected"] = true
	ops1[0]["value"].([]string)[0] = "Mutated-Header"

	snap2 := GetChannelAffinitySetting()
	ops2, ok := snap2.Rules[0].ParamOverrideTemplate["operations"].([]map[string]any)
	require.True(t, ok)
	require.NotEmpty(t, ops2)
	assert.Equal(t, origMode, ops2[0]["mode"])
	assert.NotContains(t, ops2[0], "injected")
	assert.Equal(t, origHeaders, ops2[0]["value"].([]string))
}

func TestChannelAffinityDefaultSettingAndBuiltinRules(t *testing.T) {
	snap := GetChannelAffinitySetting()
	require.NotNil(t, snap)
	assert.Equal(t, "prefer", snap.SessionMode)
	assert.Equal(t, 30, snap.FailureCooldownSeconds)

	rulesByName := make(map[string]ChannelAffinityRule, len(snap.Rules))
	for _, r := range snap.Rules {
		rulesByName[r.Name] = r
	}

	for _, name := range []string{"codex cli trace", "claude cli trace"} {
		rule, exists := rulesByName[name]
		require.True(t, exists, "expected built-in rule %q to exist", name)
		assert.Equal(t, "prefer", rule.SessionMode, "rule %q SessionMode", name)
		assert.False(t, rule.SkipRetryOnFailure, "rule %q SkipRetryOnFailure", name)
	}
}

func TestDefaultRetryStatusAndErrorCodeRules(t *testing.T) {
	for _, code := range []int{400, 408, 503, 504, 524} {
		assert.True(t, ShouldRetryByStatusCode(code), "expected status %d to be retryable by default", code)
	}
	assert.False(t, ShouldRetryByStatusCode(200), "expected status 200 not to be retryable")

	assert.True(t, IsAmbiguousTimeoutStatusCode(504))
	assert.True(t, IsAmbiguousTimeoutStatusCode(524))
	assert.False(t, IsAmbiguousTimeoutStatusCode(503))

	assert.False(t, IsAlwaysSkipRetryStatusCode(504))
	assert.False(t, IsAlwaysSkipRetryStatusCode(524))

	assert.False(t, IsAlwaysSkipRetryCode(types.ErrorCodeBadResponseBody))
	assert.True(t, IsAlwaysSkipRetryCode(types.ErrorCodeRequestCancelled))
}
