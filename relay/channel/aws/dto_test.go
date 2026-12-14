package aws

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/gin-gonic/gin"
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

func TestNovaTrafficRefusal(t *testing.T) {
	for _, tc := range []struct {
		reason           string
		stream, rejected bool
	}{
		{"content_filtered", false, true}, {"guardrail_intervened", true, true}, {"tool_use", false, false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"stopReason":"` + tc.reason + `","output":{"message":{"content":[]}},"usage":{"inputTokens":4,"totalTokens":4}}`))
			}))
			defer local.Close()
			a := &Adaptor{IsNova: true, AwsClient: bedrockruntime.New(bedrockruntime.Options{Region: "us-east-1", BaseEndpoint: &local.URL, HTTPClient: local.Client(), Credentials: credentials.NewStaticCredentialsProvider("local", "test", "")}), AwsReq: &bedrockruntime.InvokeModelInput{ModelId: aws.String("amazon.nova-lite-v1:0"), Body: []byte(`{}`)}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{IsStream: tc.stream, RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "nova-lite-v1:0"}}
			usage, apiErr := a.DoResponse(c, nil, info)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, tc.rejected, info.PerformanceBusinessRejection)
		})
	}
}

func TestBedrockClaudeTrafficRequiresMessageStop(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop bool
		end  relaycommon.StreamEndReason
	}{
		{"normal", true, relaycommon.StreamEndReasonDone},
		{"interrupted", false, relaycommon.StreamEndReasonEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := []string{
				`{"type":"message_start","message":{"role":"assistant","usage":{"input_tokens":8}}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`,
			}
			if tc.stop {
				frames = append(frames, `{"type":"message_stop"}`)
			}
			var body bytes.Buffer
			encoder := eventstream.NewEncoder()
			for _, frame := range frames {
				payload, err := common.Marshal(map[string][]byte{"bytes": []byte(frame)})
				require.NoError(t, err)
				msg := eventstream.Message{Payload: payload}
				msg.Headers.Set(":message-type", eventstream.StringValue("event"))
				msg.Headers.Set(":event-type", eventstream.StringValue("chunk"))
				msg.Headers.Set(":content-type", eventstream.StringValue("application/json"))
				require.NoError(t, encoder.Encode(&body, msg))
			}
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
				_, _ = w.Write(body.Bytes())
			}))
			defer local.Close()
			a := &Adaptor{
				AwsClient: bedrockruntime.New(bedrockruntime.Options{
					Region: "us-east-1", BaseEndpoint: &local.URL, HTTPClient: local.Client(),
					Credentials: credentials.NewStaticCredentialsProvider("local", "test", ""),
				}),
				AwsReq: &bedrockruntime.InvokeModelWithResponseStreamInput{ModelId: aws.String("anthropic.claude-v2"), Body: []byte(`{}`)},
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{IsStream: true, RelayFormat: types.RelayFormatClaude, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude"}}
			usage, apiErr := a.DoResponse(c, nil, info)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			status := info.StreamStatus.OutcomeSnapshot()
			assert.True(t, status.ExpectsTerminal)
			assert.Equal(t, tc.end, status.EndReason)
			assert.Equal(t, tc.stop, status.Response == relaycommon.ResponseOutcomeCompleted)
			assert.NotZero(t, info.TrafficFirstOutputTime)
		})
	}
}
