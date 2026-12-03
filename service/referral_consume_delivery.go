package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const failedTaskCommission = `{"failed_task":true}`

// Read delivery and principal in one statement: a concurrent final settlement
// either contributes both the cleared pending flag and its delta, or neither.
// A historical window may only include a task finalized before its cutoff.
func referralDeliveredEventsTx(tx *gorm.DB, siteID, userID int, end int64, slot string) ([]model.AdtyOperatingPrincipalEvent, error) {
	q := model.AdtyLockForUpdate(tx).Table("adty_operating_principal_events AS e").
		Where("e.event_type = ? AND e.site_id = ? AND e.user_id = ? AND e.settled = ? AND e.created_at < ?", model.AdtyPrincipalEventTypeConsume, siteID, userID, false, end).
		Order("e.id ASC")
	hasOps, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil {
		return nil, err
	}
	var events []model.AdtyOperatingPrincipalEvent
	if !hasOps {
		err := q.Find(&events).Error
		return events, err
	}
	ops := tx.Table("billing_operations AS op").
		Where("op.operation_key = e.operation_key AND op.user_id = e.user_id").
		Where("op.task_delivery_required OR op.kind IN ('task','mj_charge','mj_refund') OR (op.kind = 'request' AND (op.reference_id > 0 OR op.operation_key LIKE 'mj:%'))")
	hasTasks, err := model.AdtyTableExists(tx, &model.Task{})
	if err != nil {
		return nil, err
	}
	if !hasTasks {
		err := q.Where("NOT EXISTS (?)", ops.Select("1")).Find(&events).Error
		return events, err
	}
	ops = ops.Joins("LEFT JOIN tasks AS t ON t.id = op.reference_id AND t.user_id = op.user_id").
		Select("CASE WHEN t.updated_at < ? AND NOT t.billing_pending AND NOT t.billing_initial_pending AND t.status IN (?, ?) THEN t.status ELSE 'pending' END", end, model.TaskStatusSuccess, model.TaskStatusFailure)
	var rows []struct {
		model.AdtyOperatingPrincipalEvent
		Delivery string
	}
	if err := q.Select("e.*, COALESCE((?), '') AS delivery", ops).Find(&rows).Error; err != nil {
		return nil, err
	}
	var failed []int64
	for _, row := range rows {
		switch row.Delivery {
		case "pending":
			continue
		case model.TaskStatusFailure:
			// A task charged by an older version may already have earned a
			// commission. Its refund still needs the normal recovery path.
			legacyRefund := false
			if row.Direction == "refund" {
				linked := tx.Table("billing_operations AS spend_op").
					Joins("JOIN billing_operations AS refund_op ON refund_op.reference_id = spend_op.reference_id AND refund_op.user_id = spend_op.user_id").
					Where("refund_op.operation_key = ? AND spend_op.user_id = ?", row.OperationKey, userID).
					Where("spend_op.kind IN ('request','task','mj_charge')").Select("spend_op.operation_key")
				var count int64
				if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).
					Where("event_type = ? AND site_id = ? AND user_id = ? AND direction = 'spend' AND settled = ? AND COALESCE(metadata, '') <> ?", model.AdtyPrincipalEventTypeConsume, siteID, userID, true, failedTaskCommission).
					Where("operation_key IN (?)", linked).Count(&count).Error; err != nil {
					return nil, err
				}
				legacyRefund = count > 0
			}
			if !legacyRefund {
				failed = append(failed, row.Id)
				continue
			}
		}
		events = append(events, row.AdtyOperatingPrincipalEvent)
	}
	for start := 0; start < len(failed); start += 1000 {
		if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id IN ?", failed[start:min(start+1000, len(failed))]).
			Updates(map[string]any{"settled": true, "hour_slot": slot, "metadata": failedTaskCommission}).Error; err != nil {
			return nil, err
		}
	}
	return events, nil
}
