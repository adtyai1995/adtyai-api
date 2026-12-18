package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R22_01_CloneRequestHeadersFoldsMultiValueHeadersForBillingExpr(t *testing.T) {
	gin.SetMode(gin.TestMode)

	expr := `header("anthropic-beta") contains "fast-mode-2026-02-01" ? 6 : 1`

	t.Run("second Anthropic-Beta line preserved", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req.Header.Add("Anthropic-Beta", "prompt-caching-2024-07-31")
		req.Header.Add("Anthropic-Beta", "fast-mode-2026-02-01")
		c.Request = req

		headers := cloneRequestHeaders(c)
		require.NotNil(t, headers)
		assert.Equal(t, "prompt-caching-2024-07-31,fast-mode-2026-02-01", headers["Anthropic-Beta"])

		_, trace, err := billingexpr.RunExprByHashWithRequest(expr, "r22-beta-multi", billingexpr.TokenParams{P: 1000000, C: 0, Len: 1000000}, billingexpr.RequestInput{
			Headers: headers,
		})
		require.NoError(t, err)
		assert.Equal(t, "6", trace.CostDec.String())
	})

	t.Run("empty first header line does not hide second line", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req.Header.Add("Anthropic-Beta", "   ")
		req.Header.Add("Anthropic-Beta", "fast-mode-2026-02-01")
		c.Request = req

		headers := cloneRequestHeaders(c)
		require.NotNil(t, headers)
		assert.Equal(t, "fast-mode-2026-02-01", headers["Anthropic-Beta"])

		_, trace, err := billingexpr.RunExprByHashWithRequest(expr, "r22-beta-empty-first", billingexpr.TokenParams{P: 1000000, C: 0, Len: 1000000}, billingexpr.RequestInput{
			Headers: headers,
		})
		require.NoError(t, err)
		assert.Equal(t, "6", trace.CostDec.String())
	})
}
