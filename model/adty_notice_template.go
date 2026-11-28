package model

// AdtyNoticeTemplate is a fixed bilingual system notice.
type AdtyNoticeTemplate struct {
	Key string `json:"key" gorm:"column:notice_key;primaryKey;type:varchar(64)"`
	Zh  string `json:"zh" gorm:"type:varchar(255)"`
	En  string `json:"en" gorm:"type:varchar(255)"`
}

func (AdtyNoticeTemplate) TableName() string { return "adty_notice_templates" }
