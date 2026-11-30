package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// GetAdtyLegal serves the current site's user agreement or privacy policy.
func GetAdtyLegal(c *gin.Context) {
	doc := c.Param("doc")
	if doc != "user-agreement" && doc != "privacy-policy" {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Invalid parameters"))
		return
	}
	lang := service.AdtyRequestLegalLang(c)

	if site := service.AdtySiteForRequest(c); site != nil {
		legal, err := service.AdtySiteLegalForWithError(site)
		if err != nil {
			common.SysError(common.LogText("failed to load legal docs for site %d: %s", site.Id, err.Error()))
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Site legal documents are temporarily unavailable"))
			return
		}
		localized := legal.UserAgreement
		if doc == "privacy-policy" {
			localized = legal.PrivacyPolicy
		}
		serveRevalidatedJSON(c, service.AdtyResolveLegalText(localized, lang))
		return
	}

	texts := adty_setting.GetLegalSetting()
	upstream := system_setting.GetLegalSettings()
	localized, fallback := texts.UserAgreement, upstream.UserAgreement
	if doc == "privacy-policy" {
		localized, fallback = texts.PrivacyPolicy, upstream.PrivacyPolicy
	}

	if text := service.AdtyResolveLegalText(localized, lang); text != "" {
		serveRevalidatedJSON(c, text)
		return
	}
	serveRevalidatedJSON(c, fallback)
}
