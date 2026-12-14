package controller

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
)

func isAllowedAdtyEdgeManifestRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	// Defense in depth: edge manifest requests must arrive directly from an
	// allowlisted edge node, never proxied through Cloudflare.
	if strings.TrimSpace(c.GetHeader("CF-Ray")) != "" {
		return false
	}
	allowEnv := strings.TrimSpace(os.Getenv("ADTY_EDGE_ALLOW_IPS"))
	configuredNodes := adty_setting.GetResellerSetting().EffectiveEdgeNodeIPs()

	clientIP := net.ParseIP(strings.TrimSpace(c.ClientIP()))
	if clientIP == nil {
		return false
	}
	normalized := clientIP.String()
	if allowEnv != "" {
		for _, raw := range strings.Split(allowEnv, ",") {
			entry := strings.TrimSpace(raw)
			if entry == "" {
				continue
			}
			if strings.Contains(entry, "/") {
				if _, cidr, err := net.ParseCIDR(entry); err == nil && cidr.Contains(clientIP) {
					return true
				}
				continue
			}
			if allowed := net.ParseIP(entry); allowed != nil && allowed.Equal(clientIP) {
				return true
			}
		}
		// ADTY_EDGE_ALLOW_IPS is authoritative when configured; do not fall back to DB edge_node_ips.
		return false
	}
	if slices.Contains(configuredNodes, normalized) {
		return true
	}
	// Never fail-open to public IPs or entire RFC1918 private ranges.
	// Only direct origin-host loopback calls without any reverse-proxy forwarding
	// headers are permitted when ADTY_EDGE_ALLOW_IPS is not explicitly locking the allowlist.
	hasProxyHeaders := strings.TrimSpace(c.GetHeader("X-Forwarded-For")) != "" ||
		strings.TrimSpace(c.GetHeader("CF-Connecting-IP")) != "" ||
		strings.TrimSpace(c.GetHeader("X-Real-IP")) != "" ||
		strings.TrimSpace(c.GetHeader("Forwarded")) != ""
	if allowEnv == "" && !hasProxyHeaders {
		remoteHost := strings.TrimSpace(c.Request.RemoteAddr)
		if host, _, err := net.SplitHostPort(remoteHost); err == nil {
			remoteHost = host
		}
		if remoteIP := net.ParseIP(remoteHost); remoteIP != nil && remoteIP.IsLoopback() {
			return true
		}
	}
	return false
}

// constantTimeSecretEqual compares two shared secrets by hashing both to a
// fixed-length SHA-256 digest before constant-time comparison, eliminating
// length-based timing side channels.
func constantTimeSecretEqual(provided, expected string) bool {
	if expected == "" {
		return false
	}
	providedDigest := sha256.Sum256([]byte(provided))
	expectedDigest := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedDigest[:], expectedDigest[:]) == 1
}

// GetAdtyEdgeManifest serves the signed-token internal manifest for mainland edge nodes.
// Edge nodes authenticate with X-Adty-Edge-Token matching ADTY_EDGE_TOKEN and use ETag/304.
func GetAdtyEdgeManifest(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if !isAllowedAdtyEdgeManifestRequest(c) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	expected := strings.TrimSpace(os.Getenv("ADTY_EDGE_TOKEN"))
	provided := strings.TrimSpace(c.GetHeader("X-Adty-Edge-Token"))
	if !constantTimeSecretEqual(provided, expected) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	now := time.Now()
	manifest, version, notModified, err := service.BuildAdtyEdgeManifestIfModified(c.Request.Context(), now, c.GetHeader("If-None-Match"))
	if err != nil {
		common.SysError(common.LogText("build edge manifest failed: %s", err.Error()))
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return
	}
	etag := `"` + version + `"`
	c.Header("ETag", etag)
	service.RecordAdtyEdgeManifestPull(now, c.ClientIP(), version)

	if notModified {
		c.Status(http.StatusNotModified)
		return
	}
	c.JSON(http.StatusOK, manifest)
}

// GetAdtyAdminEdgeStatus returns edge acceleration status, wildcard cert state, DNS sync, and probe state.
func GetAdtyAdminEdgeStatus(c *gin.Context) {
	status, err := service.GetAdtyEdgeStatus()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, status)
}

// PostAdtyAdminEdgeFailover toggles one-click failover between the HK edge node and Cloudflare proxy.
func PostAdtyAdminEdgeFailover(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	var body struct {
		FailoverToCF bool `json:"failover_to_cf"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	syncState, err := service.SetAdtyEdgeFailover(ctx, body.FailoverToCF)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "adty.site.edge_failover", map[string]any{"failover_to_cf": body.FailoverToCF})
	common.ApiSuccess(c, gin.H{"failover_to_cf": body.FailoverToCF, "dns_sync": syncState})
}

// PostAdtyAdminEdgeSyncDNS forces an immediate Cloudflare DNS sync for the mainland target A record.
func PostAdtyAdminEdgeSyncDNS(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	syncState, err := service.SyncAdtyEdgeMainlandDNS(ctx)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "adty.site.edge_sync_dns", map[string]any{
		"target":       syncState.Target,
		"record_type":  syncState.RecordType,
		"cname_target": syncState.CNAMETarget,
		"ip":           syncState.IP,
		"ips":          strings.Join(syncState.IPs, ","),
		"proxied":      syncState.Proxied,
	})
	common.ApiSuccess(c, syncState)
}

// PostAdtyAdminEdgeProbe triggers an immediate origin-to-edge HTTPS health probe.
func PostAdtyAdminEdgeProbe(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	probeState, err := service.RunAdtyEdgeProbeOnce(ctx, time.Now(), true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, probeState)
}

// PostAdtyAdminEdgeCertRetry resets backoff on an edge certificate (defaulting to the primary wildcard cert).
func PostAdtyAdminEdgeCertRetry(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	var body struct {
		CertName string `json:"cert_name"`
	}
	if c.Request.Body != nil && c.Request.ContentLength != 0 {
		if err := common.DecodeJson(c.Request.Body, &body); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if err := service.RetryAdtyEdgeCert(body.CertName); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, "adty.site.edge_cert_retry", map[string]any{"cert_name": strings.TrimSpace(body.CertName)})
	common.ApiSuccess(c, gin.H{"queued": true})
}
