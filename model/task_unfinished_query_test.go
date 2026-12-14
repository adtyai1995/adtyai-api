package model

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestUnfinishedTaskQueriesAtFullProgress(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{TablePrefix: "task_polling_test_"},
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		assert.NoError(t, db.Migrator().DropTable(&Task{}))
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&Task{}, &Option{}, &BillingOperation{}))
	assert.False(t, HasUnfinishedSyncTasks())

	next := func(limit int) []*Task {
		t.Helper()
		rows, err := NextUnfinishedTaskPollPage(context.Background(), limit)
		require.NoError(t, err)
		return rows
	}

	t.Run("rotates past running rows and wraps despite new arrivals", func(t *testing.T) {
		for _, id := range []int64{10, 20, 30} {
			require.NoError(t, db.Create(&Task{ID: id, TaskID: "rotating", Status: TaskStatusInProgress}).Error)
		}
		t.Cleanup(func() {
			require.NoError(t, db.Where("task_id = ?", "rotating").Delete(&Task{}).Error)
			require.NoError(t, db.Where("key = ?", AdtyStoreOptionPrefix+"task_poll.cursor").Delete(&Option{}).Error)
		})
		first := next(1)
		require.Len(t, first, 1)
		require.Equal(t, int64(10), first[0].ID)
		require.NoError(t, db.Create(&Task{ID: 40, TaskID: "rotating", Status: TaskStatusQueued}).Error)
		second := next(2)
		require.Len(t, second, 2)
		require.Equal(t, int64(20), second[0].ID)
		require.Equal(t, int64(30), second[1].ID)
		wrapped := next(4)
		require.Len(t, wrapped, 4)
		require.Equal(t, int64(10), wrapped[0].ID)
		require.Equal(t, int64(40), wrapped[3].ID)
	})

	const cutoff int64 = 1_800_000_000
	for _, status := range []TaskStatus{TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress, TaskStatusSuccess, TaskStatusFailure} {
		for _, progress := range []string{"99%", "100%"} {
			t.Run(string(status)+"/"+progress, func(t *testing.T) {
				task := &Task{TaskID: "query_candidate", Status: status, Progress: progress, SubmitTime: cutoff - 1}
				require.NoError(t, DB.Create(task).Error)
				t.Cleanup(func() { assert.NoError(t, db.Delete(task).Error) })
				unfinished := status != TaskStatusSuccess && status != TaskStatusFailure
				assert.Equal(t, unfinished, HasUnfinishedSyncTasks())
				if unfinished {
					require.Len(t, GetAllUnFinishSyncTasks(1), 1)
					assert.Equal(t, task.ID, GetAllUnFinishSyncTasks(1)[0].ID)
					require.Len(t, GetTimedOutUnfinishedTasks(cutoff, 1), 1)
					assert.Equal(t, task.ID, GetTimedOutUnfinishedTasks(cutoff, 1)[0].ID)
				} else {
					assert.Empty(t, GetAllUnFinishSyncTasks(1))
					assert.Empty(t, GetTimedOutUnfinishedTasks(cutoff, 1))
				}
				require.NoError(t, db.Model(task).Update("submit_time", cutoff).Error)
				assert.Empty(t, GetTimedOutUnfinishedTasks(cutoff, 1), "the timeout cutoff is exclusive")
				assert.Equal(t, unfinished, HasUnfinishedSyncTasks())
			})
		}
	}

	t.Run("preserves ADTY billing pending and review guards", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			task *Task
		}{
			{
				name: "billing_initial_pending",
				task: &Task{TaskID: "init_pending", Status: TaskStatusInProgress, Progress: "100%", SubmitTime: cutoff - 1, BillingInitialPending: true},
			},
			{
				name: "billing_pending",
				task: &Task{TaskID: "settle_pending", Status: TaskStatusInProgress, Progress: "100%", SubmitTime: cutoff - 1, BillingPending: true},
			},
			{
				name: "billing_review_reason",
				task: &Task{
					TaskID: "review_held", Status: TaskStatusInProgress, Progress: "100%", SubmitTime: cutoff - 1,
					PrivateData: TaskPrivateData{BillingReviewReason: "manual_review"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, DB.Create(tc.task).Error)
				t.Cleanup(func() { assert.NoError(t, db.Delete(tc.task).Error) })
				assert.False(t, HasUnfinishedSyncTasks())
				assert.Empty(t, GetAllUnFinishSyncTasks(10))
				assert.Empty(t, GetTimedOutUnfinishedTasks(cutoff, 10))
			})
		}
		// R3-P1-12: review-flagged rows with older submit_time/lower ID must not starve limited queries.
		held := &Task{
			TaskID: "review_held_old", Status: TaskStatusInProgress, Progress: "50%", SubmitTime: cutoff - 100,
			PrivateData: TaskPrivateData{BillingReviewReason: "manual_review"},
		}
		pollable := &Task{
			TaskID: "pollable_newer", Status: TaskStatusInProgress, Progress: "50%", SubmitTime: cutoff - 10,
		}
		require.NoError(t, DB.Create(held).Error)
		require.NoError(t, DB.Create(pollable).Error)
		t.Cleanup(func() {
			assert.NoError(t, db.Delete(held).Error)
			assert.NoError(t, db.Delete(pollable).Error)
		})
		assert.True(t, HasUnfinishedSyncTasks())
		gotPoll := GetAllUnFinishSyncTasks(1)
		require.Len(t, gotPoll, 1)
		assert.Equal(t, pollable.ID, gotPoll[0].ID)
		gotTimeout := GetTimedOutUnfinishedTasks(cutoff, 1)
		require.Len(t, gotTimeout, 1)
		assert.Equal(t, pollable.ID, gotTimeout[0].ID)
	})
}
