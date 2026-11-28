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
	if currentSnapshot() == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}
	policies, err := permissionPatchPolicies(permissions)
	if err != nil {
		return err
	}
	subject := UserSubject(userID)
	for _, policy := range policies {
		if err := tx.Where("subject = ? AND resource = ? AND action = ?", subject, policy.Resource, policy.Action).
			Delete(&model.AuthzPolicy{}).Error; err != nil {
			return err
		}
		rule := newPolicy(subject, policy.Resource, policy.Action, policy.Effect)
		if err := tx.Create(&rule).Error; err != nil {
			return err
		}
	}
	return nil
}

func ClearUserPermissionsInTx(tx *gorm.DB, userID int) error {
	if len(registry) == 0 {
		return nil
	}
	resources := make([]string, 0, len(registry))
	for _, resource := range registry {
		resources = append(resources, resource.Resource)
	}
	return tx.Where("subject = ? AND resource IN ?", UserSubject(userID), resources).
		Delete(&model.AuthzPolicy{}).Error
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
