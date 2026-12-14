package model

import (
	"fmt"

	"gorm.io/gorm"
)

const (
	AdtyEarningNeedsReview      = "needs_review"
	AdtyEarningOriginalReleased = "released"
	AdtyEarningOriginalSkipped  = "skipped"
	AdtyEarningTaskUnearned     = "task_unearned"
	AdtyEarningReviewHoldReason = "legacy task earnings require finance review"
)

func AdtyEarningIsSkipped(status string) bool {
	return status == AdtyEarningOriginalSkipped || status == AdtyEarningTaskUnearned
}

// A historical task without its original operation has no reliable earning
// disposition. A synthetic root records only that disposition, never money.
// The customer lock serializes root creation and finance decisions; later task
// adjustments use the same root even after customer transfer resets risk.
func freezeLegacyBillingEarningRiskTx(tx *gorm.DB, row *BillingOperation) error {
	var customers []AdtySiteCustomer
	if err := lockForUpdate(tx).Where("user_id = ?", row.UserId).Limit(1).Find(&customers).Error; err != nil {
		return err
	}
	family := "task"
	if row.Kind == "mj_refund" {
		family = "mj"
	}
	key := fmt.Sprintf("legacy:%s:%d", family, row.ReferenceId)
	var roots []BillingOperation
	if err := tx.Where("operation_key = ?", key).Limit(1).Find(&roots).Error; err != nil {
		return err
	}
	if len(roots) == 0 {
		root := BillingOperation{OperationKey: key, UserId: row.UserId, SiteId: row.SiteId, SiteOwnerUserId: row.SiteOwnerUserId,
			Kind: "earning_root", ReferenceId: row.ReferenceId, State: BillingSettled,
			EarningRootKey: key, EarningRiskFrozen: true, EarningReviewStatus: AdtyEarningNeedsReview}
		if len(customers) > 0 && customers[0].SiteId == row.SiteId {
			root.EarningRiskFlag = customers[0].RiskFlag
		}
		// An explicit historical conversion for this customer and original site
		// proves release. Other customers' reviews and aggregate positive rows do not.
		var chargeAt int64
		var original Task
		if err := tx.Select("id", "created_at", "submit_time").First(&original, row.ReferenceId).Error; err != nil {
			return err
		}
		chargeAt = original.SubmitTime
		if row.Kind == "task" {
			if chargeAt == 0 {
				chargeAt = original.CreatedAt
			}
		} else if chargeAt > 1e12 { // historical MJ submit times are sometimes milliseconds
			chargeAt /= 1000
		}
		if chargeAt > 0 {
			flag, released, err := releasedBillingEarningAuditTx(tx, row.SiteId, row.UserId, 0, chargeAt)
			if err != nil {
				return err
			}
			if released {
				root.EarningRiskFlag, root.EarningReviewStatus = flag, AdtyEarningOriginalReleased
			}
		}
		if err := tx.Create(&root).Error; err != nil {
			return err
		}
		roots = append(roots, root)
	}
	if roots[0].UserId != row.UserId || roots[0].SiteId != row.SiteId || roots[0].Kind != "earning_root" {
		return ErrBillingOperationConflict
	}
	row.EarningRootKey, row.EarningRiskFlag = key, roots[0].EarningRiskFlag
	row.EarningReviewStatus, row.EarningRiskFrozen = roots[0].EarningReviewStatus, true
	return nil
}

// Called while holding the customer lock, after wallet/token mutation. Finance
// can resolve a synthetic root while an adjustment was waiting for that lock,
// so its current decision is re-read before the event is committed.
func applyBillingEarningReviewTx(tx *gorm.DB, row *BillingOperation, event *AdtySiteEarningEvent) error {
	if row.EarningReviewStatus != "" {
		var root BillingOperation
		if err := lockForUpdate(tx).Where("operation_key = ?", row.EarningRootKey).First(&root).Error; err != nil {
			return err
		}
		row.EarningReviewStatus, event.ReviewStatus = root.EarningReviewStatus, root.EarningReviewStatus
		event.RiskReleased = event.ReviewStatus == AdtyEarningOriginalReleased
	} else if event.RiskFlag != "" && !event.RiskReleased {
		// Review(true) can precede a customer transfer. The immutable root's
		// released events retain that proof after the current customer is reset.
		var released int64
		if err := tx.Model(&AdtySiteEarningEvent{}).Where("root_operation_key = ? AND risk_released = ?", row.EarningRootKey, true).Count(&released).Error; err != nil {
			return err
		}
		event.RiskReleased = released > 0
		if !event.RiskReleased {
			_, approved, err := releasedBillingEarningAuditTx(tx, row.SiteId, row.UserId, row.EarningRiskReviewId, 0)
			if err != nil {
				return err
			}
			event.RiskReleased = approved
		}
	}
	// Do not update adty_sites inside the billing transaction (holding User ->
	// AdtySiteWallet locks): locking adty_sites here reverses the canonical
	// AdtySite -> User -> AdtySiteWallet lock order. Caller marks settle_hold_reason
	// post-commit via markAdtyEarningReviewHold, and settleAdtySite independently
	// checks unresolved AdtySiteEarningEvent rows.
	return nil
}

func markAdtyEarningReviewHold(siteId int) {
	if siteId <= 0 || DB == nil {
		return
	}
	_ = DB.Transaction(func(tx *gorm.DB) error {
		var site AdtySite
		if err := lockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			return err
		}
		var unresolved int64
		if err := tx.Model(&AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", siteId, AdtyEarningNeedsReview).Count(&unresolved).Error; err != nil {
			return err
		}
		if unresolved > 0 {
			return SetAdtySettlementHoldTx(tx, &site, AdtyHoldEarningReview, AdtyEarningReviewHoldReason)
		}
		return nil
	})
}

func releasedBillingEarningAuditTx(tx *gorm.DB, siteId, userId int, afterId, chargeAt int64) (string, bool, error) {
	var customers []AdtySiteCustomer
	if err := tx.Select("user_id", "risk_review_history").Where("user_id = ?", userId).Limit(1).Find(&customers).Error; err != nil {
		return "", false, err
	}
	if len(customers) == 0 {
		return "", false, nil
	}
	for _, rev := range customers[0].RiskReviewHistory {
		if rev.SiteId == siteId && rev.Seq > afterId && rev.CreatedAt >= chargeAt && rev.ConvertSkipped {
			return rev.RiskFlag, true, nil
		}
	}
	return "", false, nil
}
