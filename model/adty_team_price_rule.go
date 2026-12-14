package model

import "github.com/shopspring/decimal"

// AdtyTeamPriceRule stores a team-specific payment ratio for one billing
// group. The empty group is not used here: AdtyTeam.Discount remains the
// explicit team-wide default and rows in this table are only overrides.
type AdtyTeamPriceRule struct {
	Id        int64           `json:"id"`
	TeamId    int64           `json:"team_id" gorm:"uniqueIndex:idx_adty_team_price_rule,priority:1;index"`
	Group     string          `json:"group" gorm:"uniqueIndex:idx_adty_team_price_rule,priority:2;type:varchar(64);not null"`
	PayRatio  decimal.Decimal `json:"pay_ratio" gorm:"type:decimal(10,4);not null"`
	Version   int64           `json:"version" gorm:"not null;default:0"`
	UpdatedAt int64           `json:"updated_at" gorm:"not null;default:0"`
}

func (AdtyTeamPriceRule) TableName() string { return "adty_team_price_rules" }
