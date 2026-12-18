package controller

import (
	"errors"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AdtyPermissionDeniedCode 标出是二开的后台权限拒绝了请求，和上游的安全验证等 403 区分开。
const AdtyPermissionDeniedCode = "ADTY_PERMISSION_DENIED"

var errAdtyAdminActionDenied = errors.New("admin action permission denied")

func isAccessTokenRequest(c *gin.Context) bool {
	return c != nil && c.GetBool("use_access_token")
}

// adtyAuthorizeAdminActions checks every action of a compound operation. Token
// scopes constrain the live user grant; neither can substitute for the other.
func adtyAuthorizeAdminActions(c *gin.Context, permissions ...authz.Permission) error {
	if !service.AdtyAdminPermissionsEnabled() {
		return nil
	}
	for _, permission := range permissions {
		if !service.AdtyAdminRoleCan(c.GetInt("id"), c.GetInt("role"), permission) {
			return errAdtyAdminActionDenied
		}
	}
	if !isAccessTokenRequest(c) {
		return nil
	}
	scopes, _ := c.Get("access_token_scopes")
	granted, _ := scopes.([]string)
	for _, permission := range permissions {
		if !service.AccessTokenScopeAllowsRoute(granted, c.GetInt("access_token_scope_version"), c.GetInt("role"), c.Request.Method, c.FullPath(), service.AccessTokenScopeOf(permission)) {
			return errAdtyAdminActionDenied
		}
	}
	return nil
}

// adtyAuthorizeAnyAdminAction requires the caller (and its scoped PAT, if any)
// to hold at least one of the given permissions.
func adtyAuthorizeAnyAdminAction(c *gin.Context, permissions ...authz.Permission) error {
	if !service.AdtyAdminPermissionsEnabled() {
		return nil
	}
	if len(permissions) == 0 {
		return errAdtyAdminActionDenied
	}
	for _, permission := range permissions {
		if err := adtyAuthorizeAdminActions(c, permission); err == nil {
			return nil
		}
	}
	return errAdtyAdminActionDenied
}

func denyAdtyAdminAction(c *gin.Context) {
	common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Unauthorized, insufficient privileges"), gin.H{"code": AdtyPermissionDeniedCode})
}

// adtyGuardSiteOwnerSecurityChange 保证只有 Root 能修改站长（含已归档站长）的高危安全凭据
// （密码、2FA 禁用、邮箱/Telegram 解绑）：防止普通管理员绕过站长财务安全边界（R18-01）。
// ok=false 表示已写好响应（拒绝，或查询失败时按拒绝处理），调用方直接返回；
// ok=true 时 isOwner 说明目标是否站长，Root 改完要据此在同事务内通知站长。
func adtyGuardSiteOwnerSecurityChange(c *gin.Context, targetUserID int) (isOwner bool, ok bool) {
	isOwner, err := service.AdtyIsAnySiteOwnerStrict(targetUserID)
	if err != nil {
		common.ApiError(c, err)
		return false, false
	}
	if isOwner && c.GetInt("role") != common.RoleRootUser {
		denyAdtyAdminAction(c)
		return true, false
	}
	return isOwner, true
}

func adtyGuardSiteOwnerPasswordChange(c *gin.Context, targetUserID int) (isOwner bool, ok bool) {
	return adtyGuardSiteOwnerSecurityChange(c, targetUserID)
}

// adtyAccessTokenMayManage applies token scopes that the single manage route
// cannot express. A browser session has no access-token context and is unchanged.
func adtyAccessTokenMayManage(c *gin.Context, action string) bool {
	if !isAccessTokenRequest(c) {
		return true
	}
	scopes, _ := c.Get("access_token_scopes")
	granted, _ := scopes.([]string)
	switch action {
	case "add_quota", "promote", "demote":
		return false
	case "delete":
		return slices.Contains(granted, service.AccessTokenScopeOf(authz.AdtyUserDelete))
	default:
		return slices.Contains(granted, service.AccessTokenScopeOf(authz.AdtyUserWrite))
	}
}

// adtyFieldScopeAllows 说明当前访问令牌是否带了这个权限对应的 scope。
// 浏览器会话没有访问令牌上下文，字段跟随实时授权。
func adtyFieldScopeAllows(c *gin.Context, permission authz.Permission) bool {
	if !isAccessTokenRequest(c) {
		return true
	}
	scopes, _ := c.Get("access_token_scopes")
	granted, _ := scopes.([]string)
	return service.AccessTokenScopeAllowsRoute(granted, c.GetInt("access_token_scope_version"), c.GetInt("role"),
		c.Request.Method, c.FullPath(), service.AccessTokenScopeOf(permission))
}

// canActWithPermission checks live RBAC permission intersected with PAT scope
// (rejecting legacy PATs) in both ADTY and standard modes.
func canActWithPermission(c *gin.Context, permission authz.Permission) bool {
	if !authz.Can(c.GetInt("id"), c.GetInt("role"), permission) {
		return false
	}
	return adtyFieldScopeAllows(c, permission)
}

// adtyAdminFieldVisible 是字段级的只读判定：实时授权 ∩ 当前访问令牌 scope。
// 用在路由权限覆盖不到、要按字段决定返回原文还是掩码的地方。
func adtyAdminFieldVisible(c *gin.Context, permission authz.Permission) bool {
	if !service.AdtyAdminCan(c.GetInt("id"), permission) {
		return false
	}
	return adtyFieldScopeAllows(c, permission)
}

// adtyCheckManageAction 按 ManageUser 的动作细分权限：启用、禁用要用户·编辑，删除要用户·删除；
// 调余额、提升、降级均为超级管理员（Root-only）专属，普通管理员即使曾持有旧 adty_user:quota 也一律拒绝。
// 被拒时已写好 403。
func adtyCheckManageAction(c *gin.Context, req ManageRequest) bool {
	if !adtyAccessTokenMayManage(c, req.Action) {
		denyAdtyAdminAction(c)
		return false
	}
	userID, role := c.GetInt("id"), c.GetInt("role")
	var permission authz.Permission
	switch req.Action {
	case "enable", "disable":
		permission = authz.AdtyUserWrite
	case "delete":
		permission = authz.AdtyUserDelete
	case "add_quota":
		if role == common.RoleRootUser {
			return true
		}
		denyAdtyAdminAction(c)
		return false
	default:
		return true
	}
	if service.AdtyAdminRoleCan(userID, role, permission) {
		return true
	}
	denyAdtyAdminAction(c)
	return false
}

// adtyCheckUserUpdate 在 UpdateUser 里检查分组：EditWithTx 会无条件写分组，
// 所以请求里的分组和原值不同（没带或为空也算）时，要用户·改分组，并且目标分组在分组表里。
// 被拒时已写好响应。
func adtyCheckUserUpdate(c *gin.Context, origin *model.User, updated *model.User) bool {
	if updated.Group == origin.Group {
		return true
	}
	if err := adtyAuthorizeAdminActions(c, authz.AdtyUserGroup); err != nil {
		denyAdtyAdminAction(c)
		return false
	}
	if !service.AdtyAdminPermissionsEnabled() {
		return true
	}
	active, err := model.ActiveAdtyGroupIDs()
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	if _, ok := active[updated.Group]; !ok {
		common.ApiErrorT(c, "Group not found")
		return false
	}
	return true
}

// appendAdtyPermissionAuditTx freezes the actual transaction's policy diff;
// post-commit reload/cache failures cannot erase a committed permission change.
func appendAdtyPermissionAuditTx(c *gin.Context, tx *gorm.DB, userID, role int, before authz.PermissionsMap, patch map[string]map[string]bool) (model.AuditLog, error) {
	after, err := authz.CapabilitiesInTx(tx, userID, role)
	if err != nil {
		return model.AuditLog{}, err
	}
	var added, removed []string
	for resource, actions := range after {
		for action, allowed := range actions {
			was := before[resource][action]
			key := resource + ":" + action
			if allowed && !was {
				added = append(added, key)
			}
			if !allowed && was {
				removed = append(removed, key)
			}
		}
	}
	slices.Sort(added)
	slices.Sort(removed)
	event := prepareManageAuditChange(c, userID, "adty.admin_permissions.update", map[string]any{
		"id":      userID,
		"added":   added,
		"removed": removed,
		"patch":   patch,
	}, before, after, "", "")
	return event, model.AppendAuditIntentTx(tx, event)
}
