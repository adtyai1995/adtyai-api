package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R15_01_OaiResponsesStreamPreservesFailureAfterCreated(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("preserves grok violation marker after response.created", func(t *testing.T) {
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
			`data: {"type":"response.created","response":{"id":"resp_v1","status":"in_progress"}}`,
			``,
			`data: {"type":"response.failed","response":{"id":"resp_v1","status":"failed","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"}}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
		assert.True(t, info.StreamErrorSent, "stream error frame was already forwarded to client")
		assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode, "must preserve 400 invalid_request_error instead of rewriting to 502 empty_response")
		assert.True(t, service.HasCSAMViolationMarker(apiErr), "must preserve Grok violation marker for fee deduction")
		normalized := service.NormalizeViolationFeeError(apiErr)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, normalized.GetErrorCode())
	})

	t.Run("preserves 401 auth failure for auto_ban after response.created", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			IsStream:        true,
			OriginModelName: "gpt-4o",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		sseBody := strings.Join([]string{
			`data: {"type":"response.created","response":{"id":"resp_a1","status":"in_progress"}}`,
			``,
			`data: {"type":"response.failed","response":{"id":"resp_a1","status":"failed","error":{"type":"authentication_error","code":"invalid_api_key","message":"Incorrect API key provided"}}}`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
		assert.True(t, info.StreamErrorSent)
		assert.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
		assert.Contains(t, apiErr.Error(), "Incorrect API key provided")
	})
}
