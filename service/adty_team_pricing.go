package service

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyTeamPricingInput is the atomic update payload for a team's default and
// per-billing-group payment ratios. A zero group value removes an override.
type AdtyTeamPricingInput struct {
	TeamID  int64
	ActorID int
	// SiteID is set for a site-owner write. Root writes leave it zero. The
	// service verifies both the owner and the team's current site under the
	// same transaction so an owner cannot retarget another site's team.
	SiteID          int
	DefaultPayRatio *decimal.Decimal
	GroupPayRatios  map[string]decimal.Decimal
	ExpectedVersion int64
	Now             int64
}

// AdtyTeamPricingResult is shared by management APIs and pricing previews.
// Ratios are strings on the wire so decimal precision is not lost in JSON.
type AdtyTeamPricingResult struct {
	TeamID          int64              `json:"team_id"`
	SiteID          int                `json:"site_id"`
	DefaultPayRatio string             `json:"default_pay_ratio"`
	GroupPayRatios  map[string]string  `json:"group_pay_ratios"`
	Version         int64              `json:"version"`
	PricingGroups   []AdtyPricingGroup `json:"pricing_groups"`
	CostFactor      string             `json:"cost_factor"`
	SiteStatus      string             `json:"site_status"`
	AuditEventID    string             `json:"-"`
}

type AdtyPricingGroup struct {
	ID        string             `json:"id"`
	Names     model.AdtyLangText `json:"names"`
	BaseRatio string             `json:"base_ratio"`
}

// The catalog belongs to the team/site being managed, never the viewer.
func pricingGroupsTx(tx *gorm.DB, site *model.AdtySite) ([]AdtyPricingGroup, error) {
	groups := []AdtyPricingGroup{}
	var active []model.AdtyGroup
	if err := tx.Select("id", "names").Order("id").Find(&active).Error; err != nil {
		return nil, err
	}
	for _, g := range active {
		if !model.IsReservedAdtyGroupID(g.ID) && adtySiteRowAllowsGroup(site, g.ID) {
			groups = append(groups, AdtyPricingGroup{ID: g.ID, Names: g.Names, BaseRatio: ratio_setting.GetGroupRatioDecimal(g.ID).String()})
		}
	}
	return groups, nil
}

func readPricingSnapshot(fn func(*gorm.DB) error) error {
	return model.DB.Transaction(fn, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
}

func teamPricingState(team *model.AdtyTeam, rows []model.AdtyTeamPriceRule) *AdtyTeamPricingResult {
	view := &AdtyTeamPricingResult{TeamID: team.Id, SiteID: team.SiteId, DefaultPayRatio: team.Discount.String(), GroupPayRatios: map[string]string{}, Version: team.PricingVersion}
	for _, row := range rows {
		if row.Group != "" && row.PayRatio.IsPositive() {
			view.GroupPayRatios[row.Group] = row.PayRatio.String()
		}
	}
	return view
}

func loadAdtyTeamPricingView(tx *gorm.DB, team *model.AdtyTeam) (*AdtyTeamPricingResult, error) {
	var rows []model.AdtyTeamPriceRule
	available, err := model.AdtyTableExists(tx, &model.AdtyTeamPriceRule{})
	if err != nil {
		return nil, err
	}
	if available {
		if err := tx.Where("team_id = ?", team.Id).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
	}
	view := teamPricingState(team, rows)
	view.CostFactor, view.SiteStatus = "1", model.AdtySiteStatusActive
	var site model.AdtySite
	if team.SiteId > 0 {
		if err := tx.First(&site, team.SiteId).Error; err != nil {
			return nil, err
		}
		d, _ := AdtySiteCostFactor(&site)
		view.CostFactor, view.SiteStatus = d.String(), site.Status
	}
	view.PricingGroups, err = pricingGroupsTx(tx, &site)
	return view, err
}

// GetAdtyTeamPricing returns the default scalar and active group overrides.
func GetAdtyTeamPricing(teamID int64) (*AdtyTeamPricingResult, error) {
	if teamID <= 0 {
		return nil, ErrAdtyTeamInvalid
	}
	var result *AdtyTeamPricingResult
	err := readPricingSnapshot(func(tx *gorm.DB) error {
		var team model.AdtyTeam
		if err := tx.First(&team, teamID).Error; err != nil {
			return err
		}
		var err error
		result, err = loadAdtyTeamPricingView(tx, &team)
		return err
	})
	return result, err
}

// LoadAdtyTeamPricing is the descriptive alias used by management handlers.
func LoadAdtyTeamPricing(teamID int64) (*AdtyTeamPricingResult, error) {
	return GetAdtyTeamPricing(teamID)
}

// The parent, fallback, selected override and both revisions must come from
// one statement. Even a deleted last override leaves the parent in the result.
type adtyTeamPrice struct {
	Id                  int64
	SiteId              int
	Status              string
	Discount            decimal.Decimal
	PricingVersion      int64
	RuleID              int64
	RuleVersion         int64
	RuleGroup           string
	PayRatio            decimal.Decimal
	IndependentEmployee bool
	SiteOwnerUserID     int
	SiteStatus          string
	SiteCostFactor      *decimal.Decimal
	SiteTierCostFactor  *decimal.Decimal
}

func (price adtyTeamPrice) site() model.AdtySite {
	return model.AdtySite{Id: price.SiteId, OwnerUserId: price.SiteOwnerUserID, Status: price.SiteStatus, CostFactor: price.SiteCostFactor, TierCostFactor: price.SiteTierCostFactor}
}

func (price adtyTeamPrice) source() string {
	if price.RuleID != 0 {
		return "group"
	}
	return "default"
}

func (price adtyTeamPrice) valid() bool {
	return adtySiteTeamPayRatioConfigValidForSite(price.SiteId, price.Discount) && adtySiteTeamPayRatioConfigValidForSite(price.SiteId, price.PayRatio)
}

func (price adtyTeamPrice) billed(base, cost decimal.Decimal) decimal.Decimal {
	if price.SiteId == 0 {
		return base.Mul(price.PayRatio)
	}
	supply := base.Mul(cost)
	return decimal.Max(supply, supply.Mul(price.PayRatio))
}

func teamPriceQuery(tx *gorm.DB, group *string, member bool) (*gorm.DB, error) {
	query := tx.Table("adty_teams AS t")
	fields := "t.id, t.site_id, t.status, t.discount, t.pricing_version, "
	if member {
		fields += "m.independent_employee, "
	}
	hasSite, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil {
		return nil, err
	}
	if hasSite {
		query = query.Joins("LEFT JOIN adty_sites AS s ON s.id = t.site_id")
		fields += "s.owner_user_id AS site_owner_user_id, s.status AS site_status, s.cost_factor AS site_cost_factor, s.tier_cost_factor AS site_tier_cost_factor, "
	}
	available, err := model.AdtyTableExists(tx, &model.AdtyTeamPriceRule{})
	if err != nil {
		return nil, err
	}
	if !available {
		return query.Select(fields + "t.discount AS pay_ratio"), nil
	}
	join := "LEFT JOIN adty_team_price_rules AS r ON r.team_id = t.id"
	if group != nil {
		query = query.Joins(join+` AND r."group" = ?`, *group)
	} else {
		query = query.Joins(join)
	}
	return query.Select(fields + `r.id AS rule_id, r.version AS rule_version, r."group" AS rule_group, COALESCE(r.pay_ratio, t.discount) AS pay_ratio`), nil
}

func readAdtyTeamPrice(tx *gorm.DB, teamID int64, group string) (adtyTeamPrice, error) {
	var price adtyTeamPrice
	group = strings.TrimSpace(group)
	query, err := teamPriceQuery(tx, &group, false)
	if err != nil {
		return price, err
	}
	err = query.Where("t.id = ?", teamID).Take(&price).Error
	return price, err
}

func ResolveAdtyTeamPayRatio(teamID int64, group string) (decimal.Decimal, error) {
	if teamID <= 0 {
		return decimal.Zero, ErrAdtyTeamInvalid
	}
	price, err := readAdtyTeamPrice(model.DB, teamID, group)
	return price.PayRatio, err
}

// ResolveAdtyTeamPricing is an alias retained for callers that use the
// management terminology; both paths share the same resolver.
func ResolveAdtyTeamPricing(teamID int64, group string) (decimal.Decimal, error) {
	return ResolveAdtyTeamPayRatio(teamID, group)
}

// Removal remains possible after a group has been retired or disallowed.
func lockPricingGroupsTx(tx *gorm.DB, groups map[string]decimal.Decimal) error {
	ids := make([]string, 0, len(groups))
	for group, value := range groups {
		if group == "" || group != strings.TrimSpace(group) || model.IsReservedAdtyGroupID(group) {
			return model.ErrAdtyGroupNotFound
		}
		if !value.IsZero() {
			ids = append(ids, group)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := model.LockActiveAdtyGroupsTx(tx, ids)
	return err
}

func (input AdtyTeamPricingInput) validateRatios(siteID int) error {
	if input.DefaultPayRatio != nil {
		if err := validateAdtyTeamDiscountForSite(siteID, *input.DefaultPayRatio); err != nil {
			return err
		}
	}
	for _, value := range input.GroupPayRatios {
		if value.IsZero() {
			continue
		}
		if err := validateAdtyTeamDiscountForSite(siteID, value); err != nil {
			return err
		}
	}
	return nil
}

// Root can price either a main-site or a subsite team. Never infer the
// discount bounds from the actor's role or a client-supplied site.
func (input AdtyTeamPricingInput) ValidateRequest() error {
	for group := range input.GroupPayRatios {
		if group == "" || group != strings.TrimSpace(group) || model.IsReservedAdtyGroupID(group) {
			return model.ErrAdtyGroupNotFound
		}
	}
	var team model.AdtyTeam
	if err := model.DB.Select("id", "site_id", "status").First(&team, input.TeamID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAdtyTeamInvalid
		}
		return err
	}
	if team.Status != model.AdtyTeamStatusActive || (input.SiteID > 0 && input.SiteID != team.SiteId) {
		return ErrAdtyTeamForbidden
	}
	return input.validateRatios(team.SiteId)
}

func ValidateAdtyTeamDiscount(teamID int64, siteID int, raw string) error {
	value, err := common.ParseBoundedDecimalString(raw, 4, 4)
	if err != nil {
		return ErrAdtyTeamInvalid
	}
	input := AdtyTeamPricingInput{TeamID: teamID, SiteID: siteID, DefaultPayRatio: &value}
	return input.ValidateRequest()
}

// SaveAdtyTeamPricing atomically updates a team's default and group-specific
// ratios under the team row lock. The scalar Discount remains the fallback for
// every group without an override.
func SaveAdtyTeamPricing(input AdtyTeamPricingInput) (*AdtyTeamPricingResult, error) {
	if input.TeamID <= 0 {
		return nil, ErrAdtyTeamInvalid
	}
	for rawGroup, value := range input.GroupPayRatios {
		if strings.TrimSpace(rawGroup) == "" || (!value.IsZero() && adtyDecimalFloatInvalid(value)) {
			return nil, ErrAdtyTeamInvalid
		}
	}
	now := input.Now
	if now == 0 {
		now = time.Now().Unix()
	}
	var result *AdtyTeamPricingResult
	var event *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := lockPricingGroupsTx(tx, input.GroupPayRatios); err != nil {
			return err
		}
		// Discover the parent without locking the child. A concurrent transfer
		// invalidates this write when we recheck site_id under the team lock.
		var parent model.AdtyTeam
		if err := tx.Select("id", "site_id").First(&parent, input.TeamID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTeamInvalid
			}
			return err
		}
		if input.SiteID > 0 && parent.SiteId != input.SiteID {
			return ErrAdtyTeamForbidden
		}
		var teamSite model.AdtySite
		if parent.SiteId > 0 {
			if err := model.AdtyLockForUpdate(tx).First(&teamSite, parent.SiteId).Error; err != nil {
				return err
			}
			if teamSite.Status != model.AdtySiteStatusActive || (input.SiteID > 0 && teamSite.OwnerUserId != input.ActorID) {
				return ErrAdtyTeamForbidden
			}
		}
		var team model.AdtyTeam
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", input.TeamID).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTeamInvalid
			}
			return err
		}
		if team.Status != model.AdtyTeamStatusActive {
			return ErrAdtyTeamForbidden
		}
		if team.SiteId != parent.SiteId {
			return ErrAdtyTeamForbidden
		}
		for group, value := range input.GroupPayRatios {
			if !value.IsZero() && !adtySiteRowAllowsGroup(&teamSite, group) {
				return model.ErrAdtyGroupNotFound
			}
		}
		if err := input.validateRatios(team.SiteId); err != nil {
			return err
		}
		if team.PricingVersion != input.ExpectedVersion {
			return ErrAdtySitePricingConflict
		}
		var current []model.AdtyTeamPriceRule
		available, err := model.AdtyTableExists(tx, &model.AdtyTeamPriceRule{})
		if err != nil {
			return err
		}
		if !available && len(input.GroupPayRatios) > 0 {
			return common.NewMessage("Team group pricing storage is not ready")
		}
		if available {
			if err := model.AdtyLockForUpdate(tx).Where("team_id = ?", team.Id).Order("id").Find(&current).Error; err != nil {
				return err
			}
		}
		before := teamPricingState(&team, current)
		next := team.PricingVersion + 1
		if input.DefaultPayRatio != nil && !team.Discount.Equal(*input.DefaultPayRatio) {
			if err := tx.Model(&team).Updates(map[string]any{"discount": *input.DefaultPayRatio, "pricing_version": next}).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&team).Update("pricing_version", next).Error; err != nil {
			return err
		}
		if len(input.GroupPayRatios) > 0 {
			rows := make(map[string]model.AdtyTeamPriceRule, len(current))
			for _, row := range current {
				rows[row.Group] = row
			}
			for rawGroup, value := range input.GroupPayRatios {
				group := strings.TrimSpace(rawGroup)
				row, exists := rows[group]
				if value.IsZero() {
					if exists {
						if err := tx.Delete(&row).Error; err != nil {
							return err
						}
					}
					continue
				}
				if exists {
					if err := tx.Model(&row).Updates(map[string]any{"pay_ratio": value, "version": next, "updated_at": now}).Error; err != nil {
						return err
					}
				} else if err := tx.Create(&model.AdtyTeamPriceRule{TeamId: team.Id, Group: group, PayRatio: value, Version: next, UpdatedAt: now}).Error; err != nil {
					return err
				}
			}
		}
		team.PricingVersion = next
		if input.DefaultPayRatio != nil {
			team.Discount = *input.DefaultPayRatio
		}
		result, err = loadAdtyTeamPricingView(tx, &team)
		if err != nil {
			return err
		}
		actorID := input.ActorID
		if actorID > 0 {
			// Catalog labels and supply data are not part of a team price edit.
			after := *result
			after.PricingGroups = nil
			after.CostFactor, after.SiteStatus = "", ""
			event, err = appendAdtyOfficialAuditTx(tx, actorID, team.SiteId, "team", strconv.FormatInt(team.Id, 10), "adty.team.pricing.update", "", "",
				map[string]any{"team_id": team.Id, "site_id": team.SiteId, "pricing": before},
				map[string]any{"team_id": team.Id, "site_id": team.SiteId, "pricing": &after}, model.AuditResultSuccess)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if event != nil {
		result.AuditEventID = event.EventId
		deliverAdtyCommittedAudit(*event)
	}
	return result, nil
}
