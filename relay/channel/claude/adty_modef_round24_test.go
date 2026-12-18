package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R24_05_ClaudeOmittedThinkingSettles(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("non-stream omitted thinking with signature settles", func(t *testing.T) {
		for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat:     format,
				OriginModelName: "claude-opus-4-7",
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-7"},
			}
			claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
			body := []byte(`{"id":"msg_r24_1","type":"message","role":"assistant","model":"claude-opus-4-7","content":[{"type":"thinking","thinking":"","signature":"EqoBCkYIAxgC"}],"stop_reason":"max_tokens","usage":{"input_tokens":100,"output_tokens":1200}}`)
			apiErr := HandleClaudeResponseData(c, info, claudeInfo, nil, body)
			assert.Nil(t, apiErr, "format=%s", format)
			assert.Equal(t, 100, claudeInfo.Usage.PromptTokens)
			assert.Equal(t, 1200, claudeInfo.Usage.CompletionTokens)
		}
	})

	t.Run("non-stream max_tokens with output_tokens>0 and empty content settles", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			OriginModelName: "claude-opus-4-7",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-7"},
		}
		claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
		body := []byte(`{"id":"msg_r24_2","type":"message","role":"assistant","model":"claude-opus-4-7","content":[],"stop_reason":"max_tokens","usage":{"input_tokens":80,"output_tokens":800}}`)
		apiErr := HandleClaudeResponseData(c, info, claudeInfo, nil, body)
		assert.Nil(t, apiErr)
		assert.Equal(t, 800, claudeInfo.Usage.CompletionTokens)
	})

	t.Run("non-stream end_turn empty content still returns EmptyResponse", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatClaude,
			OriginModelName: "claude-sonnet-4",
			ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-sonnet-4"},
		}
		claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
		body := []byte(`{"id":"msg_r24_empty","type":"message","role":"assistant","model":"claude-sonnet-4","content":[],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":20}}`)
		apiErr := HandleClaudeResponseData(c, info, claudeInfo, nil, body)
		require.NotNil(t, apiErr)
		assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
	})

	streamWithSignature := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_r24_s1","type":"message","role":"assistant","model":"claude-opus-4-7","content":[],"usage":{"input_tokens":100,"output_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"EqoBCkYIAxgC"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens","stop_sequence":null},"usage":{"output_tokens":1200}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	streamMaxTokensNoSig := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_r24_s2","type":"message","role":"assistant","model":"claude-opus-4-7","content":[],"usage":{"input_tokens":90,"output_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens","stop_sequence":null},"usage":{"output_tokens":900}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	for _, tc := range []struct {
		name     string
		body     string
		format   types.RelayFormat
		wantOut  int
	}{
		{name: "claude format with signature_delta", body: streamWithSignature, format: types.RelayFormatClaude, wantOut: 1200},
		{name: "openai format with signature_delta", body: streamWithSignature, format: types.RelayFormatOpenAI, wantOut: 1200},
		{name: "claude format max_tokens without signature", body: streamMaxTokensNoSig, format: types.RelayFormatClaude, wantOut: 900},
		{name: "openai format max_tokens without signature", body: streamMaxTokensNoSig, format: types.RelayFormatOpenAI, wantOut: 900},
	} {
		t.Run("ClaudeStreamHandler "+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat:     tc.format,
				IsStream:        true,
				OriginModelName: "claude-opus-4-7",
				StreamStatus:    relaycommon.NewStreamStatus(),
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-7"},
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}
			usage, apiErr := ClaudeStreamHandler(c, resp, info)
			assert.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, tc.wantOut, usage.CompletionTokens)
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
		})
	}

	for _, tc := range []struct {
		name    string
		body    string
		wantOut int
	}{
		{name: "with signature_delta", body: streamWithSignature, wantOut: 1200},
		{name: "max_tokens without signature", body: streamMaxTokensNoSig, wantOut: 900},
	} {
		t.Run("ClaudeResponsesStreamHandler "+tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				RelayMode:       relayconstant.RelayModeResponses,
				RelayFormat:     types.RelayFormatOpenAIResponses,
				IsStream:        true,
				OriginModelName: "claude-opus-4-7",
				StreamStatus:    relaycommon.NewStreamStatus(),
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-7"},
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}
			usage, apiErr := ClaudeResponsesStreamHandler(c, resp, info)
			assert.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, tc.wantOut, usage.CompletionTokens)
		})
	}
}
