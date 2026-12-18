package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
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

func TestModeF_R6_02_MultiPermissionRouteAllowsExtraScopePAT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const testPath = "/api/adty/admin/test-any-perm-modef-r6"
	const key = "GET " + testPath

	DeclareAccessTokenAnyPermissionRoute(http.MethodGet, testPath, authz.AdtyPaymentRead, authz.AdtyPaymentOperate)
	t.Cleanup(func() {
		permissionRouteRulesMu.Lock()
		delete(permissionRouteRules, key)
		permissionRouteRulesMu.Unlock()
	})

	rule, ok := AccessTokenRouteRule(key)
	require.True(t, ok)
	assert.Equal(t, "scope", rule.Kind())
	assert.Equal(t, "adty_payment:read", rule.Scope())
	assert.Equal(t, []string{"adty_payment:read", "adty_payment:operate"}, rule.Scopes())

	checkScope := func(tokenScopes []string) bool {
		w := httptest.NewRecorder()
		engine := gin.New()
		allowed := false
		engine.GET(testPath, func(c *gin.Context) {
			tok := &model.UserAccessToken{ScopeVersion: model.AccessTokenScopeVersion}
			require.NoError(t, tok.SetScopes(tokenScopes))
			lookup := &accessTokenLookup{
				token: tok,
				user:  &model.UserBase{Id: 1, Role: common.RoleAdminUser, Status: common.UserStatusEnabled},
			}
			allowed = enforceAccessTokenRoute(c, lookup, true)
		})
		req := httptest.NewRequest(http.MethodGet, testPath, nil)
		engine.ServeHTTP(w, req)
		return allowed
	}

	assert.True(t, checkScope([]string{"adty_payment:read"}), "primary scope must pass")
	assert.True(t, checkScope([]string{"adty_payment:operate"}), "extra permission scope must pass")
	assert.False(t, checkScope([]string{"profile:read"}), "unrelated scope must be denied")
}
