package model

// AuthzPolicy stores a flat authorization grant or deny for one (subject, resource, action) cell.
type AuthzPolicy struct {
	Id       uint   `gorm:"primaryKey;autoIncrement"`
	Subject  string `gorm:"size:100;uniqueIndex:idx_authz_policy_unique,priority:1;index"`
	Resource string `gorm:"size:100;uniqueIndex:idx_authz_policy_unique,priority:2;index"`
	Action   string `gorm:"size:100;uniqueIndex:idx_authz_policy_unique,priority:3"`
	Effect   string `gorm:"size:32;not null;default:'allow'"`
}

func (AuthzPolicy) TableName() string {
	return "authz_policies"
}
