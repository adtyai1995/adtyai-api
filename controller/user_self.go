package controller

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func sanitizeSelfUserSetting(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var parsed map[string]any
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil || parsed == nil {
		return ""
	}
	delete(parsed, "webhook_url")
	delete(parsed, "webhook_secret")
	delete(parsed, "bark_url")
	delete(parsed, "gotify_url")
	delete(parsed, "gotify_token")
	delete(parsed, "gotify_priority")
	delete(parsed, "has_webhook_secret")
	delete(parsed, "has_bark_url")
	delete(parsed, "has_gotify_token")
	if notifyType, _ := parsed["notify_type"].(string); notifyType != "" && notifyType != dto.NotifyTypeEmail {
		parsed["notify_type"] = dto.NotifyTypeEmail
	}
	encoded, err := common.Marshal(parsed)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func GetSelf(c *gin.Context) {
	id := c.GetInt("id")
	userRole := c.GetInt("role")
	user, err := model.GetSelfUserById(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	responseData := buildSelfUserData(user)
	// The authenticated role is loaded from GetUserCache. It should equal the
	// row role, but use it for capabilities so GetSelf and login/refresh remain
	// consistent with the authorization decision made for this request.
	permissions := calculateUserPermissions(userRole)
	permissions["admin_permissions"] = authz.Capabilities(id, userRole)
	responseData["permissions"] = permissions

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    responseData,
	})
	return
}

// buildSelfUserData is the single safe dashboard-user DTO used by GetSelf,
// login and refresh. It intentionally excludes password, management PAT and
// administrator-only remarks.
func buildSelfUserData(user *model.User) map[string]any {
	userSetting := user.GetSetting()
	sanitizedSetting := sanitizeSelfUserSetting(user.Setting)
	permissions := calculateUserPermissions(user.Role)
	permissions["admin_permissions"] = authz.Capabilities(user.Id, user.Role)
	required, version := service.AdtySiteTermsStatus(user.Id)
	if user.StaffSiteId > 0 {
		required, version = false, "" // Staff use the dedicated workspace's site agreement gate.
	}
	isTeamEmployee := false
	if teamEmployees, err := service.AdtyIndependentTeamEmployeeSet([]int{user.Id}); err == nil {
		isTeamEmployee = teamEmployees[user.Id]
	}
	data := map[string]any{
		"id":                               user.Id,
		"username":                         user.Username,
		"display_name":                     user.DisplayName,
		"has_password":                     user.HasPassword,
		"must_change_password":             user.MustChangePassword,
		"twofa_rebind_required":            user.TwoFARebindRequired,
		"role":                             user.Role,
		"status":                           user.Status,
		"email":                            user.Email,
		"telegram_id":                      user.TelegramId,
		"group":                            user.Group,
		"quota":                            user.ToBaseUser().Quota,
		"used_quota":                       user.UsedQuota,
		"request_count":                    user.RequestCount,
		"setting":                          sanitizedSetting,
		"sidebar_modules":                  userSetting.SidebarModules, // 正确提取sidebar_modules字段
		"permissions":                      permissions,
		"adty_archived_site_owner":         service.AdtyHasArchivedSite(user.Id),
		"adty_site_owner":                  service.AdtyIsSiteOwner(user.Id), // 二开：侧边栏只对站长显示站长中心（任务 11.6）
		"adty_has_team":                    service.AdtyUserHasTeam(user.Id),
		"adty_referral_enabled":            service.IsAdtyReferralEnabledForSite(user.SiteId),
		"adty_has_legacy_site_commissions": service.AdtyUserHasLegacySiteCommissions(user.Id),
		"site_id":                          user.SiteId,
		"staff_site_id":                    user.StaffSiteId,
		"is_team_employee":                 isTeamEmployee,
		"site_terms_required":              required,
		"site_terms_version":               version,
	}
	attachWalletLotProjection(data, user)
	excluded, mainHistory, siteHistory, historyErr := service.TeamReferralHistory(model.DB, user.Id)
	data["adty_team_referral_excluded"] = excluded || historyErr != nil
	data["adty_has_legacy_main_commissions"] = mainHistory
	if excluded && siteHistory {
		data["adty_has_legacy_site_commissions"] = true
	}
	if historyErr != nil {
		common.SysError(historyErr.Error())
	}
	return data
}

// attachWalletLotProjection adds remaining 本金 and 永久赠金 from fund lots.
// The existing quota field stays the available-balance projection; this is not a second wallet.
func attachWalletLotProjection(data map[string]any, user *model.User) {
	proj, ok, err := service.ProjectWalletLotsForUser(user)
	if err != nil {
		common.SysLog(common.LogText("wallet lot projection: %s", err.Error()))
		return
	}
	if ok {
		data["wallet_lot_projection"] = proj
	}
}

// 计算用户权限的辅助函数
func calculateUserPermissions(userRole int) map[string]any {
	permissions := map[string]any{}

	// 根据用户角色计算权限
	if userRole == common.RoleRootUser {
		// 超级管理员不需要边栏设置功能
		permissions["sidebar_settings"] = false
		permissions["sidebar_modules"] = map[string]any{}
	} else if userRole == common.RoleAdminUser {
		// 管理员可以设置边栏，但不包含系统设置功能
		permissions["sidebar_settings"] = true
		permissions["sidebar_modules"] = map[string]any{
			"admin": map[string]any{
				"setting": false, // 管理员不能访问系统设置
			},
		}
	} else {
		// 普通用户只能设置个人功能，不包含管理员区域
		permissions["sidebar_settings"] = true
		permissions["sidebar_modules"] = map[string]any{
			"admin": false, // 普通用户不能访问管理员区域
		}
	}

	return permissions
}

func GetUserModels(c *gin.Context) {
	id := c.GetInt("id")
	user, err := model.GetUserMetadataCache(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	groups := service.GetUserUsableGroups(user.Group)
	group := c.Query("group")
	var groupsToQuery []string
	switch {
	case group == "":
		for g := range groups {
			if g != "auto" {
				groupsToQuery = append(groupsToQuery, g)
			}
		}
	case group == "auto":
		common.ApiErrorT(c, "Auto group has been retired; select a specific group")
		return
	default:
		if _, ok := groups[group]; ok {
			groupsToQuery = []string{group}
		}
	}
	siteID := service.AdtyRequestSiteID(c)
	if siteID == 0 {
		siteID = user.SiteId
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    service.GetSiteAllowedGroupModels(siteID, groupsToQuery),
	})
}

func UpdateSelf(c *gin.Context) {
	var requestData map[string]any
	if err := common.DecodeJson(c.Request.Body, &requestData); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// R9-10: Reject uppercase or non-ASCII keys (e.g. "Password", "pa\u017f\u017fword")
	// so encoding/json case/Unicode folding cannot bypass password_change security audits.
	for k := range requestData {
		if !isCanonicalASCIILowerKey(k) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}

	passwordRequested := false
	if value, exists := requestData["password"]; exists && value != nil {
		password, isString := value.(string)
		passwordRequested = !isString || password != ""
	}
	succeeded, notificationFailed := false, false
	reloginRequired, cacheSyncFailed, sessionRotationFailed := false, false, false
	auditRegistered := false
	if passwordRequested {
		auditRegistered = true
		defer func() {
			params := map[string]any{
				"success":             succeeded,
				"committed":           succeeded,
				"notification_failed": notificationFailed,
			}
			if succeeded {
				params["relogin_required"] = reloginRequired
				params["cache_sync_failed"] = cacheSyncFailed
				params["session_rotation_failed"] = sessionRotationFailed
			}
			recordUserSecurityAudit(c, c.GetInt("id"), "user.password_change", params)
		}()
	}
	// 检查是否是用户设置更新请求 (sidebar_modules 或 language)
	if sidebarModules, sidebarExists := requestData["sidebar_modules"]; sidebarExists && !passwordRequested {
		userId := c.GetInt("id")
		var nextSidebar string
		hasValue := false
		// 更新sidebar_modules字段（R8-19: 限制大小与 JSON 结构，防止热缓存与 DB 膨胀）
		if sidebarModulesStr, ok := sidebarModules.(string); ok {
			if len(sidebarModulesStr) > 16*1024 {
				common.ApiErrorT(c, "Invalid parameters")
				return
			}
			if trimmed := strings.TrimSpace(sidebarModulesStr); trimmed != "" {
				var parsed map[string]any
				if err := common.Unmarshal([]byte(trimmed), &parsed); err != nil {
					common.ApiErrorT(c, "Invalid parameters")
					return
				}
			}
			nextSidebar = sidebarModulesStr
			hasValue = true
		} else if sidebarModules != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}

		if err := model.MutateUserSetting(userId, func(s *dto.UserSetting) {
			if hasValue {
				s.SidebarModules = nextSidebar
			}
		}); err != nil {
			common.ApiErrorT(c, "Update failed")
			return
		}

		common.ApiSuccessT(c, "Update successful", nil)
		return
	}

	// 检查是否是语言偏好更新请求
	if language, langExists := requestData["language"]; langExists && !passwordRequested {
		userId := c.GetInt("id")
		langStr, hasLang := language.(string)
		if err := model.MutateUserSetting(userId, func(s *dto.UserSetting) {
			if hasLang {
				s.Language = i18n.OfficialPreferenceLanguage(langStr)
			}
		}); err != nil {
			common.ApiErrorT(c, "Update failed")
			return
		}

		common.ApiSuccessT(c, "Update successful", nil)
		return
	}

	// 原有的用户信息更新逻辑
	var user model.User
	requestDataBytes, err := common.Marshal(requestData)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err = common.Unmarshal(requestDataBytes, &user); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	user.Username = strings.TrimSpace(user.Username)
	if !model.ValidateUsernameNoControl(user.Username) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.Validate.StructExcept(&user, "Password"); err != nil {
		common.ApiErrorT(c, "Invalid input")
		return
	}

	cleanUser := model.User{
		Id:          c.GetInt("id"),
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.DisplayName,
	}
	if user.Password != "" {
		if !auditRegistered {
			auditRegistered = true
			defer func() {
				params := map[string]any{
					"success":             succeeded,
					"committed":           succeeded,
					"notification_failed": notificationFailed,
				}
				if succeeded {
					params["relogin_required"] = reloginRequired
					params["cache_sync_failed"] = cacheSyncFailed
					params["session_rotation_failed"] = sessionRotationFailed
				}
				recordUserSecurityAudit(c, c.GetInt("id"), "user.password_change", params)
			}()
		}
		identity, ok := middleware.GetStepUpIdentity(c)
		if !ok {
			writeSecurityOperationError(c, service.ErrAuthTokenInvalid)
			return
		}
		current, err := model.GetUserById(identity.UserID, true)
		if err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		if err := common.ValidateNewAccountPassword(user.Password); err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		firstPassword := current.Password == ""
		if !firstPassword && user.OriginalPassword == "" {
			common.ApiErrorT(c, "Invalid password")
			return
		}
		scope := service.VerificationScopePasswordChange
		if firstPassword {
			scope = service.VerificationScopePasswordSet
		}
		if middleware.RequireSecurityProof(c, service.VerificationOperation{Scope: scope}) == nil {
			return
		}
		cleanUser.OriginalPassword = user.OriginalPassword
		if err := model.ChangeUserPassword(identity, &cleanUser, firstPassword); err != nil {
			writeSecurityOperationError(c, err)
			return
		}
		succeeded = true
		notificationFailed = service.NotifyAccountSecurityChange(service.AccountMailLanguage(c, current.Id), current.Email, current.Id, i18n.MsgSecurityEventPasswordUpdated) != nil
		cacheErr := model.PublishUserAuthCache(cleanUser.Id)
		bundle, sessionErr := service.AdvanceCurrentSessionToUserVersion(identity, "password_changed")
		if cacheErr != nil || sessionErr != nil {
			cacheSyncFailed = cacheErr != nil
			sessionRotationFailed = sessionErr != nil
			reloginRequired = true
			_, _ = model.RevokeAllUserSessions(cleanUser.Id, "password_changed")
			service.ClearRefreshCookie(c)
			setAuthNoStore(c)
			data := gin.H{
				"committed":               true,
				"has_password":            true,
				"notification_warning":    notificationFailed,
				"relogin_required":        true,
				"recovery_required":       true,
				"outcome":                 "committed_relogin_required",
				"cache_sync_failed":       cacheSyncFailed,
				"session_rotation_failed": sessionRotationFailed,
			}
			c.JSON(http.StatusOK, gin.H{
				"success":          true,
				"committed":        true,
				"relogin_required": true,
				"code":             "CREDENTIAL_COMMITTED_RELOGIN_REQUIRED",
				"message":          "Password updated. Sign in again with your new password.",
				"message_key":      "Password updated. Sign in again with your new password.",
				"data":             data,
			})
			return
		}
		if bundle != nil && bundle.RefreshToken != "" {
			service.WriteRefreshCookie(c, bundle.RefreshToken)
		}
		setAuthNoStore(c)
		data := authRotationData(bundle)
		data["committed"] = true
		data["has_password"] = true
		data["notification_warning"] = notificationFailed
		data["relogin_required"] = false
		c.JSON(http.StatusOK, gin.H{
			"success":   true,
			"committed": true,
			"message":   "",
			"data":      data,
		})
		return
	}
	var beforeUsername string
	if cleanUser.Username != "" {
		if existing, readErr := model.GetUserById(cleanUser.Id, false); readErr == nil && existing != nil {
			beforeUsername = existing.Username
		}
	}
	if err := cleanUser.Update(false); err != nil {
		common.ApiError(c, err)
		return
	}
	if cleanUser.Username != "" && beforeUsername != "" && beforeUsername != cleanUser.Username {
		recordUserSecurityAudit(c, cleanUser.Id, "user.username_change", map[string]any{
			"before": beforeUsername,
			"after":  cleanUser.Username,
		})
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
	return
}

func DeleteSelf(c *gin.Context) {
	setAuthNoStore(c)
	succeeded := false
	var revokedAccessTokens int64
	defer func() {
		params := map[string]any{"success": succeeded}
		if succeeded {
			params["revoked_access_tokens"] = revokedAccessTokens
		}
		recordUserSecurityAudit(c, c.GetInt("id"), "user.account_delete", params)
	}()
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	account, err := model.GetSelfUserById(identity.UserID)
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}
	body, ok := decodeAccountDeletionRequestBody(c)
	if !ok {
		return
	}
	waiveAssets := body.ConfirmForfeitAssets || body.WaiveAssets
	// Precheck account deletion eligibility BEFORE burning one-time security proof or email code.
	if err := model.CheckUserDeletePreconditions(account.Id); err != nil {
		if writeUserDeleteBlockError(c, err) {
			return
		}
		writeSecurityOperationError(c, err)
		return
	}
	summary, sumErr := model.GetUserDeletePrecheckSummary(account.Id)
	if sumErr != nil {
		writeSecurityOperationError(c, sumErr)
		return
	}
	if summary.WaiverRequired && !waiveAssets {
		writeUserDeleteBlockError(c, model.ErrUserDeleteAssetsRequireWaiver)
		return
	}
	operation, ok := accountDeletionOperation(c, account, body)
	if !ok {
		return
	}
	authorization := middleware.RequireSecurityProof(c, operation)
	if authorization == nil {
		return
	}
	if !verifyAccountDeletionConfirmation(c, account, body, authorization) {
		return
	}
	if revokedAccessTokens, err = model.DeleteUserForSessionWithOptions(identity, waiveAssets); err != nil {
		if writeUserDeleteBlockError(c, err) {
			return
		}
		writeSecurityOperationError(c, err)
		return
	}
	succeeded = true
	service.ClearRefreshCookie(c)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    gin.H{},
	})
}

type UpdateUserSettingRequest struct {
	QuotaWarningType                 string  `json:"notify_type"`
	QuotaWarningThreshold            float64 `json:"quota_warning_threshold"`
	QuotaWarningEnabled              *bool   `json:"quota_warning_enabled,omitempty"`
	NotificationEmail                string  `json:"notification_email,omitempty"`
	UpstreamModelUpdateNotifyEnabled *bool   `json:"upstream_model_update_notify_enabled,omitempty"`
	ChannelNotifyEnabled             *bool   `json:"channel_notify_enabled,omitempty"`
	AcceptUnsetModelRatioModel       bool    `json:"accept_unset_model_ratio_model"`
	RecordIpLog                      bool    `json:"record_ip_log"`
}

func UpdateUserSetting(c *gin.Context) {
	var req UpdateUserSettingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	// R8-19: Bound hot-cached user setting string fields before validation/persistence.
	if len(req.NotificationEmail) > 320 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	// 仅支持邮件通知（Bark / Gotify / Webhook 通知已退役）
	if req.QuotaWarningType == "" {
		req.QuotaWarningType = dto.NotifyTypeEmail
	}
	if req.QuotaWarningType != dto.NotifyTypeEmail {
		common.ApiErrorT(c, "Invalid warning type")
		return
	}

	// 验证预警阈值，0 表示使用系统默认阈值
	if math.IsNaN(req.QuotaWarningThreshold) || math.IsInf(req.QuotaWarningThreshold, 0) || req.QuotaWarningThreshold < 0 || req.QuotaWarningThreshold > float64(common.MaxWalletQuota) {
		if req.QuotaWarningThreshold < 0 {
			common.ApiErrorT(c, "Reminder threshold cannot be negative")
		} else {
			common.ApiErrorT(c, "Invalid parameters")
		}
		return
	}

	// 验证邮件地址（R4-049: 严格校验单邮箱，禁止多收件人列表）
	if strings.TrimSpace(req.NotificationEmail) != "" {
		validatedEmail, err := service.ValidateSingleNotificationEmail(req.NotificationEmail)
		if err != nil {
			common.ApiErrorT(c, "Invalid email address")
			return
		}
		req.NotificationEmail = validatedEmail
	}

	userId := c.GetInt("id")
	userRole := c.GetInt("role")
	// 事务行锁内读-改-写，避免并发修改语言/侧边栏/通知配置相互覆盖 (Lost Update)
	if err := model.MutateUserSetting(userId, func(settings *dto.UserSetting) {
		settings.NotifyType = dto.NotifyTypeEmail
		settings.QuotaWarningThreshold = req.QuotaWarningThreshold
		// GAP-P1-17: User-level AcceptUnsetRatioModel is permanently disabled; only Root SelfUseModeEnabled may allow unset models.
		settings.AcceptUnsetRatioModel = false
		settings.RecordIpLog = req.RecordIpLog
		if req.QuotaWarningEnabled != nil {
			settings.QuotaWarningEnabled = req.QuotaWarningEnabled
		}
		if userRole >= common.RoleAdminUser {
			if req.UpstreamModelUpdateNotifyEnabled != nil {
				settings.UpstreamModelUpdateNotifyEnabled = *req.UpstreamModelUpdateNotifyEnabled
			}
			if req.ChannelNotifyEnabled != nil {
				settings.ChannelNotifyEnabled = req.ChannelNotifyEnabled
			}
		}

		// 清理历史退役通知渠道字段，仅保留邮件通知配置
		settings.WebhookUrl, settings.WebhookSecret = "", ""
		settings.BarkUrl = ""
		settings.GotifyUrl, settings.GotifyToken, settings.GotifyPriority = "", "", 0
		settings.NotificationEmail = req.NotificationEmail
	}); err != nil {
		var msg *common.Message
		if errors.As(err, &msg) {
			common.ApiError(c, msg)
			return
		}
		common.ApiErrorT(c, "Update failed")
		return
	}

	common.ApiSuccessT(c, "Settings updated", nil)
}
