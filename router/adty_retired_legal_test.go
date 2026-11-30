package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func TestRetiredLegalPageReturns404BeforeFrontend(t *testing.T) {
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if c.Request.Host == "owner.main.test" {
			c.Set(service.AdtySiteContextKey, &model.AdtySite{Id: 1})
		}
	})
	SetWebRouter(engine, WebAssets{IndexPage: []byte("SPA")}, nil)
	for _, host := range []string{"main.test", "owner.main.test"} {
		for _, path := range []string{"/refund-policy", "/refund-policy/?lang=zh-CN"} {
			res := httptest.NewRecorder()
			engine.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
			if res.Code != http.StatusNotFound {
				t.Errorf("%s%s: want 404, got %d", host, path, res.Code)
			}
		}
	}
}
