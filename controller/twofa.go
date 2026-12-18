package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type Verify2FARequest struct {
	Code      string `json:"code" binding:"required"`
	FlowToken string `json:"flow_token,omitempty"`
}

func Setup2FA(c *gin.Context) {
	authorization := middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeTwoFASetup})
	if authorization == nil {
		return
	}
	identity, _ := middleware.GetStepUpIdentity(c)
	setup, err := service.StartTwoFASetup(identity, authorization)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	recordUserSecurityAudit(c, identity.UserID, "user.2fa_setup", nil)
	common.ApiSuccess(c, setup)
}

func Enable2FA(c *gin.Context) {
	identity, ok := middleware.GetStepUpIdentity(c)
	if !ok {
		writeSecurityOperationError(c, service.ErrAuthTokenInvalid)
		return
	}
	var req Verify2FARequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	err := service.FinishTwoFASetup(identity, req.FlowToken, req.Code)
	if err != nil && !errors.Is(err, model.ErrTwoFACommittedCacheSync) {
		writeSecurityOperationError(c, err)
		return
	}
	var bundle *service.AuthBundle
	if err == nil {
		bundle, err = service.AdvanceCurrentSessionToUserVersion(identity, "twofa_enabled")
	}
	if err != nil {
		common.SysError(common.LogText("failed to sync security state after 2FA enable user=%d: %s", identity.UserID, err.Error()))
		_, _ = model.RevokeAllUserSessions(identity.UserID, "twofa_enabled")
		service.ClearRefreshCookie(c)
		setAuthNoStore(c)
		recordUserSecurityAudit(c, identity.UserID, "user.2fa_enable", map[string]any{"relogin_required": true})
		c.JSON(http.StatusOK, gin.H{
			"success":          true,
			"committed":        true,
			"relogin_required": true,
			"code":             "CREDENTIAL_COMMITTED_RELOGIN_REQUIRED",
			"message":          "",
			"data": gin.H{
				"committed":        true,
				"relogin_required": true,
			},
		})
		return
	}
	if bundle != nil && bundle.RefreshToken != "" {
		service.WriteRefreshCookie(c, bundle.RefreshToken)
	}
	setAuthNoStore(c)
	recordUserSecurityAudit(c, identity.UserID, "user.2fa_enable", nil)
	common.ApiSuccess(c, authRotationData(bundle))
}

// Disable2FA 禁用2FA
func Disable2FA(c *gin.Context) {
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeTwoFADisable}) == nil {
		return
	}
	identity, _ := middleware.GetStepUpIdentity(c)
	userId := identity.UserID
	err := model.DisableTwoFAForSession(identity)
	if err != nil && !errors.Is(err, model.ErrTwoFACommittedCacheSync) {
		writeSecurityOperationError(c, err)
		return
	}
	var bundle *service.AuthBundle
	if err == nil {
		bundle, err = service.AdvanceCurrentSessionToUserVersion(identity, "twofa_disabled")
	}
	if err != nil {
		common.SysError(common.LogText("failed to sync security state after 2FA disable user=%d: %s", userId, err.Error()))
		_, _ = model.RevokeAllUserSessions(userId, "twofa_disabled")
		service.ClearRefreshCookie(c)
		setAuthNoStore(c)
		recordUserSecurityAudit(c, userId, "user.2fa_disable_self", map[string]any{"relogin_required": true})
		c.JSON(http.StatusOK, gin.H{
			"success":          true,
			"committed":        true,
			"relogin_required": true,
			"code":             "CREDENTIAL_COMMITTED_RELOGIN_REQUIRED",
			"message":          "Two-factor authentication disabled",
			"message_key":      "Two-factor authentication disabled",
			"data": gin.H{
				"committed":        true,
				"relogin_required": true,
			},
		})
		return
	}
	if bundle != nil && bundle.RefreshToken != "" {
		service.WriteRefreshCookie(c, bundle.RefreshToken)
	}
	setAuthNoStore(c)

	// 记录操作日志
	recordUserSecurityAudit(c, userId, "user.2fa_disable_self", nil)

	common.ApiSuccessT(c, "Two-factor authentication disabled", authRotationData(bundle))
}

// Get2FAStatus 获取用户2FA状态
func Get2FAStatus(c *gin.Context) {
	userId := c.GetInt("id")

	twoFA, err := model.GetTwoFAByUserId(userId)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	status := map[string]any{
		"enabled": false,
		"locked":  false,
	}

	if twoFA != nil {
		status["enabled"] = twoFA.IsEnabled
		if twoFA.IsEnabled {
			// 获取剩余备用码数量
			backupCount, err := model.GetUnusedBackupCodeCount(userId)
			if err != nil {
				common.SysLog(common.LogText("failed to count backup codes: %s", err.Error()))
			} else {
				status["backup_codes_remaining"] = backupCount
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    status,
	})
}

// RegenerateBackupCodes 重新生成备用码
func RegenerateBackupCodes(c *gin.Context) {
	if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: service.VerificationScopeTwoFABackupCodes}) == nil {
		return
	}
	identity, _ := middleware.GetStepUpIdentity(c)
	userId := identity.UserID
	// 生成新的备用码
	backupCodes, err := common.GenerateBackupCodes()
	if err != nil {
		common.ApiErrorT(c, "Failed to regenerate backup codes")
		common.SysLog(common.LogText("failed to generate backup codes: %s", err.Error()))
		return
	}

	// 保存新的备用码并原子推进用户鉴权版本与吊销旧 PAT
	err = model.ReplaceBackupCodesForSession(identity, backupCodes)
	if err != nil && !errors.Is(err, model.ErrTwoFACommittedCacheSync) {
		writeSecurityOperationError(c, err)
		common.SysLog(common.LogText("failed to save backup codes: %s", err.Error()))
		return
	}
	var bundle *service.AuthBundle
	if err == nil {
		bundle, err = service.AdvanceCurrentSessionToUserVersion(identity, "twofa_backup_codes_regenerated")
	}
	if err != nil {
		// 新码已经落库。缓存发布或会话推进失败时吊销全部旧会话并要求重登，
		// 同时仍返回新生成的备用码明文，避免用户丢失已落库的恢复码。
		common.SysError(common.LogText("failed to sync security state after backup codes replaced user=%d: %s", userId, err.Error()))
		_, _ = model.RevokeAllUserSessions(userId, "twofa_backup_codes_regenerated")
		service.ClearRefreshCookie(c)
		setAuthNoStore(c)
		recordUserSecurityAudit(c, userId, "user.2fa_backup_codes", map[string]any{"relogin_required": true})
		c.JSON(http.StatusOK, gin.H{
			"success":          true,
			"committed":        true,
			"relogin_required": true,
			"code":             "CREDENTIAL_COMMITTED_RELOGIN_REQUIRED",
			"message":          "Backup codes regenerated successfully",
			"message_key":      "Backup codes regenerated successfully",
			"data": gin.H{
				"committed":        true,
				"relogin_required": true,
				"backup_codes":     backupCodes,
			},
		})
		return
	}
	if bundle != nil && bundle.RefreshToken != "" {
		service.WriteRefreshCookie(c, bundle.RefreshToken)
	}
	setAuthNoStore(c)

	// 记录操作日志
	recordUserSecurityAudit(c, userId, "user.2fa_backup_codes", nil)

	data := authRotationData(bundle)
	data["backup_codes"] = backupCodes
	common.ApiSuccessT(c, "Backup codes regenerated successfully", data)
}

// Verify2FALogin 登录时验证2FA
func Verify2FALogin(c *gin.Context) {
	VerifyLogin(c)
}

// Admin2FAStats 管理员获取2FA统计信息
func Admin2FAStats(c *gin.Context) {
	stats, err := model.GetTwoFAStats()
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    stats,
	})
}

// AdminDisable2FA 管理员强制禁用用户2FA
func AdminDisable2FA(c *gin.Context) {
	userIdStr := c.Param("id")
	userId, err := strconv.Atoi(userIdStr)
	if err != nil || userId <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}

	// 检查目标用户权限
	targetUser, err := model.GetUserById(userId, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "User does not exist")
		return
	}
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, targetUser.Role) {
		common.ApiErrorT(c, "No permission to change the 2FA settings of users at the same or higher level")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	if _, ok := adtyGuardSiteOwnerSecurityChange(c, userId); !ok {
		return
	}
	if targetUser.Role == common.RoleRootUser && c.GetInt("id") != userId {
		enabled, factorErr := model.IsTwoFAEnabled(c.GetInt("id"))
		if factorErr != nil {
			writeSecurityOperationError(c, factorErr)
			return
		}
		if !enabled {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage(model.ErrRootTwoFARequired.Error()), gin.H{"code": "ROOT_TWOFA_REQUIRED"})
			return
		}
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserTwoFADisable, service.AdminUserContext{UserID: userId})
	if authorization == nil {
		return
	}

	auditEvent := prepareManageAudit(c, userId, "user.2fa_disable", map[string]any{
		"username":            targetUser.Username,
		"verification_method": authorization.Method,
	})
	operatorID := c.GetInt("id")
	// 禁用2FA（与官方审计意图及站长安全通知同事务原子提交，失败则整笔回滚）
	err = model.DisableTwoFAWithAuthVersionForActorWithAuditAndHook(userId, myRole, isAccessTokenRequest(c), &auditEvent, func(tx *gorm.DB, isSiteOwner bool) error {
		if !isSiteOwner {
			return nil
		}
		return service.CreateAdtySiteOwnerSecurityChangeNoticeTx(tx, userId, operatorID, "2fa_disabled", "")
	}, operatorID)
	cacheSyncFailed := errors.Is(err, model.ErrTwoFACommittedCacheSync)
	if err != nil && !cacheSyncFailed {
		if errors.Is(err, model.ErrRootTwoFARequired) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage(model.ErrRootTwoFARequired.Error()), gin.H{"code": "ROOT_TWOFA_REQUIRED"})
			return
		}
		if errors.Is(err, model.ErrAdminTargetSessionRequired) || errors.Is(err, model.ErrSiteOwnerRootRequired) {
			denyAdtyAdminAction(c)
			return
		}
		if errors.Is(err, model.ErrUserQuotaPermission) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to change the 2FA settings of users at the same or higher level"))
			return
		}
		if errors.Is(err, model.ErrTwoFANotEnabled) {
			common.ApiErrorT(c, "Two-factor authentication is not enabled.")
			return
		}
		writeSecurityOperationError(c, err)
		return
	}
	deliverCommittedAudits(c, []model.AuditLog{auditEvent})
	if cacheSyncFailed {
		common.SysError(common.LogText("failed to publish auth cache after admin 2FA reset user=%d: %v", userId, err))
	}
	_, revokeErr := model.RevokeAllUserSessions(userId, "admin_twofa_disabled")
	if revokeErr != nil {
		common.SysError(common.LogText("failed to revoke sessions after admin 2FA reset user=%d: %v", userId, revokeErr))
	}

	if cacheSyncFailed || revokeErr != nil {
		common.ApiSuccessT(c, "Two-factor authentication reset", gin.H{
			"committed": true, "cache_sync_failed": cacheSyncFailed, "session_revoke_failed": revokeErr != nil,
		})
		return
	}
	common.ApiSuccessT(c, "Two-factor authentication reset", nil)
}
