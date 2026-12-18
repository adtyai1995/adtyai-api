package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

var adtyScopePermissionIndex atomic.Pointer[map[string]authz.Permission]

func rebuildAdtyScopePermissionIndex() *map[string]authz.Permission {
	all := authz.AllPermissions()
	index := make(map[string]authz.Permission, len(all))
	for _, permission := range all {
		index[service.AccessTokenScopeOf(permission)] = permission
	}
	adtyScopePermissionIndex.Store(&index)
	return &index
}

// EnableAdtyAdminPermissions 登记二开的权限项、清空内置管理员的默认权限，并打开后台路由检查。
// 只有 main 在 authz.Init 之前调用（任务 2.6）。返回的函数恢复原状，给测试用。
func EnableAdtyAdminPermissions() (restore func()) {
	restoreBaseline := authz.AdtyClearAdminBaseline()
	authz.AdtyRegisterResources()
	rebuildAdtyScopePermissionIndex()
	service.SetAdtyAdminPermissionsEnabled(true)
	return func() {
		service.SetAdtyAdminPermissionsEnabled(false)
		restoreBaseline()
		rebuildAdtyScopePermissionIndex()
	}
}

// AdtyAdminCan 判断管理员有没有这个权限，用在只按角色放行、路由检查覆盖不到的地方。
// 检查没打开时（上游测试）总是 true；超级管理员总是 true。
func AdtyAdminCan(userID int, permission authz.Permission) bool {
	return service.AdtyAdminCan(userID, permission)
}

// adtyScopePermissions 把上游的访问令牌分类对应到二开的权限，有其中一项就放行。
var adtyScopePermissions = map[string][]authz.Permission{
	"user:read":    {authz.AdtyUserRead},
	"user:write":   {authz.AdtyUserWrite},
	"billing:read": {authz.AdtyFinanceRead},
	// 后台「手动完成」只对上游支付商的订单有效，我们的订单走充值对账（任务 3.2）。
	"billing:write": {authz.AdtyFinanceManualCredit},
	"log:read":      {authz.AdtyLogRead},
	"model:read":    {authz.AdtyModelRead},
	"model:write":   {authz.AdtyModelWrite},
	// 只是分组下拉的数据，几个后台页面都要用。
	"group:read": {authz.AdtyUserRead, authz.AdtyLogRead, authz.AdtyModelRead, authz.ChannelRead},
	// 预填分组的增删改界面在模型页。
	"group:write": {authz.AdtyModelWrite},
}

// adtyAdminRouteAllowed 在 authHelper 里、身份写进上下文之后调用，只处理管理员级别的接口。
// 被拒时已经写好 403 响应。
func adtyAdminRouteAllowed(c *gin.Context, minRole int) bool {
	if !service.AdtyAdminPermissionsEnabled() || minRole != common.RoleAdminUser {
		return true
	}
	role := c.GetInt("role")
	if role >= common.RoleRootUser {
		if !c.GetBool("use_access_token") {
			return true
		}
	}
	userID := c.GetInt("id")
	key := c.Request.Method + " " + c.FullPath()
	if adtyAdminRouteCan(c, userID, role, key) {
		return true
	}
	common.SysLog(common.LogText("admin route denied by permissions: user %d %s", userID, key))
	abortWithWebMessage(c, http.StatusForbidden, "ADTY_PERMISSION_DENIED", common.NewMessage("Unauthorized, insufficient privileges"))
	return false
}

func adtyAdminRouteCan(c *gin.Context, userID, role int, key string) bool {
	can := func(permissions ...authz.Permission) bool {
		for _, permission := range permissions {
			if !authz.Can(userID, role, permission) {
				continue
			}
			if !c.GetBool("use_access_token") {
				return true
			}
			scopes, _ := c.Get("access_token_scopes")
			granted, _ := scopes.([]string)
			if service.AccessTokenScopeAllowsRoute(granted, c.GetInt("access_token_scope_version"), role, c.Request.Method, c.FullPath(), service.AccessTokenScopeOf(permission)) {
				return true
			}
		}
		return false
	}
	switch key {
	case "GET /api/group/":
		return can(authz.AdtyUserRead, authz.AdtyLogRead, authz.AdtyModelRead, authz.ChannelRead)
	case "GET /api/adty/admin/sites/flagged-customers", "GET /api/adty/admin/sites/reports":
		return can(authz.AdtySiteRead, authz.AdtySiteReview)
	case "GET /api/adty/admin/epay/channels":
		return can(authz.AdtyPaymentRead, authz.AdtyPaymentOperate)
	case "POST /api/models/sync_upstream":
		return can(authz.AdtyModelCreate, authz.AdtyModelWrite)
	case "POST /api/vendors/operations":
		return can(authz.AdtyModelWrite, authz.AdtyModelDelete)
	case "POST /api/user/":
		if c.GetBool("use_access_token") {
			return false
		}
		return can(authz.AdtyUserCreate)
	case "PUT /api/user/", "DELETE /api/user/:id/bindings/:binding_type", "DELETE /api/user/:id/2fa":
		if c.GetBool("use_access_token") {
			return false
		}
		return can(authz.AdtyUserWrite)
	case "POST /api/user/manage":
		if c.GetBool("use_access_token") {
			return false
		}
		// 动作由 controller 里的 AdtyCheckManageAction 细分。
		return can(authz.AdtyUserWrite, authz.AdtyUserDelete)
	case "DELETE /api/user/:id":
		if c.GetBool("use_access_token") {
			return false
		}
		return can(authz.AdtyUserDelete)
	case "DELETE /api/models/:id":
		if adtyRemoveFromChannels(c.Query("remove_from_channels")) {
			return can(authz.AdtyModelDelete) && can(authz.ChannelWrite)
		}
		return can(authz.AdtyModelDelete)
	case "POST /api/models/delete":
		if adtyBatchRemovesFromChannels(c) {
			return can(authz.AdtyModelDelete) && can(authz.ChannelWrite)
		}
		return can(authz.AdtyModelDelete)
	}
	rule, ok := AccessTokenRouteRule(key)
	if !ok {
		return false
	}
	if rule.Kind() == "session" {
		if c.GetBool("use_access_token") {
			return false
		}
		if permission, granted := SessionPermissionRouteGrant(key); granted {
			return can(permission)
		}
		return false
	}
	if rule.Kind() != "scope" {
		return false
	}
	// Static routes can also name authz actions without a later guard.
	index := adtyScopePermissionIndex.Load()
	if index == nil {
		index = rebuildAdtyScopePermissionIndex()
	}
	for _, scope := range rule.Scopes() {
		if permission, ok := (*index)[scope]; ok {
			if can(permission) {
				return true
			}
			continue
		}
		if permissions, ok := adtyScopePermissions[scope]; ok && can(permissions...) {
			return true
		}
	}
	return false
}

func adtyRemoveFromChannels(raw string) bool {
	remove, err := strconv.ParseBool(raw)
	return err == nil && remove
}

// adtyBatchRemovesFromChannels 读批量删除请求体里的 remove_from_channels，请求体留给后面的处理函数。
// 读不了时按会改渠道处理，权限要求更高。
func adtyBatchRemovesFromChannels(c *gin.Context) bool {
	contentType := c.GetHeader("Content-Type")
	// 非 JSON 时 UnmarshalBodyReusable 会跳过正文，字段保持 false，后面的处理函数仍可能按 JSON 删渠道。
	if !strings.HasPrefix(contentType, "application/json") {
		return true
	}
	var request struct {
		RemoveFromChannels bool `json:"remove_from_channels"`
	}
	if err := common.UnmarshalBodyReusable(c, &request); err != nil {
		return true
	}
	return request.RemoveFromChannels
}
