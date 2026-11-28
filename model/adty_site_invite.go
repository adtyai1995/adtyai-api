package model

import (
	"github.com/shopspring/decimal"
)

// AdtySiteReferralRate is the one-level invite rate for a site. It is a decimal fraction.
type AdtySiteReferralRate struct {
	SiteId        int             `json:"site_id" gorm:"primaryKey"`
	Rate          decimal.Decimal `json:"rate" gorm:"type:decimal(10,6);not null"`
	Enabled       bool            `json:"enabled"`
	LegacyEnabled *bool           `json:"-"`
}

func (AdtySiteReferralRate) TableName() string { return "adty_site_referral_rates" }

// AdtySiteInvite is one direct site invitation. Invitees cannot be bound twice.
type AdtySiteInvite struct {
	Id        int64           `json:"id"`
	SiteId    int             `json:"site_id" gorm:"index"`
	InviterId int             `json:"inviter_id" gorm:"index"`
	InviteeId int             `json:"invitee_id" gorm:"uniqueIndex"`
	Rate      decimal.Decimal `json:"rate" gorm:"type:decimal(10,6);not null"`
	IpHash    string          `json:"-" gorm:"type:varchar(64);index"`
	RiskFlag  string          `json:"risk_flag,omitempty" gorm:"type:varchar(32);index"`
	CreatedAt int64           `json:"created_at" gorm:"autoCreateTime"`
}

func (AdtySiteInvite) TableName() string { return "adty_site_invites" }
