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

func TestModeF_R14_01_OpenAIToClaudeStreamPreservesSplitUsageAndIgnoresZeroFinishUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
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
	info.SetEstimatePromptTokens(10)

	// Chunk 1 carries prompt + cached tokens.
	// Chunk 2 carries finish_reason="stop" with zeroed usage: {} (MUST NOT prematurely terminate!).
	// Chunk 3 carries final completion_tokens=42 (with prompt_tokens=0) so non-zero merge MUST preserve prompt/cached tokens.
	sseBody := strings.Join([]string{
		`data: {"id":"chatcmpl-r14","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}],"usage":{"prompt_tokens":150,"completion_tokens":0,"total_tokens":150,"prompt_tokens_details":{"cached_tokens":50}}}`,
		``,
		`data: {"id":"chatcmpl-r14","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":" Claude"},"finish_reason":"stop"}],"usage":{}}`,
		``,
		`data: {"id":"chatcmpl-r14","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":0,"completion_tokens":42,"total_tokens":192}}`,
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
	assert.Equal(t, 150, usage.PromptTokens)
	assert.Equal(t, 42, usage.CompletionTokens)

	out := rec.Body.String()
	assert.Equal(t, 1, strings.Count(out, "event: message_delta"), "must emit exactly one terminal message_delta; body=%s", out)
	assert.Equal(t, 1, strings.Count(out, "event: message_stop"), "must emit exactly one terminal message_stop")
	deltaIdx := strings.Index(out, "event: message_delta")
	require.NotEqual(t, -1, deltaIdx)
	deltaSection := out[deltaIdx:]
	assert.Contains(t, deltaSection, `"output_tokens":42`, "message_delta must carry real completion tokens from trailing usage chunk")
	assert.Contains(t, deltaSection, `"input_tokens":100`, "message_delta must preserve uncached prompt tokens merged from earlier chunk (150 - 50 cached)")
	assert.Contains(t, deltaSection, `"cache_read_input_tokens":50`, "message_delta must preserve cached tokens merged from earlier chunk")
}

func TestModeF_R14_02_ResponsesCompactionPreservesDetailsAndBillingUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("preserves multimodal/reasoning/cache details and wire BillingUsage", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-4o",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(20)

		body := `{"id":"cmp_r14","object":"response.compaction","output":[],"usage":{"input_tokens":120,"output_tokens":35,"total_tokens":155,"input_tokens_details":{"cached_tokens":40,"audio_tokens":25,"image_tokens":15},"output_tokens_details":{"reasoning_tokens":12,"audio_tokens":8},"billing_usage":{"source":"oai_responses","semantic":"openai","openai_usage":{"input_tokens":120,"output_tokens":35,"total_tokens":155,"input_tokens_details":{"cached_tokens":40,"audio_tokens":25,"image_tokens":15},"output_tokens_details":{"reasoning_tokens":12,"audio_tokens":8}}}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		usage, apiErr := OaiResponsesCompactionHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 120, usage.PromptTokens)
		assert.Equal(t, 35, usage.CompletionTokens)
		assert.Equal(t, 40, usage.PromptTokensDetails.CachedTokens)
		assert.Equal(t, 25, usage.PromptTokensDetails.AudioTokens)
		assert.Equal(t, 15, usage.PromptTokensDetails.ImageTokens)
		assert.Equal(t, 12, usage.CompletionTokenDetails.ReasoningTokens)
		assert.Equal(t, 8, usage.CompletionTokenDetails.AudioTokens)
		require.NotNil(t, usage.BillingUsage)
		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 25, canon.PromptTokensDetails.AudioTokens)
		assert.Equal(t, 12, canon.CompletionTokenDetails.ReasoningTokens)
	})

	t.Run("missing input tokens syncs estimated prompt into wire BillingUsage", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-4o",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"},
		}
		info.SetEstimatePromptTokens(44)

		body := `{"id":"cmp_r14_2","object":"response.compaction","output":[],"usage":{"input_tokens":0,"output_tokens":16,"total_tokens":16,"billing_usage":{"source":"oai_responses","semantic":"openai","openai_usage":{"input_tokens":0,"output_tokens":16,"total_tokens":16}}}}`
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
		usage, apiErr := OaiResponsesCompactionHandler(c, info, resp)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 44, usage.PromptTokens)
		require.NotNil(t, usage.BillingUsage)
		canon, ok := usage.BillingUsage.CanonicalUsage()
		require.True(t, ok)
		assert.Equal(t, 44, canon.PromptTokens)
		assert.Equal(t, 16, canon.CompletionTokens)
	})
}
