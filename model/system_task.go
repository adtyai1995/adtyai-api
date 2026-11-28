package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SystemTaskStatus string

const (
	SystemTaskStatusPending   SystemTaskStatus = "pending"
	SystemTaskStatusRunning   SystemTaskStatus = "running"
	SystemTaskStatusSucceeded SystemTaskStatus = "succeeded"
	SystemTaskStatusFailed    SystemTaskStatus = "failed"
	SystemTaskStatusCancelled SystemTaskStatus = "cancelled"

	SystemTaskTypeLogCleanup     = "log_cleanup"
	SystemTaskTypeChannelTest    = "channel_test"
	SystemTaskTypeModelUpdate    = "model_update"
	SystemTaskTypeMidjourneyPoll = "midjourney_poll"
	SystemTaskTypeAsyncTaskPoll  = "async_task_poll"
	SystemTaskTypeAuditDelivery  = "audit_delivery"
	SystemTaskTypeDataRetention  = "data_retention_cleanup"
)

var (
	ErrSystemTaskLockLost       = errors.New("system task lock lost")
	ErrSystemTaskCancelConflict = common.NewMessage("System task cancel state conflict")
)

type SystemTask struct {
	ID              int64            `json:"id" gorm:"primary_key"`
	TaskID          string           `json:"task_id" gorm:"type:varchar(64);uniqueIndex"`
	Type            string           `json:"type" gorm:"type:varchar(64);index"`
	Status          SystemTaskStatus `json:"status" gorm:"type:varchar(32);index"`
	ActiveKey       *string          `json:"active_key,omitempty" gorm:"type:varchar(64);uniqueIndex"`
	Payload         string           `json:"payload" gorm:"type:text"`
	State           string           `json:"state" gorm:"type:text"`
	Result          string           `json:"result" gorm:"type:text"`
	Error           string           `json:"error" gorm:"type:text"`
	LockedBy        string           `json:"locked_by" gorm:"type:varchar(128);index"`
	CancelRequested bool             `json:"cancel_requested"`
	CreatedAt       int64            `json:"created_at" gorm:"bigint;index"`
	UpdatedAt       int64            `json:"updated_at" gorm:"bigint;index"`
}

type SystemTaskLock struct {
	Type        string `json:"type" gorm:"type:varchar(64);primaryKey"`
	TaskID      string `json:"task_id" gorm:"type:varchar(64);index"`
	LockedBy    string `json:"locked_by" gorm:"type:varchar(128);index"`
	LockedUntil int64  `json:"locked_until" gorm:"bigint;index"`
	UpdatedAt   int64  `json:"updated_at" gorm:"bigint;index"`
}

type SystemTaskResponse struct {
	ID              int64            `json:"id"`
	TaskID          string           `json:"task_id"`
	Type            string           `json:"type"`
	Status          SystemTaskStatus `json:"status"`
	ActiveKey       *string          `json:"active_key,omitempty"`
	Payload         any              `json:"payload"`
	State           any              `json:"state"`
	Result          any              `json:"result"`
	Error           string           `json:"error"`
	LockedBy        string           `json:"locked_by"`
	CancelRequested bool             `json:"cancel_requested"`
	CreatedAt       int64            `json:"created_at"`
	UpdatedAt       int64            `json:"updated_at"`
}

func (task *SystemTask) BeforeCreate(_ *gorm.DB) error {
	now := common.GetTimestamp()
	if task.CreatedAt == 0 {
		task.CreatedAt = now
	}
	if task.UpdatedAt == 0 {
		task.UpdatedAt = now
	}
	return nil
}

func (lock *SystemTaskLock) BeforeCreate(_ *gorm.DB) error {
	if lock.UpdatedAt == 0 {
		lock.UpdatedAt = common.GetTimestamp()
	}
	return nil
}

func GenerateSystemTaskID() (string, error) {
	key, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return "", err
	}
	return "systask_" + key, nil
}

func CreateSystemTask(taskType string, payload any, state any) (*SystemTask, error) {
	taskID, err := GenerateSystemTaskID()
	if err != nil {
		return nil, err
	}
	payloadText, err := marshalSystemTaskJSON(payload)
	if err != nil {
		return nil, err
	}
	stateText, err := marshalSystemTaskJSON(state)
	if err != nil {
		return nil, err
	}

	task := &SystemTask{
		TaskID:    taskID,
		Type:      taskType,
		Status:    SystemTaskStatusPending,
		ActiveKey: &taskType,
		Payload:   payloadText,
		State:     stateText,
	}

	if err := DB.Create(task).Error; err != nil {
		return nil, err
	}
	return task, nil
}

// RequestSystemTaskCancel stops a pending task immediately and asks a running
// task to stop before the next delete batch. A finished task is unchanged.
func RequestSystemTaskCancel(taskID string) (*SystemTask, error) {
	if taskID == "" {
		return nil, gorm.ErrRecordNotFound
	}
	for range 5 {
		var task SystemTask
		if err := DB.Where("task_id = ?", taskID).First(&task).Error; err != nil {
			return nil, err
		}
		now := common.GetTimestamp()
		switch task.Status {
		case SystemTaskStatusSucceeded, SystemTaskStatusFailed, SystemTaskStatusCancelled:
			return &task, nil
		case SystemTaskStatusPending:
			result := DB.Model(&SystemTask{}).
				Where("task_id = ? AND status = ?", taskID, SystemTaskStatusPending).
				Updates(map[string]any{
					"status":           SystemTaskStatusCancelled,
					"active_key":       nil,
					"cancel_requested": true,
					"error":            "cancelled",
					"updated_at":       now,
				})
			if result.Error != nil {
				return nil, result.Error
			}
			if result.RowsAffected > 0 {
				return GetSystemTaskByTaskID(taskID)
			}
		case SystemTaskStatusRunning:
			if task.CancelRequested {
				return &task, nil
			}
			result := DB.Model(&SystemTask{}).
				Where("task_id = ? AND status = ?", taskID, SystemTaskStatusRunning).
				Updates(map[string]any{
					"cancel_requested": true,
					"updated_at":       now,
				})
			if result.Error != nil {
				return nil, result.Error
			}
			if result.RowsAffected > 0 {
				return GetSystemTaskByTaskID(taskID)
			}
		default:
			return nil, gorm.ErrRecordNotFound
		}
	}
	task, err := GetSystemTaskByTaskID(taskID)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, gorm.ErrRecordNotFound
	}
	switch task.Status {
	case SystemTaskStatusSucceeded, SystemTaskStatusFailed, SystemTaskStatusCancelled:
		return task, nil
	case SystemTaskStatusRunning:
		if task.CancelRequested {
			return task, nil
		}
	}
	return nil, ErrSystemTaskCancelConflict
}

func SystemTaskCancelRequested(taskID string) (bool, error) {
	var task SystemTask
	err := DB.Select("cancel_requested").Where("task_id = ?", taskID).First(&task).Error
	if err != nil {
		return false, err
	}
	return task.CancelRequested, nil
}

func GetSystemTaskByTaskID(taskID string) (*SystemTask, error) {
	var task SystemTask
	if err := DB.Where("task_id = ?", taskID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &task, nil
}

func GetActiveSystemTask(taskType string) (*SystemTask, error) {
	var task SystemTask
	err := DB.Where("type = ? AND status IN ?", taskType, activeSystemTaskStatuses()).
		Order("id desc").
		First(&task).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &task, nil
}

func FindEarliestPendingSystemTasks(taskTypes []string) (map[string]*SystemTask, error) {
	tasksByType := map[string]*SystemTask{}
	if len(taskTypes) == 0 {
		return tasksByType, nil
	}

	subQuery := DB.Model(&SystemTask{}).
		Select("MIN(id)").
		Where("type IN ? AND status = ?", taskTypes, SystemTaskStatusPending).
		Group("type")
	var tasks []*SystemTask
	if err := DB.Where("id IN (?)", subQuery).Find(&tasks).Error; err != nil {
		return nil, err
	}
	for _, task := range tasks {
		tasksByType[task.Type] = task
	}
	return tasksByType, nil
}

type SystemTaskFilter struct {
	Scope  string           `form:"scope" binding:"omitempty,oneof=active history"`
	Type   string           `form:"type" binding:"max=64"`
	Status SystemTaskStatus `form:"status" binding:"omitempty,oneof=pending running succeeded failed cancelled"`
}

func (filter SystemTaskFilter) query() *gorm.DB {
	query := DB.Model(&SystemTask{})
	switch filter.Scope {
	case "active":
		query = query.Where("status IN ?", activeSystemTaskStatuses())
	case "history":
		query = query.Where("status IN ?", []SystemTaskStatus{SystemTaskStatusSucceeded, SystemTaskStatusFailed, SystemTaskStatusCancelled})
	}
	if filter.Type != "" {
		query = query.Where("type = ?", filter.Type)
	}
	if filter.Status != "" {
		query = query.Where("status = ?", filter.Status)
	}
	return query
}

func ListSystemTasks(filter SystemTaskFilter, offset, limit int) ([]*SystemTask, int64, error) {
	if limit <= 0 {
		limit = 20
	}
	query := filter.query()
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var tasks []*SystemTask
	err := query.Order("id desc").Offset(max(0, offset)).Limit(min(limit, 100)).Find(&tasks).Error
	return tasks, total, err
}

// DeleteSystemTaskHistory preserves the latest row of every type because the
// scheduler uses it to determine when the next run is due. Active rows and rows
// created after this cleanup's snapshot are never removed.
func DeleteSystemTaskHistory(filter SystemTaskFilter) (int64, error) {
	var latestIDs []int64
	if err := DB.Model(&SystemTask{}).Select("MAX(id)").Group("type").Pluck("MAX(id)", &latestIDs).Error; err != nil {
		return 0, err
	}
	if len(latestIDs) == 0 {
		return 0, nil
	}
	var newestID int64
	for _, id := range latestIDs {
		newestID = max(newestID, id)
	}
	filter.Scope = "history"
	result := filter.query().Where("id < ? AND id NOT IN ?", newestID, latestIDs).Delete(&SystemTask{})
	return result.RowsAffected, result.Error
}

// GetLatestSystemTask returns the most recent task row of the given type
// (any status) so the scheduler can decide whether enough time has elapsed
// since the last run. Returns (nil, nil) when no row exists.
func GetLatestSystemTask(taskType string) (*SystemTask, error) {
	var task SystemTask
	err := DB.Where("type = ?", taskType).Order("id desc").First(&task).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &task, nil
}

func GetLatestSystemTasks(taskTypes []string) (map[string]*SystemTask, error) {
	tasksByType := map[string]*SystemTask{}
	if len(taskTypes) == 0 {
		return tasksByType, nil
	}

	subQuery := DB.Model(&SystemTask{}).
		Select("MAX(id)").
		Where("type IN ?", taskTypes).
		Group("type")
	var tasks []*SystemTask
	if err := DB.Where("id IN (?)", subQuery).Find(&tasks).Error; err != nil {
		return nil, err
	}
	for _, task := range tasks {
		tasksByType[task.Type] = task
	}
	return tasksByType, nil
}

func ClaimSystemTask(id int64, taskType string, runnerID string, lockUntil int64) (*SystemTask, bool, error) {
	now := common.GetTimestamp()
	var claimedTask *SystemTask
	claimed := false

	err := DB.Transaction(func(tx *gorm.DB) error {
		// Acquire/lock the per-type lease row first in canonical order: SystemTaskLock -> SystemTask.
		seed := SystemTaskLock{
			Type:        taskType,
			TaskID:      "",
			LockedBy:    "",
			LockedUntil: 0,
			UpdatedAt:   now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "type"}},
			DoNothing: true,
		}).Create(&seed).Error; err != nil {
			return err
		}

		var existingLock SystemTaskLock
		if err := lockForUpdate(tx).Where("type = ?", taskType).First(&existingLock).Error; err != nil {
			return err
		}
		if existingLock.LockedUntil >= now && existingLock.TaskID != "" {
			return nil
		}

		var task SystemTask
		if err := lockForUpdate(tx).Where("id = ? AND type = ? AND status = ? AND cancel_requested = ?", id, taskType, SystemTaskStatusPending, false).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		if existingLock.TaskID != "" && existingLock.TaskID != task.TaskID {
			if err := markSystemTaskLeaseExpiredTx(tx, existingLock.TaskID, existingLock.LockedBy, now); err != nil {
				return err
			}
		}

		if err := tx.Model(&SystemTaskLock{}).
			Where("type = ?", taskType).
			Updates(map[string]any{
				"task_id":      task.TaskID,
				"locked_by":    runnerID,
				"locked_until": lockUntil,
				"updated_at":   now,
			}).Error; err != nil {
			return err
		}

		res := tx.Model(&SystemTask{}).
			Where("id = ? AND type = ? AND status = ? AND cancel_requested = ?", id, taskType, SystemTaskStatusPending, false).
			Updates(map[string]any{
				"status":     SystemTaskStatusRunning,
				"locked_by":  runnerID,
				"updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		task.Status = SystemTaskStatusRunning
		task.LockedBy = runnerID
		task.UpdatedAt = now
		claimedTask = &task
		claimed = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return claimedTask, claimed, nil
}

func UpdateSystemTaskState(taskID string, lockedBy string, state any) error {
	stateText, err := marshalSystemTaskJSON(state)
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	result := DB.Model(&SystemTask{}).
		Where("task_id = ? AND status = ? AND locked_by = ?", taskID, SystemTaskStatusRunning, lockedBy).
		Where("EXISTS (SELECT 1 FROM system_task_locks WHERE system_task_locks.task_id = system_tasks.task_id AND system_task_locks.locked_by = ? AND system_task_locks.locked_until >= ?)", lockedBy, now).
		Updates(map[string]any{
			"state":      stateText,
			"updated_at": now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return nil
	}
	// MySQL counts changed rows, not matched rows. A no-op persist of the same
	// state in the same second therefore returns RowsAffected == 0 even while
	// the lease is still held. Confirm the lock before treating this as loss.
	// Reuse `now` from the UPDATE so a clock tick cannot reintroduce false
	// lock-loss; a lease that expires during the write is caught by the next heartbeat.
	var held int64
	err = DB.Model(&SystemTask{}).
		Where("task_id = ? AND status = ? AND locked_by = ?", taskID, SystemTaskStatusRunning, lockedBy).
		Where("EXISTS (SELECT 1 FROM system_task_locks WHERE system_task_locks.task_id = system_tasks.task_id AND system_task_locks.locked_by = ? AND system_task_locks.locked_until >= ?)", lockedBy, now).
		Count(&held).Error
	if err != nil {
		return err
	}
	if held == 0 {
		return ErrSystemTaskLockLost
	}
	return nil
}

func RenewSystemTaskLock(taskID string, lockedBy string, lockUntil int64) error {
	return renewSystemTaskLockAt(taskID, lockedBy, common.GetTimestamp(), lockUntil)
}

func renewSystemTaskLockAt(taskID string, lockedBy string, now int64, lockUntil int64) error {
	result := DB.Model(&SystemTaskLock{}).
		Where("task_id = ? AND locked_by = ? AND locked_until >= ?", taskID, lockedBy, now).
		Where("EXISTS (SELECT 1 FROM system_tasks WHERE system_tasks.task_id = system_task_locks.task_id AND system_tasks.status = ? AND system_tasks.locked_by = ?)", SystemTaskStatusRunning, lockedBy).
		Updates(map[string]any{
			"locked_until": lockUntil,
			"updated_at":   now,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrSystemTaskLockLost
	}
	return nil
}

func markSystemTaskLeaseExpiredTx(tx *gorm.DB, taskID string, lockedBy string, now int64) error {
	query := tx.Model(&SystemTask{}).
		Where("task_id = ? AND status = ?", taskID, SystemTaskStatusRunning)
	if lockedBy != "" {
		query = query.Where("locked_by = ?", lockedBy)
	}
	result := query.
		Where("NOT EXISTS (SELECT 1 FROM system_task_locks WHERE system_task_locks.type = system_tasks.type AND system_task_locks.task_id = system_tasks.task_id AND system_task_locks.locked_by = system_tasks.locked_by AND system_task_locks.locked_until >= ?)", now).
		Updates(map[string]any{
			"status":     SystemTaskStatusFailed,
			"active_key": nil,
			"error":      "task lease expired",
			"updated_at": now,
		})
	return result.Error
}

func markSystemTaskLeaseExpiredAt(taskID string, lockedBy string, now int64) error {
	return markSystemTaskLeaseExpiredTx(DB, taskID, lockedBy, now)
}

func ExpireStaleSystemTaskLocks(now int64) error {
	var locks []*SystemTaskLock
	if err := DB.Where("locked_until < ? AND task_id <> ''", now).Order("locked_until ASC").Limit(1000).Find(&locks).Error; err != nil {
		return err
	}
	for _, lock := range locks {
		if err := DB.Transaction(func(tx *gorm.DB) error {
			var locked SystemTaskLock
			if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until < ?", lock.Type, lock.TaskID, lock.LockedBy, now).First(&locked).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if err := markSystemTaskLeaseExpiredTx(tx, locked.TaskID, locked.LockedBy, now); err != nil {
				return err
			}
			return tx.Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until < ?", locked.Type, locked.TaskID, locked.LockedBy, now).
				Delete(&SystemTaskLock{}).Error
		}); err != nil {
			return err
		}
	}
	// Sweep orphaned running tasks that have no active lease row at all and have
	// gone stale beyond the lease window (prevents permanent active_key deadlock).
	const orphanRunningGraceSeconds = 120
	if err := DB.Model(&SystemTask{}).
		Where("status = ? AND updated_at < ?", SystemTaskStatusRunning, now-orphanRunningGraceSeconds).
		Where("NOT EXISTS (SELECT 1 FROM system_task_locks WHERE system_task_locks.type = system_tasks.type AND system_task_locks.task_id = system_tasks.task_id AND system_task_locks.locked_until >= ?)", now).
		Updates(map[string]any{
			"status":     SystemTaskStatusFailed,
			"active_key": nil,
			"error":      "task lease expired (orphaned running state)",
			"updated_at": now,
		}).Error; err != nil {
		return err
	}
	return nil
}

func ReleaseSystemTaskLock(taskID string, lockedBy string) error {
	result := DB.Where("task_id = ? AND locked_by = ?", taskID, lockedBy).Delete(&SystemTaskLock{})
	return result.Error
}

// RequeueSystemTaskOnShutdown releases a running task's lease and returns it to
// pending state during graceful process shutdown so another master can resume it
// immediately instead of waiting for lease expiry.
func RequeueSystemTaskOnShutdown(taskID string, lockedBy string) error {
	if taskID == "" || lockedBy == "" {
		return nil
	}
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var task SystemTask
		if err := lockForUpdate(tx).Where("task_id = ? AND status = ? AND locked_by = ?", taskID, SystemTaskStatusRunning, lockedBy).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if err := tx.Model(&SystemTask{}).
			Where("id = ? AND status = ? AND locked_by = ?", task.ID, SystemTaskStatusRunning, lockedBy).
			Updates(map[string]any{
				"status":     SystemTaskStatusPending,
				"locked_by":  "",
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
		return tx.Where("task_id = ? AND locked_by = ?", taskID, lockedBy).Delete(&SystemTaskLock{}).Error
	})
}

func FinishSystemTask(taskID string, lockedBy string, status SystemTaskStatus, resultPayload any, errorMessage string) error {
	resultText, err := marshalSystemTaskJSON(resultPayload)
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var lock SystemTaskLock
		if err := lockForUpdate(tx).Where("task_id = ? AND locked_by = ? AND locked_until >= ?", taskID, lockedBy, now).First(&lock).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		result := tx.Model(&SystemTask{}).
			Where("task_id = ? AND status = ? AND locked_by = ?", taskID, SystemTaskStatusRunning, lockedBy).
			Updates(map[string]any{
				"status":     status,
				"active_key": nil,
				"result":     resultText,
				"error":      errorMessage,
				"updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrSystemTaskLockLost
		}
		return tx.Where("type = ? AND task_id = ? AND locked_by = ?", lock.Type, taskID, lockedBy).Delete(&SystemTaskLock{}).Error
	})
}

func (task *SystemTask) DecodePayload(v any) error {
	return decodeSystemTaskJSONString(task.Payload, v)
}

func (task *SystemTask) DecodeState(v any) error {
	return decodeSystemTaskJSONString(task.State, v)
}

func (task *SystemTask) ToResponse() SystemTaskResponse {
	return SystemTaskResponse{
		ID:              task.ID,
		TaskID:          task.TaskID,
		Type:            task.Type,
		Status:          task.Status,
		ActiveKey:       task.ActiveKey,
		Payload:         decodeSystemTaskJSONValue(task.Payload),
		State:           decodeSystemTaskJSONValue(task.State),
		Result:          decodeSystemTaskJSONValue(task.Result),
		Error:           task.Error,
		LockedBy:        task.LockedBy,
		CancelRequested: task.CancelRequested,
		CreatedAt:       task.CreatedAt,
		UpdatedAt:       task.UpdatedAt,
	}
}

func activeSystemTaskStatuses() []string {
	return []string{string(SystemTaskStatusPending), string(SystemTaskStatusRunning)}
}

func marshalSystemTaskJSON(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	data, err := common.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeSystemTaskJSONString(data string, v any) error {
	if data == "" {
		return nil
	}
	return common.UnmarshalJsonStr(data, v)
}

func decodeSystemTaskJSONValue(data string) any {
	if data == "" {
		return nil
	}
	var value any
	if err := common.UnmarshalJsonStr(data, &value); err != nil {
		return data
	}
	return value
}
