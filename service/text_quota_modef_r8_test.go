package service

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R8_P2_03_FrozenToolPricesIsolateMidRequestAddAndDelete(t *testing.T) {
	t.Cleanup(func() {
		operation_setting.DeleteToolPriceForTest("web_fetch")
		operation_setting.DeleteToolPriceForTest("r8_added_tool")
		operation_setting.DeleteToolPriceForTest("r8_frozen_tool")
	})

	// Case A: Mid-request price addition for unconfigured hosted tool ("web_fetch") and custom tool ("r8_added_tool")
	// must NOT retroactively bill an already-accepted request whose frozen snapshot omitted them.
	operation_setting.DeleteToolPriceForTest("web_fetch")
	operation_setting.DeleteToolPriceForTest("r8_added_tool")

	frozenA := operation_setting.SnapshotToolPricesForModel("claude-sonnet-4")
	require.NotNil(t, frozenA)
	_, hasWebFetch := frozenA["web_fetch"]
	assert.False(t, hasWebFetch)

	operation_setting.SetToolPriceForTest("web_fetch", 10)
	operation_setting.SetToolPriceForTest("r8_added_tool", 25)

	itemsA := collectToolSurchargeItem(nil, "web_fetch", 2, "claude-sonnet-4", frozenA)
	assert.Empty(t, itemsA, "mid-request added web_fetch price must not surcharge already-accepted request")

	infoA := &relaycommon.RelayInfo{
		OriginModelName:  "claude-sonnet-4",
		FrozenToolPrices: frozenA,
	}
	infoA.CountBillableToolCall(dto.BuildInCallToolUse, "r8_added_tool")
	if infoA.ResponsesUsageInfo != nil {
		assert.Nil(t, infoA.ResponsesUsageInfo.BuiltInTools["r8_added_tool"], "mid-request added custom tool must not be counted against frozen snapshot")
	}

	// Case B: Mid-request price removal/zeroing of a custom tool ("r8_frozen_tool") that WAS priced at admission
	// must still count the tool call and settle at the frozen admission price.
	operation_setting.SetToolPriceForTest("r8_frozen_tool", 25)

	frozenB := operation_setting.SnapshotToolPricesForModel("claude-sonnet-4")
	require.Equal(t, "25", frozenB["r8_frozen_tool"])

	operation_setting.DeleteToolPriceForTest("r8_frozen_tool")
	assert.Equal(t, 0.0, operation_setting.GetToolPriceForModel("r8_frozen_tool", "claude-sonnet-4"))

	infoB := &relaycommon.RelayInfo{
		OriginModelName:  "claude-sonnet-4",
		FrozenToolPrices: frozenB,
	}
	infoB.CountBillableToolCall(dto.BuildInCallToolUse, "r8_frozen_tool")
	require.NotNil(t, infoB.ResponsesUsageInfo)
	require.NotNil(t, infoB.ResponsesUsageInfo.BuiltInTools["r8_frozen_tool"], "frozen custom tool must still be counted after mid-request removal")
	assert.Equal(t, 1, infoB.ResponsesUsageInfo.BuiltInTools["r8_frozen_tool"].CallCount)

	itemsB := collectToolSurchargeItem(nil, "r8_frozen_tool", 1, "claude-sonnet-4", frozenB)
	require.Len(t, itemsB, 1)
	assert.Equal(t, 25.0, itemsB[0].Price)
}
