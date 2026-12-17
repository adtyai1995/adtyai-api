package vertex

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_16_VertexEmbeddingRejectsErrorEnvelopeAndEmptyPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "text-embedding-005"},
	}

	t.Run("HTTP 200 embedded error envelope", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"quota exceeded"}}`)),
		}
		usage, apiErr := VertexEmbeddingHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	})

	t.Run("HTTP 200 empty predictions and embeddings", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"predictions":[]}`)),
		}
		usage, apiErr := VertexEmbeddingHandler(c, info, resp)
		assert.Nil(t, usage)
		require.NotNil(t, apiErr)
	})
}

func TestModeF_B06_VertexRejectsGeminiNativeEmbeddingEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adaptor := &Adaptor{RequestMode: RequestModeGemini}

	for _, path := range []string{
		"/v1beta/models/text-embedding-005:embedContent",
		"/v1beta/models/text-embedding-005:batchEmbedContents",
	} {
		t.Run(path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatGemini,
				RelayMode:   constant.RelayModeEmbeddings,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "text-embedding-005"},
			}
			_, err := adaptor.ConvertGeminiRequest(c, info, &dto.GeminiChatRequest{})
			require.Error(t, err)
			var apiErr *types.NewAPIError
			require.True(t, errors.As(err, &apiErr))
			assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			assert.Contains(t, err.Error(), "/v1/embeddings")

			_, urlErr := adaptor.GetRequestURL(info)
			require.Error(t, urlErr)
			var urlAPIErr *types.NewAPIError
			require.True(t, errors.As(urlErr, &urlAPIErr))
			assert.Equal(t, http.StatusBadRequest, urlAPIErr.StatusCode)
		})
	}
}

func TestModeF_R2_06_VertexRejectsGeminiNativeEmbeddingOnRelayModeGeminiPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	adaptor := &Adaptor{RequestMode: RequestModeGemini}

	for _, tc := range []struct {
		path    string
		isBatch bool
	}{
		{"/v1beta/models/text-embedding-005:embedContent", false},
		{"/v1beta/models/text-embedding-005:batchEmbedContents", true},
		{"/v1/models/gemini-embedding-001:embedContent", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"content":{"parts":[{"text":"hi"}]}}`))
			// Real runtime GeminiEmbeddingHandler uses RelayModeGemini (NOT RelayModeEmbeddings).
			info := &relaycommon.RelayInfo{
				RelayFormat:            types.RelayFormatGemini,
				RelayMode:              constant.RelayModeGemini,
				RequestURLPath:         tc.path,
				IsGeminiBatchEmbedding: tc.isBatch,
				ChannelMeta:            &relaycommon.ChannelMeta{UpstreamModelName: "text-embedding-005"},
			}

			_, urlErr := adaptor.GetRequestURL(info)
			require.Error(t, urlErr)
			var urlAPIErr *types.NewAPIError
			require.True(t, errors.As(urlErr, &urlAPIErr))
			assert.Equal(t, http.StatusBadRequest, urlAPIErr.StatusCode)
			assert.True(t, types.IsSkipRetryError(urlAPIErr))

			_, reqErr := adaptor.DoRequest(c, info, strings.NewReader(`{"content":{"parts":[{"text":"hi"}]}}`))
			require.Error(t, reqErr)
			var reqAPIErr *types.NewAPIError
			require.True(t, errors.As(reqErr, &reqAPIErr))
			assert.Equal(t, http.StatusBadRequest, reqAPIErr.StatusCode)
			assert.True(t, types.IsSkipRetryError(reqAPIErr))
		})
	}
}
