package relay

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R4_04_HasRecordedResponsesBillableToolCalls(t *testing.T) {
	assert.False(t, hasRecordedResponsesBillableToolCalls(nil))

	info := &relaycommon.RelayInfo{
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
			BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
				"web_search": {ToolName: "web_search", CallCount: 0},
			},
		},
	}
	assert.False(t, hasRecordedResponsesBillableToolCalls(info), "zero-count tool entry must not count as billable")

	info.ResponsesUsageInfo.BuiltInTools["web_search"].CallCount = 1
	assert.True(t, hasRecordedResponsesBillableToolCalls(info), "positive tool call count must count as billable")
}
