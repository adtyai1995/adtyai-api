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
