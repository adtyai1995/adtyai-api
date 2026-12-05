package service

import (
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func ReviewAdtySiteEarningRootWithAuditForActor(operationKey string, adminId, actorRole int, denyAdminTarget bool, decision, reason string) (string, bool, error) {
	if actorRole != common.RoleRootUser || denyAdminTarget {
		return "", false, model.ErrUserQuotaPermission
	}
	if adminId <= 0 || strings.TrimSpace(reason) == "" ||
		(decision != model.AdtyEarningOriginalReleased && decision != model.AdtyEarningOriginalSkipped) {
		return "", false, common.NewMessage("Invalid parameters")
	}
	var event model.AdtySiteEarningEvent
	if err := model.DB.Where("operation_key = ?", operationKey).First(&event).Error; err != nil {
		return "", false, err
	}
	var keys []string
	var auditEvent *model.AuditLog
	replayed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if actorRole > 0 || denyAdminTarget {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id").First(&site, event.SiteId).Error; err != nil {
				return err
			}
			if site.OwnerUserId > 0 {
				var owner model.User
				if err := model.AdtyLockForUpdate(tx).Select("id", "role").First(&owner, site.OwnerUserId).Error; err != nil {
					return err
				}
				if adminId > 0 && adminId == owner.Id {
					return model.ErrUserQuotaPermission
				}
				if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= owner.Role {
					return model.ErrUserQuotaPermission
				}
				if denyAdminTarget && owner.Role >= common.RoleAdminUser {
					return model.ErrAdminTargetSessionRequired
				}
			}
		}
		var customers []model.AdtySiteCustomer
		if err := model.AdtyLockForUpdate(tx).Where("user_id = ?", event.UserId).Limit(1).Find(&customers).Error; err != nil {
			return err
		}
		var root model.BillingOperation
		if err := model.AdtyLockForUpdate(tx).Where("operation_key = ? AND kind = ? AND user_id = ? AND site_id = ?",
			event.RootOperationKey, "earning_root", event.UserId, event.SiteId).First(&root).Error; err != nil {
			return err
		}
		if root.EarningReviewStatus != model.AdtyEarningNeedsReview && root.EarningReviewStatus != decision {
			return model.ErrBillingOperationConflict
		}
		if root.EarningReviewStatus == model.AdtyEarningNeedsReview {
			if err := tx.Model(&root).Update("earning_review_status", decision).Error; err != nil {
				return err
			}
			var auditErr error
			auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, event.SiteId, "earning_review", adminId,
				map[string]any{"root_operation_key": root.OperationKey, "status": model.AdtyEarningNeedsReview},
				map[string]any{"operation_key": operationKey, "root_operation_key": root.OperationKey, "original_charge": decision}, strings.TrimSpace(reason))
			if auditErr != nil {
				return auditErr
			}
		} else {
			replayed = true
		}
		if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("root_operation_key = ? AND review_status = ?", root.OperationKey, model.AdtyEarningNeedsReview).
			Updates(map[string]any{"review_status": decision, "risk_released": decision == model.AdtyEarningOriginalReleased}).Error; err != nil {
			return err
		}
		return tx.Model(&model.AdtySiteEarningEvent{}).Where("root_operation_key = ? AND projected = ?", root.OperationKey, false).Pluck("operation_key", &keys).Error
	})
	if err != nil {
		return "", false, err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	// Clear the earning-review hold once no unresolved needs_review rows remain,
	// then reconcile any deferred partner referral payouts owed to this site and
	// run Step 1 hourly settlement per Asia/Shanghai hour slot so site earnings and
	// partner 5% referral commission settle atomically without cross-hour skew.
	nowUnix := time.Now().Unix()
	clearedHold, err := clearAdtyEarningReviewHold(event.SiteId)
	if err != nil {
		return eventID, replayed, err
	}
	if clearedHold || len(keys) > 0 {
		unlock, lockErr := acquireAdtyHourlySettlementLock()
		if lockErr != nil {
			return eventID, replayed, lockErr
		}
		defer unlock()
	}
	if clearedHold {
		if _, recErr := reconcileDeferredPartnerHoursForReferrerLocked(event.SiteId, nowUnix); recErr != nil {
			common.SysError(common.LogText("earning review deferred partner reconciliation failed site=%d: %s", event.SiteId, recErr.Error()))
		}
	}
	if len(keys) > 0 {
		var maxCreatedAt int64
		if err := model.DB.Model(&model.AdtySiteEarningEvent{}).
			Where("operation_key IN ?", keys).
			Select("COALESCE(MAX(created_at), 0)").
			Scan(&maxCreatedAt).Error; err != nil {
			return eventID, replayed, err
		}
		maxCutoff := max(maxCreatedAt, event.CreatedAt)
		if maxCutoff <= 0 {
			maxCutoff = nowUnix
		}
		var createdAts []int64
		if err := model.DB.Model(&model.AdtySiteEarningEvent{}).
			Where("site_id = ? AND projected = ? AND created_at <= ? AND (review_status <> ? OR review_status IS NULL)",
				event.SiteId, false, maxCutoff, model.AdtyEarningNeedsReview).
			Pluck("created_at", &createdAts).Error; err != nil {
			return eventID, replayed, err
		}
		loc := model.AdtyBusinessLocation(nil)
		nowLoc := time.Unix(nowUnix, 0).In(loc)
		currentHourStart := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day(), nowLoc.Hour(), 0, 0, 0, loc).Unix()
		slotMaxCreated := make(map[int64]int64)
		for _, ts := range createdAts {
			if ts <= 0 {
				ts = maxCutoff
			}
			tLoc := time.Unix(ts, 0).In(loc)
			slotStart := time.Date(tLoc.Year(), tLoc.Month(), tLoc.Day(), tLoc.Hour(), 0, 0, 0, loc).Unix()
			if prev, ok := slotMaxCreated[slotStart]; !ok || ts > prev {
				slotMaxCreated[slotStart] = ts
			}
		}
		slotStarts := make([]int64, 0, len(slotMaxCreated))
		for s := range slotMaxCreated {
			slotStarts = append(slotStarts, s)
		}
		slices.Sort(slotStarts)
		for _, slotStart := range slotStarts {
			hourSlot := time.Unix(slotStart, 0).In(loc).Format("2006-01-02T15")
			windowEnd := slotStart + 3600
			if slotStart >= currentHourStart {
				windowEnd = slotMaxCreated[slotStart] + 1
			}
			if _, err := settleAdtySiteHourStep1(event.SiteId, hourSlot, windowEnd, nowUnix); err != nil {
				return eventID, replayed, err
			}
		}
	}
	if clearedHold {
		if dailyErr := settlePendingAdtySiteEarningDailies(event.SiteId, time.Unix(nowUnix, 0)); dailyErr != nil {
			common.SysError(common.LogText("earning review pending daily settlement failed site=%d: %s", event.SiteId, dailyErr.Error()))
		}
	}
	return eventID, replayed, nil
}

func clearAdtyEarningReviewHold(siteId int) (bool, error) {
	cleared := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", siteId).First(&site).Error; err != nil {
			return err
		}
		var unresolved int64
		if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("site_id = ? AND review_status = ?", siteId, model.AdtyEarningNeedsReview).Count(&unresolved).Error; err != nil {
			return err
		}
		if unresolved == 0 {
			if site.SettleHoldReason == model.AdtyEarningReviewHoldReason {
				if err := tx.Model(&site).Update("settle_hold_reason", "").Error; err != nil {
					return err
				}
				cleared = true
			} else if strings.TrimSpace(site.SettleHoldReason) == "" {
				// Even if ResumeAdtySiteSettlement previously cleared another hold reason
				// (e.g. operating_shortfall) while needs_review items remained, resolving
				// the final review item unblocks deferred partner payouts and must reconcile.
				cleared = true
			}
		}
		return nil
	})
	return cleared, err
}
