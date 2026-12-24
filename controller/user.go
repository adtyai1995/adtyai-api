package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func CreateUser(c *gin.Context) {
	var user model.User
	err := common.DecodeJson(c.Request.Body, &user)
	user.Username = strings.TrimSpace(user.Username)
	if err != nil || user.Username == "" || !model.ValidateUsernameNoControl(user.Username) || user.Password == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.Validate.Struct(&user); err != nil {
		common.ApiErrorT(c, "Invalid input {{error}}", map[string]any{"error": err.Error()})
		return
	}
	if !common.IsValidateRole(user.Role) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if user.DisplayName == "" {
		user.DisplayName = user.Username
	}
	if user.Role == common.RoleGuestUser {
		user.Role = common.RoleCommonUser
	}
	myRole := c.GetInt("role")
	if user.Role >= myRole {
		common.ApiErrorT(c, "Cannot create users with permission level equal to or higher than yourself")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	if err := common.ValidateNewAccountPassword(user.Password); err != nil {
		common.ApiError(c, err)
		return
	}
	if user.AdminPermissions != nil && myRole != common.RoleRootUser {
		common.ApiErrorT(c, "Only super administrators can update admin permissions")
		return
	}
	group := strings.TrimSpace(user.Group)
	if group != "" {
		if group != model.AdtyDefaultGroupID {
			if err := adtyAuthorizeAdminActions(c, authz.AdtyUserGroup); err != nil {
				denyAdtyAdminAction(c)
				return
			}
		}
		if service.AdtyAdminPermissionsEnabled() {
			active, err := model.ActiveAdtyGroupIDs()
			if err != nil {
				common.ApiError(c, err)
				return
			}
			if _, ok := active[group]; !ok {
				common.ApiErrorT(c, "Group not found")
				return
			}
		}
	}
	// Even for admin users, we cannot fully trust them!
	auditParams := map[string]any{"role": user.Role}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserCreate, service.AdminUserCreateContext{Role: user.Role})
	if authorization == nil {
		return
	}
	auditParams["verification_method"] = authorization.Method
	cleanUser := model.User{
		Username:    user.Username,
		Password:    user.Password,
		DisplayName: user.DisplayName,
		Role:        user.Role, // 保持管理员设置的角色
		Group:       group,
	}
	authzTouched := false
	auditEvents := make([]model.AuditLog, 0, 2)
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if group != "" {
			if err := model.PreLockAdtyGroupsTx(tx, group); err != nil {
				return err
			}
		}
		if err := cleanUser.InsertWithTx(tx, 0); err != nil {
			return err
		}
		// Do not force the legacy column default "default" when caller omits/clears group.
		if group == "" {
			if err := tx.Model(&model.User{}).Where("id = ?", cleanUser.Id).Update("group", "").Error; err != nil {
				return err
			}
			cleanUser.Group = ""
		}
		touched, _, err := updateAdminPermissionsForUserInTx(c, tx, cleanUser.Id, cleanUser.Role, user.AdminPermissions)
		authzTouched = touched
		if err != nil {
			return err
		}
		if touched && cleanUser.Role >= common.RoleAdminUser && user.AdminPermissions != nil {
			event, err := appendAdtyPermissionAuditTx(c, tx, cleanUser.Id, cleanUser.Role, authz.PermissionsMap{}, user.AdminPermissions)
			if err != nil {
				return err
			}
			auditEvents = append(auditEvents, event)
			auditParams["admin_permissions_updated"] = true
		}
		auditParams["username"] = cleanUser.Username
		createEvent := prepareManageAudit(c, cleanUser.Id, "user.create", auditParams)
		if err := model.AppendAuditIntentTx(tx, createEvent); err != nil {
			return err
		}
		auditEvents = append(auditEvents, createEvent)
		return nil
	}); err != nil {
		if errors.Is(err, errAdtyAdminActionDenied) {
			denyAdtyAdminAction(c)
			return
		}
		if errors.Is(err, model.ErrUsernameAlreadyTaken) {
			common.ApiErrorT(c, "Username already exists or has been deleted")
			return
		}
		common.ApiError(c, err)
		return
	}
	deliverCommittedAudits(c, auditEvents)
	var postCommitWarnings []string
	if authzTouched {
		if err := authz.AfterPolicyMutated(); err != nil {
			postCommitWarnings = append(postCommitWarnings, "policy_reload_failed")
		}
	}
	cleanUser.FinishInsert(0)
	if len(postCommitWarnings) > 0 {
		c.JSON(http.StatusOK, gin.H{
			"success":              true,
			"committed":            true,
			"recovery_required":    true,
			"post_commit_warnings": postCommitWarnings,
			"message":              "",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func updateAdminPermissionsForUserInTx(c *gin.Context, tx *gorm.DB, userID int, userRole int, permissions map[string]map[string]bool) (bool, []model.AuditLog, error) {
	if isAccessTokenRequest(c) && (permissions != nil || userRole >= common.RoleAdminUser) {
		return false, nil, errAdtyAdminActionDenied
	}
	if permissions == nil {
		if userRole < common.RoleAdminUser && c.GetInt("role") == common.RoleRootUser {
			if err := authz.ClearUserAuthorizationInTx(tx, userID); err != nil {
				return true, nil, err
			}
			return true, nil, nil
		}
		return false, nil, nil
	}
	if c.GetInt("role") != common.RoleRootUser {
		return false, nil, common.NewMessage("Only super administrators can update admin permissions")
	}
	if userRole < common.RoleAdminUser {
		if err := authz.ClearUserAuthorizationInTx(tx, userID); err != nil {
			return true, nil, err
		}
		return true, nil, nil
	}
	var beforeCaps authz.PermissionsMap
	if userRole < common.RoleRootUser {
		var err error
		beforeCaps, err = authz.CapabilitiesInTx(tx, userID, userRole)
		if err != nil {
			return false, nil, err
		}
	}
	if err := authz.SetUserPermissionsInTx(tx, userID, permissions); err != nil {
		return true, nil, err
	}
	var ticketAudits []model.AuditLog
	if userRole < common.RoleRootUser {
		afterCaps, err := authz.CapabilitiesInTx(tx, userID, userRole)
		if err != nil {
			return true, nil, err
		}
		beforeMain := beforeCaps[authz.ResourceAdtyTicket]["manage"]
		beforeAll := beforeCaps[authz.ResourceAdtyTicket]["manage_all"]
		afterMain := afterCaps[authz.ResourceAdtyTicket]["manage"]
		afterAll := afterCaps[authz.ResourceAdtyTicket]["manage_all"]
		if (beforeMain || beforeAll) && !afterMain && !afterAll {
			_, audits, err := service.ReleaseAssigneeOpenTicketsWithAuditsTx(tx, userID, c.GetInt("id"), "ticket_permission_revoked")
			if err != nil {
				return true, nil, err
			}
			ticketAudits = append(ticketAudits, audits...)
		} else if beforeAll && !afterAll {
			_, audits, err := service.ReleaseAssigneeSubsiteOpenTicketsWithAuditsTx(tx, userID, c.GetInt("id"), "ticket_subsite_permission_revoked")
			if err != nil {
				return true, nil, err
			}
			ticketAudits = append(ticketAudits, audits...)
		}
	}
	return true, ticketAudits, nil
}

type ManageRequest struct {
	Id     int    `json:"id"`
	Action string `json:"action"`
	Value  int    `json:"value"`
	Mode   string `json:"mode"`
	// 二开：人工调额的原因（必填）和幂等键（任务 7.2）
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
	model.AdtyQuotaAdjustProvenance
}

// ManageUser Only admin user can do this
func ManageUser(c *gin.Context) {
	var req ManageRequest
	err := common.DecodeJson(c.Request.Body, &req)

	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	// 二开：按动作检查权限，要在 add_quota 提前返回之前（任务 2.6）
	if !adtyCheckManageAction(c, req) {
		return
	}
	if req.Action == "add_quota" {
		manageUserQuota(c, req)
		return
	}
	if req.Id <= 0 {
		common.ApiErrorT(c, "User does not exist")
		return
	}
	var user model.User
	if err := model.DB.Unscoped().First(&user, req.Id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "User does not exist")
			return
		}
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}
	if isAccessTokenRequest(c) && user.Role >= common.RoleAdminUser {
		denyAdtyAdminAction(c)
		return
	}
	delta := model.User{Id: user.Id}
	switch req.Action {
	case "disable":
		delta.Status = common.UserStatusDisabled
		user.Status = common.UserStatusDisabled
		if user.Role == common.RoleRootUser {
			common.ApiErrorT(c, "Cannot disable super administrator user")
			return
		}
	case "enable":
		delta.Status = common.UserStatusEnabled
		user.Status = common.UserStatusEnabled
	case "delete":
		if user.Role == common.RoleRootUser {
			common.ApiErrorT(c, "Cannot delete super administrator account")
			return
		}
		authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserDelete, service.AdminUserContext{UserID: user.Id})
		if authorization == nil {
			return
		}
		revokedAccessTokens, err := user.DeleteForActorWithID(c.GetInt("id"), myRole, isAccessTokenRequest(c))
		if err != nil {
			if errors.Is(err, model.ErrAdminTargetSessionRequired) {
				denyAdtyAdminAction(c)
				return
			}
			if errors.Is(err, model.ErrUserQuotaPermission) {
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to update users of same or higher permission level"))
				return
			}
			if writeUserDeleteBlockError(c, err) {
				return
			}
			common.ApiError(c, err)
			return
		}
		// 删除用户后，强制清理 Redis 中所有该用户令牌的缓存，
		// 避免已缓存的令牌在 TTL 过期前仍能通过 TokenAuth 校验。
		if err := model.InvalidateUserTokensCache(user.Id); err != nil {
			common.SysLog(common.LogText("failed to invalidate tokens cache for user %d: %s", user.Id, err.Error()))
		}
		recordManageAuditFor(c, user.Id, "user.manage", map[string]any{
			"action":                req.Action,
			"username":              user.Username,
			"id":                    user.Id,
			"verification_method":   authorization.Method,
			"revoked_access_tokens": revokedAccessTokens,
		})
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
		})
		return
	case "promote":
		if myRole != common.RoleRootUser {
			common.ApiErrorT(c, "Regular administrators cannot promote other users to administrator")
			return
		}
		if user.Role >= common.RoleAdminUser {
			common.ApiErrorT(c, "This user is already an administrator")
			return
		}
		if user.SiteId > 0 || user.StaffSiteId > 0 {
			common.ApiErrorStatus(c, http.StatusForbidden, model.ErrCannotPromoteScopedUser)
			return
		}
		isSiteOwner, ownerErr := service.AdtyIsAnySiteOwnerStrict(user.Id)
		if ownerErr != nil {
			common.ApiError(c, ownerErr)
			return
		}
		if isSiteOwner {
			common.ApiErrorStatus(c, http.StatusForbidden, model.ErrCannotPromoteScopedUser)
			return
		}
		isTeamEmployee, empErr := service.AdtyIsIndependentTeamEmployee(user.Id)
		if empErr != nil {
			common.ApiError(c, empErr)
			return
		}
		if isTeamEmployee {
			common.ApiErrorStatus(c, http.StatusForbidden, model.ErrCannotPromoteScopedUser)
			return
		}
		delta.Role = common.RoleAdminUser
		user.Role = common.RoleAdminUser
	case "demote":
		if user.Role == common.RoleRootUser {
			common.ApiErrorT(c, "Cannot demote super administrator user")
			return
		}
		if user.Role == common.RoleCommonUser {
			common.ApiErrorT(c, "This user is already a common user")
			return
		}
		delta.Role = common.RoleCommonUser
		user.Role = common.RoleCommonUser
	default:
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserManage, service.AdminUserManageContext{UserID: user.Id, Action: req.Action})
	if authorization == nil {
		return
	}
	changed := false
	var staffUserIDs []int
	var ticketAudits []model.AuditLog
	var postCommitWarnings []string
	if req.Action == "demote" {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			var txErr error
			changed, txErr = model.ApplyManagedUserAccessForActorTx(tx, &delta, myRole, isAccessTokenRequest(c))
			if txErr != nil {
				return txErr
			}
			if err := authz.ClearUserAuthorizationInTx(tx, user.Id); err != nil {
				return err
			}
			_, audits, err := service.ReleaseAssigneeOpenTicketsWithAuditsTx(tx, user.Id, c.GetInt("id"), "admin_demote")
			if err != nil {
				return err
			}
			ticketAudits = append(ticketAudits, audits...)
			return nil
		}); err != nil {
			if errors.Is(err, model.ErrAdminTargetSessionRequired) {
				denyAdtyAdminAction(c)
				return
			}
			if errors.Is(err, model.ErrUserQuotaPermission) {
				common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to update users of same or higher permission level"))
				return
			}
			common.ApiError(c, err)
			return
		}
		service.DeliverAdtyCommittedAudits(ticketAudits)
		if err := authz.AfterPolicyMutated(); err != nil {
			postCommitWarnings = append(postCommitWarnings, "policy_reload_failed")
		}
	} else if err := model.DB.Transaction(func(tx *gorm.DB) error {
		staffUserIDs = nil
		if req.Action == "disable" {
			var lockErr error
			staffUserIDs, lockErr = service.PreLockSiteOwnerStaffForDisableTx(tx, user.Id)
			if lockErr != nil {
				return lockErr
			}
		}
		var txErr error
		changed, txErr = model.ApplyManagedUserAccessForActorTx(tx, &delta, myRole, isAccessTokenRequest(c))
		if txErr != nil {
			return txErr
		}
		if req.Action == "disable" {
			var audits []model.AuditLog
			audits, txErr = service.ReleaseAssigneesOpenTicketsWithAuditsTx(tx, user.Id, staffUserIDs, c.GetInt("id"), "admin_disable", "site_owner_disabled")
			if txErr == nil {
				ticketAudits = append(ticketAudits, audits...)
			}
		}
		return txErr
	}); err != nil {
		if errors.Is(err, model.ErrAdminTargetSessionRequired) {
			denyAdtyAdminAction(c)
			return
		}
		if errors.Is(err, model.ErrUserQuotaPermission) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to update users of same or higher permission level"))
			return
		}
		common.ApiError(c, err)
		return
	} else {
		service.DeliverAdtyCommittedAudits(ticketAudits)
	}
	if delta.Status != 0 {
		user.Status = delta.Status
	}
	if changed {
		if err := model.PublishUserAuthCache(user.Id); err != nil {
			postCommitWarnings = append(postCommitWarnings, "auth_cache_publish_failed")
		}
		reason := "user_security_changed"
		if req.Action == "demote" {
			reason = "admin_demote"
		}
		if _, err := model.RevokeAllUserSessions(user.Id, reason); err != nil {
			postCommitWarnings = append(postCommitWarnings, "session_revoke_failed")
		}
		if req.Action == "disable" && len(staffUserIDs) > 0 {
			staffRevokeFailed := false
			for _, staffID := range staffUserIDs {
				if _, err := model.RevokeAllUserSessions(staffID, "site_owner_disabled"); err != nil {
					staffRevokeFailed = true
				}
			}
			if staffRevokeFailed {
				postCommitWarnings = append(postCommitWarnings, "staff_session_revoke_failed")
			}
		}
	}
	// Role and status were written by themselves. Publish and revoke already
	// ran when that write changed access. Only PAT/relay token caches still
	// need an explicit invalidation; deleting the user hash here would discard
	// the freshly published auth-version floor.
	if err := model.InvalidateUserTokensCache(user.Id); err != nil {
		common.SysLog(common.LogText("failed to invalidate tokens cache for user %d: %s", user.Id, err.Error()))
	}
	recordManageAuditFor(c, user.Id, "user.manage", map[string]any{
		"action":              req.Action,
		"username":            user.Username,
		"id":                  user.Id,
		"verification_method": authorization.Method,
	})
	clearUser := model.User{
		Role:   user.Role,
		Status: user.Status,
	}
	resp := gin.H{
		"success":   true,
		"committed": true,
		"message":   "",
		"data":      clearUser,
	}
	if len(postCommitWarnings) > 0 {
		resp["recovery_required"] = true
		resp["post_commit_warnings"] = postCommitWarnings
	}
	c.JSON(http.StatusOK, resp)
	return
}
