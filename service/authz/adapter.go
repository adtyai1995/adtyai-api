package authz

import (
	"fmt"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func loadPolicySnapshot(db *gorm.DB) (*policySnapshot, error) {
	if db == nil {
		return nil, fmt.Errorf("authz database is nil")
	}
	var rules []model.AuthzPolicy
	if err := db.Order("id asc").Find(&rules).Error; err != nil {
		return nil, err
	}
	entries := make(map[policyKey]string, len(rules))
	for _, rule := range rules {
		if rule.Subject == "" || rule.Resource == "" || rule.Action == "" {
			return nil, fmt.Errorf("authorization policy %d is missing a subject, resource or action", rule.Id)
		}
		effect := rule.Effect
		if effect == "" {
			effect = EffectAllow
		}
		if effect != EffectAllow && effect != EffectDeny {
			return nil, fmt.Errorf("authorization policy %d has an invalid effect", rule.Id)
		}
		key := policyKey{
			Subject:  rule.Subject,
			Resource: rule.Resource,
			Action:   rule.Action,
		}
		// Deny always wins over allow for the same (subject, resource, action).
		if existing, ok := entries[key]; !ok || existing != EffectDeny {
			entries[key] = effect
		}
	}
	return &policySnapshot{rules: entries}, nil
}

func newPolicy(subject, resource, action, effect string) model.AuthzPolicy {
	return model.AuthzPolicy{
		Subject:  subject,
		Resource: resource,
		Action:   action,
		Effect:   effect,
	}
}
