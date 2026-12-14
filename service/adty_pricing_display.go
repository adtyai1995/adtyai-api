package service

import (
	"maps"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// PriceScope describes the default payer. Only independent employees must
// use team keys. Other members can compare quotes without changing billing.
type AdtyDisplayPrices struct {
	PriceScope           string
	TeamPriceUnavailable bool
	TeamGroupRatio       map[string]float64
	Models               []model.Pricing
}

func AdtyDisplayPricing(c *gin.Context, siteID int, ratios map[string]float64, pricing []model.Pricing) (AdtyDisplayPrices, error) {
	result := AdtyDisplayPrices{PriceScope: "personal"}
	userID := c.GetInt("id")
	team, err := displayTeamPrices(userID, siteID)
	if err != nil {
		return result, err
	}
	var supply *decimal.Decimal
	if len(team) > 0 {
		first := team[0]
		cost := decimal.NewFromInt(1)
		if siteID > 0 {
			site := first.site()
			d, ok := AdtySiteCostFactor(&site)
			if !ok || !resellerSetting().Enabled || !AdtySiteServesCustomers(&site) {
				return result, common.NewMessage("Subsite pricing configuration is invalid")
			}
			cost = d
			supply = &cost
		}
		quotes, quoteErr := teamDisplayRatios(team, ratios, cost)
		if first.IndependentEmployee {
			if quoteErr != nil {
				return result, quoteErr
			}
			result.PriceScope = "team"
			maps.Copy(ratios, quotes)
			result.Models = adtyAdjustModelPriceList(ratios, pricing)
			return result, nil
		}
		result.TeamPriceUnavailable = quoteErr != nil
		result.TeamGroupRatio = quotes
	}
	result.Models, err = retailPriceList(c, ratios, pricing, supply)
	if err == nil && result.TeamGroupRatio != nil && siteID == 0 {
		result.Models = adtyAdjustModelPriceList(ratios, pricing)
	}
	return result, err
}

// Optional team quotes must not suppress a member's valid personal prices.
func teamDisplayRatios(team []adtyTeamPrice, ratios map[string]float64, cost decimal.Decimal) (map[string]float64, error) {
	fallback := team[0]
	fallback.PayRatio = fallback.Discount
	overrides := make(map[string]adtyTeamPrice, len(team))
	for _, row := range team {
		if row.RuleID != 0 {
			overrides[row.RuleGroup] = row
		}
	}
	quotes := make(map[string]float64, len(ratios))
	for group, base := range ratios {
		price, ok := overrides[group]
		if !ok {
			price = fallback
		}
		if !price.valid() {
			return nil, ErrAdtyTeamInvalid
		}
		billed := price.billed(decimal.NewFromFloat(base), cost)
		if !adtyDecimalFiniteNonNegative(billed) {
			return nil, ErrAdtyTeamInvalid
		}
		quotes[group] = billed.InexactFloat64()
	}
	return quotes, nil
}

func displayTeamPrices(userID, siteID int) ([]adtyTeamPrice, error) {
	if userID <= 0 || model.DB == nil {
		return nil, nil
	}
	for _, table := range []any{&model.AdtyTeamMember{}, &model.AdtyTeam{}} {
		ready, err := adtyTeamTableReadyForStrict(model.DB, table)
		if err != nil || !ready {
			return nil, err
		}
	}
	q, err := teamPriceQuery(model.DB, nil, true)
	if err != nil {
		return nil, err
	}
	var rows []adtyTeamPrice
	err = q.Joins("JOIN adty_team_members AS m ON m.team_id = t.id").
		Where("m.user_id = ? AND m.status = ? AND t.site_id = ? AND t.status = ?", userID, model.AdtyTeamMemberActive, siteID, model.AdtyTeamStatusActive).Find(&rows).Error
	return rows, err
}
