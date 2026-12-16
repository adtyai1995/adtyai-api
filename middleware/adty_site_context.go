package middleware

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// adtyAPIPathPrefixes identifies API requests for closed-site and custom-domain handling.
// "/pg/" is official keep-list classification of the retired Playground
// namespace, not a registered user feature. See docs/adty/deleted-features.md.
var adtyAPIPathPrefixes = []string{"/api/", "/v1/", "/v1beta/", "/mj/", "/pg/", "/dashboard/billing/"}

func adtyIsSessionAPI(path string) bool {
	switch path {
	case "/api/verification", "/api/reset_password", "/api/user/reset",
		"/api/user/register", "/api/user/auth/refresh", "/api/user/auth/logout":
		return true
	}
	return strings.HasPrefix(path, "/api/user/login") ||
		strings.HasPrefix(path, "/api/oauth/")
}

func adtyIsLoopbackRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func adtyIsLoopbackOrPrivateRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func adtyIsLoopbackHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func adtyIsAPIPath(method, path string) bool {
	if generation := jsplugin.DefaultRegistry.Generation(); generation != nil {
		if generation.MatchesRoute(method, path) {
			return true
		}
	}
	if path == "/api" || path == "/v1" || path == "/v1beta" {
		return true
	}
	for _, prefix := range adtyAPIPathPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return strings.Contains(path, "/mj/")
}

func adtyAbortRelayOnWebHost(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error": gin.H{
			"message": i18n.T(c, i18n.MsgAdtyRelayHostDisallowed),
			"type":    "invalid_request_error",
			"code":    "api_domain_required",
		},
	})
}

// AdtySiteContext 按请求的 Host 识别当前主站/分站（任务 11.2），放进 c.Set("adty_site", site)；主站或查不到时不放。
// 以已提交的域名与站点状态为准，不信任 X-Forwarded-Host 之类的头（执行层决定 28）。
// 主站与分站统一双域名规则：
//   - 网站/首页域名：承接网页与控制台，禁止调用 AI 模型中转 API（403）；
//   - API 调用域名：承接全部 AI 模型中转 API，同时也允许打开本站首页并完整登录操作控制台；
//   - active、closing 的分站照常识别；pending 的站还没开，当作查不到；
//   - closed 的分站：网站页面请求 302 到主站首页，接口与 API 域名请求拒绝；
//   - 查不到的 Host：所有请求返回 404，不回退到主站。
func AdtySiteContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg := adty_setting.GetResellerSetting()
		host := service.AdtyNormalizeHost(c.Request.Host)
		path := c.Request.URL.Path
		method := c.Request.Method
		// R1-013: Always allow container-local loopback health/readiness probes even
		// when ServerAddress is set to a production domain.
		if (path == "/api/ready" || path == "/api/health") && adtyIsLoopbackRemoteAddr(c.Request.RemoteAddr) {
			c.Next()
			return
		}
		// Allow direct local/Docker-bridge flush calls (e.g. host backup.sh hitting
		// published 127.0.0.1:3000) based on verified socket peer IP (loopback or
		// private bridge) with no reverse-proxy forwarding headers and loopback Host.
		if method == http.MethodPost && path == "/api/adty/internal/flush-batch" &&
			adtyIsLoopbackOrPrivateRemoteAddr(c.Request.RemoteAddr) &&
			adtyIsLoopbackHost(host) &&
			strings.TrimSpace(c.GetHeader("X-Forwarded-For")) == "" &&
			strings.TrimSpace(c.GetHeader("X-Real-IP")) == "" &&
			strings.TrimSpace(c.GetHeader("CF-Connecting-IP")) == "" {
			c.Next()
			return
		}
		// Edge nodes fetch certificates and routing manifests via main host or fallback origin;
		// controller enforces X-Adty-Edge-Token and origin Nginx restricts client IPs.
		if method == http.MethodGet && path == "/api/adty/internal/edge/manifest" {
			c.Next()
			return
		}
		// Check the public settings against the same committed main-site
		// options the controller will publish, including initial setup. A
		// remote host change need not wait for this node's next reload.
		if method == http.MethodGet && path == "/api/adty/site" {
			c.Header("Cache-Control", "private, no-store")
			main, err := service.AdtyLiveMainSiteForRequest(c)
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			if main != nil {
				c.Next()
				return
			}
		} else if !cfg.Enabled && !model.IsSetupComplete() && service.AdtyIsDefaultServerAddress() {
			// R1-013: Before /setup completes, allow the deployment domain.
			c.Next()
			return
		} else if service.AdtyIsMainHost(host) {
			if adtyIsRelayPath(path) && !service.AdtyHostAllowsRelay(host) {
				adtyAbortRelayOnWebHost(c)
				return
			}
			// R4-P1-12: Dedicated main API domain must block platform admin APIs
			// (matching subsite API domains; admin control plane stays on main site host).
			if service.AdtyIsMainAPIHost(host) && !service.AdtyIsMainSiteHost(host) && adtyPlatformSubdomainAdminAPI(path) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			c.Next()
			return
		}
		if !cfg.Enabled {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if method == http.MethodGet && path == service.AdtyDomainProbePath {
			c.Header("Cache-Control", "no-store")
			identity, err := service.AdtyDomainProbeForHost(host)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.AbortWithStatus(http.StatusNotFound)
				return
			}
			if err != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			c.AbortWithStatusJSON(http.StatusOK, identity)
			return
		}
		api := adtyIsAPIPath(method, path)
		if api {
			c.Header("Cache-Control", "private, no-store")
		}
		route, err := service.AdtySiteRouteForRequest(c)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		site := route.Site
		if site == nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if site.Status == model.AdtySiteStatusClosed && !route.API && !api &&
			(method == http.MethodGet || method == http.MethodHead) && c.GetHeader("Upgrade") == "" {
			if target := service.AdtySiteBaseURL(nil); target != "" {
				c.Header("Cache-Control", "no-store")
				c.Redirect(http.StatusFound, strings.TrimRight(target, "/")+"/")
				c.Abort()
				return
			}
		}
		if !service.AdtySiteServesCustomers(site) {
			if site.Status == model.AdtySiteStatusClosed || route.API || route.Custom || adtyIsSessionAPI(path) {
				c.AbortWithStatus(http.StatusForbidden)
			} else {
				c.AbortWithStatus(http.StatusNotFound)
			}
			return
		}
		if adtyIsRelayPath(path) && !route.API {
			adtyAbortRelayOnWebHost(c)
			return
		}
		// Both roles support customer pages, but neither grants access to
		// platform administration. The live lookup above also gates login.
		if adtyPlatformSubdomainAdminAPI(path) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Set(service.AdtySiteContextKey, site)
		c.Next()
	}
}

var adtyPlatformAdminAPIPrefixes = []string{
	"/api/adty/admin",
	"/api/channel", "/api/option",
	"/api/user/admin", "/api/authz", "/api/audit",
	"/api/performance", "/api/ratio_sync",
	"/api/plugin/task", "/api/task_plugin_options",
	"/api/system-task", "/api/system-info", "/api/vendors",
	"/api/group", "/api/prefill_group", "/api/setup",
	"/api/models/", "/api/status/test", "/api/uptime/probe", "/api/uptime/sources", "/api/uptime/statistics",
}

func adtyIsPlatformUserAdminAPI(path string) bool {
	switch path {
	case "/api/user", "/api/user/", "/api/user/search", "/api/user/sites", "/api/user/manage", "/api/user/2fa/stats":
		return true
	}
	if !strings.HasPrefix(path, "/api/user/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/api/user/")
	seg := rest
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		seg = rest[:idx]
	}
	if seg == "" {
		return false
	}
	for i := 0; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
}

func adtyPlatformSubdomainAdminAPI(path string) bool {
	if adtyIsPlatformUserAdminAPI(path) {
		return true
	}
	// Never block customer self-service endpoints on subsites.
	if path == "/api/audit/self" ||
		path == "/api/log/token" ||
		path == "/api/log/self" || strings.HasPrefix(path, "/api/log/self/") ||
		path == "/api/data/self" ||
		path == "/api/mj/self" ||
		path == "/api/task/self" ||
		(strings.HasPrefix(path, "/api/task/") && strings.HasSuffix(path, "/artifacts")) {
		return false
	}
	if path == "/api/log" || strings.HasPrefix(path, "/api/log/") ||
		path == "/api/data" || strings.HasPrefix(path, "/api/data/") ||
		path == "/api/mj" || strings.HasPrefix(path, "/api/mj/") ||
		path == "/api/task" || strings.HasPrefix(path, "/api/task/") {
		return true
	}
	for _, prefix := range adtyPlatformAdminAPIPrefixes {
		if strings.HasSuffix(prefix, "/") {
			if strings.HasPrefix(path, prefix) {
				return true
			}
			continue
		}
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func adtyIsRelayPath(path string) bool {
	// R1-010: Exclude /api/... so console MJ log endpoints like /api/mj/self are not
	// misclassified as relay mode-prefixed /:mode/mj/* requests.
	before, rest, hasMode := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if hasMode && before != "" && before != "api" && strings.HasPrefix(rest, "mj/") {
		return true
	}
	return strings.HasPrefix(path, "/v1/") || path == "/v1" ||
		strings.HasPrefix(path, "/v1beta/") || path == "/v1beta" ||
		strings.HasPrefix(path, "/mj/") ||
		strings.HasPrefix(path, "/dashboard/billing/")
}
