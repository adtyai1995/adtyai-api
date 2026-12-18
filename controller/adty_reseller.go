package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	adtyDomainCheckRateWindow = time.Minute
	adtyDomainCheckRateBurst  = 6
)

var (
	adtyDomainCheckRateMu     sync.Mutex
	adtyDomainCheckRateEvents = make(map[int][]time.Time)
	adtyDomainCheckRateNow    = time.Now
)

func allowAdtyDomainCheckByOwner(ownerUserID int) (allowed bool, retryAfterSeconds int) {
	now := adtyDomainCheckRateNow()
	cutoff := now.Add(-adtyDomainCheckRateWindow)

	adtyDomainCheckRateMu.Lock()
	defer adtyDomainCheckRateMu.Unlock()

	if len(adtyDomainCheckRateEvents) > 256 {
		for uid, ts := range adtyDomainCheckRateEvents {
			pruned := ts[:0]
			for _, t := range ts {
				if t.After(cutoff) {
					pruned = append(pruned, t)
				}
			}
			if len(pruned) == 0 {
				delete(adtyDomainCheckRateEvents, uid)
			} else {
				adtyDomainCheckRateEvents[uid] = pruned
			}
		}
	}

	ts := adtyDomainCheckRateEvents[ownerUserID]
	pruned := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			pruned = append(pruned, t)
		}
	}
	if len(pruned) >= adtyDomainCheckRateBurst {
		adtyDomainCheckRateEvents[ownerUserID] = pruned
		wait := int(pruned[0].Add(adtyDomainCheckRateWindow).Sub(now).Seconds()) + 1
		if wait < 1 {
			wait = 1
		}
		return false, wait
	}
	adtyDomainCheckRateEvents[ownerUserID] = append(pruned, now)
	return true, 0
}

// 站长侧的分站接口（P11）。站长中心的其余接口在 11.6。
// 方案里写的 controller/adty_site.go 已经是主站站点配置接口，分站的站长侧接口放这个文件。

// RequestAdtySiteClose 站长申请关站：POST /api/adty/site/close {reason}。客户去向由管理员定。
func RequestAdtySiteClose(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionSiteClose, site.Id) {
		return
	}
	closedReq, err := service.RequestAdtySiteClose(c.GetInt("id"), body.Reason)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": closedReq.Id, "close_requested_at": closedReq.CloseRequestedAt})
}

// GetAdtySiteDomains 列出站长自己站上的自定义域名（任务 11.8），带要加的 DNS 记录和状态。
func GetAdtySiteDomains(c *gin.Context) {
	domains, err := service.ListAdtySiteDomains(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, domains)
}

// AddAdtySiteDomain 绑定自定义域名：POST /api/adty/site/domains {hostname, role}（任务 11.8）。
// role 选填：site（站点域名，默认）或 base_url（API 地址，只放行 /v1 这类接口）。
func AddAdtySiteDomain(c *gin.Context) {
	var body struct {
		Hostname string `json:"hostname"`
		Role     string `json:"role"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	domain, err := service.AddAdtySiteDomainWithRole(c.Request.Context(), c.GetInt("id"), body.Hostname, body.Role)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, domain)
}

// AddAdtySiteDomainPair 同时绑定站点域名和 API 地址：POST /api/adty/site/domains/pair {site_hostname, api_hostname}。
func AddAdtySiteDomainPair(c *gin.Context) {
	var body struct {
		SiteHostname string `json:"site_hostname"`
		APIHostname  string `json:"api_hostname"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	domains, err := service.AddAdtySiteDomainPair(c.Request.Context(), c.GetInt("id"), body.SiteHostname, body.APIHostname)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, domains)
}

// CheckAdtySiteDomainNow 站长立即检测自定义域名 DNS 或边缘证书并触发一次对账：POST /api/adty/site/domains/:id/check。
func CheckAdtySiteDomainNow(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if c.Request.Body != nil {
		if err := common.DecodeJson(c.Request.Body, &body); err != nil && !errors.Is(err, io.EOF) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	if mode != "" && mode != "dns" && mode != "edge_cert" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if allowed, retryAfter := allowAdtyDomainCheckByOwner(c.GetInt("id")); !allowed {
		c.Header("Retry-After", strconv.Itoa(retryAfter))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"success": false,
			"message": i18n.T(c, "Too many domain check requests. Please try again later."),
		})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 75*time.Second)
	defer cancel()
	domain, err := service.CheckAdtySiteDomainNowWithMode(ctx, c.GetInt("id"), id, mode)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, domain)
}

// removeAdtySiteDomain 删除自定义域名：必须经由 RemoveAdtySiteDomainWithProof 校验二次验证后调用（任务 11.8）。
func removeAdtySiteDomain(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	if err := service.RemoveAdtySiteDomain(c.Request.Context(), c.GetInt("id"), id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": id})
}

// AdtyPayResult 是易支付付完跳回的主站页面：GET /pay/result/:token，302 到订单所属站点的钱包（任务 11.3）。
func AdtyPayResult(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Redirect(http.StatusFound, service.AdtyPayResultTarget(c.Param("token")))
}

// DisableAdtyAdminSiteDomain 是管理员停用一个自定义域名（分站·调整）。
func DisableAdtyAdminSiteDomain(c *gin.Context) {
	id, ok := siteIdParam(c)
	if !ok {
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyAdminSiteRemoveOperation("domain_disable", int64(id), "")) == nil {
		return
	}
	if err := service.RemoveAdtySiteDomainByAdminForActor(c.Request.Context(), id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c)); err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	recordManageAudit(c, "adty.site.domain_disable", map[string]any{"domain_id": id})
	common.ApiSuccess(c, nil)
}
