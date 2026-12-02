package middleware

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRound5P1_02_PlatformUserAdminAPIsBlockedOnMainAPIAndSubsiteHosts(t *testing.T) {
	blocked := []string{
		"/api/user",
		"/api/user/",
		"/api/user/search",
		"/api/user/sites",
		"/api/user/manage",
		"/api/user/2fa/stats",
		"/api/user/42",
		"/api/user/42/reset-password",
		"/api/user/42/2fa",
		"/api/user/42/bindings/email",
	}
	for _, p := range blocked {
		assert.True(t, adtyPlatformSubdomainAdminAPI(p), "platform user admin path %s must be blocked on main API / subsite hosts", p)
	}

	allowed := []string{
		"/api/user/self",
		"/api/user/self/delete",
		"/api/user/login",
		"/api/user/register",
		"/api/user/reset",
		"/api/user/auth/methods",
		"/api/user/groups",
		"/api/user/models",
		"/api/user/pay",
		"/api/user/sessions",
		"/api/user/access_tokens",
		"/api/user/setting",
		"/api/user/2fa/status",
		"/api/user/2fa/setup",
		"/api/user/bepusdt/callback",
		"/api/user/epay/notify/1",
		"/api/user/referral/profile",
	}
	for _, p := range allowed {
		assert.False(t, adtyPlatformSubdomainAdminAPI(p), "customer/public user path %s must stay allowed", p)
	}
}
