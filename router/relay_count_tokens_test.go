package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_P1_08_V1ModelsCountTokensReturns404BeforeAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	SetRelayRouter(engine)

	for _, path := range []string{
		"/v1/models/gemini-2.5-pro:countTokens",
		"/v1beta/models/gemini-2.5-pro:countTokens",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		engine.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code, "path %s must return 404 before TokenAuth/Distribute", path)
	}
}
