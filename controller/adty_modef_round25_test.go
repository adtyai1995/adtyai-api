package controller

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R25_03_SanitizePublicHomePageBlocksIDNPlatformBypass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	site := &model.AdtySite{Subdomain: "demo", RootDomain: "example.com"}

	for _, target := range []string{
		"https://www.adtyai。com/",
		"https://www.adtyai．com/",
		"https://www.adtyai.com。/",
		"https://www.ａｄｔｙａｉ.com/",
		"https://demo。example.com/",
		"https://demo.example.com。/",
		"https://www.adtyai.com../",
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/home_page_content", nil)
		c.Request.Host = "demo.example.com"
		assert.Equal(t, "", sanitizePublicHomePageContent(c, site, target), "target=%q must be stripped", target)
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/home_page_content", nil)
	c.Request.Host = "demo.example.com"
	assert.Equal(t, "https://landing.external.org/", sanitizePublicHomePageContent(c, site, "https://landing.external.org/"))
}

func TestModeF_R25_04_PaginationHelpersGuardOverflow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, rawPage := range []string{"922337203685477581", "922337203685477582"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/test?p="+rawPage+"&page_size=20", nil)
		_, pageSize, offset := parseAdtyPagination(c, 20, 100)
		assert.Equal(t, 20, pageSize)
		assert.Equal(t, math.MaxInt, offset, "page=%s must clamp offset to math.MaxInt", rawPage)
	}
}
