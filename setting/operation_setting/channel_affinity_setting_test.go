package operation_setting

import (
	"testing"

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
