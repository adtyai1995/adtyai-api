package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskTrafficSubmitErrors(t *testing.T) {
	setupTraffic(t)
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		failure bool
	}{
		{"upstream quota", 400, `{"error":{"code":"insufficient_quota","type":"invalid_request_error"}}`, true},
		{"upstream key", 400, `{"code":"invalid_api_key"}`, true},
		{"upstream status", 400, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`, true},
		{"upstream type", 400, `{"error":{"type":"rate_limit_error"}}`, true},
		{"policy", 403, `{"error":{"code":"content_policy_violation"}}`, false},
		{"user input", 400, `{"message":"insufficient_quota"}`, false},
		{"gateway", 502, `bad gateway`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
			info := &relaycommon.RelayInfo{UsingGroup: "all", OriginModelName: tc.name}
			failure := &dto.TaskError{Code: "fail_to_fetch_task", StatusCode: tc.status, Message: tc.body}
			RecordTaskSubmitFailure(c, info, failure)
			RecordTaskSubmitFailure(c, info, failure)
			assert.Equal(t, "fail_to_fetch_task", failure.Code)
			rows, err := ReadMonitorTraffic(t.Context(), 0, "all", tc.name, time.Now().Unix())
			require.NoError(t, err)
			if !tc.failure {
				assert.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			assert.Equal(t, int64(1), rows[0].Failure)
		})
	}
}

func TestPG18TaskTrafficPluginResults(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}, &model.Log{}, &model.QuotaData{}))
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"doubao", "alibaba", "xai", "jimeng"} {
		source, err := os.ReadFile("../plugins/tasks/" + key + "/plugin.js")
		require.NoError(t, err)
		_, err = registry.RegisterFactory(string(source), jsplugin.Options{Key: key})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		name, plugin, body string
		charged            bool
		outcome            string
	}{
		{"doubao-cancel", "doubao", `{"status":"cancelled","error":{"message":"stopped"}}`, false, "skip"},
		{"ali-cancel", "alibaba", `{"output":{"task_status":"CANCELED"}}`, false, "skip"},
		{"ali-failed", "alibaba", `{"output":{"task_status":"FAILED","code":"internal_error"}}`, false, "failure"},
		{"xai-filtered", "xai", `{"status":"done","video":{"respect_moderation":false}}`, true, "skip"},
		{"xai-refused", "xai", `{"status":"failed","error":{"code":"content_policy_violation"},"usage":{"cost_in_usd_ticks":31}}`, true, "skip"},
		{"xai-billed", "xai", `{"status":"failed","error":{"code":"internal_error"},"usage":{"cost_in_usd_ticks":31}}`, true, "failure"},
		{"gateway-internal", "xai", `{"status":"failed","error":{"code":"internal_error"},"usage":{"cost_in_usd_ticks":31}}`, true, "failure"},
		{"gateway-message", "xai", `{"status":"failed","error":{"message":"internal failure"},"usage":{"cost_in_usd_ticks":31}}`, true, "failure"},
		{"gateway-policy", "xai", `{"status":"failed","error":{"code":"content_policy_violation"},"usage":{"cost_in_usd_ticks":31}}`, true, "skip"},
		{"gateway-guidelines", "xai", `{"status":"failed","error":{"message":"Content violates usage guidelines"},"usage":{"cost_in_usd_ticks":31}}`, true, "skip"},
		{"xai-empty", "xai", `{"status":"done"}`, false, "failure"},
		{"xai-blank", "xai", `{"status":"done","video":{"respect_moderation":true,"url":"   "}}`, false, "failure"},
		{"xai-delivered", "xai", `{"status":"done","video":{"respect_moderation":true,"url":"https://cdn.example/video.mp4"}}`, true, "success"},
		{"jimeng_vgfm_t2v_l20", "jimeng", `{"code":10000,"data":{"status":"done","video_url":"https://cdn.example/video.mp4"}}`, true, "success"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupTraffic(t)
			plugin, ok := registry.Get(tc.plugin)
			require.True(t, ok)
			var body any
			require.NoError(t, common.UnmarshalJsonStr(tc.body, &body))
			response := []byte(tc.body)
			if strings.HasPrefix(tc.name, "gateway-") {
				// Pass a billed failure through the actual upstream native presenter.
				var projected map[string]any
				require.NoError(t, plugin.Engine.CallPathInto(t.Context(), &projected, "native", []string{"videoStatus"}, map[string]any{}, map[string]any{"status": "SUCCESS", "data": body}))
				require.NotContains(t, projected, "usage")
				var err error
				response, err = common.Marshal(projected)
				require.NoError(t, err)
				body = projected
			}
			parsed, err := plugin.Engine.Call(t.Context(), "parseTaskResult", map[string]any{"model": tc.name, "action": "text_to_video"}, body, map[string]any{"status": 200})
			require.NoError(t, err)
			raw, err := common.Marshal(parsed)
			require.NoError(t, err)
			var result relaycommon.TaskInfo
			require.NoError(t, common.Unmarshal(raw, &result))
			user := model.User{Username: tc.name, Status: common.UserStatusEnabled, Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			key := "request:" + tc.name
			_, err = model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id, TaskDeliveryRequired: true}, 200)
			require.NoError(t, err)
			task := model.Task{TaskID: tc.name, Platform: constant.TaskPlatform(tc.plugin), UserId: user.Id, Group: "all", Quota: 200, Status: model.TaskStatusSubmitted,
				SubmitTime: time.Now().Unix() - 5, Action: constant.TaskActionTextToVideo, Properties: model.Properties{OriginModelName: tc.name},
				PrivateData: model.TaskPrivateData{BillingOperationKey: key, BillingContext: &model.TaskBillingContext{PerCallBilling: true}}}
			if tc.plugin == "xai" {
				task.Platform = "48"
				task.PrivateData.Execution = &model.TaskExecutionSnapshot{TaskPlugin: &model.TaskPluginSnapshot{Key: tc.plugin, Version: plugin.Meta.Version}}
			}
			require.NoError(t, task.Insert())
			_, _, err = model.ApplyBillingSettlement(key)
			require.NoError(t, err)
			require.NoError(t, db.First(&task, task.ID).Error)
			stale := task
			for _, candidate := range []*model.Task{&task, &stale} {
				require.NoError(t, ApplyPolledTaskResult(t.Context(), &stubBatchPollAdaptor{}, candidate, 200, response, &result))
			}
			require.NoError(t, db.First(&task, task.ID).Error)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.False(t, task.BillingPending)
			if tc.charged {
				assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
				assert.Equal(t, 800, user.Quota)
			} else {
				assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
				assert.Equal(t, 1000, user.Quota)
			}
			rows, err := ReadMonitorTraffic(t.Context(), 0, "all", tc.name, time.Now().Unix())
			require.NoError(t, err)
			switch tc.outcome {
			case "skip":
				assert.Empty(t, rows)
			case "failure":
				require.Len(t, rows, 1)
				assert.Equal(t, int64(1), rows[0].Failure)
				assert.Zero(t, rows[0].Success)
				assert.Zero(t, rows[0].LatencyCount)
			case "success":
				require.Len(t, rows, 1)
				assert.Equal(t, int64(1), rows[0].Success)
				assert.Equal(t, "task", rows[0].LatencyKind)
			}
		})
	}
}

func TestPG18PolledDeliveryOwnsUsageAndTraffic(t *testing.T) {
	setupTraffic(t)
	db := openIsolatedServicePG18DB(t)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}, &model.Log{}, &model.QuotaData{}))
	require.NoError(t, model.EnsureTaskBillingResolutionGuard(db))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	user := model.User{Username: "poll-customer", Status: common.UserStatusEnabled, Quota: 1000}
	root := model.User{Username: "poll-root", Status: common.UserStatusEnabled, Role: common.RoleRootUser}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&root).Error)
	token := model.Token{UserId: user.Id, Key: "poll-test-token", Status: common.TokenStatusEnabled, RemainQuota: 1000}
	require.NoError(t, db.Create(&token).Error)
	const key = "request:poll-race"
	_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: key, UserId: user.Id, TokenId: token.Id, TaskDeliveryRequired: true}, 200)
	require.NoError(t, err)
	old := time.Now().Add(-73 * time.Hour).Unix()
	task := model.Task{TaskID: "poll-race", Platform: "plugin", Group: "all", Properties: model.Properties{OriginModelName: "video"}, UserId: user.Id, Status: model.TaskStatusInProgress, Quota: 200, CreatedAt: old, SubmitTime: old,
		PrivateData: model.TaskPrivateData{BillingOperationKey: key, TokenId: token.Id, PollFailures: 5, PollReviewReason: "transient", BillingContext: &model.TaskBillingContext{}}}
	require.NoError(t, task.Insert())
	_, _, err = model.ApplyBillingSettlement(key)
	require.NoError(t, err)
	require.NoError(t, db.First(&task, task.ID).Error)
	stale, duplicate := task, task
	target := model.TaskBillingTarget{TaskID: task.ID}
	before, err := GetTaskBillingReview(target)
	require.NoError(t, err)
	request := model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: "refund", ExpectedFingerprint: before.Fingerprint, Reason: "verify result", Evidence: "case 123", IdempotencyKey: "poll-race"}
	const artifact = "https://cdn.example/video.mp4"
	const body = `{"url":"https://cdn.example/video.mp4"}`
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(resume)
	result := relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Url: artifact, PluginState: []byte(`{"phase":"done"}`), ExtractUsage: func(context.Context, *relaycommon.TaskInfo) error {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return errors.New("extractUsageOnComplete failed")
	}}
	finished := make(chan error, 1)
	go func() { finished <- ApplyPolledTaskResult(t.Context(), nil, &task, 200, []byte(body), &result) }()
	select {
	case <-entered:
	case err := <-finished:
		t.Fatalf("poll ended before extraction: %v", err)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	var saved model.Task
	require.NoError(t, db.First(&saved, stale.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), saved.Status)
	assert.JSONEq(t, body, string(saved.Data))
	assert.JSONEq(t, `{"phase":"done"}`, string(saved.PrivateData.PluginState))
	assert.Equal(t, artifact, saved.PrivateData.ResultURL)
	assert.True(t, saved.BillingPending)
	assert.False(t, TaskReadyForPolling(&saved))
	assert.Zero(t, saved.PrivateData.PollFailures)
	require.NoError(t, RecoverBillingOperations(t.Context(), 10))
	require.NoError(t, db.First(&saved, saved.ID).Error)
	assert.True(t, saved.BillingPending, "live extraction must retain its settlement slot")
	assert.Empty(t, saved.PrivateData.BillingReviewReason)
	_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
	require.ErrorIs(t, err, model.ErrBillingOperationConflict)
	require.NoError(t, failTaskFromPoll(t.Context(), nil, &stale, stale.Status, "Upstream task not found"))
	won, err := expireUnconfirmedTask(t.Context(), saved.ID, time.Now().Unix())
	require.NoError(t, err)
	assert.False(t, won)
	require.NoError(t, ApplyPolledTaskResult(t.Context(), nil, &duplicate, 200, []byte(`{"duplicate":true}`), &result))
	assert.JSONEq(t, body, string(duplicate.Data))
	resume()
	require.NoError(t, <-finished)
	assert.EqualValues(t, 1, calls.Load())
	require.NoError(t, db.First(&saved, saved.ID).Error)
	assert.False(t, saved.BillingPending)
	assert.Zero(t, saved.ReferralFinalizedAt)
	assert.Equal(t, 200, saved.Quota)
	assert.NotEmpty(t, saved.PrivateData.BillingReviewReason)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 800, user.Quota)
	assert.Equal(t, 800, token.RemainQuota)
	reviews, err := ListTaskBillingReviews(10, 0)
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	request.ExpectedFingerprint = reviews[0].Fingerprint
	_, _, err = ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
	require.ErrorIs(t, err, model.ErrBillingOperationConflict)
	request.Decision, request.FinalQuota = "settle", 150
	for _, replay := range []bool{false, true} {
		_, replayed, err := ResolveTaskBillingReviewForActor(request, root.Id, common.RoleRootUser, false, "")
		require.NoError(t, err)
		assert.Equal(t, replay, replayed)
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 850, user.Quota)
	assert.Equal(t, 850, token.RemainQuota)
	require.NoError(t, db.First(&saved, saved.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), saved.Status)
	assert.Empty(t, saved.PrivateData.BillingReviewReason)
	assert.JSONEq(t, body, string(saved.Data))
	rows, err := ReadMonitorTraffic(t.Context(), 0, "all", "video", time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, rows[0].Success)
	assert.Zero(t, rows[0].Failure)
}

func TestPG18PluginImmediateAndLateDelivery(t *testing.T) {
	setupTraffic(t)
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}, &model.Log{}, &model.QuotaData{}))
	user := model.User{Username: "immediate-shared", Status: common.UserStatusEnabled, Quota: 3000}
	require.NoError(t, db.Create(&user).Error)
	const expr = `u("units") * 0.0002`
	create := func(id string, ratio float64) *model.Task {
		t.Helper()
		op := "request:shared-" + id
		_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: op, UserId: user.Id, TaskDeliveryRequired: true}, 300)
		require.NoError(t, err)
		snap := &billingexpr.BillingSnapshot{ModelName: "manual-video", GroupRatio: ratio, PluginKey: "shared", TaskUsageBilling: true, ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), UsageFacts: map[string]any{"units": 3.0}}
		return &model.Task{UserId: user.Id, TaskID: id, Platform: "shared", Quota: 300, Group: "all", SubmitTime: time.Now().Unix() - 5, Properties: model.Properties{OriginModelName: "manual-video"}, Status: model.TaskStatusSubmitted, PrivateData: model.TaskPrivateData{UpstreamTaskID: "one-job", Key: "one-account", BillingOperationKey: op, BillingContext: &model.TaskBillingContext{TieredSnapshot: snap}}}
	}
	accept := func(job *model.Task, viaSubmit bool) {
		t.Helper()
		if viaSubmit {
			info := &relaycommon.RelayInfo{TieredBillingSnapshot: job.PrivateData.BillingContext.TieredSnapshot, StartTime: time.Now()}
			info.PriceData.Quota = 300
			require.NoError(t, PersistPluginSubmission(t.Context(), job, info))
		} else {
			require.NoError(t, job.Insert())
		}
		_, _, err := model.ApplyBillingSettlement(job.PrivateData.BillingOperationKey)
		require.NoError(t, err)
		require.NoError(t, db.First(job, job.ID).Error)
	}
	queued := create("queued", 1)
	accept(queued, true)
	const video = "https://cdn.example/first.mp4"
	for _, id := range []string{"first", "replayed"} {
		job := create(id, 2)
		job.Status = model.TaskStatusSuccess
		job.FinishTime = time.Now().Unix()
		job.PrivateData.ResultURL = "https://cdn.example/" + id + ".mp4"
		job.SetData(map[string]string{"url": job.PrivateData.ResultURL})
		units := 1.0
		if id == "replayed" {
			units = 2
		}
		job.PrivateData.CompletionBilling = &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, UsageFacts: map[string]any{"units": units}}
		accept(job, true)
		assert.Equal(t, video, job.PrivateData.ResultURL)
		assert.Equal(t, 200, job.Quota)
		assert.Contains(t, string(job.Data), video)
	}
	late := create("late", 1)
	accept(late, true)
	assert.EqualValues(t, model.TaskStatusSuccess, late.Status)
	assert.Equal(t, 100, late.Quota)
	progress := create("progress", 1)
	accept(progress, false)
	require.NoError(t, ApplyPolledTaskResult(t.Context(), nil, progress, 200, []byte(`{"state":"processing"}`), &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}))
	for _, job := range []*model.Task{queued, late, progress} {
		var saved model.Task
		require.NoError(t, db.First(&saved, job.ID).Error)
		assert.EqualValues(t, model.TaskStatusSuccess, saved.Status)
		assert.Equal(t, 100, saved.Quota)
		assert.Equal(t, video, saved.PrivateData.ResultURL)
		assert.False(t, saved.BillingPending)
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 2300, user.Quota)
	assertManualTaskTraffic(t, "settle")
}

func TestPG18InterruptedTaskUsagePreservesDelivery(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.BillingOperation{}))
	task := model.Task{TaskID: "interrupted", Platform: "plugin", Status: model.TaskStatusInProgress, Quota: 200}
	require.NoError(t, task.Insert())
	task.Status, task.Data = model.TaskStatusSuccess, []byte(`{"result":"video"}`)
	result := relaycommon.TaskInfo{Status: model.TaskStatusSuccess, ExtractUsage: func(context.Context, *relaycommon.TaskInfo) error {
		t.Fatal("an interrupted hook must not be replayed")
		return nil
	}}
	delivery, err := commitPolledTerminal(&task, &result)
	require.NoError(t, err)
	require.Len(t, delivery, 1)
	// Restart after the success write, before the owner saved usage.
	require.NoError(t, db.Model(&task).UpdateColumn("updated_at", time.Now().Add(-time.Hour).Unix()).Error)
	require.NoError(t, RecoverBillingOperations(t.Context(), 10))
	var saved model.Task
	require.NoError(t, db.First(&saved, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), saved.Status)
	assert.JSONEq(t, string(task.Data), string(saved.Data))
	assert.Equal(t, 200, saved.Quota)
	assert.False(t, saved.BillingPending)
	assert.Contains(t, saved.PrivateData.BillingReviewReason, "usage")
}
