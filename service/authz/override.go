package authz

import (
	"fmt"
	"sort"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type overridePolicy struct {
	Resource string
	Action   string
	Effect   string
}

func SetUserPermissionsInTx(tx *gorm.DB, userID int, permissions PermissionsMap) error {
	if currentEnforcer() == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}
	policies, err := permissionPatchPolicies(permissions)
	if err != nil {
		return err
	}
	for _, policy := range policies {
		// Replace only this explicitly supplied global cell. Legacy own/unknown
		// restrictions remain stored and continue to load as deny.
		if err := tx.Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ?", "p", UserSubject(userID), policy.Resource, policy.Action).
			Where("(v4 = ? OR v4 = ? OR v4 IS NULL) AND (v5 = ? OR v5 IS NULL)", "", "all", "").
			Delete(&model.CasbinRule{}).Error; err != nil {
			return err
		}
		rule := newRule("p", []string{UserSubject(userID), policy.Resource, policy.Action, policy.Effect})
		if err := tx.Create(&rule).Error; err != nil {
			return err
		}
	}
	return nil
}

func ClearUserPermissionsInTx(tx *gorm.DB, userID int) error {
	for _, resource := range registry {
		if err := tx.Where("ptype = ? AND v0 = ? AND v1 = ?", "p", UserSubject(userID), resource.Resource).Delete(&model.CasbinRule{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func ClearUserAuthorizationInTx(tx *gorm.DB, userID int) error {
	return ClearUserPermissionsInTx(tx, userID)
}

// permissionPatchPolicies validates the entire patch before any write. Explicit
// false values are durable denies, even when the current role baseline is false.
func permissionPatchPolicies(permissions PermissionsMap) ([]overridePolicy, error) {
	var overrides []overridePolicy
	for resource, actions := range permissions {
		if !isKnownResource(resource) {
			return nil, fmt.Errorf("unknown authorization resource %q", resource)
		}
		for action, desired := range actions {
			if !isKnownPermission(Permission{Resource: resource, Action: action}) {
				return nil, fmt.Errorf("unknown authorization action %q for resource %q", action, resource)
			}
			effect := EffectDeny
			if desired {
				effect = EffectAllow
			}
			overrides = append(overrides, overridePolicy{Resource: resource, Action: action, Effect: effect})
		}
	}
	sort.Slice(overrides, func(i, j int) bool {
		if overrides[i].Resource != overrides[j].Resource {
			return overrides[i].Resource < overrides[j].Resource
		}
		return overrides[i].Action < overrides[j].Action
	})
	return overrides, nil
}
