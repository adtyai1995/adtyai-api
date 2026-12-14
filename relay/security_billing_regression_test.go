package relay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/aws"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/minimax"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	"github.com/QuantumNous/new-api/relay/channel/vertex"
	"github.com/QuantumNous/new-api/relay/channel/volcengine"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/common_handler"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRerankResponseKeepsDisjointBillingTokenBuckets(t *testing.T) {
	for _, tc := range []struct {
		name, body                string
		prompt, completion, total int
	}{
		{"complete_usage", `{"usage":{"prompt_tokens":80,"completion_tokens":20,"total_tokens":100}}`, 80, 20, 100},
		{"only_total", `{"usage":{"total_tokens":100}}`, 100, 0, 100},
		{"only_prompt", `{"usage":{"prompt_tokens":80}}`, 80, 0, 80},
		{"missing_total", `{"usage":{"prompt_tokens":80,"completion_tokens":20}}`, 80, 20, 100},
		{"no_usage", `{"results":[]}`, 60, 0, 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/rerank", nil)
			info := &relaycommon.RelayInfo{}
			info.SetEstimatePromptTokens(60)
			response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}
			usage, apiErr := common_handler.RerankHandler(c, info, response)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			billing := rerankBillingUsage(usage, info)
			assert.Equal(t, tc.prompt, billing.PromptTokens)
			assert.Equal(t, tc.completion, billing.CompletionTokens)
			assert.Equal(t, tc.total, billing.TotalTokens)
			var delivered dto.RerankResponse
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &delivered))
			assert.Equal(t, *usage, delivered.Usage, "client-visible usage and billing must describe the same tokens")
		})
	}
}

func TestTTSAdaptersPreserveCodecAndValidSpeed(t *testing.T) {
	t.Run("MiniMax separates codec from response delivery", func(t *testing.T) {
		for _, tc := range []struct {
			codec, metadata, delivery string
			invalid                   bool
		}{
			{"mp3", "", "url", false}, {"wav", "", "url", false}, {"pcm", "", "url", false},
			{"mp3", `{"output_format":"hex"}`, "hex", false},
			{"mp3", `{"output_format":"mp3"}`, "", true},
		} {
			t.Run(tc.codec+tc.metadata, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeAudioSpeech, OriginModelName: "speech-02-hd", ChannelMeta: &relaycommon.ChannelMeta{}}
				body, err := (&minimax.Adaptor{}).ConvertAudioRequest(c, info, dto.AudioRequest{Input: "synthetic speech", Voice: "test-voice", ResponseFormat: tc.codec, Metadata: []byte(tc.metadata)})
				if tc.invalid {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				var sent minimax.MiniMaxTTSRequest
				require.NoError(t, common.DecodeJson(body, &sent))
				require.NotNil(t, sent.AudioSetting)
				assert.Equal(t, tc.codec, sent.AudioSetting.Format)
				assert.Equal(t, tc.delivery, sent.OutputFormat)
				assert.Equal(t, tc.delivery, c.GetString("response_format"), "response decoding must follow the actual upstream delivery mode")
			})
		}
	})
	t.Run("Volcengine defaults only absent speed and validates effective speed", func(t *testing.T) {
		for _, tc := range []struct {
			name, metadata string
			speed          *float64
			want           float64
			invalid        bool
		}{
			{name: "omitted", want: 1},
			{name: "explicit", speed: common.GetPointer(1.5), want: 1.5},
			{name: "metadata", metadata: `{"audio":{"speed_ratio":2}}`, want: 2},
			{name: "zero", speed: common.GetPointer(0.0), invalid: true},
			{name: "too fast", speed: common.GetPointer(4.0), invalid: true},
			{name: "invalid metadata", metadata: `{"audio":{"speed_ratio":0}}`, invalid: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeAudioSpeech, OriginModelName: "tts-model", ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "synthetic-app|synthetic-token"}}
				body, err := (&volcengine.Adaptor{}).ConvertAudioRequest(c, info, dto.AudioRequest{Input: "synthetic speech", Voice: "alloy", ResponseFormat: "mp3", Speed: tc.speed, Metadata: []byte(tc.metadata)})
				if tc.invalid {
					require.Error(t, err)
					return
				}
				require.NoError(t, err)
				var sent volcengine.VolcengineTTSRequest
				require.NoError(t, common.DecodeJson(body, &sent))
				assert.Equal(t, tc.want, sent.Audio.SpeedRatio)
			})
		}
	})
}

func TestClaudeMetadataAloneCannotBecomeBillableDelivery(t *testing.T) {
	const start = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic-msg\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-5\",\"content\":[],\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n"
	const upstreamError = "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"synthetic unavailable\"}}\n\n"
	cases := []struct {
		name      string
		chunk     string
		delivered bool
	}{
		{name: "metadata only"},
		{name: "empty text block", chunk: `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`},
		{name: "usage without terminal", chunk: `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`},
		{name: "text delta", chunk: `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`, delivered: true},
		{name: "initial text", chunk: `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Hello"}}`, delivered: true},
		{name: "thinking", chunk: `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Consider"}}`, delivered: true},
		{name: "tool call", chunk: `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call-1","name":"lookup","input":{}}}`, delivered: true},
		{name: "media", chunk: `{"type":"content_block_start","index":0,"content_block":{"type":"image","source":{"type":"base64","media_type":"image/png","data":"synthetic"}}}`, delivered: true},
	}
	for _, tail := range []string{"", upstreamError} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("error=%t/%s", tail != "", tc.name), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				body := start
				if tc.chunk != "" {
					body += "data: " + tc.chunk + "\n\n"
				}
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body + tail))}
				info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, IsStream: true, StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-5"}}
				usage, relayErr := claude.ClaudeStreamHandler(c, resp, info)
				assert.Equal(t, tc.delivered, !info.TrafficFirstOutputTime.IsZero())
				if !tc.delivered {
					require.NotNil(t, relayErr, "metadata alone cannot confirm billable delivery")
					assert.Nil(t, usage, "a failed stream with no content must refund its reservation")
				} else {
					require.Nil(t, relayErr)
					require.NotNil(t, usage)
					assert.Equal(t, 10, usage.PromptTokens, "delivered text and tool calls keep measured input usage")
				}
			})
		}
	}
}

type claudeDeliveryRecorder struct {
	*httptest.ResponseRecorder
	cancelAfterFlush context.CancelFunc
	failContent      bool
}

func (w *claudeDeliveryRecorder) Flush() {
	w.ResponseRecorder.Flush()
	if w.cancelAfterFlush != nil {
		w.cancelAfterFlush()
		w.cancelAfterFlush = nil
	}
}

func (w *claudeDeliveryRecorder) Write(data []byte) (int, error) {
	if w.failContent && bytes.Contains(data, []byte("Hello")) {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(data)
}

func TestClaudeFailedContentWriteDoesNotBillReceivedText(t *testing.T) {
	const body = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic-msg\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10}}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\n\n"
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI} {
		for _, cancel := range []bool{false, true} {
			t.Run(fmt.Sprintf("format=%s/cancel=%t", format, cancel), func(t *testing.T) {
				ctx, cancelRequest := context.WithCancel(context.Background())
				defer cancelRequest()
				writer := &claudeDeliveryRecorder{ResponseRecorder: httptest.NewRecorder(), failContent: !cancel}
				if cancel {
					writer.cancelAfterFlush = cancelRequest
				}
				c, _ := gin.CreateTestContext(writer)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
				resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
				info := &relaycommon.RelayInfo{RelayFormat: format, IsStream: true, StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4-5"}}
				usage, relayErr := claude.ClaudeStreamHandler(c, resp, info)
				require.NotNil(t, relayErr)
				assert.Equal(t, 499, relayErr.StatusCode)
				assert.Nil(t, usage, "received text that could not be written is not delivery")
				assert.True(t, helper.HasWrittenStreamPayload(c), "metadata still blocks retries")
				assert.NotContains(t, writer.Body.String(), "Hello")
			})
		}
	}
}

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

func TestParamOverrideRequestShapeErrorsDoNotCountAgainstChannel(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   map[string]any
		body string
	}{
		{"trim non-string", map[string]any{"mode": "trim_prefix", "path": "model", "value": "x"}, `{"model":42}`},
		{"ensure non-string", map[string]any{"mode": "ensure_suffix", "path": "model", "value": "x"}, `{"model":false}`},
		{"transform non-string", map[string]any{"mode": "to_lower", "path": "model"}, `{"model":[]}`},
		{"replace non-string", map[string]any{"mode": "replace", "path": "model", "from": "x", "to": "y"}, `{"model":42}`},
		{"regex non-string", map[string]any{"mode": "regex_replace", "path": "model", "from": "x", "to": "y"}, `{"model":42}`},
		{"append non-container", map[string]any{"mode": "append", "path": "model", "value": "x"}, `{"model":42}`},
		{"copy missing source", map[string]any{"mode": "copy", "from": "missing", "to": "model"}, `{}`},
		{"move missing source", map[string]any{"mode": "move", "from": "missing", "to": "model"}, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := relaycommon.ApplyParamOverride([]byte(tc.body), map[string]any{"operations": []any{tc.op}}, nil)
			require.Error(t, err)
			apiErr := newAPIErrorFromParamOverride(err)
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeInvalidRequest, apiErr.GetErrorCode())
			assert.False(t, types.IsChannelError(apiErr))
		})
	}
	// Invalid configured operations must still be reported as channel errors.
	for _, op := range []map[string]any{
		{"mode": "unsupported", "path": "model"},
		{"mode": "regex_replace", "path": "model", "from": "[", "to": "x"},
		{"mode": "copy", "from": "", "to": "model"},
	} {
		_, err := relaycommon.ApplyParamOverride([]byte(`{"model":"test"}`), map[string]any{"operations": []any{op}}, nil)
		require.Error(t, err)
		assert.True(t, types.IsChannelError(newAPIErrorFromParamOverride(err)))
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

	// Case-insensitive and top-level extra image-count fields (NEW-P1-04).
	got, err = resolveMultipartImageCount(url.Values{"Batch_Size": {"6"}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 6, got)

	got, err = resolveMultipartImageCount(url.Values{"num_outputs": {"7"}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 7, got)

	got, err = resolveMultipartImageCount(url.Values{"sampleCount": {"3"}}, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, got)

	_, err = resolveMultipartImageCount(url.Values{"num_outputs": {"999"}}, 1)
	require.Error(t, err)
}

func TestModeF_P1_04_NonPassThroughMultipartImageEditValidatesExtraCountFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldPass := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	t.Cleanup(func() {
		model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldPass
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(nil))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=testbound")
	req.PostForm = url.Values{"batch_size": {"999"}, "prompt": {"edit this"}}
	c.Request = req
	c.Set("channel_type", constant.ChannelTypeOpenAI)

	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeImagesEdits,
		Request: &dto.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: "edit this",
		},
	}

	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr, "NEW-P1-04: non-passthrough multipart image edit with invalid batch_size=999 must be rejected before adaptor conversion")
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Contains(t, apiErr.Error(), "batch_size")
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
	// D2-02: Host and RFC 9110 fixed hop-by-hop headers are always blocked;
	// client Connection-nominated headers are dropped from wildcard passthrough
	// (`*`/`re:`), but MUST NOT suppress admin-configured static/template overrides.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	c.Request.Header.Set("Connection", "X-Custom-Secret, X-Client-Hop")
	c.Request.Header.Set("X-Custom-Secret", "client-spoof")
	c.Request.Header.Set("X-Client-Hop", "drop-me")
	c.Request.Header.Set("X-Trace", "ok-trace")

	info := &relaycommon.RelayInfo{
		ChannelMeta:               &relaycommon.ChannelMeta{},
		UseRuntimeHeadersOverride: true,
		RuntimeHeadersOverride: map[string]any{
			"*":               "",
			"Host":            "evil.example.com",
			"Connection":      "close",
			"X-Custom-Secret": "admin-override-secret",
			"X-Allowed":       "hello",
		},
	}

	req := httptest.NewRequest(http.MethodPost, "https://upstream.example.com/mj/submit/imagine", nil)
	origHost := req.Host
	require.NoError(t, relaycommon.ApplyHeaderOverride(info, c, req))
	assert.Equal(t, origHost, req.Host, "req.Host must never be overwritten")
	assert.Empty(t, req.Header.Get("Host"))
	assert.Empty(t, req.Header.Get("Connection"))
	assert.Empty(t, req.Header.Get("X-Client-Hop"), "client Connection-nominated header must be stripped from wildcard passthrough")
	assert.Equal(t, "ok-trace", req.Header.Get("X-Trace"))
	assert.Equal(t, "admin-override-secret", req.Header.Get("X-Custom-Secret"), "client Connection header must not suppress admin-configured header override")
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

func TestOpenaiHandlerNonStreamMissingUsageCountsToolCalls(t *testing.T) {
	// D2-07 (PR #5255): when a non-streaming OpenAI upstream omits usage on a
	// tool-call-only response, completion tokens must count tool call names,
	// arguments, and per-tool overhead rather than billing 0.
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gpt-4.1",
		},
		RelayFormat: types.RelayFormatOpenAI,
	}
	info.SetEstimatePromptTokens(42)

	body := `{"id":"chatcmpl-1","object":"chat.completion","created":1700000000,"model":"gpt-4.1","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"main.go\",\"content\":\"package main\\nfunc main() { println(12345) }\"}"}}]},"finish_reason":"tool_calls"}]}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	usage, apiErr := openai.OpenaiHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 42, usage.PromptTokens)
	assert.Greater(t, usage.CompletionTokens, 7, "tool-call-only response without upstream usage must count function name, arguments, and overhead")
	assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
}

func TestHeaderPassthroughRegexCacheBounded(t *testing.T) {
	// D2-16: compiling >1024 distinct header passthrough regexes must succeed with bounded memory.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Request.Header.Set("X-Match-1100", "ok")

	for i := 0; i <= 1100; i++ {
		info := &relaycommon.RelayInfo{
			ChannelMeta:               &relaycommon.ChannelMeta{},
			UseRuntimeHeadersOverride: true,
			RuntimeHeadersOverride: map[string]any{
				fmt.Sprintf("re:^x-match-%d$", i): "",
			},
		}
		resolved, err := relaycommon.ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		if i == 1100 {
			assert.Equal(t, "ok", resolved["x-match-1100"])
		}
	}
}

func TestTrafficStreamFailureClassification(t *testing.T) {
	const claudePrefix = `data: {"type":"message_start","message":{"type":"message","role":"assistant","id":"m","model":"claude","content":[],"usage":{"input_tokens":2}}}` + "\n\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}` + "\n\n"
	const geminiStop = `data: {"candidates":[{"index":0,"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}` + "\n\n"
	for _, tc := range []struct {
		name, path         string
		format             types.RelayFormat
		handler            func(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError)
		body, code         string
		balance, delivered bool
	}{
		{"chat credit", "/v1/chat/completions", types.RelayFormatOpenAI, (&openai.Adaptor{}).DoResponse, `data: {"error":{"type":"invalid_request_error","message":"insufficient balance"}}`, "unknown_error", true, false},
		{"claude credit", "/v1/messages", types.RelayFormatClaude, (&claude.Adaptor{}).DoResponse, `data: {"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low"}}`, "invalid_request_error", true, false},
		{"converted claude refusal", "/v1/responses", types.RelayFormatOpenAIResponses, (&claude.Adaptor{}).DoResponse, claudePrefix + `data: {"type":"error","error":{"type":"invalid_request_error","message":"bad input"}}`, "invalid_request_error", false, true},
		{"image first frame", "/v1/images/generations", types.RelayFormatOpenAIImage, (&openai.Adaptor{}).DoResponse, `data: {"type":"error","code":"content_filter","message":"blocked"}`, "content_filter", false, false},
		{"gemini invalid", "/v1beta/models/gemini:streamGenerateContent", types.RelayFormatGemini, (&gemini.Adaptor{}).DoResponse, `data: {"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad input"}}`, "400", false, false},
		{"gemini failed after stop", "/v1beta/models/gemini:streamGenerateContent", types.RelayFormatGemini, (&gemini.Adaptor{}).DoResponse, geminiStop + `data: {"error":{"code":503,"status":"UNAVAILABLE","message":"unavailable"}}`, "503", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			info := &relaycommon.RelayInfo{IsStream: true, RelayMode: relayconstant.Path2RelayMode(tc.path), RelayFormat: tc.format, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "test"}}
			info.SetEstimatePromptTokens(2)
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body + "\n\n"))}
			usage, apiErr := tc.handler(c, resp, info)
			if tc.delivered {
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.NotEmpty(t, w.Body.String())
			} else {
				require.NotNil(t, apiErr)
				assert.Empty(t, w.Body.String())
			}
			outcome := info.StreamStatus.OutcomeSnapshot()
			assert.Equal(t, relaycommon.ResponseOutcomeFailed, outcome.Response)
			assert.Equal(t, tc.code, outcome.ErrorCode)
			assert.Equal(t, tc.balance, outcome.BalanceInsufficient)
		})
	}
}

// Stop at the settlement boundary, after the real HTTP response was delivered.
type trafficSettlement struct {
	relaycommon.BillingSettler
	info         *relaycommon.RelayInfo
	responseTime time.Time
}

func (b *trafficSettlement) Reserve(int) error        { return nil }
func (b *trafficSettlement) GetPreConsumedQuota() int { return 0 }
func (b *trafficSettlement) NeedsRefund() bool        { return true }
func (b *trafficSettlement) Settle(int) error {
	b.responseTime = b.info.TrafficResponseTime
	return fmt.Errorf("test stopped at settlement")
}

func TestTrafficResponseTimePrecedesSettlement(t *testing.T) {
	for _, image := range []bool{false, true} {
		path := "/v1/chat/completions"
		model := "gpt-4o"
		body := `{"choices":[{"message":{"content":"delivered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`
		handler := TextHelper
		info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI, Request: &dto.GeneralOpenAIRequest{Model: model}}
		if image {
			path = "/v1/images/generations"
			model = "gpt-image-1"
			body = `data: {"type":"image_generation.completed","b64_json":"ZGVsaXZlcmVk"}` + "\n\n"
			handler = ImageHelper
			info.RelayMode, info.RelayFormat = relayconstant.RelayModeImagesGenerations, types.RelayFormatOpenAIImage
			info.Request = &dto.ImageRequest{Model: model, Prompt: "local", Stream: &image}
		}
		t.Run(path, func(t *testing.T) {
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if image {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				_, _ = io.WriteString(w, body)
			}))
			defer local.Close()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, local.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, model)
			info.RequestURLPath, info.OriginModelName, info.StartTime = path, model, time.Now()
			settlement := &trafficSettlement{info: info}
			info.Billing = settlement
			apiErr := handler(c, info)
			require.NotNil(t, apiErr)
			require.ErrorContains(t, apiErr, "test stopped at settlement")
			assert.NotEmpty(t, w.Body.String())
			assert.NotZero(t, settlement.responseTime)
			assert.Equal(t, settlement.responseTime, info.TrafficResponseTime)
		})
	}
}

func TestOpenAIImageDeliveryBilling(t *testing.T) {
	const promptOnly = `data: {"type":"image_generation.completed","revised_prompt":"tree"}` + "\n\n"
	const usage = `"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}`
	for _, tc := range []struct {
		name, body                     string
		stream, disconnected, perImage bool
		wantCount                      int
	}{
		{"empty with usage", `{"data":[],` + usage + `}`, false, false, false, 0},
		{"object", `{"data":{"url":"https://image.test/result"}}`, false, false, true, 1},
		{"split and prompt only", `{"data":[{"url":"https://image.test/result"},{"b64_json":"YQ=="},{"revised_prompt":"tree"}]}`, false, false, true, 1},
		{"stream prompt only", promptOnly, true, false, false, 0},
		{"stream usage without image", promptOnly + `data: {` + usage + `}`, true, false, false, 0},
		{"stream mixed", promptOnly + `data: {"type":"image_edit.completed","b64_json":"YQ=="}`, true, false, true, 1},
		{"disconnected token estimate", promptOnly, true, true, false, 3},
		{"disconnected image reservation", promptOnly, true, true, true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			if tc.disconnected {
				ctx, cancel := context.WithCancel(c.Request.Context())
				c.Request = c.Request.WithContext(ctx)
				cancel()
			}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-image-1"}}
			info.SetEstimatePromptTokens(12)
			if tc.perImage {
				info.PriceData.UsePrice = true
				info.PriceData.AddOtherRatio("n", 3)
			}
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body + "\n\n"))}
			handler := openai.OpenaiImageHandler
			if tc.stream {
				resp.Header.Set("Content-Type", "text/event-stream")
				handler = openai.OpenaiImageStreamHandler
			}
			got, apiErr := handler(c, info, resp)
			if tc.wantCount == 0 {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
				assert.Nil(t, got)
				assert.Zero(t, info.TrafficFirstOutputTime)
				assert.NotEqual(t, relaycommon.ResponseOutcomeCompleted, info.StreamStatus.OutcomeSnapshot().Response)
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, got)
			if tc.perImage {
				assert.Equal(t, float64(tc.wantCount), info.PriceData.OtherRatios()["n"])
			} else {
				assert.Equal(t, 12, got.PromptTokens)
			}
			if tc.disconnected {
				assert.Equal(t, relaycommon.ResponseOutcomeCancelled, info.StreamStatus.OutcomeSnapshot().Response)
			}
		})
	}
}
