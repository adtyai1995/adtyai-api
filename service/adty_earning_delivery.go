package service

import (
	"slices"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type adtyEarningDeliveryRow struct {
	model.AdtySiteEarningEvent
	DeliveryAt int64 `gorm:"column:delivery_at"`
}

// A failed task may refund earlier delivered stream charges as well as charges
// which never earned. Retain the immutable raw amount and identify only the
// never-earned portion; estimates and posting must make the same decision.
func adtyFailedEarningRefundTx(tx *gorm.DB, event model.AdtySiteEarningEvent) (model.AdtySiteEarningEvent, bool, error) {
	sources, err := adtyPartnerRefundSourcesTx(tx, event)
	if err != nil || len(sources) == 0 {
		return event, false, err
	}
	delivery, err := billingDeliveryTimeTx(tx, "e.created_at * 1000000")
	if err != nil {
		return event, false, err
	}
	var unearned, excluded int64
	for _, source := range sources {
		quota := source.Quota - source.ExternalOverlapQuota
		excludedQuota := source.ExcludedQuota - source.ExternalOverlapExcludedQuota
		if quota == 0 {
			continue
		}
		var rows []adtyEarningDeliveryRow
		if err := tx.Table("adty_site_earning_events AS e").Select("e.*, ? AS delivery_at", delivery).
			Where("operation_key = ? AND site_id = ? AND user_id = ? AND quota > 0", source.OperationKey, event.SiteId, event.UserId).
			Limit(1).Find(&rows).Error; err != nil {
			return event, false, err
		}
		if len(rows) != 1 || rows[0].ReviewStatus == model.AdtyEarningNeedsReview {
			return event, false, nil
		}
		original := rows[0]
		if original.CreatedAt > event.CreatedAt || original.SiteOwnerUserId != event.SiteOwnerUserId || source.Quota > int64(original.Quota) {
			return event, false, model.ErrBillingOperationConflict
		}
		switch {
		case model.AdtyEarningIsSkipped(original.ReviewStatus), !original.Projected && original.DeliveryAt < 0:
			unearned += quota
			excluded += excludedQuota
		case original.Projected, original.DeliveryAt > 0:
		default:
			return event, false, nil
		}
	}
	facts := event.PartnerAccounting.Data
	if facts == nil {
		facts = &model.AdtyPartnerEventAccounting{Version: 1}
	} else {
		copy := *facts
		facts = &copy
	}
	facts.SourcesKnown, facts.Sources = true, sources
	facts.UnearnedQuota, facts.UnearnedExcludedQuota = unearned, excluded
	event.PartnerAccounting.Data = facts
	if unearned+facts.ExternalOverlapQuota == -int64(event.Quota) {
		event.ReviewStatus = model.AdtyEarningTaskUnearned
		facts.Settled = true
	}
	return event, true, nil
}

// Estimates share the terminal delivery clock with posting, without locks or
// writes. Failed-task refunds remain visible only when their original earned.
func adtyDeliveredEstimateEvents(tx *gorm.DB, rows []adtyEarningDeliveryRow) ([]model.AdtySiteEarningEvent, error) {
	result := make([]model.AdtySiteEarningEvent, 0, len(rows))
	for _, row := range rows {
		event := row.AdtySiteEarningEvent
		if model.AdtyEarningIsSkipped(event.ReviewStatus) {
			continue
		}
		if row.DeliveryAt > 0 {
			result = append(result, event)
			continue
		}
		if row.DeliveryAt == 0 || event.Quota >= 0 {
			continue
		}
		classified, ready, err := adtyFailedEarningRefundTx(tx, event)
		if err != nil {
			return nil, err
		}
		if ready && !model.AdtyEarningIsSkipped(classified.ReviewStatus) {
			result = append(result, classified)
		}
	}
	return result, nil
}

// Delivery and earning facts share one statement snapshot. The caller holds
// the site and wallet locks; do not acquire Task locks in the reverse order.
func adtyReadyEarningEventsTx(tx *gorm.DB, siteID int, end int64, onlyKeys []string) ([]model.AdtySiteEarningEvent, error) {
	delivery, err := billingDeliveryTimeTx(tx, "e.created_at * 1000000")
	if err != nil {
		return nil, err
	}
	q := model.AdtyLockForUpdate(tx).Table("adty_site_earning_events AS e").
		Select("e.*, ? AS delivery_at", delivery).
		Where("e.site_id = ? AND e.projected = ? AND e.created_at < ? AND (e.review_status <> ? OR e.review_status IS NULL)", siteID, false, end, model.AdtyEarningNeedsReview).
		Order("e.created_at ASC, e.operation_key ASC")
	if len(onlyKeys) > 0 {
		q = q.Where("e.operation_key IN ?", onlyKeys)
	}
	var rows []adtyEarningDeliveryRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	endUS := end * 1_000_000
	ready := make([]model.AdtySiteEarningEvent, 0, len(rows))
	var unearned []string
	for _, row := range rows {
		event := row.AdtySiteEarningEvent
		if model.AdtyEarningIsSkipped(event.ReviewStatus) || row.DeliveryAt > 0 && row.DeliveryAt < endUS {
			ready = append(ready, event)
			continue
		}
		failed := row.DeliveryAt < 0 && row.DeliveryAt > -endUS
		if event.Quota >= 0 {
			if failed {
				event.ReviewStatus = model.AdtyEarningTaskUnearned
				unearned = append(unearned, event.OperationKey)
				ready = append(ready, event)
			}
			continue
		}
		if !failed {
			continue
		}
		classified, canProject, err := adtyFailedEarningRefundTx(tx, event)
		if err != nil {
			return nil, err
		}
		if canProject {
			if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("operation_key = ? AND projected = ?", event.OperationKey, false).
				Updates(map[string]any{"review_status": classified.ReviewStatus, "partner_accounting": classified.PartnerAccounting}).Error; err != nil {
				return nil, err
			}
			ready = append(ready, classified)
		}
	}
	for chunk := range slices.Chunk(unearned, 500) {
		if err := tx.Model(&model.AdtySiteEarningEvent{}).Where("operation_key IN ? AND projected = ?", chunk, false).
			Update("review_status", model.AdtyEarningTaskUnearned).Error; err != nil {
			return nil, err
		}
	}
	return ready, nil
}
