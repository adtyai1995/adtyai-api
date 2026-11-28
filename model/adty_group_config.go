package model

import (
	"github.com/shopspring/decimal"
)

// AdtyGroupConfig is one token group, its ratio, and the models it may call.
type AdtyGroupConfig struct {
	Name   string          `json:"name" gorm:"primaryKey;type:varchar(64)"`
	SiteId int             `json:"site_id" gorm:"primaryKey"`
	Ratio  decimal.Decimal `json:"ratio" gorm:"type:decimal(10,4);not null"`
	Models string          `json:"models" gorm:"type:text"`
}

func (AdtyGroupConfig) TableName() string { return "adty_group_configs" }
