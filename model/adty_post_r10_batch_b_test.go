package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostR10_P2_04_DataRetentionRunIsolatedFromSystemTaskCleanupAndOrphanExpiry(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &SystemTask{})

	// Create 2 succeeded data_retention_run compliance records + 2 normal task history rows.
	run1 := &AdtyDataRetentionRun{StartedAt: 1000, FinishedAt: 1010}
	run2 := &AdtyDataRetentionRun{StartedAt: 2000, FinishedAt: 2010}
	require.NoError(t, CreateAdtyDataRetentionRun(run1))
	require.NoError(t, SaveAdtyDataRetentionRunState(run1, nil, SystemTaskStatusSucceeded))
	require.NoError(t, CreateAdtyDataRetentionRun(run2))
	require.NoError(t, SaveAdtyDataRetentionRunState(run2, nil, SystemTaskStatusSucceeded))

	require.NoError(t, db.Create(&SystemTask{TaskID: "norm-1", Type: "channel_test", Status: SystemTaskStatusSucceeded, CreatedAt: 100, UpdatedAt: 100}).Error)
	require.NoError(t, db.Create(&SystemTask{TaskID: "norm-2", Type: "channel_test", Status: SystemTaskStatusSucceeded, CreatedAt: 200, UpdatedAt: 200}).Error)

	// General ListSystemTasks with empty Type must hide internal data_retention_run rows.
	tasks, total, err := ListSystemTasks(SystemTaskFilter{}, 0, 50)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	for _, tk := range tasks {
		assert.NotEqual(t, SystemTaskTypeDataRetentionRun, tk.Type)
	}

	// DeleteSystemTaskHistory must delete old normal task row (norm-1) but keep BOTH compliance data_retention_run rows!
	deleted, err := DeleteSystemTaskHistory(SystemTaskFilter{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	runs, _, err := ListAdtyDataRetentionRuns(20)
	require.NoError(t, err)
	assert.Len(t, runs, 2, "DeleteSystemTaskHistory must never delete data_retention_run compliance records")

	// Running data_retention_run > 120s must NOT be marked failed by ExpireStaleSystemTaskLocks.
	longRun := &AdtyDataRetentionRun{StartedAt: 3000, FinishedAt: 3000}
	require.NoError(t, CreateAdtyDataRetentionRun(longRun))
	require.NoError(t, ExpireStaleSystemTaskLocks(3500))

	var row SystemTask
	require.NoError(t, db.First(&row, longRun.Id).Error)
	assert.Equal(t, SystemTaskStatusRunning, row.Status)
	assert.Empty(t, row.Error)

	// Saving succeeded clears any stale error and refreshes updated_at.
	require.NoError(t, db.Model(&SystemTask{}).Where("id = ?", longRun.Id).Update("error", "stale").Error)
	require.NoError(t, SaveAdtyDataRetentionRunState(longRun, nil, SystemTaskStatusSucceeded))
	require.NoError(t, db.First(&row, longRun.Id).Error)
	assert.Equal(t, SystemTaskStatusSucceeded, row.Status)
	assert.Empty(t, row.Error)
}
