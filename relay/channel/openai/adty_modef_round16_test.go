package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R16_02_PostOutputHTTPFailuresRecordViolationError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("OaiResponsesStreamHandler post-output response.failed records violation error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			IsStream:        true,
			OriginModelName: "grok-4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "grok-4"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"response.created","response":{"id":"resp_post1","status":"in_progress"}}`,
			``,
			`data: {"type":"response.output_text.delta","delta":"partial answer"}`,
			``,
			`data: {"type":"response.failed","response":{"id":"resp_post1","status":"failed","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"},"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError, "post-output response.failed with violation marker must populate PostOutputViolationError")
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})

	t.Run("observeResponsesJSON partial-output failed JSON records violation error", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "grok-4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "grok-4"},
		}
		raw := []byte(`{"id":"resp_json1","status":"failed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]}],"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Failed check: SAFETY_CHECK_TYPE_CSAM"}}`)
		var respObj dto.OpenAIResponsesResponse
		require.NoError(t, common.Unmarshal(raw, &respObj))
		apiErr := observeResponsesJSON(info, &respObj, raw)
		assert.Nil(t, apiErr)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})

	t.Run("OaiStreamHandler post-output embedded violation error records violation error", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "grok-4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "grok-4"},
		}
		sseBody := strings.Join([]string{
			`data: {"id":"chatcmpl-v1","object":"chat.completion.chunk","created":1700000000,"model":"grok-4","choices":[{"index":0,"delta":{"role":"assistant","content":"partial"}}]}`,
			``,
			`data: {"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})
}
