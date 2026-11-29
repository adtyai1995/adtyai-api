package helper

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type trackingReadCloser struct {
	reader io.Reader
	reads  int
}

func (r *trackingReadCloser) Read(p []byte) (int, error) {
	r.reads++
	return r.reader.Read(p)
}

func (r *trackingReadCloser) Close() error { return nil }

type errReadCloser struct{}

func (errReadCloser) Read([]byte) (int, error) { return 0, errors.New("body must not be read") }
func (errReadCloser) Close() error             { return nil }

func TestResolveIncomingBillingExprRequestInputReadsBodyFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("readsBody=false skips reading body and gemini normalization while keeping headers", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", errReadCloser{})
		c.Request.Header.Set("Content-Type", "application/json")

		info := &relaycommon.RelayInfo{
			RelayMode:      relayconstant.RelayModeGemini,
			Request:        &dto.GeminiChatRequest{},
			RequestHeaders: map[string]string{"Anthropic-Beta": "fast-mode"},
		}

		input, err := ResolveIncomingBillingExprRequestInput(c, info, false)
		require.NoError(t, err)
		assert.Empty(t, input.Body, "large request body must not be read or retained when expression does not use param()")
		assert.Equal(t, map[string]string{"Anthropic-Beta": "fast-mode"}, input.Headers)
	})

	t.Run("readsBody=true reads body and normalizes snake_case gemini fields", func(t *testing.T) {
		rawBody := `{"generation_config":{"thinking_config":{"thinking_budget":1024},"image_config":{"image_size":"2K"}}}`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(rawBody))
		c.Request.Header.Set("Content-Type", "application/json")

		info := &relaycommon.RelayInfo{
			RelayMode:      relayconstant.RelayModeGemini,
			Request:        &dto.GeminiChatRequest{},
			RequestHeaders: map[string]string{"X-Trace": "1"},
		}

		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "1", input.Headers["X-Trace"])
		assert.Contains(t, string(input.Body), `"generationConfig"`)
		assert.Contains(t, string(input.Body), `"thinkingBudget":1024`)
		assert.Contains(t, string(input.Body), `"imageSize":"2K"`)
	})

	t.Run("ModelPriceHelper skips body read without param() and reads body with param()", func(t *testing.T) {
		// Case 1: built-in gpt-4.1 does not reference param() -> must not read or retain large body.
		largePayload := `{"model":"gpt-4.1","messages":[{"role":"user","content":"` + strings.Repeat("a", 64*1024) + `"}]}`
		tracker := &trackingReadCloser{reader: bytes.NewReader([]byte(largePayload))}
		c1, _ := gin.CreateTestContext(httptest.NewRecorder())
		c1.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", tracker)
		c1.Request.Header.Set("Content-Type", "application/json")

		info1 := &relaycommon.RelayInfo{
			OriginModelName: "gpt-4.1",
			UsingGroup:      "default",
			RequestHeaders:  map[string]string{"X-Test": "no-param"},
		}
		_, err := ModelPriceHelper(c1, info1, 1000, nil)
		require.NoError(t, err)
		assert.Equal(t, 0, tracker.reads, "body reader must not be touched when expression does not use param()")
		require.NotNil(t, info1.BillingRequestInput)
		assert.Empty(t, info1.BillingRequestInput.Body)
		assert.Equal(t, "no-param", info1.BillingRequestInput.Headers["X-Test"])

		// Case 2: built-in dall-e-3 uses param("size") and param("quality") -> reads body and applies multiplier.
		dalleBody := `{"model":"dall-e-3","prompt":"cat","size":"1792x1024","quality":"hd"}`
		c2, _ := gin.CreateTestContext(httptest.NewRecorder())
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(dalleBody))
		c2.Request.Header.Set("Content-Type", "application/json")
		common.SetContextKey(c2, constant.ContextKeyAutoGroup, "default")

		info2 := &relaycommon.RelayInfo{
			OriginModelName: "dall-e-3",
			UsingGroup:      "default",
		}
		priceData, err := ModelPriceHelper(c2, info2, 0, nil)
		require.NoError(t, err)
		// $0.12 * 500000 = 60000 quota
		assert.Equal(t, 60000, priceData.QuotaToPreConsume)
		require.NotNil(t, info2.BillingRequestInput)
		assert.NotEmpty(t, info2.BillingRequestInput.Body)
	})
}
