package model

import "github.com/shopspring/decimal"

const AdtySiteEarningKindLine = "line"

// AdtySiteEarningLine is one site-owner earning fact (stored in adty_site_earning_daily with kind='line').
// It keeps the model and billing group and never stores an upstream channel name.
type AdtySiteEarningLine struct {
	Id              int64           `json:"id"`
	SiteId          int             `json:"site_id"`
	SiteOwnerUserId int             `json:"-"`
	UserId          int             `json:"user_id"`
	ModelName       string          `json:"model_name"`
	Group           string          `json:"group"`
	RequestId       string          `json:"request_id"`
	Quota           int64           `json:"quota"`
	Markup          decimal.Decimal `json:"markup"`
	CostFactor      decimal.Decimal `json:"cost_factor"`
	Revenue         decimal.Decimal `json:"revenue_usd"`
	Platform        decimal.Decimal `json:"platform_usd"`
	Earning         decimal.Decimal `json:"earning_usd"`
	CreatedAt       int64           `json:"created_at"`
}

type AdtySiteEarningLineMeta struct {
	ModelName  string          `json:"model_name"`
	Group      string          `json:"group"`
	RequestId  string          `json:"request_id"`
	Markup     decimal.Decimal `json:"markup"`
	CostFactor decimal.Decimal `json:"cost_factor"`
}

func (d AdtySiteEarningDaily) ToAdtySiteEarningLine() AdtySiteEarningLine {
	line := AdtySiteEarningLine{
		Id:              d.Id,
		SiteId:          d.SiteId,
		SiteOwnerUserId: d.SiteOwnerUserId,
		UserId:          d.UserId,
		Quota:           d.Quota,
		Revenue:         d.Revenue,
		Platform:        d.Platform,
		Earning:         d.Earning,
		CreatedAt:       d.CreatedAt,
	}
	if d.LineMeta.Data != nil {
		line.ModelName = d.LineMeta.Data.ModelName
		line.Group = d.LineMeta.Data.Group
		line.RequestId = d.LineMeta.Data.RequestId
		line.Markup = d.LineMeta.Data.Markup
		line.CostFactor = d.LineMeta.Data.CostFactor
	}
	if line.CreatedAt == 0 {
		line.CreatedAt = d.UpdatedAt
	}
	return line
}
