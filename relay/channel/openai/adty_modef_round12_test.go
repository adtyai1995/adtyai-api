package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R12_03_ResponsesToChatFailedStreamPreservesEstimatedPromptInBillingUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		IsStream:        true,
		OriginModelName: "gpt-4o",
		StreamStatus:    relaycommon.NewStreamStatus(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-4o",
		},
	}
	info.SetEstimatePromptTokens(38)

	sseBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_r12","object":"response","status":"in_progress","model":"gpt-4o"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"Partial answer before upstream failure."}`,
		``,
		`event: response.failed`,
		`data: {"type":"response.failed","response":{"id":"resp_r12","object":"response","status":"failed","model":"gpt-4o","error":{"code":"server_error","message":"upstream failed mid-stream"},"usage":{"input_tokens":0,"output_tokens":18,"total_tokens":18}}}`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}

	usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 38, usage.PromptTokens)
	assert.Equal(t, 18, usage.CompletionTokens)
	require.NotNil(t, usage.BillingUsage)
	assert.True(t, usage.BillingUsage.Estimated)

	canon, ok := usage.BillingUsage.CanonicalUsage()
	require.True(t, ok)
	assert.Equal(t, 38, canon.PromptTokens, "BillingUsage canonical prompt tokens must include estimated prompt on failed stream")
	assert.Equal(t, 18, canon.CompletionTokens)
}
