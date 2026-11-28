package authz

import (
	"fmt"
	"slices"

	"github.com/casbin/casbin/v2"
	casbinmodel "github.com/casbin/casbin/v2/model"
	"gorm.io/gorm"
)

// Can reports whether the subject may perform the permission. A superuser role
// short-circuits to allow. Otherwise a per-user override wins, then the union of
// the subject's role baselines applies.
func Can(userID int, systemRole int, permission Permission) bool {
	return canWithEnforcer(currentEnforcer(), userID, systemRole, permission)
}

func canWithEnforcer(e *casbin.SyncedEnforcer, userID int, systemRole int, permission Permission) bool {
	roles := resolveSubjectRoles(userID, systemRole)
	if len(roles) == 0 {
		return false
	}
	if slices.ContainsFunc(roles, isSuperuserRole) {
		return true
	}
	if !isKnownPermission(permission) {
		return false
	}

	if e == nil {
		return false
	}
	if effect, ok := explicitSubjectEffect(e, UserSubject(userID), permission); ok {
		return effect == EffectAllow
	}
	for _, role := range roles {
		if roleBaselineAllows(e, role, permission) {
			return true
		}
	}
	return false
}

// PermissionCheckerInTx resolves grants from the transaction's persisted policy.
// Callers may restrict the query to one resource when evaluating many candidates.
func PermissionCheckerInTx(tx *gorm.DB) (func(int, int, Permission) bool, error) {
	m, err := casbinmodel.NewModelFromString(modelText)
	if err != nil {
		return nil, err
	}
	e, err := casbin.NewSyncedEnforcer(m, newGormAdapter(tx))
	if err != nil {
		return nil, err
	}
	return func(userID, role int, permission Permission) bool {
		return canWithEnforcer(e, userID, role, permission)
	}, nil
}

// CapabilitiesInTx reads the transaction's persisted policy, including its own
// writes, without reloading or publishing the process-wide authorization state.
func CapabilitiesInTx(tx *gorm.DB, userID, systemRole int) (PermissionsMap, error) {
	if tx == nil {
		return nil, fmt.Errorf("authz transaction is nil")
	}
	roles := resolveSubjectRoles(userID, systemRole)
	var check func(int, int, Permission) bool
	if len(roles) > 0 && !slices.ContainsFunc(roles, isSuperuserRole) {
		subjects := make([]string, 0, 1+len(roles))
		subjects = append(subjects, UserSubject(userID))
		for _, role := range roles {
			subjects = append(subjects, RoleSubject(role))
		}
		var err error
		check, err = PermissionCheckerInTx(tx.Where("ptype = ? AND v0 IN ?", "p", subjects))
		if err != nil {
			return nil, err
		}
	} else {
		check = func(uid, role int, permission Permission) bool {
			return canWithEnforcer(nil, uid, role, permission)
		}
	}
	result := make(PermissionsMap, len(registry))
	for _, resource := range registry {
		actions := make(map[string]bool, len(resource.Actions))
		for _, action := range resource.Actions {
			actions[action.Action] = check(userID, systemRole, Permission{Resource: resource.Resource, Action: action.Action})
		}
		result[resource.Resource] = actions
	}
	return result, nil
}

// Capabilities returns the full resource/action matrix the subject is allowed.
func Capabilities(userID int, systemRole int) PermissionsMap {
	result := make(PermissionsMap, len(registry))
	for _, resource := range registry {
		actions := make(map[string]bool, len(resource.Actions))
		for _, action := range resource.Actions {
			actions[action.Action] = Can(userID, systemRole, Permission{
				Resource: resource.Resource,
				Action:   action.Action,
			})
		}
		result[resource.Resource] = actions
	}
	return result
}

func roleBaselineAllows(e *casbin.SyncedEnforcer, roleKey string, permission Permission) bool {
	effect, ok := explicitSubjectEffect(e, RoleSubject(roleKey), permission)
	return ok && effect == EffectAllow
}

func explicitSubjectEffect(e *casbin.SyncedEnforcer, subject string, permission Permission) (string, bool) {
	policies, err := e.GetFilteredPolicy(0, subject, permission.Resource, permission.Action)
	if err != nil {
		return "", false
	}
	hasAllow := false
	for _, policy := range policies {
		switch policyEffect(policy) {
		case EffectDeny:
			return EffectDeny, true
		case EffectAllow:
			hasAllow = true
		}
	}
	if hasAllow {
		return EffectAllow, true
	}
	return "", false
}

func policyEffect(policy []string) string {
	if len(policy) < 4 || policy[3] == "" {
		return EffectAllow
	}
	return policy[3]
}
