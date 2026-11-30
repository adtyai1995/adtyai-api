package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTimeoutSweepKeepsLegacyGuidanceAndRestoresCurrentTaskQuotaOnce(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperationMovement{}))
	oldTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = oldTimeout })

	current := model.Task{
		ID: 101, TaskID: "current-timeout", UserId: 11, Platform: "test",
		Quota: 250, Status: model.TaskStatusSubmitted, SubmitTime: time.Now().Add(-time.Hour).Unix(),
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
		Quota: 125, Status: model.TaskStatusSubmitted, SubmitTime: model.TaskRefundLegacyCutoff - 1,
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
