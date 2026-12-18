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

func TestModeF_R11_03_OaiStreamHandlerBillsCrossProtocolClaudeAndGeminiWithoutStreamUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name      string
		relayMode int
		format    types.RelayFormat
		path      string
	}{
		{
			name:      "claude_via_openai_stream_missing_usage",
			relayMode: relayconstant.RelayModeUnknown,
			format:    types.RelayFormatClaude,
			path:      "/v1/messages",
		},
		{
			name:      "gemini_via_openai_stream_missing_usage",
			relayMode: relayconstant.RelayModeGemini,
			format:    types.RelayFormatGemini,
			path:      "/v1beta/models/gemini-2.5-pro:streamGenerateContent",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)
			info := &relaycommon.RelayInfo{
				RelayMode:       tc.relayMode,
				RelayFormat:     tc.format,
				IsStream:        true,
				OriginModelName: "gpt-4o",
				StreamStatus:    relaycommon.NewStreamStatus(),
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gpt-4o",
				},
				RequestURLPath: tc.path,
			}
			info.SetEstimatePromptTokens(12)

			sseBody := strings.Join([]string{
				`data: {"id":"chatcmpl-r11","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o-2024-08-06","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello world, this is a cross-protocol streaming reply with multiple tokens."},"finish_reason":null}]}`,
				``,
				`data: {"id":"chatcmpl-r11","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o-2024-08-06","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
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
			assert.Greater(t, usage.CompletionTokens, 0, "cross-protocol stream missing usage must estimate non-zero completion tokens")
			assert.Equal(t, 12, usage.PromptTokens)
			require.NotNil(t, info.ResponseModel)
			assert.Equal(t, "gpt-4o-2024-08-06", info.ResponseModel.ReturnedModel, "cross-protocol stream must observe response model")
		})
	}
}
