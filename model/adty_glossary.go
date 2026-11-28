package model

// AdtyGlossaryTerm is one protected translation pair. Placeholders and amounts stay unchanged.
type AdtyGlossaryTerm struct {
	Id        int64  `json:"id"`
	Source    string `json:"source" gorm:"uniqueIndex:idx_adty_glossary,priority:1;type:varchar(128)"`
	Locale    string `json:"locale" gorm:"uniqueIndex:idx_adty_glossary,priority:2;type:varchar(16)"`
	Target    string `json:"target" gorm:"type:varchar(128)"`
	CreatedAt int64  `json:"created_at" gorm:"autoCreateTime"`
}

func (AdtyGlossaryTerm) TableName() string { return "adty_glossary_terms" }
