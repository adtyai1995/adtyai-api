package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R20_01_GeminiMixedCaseSnakeKeysRejected(t *testing.T) {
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

	maliciousBodies := []struct {
		name string
		body string
	}{
		{
			name: "decoy imageConfig + uppercase IMAGE_CONFIG",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"imageConfig":{"imageSize":"1K"},"IMAGE_CONFIG":{"imageSize":"4K"}}}`,
		},
		{
			name: "uppercase GENERATION_CONFIG bypass",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"GENERATION_CONFIG":{"imageConfig":{"imageSize":"4K"}}}`,
		},
		{
			name: "mixed case THINKING_CONFIG and THINKING_BUDGET",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"THINKING_CONFIG":{"THINKING_BUDGET":24576}}}`,
		},
		{
			name: "decoy thinkingLevel + uppercase THINKING_LEVEL",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW","THINKING_LEVEL":"HIGH"}}}`,
		},
		{
			name: "uppercase MEDIA_RESOLUTION and CANDIDATE_COUNT",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"MEDIA_RESOLUTION":"MEDIA_RESOLUTION_HIGH","CANDIDATE_COUNT":4}}`,
		},
		{
			name: "canonical camel and snake conflict",
			body: `{"contents":[{"parts":[{"text":"hi"}]}],"generationConfig":{"imageConfig":{"imageSize":"1K"},"image_config":{"image_size":"4K"}}}`,
		},
	}

	for _, tc := range maliciousBodies {
		t.Run(tc.name, func(t *testing.T) {
			w := runGemini(tc.body)
			assert.Equal(t, http.StatusBadRequest, w.Code, "body=%s resp=%s", tc.body, w.Body.String())
		})
	}
}
