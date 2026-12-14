package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimeoutSweepRefundsUnconfirmedSubmissionsWithoutAnAdaptor(t *testing.T) {
	for _, kind := range []string{"settled_request", "pending_initial_request", "ambiguous_midjourney", "rebound_key_concurrent_sweeps"} {
		t.Run(kind, func(t *testing.T) {
			db := setupBillingServiceTestDB(t)
			if os.Getenv("ADTY_TEST_PG_DSN") != "" {
				db = openIsolatedServicePG18DB(t)
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				t.Logf("PostgreSQL server_version_num=%d", version)
			}
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}, &model.BillingOperationMovement{}, &model.Channel{}, &model.Log{}, &model.QuotaData{}))
			oldTimeout, oldAdaptor := constant.TaskTimeoutMinutes, GetTaskAdaptorFunc
			constant.TaskTimeoutMinutes, GetTaskAdaptorFunc = 72*60, nil
			t.Cleanup(func() { constant.TaskTimeoutMinutes, GetTaskAdaptorFunc = oldTimeout, oldAdaptor })
			require.NoError(t, db.Create(&model.User{Id: 11, Username: "unconfirmed-user", Quota: 1000}).Error)
			tokenID := 0
			if kind == "rebound_key_concurrent_sweeps" {
				tokenID = 1
				require.NoError(t, db.Create(&model.Token{Id: tokenID, UserId: 11, Key: "synthetic-timeout-key", RemainQuota: 1000}).Error)
			}
			const rootKey = "request:unconfirmed-timeout"
			_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: rootKey, UserId: 11, TokenId: tokenID}, 250)
			require.NoError(t, err)
			oldTime := time.Now().Add(-73 * time.Hour).Unix()
			task := model.Task{TaskID: "unconfirmed-timeout", UserId: 11, Platform: "test", Status: model.TaskStatusSubmitted, Quota: 250, SubmitTime: oldTime,
				BillingPending: true, PrivateData: model.TaskPrivateData{BillingOperationKey: rootKey, TokenId: tokenID, BillingReviewReason: "ambiguous_upstream_submit: gateway timeout"}}
			if kind == "ambiguous_midjourney" {
				mj := model.Midjourney{MjId: task.TaskID, UserId: 11, Status: "AMBIGUOUS", Progress: "100%", Quota: 250, SubmitTime: oldTime * 1000,
					BillingPending: true, BillingChargePending: true, BillingOperationKey: rootKey}
				require.NoError(t, mj.Insert())
				task.ID = int64(mj.Id)
			} else {
				require.NoError(t, task.Insert())
			}
			if kind != "pending_initial_request" {
				_, _, err = model.ApplyBillingSettlement(rootKey)
				require.NoError(t, err)
			}
			if tokenID > 0 {
				require.NoError(t, db.Create(&model.AdtyTeam{Id: 99, LeaderUserId: 11, Name: "new-key-team"}).Error)
				require.NoError(t, db.Model(&model.Token{}).Where("id = ?", tokenID).Update("team_id", 99).Error)
			}
			// Acceptance is local: an older provider timestamp cannot expire a
			// newly accepted task, even if the submission already needs review.
			sweepTimedOutTasks(context.Background())
			require.NoError(t, db.First(&task, task.ID).Error)
			require.NotEqual(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
			require.NoError(t, db.Model(&task).Update("created_at", oldTime).Error)
			require.NoError(t, db.First(&task, task.ID).Error)
			stale, oldStatus := task, task.Status
			assert.True(t, model.HasUnfinishedSyncTasks(), "an expired ambiguous task must wake the independent timeout sweep")
			if tokenID > 0 {
				type outcome struct {
					won bool
					err error
				}
				start, results := make(chan struct{}), make(chan outcome, 2)
				for range 2 {
					go func() {
						<-start
						won, err := expireUnconfirmedTask(context.Background(), task.ID, time.Now().Add(-72*time.Hour).Unix())
						results <- outcome{won, err}
					}()
				}
				close(start)
				wins := 0
				for range 2 {
					result := <-results
					require.NoError(t, result.err)
					if result.won {
						wins++
					}
				}
				assert.Equal(t, 1, wins, "concurrent sweepers must refund once under the original billing family lock")
			}
			RunTaskPollingOnce(context.Background(), nil)
			RunTaskPollingOnce(context.Background(), nil)
			require.NoError(t, db.First(&task, task.ID).Error)
			assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
			assert.Equal(t, "Task timed out", task.FailReason)
			assert.Zero(t, task.Quota)
			assert.False(t, task.BillingPending)
			assert.False(t, task.BillingInitialPending)
			var user model.User
			require.NoError(t, db.First(&user, 11).Error)
			assert.Equal(t, 1000, user.Quota, "the original reservation is returned exactly once")
			if tokenID > 0 {
				var token model.Token
				var team model.AdtyTeam
				require.NoError(t, db.First(&token, tokenID).Error)
				require.NoError(t, db.First(&team, 99).Error)
				assert.Equal(t, 1000, token.RemainQuota)
				assert.Zero(t, team.SharedQuota, "rebinding the key cannot redirect the original personal refund into a team")
			}
			stale.Status = model.TaskStatusSuccess
			won, err := stale.UpdateWithStatus(oldStatus)
			require.NoError(t, err)
			assert.False(t, won, "a late success must not revive the refunded task")
		})
	}
}

func TestTimeoutSweepKeepsLegacyGuidanceAndRestoresCurrentTaskQuotaOnce(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperationMovement{}))
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = oldTimeout })

	current := model.Task{
		ID: 101, TaskID: "current-timeout", UserId: 11, Platform: "test",
		CreatedAt: time.Now().Add(-time.Hour).Unix(),
		Quota:     250, Status: model.TaskStatusSubmitted, SubmitTime: time.Now().Add(-time.Hour).Unix(),
		PrivateData: model.TaskPrivateData{BillingOperationKey: "task:101"},
	}
	require.NoError(t, db.Create(&model.User{Id: 11, Username: "timeout-user", Quota: 1000}).Error)
	_, err := model.ReserveBillingOperation(model.BillingOperation{
		OperationKey: "task:101", UserId: 11,
	}, 250)
	require.NoError(t, err)
	require.NoError(t, current.Insert())
	_, _, err = model.ApplyBillingSettlement("task:101")
	require.NoError(t, err)

	legacy := model.Task{
		TaskID: "old-timeout", UserId: 11, Platform: "test",
		CreatedAt: model.TaskRefundLegacyCutoff - 1,
		Quota:     125, Status: model.TaskStatusSubmitted, SubmitTime: model.TaskRefundLegacyCutoff - 1,
	}
	require.NoError(t, legacy.Insert())

	sweepTimedOutTasks(context.Background())
	sweepTimedOutTasks(context.Background())
	require.NoError(t, db.First(&current, current.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), current.Status)
	require.Equal(t, "Task timed out", current.FailReason)
	require.Zero(t, current.Quota)

	require.NoError(t, db.First(&legacy, legacy.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), legacy.Status)
	require.Equal(t, "Legacy task timed out. Contact the administrator.", legacy.FailReason)
	require.Zero(t, legacy.Quota)

	var user model.User
	require.NoError(t, db.First(&user, 11).Error)
	require.Equal(t, 1000, user.Quota)
}
