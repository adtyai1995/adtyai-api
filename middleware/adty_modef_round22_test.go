package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R22_02_CaseFoldedBillingSensitivePathsRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name string
		path string
		body string
	}{
		{
			name: "claude uppercase INFERENCE_GEO",
			path: "/v1/messages",
			body: `{"model":"claude-sonnet-4-5","max_tokens":64,"INFERENCE_GEO":"us","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "claude uppercase OUTPUT_CONFIG",
			path: "/v1/messages",
			body: `{"model":"claude-sonnet-4-5","max_tokens":64,"OUTPUT_CONFIG":{"effort":"max"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "claude uppercase output_config.EFFORT",
			path: "/v1/messages",
			body: `{"model":"claude-sonnet-4-5","max_tokens":64,"output_config":{"EFFORT":"max"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "openai chat uppercase IMAGECONFIG",
			path: "/v1/chat/completions",
			body: `{"model":"gemini-2.5-flash-image","IMAGECONFIG":{"imageSize":"4K"},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "openai chat uppercase EXTRA_BODY",
			path: "/v1/chat/completions",
			body: `{"model":"gemini-2.5-flash","EXTRA_BODY":{"google":{"thinking_config":{"thinking_budget":16384}}},"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name: "openai chat uppercase extra_body.google.IMAGE_CONFIG",
			path: "/v1/chat/completions",
			body: `{"model":"gemini-2.5-flash-image","extra_body":{"google":{"IMAGE_CONFIG":{"image_size":"4K"}}},"messages":[{"role":"user","content":"hi"}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			c.Request = req
			Distribute()(c)
			assert.Equal(t, http.StatusBadRequest, w.Code, "path=%s body=%s resp=%s", tc.path, tc.body, w.Body.String())
		})
	}
}
