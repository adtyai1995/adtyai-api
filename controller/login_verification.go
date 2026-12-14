package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func VerifyLogin(c *gin.Context) {
	var request struct {
		FlowToken string `json:"flow_token"`
		Method    string `json:"method"`
		Code      string `json:"code"`
	}
	if common.DecodeJson(c.Request.Body, &request) != nil || request.FlowToken == "" || request.Code == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if request.Method == "" {
		request.Method = service.VerificationMethodTwoFA
	}
	if request.Method != service.VerificationMethodTwoFA {
		writeSecurityOperationError(c, service.ErrProofMethod)
		return
	}
	siteID := service.AdtyRequestSiteID(c)
	verification, err := service.RequireLoginVerificationOnSite(request.FlowToken, service.VerificationMethodTwoFA, siteID)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	if !service.AdtySiteLoginAllowed(c, verification.State.UserID) {
		common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
		return
	}
	bundle, err := service.VerifyLoginCodeOnSite(request.FlowToken, request.Code, c.ClientIP(), c.Request.UserAgent(), siteID)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	completeVerifiedLoginResponse(c, bundle, service.VerificationMethodTwoFA)
}

func completeVerifiedLoginResponse(c *gin.Context, bundle *service.AuthBundle, method string) {
	identity, err := service.ParseAccessToken(bundle.AccessToken)
	if err != nil {
		writeAuthSessionError(c, err)
		return
	}
	user, err := model.GetSelfUserById(identity.UserID)
	if err != nil {
		if cleanupErr := service.AbandonIssuedLogin(identity.UserID, identity.SessionID, "login_profile_failed", bundle); cleanupErr != nil {
			common.SysError(common.LogText("revoke undelivered login after profile failure user=%d: %s", identity.UserID, cleanupErr.Error()))
		}
		writeAuthSessionError(c, err)
		return
	}
	// 二开：挑战可能在另一个站点上发起，完成时按当前站点再查一次；不符就撤掉刚建的会话（任务 11.2）
	if !service.AdtySiteLoginAllowedForUser(c, user) {
		if err := service.AbandonIssuedLogin(user.Id, identity.SessionID, "adty_site_mismatch", bundle); err != nil {
			common.SysError(common.LogText("revoke site-mismatched session failed user=%d: %s", user.Id, err.Error()))
		}
		common.ApiErrorT(c, "Username or password is incorrect, or user has been banned")
		return
	}
	c.Set("login_verification_method", method)
	writeLoginResponse(c, user, bundle)
}
