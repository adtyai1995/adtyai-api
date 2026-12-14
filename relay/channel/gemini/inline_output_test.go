package gemini

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiInlineOutputPR8193Fixes(t *testing.T) {
	t.Run("empty inline image is not billed as 1400 tokens", func(t *testing.T) {
		var out geminiInlineOutput
		out.observe(&dto.GeminiChatResponse{
			Candidates: []dto.GeminiChatCandidate{{
				Content: dto.GeminiChatContent{
					Parts: []dto.GeminiPart{
						{InlineData: &dto.GeminiInlineData{MimeType: "image/png; charset=binary", Data: "   "}},
						{InlineData: &dto.GeminiInlineData{MimeType: "image/jpeg", Data: ""}},
					},
				},
			}},
		})
		assert.False(t, out.hasOutput())
		assert.Zero(t, out.completionTokens())

		out.observe(&dto.GeminiChatResponse{
			Candidates: []dto.GeminiChatCandidate{{
				Content: dto.GeminiChatContent{
					Parts: []dto.GeminiPart{
						{InlineData: &dto.GeminiInlineData{MimeType: "image/png; charset=binary", Data: "iVBORw0KGgo="}},
					},
				},
			}},
		})
		assert.Equal(t, 1, out.images)
		assert.Equal(t, geminiInlineImageCompletionTokens, out.completionTokens())
	})

	t.Run("very large audio duration does not overflow int64", func(t *testing.T) {
		// Previously o.audio * 25 overflowed int64 when o.audio > MaxInt64/25 (~11.6 years).
		out := geminiInlineOutput{audio: time.Duration(math.MaxInt64 / 2)}
		dec := out.audioTokensDecimal()
		assert.True(t, dec.IsPositive(), "audio tokens decimal must remain positive without int64 wrap-around")

		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		usage := &dto.Usage{}
		applied := out.fillZeroCompletion(info, usage)
		require.True(t, applied)
		assert.Greater(t, usage.CompletionTokens, 0)
		assert.Equal(t, usage.CompletionTokens, usage.CompletionTokenDetails.AudioTokens)
		assert.NotNil(t, info.QuotaClamp, "overflowing token estimate should clamp and record QuotaClamp")
	})

	t.Run("image-only fallback clears stale AUDIO modality in BillingUsage", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash-image:generateContent", nil)
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-2.5-flash-image"},
		}
		usage := &dto.Usage{
			PromptTokens: 100,
			BillingUsage: &dto.BillingUsage{
				Source: dto.BillingUsageSourceGeminiChat,
				GeminiUsageMetadata: &dto.GeminiUsageMetadata{
					PromptTokenCount: 100,
					CandidatesTokensDetails: []dto.GeminiPromptTokensDetails{
						{Modality: "AUDIO", TokenCount: 500},
						{Modality: "IMAGE", TokenCount: 0},
					},
				},
			},
		}
		out := geminiInlineOutput{images: 1}
		patchGeminiZeroCompletionUsage(c, info, usage, "", out)
		assert.Equal(t, geminiInlineImageCompletionTokens, usage.CompletionTokens)
		assert.Equal(t, 0, usage.CompletionTokenDetails.AudioTokens)
		require.NotNil(t, usage.BillingUsage)
		require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
		for _, detail := range usage.BillingUsage.GeminiUsageMetadata.CandidatesTokensDetails {
			assert.NotEqual(t, "AUDIO", detail.Modality, "stale AUDIO modality must be cleared when only images were estimated")
		}
	})
}

func TestNativeGeminiTraffic(t *testing.T) {
	const first = `{"index":0,"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}`
	const other = `{"index":0,"content":{"parts":[{"text":"partial"}]},"finishReason":"OTHER"}`
	const safety = `{"index":0,"content":{"parts":[{"text":"partial"}]},"finishReason":"SAFETY"}`
	for _, tc := range []struct {
		name, candidates                 string
		stream, failed, rejected, output bool
	}{
		{"partial stream", first + `,{"index":1,"content":{"parts":[{"text":"unfinished"}]}}`, true, true, false, true},
		{"second empty", first + `,{"index":1,"finishReason":"STOP"}`, true, true, false, true},
		{"two terminals", first + `,{"index":1,"content":{"parts":[{"text":"world"}]},"finishReason":"STOP"}`, true, false, false, true},
		{"stream OTHER", other, true, true, false, true},
		{"JSON OTHER", other, false, true, false, false},
		{"JSON safety", safety, false, false, true, false},
		{"stream thought", `{"content":{"parts":[{"thought":true,"text":"idea"}]},"finishReason":"STOP"}`, true, false, false, true},
		{"stream metadata", `{"finishReason":"STOP"}`, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: tc.stream, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini"}}
			body := `{"candidates":[` + tc.candidates + `],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}`
			handler := GeminiTextGenerationHandler
			if tc.stream {
				body = "data: {\"modelVersion\":\"gemini\"}\n\ndata: " + body + "\n\n"
				handler = GeminiTextGenerationStreamHandler
			}
			usage, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			if tc.name == "stream metadata" {
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Zero(t, info.TrafficFirstOutputTime)
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 6, usage.TotalTokens)
			assert.Equal(t, tc.rejected, info.PerformanceBusinessRejection)
			assert.Equal(t, tc.failed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.output, !info.TrafficFirstOutputTime.IsZero())
			if tc.stream && !tc.failed {
				assert.Equal(t, relaycommon.ResponseOutcomeCompleted, info.StreamStatus.OutcomeSnapshot().Response)
			}
		})
	}
}
