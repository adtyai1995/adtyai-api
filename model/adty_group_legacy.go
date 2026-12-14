package model

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func IsRetiredAdtyGroupOptionKey(key string) bool {
	return key == "TopupGroupRatio" || key == "GroupGroupRatio" || key == "group_ratio_setting.group_group_ratio" || key == "group_ratio_setting.group_ratio"
}

const retiredGroupMigrationKey = AdtyStoreOptionPrefix + "retired_group_options_v1"

// migrateRetiredAdtyGroupOptions preserves historical IDs without interpreting
// their obsolete prices. It runs after current settings load, before group sync.
func migrateRetiredAdtyGroupOptions() error {
	adtyGroupConfigMu.Lock()
	defer adtyGroupConfigMu.Unlock()
	completed, found, err := ReadOptionStoreRaw(DB, retiredGroupMigrationKey, false)
	if err != nil {
		return err
	}
	if found && completed == "1" {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		keys := []string{"GroupRatio", "GroupGroupRatio", "TopupGroupRatio", "UserUsableGroups", retiredGroupMigrationKey,
			"group_ratio_setting.group_group_ratio", "group_ratio_setting.group_ratio", "group_ratio_setting.group_special_usable_group"}
		slices.Sort(keys)
		raw := map[string]string{}
		for _, key := range keys {
			if key == retiredGroupMigrationKey {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: key}).Error; err != nil {
					return err
				}
			}
			var rows []Option
			if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", key).Find(&rows).Error; err != nil {
				return err
			}
			if len(rows) > 0 {
				raw[key] = rows[0].Value
			}
			if key == retiredGroupMigrationKey && raw[key] == "1" {
				return nil
			}
		}
		legacy := map[string]bool{}
		add := func(target map[string]bool, id string) error {
			if id == "" || id == "auto" || id == "all" || id == "edit_this" {
				return nil
			}
			if id != strings.TrimSpace(id) || utf8.RuneCountInString(id) > adtyGroupIDMaxLen {
				return fmt.Errorf("retired group migration: invalid historical group ID %q; manual reconciliation required", id)
			}
			target[id] = true
			return nil
		}
		for _, key := range []string{"TopupGroupRatio", "GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
			if strings.TrimSpace(raw[key]) == "" {
				continue
			}
			object := map[string]any{}
			if err := common.UnmarshalJsonStr(raw[key], &object); err != nil || object == nil {
				return fmt.Errorf("retired group migration: invalid %s", key)
			}
			for id, value := range object {
				if err := add(legacy, id); err != nil {
					return err
				}
				if key != "TopupGroupRatio" {
					nested, ok := value.(map[string]any)
					if !ok {
						return fmt.Errorf("retired group migration: invalid nested %s", key)
					}
					for inner := range nested {
						if err := add(legacy, inner); err != nil {
							return err
						}
					}
				}
			}
		}
		// Preserve the historical loader's alias precedence once at migration;
		// later runtime reloads use only the canonical selling-price policy.
		ratios := map[string]decimal.Decimal{}
		for id, value := range ratio_setting.GetGroupRatioCopy() {
			ratios[id] = decimal.NewFromFloat(value)
		}
		for _, key := range []string{"GroupRatio", "group_ratio_setting.group_ratio"} {
			if strings.TrimSpace(raw[key]) != "" {
				if err := ratio_setting.CheckGroupRatio(raw[key]); err != nil {
					return fmt.Errorf("retired group migration: invalid current group ratios: %w", err)
				}
				ratios = map[string]decimal.Decimal{}
				if err := common.UnmarshalJsonStr(raw[key], &ratios); err != nil {
					return fmt.Errorf("retired group migration: invalid current group ratios")
				}
			}
		}
		current := map[string]bool{}
		for id := range ratios {
			if err := add(current, id); err != nil {
				return err
			}
		}
		usable := map[string]string{}
		if err := adtyUnmarshalObject(raw["UserUsableGroups"], &usable); err != nil {
			return err
		}
		for id := range usable {
			if err := add(current, id); err != nil {
				return err
			}
		}
		special := map[string]map[string]string{}
		if err := adtyUnmarshalObject(raw["group_ratio_setting.group_special_usable_group"], &special); err != nil {
			return err
		}
		for outer, inner := range special {
			if err := add(current, outer); err != nil {
				return err
			}
			for id := range inner {
				if err := add(current, adtyStripGroupPrefix(id)); err != nil {
					return err
				}
			}
		}
		for _, record := range []any{&User{}, &Token{}} {
			var groups []string
			if err := tx.Model(record).Distinct(commonGroupCol).Pluck(commonGroupCol, &groups).Error; err != nil {
				return err
			}
			for _, id := range groups {
				if err := add(current, id); err != nil {
					return err
				}
			}
		}
		var channels []Channel
		if err := tx.Select(commonGroupCol).Find(&channels).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			for _, id := range channel.GetGroups() {
				if err := add(current, id); err != nil {
					return err
				}
			}
		}
		var sites []AdtySite
		if err := tx.Select("allowed_groups").Where("status NOT IN (?, ?)", AdtySiteStatusClosed, AdtySiteStatusDeleting).Find(&sites).Error; err != nil {
			return err
		}
		for _, site := range sites {
			ids, err := parseAdtySiteAllowedGroups(site.AllowedGroups)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err := add(current, id); err != nil {
					return err
				}
			}
		}
		var existing []AdtyGroup
		if err := lockForUpdate(tx).Unscoped().Order("id ASC").Find(&existing).Error; err != nil {
			return err
		}
		known := map[string]bool{}
		for _, group := range existing {
			known[group.ID] = true
		}
		ids := map[string]bool{}
		for id := range legacy {
			ids[id] = true
		}
		for id := range current {
			ids[id] = true
		}
		ordered := make([]string, 0, len(ids))
		for id := range ids {
			ordered = append(ordered, id)
		}
		slices.Sort(ordered)
		for _, id := range ordered {
			if known[id] {
				continue
			}
			group := AdtyGroup{ID: id, Names: adtyFillLangs(id), Descs: adtyFillLangs("")}
			if current[id] {
				ratio, ok := ratios[id]
				if !ok || ratio.IsNegative() {
					return fmt.Errorf("retired group migration: active group %q has no valid current ratio; manual reconciliation required", id)
				}
			} else {
				group.DeletedAt = gorm.DeletedAt{Time: tx.NowFunc(), Valid: true}
			}
			if err := tx.Create(&group).Error; err != nil {
				return err
			}
		}
		// SyncActiveAdtyGroupsToOptions reads the canonical key. Freeze the
		// already effective alias there so it cannot fill a newly activated
		// group with an unrelated default price on the next startup step.
		if strings.TrimSpace(raw["group_ratio_setting.group_ratio"]) != "" {
			if err := SaveOptionsTx(tx, map[string]string{"GroupRatio": raw["group_ratio_setting.group_ratio"]}); err != nil {
				return err
			}
		}
		return WriteOptionStoreRaw(tx, retiredGroupMigrationKey, "1")
	})
}
