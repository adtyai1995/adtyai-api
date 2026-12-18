package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestModeF_R19_04_CheckAdtySiteDomainNowRateLimitsPerOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origNow := adtyDomainCheckRateNow
	now := time.Unix(1800000000, 0)
	adtyDomainCheckRateNow = func() time.Time { return now }
	adtyDomainCheckRateMu.Lock()
	adtyDomainCheckRateEvents = make(map[int][]time.Time)
	adtyDomainCheckRateMu.Unlock()
	t.Cleanup(func() {
		adtyDomainCheckRateNow = origNow
		adtyDomainCheckRateMu.Lock()
		adtyDomainCheckRateEvents = make(map[int][]time.Time)
		adtyDomainCheckRateMu.Unlock()
	})

	for i := 0; i < adtyDomainCheckRateBurst; i++ {
		allowed, _ := allowAdtyDomainCheckByOwner(9001)
		assert.True(t, allowed, "attempt %d within burst should be allowed", i+1)
	}

	// Next request from the same owner must return HTTP 429 with Retry-After.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/adty/site/domains/42/check", nil)
	c.Params = gin.Params{{Key: "id", Value: "42"}}
	c.Set("id", 9001)
	CheckAdtySiteDomainNow(c)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))

	// A different owner is unaffected.
	allowedOther, _ := allowAdtyDomainCheckByOwner(9002)
	assert.True(t, allowedOther)

	// After the rate window passes, the original owner is allowed again.
	now = now.Add(adtyDomainCheckRateWindow + time.Second)
	allowedLater, _ := allowAdtyDomainCheckByOwner(9001)
	assert.True(t, allowedLater)
}
