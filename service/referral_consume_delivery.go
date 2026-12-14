package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const failedTaskCommission = `{"failed_task":true}`

const referralPrincipalClock = "COALESCE(NULLIF(e.referral_clock_us,0), e.created_at * 1000000)"

// A task can reserve principal long before its terminal accounting commits.
// Zero means pending, a negative timestamp means failed, and a positive one
// identifies the earliest point at which this principal could earn commission.
func referralDeliveryTimeTx(tx *gorm.DB) (clause.Expr, error) {
	return billingDeliveryTimeTx(tx, referralPrincipalClock)
}

// principal is an expression owned by this package, never request input.
func billingDeliveryTimeTx(tx *gorm.DB, principal string) (clause.Expr, error) {
	hasOps, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil || !hasOps {
		return gorm.Expr(principal), err
	}
	ops := tx.Table("billing_operations AS op").
		Where("op.operation_key = e.operation_key AND op.user_id = e.user_id").
		Where("op.task_delivery_required OR op.kind IN ('task','mj_charge','mj_refund') OR (op.kind = 'request' AND (op.reference_id > 0 OR op.operation_key LIKE 'mj:%'))")
	hasTasks, err := model.AdtyTableExists(tx, &model.Task{})
	if err != nil {
		return clause.Expr{}, err
	}
	if hasTasks {
		// Historical rows carry the previous delivery gate's updated_at until
		// their first post-upgrade edit snapshots it in referral_finalized_at.
		const finalized = "COALESCE(NULLIF(t.referral_clock_us,0), COALESCE(NULLIF(t.referral_finalized_at,0), t.updated_at) * 1000000)"
		earned := "CASE WHEN " + finalized + " > " + principal + " THEN " + finalized + " ELSE " + principal + " END"
		ops = ops.Joins("LEFT JOIN tasks AS t ON t.id = op.reference_id AND t.user_id = op.user_id").
			Select("CASE WHEN t.billing_pending OR t.billing_initial_pending OR COALESCE(t.private_data->>'billing_review_reason','') <> '' THEN 0 WHEN t.status = ? THEN ("+earned+") WHEN t.status = ? THEN -("+earned+") ELSE 0 END", model.TaskStatusSuccess, model.TaskStatusFailure)
	} else {
		ops = ops.Select("0")
	}
	return gorm.Expr("COALESCE((?), "+principal+")", ops), nil
}

type deliveredReferralEvent struct {
	model.AdtyOperatingPrincipalEvent
	DeliveryAt int64
}

// Read delivery and principal in one statement: a concurrent final settlement
// either contributes both the cleared pending flag and its delta, or neither.
func referralDeliveredEventsTx(tx *gorm.DB, siteID, userID int, end int64, slot string) ([]deliveredReferralEvent, error) {
	delivery, err := referralDeliveryTimeTx(tx)
	if err != nil {
		return nil, err
	}
	var rows []deliveredReferralEvent
	q := model.AdtyLockForUpdate(tx).Table("adty_operating_principal_events AS e").
		Where("e.event_type = ? AND e.site_id = ? AND e.user_id = ? AND e.settled = ? AND e.created_at < ?", model.AdtyPrincipalEventTypeConsume, siteID, userID, false, end).
		Order("e.id ASC")
	if err := q.Select("e.*, ? AS delivery_at", delivery).Find(&rows).Error; err != nil {
		return nil, err
	}
	events := rows[:0]
	var failed []int64
	endUS := end * 1_000_000
	for _, row := range rows {
		switch {
		case row.DeliveryAt == 0 || row.DeliveryAt >= endUS || row.DeliveryAt <= -endUS:
			continue
		case row.DeliveryAt < 0:
			// A task charged by an older version may already have earned a
			// commission. Its refund still needs the normal recovery path.
			legacyRefund, err := failedTaskRefundHasPosting(tx, row.AdtyOperatingPrincipalEvent)
			if err != nil {
				return nil, err
			}
			if !legacyRefund {
				failed = append(failed, row.Id)
				continue
			}
		}
		events = append(events, row)
	}
	for start := 0; start < len(failed); start += 1000 {
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id IN ?", failed[start:min(start+1000, len(failed))]).
			Updates(map[string]any{"settled": true, "hour_slot": slot, "metadata": failedTaskCommission}).Error; err != nil {
			return nil, err
		}
	}
	return events, nil
}

func failedTaskRefundHasPosting(tx *gorm.DB, event model.AdtyOperatingPrincipalEvent) (bool, error) {
	if event.Direction != "refund" {
		return false, nil
	}
	linked := tx.Table("billing_operations AS spend_op").
		Joins("JOIN billing_operations AS refund_op ON refund_op.reference_id = spend_op.reference_id AND refund_op.user_id = spend_op.user_id").
		Where("refund_op.operation_key = ? AND spend_op.user_id = ?", event.OperationKey, event.UserId).
		Where("spend_op.kind IN ('request','task','mj_charge')").Select("spend_op.operation_key")
	var count int64
	err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
		Where("event_type = ? AND site_id = ? AND user_id = ? AND direction = 'spend' AND settled = ? AND COALESCE(metadata, '') <> ?", model.AdtyPrincipalEventTypeConsume, event.SiteId, event.UserId, true, failedTaskCommission).
		Where("operation_key IN (?)", linked).Count(&count).Error
	return count > 0, err
}
