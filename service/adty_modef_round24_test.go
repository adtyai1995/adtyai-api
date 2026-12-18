package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R24_06_CountRequestTokenNonZeroForGeminiMultimodalEmbedding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origMedia, origMediaNotStream := constant.GetMediaToken, constant.GetMediaTokenNotStream
	constant.GetMediaToken = true
	constant.GetMediaTokenNotStream = true
	t.Cleanup(func() {
		constant.GetMediaToken = origMedia
		constant.GetMediaTokenNotStream = origMediaNotStream
	})

	newCtx := func() (*gin.Context, *relaycommon.RelayInfo) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-embedding-2-preview:embedContent", nil)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "gemini-embedding-2-preview")
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatGemini,
			IsStream:    false,
		}
		return c, info
	}

	// 1. Inline base64 PNG image (1x1) only — no text.
	pngBase64 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	singleImg := &dto.GeminiEmbeddingRequest{
		Model: "models/gemini-embedding-2-preview",
		Content: dto.GeminiChatContent{
			Parts: []dto.GeminiPart{{
				InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: pngBase64},
			}},
		},
	}
	c, info := newCtx()
	tokens, err := CountRequestToken(c, singleImg.GetTokenCountMeta(), info)
	require.NoError(t, err)
	assert.Greater(t, tokens, 0)

	// 2. Gemini fileData image URI (gs://...) must NOT attempt outbound HTTP download and must return > 0 tokens.
	fileURIImg := &dto.GeminiEmbeddingRequest{
		Model: "models/gemini-embedding-2-preview",
		Content: dto.GeminiChatContent{
			Parts: []dto.GeminiPart{{
				FileData: &dto.GeminiFileData{MimeType: "image/png", FileUri: "gs://my-bucket/photo.png"},
			}},
		},
	}
	c2, info2 := newCtx()
	tokens2, err := CountRequestToken(c2, fileURIImg.GetTokenCountMeta(), info2)
	require.NoError(t, err)
	assert.Greater(t, tokens2, 0)

	// 3. Batch multimodal embedding (audio + video + PDF) aggregates all files -> > 0 tokens.
	batchReq := &dto.GeminiBatchEmbeddingRequest{
		Requests: []*dto.GeminiEmbeddingRequest{
			{Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{{InlineData: &dto.GeminiInlineData{MimeType: "audio/mp3", Data: "SUQz"}}}}},
			{Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{{FileData: &dto.GeminiFileData{MimeType: "video/mp4", FileUri: "gs://my-bucket/v.mp4"}}}}},
			{Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{{FileData: &dto.GeminiFileData{MimeType: "application/pdf", FileUri: "gs://my-bucket/doc.pdf"}}}}},
		},
	}
	c3, info3 := newCtx()
	tokens3, err := CountRequestToken(c3, batchReq.GetTokenCountMeta(), info3)
	require.NoError(t, err)
	assert.Equal(t, 256+4096*2+4096, tokens3)
}
