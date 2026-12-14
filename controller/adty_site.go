package controller

import (
	"net/http"
	"net/mail"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

// adtySiteView 是站点配置加上首页要显示的公开数字。
type adtySiteView struct {
	adty_setting.SiteSetting
	SiteID int `json:"site_id"`
	// MinTopUp 是后台「充值设置」的最低充值金额（美元），首页数字条显示「$N 起充」。
	// 充值接口 /api/adty/topup/info 要登录，访客读不到，所以在这里公开一份。
	MinTopUp       int    `json:"min_topup"`
	SupportContact string `json:"support_contact,omitempty"`
	ChatOrigin     string `json:"chat_origin,omitempty"`
}

// GetAdtySite 是公开的站点配置（任务 8.3）：首页、文档、快速接入卡和客服都读它。
func GetAdtySite(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	var settings adty_setting.SiteSetting
	var contact string
	var siteID int
	if cached := service.AdtySiteForRequest(c); cached != nil {
		site, err := service.AdtyLiveSiteForRequest(c, cached.Id)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if site == nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		if site.Status == model.AdtySiteStatusClosed {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		siteID = site.Id
		apiBaseURL, err := service.AdtySiteAPIBaseURLWithError(site)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		brand := service.AdtyBrandFor(site)
		settings = adty_setting.SiteSetting{
			APIBaseURL:         apiBaseURL,
			ChatProvider:       brand.ChatProvider,
			SalesmartlyProject: brand.SalesmartlyProject,
			TawkPropertyID:     brand.TawkPropertyID,
			TawkWidgetID:       brand.TawkWidgetID,
			WalletNotice:       brand.WalletNotice,
			VoucherPurchaseURL: brand.VoucherPurchaseURL,
		}
		contact = strings.TrimSpace(brand.SupportContact)
		if addr, err := mail.ParseAddress(contact); err == nil && addr.Address == contact {
			settings.SupportEmail = addr.Address
		}
	} else {
		main, err := service.AdtyLiveMainSiteForRequest(c)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if main == nil {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		settings = *main
	}
	// Old browser bundles only check the ID pair. Publish it only when
	// Tawk is active; the editor and storage keep both providers for rollback.
	settings.TawkPropertyID = strings.TrimSpace(settings.TawkPropertyID)
	settings.TawkWidgetID = strings.TrimSpace(settings.TawkWidgetID)
	if (settings.ChatProvider != "" && settings.ChatProvider != "tawk") ||
		service.ValidateAdtyChatConfig("tawk", "", settings.TawkPropertyID, settings.TawkWidgetID) != nil {
		settings.TawkPropertyID, settings.TawkWidgetID = "", ""
	}
	origin, err := service.AdtyChatOriginWithError(c.Request.Host)
	if err != nil && settings.ChatProvider == "salesmartly" {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	common.ApiSuccess(c, adtySiteView{
		SiteSetting:    settings,
		SiteID:         siteID,
		SupportContact: contact,
		ChatOrigin:     origin,
		MinTopUp:       operation_setting.GetMinTopUp(),
	})
}
