package model

import (
	"errors"
	"hash/fnv"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

type SystemTaskStatus string

const (
	SystemTaskStatusPending   SystemTaskStatus = "pending"
	SystemTaskStatusRunning   SystemTaskStatus = "running"
	SystemTaskStatusSucceeded SystemTaskStatus = "succeeded"
	SystemTaskStatusFailed    SystemTaskStatus = "failed"
	SystemTaskStatusCancelled SystemTaskStatus = "cancelled"

	SystemTaskTypeLogCleanup       = "log_cleanup"
	SystemTaskTypeChannelTest      = "channel_test"
	SystemTaskTypeModelUpdate      = "model_update"
	SystemTaskTypeMidjourneyPoll   = "midjourney_poll"
	SystemTaskTypeAsyncTaskPoll    = "async_task_poll"
	SystemTaskTypeAuditDelivery    = "audit_delivery"
	SystemTaskTypeDataRetention    = "data_retention_cleanup"
	SystemTaskTypeDataRetentionRun = "data_retention_run"
	SystemTaskTypeHourlySettlement = "hourly_settlement"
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
	LockedUntil     int64            `json:"locked_until" gorm:"bigint;index;not null;default:0"`
	CancelRequested bool             `json:"cancel_requested"`
	CreatedAt       int64            `json:"created_at" gorm:"bigint;index"`
	UpdatedAt       int64            `json:"updated_at" gorm:"bigint;index"`
}

func systemTaskTypeAdvisoryKey(taskType string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("adty:system_task_lock:" + taskType))
	return int64(h.Sum64())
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
	} else {
		query = query.Where("type <> ?", SystemTaskTypeDataRetentionRun)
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
// scheduler uses it to determine when the next run is due. Active rows, rows
// created after this cleanup's snapshot, and compliance data_retention_run
// records are never removed.
func DeleteSystemTaskHistory(filter SystemTaskFilter) (int64, error) {
	if filter.Type == SystemTaskTypeDataRetentionRun {
		return 0, nil
	}
	var latestIDs []int64
	if err := DB.Model(&SystemTask{}).Select("MAX(id)").Where("type <> ?", SystemTaskTypeDataRetentionRun).Group("type").Pluck("MAX(id)", &latestIDs).Error; err != nil {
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
	result := filter.query().Where("type <> ? AND id < ? AND id NOT IN ?", SystemTaskTypeDataRetentionRun, newestID, latestIDs).Delete(&SystemTask{})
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
		// Serialize per-type lease acquisition across processes on PostgreSQL
		// using a transactional advisory lock; SQLite serializes writes naturally.
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", systemTaskTypeAdvisoryKey(taskType)).Error; err != nil {
				return err
			}
		}

		// Check if another task of this type holds an active unexpired lease.
		var running []SystemTask
		if err := lockForUpdate(tx).Where("type = ? AND status = ?", taskType, SystemTaskStatusRunning).Find(&running).Error; err != nil {
			return err
		}
		for _, r := range running {
			if r.LockedUntil >= now {
				return nil
			}
			if err := markSystemTaskLeaseExpiredTx(tx, r.TaskID, r.LockedBy, now); err != nil {
				return err
			}
		}

		var task SystemTask
		if err := lockForUpdate(tx).Where("id = ? AND type = ? AND status = ? AND cancel_requested = ?", id, taskType, SystemTaskStatusPending, false).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}

		res := tx.Model(&SystemTask{}).
			Where("id = ? AND type = ? AND status = ? AND cancel_requested = ?", id, taskType, SystemTaskStatusPending, false).
			Updates(map[string]any{
				"status":       SystemTaskStatusRunning,
				"locked_by":    runnerID,
				"locked_until": lockUntil,
				"updated_at":   now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		task.Status = SystemTaskStatusRunning
		task.LockedBy = runnerID
		task.LockedUntil = lockUntil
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
		Where("task_id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", taskID, SystemTaskStatusRunning, lockedBy, now).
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
	var held int64
	err = DB.Model(&SystemTask{}).
		Where("task_id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", taskID, SystemTaskStatusRunning, lockedBy, now).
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
	result := DB.Model(&SystemTask{}).
		Where("task_id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", taskID, SystemTaskStatusRunning, lockedBy, now).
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
		Where("task_id = ? AND status = ? AND locked_until < ?", taskID, SystemTaskStatusRunning, now)
	if lockedBy != "" {
		query = query.Where("locked_by = ?", lockedBy)
	}
	result := query.Updates(map[string]any{
		"status":       SystemTaskStatusFailed,
		"active_key":   nil,
		"locked_until": 0,
		"error":        "task lease expired",
		"updated_at":   now,
	})
	return result.Error
}

func markSystemTaskLeaseExpiredAt(taskID string, lockedBy string, now int64) error {
	return markSystemTaskLeaseExpiredTx(DB, taskID, lockedBy, now)
}

func ExpireStaleSystemTaskLocks(now int64) error {
	if err := DB.Model(&SystemTask{}).
		Where("status = ? AND locked_until > 0 AND locked_until < ?", SystemTaskStatusRunning, now).
		Updates(map[string]any{
			"status":       SystemTaskStatusFailed,
			"active_key":   nil,
			"locked_until": 0,
			"error":        "task lease expired",
			"updated_at":   now,
		}).Error; err != nil {
		return err
	}
	const orphanRunningGraceSeconds = 120
	if err := DB.Model(&SystemTask{}).
		Where("status = ? AND locked_until = 0 AND type <> ? AND updated_at < ?", SystemTaskStatusRunning, SystemTaskTypeDataRetentionRun, now-orphanRunningGraceSeconds).
		Updates(map[string]any{
			"status":       SystemTaskStatusFailed,
			"active_key":   nil,
			"locked_until": 0,
			"error":        "task lease expired (orphaned running state)",
			"updated_at":   now,
		}).Error; err != nil {
		return err
	}
	// Defense-in-depth: self-heal any pending row with cancel_requested=true so
	// it can never remain unclaimable while occupying active_key.
	if err := DB.Model(&SystemTask{}).
		Where("status = ? AND cancel_requested = ?", SystemTaskStatusPending, true).
		Updates(map[string]any{
			"status":       SystemTaskStatusCancelled,
			"active_key":   nil,
			"locked_by":    "",
			"locked_until": 0,
			"error":        "cancelled",
			"updated_at":   now,
		}).Error; err != nil {
		return err
	}
	return nil
}

func ReleaseSystemTaskLock(taskID string, lockedBy string) error {
	return DB.Model(&SystemTask{}).
		Where("task_id = ? AND locked_by = ?", taskID, lockedBy).
		Update("locked_until", 0).Error
}

// RequeueSystemTaskOnShutdown releases a running task's lease and returns it to
// pending state during graceful process shutdown so another master can resume it
// immediately instead of waiting for lease expiry. If cancellation was requested
// or the lease already expired, it finalizes the task instead of creating an
// unclaimable pending row.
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
		updates := map[string]any{
			"locked_by":    "",
			"locked_until": 0,
			"updated_at":   now,
		}
		switch {
		case task.CancelRequested:
			updates["status"] = SystemTaskStatusCancelled
			updates["active_key"] = nil
			updates["error"] = "cancelled"
		case task.LockedUntil > 0 && task.LockedUntil < now:
			updates["status"] = SystemTaskStatusFailed
			updates["active_key"] = nil
			updates["error"] = "task lease expired"
		default:
			updates["status"] = SystemTaskStatusPending
		}
		return tx.Model(&SystemTask{}).
			Where("id = ? AND status = ? AND locked_by = ?", task.ID, SystemTaskStatusRunning, lockedBy).
			Updates(updates).Error
	})
}

func FinishSystemTask(taskID string, lockedBy string, status SystemTaskStatus, resultPayload any, errorMessage string) error {
	resultText, err := marshalSystemTaskJSON(resultPayload)
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var task SystemTask
		if err := lockForUpdate(tx).Where("task_id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", taskID, SystemTaskStatusRunning, lockedBy, now).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		result := tx.Model(&SystemTask{}).
			Where("id = ? AND status = ? AND locked_by = ?", task.ID, SystemTaskStatusRunning, lockedBy).
			Updates(map[string]any{
				"status":       status,
				"active_key":   nil,
				"locked_until": 0,
				"result":       resultText,
				"error":        errorMessage,
				"updated_at":   now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrSystemTaskLockLost
		}
		return nil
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
