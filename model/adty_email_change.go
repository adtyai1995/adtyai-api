package model

// AdtyEmailChange is a pending login-email change. It is not applied until confirmed.
type AdtyEmailChange struct {
	UserId   int    `json:"user_id" gorm:"primaryKey"`
	NewEmail string `json:"new_email" gorm:"type:varchar(128)"`
	Status   string `json:"status" gorm:"type:varchar(16)"`
}

func (AdtyEmailChange) TableName() string { return "adty_email_changes" }

// AdtyAccountClosure is a closure request waiting for email confirmation.
type AdtyAccountClosure struct {
	UserId int    `json:"user_id" gorm:"primaryKey"`
	Status string `json:"status" gorm:"type:varchar(24)"`
}

func (AdtyAccountClosure) TableName() string { return "adty_account_closures" }
