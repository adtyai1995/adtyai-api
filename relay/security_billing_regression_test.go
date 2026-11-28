package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/aws"
	"github.com/QuantumNous/new-api/relay/channel/coze"
	"github.com/QuantumNous/new-api/relay/channel/dify"
	"github.com/QuantumNous/new-api/relay/channel/jimeng"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveOutboundImageCount(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		fallback int
		want     int
		wantErr  bool
	}{
		{name: "top-level n", body: `{"prompt":"cat","n":4}`, fallback: 1, want: 4},
		{name: "top-level n zero defaults to 1", body: `{"prompt":"cat","n":0}`, fallback: 1, want: 1},
		{name: "top-level n negative rejected", body: `{"prompt":"cat","n":-1}`, fallback: 1, wantErr: true},
		{name: "top-level n over max rejected", body: `{"prompt":"cat","n":129}`, fallback: 1, wantErr: true},
		{name: "top-level n uint64 overflow rejected", body: `{"prompt":"cat","n":18446744073686646784}`, fallback: 1, wantErr: true},
		{name: "parameters.n", body: `{"parameters":{"n":3}}`, fallback: 1, want: 3},
		{name: "parameters.n zero rejected", body: `{"parameters":{"n":0}}`, fallback: 1, wantErr: true},
		{name: "parameters.n over max rejected", body: `{"parameters":{"n":200}}`, fallback: 1, wantErr: true},
		{name: "siliconflow batch_size", body: `{"prompt":"cat","batch_size":6}`, fallback: 1, want: 6},
		{name: "siliconflow batch_size negative rejected", body: `{"prompt":"cat","batch_size":-2}`, fallback: 1, wantErr: true},
		{name: "siliconflow batch_size over max rejected", body: `{"prompt":"cat","batch_size":129}`, fallback: 1, wantErr: true},
		{name: "replicate input.num_outputs", body: `{"input":{"prompt":"cat","num_outputs":5}}`, fallback: 1, want: 5},
		{name: "replicate input.num_outputs zero rejected", body: `{"input":{"num_outputs":0}}`, fallback: 1, wantErr: true},
		{name: "replicate input.num_outputs over max rejected", body: `{"input":{"num_outputs":150}}`, fallback: 1, wantErr: true},
		{name: "gemini parameters.sampleCount", body: `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":4}}`, fallback: 1, want: 4},
		{name: "gemini parameters.sampleCount negative rejected", body: `{"parameters":{"sampleCount":-1}}`, fallback: 1, wantErr: true},
		{name: "gemini parameters.sample_count snake_case", body: `{"parameters":{"sample_count":7}}`, fallback: 1, want: 7},
		{name: "passthrough max across n and batch_size", body: `{"n":1,"batch_size":8}`, fallback: 1, want: 8},
		{name: "passthrough max across n and sampleCount", body: `{"n":1,"parameters":{"sampleCount":5}}`, fallback: 1, want: 5},
		{name: "passthrough max across n and num_outputs", body: `{"n":1,"input":{"num_outputs":6}}`, fallback: 1, want: 6},
		{name: "non-object input ignored safely", body: `{"input":"prompt string","n":2}`, fallback: 1, want: 2},
		{name: "no count field falls back", body: `{"prompt":"cat"}`, fallback: 3, want: 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveOutboundImageCount([]byte(tc.body), tc.fallback)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestResolveMultipartImageCount(t *testing.T) {
	got, err := resolveMultipartImageCount(url.Values{"batch_size": {"4"}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 4, got)

	got, err = resolveMultipartImageCount(url.Values{"parameters": {`{"sampleCount":3}`}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, got)

	got, err = resolveMultipartImageCount(url.Values{"input": {`{"num_outputs":5}`}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 5, got)

	_, err = resolveMultipartImageCount(url.Values{"batch_size": {"200"}}, 1)
	require.Error(t, err)

	_, err = resolveMultipartImageCount(url.Values{"parameters": {`{invalid`}}, 1)
	require.Error(t, err)
}

func TestGetAndValidateGeminiRequestBounds(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(body string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", bytes.NewReader([]byte(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		return c
	}

	t.Run("accepts valid snake_case generation_config", func(t *testing.T) {
		req, err := helper.GetAndValidateGeminiRequest(makeCtx(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generation_config":{"max_output_tokens":1024,"candidate_count":4}}`))
		require.NoError(t, err)
		require.NotNil(t, req.GenerationConfig.CandidateCount)
		assert.Equal(t, 4, *req.GenerationConfig.CandidateCount)
	})

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "candidateCount zero", body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"candidateCount":0}}`},
		{name: "candidateCount over limit", body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"candidateCount":9}}`},
		{name: "snake_case candidate_count over limit", body: `{"contents":[{"parts":[{"text":"hi"}]}],"generation_config":{"candidate_count":9}}`},
		{name: "batch requests candidateCount over limit", body: `{"requests":[{"contents":[{"parts":[{"text":"a"}]}]},{"contents":[{"parts":[{"text":"b"}]}],"generationConfig":{"candidateCount":9}}]}`},
		{name: "batch requests snake_case max_output_tokens over limit", body: `{"requests":[{"contents":[{"parts":[{"text":"a"}]}],"generation_config":{"max_output_tokens":2000000000}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := helper.GetAndValidateGeminiRequest(makeCtx(tc.body))
			require.Error(t, err)
		})
	}
}

func TestChannelProtectionsAndZeroValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("Authorization", "Bearer sk-gateway")
	c.Request.Header.Set("X-Api-Key", "sk-ant")
	c.Request.Header.Set("X-Goog-Api-Key", "goog-key")
	c.Request.Header.Set("Cookie", "sid=1")
	c.Request.Header.Set("Mj-Api-Secret", "mj-secret")
	c.Request.Header.Set("Sec-WebSocket-Protocol", "realtime, openai-insecure-api-key.sk-1")
	c.Request.Header.Set("Proxy-Authorization", "Basic abc")
	c.Request.Header.Set("X-Trace-Id", "trace-123")

	t.Run("header passthrough skips sensitive auth and ws protocol headers", func(t *testing.T) {
		info := &relaycommon.RelayInfo{
			ChannelMeta:               &relaycommon.ChannelMeta{},
			UseRuntimeHeadersOverride: true,
			RuntimeHeadersOverride:    map[string]any{"*": ""},
		}
		resolved, err := channel.ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"x-trace-id": "trace-123"}, resolved)
	})

	t.Run("aws rerank not implemented and nova preserves zero temperature", func(t *testing.T) {
		adaptor := &aws.Adaptor{}
		_, err := adaptor.ConvertRerankRequest(c, 0, dto.RerankRequest{})
		require.EqualError(t, err, "not implemented")

		converted, err := adaptor.ConvertOpenAIRequest(c, &relaycommon.RelayInfo{}, &dto.GeneralOpenAIRequest{
			Model:       "amazon.nova-pro-v1:0",
			Messages:    []dto.Message{{Role: "user", Content: "hi"}},
			Temperature: common.GetPointer(0.0),
		})
		require.NoError(t, err)
		encoded, err := common.Marshal(converted)
		require.NoError(t, err)
		assert.Contains(t, string(encoded), `"temperature":0`)
	})

	t.Run("jimeng preserves explicit false booleans and zero seed", func(t *testing.T) {
		adaptor := &jimeng.Adaptor{}
		converted, err := adaptor.ConvertImageRequest(c, &relaycommon.RelayInfo{}, dto.ImageRequest{
			Model:       "jimeng",
			Prompt:      "cat",
			ExtraFields: json.RawMessage(`{"use_pre_llm":false,"use_sr":false,"return_url":false,"seed":0}`),
		})
		require.NoError(t, err)
		encoded, err := common.Marshal(converted)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, common.Unmarshal(encoded, &decoded))
		assert.Equal(t, false, decoded["use_pre_llm"])
		assert.Equal(t, false, decoded["use_sr"])
		assert.Equal(t, false, decoded["return_url"])
		assert.Equal(t, float64(0), decoded["seed"])
	})

	t.Run("coze and dify encode default user as valid JSON", func(t *testing.T) {
		req := &dto.GeneralOpenAIRequest{
			Model:    "bot",
			Messages: []dto.Message{{Role: "user", Content: "hi"}},
		}
		cozeConverted, err := (&coze.Adaptor{}).ConvertOpenAIRequest(c, &relaycommon.RelayInfo{}, req)
		require.NoError(t, err)
		cozeBytes, err := common.Marshal(cozeConverted)
		require.NoError(t, err)
		var cozePayload map[string]any
		require.NoError(t, common.Unmarshal(cozeBytes, &cozePayload))
		assert.NotEmpty(t, cozePayload["user_id"])

		difyConverted, err := (&dify.Adaptor{}).ConvertOpenAIRequest(c, &relaycommon.RelayInfo{}, req)
		require.NoError(t, err)
		difyBytes, err := common.Marshal(difyConverted)
		require.NoError(t, err)
		var difyPayload map[string]any
		require.NoError(t, common.Unmarshal(difyBytes, &difyPayload))
		assert.NotEmpty(t, difyPayload["user"])
	})
}
