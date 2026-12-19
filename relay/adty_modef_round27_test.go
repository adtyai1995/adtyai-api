package relay

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R27_03_TryRealtimeFetchAndUpdateWithStatusProtectBillingInitialPending(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	// 1. tryRealtimeFetch must immediately no-op when task.BillingInitialPending is true.
	initialPending := &model.Task{
		TaskID:                "r27-video-1",
		Status:                model.TaskStatusSubmitted,
		Progress:              "0%",
		BillingInitialPending: true,
		ChannelId:             999,
	}
	require.NoError(t, db.Create(initialPending).Error)
	assert.Nil(t, tryRealtimeFetch(context.Background(), initialPending, true))

	// 2. Even if a stale struct loaded with BillingInitialPending=true attempts UpdateWithStatus
	// after settlement cleared BillingInitialPending=false in DB, non-terminal UpdateWithStatus
	// MUST NOT clobber billing_initial_pending back to true (or quota/billing_pending).
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", initialPending.ID).Updates(map[string]any{
		"billing_initial_pending": false,
		"quota":                   12345,
	}).Error)

	stale := *initialPending // still carries BillingInitialPending=true, Quota=0
	stale.Status = model.TaskStatusInProgress
	stale.Progress = "50%"
	won, err := stale.UpdateWithStatus(model.TaskStatusSubmitted)
	require.NoError(t, err)
	assert.True(t, won)

	var after model.Task
	require.NoError(t, db.First(&after, initialPending.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), after.Status)
	assert.Equal(t, "50%", after.Progress)
	assert.False(t, after.BillingInitialPending, "non-terminal UpdateWithStatus must never clobber billing_initial_pending back to true")
	assert.Equal(t, 12345, after.Quota, "non-terminal UpdateWithStatus must never clobber settled quota")

	// 3. When DB still has billing_initial_pending=true, UpdateWithStatus must not update at all.
	stillPending := &model.Task{
		TaskID:                "r27-video-2",
		Status:                model.TaskStatusSubmitted,
		Progress:              "0%",
		BillingInitialPending: true,
	}
	require.NoError(t, db.Create(stillPending).Error)
	stillPending.Status = model.TaskStatusInProgress
	won2, err := stillPending.UpdateWithStatus(model.TaskStatusSubmitted)
	require.NoError(t, err)
	assert.False(t, won2, "UpdateWithStatus must reject updates while DB row has billing_initial_pending=true")
}
