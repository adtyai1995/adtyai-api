package authz

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func resetBuiltInRolePolicies(db *gorm.DB) error {
	subjects := make([]string, 0, len(builtInRoles))
	for _, spec := range builtInRoles {
		subjects = append(subjects, RoleSubject(spec.Key))
	}
	return db.Where("subject IN ?", subjects).Delete(&model.AuthzPolicy{}).Error
}

func resetAndSeedBuiltInRolePolicies(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := resetBuiltInRolePolicies(tx); err != nil {
			return err
		}
		rules := make([]model.AuthzPolicy, 0, 64)
		for _, spec := range builtInRoles {
			if spec.Superuser {
				continue
			}
			subject := RoleSubject(spec.Key)
			for _, permission := range PermissionsForRole(spec.Key) {
				rules = append(rules, newPolicy(subject, permission.Resource, permission.Action, EffectAllow))
			}
		}
		if len(rules) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rules).Error
	})
}
