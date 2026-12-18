package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R13_04_ResponsesHandlersPatchPromptInBillingUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("OaiResponsesHandler patches prompt in wire BillingUsage", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-4o",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(42)

		body := `{"id":"resp_r13","object":"response","status":"completed","model":"gpt-4o","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello!"}]}],"usage":{"input_tokens":0,"output_tokens":15,"total_tokens":15,"billing_usage":{"source":"oai_responses","semantic":"openai","openai_usage":{"input_tokens":0,"output_tokens":15,"total_tokens":15}}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		usage, apiErr := OaiResponsesHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 42, usage.PromptTokens)
		assert.Equal(t, 15, usage.CompletionTokens)
		require.NotNil(t, usage.BillingUsage)
		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 42, canon.PromptTokens)
		assert.Equal(t, 15, canon.CompletionTokens)
	})

	t.Run("ResponsesUsageAccumulator Finish patches prompt in wire BillingUsage", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-4o",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(37)
		acc := service.NewResponsesUsageAccumulator(info)
		acc.Observe(&dto.ResponsesStreamResponse{
			Type: "response.completed",
			Response: &dto.OpenAIResponsesResponse{
				Status: json.RawMessage(`"completed"`),
				Usage: &dto.Usage{
					InputTokens:  0,
					OutputTokens: 19,
					TotalTokens:  19,
					BillingUsage: dto.NewOpenAIResponsesBillingUsage(&dto.Usage{
						InputTokens:  0,
						OutputTokens: 19,
						TotalTokens:  19,
					}),
				},
			},
		}, nil)
		usage := acc.Finish()
		require.NotNil(t, usage)
		assert.Equal(t, 37, usage.PromptTokens)
		assert.Equal(t, 19, usage.CompletionTokens)
		require.NotNil(t, usage.BillingUsage)
		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 37, canon.PromptTokens)
		assert.Equal(t, 19, canon.CompletionTokens)
	})
}

func TestModeF_R13_05_PartialUsageCompletionOnOpenAIHandlers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("OaiStreamHandler estimates missing completion when upstream reports prompt only", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			IsStream:        true,
			OriginModelName: "gpt-4o",
			StreamStatus:    relaycommon.NewStreamStatus(),
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(50)

		sseBody := strings.Join([]string{
			`data: {"id":"chatcmpl-r13","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"A detailed assistant response with multiple words."},"finish_reason":null}],"usage":{"prompt_tokens":120,"completion_tokens":0,"total_tokens":120}}`,
			``,
			`data: {"id":"chatcmpl-r13","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		usage, apiErr := OaiStreamHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 120, usage.PromptTokens)
		assert.Greater(t, usage.CompletionTokens, 0, "partial prompt-only stream usage must estimate missing completion tokens")
		if usage.BillingUsage != nil {
			canon, ok := usage.BillingUsage.CanonicalUsage()
			require.True(t, ok)
			assert.Equal(t, 120, canon.PromptTokens)
			assert.Equal(t, usage.CompletionTokens, canon.CompletionTokens)
		}
	})

	t.Run("OpenaiHandler estimates missing completion when prompt is reported", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-4o",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(50)

		body := `{"id":"chatcmpl-r13-ns","object":"chat.completion","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"Non-stream response body with real tokens."},"finish_reason":"stop"}],"usage":{"prompt_tokens":200,"completion_tokens":0,"total_tokens":200}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		usage, apiErr := OpenaiHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 200, usage.PromptTokens)
		assert.Greater(t, usage.CompletionTokens, 0)
		if usage.BillingUsage != nil {
			canon, ok := usage.BillingUsage.CanonicalUsage()
			require.True(t, ok)
			assert.Equal(t, 200, canon.PromptTokens)
			assert.Equal(t, usage.CompletionTokens, canon.CompletionTokens)
		}
	})
}

func TestModeF_R13_06_OpenAIChatToClaudeStreamEmitsMessageStartFirst(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name    string
		sseBody string
	}{
		{
			name: "multi_chunk_stream",
			sseBody: strings.Join([]string{
				`data: {"id":"chatcmpl-c1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
				``,
				`data: {"id":"chatcmpl-c1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"Hello"},"finish_reason":null}]}`,
				``,
				`data: {"id":"chatcmpl-c1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":"stop"}]}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n"),
		},
		{
			name: "single_chunk_stream",
			sseBody: strings.Join([]string{
				`data: {"id":"chatcmpl-c2","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Single frame reply"},"finish_reason":"stop"}]}`,
				``,
				`data: [DONE]`,
				``,
			}, "\n"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{
				RelayMode:       relayconstant.RelayModeUnknown,
				RelayFormat:     types.RelayFormatClaude,
				IsStream:        true,
				OriginModelName: "gpt-4o",
				StreamStatus:    relaycommon.NewStreamStatus(),
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
			}
			info.SetEstimatePromptTokens(12)

			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(tc.sseBody)),
			}
			_, apiErr := OaiStreamHandler(c, info, resp)
			require.Nil(t, apiErr)

			out := rec.Body.String()
			startIdx := strings.Index(out, "event: message_start")
			blockIdx := strings.Index(out, "event: content_block_start")
			stopIdx := strings.Index(out, "event: message_stop")
			require.NotEqual(t, -1, startIdx, "message_start must be emitted; body=%s", out)
			require.NotEqual(t, -1, blockIdx, "content_block_start must be emitted; body=%s", out)
			require.NotEqual(t, -1, stopIdx, "message_stop must be emitted; body=%s", out)
			assert.Less(t, startIdx, blockIdx, "message_start MUST precede content_block_start")
			assert.Equal(t, 1, strings.Count(out, "event: message_start"), "message_start must be emitted exactly once")
		})
	}
}

func TestModeF_R13_08_ResponsesToGeminiStreamEmitsRealUsageMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:streamGenerateContent", nil)

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeGemini,
		RelayFormat:     types.RelayFormatGemini,
		IsStream:        true,
		OriginModelName: "gpt-4o",
		StreamStatus:    relaycommon.NewStreamStatus(),
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
	}
	info.SetEstimatePromptTokens(10)

	sseBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_g13","object":"response","status":"in_progress","model":"gpt-4o"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"Hello Gemini client"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_g13","object":"response","status":"completed","model":"gpt-4o","usage":{"input_tokens":123,"output_tokens":45,"total_tokens":168}}}`,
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
	assert.Equal(t, 123, usage.PromptTokens)
	assert.Equal(t, 45, usage.CompletionTokens)

	out := rec.Body.String()
	assert.Contains(t, out, `"promptTokenCount":123`, "Gemini client must receive real upstream promptTokenCount")
	assert.Contains(t, out, `"candidatesTokenCount":45`, "Gemini client must receive real upstream candidatesTokenCount")
}
