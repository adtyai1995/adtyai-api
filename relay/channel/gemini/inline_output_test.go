package gemini

import (
	"math"
	"net/http"
	"net/http/httptest"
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
