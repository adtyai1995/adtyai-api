package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
