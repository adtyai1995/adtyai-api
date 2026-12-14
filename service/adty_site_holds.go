package service

import (
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// The calling funding flow has already prelocked AdtySite before users and
// wallets. Read its complete gate without acquiring an earlier row lock here.
func adtySiteNewFundingHeldTx(tx *gorm.DB, siteID int) (bool, error) {
	var site model.AdtySite
	if err := tx.Select("id", "settle_hold_reason", "settle_holds").First(&site, siteID).Error; err != nil {
		return false, err
	}
	return site.HasAdtySettlementHold(), nil
}

// A new-version startup rechecks the reconciliation cause that a legacy single
// summary may have overwritten. Each site commits independently; a failed run
// has no completion marker and is safely repeatable before HTTP starts.
func bootstrapAdtySettlementHolds() error {
	const marker = model.AdtyStoreOptionPrefix + "settlement_holds_bootstrap_v1"
	value, found, err := model.ReadOptionStoreRaw(model.DB, marker, false)
	if err != nil || found && value == "1" {
		return err
	}
	if err := model.MigrateAdtySettlementHolds(model.DB); err != nil {
		return err
	}
	var ids []int
	if err := model.DB.Model(&model.AdtySite{}).Order("id ASC").Pluck("id", &ids).Error; err != nil {
		return err
	}
	cutoff := adtySettleCutoffDay(time.Now().In(adtyFixedBusinessLocation()))
	for _, id := range ids {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, id).Error; err != nil {
				return err
			}
			var pending int64
			if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", id, model.AdtyEarningNeedsReview).Count(&pending).Error; err != nil {
				return err
			}
			if pending > 0 {
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldEarningReview, model.AdtyEarningReviewHoldReason); err != nil {
					return err
				}
			}
			pending = 0
			if err := tx.Model(&model.AdtyAnomalyDisposition{}).Where("site_id = ? AND kind = ? AND status IN ?", id, AdtyAnomalyOperatingShortfall, []string{"open", "reviewing"}).Count(&pending).Error; err != nil {
				return err
			}
			if pending > 0 {
				if err := model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldOperatingShortfall, AdtyAnomalyOperatingShortfall); err != nil {
					return err
				}
			}
			_, detail, err := adtyUsageReconcileMismatch(tx, id, cutoff)
			if err != nil {
				return err
			}
			if detail != "" {
				return model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldUsageMismatch, detail)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return model.WriteOptionStoreRaw(model.DB, marker, "1")
}
