package vertex

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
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
