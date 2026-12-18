package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R17_03_ClaudePostOutputStreamViolationRecorded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_r17","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":12,"output_tokens":0}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial output"}}`,
		``,
		`event: error`,
		`data: {"type":"error","error":{"type":"invalid_request_error","message":"Content violates usage guidelines"}}`,
		``,
	}, "\n")

	t.Run("ClaudeStreamHandler records PostOutputViolationError", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			IsStream:        true,
			OriginModelName: "claude-sonnet-4-5",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-5"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := ClaudeStreamHandler(c, resp, info)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})

	t.Run("ClaudeResponsesStreamHandler records PostOutputViolationError", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			IsStream:        true,
			OriginModelName: "claude-sonnet-4-5",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-5"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := ClaudeResponsesStreamHandler(c, resp, info)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})
}
