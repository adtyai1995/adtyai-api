package aws

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNovaSeparatesSystemInstructionsFromConversation(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{Model: "amazon.nova-pro-v1:0", Messages: []dto.Message{
		{Role: "system", Content: "Follow the first rule."},
		{Role: "user", Content: "Question"},
		{Role: "system", Content: "Follow the second rule."},
		{Role: "assistant", Content: "Answer"},
	}}
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, request)
	require.NoError(t, err)
	wire, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, `{"schemaVersion":"messages-v1","system":[{"text":"Follow the first rule."},{"text":"Follow the second rule."}],"messages":[{"role":"user","content":[{"text":"Question"}]},{"role":"assistant","content":[{"text":"Answer"}]}]}`, string(wire))
	assert.Len(t, request.Messages, 4, "the caller's request remains intact")
}

func TestNovaRefusesUnsupportedRoles(t *testing.T) {
	for _, role := range []string{"tool", "developer", "function"} {
		t.Run(role, func(t *testing.T) {
			converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, &dto.GeneralOpenAIRequest{Model: "amazon.nova-pro-v1:0", Messages: []dto.Message{{Role: role, Content: "unsupported role"}}})
			require.Error(t, err)
			assert.Nil(t, converted, "unsupported roles cannot be sent as invalid Nova conversation turns")
		})
	}
}

func TestNovaWithoutSystemKeepsConversationAndExplicitSampling(t *testing.T) {
	zero := 0.0
	converted, err := (&Adaptor{}).ConvertOpenAIRequest(nil, nil, &dto.GeneralOpenAIRequest{Model: "amazon.nova-pro-v1:0", Temperature: &zero, Messages: []dto.Message{{Role: "user", Content: "Question"}}})
	require.NoError(t, err)
	wire, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, `{"schemaVersion":"messages-v1","messages":[{"role":"user","content":[{"text":"Question"}]}],"inferenceConfig":{"temperature":0}}`, string(wire))
}
