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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R24_03_ResponsesToChatStreamHiddenReasoningSettles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("incomplete max_output_tokens hidden reasoning settles without 502 refund", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_r24_1","model":"gpt-5.4","status":"in_progress","output":[]}}`,
			``,
			`event: response.output_item.added`,
			`data: {"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`,
			``,
			`event: response.output_item.done`,
			`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`,
			``,
			`event: response.incomplete`,
			`data: {"type":"response.incomplete","response":{"id":"resp_r24_1","model":"gpt-5.4","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"rs_1","type":"reasoning","summary":[]}],"usage":{"input_tokens":40,"output_tokens":200,"total_tokens":240,"output_tokens_details":{"reasoning_tokens":200}}}}`,
			``,
		}, "\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "gpt-5.4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.4"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 40, usage.PromptTokens)
		assert.Equal(t, 200, usage.CompletionTokens)
	})

	t.Run("completed hidden reasoning settles without 502 refund", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: response.created`,
			`data: {"type":"response.created","response":{"id":"resp_r24_2","model":"gpt-5.4","status":"in_progress","output":[]}}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_r24_2","model":"gpt-5.4","status":"completed","output":[{"id":"rs_2","type":"reasoning","summary":[]}],"usage":{"input_tokens":30,"output_tokens":150,"total_tokens":180,"output_tokens_details":{"reasoning_tokens":150}}}}`,
			``,
		}, "\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "gpt-5.4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.4"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 150, usage.CompletionTokens)
	})

	t.Run("truly empty completed stream without reasoning still returns EmptyResponse", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"id":"resp_r24_empty","model":"gpt-5.4","status":"completed","output":[],"usage":{"input_tokens":20,"output_tokens":0,"total_tokens":20}}}`,
			``,
		}, "\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "gpt-5.4",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-5.4"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
	})
}

func TestModeF_R24_04_ChatToResponsesStreamHiddenReasoningSettles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("length finish_reason with reasoning_tokens settles cleanly", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`data: {"id":"chatcmpl_r24","object":"chat.completion.chunk","created":1700000000,"model":"o3-mini","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			``,
			`data: {"id":"chatcmpl_r24","object":"chat.completion.chunk","created":1700000000,"model":"o3-mini","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
			``,
			`data: {"id":"chatcmpl_r24","object":"chat.completion.chunk","created":1700000000,"model":"o3-mini","choices":[],"usage":{"prompt_tokens":50,"completion_tokens":200,"total_tokens":250,"completion_tokens_details":{"reasoning_tokens":200}}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeResponses,
			RelayFormat:     types.RelayFormatOpenAIResponses,
			IsStream:        true,
			OriginModelName: "o3-mini",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "o3-mini"},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)
		assert.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 50, usage.PromptTokens)
		assert.Equal(t, 200, usage.CompletionTokens)
		assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	})

	t.Run("length finish_reason without reasoning_tokens still returns EmptyResponse", func(t *testing.T) {
		sseBody := strings.Join([]string{
			`data: {"id":"chatcmpl_r24_empty","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"length"}]}`,
			``,
			`data: {"id":"chatcmpl_r24_empty","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":50,"completion_tokens":0,"total_tokens":50}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")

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
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
	})
}
