package minimax

import (
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	channelconstant "github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetRequestURLUsesDefaultBaseURLForClaudeFormat(t *testing.T) {
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "",
		},
	}
	got, err := GetRequestURL(info)
	require.NoError(t, err)
	expected := channelconstant.GetChannelBaseURL(channelconstant.ChannelTypeMiniMax) + "/anthropic/v1/messages"
	assert.Equal(t, expected, got)
}

func TestHandleTTSResponseURLValidationAndUsageClamping(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeContext := func() (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		return c, w
	}

	makeHTTPResp := func(body string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}
	}

	t.Run("rejects malformed http-prefixed audio URLs", func(t *testing.T) {
		for _, badURL := range []string{"http://", "https://", "http:evil.com/x", "http://example.com\r\nX-Injected: 1"} {
			c, _ := makeContext()
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
			payload := `{"data":{"audio":"` + strings.ReplaceAll(strings.ReplaceAll(badURL, "\r", `\r`), "\n", `\n`) + `"},"extra_info":{"usage_characters":10},"base_resp":{"status_code":0}}`
			usage, apiErr := handleTTSResponse(c, makeHTTPResp(payload), info)
			assert.Nil(t, usage, "badURL=%q", badURL)
			require.NotNil(t, apiErr, "badURL=%q", badURL)
		}
	})

	t.Run("redirects on valid https audio URL and clamps oversized usage_characters", func(t *testing.T) {
		c, w := makeContext()
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		payload := `{"data":{"audio":"https://cdn.example.com/audio.mp3"},"extra_info":{"usage_characters":9223372036854775807},"base_resp":{"status_code":0}}`
		usageAny, apiErr := handleTTSResponse(c, makeHTTPResp(payload), info)
		require.Nil(t, apiErr)
		assert.Equal(t, http.StatusFound, c.Writer.Status())
		assert.Equal(t, "https://cdn.example.com/audio.mp3", w.Header().Get("Location"))
		u, ok := usageAny.(*dto.Usage)
		require.True(t, ok)
		assert.Equal(t, math.MaxInt32, u.PromptTokens)
		assert.Equal(t, math.MaxInt32, u.TotalTokens)
	})

	t.Run("clamps negative usage_characters to zero floor", func(t *testing.T) {
		c, w := makeContext()
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		payload := `{"data":{"audio":"48656c6c6f"},"extra_info":{"usage_characters":-500},"base_resp":{"status_code":0}}`
		usageAny, apiErr := handleTTSResponse(c, makeHTTPResp(payload), info)
		require.Nil(t, apiErr)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "Hello", w.Body.String())
		u, ok := usageAny.(*dto.Usage)
		require.True(t, ok)
		assert.Equal(t, 0, u.PromptTokens)
	})
}
