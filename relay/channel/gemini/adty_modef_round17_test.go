package gemini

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

func TestModeF_R17_03_GeminiPostOutputStreamViolationRecorded(t *testing.T) {
	gin.SetMode(gin.TestMode)

	sseBody := strings.Join([]string{
		`data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"partial gemini output"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":4,"totalTokenCount":12}}`,
		``,
		`data: {"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Failed check: SAFETY_CHECK_TYPE_CSAM"}}`,
		``,
	}, "\n")

	t.Run("GeminiChatStreamHandler records PostOutputViolationError", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "gemini-2.5-flash",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-2.5-flash"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := GeminiChatStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})

	t.Run("GeminiResponsesStreamHandler records PostOutputViolationError", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			IsStream:        true,
			OriginModelName: "gemini-2.5-flash",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-2.5-flash"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := GeminiResponsesStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.PostOutputViolationError)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, info.PostOutputViolationError.GetErrorCode())
	})
}
