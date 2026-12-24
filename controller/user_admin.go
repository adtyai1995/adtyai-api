package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type adminUserResponse struct {
	Id                    int                        `json:"id"`
	Username              string                     `json:"username"`
	DisplayName           string                     `json:"display_name"`
	Role                  int                        `json:"role"`
	Status                int                        `json:"status"`
	Email                 string                     `json:"email"`
	TelegramId            string                     `json:"telegram_id"`
	Quota                 int                        `json:"quota"`
	LiveQuota             int                        `json:"live_quota"`
	UsedQuota             int                        `json:"used_quota"`
	RequestCount          int                        `json:"request_count"`
	Group                 string                     `json:"group"`
	DeletedAt             gorm.DeletedAt             `json:"DeletedAt"`
	Setting               string                     `json:"setting"`
	Remark                string                     `json:"remark,omitempty"`
	CreatedAt             int64                      `json:"created_at"`
	LastLoginAt           int64                      `json:"last_login_at"`
	SiteId                int                        `json:"site_id"`
	SiteName              string                     `json:"site_name"`
	InheritedFromSiteId   int                        `json:"inherited_from_site_id"`
	StaffSiteId           int                        `json:"staff_site_id"`
	IsTeamEmployee        bool                       `json:"is_team_employee"`
	AdtySiteOwner         bool                       `json:"adty_site_owner"`
	AdtyArchivedSiteOwner bool                       `json:"adty_archived_site_owner,omitempty"`
	AdminPermissions      map[string]map[string]bool `json:"admin_permissions,omitempty"`
}

func sanitizeAdminUserSetting(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var parsed dto.UserSetting
	if err := common.UnmarshalJsonStr(trimmed, &parsed); err != nil {
		return ""
	}
	parsed.WebhookSecret = ""
	parsed.WebhookUrl = ""
	parsed.GotifyToken = ""
	parsed.GotifyUrl = ""
	parsed.BarkUrl = ""
	encoded, err := common.Marshal(parsed)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func buildAdminUserResponses(users []*model.User) ([]adminUserResponse, error) {
	siteIDs := make([]int, len(users))
	userIDs := make([]int, len(users))
	for i, user := range users {
		siteIDs[i] = user.SiteId
		userIDs[i] = user.Id
	}
	names, err := service.AdtySiteNames(siteIDs)
	if err != nil {
		return nil, err
	}
	teamEmployees, err := service.AdtyIndependentTeamEmployeeSet(userIDs)
	if err != nil {
		return nil, err
	}
	siteOwners, err := service.AdtySiteOwnerIDSet(userIDs)
	if err != nil {
		return nil, err
	}
	archivedSiteOwners, err := service.AdtyArchivedSiteOwnerIDSet(userIDs)
	if err != nil {
		return nil, err
	}
	items := make([]adminUserResponse, len(users))
	for i, user := range users {
		items[i] = adminUserResponse{
			Id:                    user.Id,
			Username:              user.Username,
			DisplayName:           user.DisplayName,
			Role:                  user.Role,
			Status:                user.Status,
			Email:                 user.Email,
			TelegramId:            user.TelegramId,
			Quota:                 user.Quota,
			LiveQuota:             user.ToBaseUser().Quota,
			UsedQuota:             user.UsedQuota,
			RequestCount:          user.RequestCount,
			Group:                 user.Group,
			DeletedAt:             user.DeletedAt,
			Setting:               sanitizeAdminUserSetting(user.Setting),
			Remark:                user.Remark,
			CreatedAt:             user.CreatedAt,
			LastLoginAt:           user.LastLoginAt,
			SiteId:                user.SiteId,
			SiteName:              names[user.SiteId],
			InheritedFromSiteId:   user.InheritedFromSiteId,
			StaffSiteId:           user.StaffSiteId,
			IsTeamEmployee:        teamEmployees[user.Id],
			AdtySiteOwner:         siteOwners[user.Id],
			AdtyArchivedSiteOwner: archivedSiteOwners[user.Id],
			AdminPermissions:      user.AdminPermissions,
		}
	}
	return items, nil
}

// A present site_id must be a nonnegative integer; omission means every visible site.
func userSiteFilter(c *gin.Context) (*int, error) {
	value, present := c.GetQueryArray("site_id")
	if !present {
		return nil, nil
	}
	if len(value) != 1 || value[0] == "" || strings.IndexFunc(value[0], func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	siteID, err := strconv.Atoi(value[0])
	if err != nil {
		return nil, common.NewMessage("Invalid parameters")
	}
	return &siteID, nil
}

func GetUserSites(c *gin.Context) {
	belowRole := visibleUserRoleCeiling(c.GetInt("role"))
	openOnly := c.Query("open_only") == "1" || strings.EqualFold(c.Query("open_only"), "true")
	var (
		siteIDs []int
		err     error
	)
	if openOnly {
		siteIDs, err = model.GetOpenUserSiteIDs(belowRole)
	} else {
		siteIDs, err = model.GetUserSiteIDs(belowRole)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	names, err := service.AdtySiteNames(siteIDs)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	type siteChoice struct {
		SiteID   int    `json:"site_id"`
		SiteName string `json:"site_name"`
		IsMain   bool   `json:"is_main"`
	}
	items := make([]siteChoice, len(siteIDs))
	for i, id := range siteIDs {
		if id == 0 {
			items[i] = siteChoice{SiteID: 0, SiteName: "Main site", IsMain: true}
			continue
		}
		items[i] = siteChoice{SiteID: id, SiteName: names[id], IsMain: false}
	}
	common.ApiSuccess(c, items)
}

func GetAllUsers(c *gin.Context) {
	siteID, err := userSiteFilter(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	pageInfo := common.GetPageQuery(c)
	sortOptions := model.NewUserSortOptions(c.Query("sort_by"), c.Query("sort_order"))
	users, total, err := model.GetAllUsers(pageInfo, visibleUserRoleCeiling(c.GetInt("role")), siteID, sortOptions)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items, err := buildAdminUserResponses(users)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
	return
}

func SearchUsers(c *gin.Context) {
	siteID, err := userSiteFilter(c)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	keyword := c.Query("keyword")
	group := c.Query("group")
	var role *int
	if roleStr := c.Query("role"); roleStr != "" {
		if parsed, err := strconv.Atoi(roleStr); err == nil {
			role = &parsed
		}
	}
	var status *int
	if statusStr := c.Query("status"); statusStr != "" {
		if parsed, err := strconv.Atoi(statusStr); err == nil {
			status = &parsed
		}
	}
	pageInfo := common.GetPageQuery(c)
	sortOptions := model.NewUserSortOptions(c.Query("sort_by"), c.Query("sort_order"))
	users, total, err := model.SearchUsers(keyword, group, role, status, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), visibleUserRoleCeiling(c.GetInt("role")), siteID, sortOptions)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	items, err := buildAdminUserResponses(users)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
	return
}

func canManageTargetRole(myRole int, targetRole int) bool {
	return myRole == common.RoleRootUser || myRole > targetRole
}

// visibleUserRoleCeiling 是列表和搜索能看到的最高角色。根用户看全部，其它人看不到同级或更高角色。
func visibleUserRoleCeiling(myRole int) int {
	if myRole == common.RoleRootUser {
		return 0
	}
	return myRole
}

func GetUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorT(c, "No permission to access users of same or higher level")
		return
	}
	user.AdminPermissions = authz.Capabilities(user.Id, user.Role)
	items, err := buildAdminUserResponses([]*model.User{user})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    items[0],
	})
	return
}

// adtyStaffMinPasswordLength is the site staff password minimum (rules/01 §6),
// also enforced by the site owner's staff service.
const (
	adtyStaffMinPasswordLength     = 15
	adtyStaffPasswordLengthMessage = "Staff passwords must contain between 15 and 128 characters."
)

func UpdateUser(c *gin.Context) {
	var updatedUser model.User
	err := common.DecodeJson(c.Request.Body, &updatedUser)
	if err != nil || updatedUser.Id == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	updatedUser.Username = strings.TrimSpace(updatedUser.Username)
	if updatedUser.Username == "" || !model.ValidateUsernameNoControl(updatedUser.Username) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.Validate.StructExcept(&updatedUser, "Password"); err != nil {
		common.ApiErrorT(c, "Invalid input {{error}}", map[string]any{"error": err.Error()})
		return
	}
	originUser, err := model.GetUserById(updatedUser.Id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if updatedUser.Role != common.RoleGuestUser && updatedUser.Role != originUser.Role {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	updatedUser.Role = originUser.Role
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, originUser.Role) {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	if updatedUser.AdminPermissions != nil && myRole != common.RoleRootUser {
		common.ApiErrorT(c, "Only super administrators can update admin permissions")
		return
	}
	groupProvided := strings.TrimSpace(updatedUser.Group) != ""
	if !groupProvided {
		updatedUser.Group = originUser.Group
	} else {
		updatedUser.Group = strings.TrimSpace(updatedUser.Group)
	}
	// 二开：改分组要用户·改分组，目标分组要在分组表里（任务 2.6）
	if !adtyCheckUserUpdate(c, originUser, &updatedUser) {
		return
	}
	updatePassword := updatedUser.Password != ""
	// rules/01 §6: a site staff identity keeps the staff password minimum on every reset path.
	if updatePassword && originUser.StaffSiteId > 0 && utf8.RuneCountInString(updatedUser.Password) < adtyStaffMinPasswordLength {
		common.ApiErrorT(c, adtyStaffPasswordLengthMessage)
		return
	}
	targetIsSiteOwner := false
	if updatePassword {
		var ok bool
		if err := common.ValidateNewAccountPassword(updatedUser.Password); err != nil {
			common.ApiError(c, err)
			return
		}
		if targetIsSiteOwner, ok = adtyGuardSiteOwnerPasswordChange(c, originUser.Id); !ok {
			return
		}
	}
	auditParams := map[string]any{
		"username": originUser.Username,
		"id":       updatedUser.Id,
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserUpdate, service.AdminUserContext{UserID: updatedUser.Id})
	if authorization == nil {
		return
	}
	auditParams["verification_method"] = authorization.Method
	auditParams["password_reset"] = updatePassword
	auditParams["admin_permissions_updated"] = updatedUser.AdminPermissions != nil
	authzTouched := false
	auditEvents := make([]model.AuditLog, 0, 2)
	var ticketAudits []model.AuditLog
	previousAuthVersion := originUser.AuthVersion
	var prevUsername, targetEmail string
	var targetSiteID int
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		// Maintain canonical lock order adty_groups -> users only when group is explicitly provided (R6-05 / R7-18).
		// Allow locking an existing soft-deleted group row so callers echoing the user's
		// unchanged legacy group are not rejected before comparing against current.Group.
		targetGroupDeleted := false
		if groupProvided && updatedUser.Group != "" {
			var err error
			targetGroupDeleted, err = model.PreLockAdtyGroupRowAllowDeletedTx(tx, updatedUser.Group)
			if err != nil {
				return err
			}
		}
		if err := model.PreLockScopedEmployeeRowsTx(tx, updatedUser.Id); err != nil {
			return err
		}
		var current model.User
		if err := model.AdtyLockForUpdate(tx).First(&current, updatedUser.Id).Error; err != nil {
			return err
		}
		if !groupProvided {
			updatedUser.Group = current.Group
		}
		if !canManageTargetRole(myRole, current.Role) {
			return common.NewMessage("No permission to update users of same or higher permission level")
		}
		if isAccessTokenRequest(c) && (current.Role >= common.RoleAdminUser || updatedUser.AdminPermissions != nil) {
			return errAdtyAdminActionDenied
		}
		if groupProvided && current.Group != updatedUser.Group {
			if targetGroupDeleted {
				return model.ErrAdtyGroupNotFound
			}
			if err := adtyAuthorizeAdminActions(c, authz.AdtyUserGroup); err != nil {
				return err
			}
		}
		if updatePassword {
			isOwnerInTx, ownerErr := model.AdtyIsAnySiteOwnerTx(tx, updatedUser.Id)
			if ownerErr != nil {
				return ownerErr
			}
			if isOwnerInTx && myRole != common.RoleRootUser {
				return errAdtyAdminActionDenied
			}
			targetIsSiteOwner = targetIsSiteOwner || isOwnerInTx
		}
		previousAuthVersion = current.AuthVersion
		prevUsername = current.Username
		targetEmail = current.Email
		targetSiteID = current.SiteId
		auditParams["username"], auditParams["target_role"] = current.Username, current.Role
		auditEvents = append(auditEvents, prepareManageAudit(c, updatedUser.Id, "user.update", auditParams))
		if err := updatedUser.EditWithOptionsTx(tx, updatePassword, groupProvided); err != nil {
			return err
		}
		if updatePassword {
			if _, err := model.DeleteUserAccessTokensWithTx(tx, updatedUser.Id); err != nil {
				return err
			}
			if targetIsSiteOwner {
				if err := service.CreateAdtySiteOwnerPasswordResetNoticeTx(tx, updatedUser.Id, c.GetInt("id")); err != nil {
					return err
				}
			}
		}
		var before authz.PermissionsMap
		if updatedUser.AdminPermissions != nil && current.Role >= common.RoleAdminUser {
			var err error
			before, err = authz.CapabilitiesInTx(tx, updatedUser.Id, current.Role)
			if err != nil {
				return err
			}
		}
		touched, releasedAudits, err := updateAdminPermissionsForUserInTx(c, tx, updatedUser.Id, current.Role, updatedUser.AdminPermissions)
		authzTouched = touched
		if err != nil {
			return err
		}
		ticketAudits = append(ticketAudits, releasedAudits...)
		if before != nil {
			event, err := appendAdtyPermissionAuditTx(c, tx, updatedUser.Id, current.Role, before, updatedUser.AdminPermissions)
			if err != nil {
				return err
			}
			auditEvents = append(auditEvents, event)
		}
		return model.AppendAuditIntentTx(tx, auditEvents[0])
	}); err != nil {
		if errors.Is(err, errAdtyAdminActionDenied) {
			denyAdtyAdminAction(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	deliverCommittedAudits(c, auditEvents)
	service.DeliverAdtyCommittedAudits(ticketAudits)
	var postCommitWarnings []string
	if authzTouched {
		if err := authz.AfterPolicyMutated(); err != nil {
			postCommitWarnings = append(postCommitWarnings, "policy_reload_failed")
		}
	}
	if updatedUser.AuthVersion > previousAuthVersion {
		if _, err := model.RevokeAllUserSessions(updatedUser.Id, "admin_user_update"); err != nil {
			postCommitWarnings = append(postCommitWarnings, "session_revoke_failed")
		}
	}
	if updatePassword {
		model.ClearAccountLoginFailures(updatedUser.Id, updatedUser.Username, targetEmail, targetSiteID)
		if prevUsername != "" && !strings.EqualFold(prevUsername, updatedUser.Username) {
			common.ClearLoginFailures(prevUsername)
		}
	}
	if updatedUser.AuthVersion > previousAuthVersion || updatePassword {
		model.AdtyInvalidateUserCaches([]int{updatedUser.Id})
	}
	if err := model.PublishUserAuthCache(updatedUser.Id); err != nil {
		postCommitWarnings = append(postCommitWarnings, "auth_cache_publish_failed")
	}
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
		"success":   true,
		"committed": true,
		"message":   "",
	})
	return
}

// AdminResetUserPassword allows an administrator or root user to set a new
// manual password or generate a random alphanumeric password for a managed user.
// Existing sessions, PATs, and legacy access tokens are revoked immediately.
func AdminResetUserPassword(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	var body struct {
		Password string `json:"password"`
		Random   bool   `json:"random"`
		Length   int    `json:"length"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if body.Random {
		if body.Length != 0 && (body.Length < common.MinRandomAccountPasswordLength || body.Length > common.MaxRandomAccountPasswordLength) {
			common.ApiError(c, common.ErrRandomAccountPasswordLength)
			return
		}
	} else if err := common.ValidateNewAccountPassword(body.Password); err != nil {
		common.ApiError(c, err)
		return
	}
	originUser, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, originUser.Role) {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}
	if isAccessTokenRequest(c) && originUser.Role >= common.RoleAdminUser {
		denyAdtyAdminAction(c)
		return
	}
	targetIsSiteOwner, ok := adtyGuardSiteOwnerPasswordChange(c, originUser.Id)
	if !ok {
		return
	}
	if originUser.StaffSiteId > 0 && (body.Random && body.Length != 0 && body.Length < adtyStaffMinPasswordLength ||
		!body.Random && utf8.RuneCountInString(body.Password) < adtyStaffMinPasswordLength) {
		common.ApiErrorT(c, adtyStaffPasswordLengthMessage)
		return
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserUpdate, service.AdminUserContext{UserID: originUser.Id, Action: service.AdminUserPasswordResetAction})
	if authorization == nil {
		return
	}
	var newPassword, generatedPassword string
	if body.Random {
		newPassword, err = common.GenerateRandomAccountPassword(body.Length)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		generatedPassword = newPassword
	} else {
		newPassword = body.Password
	}
	hashedPassword, err := common.HashAccountPassword(newPassword)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var targetUsername, targetEmail string
	var targetSiteID int
	var auditEvent model.AuditLog
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.PreLockScopedEmployeeRowsTx(tx, id); err != nil {
			return err
		}
		var current model.User
		if err := model.AdtyLockForUpdate(tx).First(&current, id).Error; err != nil {
			return err
		}
		if !canManageTargetRole(myRole, current.Role) {
			return common.NewMessage("No permission to update users of same or higher permission level")
		}
		if isAccessTokenRequest(c) && current.Role >= common.RoleAdminUser {
			return errAdtyAdminActionDenied
		}
		isOwnerInTx, ownerErr := model.AdtyIsAnySiteOwnerTx(tx, current.Id)
		if ownerErr != nil {
			return ownerErr
		}
		if isOwnerInTx && myRole != common.RoleRootUser {
			return errAdtyAdminActionDenied
		}
		targetIsSiteOwner = targetIsSiteOwner || isOwnerInTx
		nextAuthVersion, err := model.IncrementUserAuthVersionWithTx(tx, current.Id)
		if err != nil {
			return err
		}
		if err := model.SyncStaffAndTeamDisabledAuthVersionTx(tx, current.Id, current.AuthVersion, nextAuthVersion); err != nil {
			return err
		}
		if _, err := model.DeleteUserAccessTokensWithTx(tx, current.Id); err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", current.Id).Updates(map[string]any{
			"password": hashedPassword,
		}).Error; err != nil {
			return err
		}
		if targetIsSiteOwner {
			if err := service.CreateAdtySiteOwnerPasswordResetNoticeTx(tx, current.Id, c.GetInt("id")); err != nil {
				return err
			}
		}
		targetUsername = current.Username
		targetEmail = current.Email
		targetSiteID = current.SiteId
		auditParams := map[string]any{
			"id":                  current.Id,
			"username":            current.Username,
			"target_role":         current.Role,
			"random":              body.Random,
			"verification_method": authorization.Method,
		}
		auditEvent = prepareManageAudit(c, current.Id, "admin.user.password_reset", auditParams)
		return model.AppendAuditIntentTx(tx, auditEvent)
	}); err != nil {
		if errors.Is(err, errAdtyAdminActionDenied) {
			denyAdtyAdminAction(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	deliverCommittedAudits(c, []model.AuditLog{auditEvent})
	var postCommitWarnings []string
	if err := model.PublishUserAuthCache(id); err != nil {
		common.SysError(common.LogText("failed to publish auth cache after admin password reset: user=%d err=%v", id, err))
		postCommitWarnings = append(postCommitWarnings, "auth_cache_publish_failed")
	}
	if _, err := model.RevokeAllUserSessions(id, "admin_user_password_reset"); err != nil {
		common.SysError(common.LogText("failed to revoke sessions after admin password reset: user=%d err=%v", id, err))
		postCommitWarnings = append(postCommitWarnings, "session_revoke_failed")
	}
	model.ClearAccountLoginFailures(id, targetUsername, targetEmail, targetSiteID)
	setAuthNoStore(c)
	response := gin.H{
		"success": true, "committed": true, "message": "",
		"data": gin.H{
			"user_id": id, "username": targetUsername, "generated_password": generatedPassword,
		},
	}
	if len(postCommitWarnings) > 0 {
		response["recovery_required"] = true
		response["post_commit_warnings"] = postCommitWarnings
	}
	c.JSON(http.StatusOK, response)
}

func AdminClearUserBinding(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	bindingType := strings.ToLower(strings.TrimSpace(c.Param("binding_type")))
	if bindingType == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	user, err := model.GetUserById(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	myRole := c.GetInt("role")
	if !canManageTargetRole(myRole, user.Role) {
		common.ApiErrorT(c, "No permission to access users of same or higher level")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	if _, ok := adtyGuardSiteOwnerSecurityChange(c, user.Id); !ok {
		return
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserBindingClear, service.AdminUserBindingContext{UserID: user.Id, BindingType: bindingType})
	if authorization == nil {
		return
	}

	auditEvent := prepareManageAudit(c, user.Id, "user.binding_clear", map[string]any{
		"bindingType":         bindingType,
		"username":            user.Username,
		"verification_method": authorization.Method,
	})
	operatorID := c.GetInt("id")
	if err := user.ClearBindingForActorWithAuditAndHook(bindingType, myRole, isAccessTokenRequest(c), &auditEvent, func(tx *gorm.DB, isSiteOwner bool) error {
		if !isSiteOwner {
			return nil
		}
		return service.CreateAdtySiteOwnerSecurityChangeNoticeTx(tx, user.Id, operatorID, "binding_cleared", bindingType)
	}); err != nil {
		if errors.Is(err, model.ErrAdminTargetSessionRequired) || errors.Is(err, model.ErrSiteOwnerRootRequired) {
			denyAdtyAdminAction(c)
			return
		}
		if errors.Is(err, model.ErrUserQuotaPermission) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to access users of same or higher level"))
			return
		}
		common.ApiError(c, err)
		return
	}
	deliverCommittedAudits(c, []model.AuditLog{auditEvent})
	if bindingType == "telegram" {
		if err := service.RevokeAllAdtyTelegramBindings(user.Id); err != nil {
			common.ApiError(c, err)
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "success",
	})
}

func writeUserDeleteBlockError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, model.ErrCannotDeleteRootUser):
		common.ApiErrorT(c, "Cannot delete super administrator account")
	case errors.Is(err, model.ErrSiteOwnerCannotDelete):
		common.ApiErrorT(c, "Close the site before deleting this account")
	case errors.Is(err, model.ErrUserDeleteUnfinishedPayment):
		common.ApiErrorT(c, model.ErrUserDeleteUnfinishedPayment.Error())
	case errors.Is(err, model.ErrUserDeleteInFlightBilling):
		common.ApiErrorT(c, model.ErrUserDeleteInFlightBilling.Error())
	case errors.Is(err, model.ErrUserDeleteOpenBillingHold):
		common.ApiErrorT(c, model.ErrUserDeleteOpenBillingHold.Error())
	case errors.Is(err, model.ErrUserDeleteUnfinishedRefund):
		common.ApiErrorT(c, model.ErrUserDeleteUnfinishedRefund.Error())
	case errors.Is(err, model.ErrUserDeleteUnfinishedWithdraw):
		common.ApiErrorT(c, model.ErrUserDeleteUnfinishedWithdraw.Error())
	case errors.Is(err, model.ErrUserDeletePendingBalanceReq):
		common.ApiErrorT(c, model.ErrUserDeletePendingBalanceReq.Error())
	case errors.Is(err, model.ErrUserDeleteActiveStaff):
		common.ApiErrorT(c, model.ErrUserDeleteActiveStaff.Error())
	case errors.Is(err, model.ErrUserDeleteUnfinishedTeamFinance):
		common.ApiErrorT(c, model.ErrUserDeleteUnfinishedTeamFinance.Error())
	case errors.Is(err, model.ErrUserDeleteUnfinishedVoucher):
		common.ApiErrorT(c, model.ErrUserDeleteUnfinishedVoucher.Error())
	case errors.Is(err, model.ErrUserDeletePendingGiftFulfillment):
		common.ApiErrorT(c, model.ErrUserDeletePendingGiftFulfillment.Error())
	case errors.Is(err, model.ErrUserDeleteUnsettledSiteEarning):
		common.ApiErrorT(c, model.ErrUserDeleteUnsettledSiteEarning.Error())
	case errors.Is(err, model.ErrUserDeleteArchivedSiteNotCleared):
		common.ApiErrorT(c, model.ErrUserDeleteArchivedSiteNotCleared.Error())
	case errors.Is(err, model.ErrUserDeleteAssetsRequireWaiver):
		common.ApiErrorT(c, model.ErrUserDeleteAssetsRequireWaiver.Error())
	case errors.Is(err, model.ErrUserDeleteAssetsRequireRoot):
		common.ApiErrorT(c, model.ErrUserDeleteAssetsRequireRoot.Error())
	case errors.Is(err, model.ErrAdtyFundWriteRestricted):
		common.ApiErrorT(c, model.ErrAdtyFundWriteRestricted.Error())
	default:
		return false
	}
	return true
}

func DeleteUser(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	originUser, err := model.GetUserByIdIncludingDeleted(id, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	myRole := c.GetInt("role")
	if myRole <= originUser.Role {
		common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		return
	}
	if isAccessTokenRequest(c) {
		denyAdtyAdminAction(c)
		return
	}
	authorization := requireAdminUserProof(c, service.VerificationScopeAdminUserDelete, service.AdminUserContext{UserID: originUser.Id})
	if authorization == nil {
		return
	}
	revokedAccessTokens, err := model.HardDeleteUserByIdForActorWithID(id, c.GetInt("id"), myRole, isAccessTokenRequest(c))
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
	recordManageAuditFor(c, originUser.Id, "user.delete", map[string]any{
		"username":              originUser.Username,
		"id":                    originUser.Id,
		"verification_method":   authorization.Method,
		"revoked_access_tokens": revokedAccessTokens,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}
