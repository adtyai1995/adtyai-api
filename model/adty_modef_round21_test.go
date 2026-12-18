package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R21_05_SystemTaskShutdownFinalizesCancelledAndExpiredTasks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&SystemTask{}))

	origDB := DB
	DB = db
	t.Cleanup(func() { DB = origDB })

	now := common.GetTimestamp()

	t.Run("cancel-requested running task finalizes to cancelled and releases active_key", func(t *testing.T) {
		activeKey := "cancel-key"
		task := SystemTask{
			TaskID:          "task-r21-cancel",
			Type:            SystemTaskTypeDataRetentionRun,
			Status:          SystemTaskStatusRunning,
			ActiveKey:       &activeKey,
			LockedBy:        "worker-1",
			LockedUntil:     now + 300,
			CancelRequested: true,
			CreatedAt:       now - 10,
			UpdatedAt:       now - 5,
		}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, RequeueSystemTaskOnShutdown(task.TaskID, "worker-1"))

		var after SystemTask
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&after).Error)
		assert.Equal(t, SystemTaskStatusCancelled, after.Status)
		assert.Nil(t, after.ActiveKey)
		assert.Empty(t, after.LockedBy)
		assert.Zero(t, after.LockedUntil)
	})

	t.Run("expired-lease running task finalizes to failed and releases active_key", func(t *testing.T) {
		activeKey := "expired-key"
		task := SystemTask{
			TaskID:      "task-r21-expired",
			Type:        SystemTaskTypeDataRetentionRun,
			Status:      SystemTaskStatusRunning,
			ActiveKey:   &activeKey,
			LockedBy:    "worker-2",
			LockedUntil: now - 30,
			CreatedAt:   now - 100,
			UpdatedAt:   now - 50,
		}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, RequeueSystemTaskOnShutdown(task.TaskID, "worker-2"))

		var after SystemTask
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&after).Error)
		assert.Equal(t, SystemTaskStatusFailed, after.Status)
		assert.Nil(t, after.ActiveKey)
		assert.Empty(t, after.LockedBy)
		assert.Zero(t, after.LockedUntil)
	})

	t.Run("healthy running task requeues to pending and retains active_key", func(t *testing.T) {
		activeKey := "healthy-key"
		task := SystemTask{
			TaskID:      "task-r21-healthy",
			Type:        SystemTaskTypeDataRetentionRun,
			Status:      SystemTaskStatusRunning,
			ActiveKey:   &activeKey,
			LockedBy:    "worker-3",
			LockedUntil: now + 300,
			CreatedAt:   now - 10,
			UpdatedAt:   now - 5,
		}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, RequeueSystemTaskOnShutdown(task.TaskID, "worker-3"))

		var after SystemTask
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&after).Error)
		assert.Equal(t, SystemTaskStatusPending, after.Status)
		require.NotNil(t, after.ActiveKey)
		assert.Equal(t, activeKey, *after.ActiveKey)
		assert.Empty(t, after.LockedBy)
		assert.Zero(t, after.LockedUntil)
	})

	t.Run("ExpireStaleSystemTaskLocks self-heals zombie pending cancel_requested row", func(t *testing.T) {
		activeKey := "zombie-key"
		task := SystemTask{
			TaskID:          "task-r21-zombie",
			Type:            SystemTaskTypeDataRetentionRun,
			Status:          SystemTaskStatusPending,
			ActiveKey:       &activeKey,
			CancelRequested: true,
			CreatedAt:       now - 10,
			UpdatedAt:       now - 5,
		}
		require.NoError(t, db.Create(&task).Error)
		require.NoError(t, ExpireStaleSystemTaskLocks(now))

		var after SystemTask
		require.NoError(t, db.Where("task_id = ?", task.TaskID).First(&after).Error)
		assert.Equal(t, SystemTaskStatusCancelled, after.Status)
		assert.Nil(t, after.ActiveKey)
	})
}
