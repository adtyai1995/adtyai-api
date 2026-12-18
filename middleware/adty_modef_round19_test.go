package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R19_01_02_DistributeRejectsUnsafeModelsAndGeminiPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runDistribute := func(method, target, rawPath, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if rawPath != "" {
			req.URL.RawPath = rawPath
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		c.Request = req
		Distribute()(c)
		return w
	}

	// 1. Traversal / query injection in JSON model field -> 400 before channel selection.
	rec := runDistribute(http.MethodPost, "/v1/embeddings", "", `{"model":"text-embedding-3-small@x:1/../text-embedding-3-large","input":"hi"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = runDistribute(http.MethodPost, "/v1/chat/completions", "", `{"model":"gemini-2.5-flash-lite-thinking-0/../gemini-2.5-pro","messages":[]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 2. Gemini path traversal, encoded slash, and unapproved RPC actions -> 400.
	badGemini := []struct {
		target  string
		rawPath string
	}{
		{"/v1beta/models/gemini-2.5-flash-lite:x/../gemini-2.5-pro:generateContent", ""},
		{"/v1/models/gemini-2.5-flash-lite:x/../gemini-2.5-pro:generateContent", ""},
		{"/v1beta/models/gemini-2.5-flash-lite:evilAction", ""},
		{"/v1/models/gemini-2.5-flash-lite:evilAction", ""},
		{"/v1beta/models/gemini-2.5-flash-lite:generateContent", "/v1beta/models/gemini-2.5-flash%2F..%2Fgemini-2.5-pro:generateContent"},
	}
	for _, tc := range badGemini {
		w := runDistribute(http.MethodPost, tc.target, tc.rawPath, `{"contents":[{"parts":[{"text":"hi"}]}]}`)
		assert.Equal(t, http.StatusBadRequest, w.Code, "target=%q rawPath=%q", tc.target, tc.rawPath)
	}
}
