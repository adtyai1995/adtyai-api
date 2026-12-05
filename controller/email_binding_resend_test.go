package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestEmailBindingResendTooSoonIsAThrottleNotAnInternalError(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)

	// The cooldown error may arrive wrapped by callers.
	writeSecurityOperationError(c, fmt.Errorf("resend: %w", model.ErrEmailBindingResendTooSoon))

	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "EMAIL_BINDING_RESEND_TOO_SOON")
	assert.NotContains(t, w.Body.String(), "AUTH_INTERNAL_ERROR")
}
