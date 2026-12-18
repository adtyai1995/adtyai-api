package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R22_04_MjModeClearEnabledBlocksAllBypasses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	InitHttpClient()

	orig := setting.GetMjModeClearEnabled()
	setting.MjModeClearEnabled = true
	t.Cleanup(func() { setting.MjModeClearEnabled = orig })

	cases := []struct {
		name           string
		payload        string
		forbiddenToken string
	}{
		{
			name:           "uppercase and unicode dash flags stripped",
			payload:        `{"prompt":"a cat --TURBO —turbo –fast ―relax −turbo --Fast","mode":"TURBO"}`,
			forbiddenToken: "turbo",
		},
		{
			name:           "nested flag does not reassemble into --turbo",
			payload:        `{"prompt":"a cat --t--turbourbo --f--fastast"}`,
			forbiddenToken: "--turbo",
		},
		{
			name:           "repeated adjacent flags stripped",
			payload:        `{"prompt":"sunset --turbo--fast --relax"}`,
			forbiddenToken: "fast",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured map[string]any
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				_ = common.Unmarshal(body, &captured)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":1,"description":"ok","result":"task-1"}`))
			}))
			t.Cleanup(upstream.Close)

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			req := httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", strings.NewReader(tc.payload))
			req.Header.Set("Content-Type", "application/json")
			c.Request = req

			_, _, err := DoMidjourneyHttpRequest(c, 5*time.Second, upstream.URL+"/mj/submit/imagine")
			require.NoError(t, err)
			require.NotNil(t, captured)
			_, hasMode := captured["mode"]
			assert.False(t, hasMode, "mode field must be stripped when MjModeClearEnabled is true")

			prompt, _ := captured["prompt"].(string)
			lowerPrompt := strings.ToLower(prompt)
			assert.NotContains(t, lowerPrompt, "--turbo")
			assert.NotContains(t, lowerPrompt, "--fast")
			assert.NotContains(t, lowerPrompt, "--relax")
			assert.NotContains(t, lowerPrompt, "—turbo")
			assert.NotContains(t, lowerPrompt, "–fast")
			assert.NotContains(t, lowerPrompt, "―relax")
			assert.NotContains(t, lowerPrompt, "−turbo")
			if tc.forbiddenToken == "turbo" || tc.forbiddenToken == "fast" {
				assert.NotContains(t, lowerPrompt, tc.forbiddenToken)
			}
		})
	}
}
