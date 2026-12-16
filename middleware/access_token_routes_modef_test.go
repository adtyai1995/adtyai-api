package middleware

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_04_UptimeProbeModelsPATRuleRegistered(t *testing.T) {
	rule, ok := accessTokenRouteRules["GET /api/uptime/probe/models"]
	require.True(t, ok, "NEW-P2-04: GET /api/uptime/probe/models must be registered in accessTokenRouteRules")
	assert.Equal(t, accessTokenRuleScope, rule.kind)
	assert.Equal(t, "option:read", rule.scope)
}

func TestModeF_P2_05_MonitorAndUptimeRouteRulesAndSubsiteBlock(t *testing.T) {
	for _, route := range []string{
		"GET /api/uptime/sources",
		"POST /api/uptime/sources/test",
		"POST /api/uptime/sources/sync",
		"GET /api/uptime/statistics",
		"GET /api/option/monitor",
		"PATCH /api/option/monitor",
	} {
		rule, ok := accessTokenRouteRules[route]
		require.True(t, ok, "route %s must be explicitly registered", route)
		assert.Equal(t, accessTokenRuleSession, rule.kind, "route %s must be session-only", route)
	}
	statusRule, ok := accessTokenRouteRules["GET /api/uptime/status"]
	require.True(t, ok)
	assert.Equal(t, accessTokenRuleScope, statusRule.kind)
	assert.Equal(t, "profile:read", statusRule.scope)

	assert.True(t, adtyPlatformSubdomainAdminAPI("/api/uptime/sources"))
	assert.True(t, adtyPlatformSubdomainAdminAPI("/api/uptime/sources/sync"))
	assert.True(t, adtyPlatformSubdomainAdminAPI("/api/uptime/statistics"))
	assert.False(t, adtyPlatformSubdomainAdminAPI("/api/uptime/status"))
}
