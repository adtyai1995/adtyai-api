package relay

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/aws"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/vertex"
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
}

func TestGeminiAndVertexOutboundImageCount(t *testing.T) {
	// P1-1: Gemini and Vertex Imagen default sampleCount=4 when omitted on predict bodies.
	for _, tc := range []struct {
		name    string
		body    string
		wantNil bool
		want    uint
		wantErr bool
	}{
		{name: "imagen predict defaults to 4", body: `{"instances":[{"prompt":"cat"}]}`, want: 4},
		{name: "imagen predict explicit sampleCount=2", body: `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":2}}`, want: 2},
		{name: "imagen predict explicit sample_count=3", body: `{"instances":[{"prompt":"cat"}],"parameters":{"sample_count":3}}`, want: 3},
		{name: "imagen predict negative sampleCount rejected", body: `{"instances":[{"prompt":"cat"}],"parameters":{"sampleCount":-1}}`, wantErr: true},
		{name: "non-predict body returns nil (fallback)", body: `{"contents":[{"parts":[{"text":"cat"}]}]}`, wantNil: true},
	} {
		for _, adaptorName := range []string{"gemini", "vertex"} {
			t.Run(adaptorName+"/"+tc.name, func(t *testing.T) {
				var (
					got *uint
					err error
				)
				if adaptorName == "gemini" {
					got, err = (&gemini.Adaptor{}).OutboundImageCount([]byte(tc.body))
				} else {
					got, err = (&vertex.Adaptor{}).OutboundImageCount([]byte(tc.body))
				}
				if tc.wantErr {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				if tc.wantNil {
					assert.Nil(t, got)
					return
				}
				require.NotNil(t, got)
				assert.Equal(t, tc.want, *got)
			})
		}
	}
}

func TestApplyHeaderOverrideBlocksHostAndHopByHop(t *testing.T) {
	// P1-2: unified relaycommon.ApplyHeaderOverride blocks Host injection and Connection-nominated hop-by-hop headers.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	c.Request.Header.Set("Connection", "X-Custom-Secret")
	c.Request.Header.Set("X-Custom-Secret", "drop-me")
	c.Request.Header.Set("X-Trace", "ok-trace")

	info := &relaycommon.RelayInfo{
		ChannelMeta:               &relaycommon.ChannelMeta{},
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"Host":            "evil.example.com",
			"X-Custom-Secret": "override-hop",
			"X-Allowed":       "hello",
		},
	}

	req := httptest.NewRequest(http.MethodPost, "https://upstream.example.com/mj/submit/imagine", nil)
	origHost := req.Host
	require.NoError(t, relaycommon.ApplyHeaderOverride(info, c, req))
	assert.Equal(t, origHost, req.Host, "req.Host must never be overwritten")
	assert.Empty(t, req.Header.Get("Host"))
	assert.Empty(t, req.Header.Get("X-Custom-Secret"))
	assert.Equal(t, "hello", req.Header.Get("X-Allowed"))
}

func TestClaudeChunkDataNoExtraTrailingNewline(t *testing.T) {
	// P1-8 (PR #8474): ClaudeChunkData must not append an extra trailing newline before CustomEvent's framing.
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	err := helper.ClaudeChunkData(c, dto.ClaudeResponse{Type: "ping"}, `{"type":"ping"}`)
	require.NoError(t, err)
	body := rec.Body.String()
	assert.Contains(t, body, "event: ping\n")
	assert.Contains(t, body, `data: {"type":"ping"}`+"\n\n")
	assert.NotContains(t, body, `data: {"type":"ping"}`+"\n\n\n")
}
