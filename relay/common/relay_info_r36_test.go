package common

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayInfoConvOptionsResponsesPromptCaching(t *testing.T) {
	nativeURL := constant.GetChannelBaseURL(constant.ChannelTypeAnthropic)

	native := &RelayInfo{
		ChannelMeta: &ChannelMeta{
			ChannelType:    constant.ChannelTypeAnthropic,
			ChannelBaseUrl: nativeURL + "/",
		},
	}
	assert.True(t, native.ConvOptions().Claude.ResponsesPromptCaching)

	custom := &RelayInfo{
		ChannelMeta: &ChannelMeta{
			ChannelType:    constant.ChannelTypeAnthropic,
			ChannelBaseUrl: "https://proxy.example.com",
		},
	}
	assert.False(t, custom.ConvOptions().Claude.ResponsesPromptCaching)

	other := &RelayInfo{
		ChannelMeta: &ChannelMeta{
			ChannelType:    constant.ChannelTypeOpenAI,
			ChannelBaseUrl: nativeURL,
		},
	}
	assert.False(t, other.ConvOptions().Claude.ResponsesPromptCaching)
}

func TestCloneRequestHeadersAndParamOverrideFilterSensitiveHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer sk-gateway-secret")
	req.Header.Set("X-Api-Key", "sk-anthropic-secret")
	req.Header.Set("X-Goog-Api-Key", "AIza-secret")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Mj-Api-Secret", "mj-secret")
	req.Header.Set("Sec-WebSocket-Protocol", "realtime, openai-insecure-api-key.sk-secret")
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Anthropic-Beta", "fast-mode")
	req.Header.Set("X-Custom-Header", "allowed")
	c.Request = req

	cloned := cloneRequestHeaders(c)
	require.NotNil(t, cloned)
	assert.Equal(t, "fast-mode", cloned["Anthropic-Beta"])
	assert.Equal(t, "allowed", cloned["X-Custom-Header"])
	for _, sensitive := range []string{
		"Authorization",
		"X-Api-Key",
		"X-Goog-Api-Key",
		"Cookie",
		"Mj-Api-Secret",
		"Sec-WebSocket-Protocol",
		"Proxy-Authorization",
	} {
		_, exists := cloned[sensitive]
		assert.False(t, exists, "sensitive header %s should not be cloned", sensitive)
	}

	ctxHeaders := buildRequestHeadersContext(map[string]string{
		"Authorization":          "Bearer sk-secret",
		"X-Api-Key":              "sk-secret",
		"X-Goog-Api-Key":         "goog-secret",
		"Cookie":                 "sid=1",
		"Mj-Api-Secret":          "mj-secret",
		"Sec-WebSocket-Protocol": "openai-insecure-api-key.sk-1",
		"Proxy-Authorization":    "Basic 123",
		"X-Custom-Header":        "allowed",
	})
	assert.Equal(t, map[string]any{"x-custom-header": "allowed"}, ctxHeaders)
}

func TestValidateBasicTaskRequestMultipart(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeMultipartCtx := func(fields map[string]string) (*gin.Context, *RelayInfo) {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for k, v := range fields {
			require.NoError(t, writer.WriteField(k, v))
		}
		require.NoError(t, writer.Close())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", &body)
		c.Request.Header.Set("Content-Type", writer.FormDataContentType())
		return c, &RelayInfo{TaskRelayInfo: &TaskRelayInfo{}}
	}

	t.Run("accepts multipart seconds without json fallback error", func(t *testing.T) {
		c, info := makeMultipartCtx(map[string]string{
			"prompt":      "ocean waves",
			"model":       "veo",
			"seconds":     "10",
			"custom_flag": "true",
		})
		taskErr := ValidateBasicTaskRequest(c, info, "text_to_video")
		require.Nil(t, taskErr)
		req, err := GetTaskRequest(c)
		require.NoError(t, err)
		assert.Equal(t, "ocean waves", req.Prompt)
		assert.Equal(t, 10, req.Duration)
		assert.Equal(t, "10", req.Seconds)
		_, leaked := req.Metadata["seconds"]
		assert.False(t, leaked)
		assert.Equal(t, "true", req.Metadata["custom_flag"])
	})

	t.Run("accepts multipart duration", func(t *testing.T) {
		c, info := makeMultipartCtx(map[string]string{
			"prompt":   "ocean waves",
			"duration": "12",
		})
		taskErr := ValidateBasicTaskRequest(c, info, "text_to_video")
		require.Nil(t, taskErr)
		req, err := GetTaskRequest(c)
		require.NoError(t, err)
		assert.Equal(t, 12, req.Duration)
	})

	t.Run("rejects out-of-range duration and negative seconds", func(t *testing.T) {
		c1, info1 := makeMultipartCtx(map[string]string{"prompt": "p", "duration": "99999"})
		assert.NotNil(t, ValidateBasicTaskRequest(c1, info1, "text_to_video"))

		c2, info2 := makeMultipartCtx(map[string]string{"prompt": "p", "seconds": "-5", "duration": "10"})
		assert.NotNil(t, ValidateBasicTaskRequest(c2, info2, "text_to_video"))
	})
}
