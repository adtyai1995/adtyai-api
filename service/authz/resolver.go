package authz

import (
	"fmt"
	"slices"

	"gorm.io/gorm"
)

// Can reports whether the subject may perform the permission. A superuser role
// short-circuits to allow. Otherwise a per-user override wins, then the union of
// the subject's role baselines applies.
func Can(userID int, systemRole int, permission Permission) bool {
	return canWithSnapshot(currentSnapshot(), userID, systemRole, permission)
}

func canWithSnapshot(snap *policySnapshot, userID int, systemRole int, permission Permission) bool {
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
	if snap == nil {
		return false
	}
	if effect, ok := snap.effectFor(UserSubject(userID), permission); ok {
		return effect == EffectAllow
	}
	for _, role := range roles {
		if effect, ok := snap.effectFor(RoleSubject(role), permission); ok && effect == EffectAllow {
			return true
		}
	}
	return false
}

func (snap *policySnapshot) effectFor(subject string, permission Permission) (string, bool) {
	if snap == nil {
		return "", false
	}
	effect, ok := snap.rules[policyKey{
		Subject:  subject,
		Resource: permission.Resource,
		Action:   permission.Action,
	}]
	return effect, ok
}

// PermissionCheckerInTx resolves grants from the transaction's persisted policy.
func PermissionCheckerInTx(tx *gorm.DB) (func(int, int, Permission) bool, error) {
	snap, err := loadPolicySnapshot(tx)
	if err != nil {
		return nil, err
	}
	return func(userID, role int, permission Permission) bool {
		return canWithSnapshot(snap, userID, role, permission)
	}, nil
}

// PermissionCheckerForResourceInTx resolves grants for a single resource from the transaction's persisted policy.
func PermissionCheckerForResourceInTx(tx *gorm.DB, resource string) (func(int, int, Permission) bool, error) {
	if tx == nil {
		return nil, fmt.Errorf("authz transaction is nil")
	}
	return PermissionCheckerInTx(tx.Where("resource = ?", resource))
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
		check, err = PermissionCheckerInTx(tx.Where("subject IN ?", subjects))
		if err != nil {
			return nil, err
		}
	} else {
		check = func(uid, role int, permission Permission) bool {
			return canWithSnapshot(nil, uid, role, permission)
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
	snap := currentSnapshot()
	result := make(PermissionsMap, len(registry))
	for _, resource := range registry {
		actions := make(map[string]bool, len(resource.Actions))
		for _, action := range resource.Actions {
			actions[action.Action] = canWithSnapshot(snap, userID, systemRole, Permission{
				Resource: resource.Resource,
				Action:   action.Action,
			})
		}
		result[resource.Resource] = actions
	}
	return result
}
