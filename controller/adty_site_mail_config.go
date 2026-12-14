package controller

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"net/http"
)

// GetAdtySiteMailConfig returns the site owner's outbound email configuration
// without exposing plaintext credentials.
func GetAdtySiteMailConfig(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	cfg, err := service.GetAdtySiteMailConfig(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, cfg)
}

// PutAdtySiteMailConfig validates and persists the site owner's own outbound
// email configuration (smtp or resend only).
func PutAdtySiteMailConfig(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	var body service.AdtySiteMailConfigUpdate
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionMailConfig, site.Id) {
		return
	}
	cfg, err := service.SaveAdtySiteMailConfig(c.Request.Context(), c.GetInt("id"), body, c.ClientIP())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, cfg)
}

// PostAdtySiteMailConfigTest sends a test email using the site's currently
// saved email configuration.
func PostAdtySiteMailConfigTest(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	var body struct {
		To string `json:"to"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := service.TestAdtySiteMailConfigWithLang(c.Request.Context(), c.GetInt("id"), body.To, service.AccountMailLanguage(c, c.GetInt("id"))); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"sent": true})
}

// GetAdtySiteAuthConfig returns the site owner's per-subsite basic
// authentication settings along with whether outbound mail is configured.
func GetAdtySiteAuthConfig(c *gin.Context) {
	if _, ok := adtyOwnerSiteOr403(c); !ok {
		return
	}
	cfg, err := service.GetAdtySiteAuthConfig(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, cfg)
}

// PutAdtySiteAuthConfig validates and persists the site owner's per-subsite
// basic authentication settings (protected by step-up verification).
func PutAdtySiteAuthConfig(c *gin.Context) {
	site, ok := adtyOwnerSiteOr403(c)
	if !ok {
		return
	}
	var body service.AdtySiteAuthConfigPatch
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if !adtyRequireOwnerProof(c, service.AdtySiteOwnerActionAuthConfig, site.Id) {
		return
	}
	cfg, err := service.SaveAdtySiteAuthConfigPatch(c.GetInt("id"), body, c.ClientIP())
	if err != nil {
		var conflict *service.AdtySiteAuthConfigConflict
		if errors.As(err, &conflict) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "code": "AUTH_CONFIG_CONFLICT", "message": conflict.Error(), "message_key": conflict.Error(), "data": gin.H{"current": conflict.Current}})
			return
		}
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, cfg)
}
