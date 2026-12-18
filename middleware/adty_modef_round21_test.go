package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R21_01_GeminiUnicodeEscapedSnakeKeysRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runGemini := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		Distribute()(c)
		return w
	}

	cases := []struct {
		name string
		body string
	}{
		{
			name: "escaped underscore in image_config alongside decoy imageConfig",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"imageConfig":{"imageSize":"1K"},"image\u005fconfig":{"image\u005fsize":"4K"}}}`,
		},
		{
			name: "escaped underscore in uppercase GENERATION_CONFIG",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"GENERATION\u005fCONFIG":{"image\u005fconfig":{"image\u005fsize":"4K"}}}`,
		},
		{
			name: "escaped underscore generation_config conflicts with generationConfig",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"imageConfig":{"imageSize":"1K"}},"generation\u005fconfig":{"image\u005fconfig":{"image\u005fsize":"4K"}}}`,
		},
		{
			name: "escaped mixed-case thinking_config conflict",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingBudget":0},"THINKING\u005fCONFIG":{"THINKING\u005fBUDGET":24576}}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := runGemini(tc.body)
			assert.Equal(t, http.StatusBadRequest, w.Code, "body=%s resp=%s", tc.body, w.Body.String())
		})
	}
}
