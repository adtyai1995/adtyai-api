package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPG18ManualTaskBillingResolution(t *testing.T) {
	for _, initialDead := range []bool{false, true} {
		for _, decision := range []string{"settle", "refund"} {
			t.Run(fmt.Sprintf("dead_%t_%s", initialDead, decision), func(t *testing.T) {
				db := openIsolatedServicePG18DB(t)
				require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
				require.NoError(t, model.EnsureTaskBillingResolutionGuard(db))
				require.NoError(t, model.EnsureTaskBillingResolutionGuard(db))
				user := model.User{Username: "billing-review-user", Status: common.UserStatusEnabled, Quota: 1000}
				root := model.User{Username: "billing-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
				require.NoError(t, db.Create(&user).Error)
				require.NoError(t, db.Create(&root).Error)
				key := "request:manual-billing"
				_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id, TaskDeliveryRequired: true}, 200)
				require.NoError(t, err)
				task := model.Task{TaskID: "ambiguous-job", UserId: user.Id, Status: "AMBIGUOUS", Quota: 200,
					PrivateData: model.TaskPrivateData{BillingOperationKey: key, BillingReviewReason: "task_submit_ambiguous"}}
				require.NoError(t, task.Insert())
				staleTask := task
				if initialDead {
					require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", key).Update("state", model.BillingDead).Error)
				} else {
					_, _, err = model.ApplyBillingSettlement(key)
					require.NoError(t, err)
				}
				target := model.TaskBillingTarget{TaskID: task.ID}
				view, err := GetTaskBillingReview(target)
				require.NoError(t, err)
				items, err := ListTaskBillingReviews(20, 0)
				require.NoError(t, err)
				require.Len(t, items, 1)
				assert.Equal(t, task.ID, items[0].TaskID)
				finalQuota := 150
				if decision == "refund" {
					finalQuota = 0
				}
				request := model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: decision, FinalQuota: finalQuota,
					Reason: "upstream outcome verified", Evidence: "provider support case REVIEW-1", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "manual-1"}
				binding, err := BindVerificationOperation(TaskBillingResolveOperation(request))
				require.NoError(t, err)
				changed := request
				changed.Evidence = "different evidence"
				otherBinding, err := BindVerificationOperation(TaskBillingResolveOperation(changed))
				require.NoError(t, err)
				assert.NotEqual(t, binding.ContextHash, otherBinding.ContextHash)
				_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleAdminUser, false, "")
				assert.ErrorIs(t, err, model.ErrUserQuotaPermission)
				_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, true, "")
				assert.ErrorIs(t, err, model.ErrUserQuotaPermission)
				result, replayed, err := ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "127.0.0.1")
				require.NoError(t, err)
				assert.False(t, replayed)
				assert.Equal(t, finalQuota, result.AppliedQuota)
				require.NotEmpty(t, result.AuditEventID)
				_, replayed, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "127.0.0.1")
				require.NoError(t, err)
				assert.True(t, replayed)
				request.FinalQuota++
				_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "127.0.0.1")
				require.Error(t, err)
				require.NoError(t, db.First(&user, user.Id).Error)
				assert.Equal(t, 1000-finalQuota, user.Quota)
				require.NoError(t, db.First(&task, task.ID).Error)
				assert.Empty(t, task.PrivateData.BillingReviewReason)
				assert.False(t, task.BillingPending)
				assert.False(t, task.BillingInitialPending)
				_, err = model.QueueTaskBillingOperation(&task, 250, false)
				assert.Error(t, err, "a late automatic adjustment cannot reopen a manual resolution")
				direct := model.BillingOperation{OperationKey: "direct:manual-billing:late", EarningRootKey: key, UserId: user.Id}
				require.NoError(t, model.QueueDirectBillingDelta(direct, 50))
				_, _, err = model.ApplyBillingSettlement(direct.OperationKey)
				assert.Error(t, err, "late request-family chunks cannot charge after manual completion")
				require.NoError(t, staleTask.Update(), "a stale task snapshot is ignored after manual completion")
				updated, err := staleTask.UpdateWithStatus("AMBIGUOUS")
				require.NoError(t, err)
				assert.False(t, updated)
				assert.Error(t, db.Exec("UPDATE tasks SET quota=999 WHERE id=?", task.ID).Error, "the database also rejects stale-node financial writes")
				require.NoError(t, db.First(&task, task.ID).Error)
				assert.Equal(t, finalQuota, task.Quota)
				items, err = ListTaskBillingReviews(20,0)
				require.NoError(t,err)
				assert.Empty(t,items)
				encoded, err := common.Marshal(task)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), request.Evidence)
			})
		}
	}
}

func TestTaskBillingResolveBindingRequiresFullRequestAndRoot(t *testing.T) {
	request := model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: 1}, Decision: "settle", FinalQuota: common.MaxQuota + 1, Reason: "checked", Evidence: "case", ExpectedFingerprint: strings.Repeat("a", 64), IdempotencyKey: "r1"}
	_, err := BindVerificationOperation(TaskBillingResolveOperation(request))
	assert.Error(t, err)
	assert.True(t, adtyTopUpVerificationForbidden(AuthIdentity{UserID: 1}, common.RoleAdminUser, VerificationScopeTaskBillingResolve))
	assert.True(t, isRootHighRiskVerificationScope(VerificationScopeTaskBillingResolve))
}

func TestPG18ManualOrphanBillingPreservesZeroActualCharge(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	user := model.User{Username: "orphan-zero-user", Status: common.UserStatusEnabled, Quota: 1000}
	root := model.User{Username: "orphan-zero-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	key := "request:orphan-zero"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id, TaskDeliveryRequired: true}, 200)
	require.NoError(t, err)
	require.NoError(t, model.QueueBillingSettlement(key, 0, false))
	_, _, err = model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", key).UpdateColumn("updated_at", int64(1)).Error)
	target := model.TaskBillingTarget{OperationKey: key}
	view, err := GetTaskBillingReview(target)
	require.NoError(t, err)
	result, _, err := ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: "refund", FinalQuota: 0, Reason: "verified no delivery", Evidence: "case-zero", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "zero-1"}, root.Id, common.RoleRootUser, false, "")
	require.NoError(t, err)
	assert.Zero(t, result.AppliedQuota)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 1000, user.Quota, "the already-refunded reservation must not be returned again")
}

func TestPG18ManualBillingAuditFailureRollsBackMoneyAndCanRetry(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	user := model.User{Username: "audit-rollback-user", Status: common.UserStatusEnabled, Quota: 1000}
	root := model.User{Username: "audit-rollback-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	key := "request:audit-rollback"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id}, 200)
	require.NoError(t, err)
	task := model.Task{TaskID: "audit-rollback", UserId: user.Id, Status: "AMBIGUOUS", Quota: 200, PrivateData: model.TaskPrivateData{BillingOperationKey: key, BillingReviewReason: "unknown outcome"}}
	require.NoError(t, task.Insert())
	view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
	require.NoError(t, err)
	request := model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: task.ID}, Decision: "refund", Reason: "verified failed", Evidence: "case-audit", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "audit-1"}
	require.NoError(t, db.Exec(`CREATE FUNCTION reject_manual_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'audit unavailable'; END $$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_manual_audit BEFORE INSERT ON audit_intents FOR EACH ROW EXECUTE FUNCTION reject_manual_audit()`).Error)
	_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
	require.Error(t, err)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 800, user.Quota)
	require.NoError(t, db.First(&task, task.ID).Error)
	assert.Nil(t, task.BillingResolution.Data)
	assert.NotEmpty(t, task.PrivateData.BillingReviewReason)
	require.NoError(t, db.Exec(`DROP TRIGGER reject_manual_audit ON audit_intents`).Error)
	_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
	require.NoError(t, err)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 1000, user.Quota)
}

func TestPG18ManualMidjourneyBillingDeadCharge(t *testing.T) {
	for _, refund := range []bool{false, true} {
		t.Run(fmt.Sprint(refund), func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
			user := model.User{Username: "mj-review-user", Status: common.UserStatusEnabled, Quota: 1000}
			root := model.User{Username: "mj-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&root).Error)
			key := "request:mj-manual"
			_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id}, 200)
			require.NoError(t, err)
			mj := model.Midjourney{UserId: user.Id, MjId: "mj-ambiguous", Status: "AMBIGUOUS", Progress: "100%", Quota: 200, BillingChargePending: true, BillingOperationKey: key}
			require.NoError(t, mj.Insert())
			require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", key).Update("state", model.BillingDead).Error)
			view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: int64(mj.Id)})
			require.NoError(t, err)
			decision, amount := "settle", 200
			if refund {
				decision, amount = "refund", 0
			}
			result, _, err := ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: int64(mj.Id)}, Decision: decision, FinalQuota: amount, Reason: "verified mj outcome", Evidence: "case-mj", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "mj-1"}, root.Id, common.RoleRootUser, false, "")
			require.NoError(t, err)
			assert.Equal(t, amount, result.AppliedQuota)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 1000-amount, user.Quota)
		})
	}
}

func TestPG18ManualBillingConfirmsShortfallWithoutCollectingLaterDeposit(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	user := model.User{Username: "shortfall-review-user", Status: common.UserStatusEnabled, Quota: 100}
	root := model.User{Username: "shortfall-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	key := "request:shortfall-review"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id}, 100)
	require.NoError(t, err)
	task := model.Task{TaskID: "shortfall-review", UserId: user.Id, Status: model.TaskStatusSuccess, Quota: 200, PrivateData: model.TaskPrivateData{BillingOperationKey: key, BillingReviewReason: "verified charge needs confirmation"}}
	require.NoError(t, task.Insert())
	op, _, err := model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	assert.Equal(t, 100, op.Shortfall)
	require.NoError(t, db.Model(&user).Update("quota", 500).Error)
	view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
	require.NoError(t, err)
	result, _, err := ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: task.ID}, Decision: "settle", FinalQuota: 200, Reason: "verified amount", Evidence: "case-shortfall", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "short-1"}, root.Id, common.RoleRootUser, false, "")
	require.NoError(t, err)
	assert.Equal(t, 200, result.ActualQuota)
	assert.Equal(t, 100, result.AppliedQuota)
	assert.Equal(t, 100, result.Shortfall)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 500, user.Quota)
}

func TestPG18ManualBillingSerializesConcurrentDecisions(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	user := model.User{Username: "race-review-user", Status: common.UserStatusEnabled, Quota: 1000}
	root := model.User{Username: "race-review-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	key := "request:race-review"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id}, 200)
	require.NoError(t, err)
	task := model.Task{TaskID: "race-review", UserId: user.Id, Status: "AMBIGUOUS", Quota: 200, PrivateData: model.TaskPrivateData{BillingOperationKey: key, BillingReviewReason: "unknown delivery"}}
	require.NoError(t, task.Insert())
	view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
	require.NoError(t, err)
	request := model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: task.ID}, Decision: "settle", FinalQuota: 150, Reason: "verified delivered", Evidence: "case-race", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "race-1"}
	hold := db.Begin()
	require.NoError(t, hold.Error)
	t.Cleanup(func() { _ = hold.Rollback().Error })
	_, _, err = model.LockTaskBillingReviewTx(hold, request.TaskBillingTarget)
	require.NoError(t, err)
	var holderPID int
	require.NoError(t, hold.Raw("SELECT pg_backend_pid()").Scan(&holderPID).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)
	t.Cleanup(func() { model.DB = db })
	done := make(chan error, 2)
	go func() {
		_, _, err := ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
		done <- err
	}()
	other := request
	other.Decision, other.FinalQuota, other.IdempotencyKey = "refund", 0, "race-2"
	go func() {
		_, _, err := ResolveTaskBillingReviewForActor(other, root.Id, common.RoleRootUser, false, "")
		done <- err
	}()
	var queryErr error
	require.Eventually(t, func() bool {
		var blocked int64
		queryErr = db.Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", holderPID).Scan(&blocked).Error
		return queryErr != nil || blocked == 2
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, queryErr)
	require.NoError(t, hold.Commit().Error)
	successes := 0
	for range 2 {
		select {
		case err := <-done:
			if err == nil {
				successes++
			} else {
				assert.ErrorIs(t, err, model.ErrBillingOperationConflict)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	assert.Equal(t, 1, successes)
	require.NoError(t, db.First(&task, task.ID).Error)
	require.NotNil(t, task.BillingResolution.Data)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 1000-task.BillingResolution.Data.AppliedQuota, user.Quota)
}

func TestPG18ManualTaskBillingPreservesHistoricalTeamPayer(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.Task{}))
	oldReserve, oldSettle := model.AdtyTeamReserveHook, model.AdtyTeamSettleHook
	model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = reserveAdtyTeamQuotaHook, settleAdtyTeamQuotaHook
	t.Cleanup(func() { model.AdtyTeamReserveHook, model.AdtyTeamSettleHook = oldReserve, oldSettle })
	member := model.User{Username: "manual-team-member", Status: common.UserStatusEnabled, Quota: 1000}
	root := model.User{Username: "manual-team-root", Status: common.UserStatusEnabled, Role: common.RoleRootUser}
	require.NoError(t, db.Create(&member).Error)
	require.NoError(t, db.Create(&root).Error)
	team := model.AdtyTeam{Name: "manual-team", LeaderUserId: member.Id, Status: model.AdtyTeamStatusActive, SharedQuota: 1000}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{TeamId: team.Id, UserId: member.Id, Status: model.AdtyTeamMemberActive, Role: model.AdtyTeamRoleLeader}).Error)
	token := model.Token{UserId: member.Id, Key: "manual-team-key", Status: common.TokenStatusEnabled, TeamId: team.Id, TeamKeyStatus: model.AdtyTeamMemberActive, UnlimitedQuota: true, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	key := "request:manual-team"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: member.Id, TokenId: token.Id, TokenUnlimited: true}, 200)
	require.NoError(t, err)
	task := model.Task{TaskID: "manual-team", UserId: member.Id, Status: "AMBIGUOUS", Quota: 200, PrivateData: model.TaskPrivateData{BillingOperationKey: key, TokenId: token.Id, BillingReviewReason: "verify delivery"}}
	require.NoError(t, task.Insert())
	_, _, err = model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	require.NoError(t, db.Model(&token).Updates(map[string]any{"team_id": 0, "team_key_status": model.AdtyTeamMemberLeft}).Error)
	require.NoError(t, db.Model(&team).Update("status", model.AdtyTeamStatusClosed).Error)
	view, err := GetTaskBillingReview(model.TaskBillingTarget{TaskID: task.ID})
	require.NoError(t, err)
	_, _, err = ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: model.TaskBillingTarget{TaskID: task.ID}, Decision: "refund", Reason: "verified failed", Evidence: "case-team", ExpectedFingerprint: view.Fingerprint, IdempotencyKey: "team-1"}, root.Id, common.RoleRootUser, false, "")
	require.NoError(t, err)
	require.NoError(t, db.First(&team, team.Id).Error)
	assert.Equal(t, int64(1000), team.SharedQuota)
	require.NoError(t, db.First(&member, member.Id).Error)
	assert.Equal(t, 1000, member.Quota)
}
