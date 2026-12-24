package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestURLUsesOnlyChannelOrigin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
		format types.RelayFormat
		body   dto.Request
		want   string
	}{
		{
			name:   "channel test",
			target: "http://channel-test.local/v1/chat/completions",
			format: types.RelayFormatOpenAI,
			body:   &dto.GeneralOpenAIRequest{},
			want:   "https://upstream.example/v1/chat/completions",
		},
		{
			name:   "absolute responses request",
			target: "https://gateway.example/v1/responses?key=sk-platform&tag=a%20b&tag=c",
			format: types.RelayFormatOpenAIResponses,
			body:   &dto.OpenAIResponsesRequest{},
			want:   "https://upstream.example/v1/responses?tag=a%20b&tag=c",
		},
		{
			name:   "relative request",
			target: "/v1/responses?stream=true",
			format: types.RelayFormatOpenAIResponses,
			body:   &dto.OpenAIResponsesRequest{},
			want:   "https://upstream.example/v1/responses?stream=true",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, tc.target, nil)
			info, err := relaycommon.GenRelayInfo(ctx, tc.format, tc.body, nil)
			require.NoError(t, err)
			info.ChannelMeta = &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://upstream.example"}
			got, err := (&Adaptor{}).GetRequestURL(info)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestZhipuCustomEndpointAndKey(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	for _, tc := range []struct{ base, want string }{
		{"", "https://open.bigmodel.cn/api/paas/v4/chat/completions"},
		{"https://example.test", "https://example.test/v1/chat/completions"},
		{"https://example.test/proxy/v1/", "https://example.test/proxy/v1/chat/completions"},
	} {
		info := &relaycommon.RelayInfo{
			ChannelMeta:    &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeZhipu, ChannelBaseUrl: tc.base, ApiKey: "local-test-key"},
			RequestURLPath: ctx.Request.URL.Path,
		}
		adapter := &Adaptor{}
		got, err := adapter.GetRequestURL(info)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got)
		headers := make(http.Header)
		require.NoError(t, adapter.SetupRequestHeader(ctx, &headers, info))
		assert.Equal(t, "Bearer local-test-key", headers.Get("Authorization"))
	}
}

func TestBufferedResponsesRequiresProtocolTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, handler := range []struct {
		name   string
		format types.RelayFormat
		run    func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
	}{
		{"native", types.RelayFormatOpenAIResponses, OaiResponsesBufferedStreamHandler},
		{"chat", types.RelayFormatOpenAI, OaiResponsesToChatBufferedStreamHandler},
	} {
		for _, end := range []struct{ name, frame string }{{"EOF", ""}, {"DONE", "data: [DONE]\n\n"}} {
			for _, output := range []struct{ name, frame string }{
				{"text", `data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"truncated text"}`},
				{"tool", `data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"lookup","arguments":""}}` + "\n\n" + `data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"partial\":"}`},
			} {
				t.Run(handler.name+"/"+end.name+"/"+output.name, func(t *testing.T) {
					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					info := &relaycommon.RelayInfo{RelayFormat: handler.format, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}, IsChannelTest: true}
					resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(output.frame + "\n\n" + end.frame))}
					usage, apiErr := handler.run(c, info, resp)
					require.NotNil(t, apiErr, "transport EOF or [DONE] cannot certify a Responses completion")
					assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
					assert.Equal(t, "failed", info.StreamStatus.ResponseOutcome(), "missing terminal must not publish a healthy outcome")
					assert.Nil(t, usage)
					assert.Empty(t, w.Body.String(), "no incomplete output was delivered as successful JSON")
				})
			}
		}
	}
}

func TestBufferedResponsesPreservesExplicitTerminal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, status := range []string{"completed", "incomplete", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}, IsChannelTest: true}
			body := `data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"delivered text"}` + "\n\n" +
				`data: {"type":"response.` + status + `","response":{"id":"resp_1","model":"gpt-4o","status":"` + status + `","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3},"output":[]}}` + "\n\n"
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
			usage, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 3, usage.TotalTokens)
			assert.Contains(t, w.Body.String(), `"status":"`+status+`"`)
			assert.Contains(t, w.Body.String(), "delivered text")
		})
	}
}

func TestThinkingToContentKeepsEachChoiceIndependent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
	info.ChannelSetting.ThinkingToContent = true
	(&Adaptor{}).Init(info)
	for _, raw := range []string{
		`{"id":"c1","choices":[{"index":0,"delta":{"reasoning_content":"A","content":"answer0"}},{"index":1,"delta":{"reasoning_content":"B"}}]}`,
		`{"id":"c1","choices":[{"index":1,"delta":{"reasoning_content":"C"}},{"index":0,"delta":{"content":"more0"}},{"index":2,"delta":{"content":"plain"}}]}`,
		`{"id":"c1","choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}`,
	} {
		var frame dto.ChatCompletionsStreamResponse
		require.NoError(t, common.Unmarshal([]byte(raw), &frame))
		before, err := common.Marshal(frame)
		require.NoError(t, err)
		require.NoError(t, HandleStreamResponse(c, info, raw, &frame, false, true))
		after, err := common.Marshal(frame)
		require.NoError(t, err)
		assert.Equal(t, string(before), string(after), "formatting cannot mutate the upstream frame used for usage")
	}
	contents := map[int]string{}
	for line := range strings.SplitSeq(w.Body.String(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var frame dto.ChatCompletionsStreamResponse
		require.NoError(t, common.Unmarshal([]byte(data), &frame))
		for _, choice := range frame.Choices {
			contents[choice.Index] += choice.Delta.GetContentString()
			assert.Empty(t, choice.Delta.GetReasoningContent())
		}
	}
	assert.Equal(t, "<think>\nA\n</think>\nanswer0more0", contents[0])
	assert.Equal(t, "<think>\nBC\n</think>\n", contents[1])
	assert.Equal(t, "plain", contents[2])
}

func TestOaiStreamHandlerSingleParsePassthroughAndHiddenUsageChunk(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	sseBody := strings.Join([]string{
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"hello","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}}],"custom_passthrough":true}`,
		``,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sseBody)),
	}
	info := &relaycommon.RelayInfo{
		RelayMode:          relayconstant.RelayModeChatCompletions,
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		ShouldIncludeUsage: false,
		StreamStatus:       relaycommon.NewStreamStatus(),
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-4o",
		},
	}

	usage, apiErr := OaiStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 11, usage.PromptTokens)
	assert.Equal(t, 7, usage.CompletionTokens)
	assert.Equal(t, 18, usage.TotalTokens)

	// Verbatim passthrough keeps unknown upstream fields while hiding gateway-only usage chunk.
	out := w.Body.String()
	assert.Contains(t, out, `"custom_passthrough":true`)
	assert.NotContains(t, out, `"prompt_tokens":11`)
	assert.Contains(t, out, "data: [DONE]")
}

func TestOpenAIImageStreamHandlerSingleParseEventAndErrorDetection(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("emits event header from parsed type and counts completed images", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

		sseBody := strings.Join([]string{
			`data: {"type":"image_generation.partial_image","b64_json":"AAAA"}`,
			``,
			`data: {"type":"image_generation.completed","b64_json":"BBBB","usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}`,
			``,
			`data: [DONE]`,
			``,
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		info := &relaycommon.RelayInfo{
			RelayMode:     relayconstant.RelayModeImagesGenerations,
			RelayFormat:   types.RelayFormatOpenAIImage,
			IsStream:      true,
			IsChannelTest: true,
			StreamStatus:  relaycommon.NewStreamStatus(),
			ChannelMeta:   &relaycommon.ChannelMeta{UpstreamModelName: "gpt-image-1"},
		}
		usage, apiErr := OpenaiImageStreamHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 30, usage.TotalTokens)
		out := w.Body.String()
		assert.Contains(t, out, "event: image_generation.partial_image\n")
		assert.Contains(t, out, "event: image_generation.completed\n")
	})

	t.Run("stops on initial error event before writing payload", func(t *testing.T) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

		sseBody := "data: {\"type\":\"error\",\"error\":{\"message\":\"upstream boom\",\"type\":\"server_error\"}}\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		info := &relaycommon.RelayInfo{
			RelayMode:     relayconstant.RelayModeImagesGenerations,
			RelayFormat:   types.RelayFormatOpenAIImage,
			IsStream:      true,
			IsChannelTest: true,
			StreamStatus:  relaycommon.NewStreamStatus(),
			ChannelMeta:   &relaycommon.ChannelMeta{UpstreamModelName: "gpt-image-1"},
		}
		_, apiErr := OpenaiImageStreamHandler(c, info, resp)
		require.NotNil(t, apiErr)
		assert.Contains(t, apiErr.Error(), "upstream boom")
	})
}

func TestChatTrafficRequiresAllChoices(t *testing.T) {
	for _, tc := range []struct {
		name              string
		frames            []string
		requested         int
		completed, output bool
	}{
		{"audio metadata", []string{`{"index":0,"delta":{"audio":{"id":"a"}},"finish_reason":"stop"}`}, 1, true, false},
		{"audio data", []string{`{"index":0,"delta":{"audio":{"data":"AAAA"}},"finish_reason":"stop"}`}, 1, true, true},
		{"legacy function", []string{`{"index":0,"delta":{"function_call":{"name":"lookup"}},"finish_reason":"function_call"}`}, 1, true, true},
		{"refusal with content", []string{`{"index":0,"delta":{"refusal":"declined","content":"declined"},"finish_reason":"stop"}`}, 1, true, false},
		{"null refusal", []string{`{"index":0,"delta":{"refusal":null,"content":"refusal"},"finish_reason":"stop"}`}, 1, true, true},
		{"role only", []string{`{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"stop"}`}, 1, true, false},
		{"requested but absent", []string{`{"index":0,"delta":{"content":"one"},"finish_reason":"stop"}`}, 2, false, true},
		{"later choice unfinished", []string{`{"index":0,"delta":{"role":"assistant"},"finish_reason":"stop"}`, `{"index":1,"delta":{"reasoning_content":"thinking"}}`}, 1, false, true},
		{"empty second candidate", []string{`{"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}`, `{"index":1,"delta":{},"finish_reason":"stop"}`}, 2, false, true},
		{"both finished", []string{`{"index":1,"delta":{"tool_calls":[{"function":{"name":"lookup"}}]}}`, `{"index":0,"delta":{"content":"hi"},"finish_reason":"stop"}`, `{"index":1,"delta":{},"finish_reason":"tool_calls"}`}, 2, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{
				Request: &dto.GeneralOpenAIRequest{N: &tc.requested}, IsStream: true,
				RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
			}
			var body strings.Builder
			for _, choice := range tc.frames {
				body.WriteString(`data: {"choices":[` + choice + `]}` + "\n\n")
			}
			body.WriteString(`data: {"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}` + "\n\ndata: [DONE]\n\n")
			usage, apiErr := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body.String()))})
			if !tc.output && !info.PerformanceBusinessRejection {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
				assert.Nil(t, usage)
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 10, usage.TotalTokens)
			assert.Equal(t, tc.completed, info.StreamStatus.OutcomeSnapshot().Response == relaycommon.ResponseOutcomeCompleted)
			assert.Equal(t, tc.output, !info.TrafficFirstOutputTime.IsZero())
		})
	}
}

func TestHTTPChatTrafficRequiresCandidate(t *testing.T) {
	for _, tc := range []struct {
		mode   int
		body   string
		failed bool
	}{
		{relayconstant.RelayModeChatCompletions, `{"choices":[],"usage":{"prompt_tokens":4,"total_tokens":4}}`, true},
		{relayconstant.RelayModeChatCompletions, `{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":4,"total_tokens":4}}`, false},
		{relayconstant.RelayModeEmbeddings, `{"data":[{"embedding":[0.5]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`, false},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{RelayMode: tc.mode, RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
		usage, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
		if tc.failed {
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
			continue
		}
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 4, usage.PromptTokens)
		assert.JSONEq(t, tc.body, w.Body.String())
		assert.Equal(t, tc.failed, info.StreamStatus.ResponseFailed(), tc.body)
	}
}

func TestResponsesTrafficJSONTerminal(t *testing.T) {
	for _, tc := range []struct {
		status  string
		outcome relaycommon.ResponseOutcome
	}{
		{"failed", relaycommon.ResponseOutcomeFailed},
		{"cancelled", relaycommon.ResponseOutcomeCancelled},
		{"canceled", relaycommon.ResponseOutcomeCancelled},
		{"incomplete", relaycommon.ResponseOutcomeIncomplete},
	} {
		t.Run(tc.status, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			body := `{"status":"` + tc.status + `","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}`
			usage, apiErr := OaiResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			if tc.status == "failed" {
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Empty(t, w.Body.String())
				assert.True(t, info.StreamStatus.ResponseFailed())
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 5, usage.TotalTokens)
			assert.Contains(t, w.Body.String(), `"status":"`+tc.status+`"`)
			outcome := info.StreamStatus.OutcomeSnapshot()
			assert.Equal(t, tc.outcome, outcome.Response)
			if tc.status == "incomplete" {
				assert.Equal(t, "max_output_tokens", outcome.IncompleteReason)
			}
		})
	}
}

func TestTrafficMetadataAndPartialOutput(t *testing.T) {
	const created = `data: {"type":"response.created","response":{"status":"in_progress"}}` + "\n\n"
	const audio = `data: {"type":"speech.audio.delta","audio":"AAAA"}` + "\n\n"
	const image = `data: {"type":"image_generation.completed","b64_json":"AAAA"}` + "\n\n"
	for _, tc := range []struct {
		name    string
		handler func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
		body    string
		output  bool
		outcome relaycommon.ResponseOutcome
		code    string
	}{
		{"response metadata", OaiResponsesStreamHandler, created + `data: {"type":"response.completed","response":{"status":"completed"}}`, false, relaycommon.ResponseOutcomeCompleted, ""},
		{"refusal delta", OaiResponsesStreamHandler, created + `data: {"type":"response.refusal.delta","delta":"declined"}` + "\n\n" + `data: {"type":"response.completed","response":{"status":"completed"}}`, false, relaycommon.ResponseOutcomeCompleted, ""},
		{"response text", OaiResponsesStreamHandler, created + `data: {"type":"response.output_text.delta","delta":"x"}` + "\n\n" + `data: {"type":"response.completed","response":{"status":"completed"}}`, true, relaycommon.ResponseOutcomeCompleted, ""},
		{"image refusal with top-level code", OpenaiImageStreamHandler, image + `data: {"type":"error","code":"content_filter","message":"blocked"}`, true, relaycommon.ResponseOutcomeFailed, "content_filter"},
		{"image policy refusal after output", OpenaiImageStreamHandler, image + `data: {"type":"error","error":{"message":"rejected","type":"invalid_request_error","code":"content_policy_violation"}}`, true, relaycommon.ResponseOutcomeFailed, "content_policy_violation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body + "\n\n"))}
			_, apiErr := tc.handler(c, info, resp)
			if tc.name == "response metadata" {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
				assert.Zero(t, info.TrafficFirstOutputTime)
				return
			}
			require.Nil(t, apiErr)
			status := info.StreamStatus.OutcomeSnapshot()
			assert.Equal(t, tc.outcome, status.Response)
			assert.Equal(t, tc.code, status.ErrorCode)
			assert.Equal(t, tc.output, !info.TrafficFirstOutputTime.IsZero())
		})
	}
	for _, tc := range []struct {
		name, tail string
		outcome    relaycommon.ResponseOutcome
	}{
		{"audio EOF", "", relaycommon.ResponseOutcomeFailed},
		{"audio terminal", `data: {"type":"speech.audio.done","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`, relaycommon.ResponseOutcomeCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{}}
			info.SetEstimatePromptTokens(2)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(audio + tc.tail + "\n\n"))}
			usage, apiErr := OpenaiTTSHandler(c, resp, info)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 2, usage.PromptTokens)
			assert.Equal(t, tc.outcome, info.StreamStatus.OutcomeSnapshot().Response)
			assert.NotZero(t, info.TrafficFirstOutputTime)
		})
	}
}
