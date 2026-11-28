package middleware

import (
	"crypto/subtle"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// SessionCookieOriginGuard protects cookie-authenticated refresh/logout
// endpoints from cross-site CSRF. When secure cookie mode is enabled, a valid
// same-origin Origin/Referer is mandatory. Even when secure cookies are disabled
// for local development, any browser-supplied Origin or cross-site Sec-Fetch-Site
// header is still validated and rejected if cross-origin.
func SessionCookieOriginGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if fetchSite := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site"))); fetchSite != "" &&
			fetchSite != "same-origin" && fetchSite != "none" {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Request origin is not allowed"), gin.H{"code": "AUTH_ORIGIN_FORBIDDEN"})
			c.Abort()
			return
		}
		hasOrigin := len(c.Request.Header.Values("Origin")) > 0
		if !common.SessionCookieSecure && !hasOrigin {
			c.Next()
			return
		}
		origin, ok := requestBrowserOrigin(c.Request)
		if !ok || !isAllowedSessionOrigin(c, origin) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Request origin is not allowed"), gin.H{"code": "AUTH_ORIGIN_FORBIDDEN"})
			c.Abort()
			return
		}
		c.Next()
	}
}

func requestBrowserOrigin(request *http.Request) (string, bool) {
	originValues := request.Header.Values("Origin")
	if len(originValues) > 1 {
		return "", false
	}
	if len(originValues) == 1 {
		if strings.Contains(originValues[0], ",") {
			return "", false
		}
		origin, err := common.NormalizeOrigin(originValues[0])
		return origin, err == nil
	}
	refererValues := request.Header.Values("Referer")
	if len(refererValues) != 1 {
		return "", false
	}
	referer, err := url.Parse(strings.TrimSpace(refererValues[0]))
	if err != nil || referer.Scheme == "" || referer.Host == "" || referer.User != nil {
		return "", false
	}
	origin, err := common.NormalizeOrigin(referer.Scheme + "://" + referer.Host)
	return origin, err == nil
}

func isAllowedSessionOrigin(c *gin.Context, origin string) bool {
	request := c.Request
	requestScheme, ok := common.RequestScheme(request)
	if !ok {
		return false
	}
	requestOrigin, err := common.NormalizeOrigin(requestScheme + "://" + request.Host)
	if err == nil && subtle.ConstantTimeCompare([]byte(origin), []byte(requestOrigin)) == 1 {
		return true
	}
	for _, trustedOrigin := range common.SessionCookieTrustedURLs {
		if subtle.ConstantTimeCompare([]byte(origin), []byte(trustedOrigin)) == 1 {
			return true
		}
	}
	// R-32 (#26): Behind TLS-terminating reverse proxies (e.g. aaPanel Nginx)
	// where TRUSTED_PROXIES is unset or does not match the proxy IP, RequestScheme
	// falls back to "http" while the browser sends Origin: "https://<host>".
	// Main site falls back to SESSION_COOKIE_TRUSTED_URL, whereas dynamic subsite
	// subdomains and custom domains are not listed there and would 403 at the first
	// 15-minute access-token refresh. If the Host has already been authenticated as
	// an active serving subsite (or main host) via trusted site resolution, accept
	// exact-host https://<request.Host> as a same-origin session request.
	if host := strings.TrimSpace(request.Host); host != "" {
		normalizedHost := service.AdtyNormalizeHost(host)
		isKnownHost := service.AdtyIsMainHost(normalizedHost)
		if !isKnownHost {
			if site := service.AdtySiteForRequest(c); site != nil && service.AdtySiteServesCustomers(site) {
				isKnownHost = true
			}
		}
		if isKnownHost {
			httpsOrigin, normErr := common.NormalizeOrigin("https://" + host)
			if normErr == nil && subtle.ConstantTimeCompare([]byte(origin), []byte(httpsOrigin)) == 1 {
				return true
			}
		}
	}
	return false
}

// ReferralClickCSRFGuard protects anonymous cookie-setting referral click
// endpoints from cross-site and cross-subdomain CSRF overwrites (R3-31).
func ReferralClickCSRFGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(c.GetHeader("Content-Type")))
		if err != nil || !strings.EqualFold(mediaType, "application/json") {
			common.ApiErrorStatus(c, http.StatusUnsupportedMediaType, common.NewMessage("Content-Type must be application/json"))
			c.Abort()
			return
		}
		if fetchSite := strings.ToLower(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site"))); fetchSite != "" &&
			fetchSite != "same-origin" && fetchSite != "none" {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Request origin is not allowed"), gin.H{"code": "AUTH_ORIGIN_FORBIDDEN"})
			c.Abort()
			return
		}
		hasOrigin := len(c.Request.Header.Values("Origin")) > 0
		if hasOrigin || common.SessionCookieSecure {
			origin, ok := requestBrowserOrigin(c.Request)
			if !ok || !isAllowedSessionOrigin(c, origin) {
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Request origin is not allowed"), gin.H{"code": "AUTH_ORIGIN_FORBIDDEN"})
				c.Abort()
				return
			}
		}
		c.Next()
	}
}
