package model

import (
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// The migration adds group_enabled=false to every pre-existing row. Archive
// those retired rows in the official history before freeing their unique keys.
// A later restart cannot mistake a newly configured override for a legacy one.
func retireLegacyAdtyGroupPrices(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var sites []AdtySite
		legacy := tx.Model(&AdtySitePrice{}).Select("site_id").Where(`user_id = 0 AND model = '' AND "group" <> '' AND NOT group_enabled`)
		if err := lockForUpdate(tx).Select("id", "price_version").Where("id IN (?)", legacy).Order("id").Find(&sites).Error; err != nil {
			return err
		}
		for _, site := range sites {
			if err := changeRetailRulesTx(tx, site, pricingChange{action: "legacy_retired"}); err != nil {
				return err
			}
		}
		return nil
	})
}

type AdtyGroupPriceIncrease struct {
	SiteID                     int
	SourceRaised, TargetRaised bool
	EffectiveAt                int64
}

func sourceRetailSites(tx *gorm.DB, group string) *gorm.DB {
	return tx.Model(&Token{}).Select("users.site_id").Joins("JOIN users ON users.id = tokens.user_id").Where(`tokens."group" = ? AND tokens.team_id = 0 AND users.site_id > 0 AND users.deleted_at IS NULL`, group)
}

// Compare each audience against its own previous price. Supply is the same
// positive site factor on both sides and cancels from the comparison.
func migrationRetailRaisesTx(tx *gorm.DB, sites []AdtySite, from, to string) ([]AdtyGroupPriceIncrease, error) {
	raw, err := loadAdtyGroupOptionTx(tx, "GroupRatio")
	if err != nil {
		return nil, err
	}
	var bases map[string]decimal.Decimal
	if err := common.UnmarshalJsonStr(raw, &bases); err != nil {
		return nil, err
	}
	one := decimal.NewFromInt(1)
	sourceBase, ok := bases[from]
	if !ok {
		sourceBase = one
	}
	targetBase, ok := bases[to]
	if !ok {
		targetBase = one
	}
	// The group locks already serialize new key assignments. A default-only
	// site has an affected source audience only if it has keys being moved.
	var sourceSites []int
	if err := sourceRetailSites(tx, from).Distinct("users.site_id").Pluck("users.site_id", &sourceSites).Error; err != nil {
		return nil, err
	}
	hasKeys := make(map[int]bool, len(sourceSites))
	for _, id := range sourceSites {
		hasKeys[id] = true
	}
	var rows []AdtySitePrice
	if err := tx.Select("site_id", "group", "markup").Where(`user_id = 0 AND model = '' AND ("group" = '' OR (group_enabled AND "group" IN ?))`, []string{from, to}).Find(&rows).Error; err != nil {
		return nil, err
	}
	siteRates := make(map[int]map[string]decimal.Decimal)
	for _, row := range rows {
		if !row.Markup.IsPositive() {
			continue
		}
		if siteRates[row.SiteId] == nil {
			siteRates[row.SiteId] = make(map[string]decimal.Decimal)
		}
		siteRates[row.SiteId][row.Group] = decimal.Min(decimal.NewFromInt(10), decimal.Max(one, row.Markup))
	}
	var notices []AdtyGroupPriceIncrease
	for _, site := range sites {
		if site.Status != AdtySiteStatusActive && site.Status != AdtySiteStatusClosing {
			continue
		}
		targetAllowed := true
		if site.AllowedGroups != "" {
			allowed, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
			if err != nil || !slices.Contains(allowed, from) {
				continue
			}
			targetAllowed = slices.Contains(allowed, to)
		}
		rates := siteRates[site.Id]
		fallback, hasDefault := rates[""]
		if !hasDefault {
			fallback = one
		}
		source, hasSource := rates[from]
		if !hasSource {
			source = fallback
		}
		target, hasTarget := rates[to]
		if !hasTarget {
			target = fallback
		}
		after := target
		if !hasTarget && hasSource {
			after = source
		}
		newPrice := targetBase.Mul(after)
		raise := AdtyGroupPriceIncrease{SiteID: site.Id, SourceRaised: (hasSource || hasKeys[site.Id]) && newPrice.GreaterThan(sourceBase.Mul(source)), TargetRaised: targetAllowed && newPrice.GreaterThan(targetBase.Mul(target)), EffectiveAt: time.Now().Unix()}
		if !raise.SourceRaised && !raise.TargetRaised {
			continue
		}
		if err := EnsureAdtySiteMailConfiguredTx(tx, &site); err != nil {
			return nil, err
		}
		notices = append(notices, raise)
	}
	return notices, nil
}

type pricingChange struct {
	actor    int
	action   string
	from, to string
	allowed  []string
}

func (change pricingChange) matches(group string) bool {
	if change.from != "" {
		return group == change.from
	}
	return !slices.Contains(change.allowed, group)
}

// Restricted sites may need allowlist changes even if they have no price
// rules. Migration also compares base prices on sites without overrides.
func lockGroupPricingSitesTx(tx *gorm.DB, group, target string) ([]AdtySite, error) {
	ready, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil || !ready {
		return nil, err
	}
	q := lockForUpdate(tx).Select("id", "status", "allowed_groups", "price_version").Where("allowed_groups <> ''")
	if target != "" {
		sourceKeys := sourceRetailSites(tx, group)
		q = q.Or("id IN (?)", sourceKeys)
	}
	if ready, err := AdtyTableExists(tx, &AdtySitePrice{}); err != nil {
		return nil, err
	} else if ready {
		retail := tx.Model(&AdtySitePrice{}).Select("site_id").Where(`user_id = 0 AND model = '' AND group_enabled AND "group" = ?`, group)
		q = q.Or("id IN (?)", retail)
	}
	if ready, err := AdtyTableExists(tx, &AdtyTeamPriceRule{}); err != nil {
		return nil, err
	} else if ready {
		teams := tx.Model(&AdtyTeam{}).Select("site_id").Joins(`JOIN adty_team_price_rules r ON r.team_id = adty_teams.id AND r."group" = ?`, group)
		q = q.Or("id IN (?)", teams)
	}
	var sites []AdtySite
	err = q.Order("id").Find(&sites).Error
	return sites, err
}

// Called with the groups and sites locked in ID order. Team parents precede
// all child rows, even for sites with an unrestricted (empty) allowlist.
func changePricingRulesTx(tx *gorm.DB, sites []AdtySite, change pricingChange) error {
	hasRetail, err := AdtyTableExists(tx, &AdtySitePrice{})
	if err != nil {
		return err
	}
	hasRules, err := AdtyTableExists(tx, &AdtyTeamPriceRule{})
	if err != nil {
		return err
	}
	var teams []AdtyTeam
	if hasRules {
		rules := tx.Model(&AdtyTeamPriceRule{}).Select("team_id")
		q := lockForUpdate(tx).Select("id", "site_id", "discount", "pricing_version")
		if change.from != "" {
			rules = rules.Where(`"group" = ?`, change.from)
		} else {
			q = q.Where("site_id = ?", sites[0].Id)
		}
		if err := q.Where("id IN (?)", rules).Order("id").Find(&teams).Error; err != nil {
			return err
		}
	}
	affected := map[int]bool{}
	if hasRetail && change.from != "" {
		var ids []int
		if err := tx.Model(&AdtySitePrice{}).Where(`user_id = 0 AND model = '' AND group_enabled AND "group" = ?`, change.from).Pluck("site_id", &ids).Error; err != nil {
			return err
		}
		for _, id := range ids {
			affected[id] = true
		}
	}
	blocked := map[int]bool{}
	for _, site := range sites {
		if change.to != "" && site.AllowedGroups != "" {
			groups, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
			blocked[site.Id] = err != nil || !slices.Contains(groups, change.from) || site.Status == AdtySiteStatusDeleting
		}
		if !hasRetail || (change.from != "" && !affected[site.Id]) {
			continue
		}
		local := change
		if blocked[site.Id] {
			local.action, local.to = "disallowed_removed", ""
		}
		if err := changeRetailRulesTx(tx, site, local); err != nil {
			return err
		}
	}
	for _, team := range teams {
		local := change
		if blocked[team.SiteId] {
			local.action, local.to = "disallowed_removed", ""
		}
		if err := changeTeamRulesTx(tx, team, local); err != nil {
			return err
		}
	}
	return nil
}

// PruneAdtySitePricingTx is called after locking the active group IDs and
// the site, before locking users. An empty allowlist means unrestricted.
func PruneAdtySitePricingTx(tx *gorm.DB, site AdtySite, allowed []string, actor int) error {
	if len(allowed) == 0 {
		return nil
	}
	return changePricingRulesTx(tx, []AdtySite{site}, pricingChange{actor: actor, action: "disallowed_removed", allowed: allowed})
}

func changeRetailRulesTx(tx *gorm.DB, site AdtySite, change pricingChange) error {
	var rows []AdtySitePrice
	if err := lockForUpdate(tx).Where("site_id = ? AND user_id = 0", site.Id).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	version := site.PriceVersion
	fallback := decimal.NewFromInt(1)
	var target *AdtySitePrice
	for i, row := range rows {
		version = max(version, row.Version)
		if row.Model != "" {
			continue
		}
		if row.Group == "" {
			fallback = row.Markup
		} else if row.Group == change.to && row.GroupEnabled {
			target = &rows[i]
		}
	}
	next, now := version+1, time.Now().Unix()
	changed := false
	wantEnabled := change.action != "legacy_retired"
	for _, row := range rows {
		if row.Model != "" || row.Group == "" || !change.matches(row.Group) || row.GroupEnabled != wantEnabled {
			continue
		}
		action, after := change.action, fallback
		if change.to != "" && target == nil {
			after = row.Markup
			if err := tx.Model(&AdtySitePrice{}).Where("id = ?", row.Id).Updates(map[string]any{"group": change.to, "version": next, "updated_at": now}).Error; err != nil {
				return err
			}
		} else {
			if target != nil {
				action, after = "target_kept", target.Markup
			}
			if err := tx.Delete(&row).Error; err != nil {
				return err
			}
		}
		beforeState, err := common.Marshal(map[string]any{"price": row, "version": version, "target": target, "override": row.GroupEnabled})
		if err != nil {
			return err
		}
		afterState, err := common.Marshal(map[string]any{"target_group": change.to, "markup": after, "version": next, "outcome": action, "override": change.to != ""})
		if err != nil {
			return err
		}
		event, err := RecordAdtyPriceRevisionAuditTx(tx, AdtyPriceRevision{SiteId: site.Id, ActorId: change.actor, Group: row.Group, Kind: "group", Action: action, Version: next, EffectiveAt: now, CreatedAt: now, Before: row.Markup.String(), After: after.String(), BeforeState: string(beforeState), AfterState: string(afterState)})
		if err != nil {
			return err
		}
		if event == nil {
			return errors.New("missing retail price revision audit storage")
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return UpsertAdtySitePriceScopeVersionTx(tx, site.Id, 0, next, true)
}

func changeTeamRulesTx(tx *gorm.DB, team AdtyTeam, change pricingChange) error {
	var rules []AdtyTeamPriceRule
	if err := lockForUpdate(tx).Where("team_id = ?", team.Id).Order("id").Find(&rules).Error; err != nil {
		return err
	}
	var target *AdtyTeamPriceRule
	for i := range rules {
		if rules[i].Group == change.to {
			target = &rules[i]
		}
	}
	next := team.PricingVersion + 1
	changed := false
	for _, rule := range rules {
		if !change.matches(rule.Group) {
			continue
		}
		action, after := change.action, team.Discount
		if change.to != "" && target == nil {
			after = rule.PayRatio
			if err := tx.Model(&AdtyTeamPriceRule{}).Where("id = ?", rule.Id).Updates(map[string]any{"group": change.to, "version": next, "updated_at": time.Now().Unix()}).Error; err != nil {
				return err
			}
		} else {
			if target != nil {
				action, after = "target_kept", target.PayRatio
			}
			if err := tx.Delete(&rule).Error; err != nil {
				return err
			}
		}
		event, err := PrepareOfficialAuditLog(nil, OfficialAuditWrite{
			UserId: change.actor, SiteID: OfficialAuditSiteIDPointer(team.SiteId), ObjectType: "team", ObjectID: strconv.FormatInt(team.Id, 10),
			Action: "adty.team.pricing." + action, Category: AuditCategoryOperation, Content: "adty.team.pricing." + action, Result: AuditResultSuccess, Success: true,
			Before: map[string]any{"rule": rule, "version": team.PricingVersion, "target": target},
			After:  map[string]any{"group": rule.Group, "target_group": change.to, "pay_ratio": after, "version": next, "outcome": action},
		})
		if err != nil {
			return err
		}
		if err := AppendAuditIntentTx(tx, event); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return tx.Model(&AdtyTeam{}).Where("id = ?", team.Id).UpdateColumn("pricing_version", next).Error
}
