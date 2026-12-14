package model

import (
	"maps"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const (
	AdtyHoldOperatingShortfall = "operating_shortfall"
	AdtyHoldEarningReview      = "earning_needs_review"
	AdtyHoldUsageMismatch      = "usage_reconcile_mismatch"
	AdtyHoldLegacyManual       = "legacy_manual"
)

func AdtySettlementHoldCode(detail string) string {
	switch strings.TrimSpace(detail) {
	case "":
		return ""
	case AdtyHoldOperatingShortfall:
		return AdtyHoldOperatingShortfall
	case AdtyEarningReviewHoldReason:
		return AdtyHoldEarningReview
	}
	if strings.HasPrefix(detail, "usage earnings ") {
		return AdtyHoldUsageMismatch
	}
	return AdtyHoldLegacyManual
}

// AdtySettlementHolds includes the legacy summary during upgrades. Return a copy
// so read-only eligibility checks cannot mutate a shared cached site.
func (site AdtySite) AdtySettlementHolds() map[string]string {
	holds := map[string]string{}
	if site.SettleHolds.Data != nil {
		for key, value := range *site.SettleHolds.Data {
			if strings.TrimSpace(value) != "" {
				holds[key] = value
			}
		}
	}
	if key := AdtySettlementHoldCode(site.SettleHoldReason); key != "" {
		if _, ok := holds[key]; !ok {
			holds[key] = site.SettleHoldReason
		}
	}
	return holds
}

func (site AdtySite) HasAdtySettlementHold() bool { return len(site.AdtySettlementHolds()) > 0 }

func (site AdtySite) HasAdtySettlementHoldExceptReview() bool {
	holds := site.AdtySettlementHolds()
	delete(holds, AdtyHoldEarningReview)
	return len(holds) > 0
}

func AdtySettlementHoldSummary(holds map[string]string) string {
	for _, key := range []string{AdtyHoldOperatingShortfall, AdtyHoldEarningReview, AdtyHoldUsageMismatch, AdtyHoldLegacyManual} {
		if value := holds[key]; strings.TrimSpace(value) != "" {
			return value
		}
	}
	keys := make([]string, 0, len(holds))
	for key := range holds {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if strings.TrimSpace(holds[key]) != "" {
			return holds[key]
		}
	}
	return ""
}

// Caller must already hold AdtySite FOR UPDATE in canonical order. Never lock
// an earlier site row from an earning/wallet transaction inside this helper.
func SetAdtySettlementHoldTx(tx *gorm.DB, site *AdtySite, code, detail string) error {
	holds := site.AdtySettlementHolds()
	if detail == "" {
		delete(holds, code)
	} else {
		holds[code] = detail
	}
	value := AdtyJSONObject[map[string]string]{Data: &holds}
	summary := AdtySettlementHoldSummary(holds)
	if site.SettleHolds.Data != nil && maps.Equal(*site.SettleHolds.Data, holds) && site.SettleHoldReason == summary {
		return nil
	}
	if err := tx.Model(&AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
		"settle_holds": value, "settle_hold_reason": summary,
	}).Error; err != nil {
		return err
	}
	site.SettleHolds = value
	site.SettleHoldReason = summary
	return nil
}

// Upgrade one site per transaction so restart migration neither holds every
// site lock nor loses previously overwritten review/shortfall causes.
func MigrateAdtySettlementHolds(db *gorm.DB) error {
	var ids []int
	if err := db.Model(&AdtySite{}).Where("settle_holds IS NULL").Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return err
	}
	hasEvents, err := AdtyTableExists(db, &AdtySiteEarningEvent{})
	if err != nil {
		return err
	}
	hasAnomalies, err := AdtyTableExists(db, &AdtyAnomalyDisposition{})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := db.Transaction(func(tx *gorm.DB) error {
			var site AdtySite
			if err := lockForUpdate(tx).First(&site, id).Error; err != nil {
				return err
			}
			if err := SetAdtySettlementHoldTx(tx, &site, "", ""); err != nil {
				return err
			}
			if hasEvents {
				var pending int64
				if err := tx.Model(&AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", id, AdtyEarningNeedsReview).Count(&pending).Error; err != nil {
					return err
				}
				if pending > 0 {
					if err := SetAdtySettlementHoldTx(tx, &site, AdtyHoldEarningReview, AdtyEarningReviewHoldReason); err != nil {
						return err
					}
				}
			}
			if hasAnomalies {
				var pending int64
				if err := tx.Model(&AdtyAnomalyDisposition{}).Where("site_id = ? AND kind = ? AND status IN ?", id, AdtyHoldOperatingShortfall, []string{"open", "reviewing"}).Count(&pending).Error; err != nil {
					return err
				}
				if pending > 0 {
					if err := SetAdtySettlementHoldTx(tx, &site, AdtyHoldOperatingShortfall, AdtyHoldOperatingShortfall); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// JSONB in PG18 and JSON text in offline fixtures both compare against '{}'.
func AdtySettlementHeldSQL(alias string) string {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	return "(COALESCE(" + prefix + "settle_hold_reason, '') <> '' OR COALESCE(" + prefix + "settle_holds, '{}') <> '{}')"
}
