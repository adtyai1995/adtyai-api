package model

// AdtyModelAlias maps a public name to an upstream model and context window.
type AdtyModelAlias struct {
	Alias   string `json:"alias" gorm:"primaryKey;type:varchar(80)"`
	Target  string `json:"target" gorm:"type:varchar(80)"`
	Context int    `json:"context"`
	Enabled bool   `json:"enabled"`
}

func (AdtyModelAlias) TableName() string { return "adty_model_aliases" }
