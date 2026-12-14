package model

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// A plugin's upstream IDs are scoped to one channel account and user. The
// public task ID and billing operation remain independent for each submission.
func (t *Task) deliveryPlugin() string {
	if t == nil || t.Platform == constant.TaskPlatformMidjourney || t.PrivateData.ResultDiscarded || t.GetUpstreamTaskID() == "" {
		return ""
	}
	if plugin := t.TaskPluginSnapshot(); plugin != nil && plugin.Key != "" {
		return plugin.Key
	}
	return string(t.Platform)
}

// LockPluginDeliveryTx serializes the first delivery before any individual
// billing family or task row is locked. Keep account keys out of lock names.
func LockPluginDeliveryTx(tx *gorm.DB, task *Task) error {
	plugin := task.deliveryPlugin()
	if plugin == "" || tx.Dialector.Name() != "postgres" {
		return nil
	}
	lock := fmt.Sprintf("plugin:delivery:%d:%d:%s", task.UserId, task.ChannelId, task.GetUpstreamTaskID())
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lock).Error
}

func pluginJobRows(tx *gorm.DB, task *Task) *gorm.DB {
	return tx.Where("user_id = ? AND channel_id = ?", task.UserId, task.ChannelId).
		Where("COALESCE(NULLIF(private_data ->> 'upstream_task_id', ''), task_id) = ?", task.GetUpstreamTaskID())
}

func (t *Task) sharesPluginJob(row *Task) bool {
	return t.deliveryPlugin() == row.deliveryPlugin() && strings.TrimSpace(t.PrivateData.Key) == strings.TrimSpace(row.PrivateData.Key)
}

// InterruptedTaskUsage protects committed output until the hook owner or
// recovery publishes a final accounting decision.
const InterruptedTaskUsage = "completion usage extraction interrupted"

// Compare the same identity as sharesPluginJob before a bounded scan. Keep
// the outer row eligible for expiry when it has no matching delivery.
const sharedPluginTerminal = `EXISTS (SELECT 1 FROM tasks AS delivered
 WHERE delivered.user_id = tasks.user_id AND delivered.channel_id = tasks.channel_id
 AND delivered.id <> tasks.id AND delivered.status IN ('SUCCESS','FAILURE')
 AND delivered.platform <> ?
 AND COALESCE(delivered.private_data ->> 'result_discarded','false') NOT IN ('true','1')
 AND COALESCE(NULLIF(delivered.private_data ->> 'upstream_task_id',''), delivered.task_id)
   = COALESCE(NULLIF(tasks.private_data ->> 'upstream_task_id',''), tasks.task_id)
 AND COALESCE(NULLIF(delivered.private_data -> 'execution' -> 'task_plugin' ->> 'key',''), delivered.platform)
   = COALESCE(NULLIF(tasks.private_data -> 'execution' -> 'task_plugin' ->> 'key',''), tasks.platform)
 AND TRIM(COALESCE(delivered.private_data ->> 'key','')) = TRIM(COALESCE(tasks.private_data ->> 'key',''))`

func excludeBlockedPluginTimeouts(db *gorm.DB) *gorm.DB {
	return db.Where("platform = ? OR NOT "+sharedPluginTerminal+`
        AND (tasks.billing_initial_pending OR (delivered.billing_pending AND
            delivered.private_data -> 'completion_billing' ->> 'usage_extract_error' = ?)))`,
		constant.TaskPlatformMidjourney, constant.TaskPlatformMidjourney, InterruptedTaskUsage)
}

// DeadPluginDeliveries selects only unresolved initial charges with a known
// delivery. The caller rechecks both under the delivery and ledger locks.
func DeadPluginDeliveries(db *gorm.DB, limit int) ([]int64, error) {
	var ids []int64
	err := TaskWithoutBillingResolution(db.Model(&Task{})).
		Where("platform <> ? AND billing_initial_pending = ? AND status NOT IN ?", constant.TaskPlatformMidjourney, true, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Where("id IN (?)", db.Model(&BillingOperation{}).Select("reference_id").Where("kind = ? AND state = ?", "request", BillingDead)).
		Where(sharedPluginTerminal+` AND (NOT delivered.billing_pending OR
            COALESCE(delivered.private_data -> 'completion_billing' ->> 'usage_extract_error','') <> ?))`, constant.TaskPlatformMidjourney, InterruptedTaskUsage).Order("id").Limit(limit).Pluck("id", &ids).Error
	return ids, err
}

// FirstPluginDeliveryTx returns a committed sibling, never the caller. Hold
// LockPluginDeliveryTx when making a decision based on the absence of a row.
func FirstPluginDeliveryTx(tx *gorm.DB, task *Task) (*Task, error) {
	if task.deliveryPlugin() == "" {
		return nil, nil
	}
	var rows []*Task
	err := pluginJobRows(tx, task).Where("id <> ? AND status IN ?", task.ID, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Order("finish_time, id").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if task.sharesPluginJob(row) {
			return row, nil
		}
	}
	return nil, nil
}

// LockPluginPollRowsTx refreshes the poll snapshot under the delivery lock.
// Progress may have advanced during I/O. Only a committed terminal decision
// supersedes the result. Never lock account ledgers in this transaction.
func LockPluginPollRowsTx(tx *gorm.DB, task *Task) (*Task, []*Task, error) {
	if err := LockPluginDeliveryTx(tx, task); err != nil {
		return nil, nil, err
	}
	var current Task
	if err := lockForUpdate(tx).First(&current, task.ID).Error; err != nil {
		return nil, nil, err
	}
	if current.Status == TaskStatusSuccess || current.Status == TaskStatusFailure || current.BillingResolution.Data != nil || task.deliveryPlugin() == "" {
		return &current, nil, nil
	}
	if current.UserId != task.UserId || current.ChannelId != task.ChannelId || !task.sharesPluginJob(&current) || current.GetUpstreamTaskID() != task.GetUpstreamTaskID() {
		return nil, nil, ErrBillingOperationConflict
	}
	peers, err := LockPluginPeersTx(tx, &current)
	return &current, peers, err
}

// LockPluginPeersTx selects independent reservations ready for settlement.
// Callers already hold the job lock, before taking any billing family lock.
func LockPluginPeersTx(tx *gorm.DB, task *Task) ([]*Task, error) {
	if task.deliveryPlugin() == "" {
		return nil, nil
	}
	var rows []*Task
	query := TaskWithoutBillingResolution(pluginJobRows(tx, task)).
		Where("id <> ? AND status NOT IN ?", task.ID, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Where("billing_initial_pending = ? AND billing_pending = ?", false, false)
	if err := lockForUpdate(query).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var peers []*Task
	for _, row := range rows {
		if task.sharesPluginJob(row) && row.PrivateData.BillingReviewReason == "" {
			peers = append(peers, row)
		}
	}
	return peers, nil
}
