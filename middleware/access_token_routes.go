package middleware

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
)

type accessTokenRuleKind int

const (
	// accessTokenRuleScope requires the token to carry scope.
	accessTokenRuleScope accessTokenRuleKind = iota + 1
	// accessTokenRuleAny accepts every valid scoped token; the handler applies
	// its own checks.
	accessTokenRuleAny
	// accessTokenRuleSession rejects every access token, legacy ones included.
	accessTokenRuleSession
)

type accessTokenRouteRule struct {
	kind        accessTokenRuleKind
	scope       string
	extraScopes []string
}

func (rule accessTokenRouteRule) equal(other accessTokenRouteRule) bool {
	return rule.kind == other.kind && rule.scope == other.scope && slices.Equal(rule.extraScopes, other.extraScopes)
}

var (
	accessTokenAnyRule     = accessTokenRouteRule{kind: accessTokenRuleAny}
	accessTokenSessionRule = accessTokenRouteRule{kind: accessTokenRuleSession}
)

func accessTokenScopeRule(scope string) accessTokenRouteRule {
	return accessTokenRouteRule{kind: accessTokenRuleScope, scope: scope}
}

func accessTokenScopesRule(scopes ...string) accessTokenRouteRule {
	clean := make([]string, 0, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" || slices.Contains(clean, s) {
			continue
		}
		clean = append(clean, s)
	}
	if len(clean) == 0 {
		return accessTokenRouteRule{}
	}
	rule := accessTokenRouteRule{kind: accessTokenRuleScope, scope: clean[0]}
	if len(clean) > 1 {
		rule.extraScopes = clean[1:]
	}
	return rule
}

// accessTokenRouteRules declares the token rule of every dashboard route that
// is not guarded by RequirePermission, keyed by method and gin full path.
// Permission-guarded routes declare themselves through
// DeclareAccessTokenPermissionRoute when they are registered.
var accessTokenRouteRules = map[string]accessTokenRouteRule{
	// router/api-router.go: top level
	"GET /api/uptime/status":            accessTokenScopeRule("profile:read"),
	"GET /api/uptime/probe/models":      accessTokenScopeRule("option:read"),
	"POST /api/uptime/probe":            accessTokenScopeRule("option:write"),
	"GET /api/uptime/sources":           accessTokenSessionRule,
	"POST /api/uptime/sources/test":     accessTokenSessionRule,
	"POST /api/uptime/sources/sync":     accessTokenSessionRule,
	"GET /api/uptime/statistics":        accessTokenSessionRule,
	"GET /api/models":                   accessTokenScopeRule("profile:read"),
	"GET /api/status/test":              accessTokenScopeRule("log:read"),
	"GET /api/pricing":                  accessTokenAnyRule,
	"POST /api/oauth/email/bind/start":  accessTokenSessionRule,
	"POST /api/oauth/email/bind/resend": accessTokenSessionRule,
	"POST /api/oauth/email/bind":        accessTokenSessionRule,
	"GET /api/verify/methods":           accessTokenSessionRule,
	"POST /api/verify":                  accessTokenSessionRule,
	"POST /api/verify/email-code":       accessTokenSessionRule,

	// router/api-router.go: /api/user (self)
	"GET /api/user/sessions":                accessTokenSessionRule,
	"DELETE /api/user/sessions/:sid":        accessTokenSessionRule,
	"POST /api/user/sessions/revoke-others": accessTokenSessionRule,
	"GET /api/user/groups":                  accessTokenScopeRule("profile:read"),
	"GET /api/user/self/groups":             accessTokenScopeRule("profile:read"),
	"GET /api/user/self":                    accessTokenScopeRule("profile:read"),
	"GET /api/user/models":                  accessTokenScopeRule("profile:read"),
	"PUT /api/user/self":                    accessTokenScopeRule("profile:write"),
	"DELETE /api/user/self":                 accessTokenSessionRule,
	"POST /api/user/self/deletion-code":     accessTokenSessionRule,
	"GET /api/user/self/delete-precheck":    accessTokenSessionRule,
	"GET /api/user/access_tokens":           accessTokenSessionRule,
	"GET /api/user/access_tokens/catalog":   accessTokenSessionRule,
	"GET /api/user/access_tokens/scopes":    accessTokenSessionRule,
	"POST /api/user/access_tokens":          accessTokenSessionRule,
	"PATCH /api/user/access_tokens/:id":     accessTokenSessionRule,
	"DELETE /api/user/access_tokens/:id":    accessTokenSessionRule,
	"POST /api/user/pay":                    accessTokenScopeRule("wallet:write"),
	"PUT /api/user/setting":                 accessTokenScopeRule("profile:write"),
	"GET /api/user/2fa/status":              accessTokenScopeRule("account_security:read"),
	"POST /api/user/2fa/setup":              accessTokenSessionRule,
	"POST /api/user/2fa/enable":             accessTokenSessionRule,
	"POST /api/user/2fa/disable":            accessTokenSessionRule,
	"POST /api/user/2fa/backup_codes":       accessTokenSessionRule,

	// router/api-router.go: /api/user (admin)
	// Per G.14 / security rules, every admin user mutation requires a live browser
	// session + step-up proof and must unconditionally reject PATs.
	"GET /api/user/":                              accessTokenScopeRule("user:read"),
	"GET /api/user/search":                        accessTokenScopeRule("user:read"),
	"GET /api/user/sites":                         accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/bindings/:binding_type": accessTokenSessionRule,
	"GET /api/user/:id":                           accessTokenScopeRule("user:read"),
	"POST /api/user/":                             accessTokenSessionRule,
	"POST /api/user/manage":                       accessTokenSessionRule,
	"PUT /api/user/":                              accessTokenSessionRule,
	"DELETE /api/user/:id":                        accessTokenSessionRule,
	"GET /api/user/2fa/stats":                     accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/2fa":                    accessTokenSessionRule,

	// router/api-router.go: /api/option
	"GET /api/option/":                          accessTokenScopeRule("option:read"),
	"GET /api/option/monitor":                   accessTokenSessionRule,
	"PATCH /api/option/monitor":                 accessTokenSessionRule,
	"GET /api/option/request_policy":            accessTokenScopeRule("option:read"),
	"PATCH /api/option/request_policy":          accessTokenSessionRule,
	"PUT /api/option/":                          accessTokenScopeRule("option:write"),
	"GET /api/option/model_pricing":             accessTokenScopeRule("option:read"),
	"GET /api/option/model_pricing/issues":      accessTokenScopeRule("option:read"),
	"PATCH /api/option/model_pricing":           accessTokenSessionRule,
	"POST /api/option/model_pricing/convert":    accessTokenScopeRule("option:read"),
	"POST /api/option/model_pricing/preview":    accessTokenScopeRule("option:read"),
	"GET /api/option/channel_affinity_cache":    accessTokenScopeRule("option:read"),
	"DELETE /api/option/channel_affinity_cache": accessTokenScopeRule("option:write"),

	"GET /api/ratio_sync/channels": accessTokenScopeRule("option:read"),
	"POST /api/ratio_sync/fetch":   accessTokenScopeRule("option:write"),

	// router/api-router.go: /api/performance, /api/system-task, /api/system-info
	"GET /api/performance/stats":                   accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/disk_cache":           accessTokenScopeRule("ops:write"),
	"POST /api/performance/reset_stats":            accessTokenScopeRule("ops:write"),
	"POST /api/performance/gc":                     accessTokenScopeRule("ops:write"),
	"GET /api/performance/logs":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/logs":                 accessTokenScopeRule("ops:write"),
	"POST /api/system-task/log-cleanup":            accessTokenScopeRule("ops:write"),
	"POST /api/system-task/:task_id/cancel":        accessTokenScopeRule("ops:write"),
	"GET /api/system-task/list":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/system-task/history":              accessTokenScopeRule("ops:write"),
	"GET /api/system-task/current":                 accessTokenScopeRule("ops:read"),
	"GET /api/system-task/:task_id":                accessTokenScopeRule("ops:read"),
	"GET /api/system-info/instances":               accessTokenScopeRule("ops:read"),
	"DELETE /api/system-info/stale-instances":      accessTokenScopeRule("ops:write"),
	"DELETE /api/system-info/instances/:node_name": accessTokenScopeRule("ops:write"),

	// router/api-router.go: /api/plugin/task
	"GET /api/plugin/task":                           accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task":                          accessTokenSessionRule,
	"PUT /api/plugin/task":                           accessTokenSessionRule,
	"GET /api/plugin/task/runtime/status":            accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/marketplace/sources":       accessTokenScopeRule("plugin:read"),
	"PUT /api/plugin/task/marketplace/sources":       accessTokenSessionRule,
	"GET /api/plugin/task/:key":                      accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/icon":                 accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/versions":             accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task/:key/activate":            accessTokenSessionRule,
	"POST /api/plugin/task/:key/status":              accessTokenSessionRule,
	"POST /api/plugin/task/:key/dryrun":              accessTokenSessionRule,
	"DELETE /api/plugin/task/:key/versions/:version": accessTokenSessionRule,

	// router/channel-router.go: channel secret disclosure requires a live browser session.
	"POST /api/channel/:id/key": accessTokenSessionRule,

	// router/authz-router.go
	"GET /api/authz/catalog": accessTokenScopeRule("user:read"),

	// router/api-router.go: /api/token
	"GET /api/token/":            accessTokenScopeRule("api_key:read"),
	"GET /api/token/search":      accessTokenScopeRule("api_key:read"),
	"GET /api/token/:id":         accessTokenScopeRule("api_key:read"),
	"POST /api/token/:id/key":    accessTokenSessionRule,
	"POST /api/token/":           accessTokenScopeRule("api_key:write"),
	"PUT /api/token/":            accessTokenScopeRule("api_key:write"),
	"DELETE /api/token/:id":      accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch":      accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch/keys": accessTokenSessionRule,

	// router/api-router.go: /api/audit, /api/log, /api/data
	"GET /api/audit/self":                       accessTokenScopeRule("usage:read"),
	"GET /api/log/":                             accessTokenScopeRule("log:read"),
	"GET /api/log/stat":                         accessTokenScopeRule("log:read"),
	"GET /api/log/self/stat":                    accessTokenScopeRule("usage:read"),
	"GET /api/log/channel_affinity_usage_cache": accessTokenScopeRule("log:read"),
	"GET /api/log/search":                       accessTokenScopeRule("log:read"),
	"GET /api/log/self":                         accessTokenScopeRule("usage:read"),
	"GET /api/log/self/search":                  accessTokenScopeRule("usage:read"),
	"GET /api/log/export":                       accessTokenScopeRule("log:read"),
	"GET /api/log/self/export":                  accessTokenScopeRule("usage:read"),
	"GET /api/data/":                            accessTokenScopeRule("log:read"),
	"GET /api/data/users":                       accessTokenScopeRule("log:read"),
	"GET /api/data/self":                        accessTokenScopeRule("usage:read"),
	"GET /api/data/flow":                        accessTokenScopeRule("log:read"),
	"GET /api/data/flow/self":                   accessTokenScopeRule("log:read"),

	// router/api-router.go: /api/group, /api/prefill_group
	"GET /api/group/":               accessTokenScopeRule("group:read"),
	"GET /api/prefill_group/":       accessTokenScopeRule("group:read"),
	"POST /api/prefill_group/":      accessTokenScopeRule("group:write"),
	"PUT /api/prefill_group/":       accessTokenScopeRule("group:write"),
	"DELETE /api/prefill_group/:id": accessTokenScopeRule("group:write"),

	// router/api-router.go: /api/mj, /api/task
	"GET /api/mj/self":                 accessTokenScopeRule("usage:read"),
	"GET /api/mj/":                     accessTokenScopeRule("log:read"),
	"GET /api/task/self":               accessTokenScopeRule("usage:read"),
	"GET /api/task":                    accessTokenScopeRule("log:read"),
	"GET /api/task/:task_id/artifacts": accessTokenScopeRule("usage:read"),

	// router/api-router.go: /api/vendors, /api/models (admin)
	"POST /api/vendors/operations/preview":  accessTokenScopeRule("model:read"),
	"POST /api/vendors/operations":          accessTokenScopeRule("model:write"),
	"GET /api/vendors/":                     accessTokenScopeRule("model:read"),
	"GET /api/vendors/search":               accessTokenScopeRule("model:read"),
	"GET /api/vendors/:id":                  accessTokenScopeRule("model:read"),
	"POST /api/vendors/":                    accessTokenScopeRule("model:write"),
	"PUT /api/vendors/":                     accessTokenScopeRule("model:write"),
	"DELETE /api/vendors/:id":               accessTokenScopeRule("model:write"),
	"GET /api/models/sync_upstream/preview": accessTokenScopeRule("model:read"),
	"POST /api/models/sync_upstream":        accessTokenScopeRule("model:write"),
	"POST /api/models/delete":               accessTokenScopeRule("model:write"),
	"GET /api/models/missing":               accessTokenScopeRule("model:read"),
	"GET /api/models/":                      accessTokenScopeRule("model:read"),
	"GET /api/models/search":                accessTokenScopeRule("model:read"),
	"GET /api/models/:id":                   accessTokenScopeRule("model:read"),
	"POST /api/models/":                     accessTokenScopeRule("model:write"),
	"PUT /api/models/":                      accessTokenScopeRule("model:write"),
	"DELETE /api/models/:id":                accessTokenScopeRule("model:write"),
}

var (
	permissionRouteRulesMu       sync.RWMutex
	permissionRouteRules         = map[string]accessTokenRouteRule{}
	sessionPermissionRouteGrants = map[string]authz.Permission{}
)

// Static upstream routes have no later RequirePermission guard. In ADTY mode
// both their token scope and the admin guard use the independent action.
var adtyAccessTokenActionRoutes = map[string]string{
	"GET /api/user/":                              "adty_user:read",
	"GET /api/user/search":                        "adty_user:read",
	"GET /api/user/sites":                         "adty_user:read",
	"GET /api/user/:id":                           "adty_user:read",
	"GET /api/user/2fa/stats":                     "adty_user:read",
	"GET /api/authz/catalog":                      "adty_user:read",
	"GET /api/models/":                            "adty_model:read",
	"GET /api/models/search":                      "adty_model:read",
	"GET /api/models/:id":                         "adty_model:read",
	"GET /api/models/missing":                     "adty_model:read",
	"GET /api/models/sync_upstream/preview":       "adty_model:read",
	"GET /api/vendors/":                           "adty_model:read",
	"GET /api/vendors/search":                     "adty_model:read",
	"GET /api/vendors/:id":                        "adty_model:read",
	"POST /api/vendors/operations/preview":        "adty_model:read",
	"PUT /api/models/":                            "adty_model:write",
	"PUT /api/vendors/":                           "adty_model:write",
	"GET /api/prefill_group/":                     "adty_model:read",
	"PUT /api/prefill_group/":                     "adty_model:write",
	"GET /api/status/test":                        "adty_log:read",
	"GET /api/log/":                               "adty_log:read",
	"GET /api/log/stat":                           "adty_log:read",
	"GET /api/log/channel_affinity_usage_cache":   "adty_log:read",
	"GET /api/log/search":                         "adty_log:read",
	"GET /api/data/":                              "adty_log:read",
	"GET /api/data/users":                         "adty_log:read",
	"GET /api/data/flow":                          "adty_log:read",
	"GET /api/data/flow/self":                     "adty_log:read",
	"GET /api/mj/":                                "adty_log:read",
	"GET /api/task":                               "adty_log:read",
	"GET /api/log/export":                         "adty_log:export",
	"POST /api/models/":                           "adty_model:create",
	"POST /api/vendors/":                          "adty_model:create",
	"POST /api/prefill_group/":                    "adty_model:create",
	"DELETE /api/models/:id":                      "adty_model:delete",
	"POST /api/models/delete":                     "adty_model:delete",
	"DELETE /api/vendors/:id":                     "adty_model:delete",
	"DELETE /api/prefill_group/:id":               "adty_model:delete",
}

// DeclareAccessTokenPermissionRoute records that the authz permission guarding
// a route is also the token scope it requires. It runs while routes are
// registered and panics on conflicting declarations.
func DeclareAccessTokenPermissionRoute(method, fullPath string, permission authz.Permission) {
	DeclareAccessTokenAnyPermissionRoute(method, fullPath, permission)
}

// DeclareAccessTokenAnyPermissionRoute records that a route accepts any of the
// given authz permissions as its required PAT scope. It runs while routes are
// registered and panics on conflicting declarations.
func DeclareAccessTokenAnyPermissionRoute(method, fullPath string, permissions ...authz.Permission) {
	key := method + " " + fullPath
	scopes := make([]string, 0, len(permissions))
	for _, perm := range permissions {
		scopes = append(scopes, service.AccessTokenScopeOf(perm))
	}
	rule := accessTokenScopesRule(scopes...)
	if _, ok := accessTokenRouteRules[key]; ok {
		panic(fmt.Sprintf("access token route %s is declared twice", key))
	}
	permissionRouteRulesMu.Lock()
	defer permissionRouteRulesMu.Unlock()
	if existing, ok := permissionRouteRules[key]; ok && !existing.equal(rule) {
		panic(fmt.Sprintf("access token route %s is declared with %v and %v", key, existing.Scopes(), rule.Scopes()))
	}
	permissionRouteRules[key] = rule
}

// DeclareSessionPermissionRoute records a permission-guarded admin route that
// requires a live browser session (rejecting PATs) while still allowing
// authorized non-root admins via adtyAdminRouteCan + RequirePermission.
func DeclareSessionPermissionRoute(method, fullPath string, permission authz.Permission) {
	key := method + " " + fullPath
	if _, ok := accessTokenRouteRules[key]; ok {
		panic(fmt.Sprintf("access token route %s is declared twice", key))
	}
	permissionRouteRulesMu.Lock()
	defer permissionRouteRulesMu.Unlock()
	if existing, ok := permissionRouteRules[key]; ok && !existing.equal(accessTokenSessionRule) {
		panic(fmt.Sprintf("access token route %s is declared with %s and session", key, existing.Kind()))
	}
	if existingPerm, ok := sessionPermissionRouteGrants[key]; ok && existingPerm != permission {
		panic(fmt.Sprintf("session permission route %s is declared with conflicting permissions", key))
	}
	permissionRouteRules[key] = accessTokenSessionRule
	sessionPermissionRouteGrants[key] = permission
}

// SessionPermissionRouteGrant returns the authz permission for a session-only
// permission-guarded admin route, if declared via DeclareSessionPermissionRoute.
func SessionPermissionRouteGrant(key string) (authz.Permission, bool) {
	permissionRouteRulesMu.RLock()
	defer permissionRouteRulesMu.RUnlock()
	perm, ok := sessionPermissionRouteGrants[key]
	return perm, ok
}

// AccessTokenRouteRule returns the rule for "METHOD /full/path".
func AccessTokenRouteRule(key string) (accessTokenRouteRule, bool) {
	if rule, ok := accessTokenRouteRules[key]; ok {
		if service.AdtyAdminPermissionsEnabled() {
			if key == "POST /api/models/sync_upstream" || key == "POST /api/vendors/operations" {
				return accessTokenAnyRule, true
			}
			if scope := adtyAccessTokenActionRoutes[key]; scope != "" {
				return accessTokenScopeRule(scope), true
			}
		}
		return rule, true
	}
	permissionRouteRulesMu.RLock()
	defer permissionRouteRulesMu.RUnlock()
	rule, ok := permissionRouteRules[key]
	return rule, ok
}

// Scope returns the primary token scope the rule requires, or "" for any/session rules.
func (rule accessTokenRouteRule) Scope() string {
	return rule.scope
}

// Scopes returns all token scopes accepted by this rule (primary first), or nil
// for any/session rules.
func (rule accessTokenRouteRule) Scopes() []string {
	if rule.kind != accessTokenRuleScope || rule.scope == "" {
		return nil
	}
	if len(rule.extraScopes) == 0 {
		return []string{rule.scope}
	}
	out := make([]string, 0, 1+len(rule.extraScopes))
	out = append(out, rule.scope)
	out = append(out, rule.extraScopes...)
	return out
}

// Kind names the rule category: "scope", "any" or "session".
func (rule accessTokenRouteRule) Kind() string {
	switch rule.kind {
	case accessTokenRuleScope:
		return "scope"
	case accessTokenRuleAny:
		return "any"
	case accessTokenRuleSession:
		return "session"
	}
	return ""
}
