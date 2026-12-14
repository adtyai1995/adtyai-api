package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestMidjourneyTrafficPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AuditLog{}, &model.AuditIntent{}, &model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{},
		&model.BillingOperation{}, &model.BillingOperationMovement{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.AdtyBalanceLedger{},
		&model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyOperatingPrincipalEvent{}, &model.PaymentOrder{},
		&model.AdtySite{}, &model.AdtySiteCustomer{}, &model.AdtySiteEarningEvent{}, &model.AdtyAnomalyDisposition{},
	))
	cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	prior, redis, cache, logs, batch := *cfg, common.RedisEnabled, common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled
	timeout, forward := constant.TaskTimeoutMinutes, setting.MjForwardUrlEnabled
	setting.MjForwardUrlEnabled = false
	t.Cleanup(func() {
		setting.MjForwardUrlEnabled = forward
		*cfg, common.RedisEnabled, common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled = prior, redis, cache, logs, batch
		constant.TaskTimeoutMinutes = timeout
	})
	constant.TaskTimeoutMinutes = 72 * 60
	common.RedisEnabled, common.MemoryCacheEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled = false, false, true, false
	cfg.UptimeKumaEnabled, cfg.TrafficEnabled = true, true
	cfg.UptimeKumaGroups = `[{"groupId":"default","trafficScope":"group","monitorMode":"traffic"}]`
	counts := func(name string) [2]int64 {
		t.Helper()
		minutes, err := service.ReadMonitorTraffic(t.Context(), 0, "default", name, time.Now().Unix())
		require.NoError(t, err)
		var total [2]int64
		for _, minute := range minutes {
			total[0] += minute.Success
			total[1] += minute.Failure
		}
		return total
	}
	start := counts("mj_imagine")
	checkTraffic := func(success, failure int64) {
		t.Helper()
		assert.Equal(t, [2]int64{start[0] + success, start[1] + failure}, counts("mj_imagine"))
	}
	user := model.User{Username: "traffic_mj", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 1_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "mj-traffic-test", Group: "default", Status: common.TokenStatusEnabled, RemainQuota: user.Quota}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "mj-test", int64(user.Quota), 0))
	var response dto.MidjourneyResponse
	var pollResult atomic.Value
	var reply atomic.Value
	var polls, responseStatus atomic.Int32
	responseStatus.Store(http.StatusOK)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mj/task/list-by-condition" {
			polls.Add(1)
			var batch struct {
				IDs []string `json:"ids"`
			}
			if !assert.NoError(t, common.DecodeJson(r.Body, &batch)) {
				return
			}
			if body := pollResult.Load(); body != nil {
				_, _ = io.WriteString(w, body.(string))
				return
			}
			assert.Equal(t, []string{"shared"}, batch.IDs)
			if r.Header.Get("mj-api-secret") == "account-a" {
				_, _ = io.WriteString(w, `[{"id":"shared","status":"SUCCESS","imageUrl":"a.png"},{"id":"shared","status":"FAILURE"}]`)
			} else {
				_, _ = io.WriteString(w, `[{"id":"shared","status":"FAILURE"}]`)
			}
			return
		}
		w.WriteHeader(int(responseStatus.Load()))
		_, _ = io.WriteString(w, reply.Load().(string))
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{Type: constant.ChannelTypeMidjourney, Name: "mj-test", Key: "account-a\naccount-b", ChannelInfo: model.ChannelInfo{IsMultiKey: true}, Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL}
	require.NoError(t, db.Create(&channel).Error)
	sendAction := func(key, result, path, name, body string, mode int) (*dto.MidjourneyResponse, []byte) {
		t.Helper()
		reply.Store(result)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("base_url", upstream.URL)
		c.Set("channel_id", channel.Id)
		c.Set("username", user.Username)
		common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
		common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMidjourney)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, name)
		info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: name, UsingGroup: "default", RelayMode: mode, StartTime: time.Now()}
		if err := relay.RelayMidjourneySubmit(c, info); err != nil {
			return err, nil
		}
		require.Equal(t, int(responseStatus.Load()), w.Code)
		return nil, w.Body.Bytes()
	}
	send := func(key, result string) *dto.MidjourneyResponse {
		t.Helper()
		err, raw := sendAction(key, result, "/mj/submit/imagine", "mj_imagine", `{"prompt":"cat"}`, relayconstant.RelayModeMidjourneyImagine)
		if err != nil {
			return err
		}
		response = dto.MidjourneyResponse{}
		require.NoError(t, common.Unmarshal(raw, &response))
		return nil
	}
	submit := func(key, result string) {
		t.Helper()
		require.Nil(t, send(key, result))
	}
	checkDelivery := func(id, status, image string) {
		t.Helper()
		properties, ok := response.Properties.(map[string]any)
		require.True(t, ok)
		assert.Equal(t, status, properties["status"])
		assert.Equal(t, 1, response.Code)
		if image == "" {
			assert.NotContains(t, properties, "imageUrl")
		} else {
			assert.Equal(t, image, properties["imageUrl"])
			assert.NotContains(t, properties, "failReason")
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/mj/task/"+id+"/fetch", nil)
		c.Params = gin.Params{{Key: "id", Value: id}}
		c.Set("id", user.Id)
		require.Nil(t, relay.RelayMidjourneyTask(c, relayconstant.RelayModeMidjourneyTaskFetch))
		var fetched dto.MidjourneyDto
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &fetched))
		assert.Equal(t, status, fetched.Status)
		assert.Equal(t, image, fetched.ImageUrl)
		rows, err := model.GetByMJIds(user.Id, []string{id})
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		for _, row := range rows {
			assert.Equal(t, status, row.Status)
			assert.Equal(t, image, row.ImageUrl)
		}
	}
	checkBalance := func(want int) {
		t.Helper()
		require.NoError(t, db.First(&user, user.Id).Error)
		require.NoError(t, db.First(&token, token.Id).Error)
		assert.Equal(t, want, user.Quota)
		assert.Equal(t, want, token.RemainQuota)
	}
	submit("account-a", `{"code":23,"result":"shared","description":"queue full"}`)
	submit("account-a", `{"code":24,"description":"prompt blocked"}`)
	var n int64
	require.NoError(t, db.Model(&model.Task{}).Count(&n).Error)
	require.Zero(t, n)
	checkTraffic(0, 1)
	checkBalance(1_000_000)

	submit("account-a", `{"code":22,"result":"shared"}`)
	submit("account-a", `{"code":21,"result":"shared"}`)
	submit("account-b", `{"code":21,"result":"shared"}`)
	checkTraffic(0, 1)
	checkBalance(950_000)
	pending := model.GetAllUnFinishTasks()
	require.Len(t, pending, 2)
	legacy := *pending[0]
	legacy.Id, legacy.Code, legacy.Quota, legacy.BillingTokenQuota, legacy.BillingOperationKey = 0, 23, 0, 0, ""
	require.NoError(t, legacy.Insert())
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	require.Equal(t, int32(2), polls.Load())
	refusal := model.GetMidjourneyByRowAndMJId(legacy.Id, "shared")
	require.NotNil(t, refusal)
	assert.Equal(t, model.TaskStatusFailure, refusal.Status)
	assert.Empty(t, refusal.ImageUrl)
	owner := model.GetMidjourneyByRowAndMJId(pending[0].Id, "shared")
	require.NotNil(t, owner)
	assert.Equal(t, "a.png", owner.ImageUrl)
	assert.Equal(t, model.TaskStatusSuccess, owner.Status)
	other := model.GetMidjourneyByRowAndMJId(pending[1].Id, "shared")
	require.NotNil(t, other)
	assert.Equal(t, model.TaskStatusFailure, other.Status)
	assert.Equal(t, 22, owner.Code, "polling must retain the submission outcome")
	service.FailMidjourneyTasksWithoutChannel(t.Context(), pending, "missing channel")
	checkTraffic(1, 2)
	checkBalance(950_000)

	submit("account-a", `{"code":22,"result":"late"}`)
	submit("account-a", `{"code":21,"result":"late","properties":{"status":"FAILURE"}}`)
	submit("account-a", `{"code":21,"result":"late","properties":{"status":"SUCCESS","imageUrl":"late.png"}}`)
	checkDelivery("late", model.TaskStatusFailure, "")
	checkBalance(950_000)
	checkTraffic(1, 3)
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&n).Error)
	assert.Equal(t, int64(1), n)

	// Neither request can assume the row already exists. There must be one
	// owner even when two workers concurrently receive the same code 21.
	old := time.Now().Add(-73 * time.Hour)
	job := model.Midjourney{UserId: user.Id, ChannelId: channel.Id, ChannelKey: "account-a", Action: constant.MjActionImagine, MjId: "concurrent", Code: 21, SubmitTime: old.UnixMilli(), BillingPriceSnapshot: owner.BillingPriceSnapshot}
	begin, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func(task model.Midjourney) {
			<-begin
			_, err := task.InsertSubmission()
			results <- err
		}(job)
	}
	close(begin)
	for range 2 {
		require.NoError(t, <-results)
	}
	pending = model.GetAllUnFinishTasks()
	require.Len(t, pending, 1)
	stale := *pending[0]
	sweepTimedOutMidjourneyTasks(t.Context(), pending)
	applyMidjourneyPollResult(t.Context(), &stale, dto.MidjourneyDto{MjId: stale.MjId, Status: model.TaskStatusSuccess})
	checkTraffic(1, 4)

	// The original billable response may arrive after a code 21 replay. Its
	// settlement is independent, but the timeout must not count the job twice.
	submit("account-a", `{"code":21,"result":"reordered"}`)
	submit("account-a", `{"code":22,"result":"reordered"}`)
	checkBalance(900_000)
	// A legacy task with no submission code still owns its terminal result.
	job.MjId, job.Code = "", 0
	require.NoError(t, job.Insert())
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ? OR id = ?", "reordered", job.Id).Update("created_at", old.Unix()).Error)
	service.RunTaskPollingOnce(t.Context(), nil)
	service.FailMidjourneyTasksWithoutChannel(t.Context(), []*model.Midjourney{&job}, "mj_id is empty")
	checkTraffic(1, 6)
	checkBalance(950_000)
	assert.Empty(t, model.GetAllUnFinishTasks())

	submit("account-a", `{"code":1,"result":"immediate","properties":{"status":"FAILURE"}}`)
	submit("account-a", `{"code":21,"result":"cached","properties":{"status":"SUCCESS","imageUrl":"cache.png"}}`)
	submit("account-a", `{"code":21,"result":"cached","properties":{"status":"SUCCESS","imageUrl":"cache.png"}}`)
	checkTraffic(2, 7)
	checkBalance(950_000)
	assert.Empty(t, model.GetAllUnFinishTasks())

	// A 504 with a job ID counts once, when delivery or expiry wins.
	responseStatus.Store(http.StatusGatewayTimeout)
	submit("account-a", `{"code":1,"result":"ambiguous"}`)
	checkTraffic(2, 7)
	checkBalance(900_000)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "ambiguous").Update("created_at", old.Unix()).Error)
	service.RunTaskPollingOnce(t.Context(), nil)
	checkTraffic(2, 8)
	checkBalance(950_000)

	var refundLog model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeRefund).Last(&refundLog).Error)
	assert.Equal(t, "default", refundLog.Group)
	assert.Equal(t, "mj_imagine", refundLog.ModelName)
	assert.Equal(t, 50_000, refundLog.Quota)
	responseStatus.Store(http.StatusOK)

	// Each case starts from the preceding case's committed balances. A
	// recovery replay must preserve all the earlier successful charges.
	submit("account-a", `{"code":21,"result":"first","properties":{"status":"SUCCESS","imageUrl":"first.png"}}`)
	submit("account-a", `{"code":22,"result":"first","properties":{"status":"FAILURE"}}`)
	checkDelivery("first", model.TaskStatusSuccess, "first.png")
	submit("account-a", `{"code":22,"result":"first"}`)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "first").Update("created_at", old.Unix()).Error)
	service.RunTaskPollingOnce(t.Context(), nil)
	rows, err := model.GetByMJIds(user.Id, []string{"first"})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		assert.Equal(t, model.TaskStatusSuccess, row.Status)
		assert.Equal(t, "first.png", row.ImageUrl)
		if row.Code == 22 {
			assert.Equal(t, 50_000, row.Quota)
		}
	}
	checkTraffic(3, 8)
	checkBalance(850_000)

	submit("account-a", `{"code":22,"result":"missing","properties":{"status":"SUCCESS","imageUrl":"  "}}`)
	submit("account-a", `{"code":21,"result":"missing","properties":{"status":"SUCCESS"}}`)
	assert.NotContains(t, response.Properties, "status")
	pending = model.GetAllUnFinishTasks()
	require.Len(t, pending, 1)
	applyMidjourneyPollResult(t.Context(), pending[0], dto.MidjourneyDto{Status: model.TaskStatusSuccess, Progress: "100%"})
	require.Len(t, model.GetAllUnFinishTasks(), 1)
	checkTraffic(3, 8)
	applyMidjourneyPollResult(t.Context(), pending[0], dto.MidjourneyDto{Status: model.TaskStatusSuccess, ImageUrl: "ready.png"})
	checkTraffic(4, 8)
	checkBalance(800_000)

	// A stale poll and a timeout contend on separate rows of the same job.
	submit("account-a", `{"code":21,"result":"race"}`)
	submit("account-a", `{"code":22,"result":"race"}`)
	pending = model.GetAllUnFinishTasks()
	require.Len(t, pending, 2)
	begin, results = make(chan struct{}), make(chan error, 2)
	for i, task := range pending {
		go func() {
			<-begin
			next := *task
			next.Status, next.Progress, next.FinishTime = model.TaskStatusFailure, "100%", time.Now().UnixMilli()
			if i == 0 {
				next.Status, next.ImageUrl = model.TaskStatusSuccess, "race.png"
			}
			results <- service.ApplyMidjourneyUpdate(t.Context(), task, next, "Task timed out")
		}()
	}
	close(begin)
	for range 2 {
		require.NoError(t, <-results)
	}
	rows, err = model.GetByMJIds(user.Id, []string{"race"})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, rows[0].Status, rows[1].Status)
	balance := 800_000
	successes, failures := int64(4), int64(8)
	if rows[0].Status == model.TaskStatusSuccess {
		balance -= 50_000
		successes++
	} else {
		failures++
	}
	checkTraffic(successes, failures)
	checkBalance(balance)

	require.NoError(t, db.Exec(`CREATE FUNCTION fail_mj_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected MJ failure'; END $$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER fail_charge BEFORE UPDATE ON billing_operations FOR EACH ROW WHEN (NEW.kind='mj_charge' AND NEW.state='settled') EXECUTE FUNCTION fail_mj_write()`).Error)
	submit("account-a", `{"code":1,"result":"recover","properties":{"status":"FAILURE"}}`)
	failures++
	checkBalance(balance - 50_000)
	// A terminal replay can also arrive while the initial charge is pending.
	submit("account-a", `{"code":22,"result":"pending-charge"}`)
	submit("account-a", `{"code":21,"result":"pending-charge","properties":{"status":"SUCCESS","imageUrl":"b.png"}}`)
	successes++
	balance -= 50_000
	checkTraffic(successes, failures)
	require.NoError(t, db.Exec("DROP TRIGGER fail_charge ON billing_operations").Error)
	for range 2 {
		require.NoError(t, service.RecoverBillingOperations(t.Context(), 100))
	}
	checkBalance(balance)
	checkTraffic(successes, failures)
	delivered, err := model.GetByMJId(user.Id, "pending-charge")
	require.NoError(t, err)
	require.NotNil(t, delivered)
	assert.Equal(t, model.TaskStatusSuccess, delivered.Status)
	assert.Equal(t, "b.png", delivered.ImageUrl)
	assert.Equal(t, 50_000, delivered.Quota)
	assert.False(t, delivered.BillingChargePending || delivered.BillingPending)
	var recovered model.Task
	require.NoError(t, db.Where("task_id = ?", "recover").First(&recovered).Error)
	assert.Zero(t, recovered.Quota)
	assert.False(t, recovered.BillingInitialPending || recovered.BillingPending)
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("reference_id = ? AND kind = ? AND state = ?", recovered.ID, "mj_refund", model.BillingRefunded).Count(&n).Error)
	assert.Equal(t, int64(1), n)
	checkUsage := func() {
		t.Helper()
		require.NoError(t, db.First(&channel, channel.Id).Error)
		assert.Equal(t, 1_000_000-balance, user.UsedQuota)
		assert.Equal(t, int64(1_000_000-balance), channel.UsedQuota)
		var remaining int64
		require.NoError(t, db.Model(&model.AdtyFundBatch{}).Where("user_id = ?", user.Id).Select("sum(remaining)").Scan(&remaining).Error)
		assert.Equal(t, int64(balance), remaining)
	}
	checkUsage()

	root := model.User{Username: "mj-manual", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	resolve := func(target model.TaskBillingTarget, decision string, quota int) {
		t.Helper()
		view, err := service.GetTaskBillingReview(target)
		require.NoError(t, err)
		req := model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: decision, FinalQuota: quota, ExpectedFingerprint: view.Fingerprint, Reason: "delivery verified", Evidence: "provider ticket", IdempotencyKey: "review-" + decision}
		for _, repeat := range []bool{false, true} {
			_, replayed, err := service.ResolveTaskBillingReviewForActor(req, root.Id, root.Role, false, "")
			require.NoError(t, err)
			assert.Equal(t, repeat, replayed)
		}
	}
	submit("account-a", `{"code":22,"result":"manual"}`)
	pending = model.GetAllUnFinishTasks()
	require.Len(t, pending, 1)
	applyMidjourneyPollResult(t.Context(), pending[0], dto.MidjourneyDto{Status: "IN_PROGRESS", ImageUrl: "manual.png", Progress: "90%"})
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", pending[0].Id).Update("fail_reason", "billing_conflict: verify").Error)
	resolve(model.TaskBillingTarget{TaskID: int64(pending[0].Id)}, "settle", 50_000)
	confirmed := model.GetMidjourneyByRowAndMJId(pending[0].Id, "manual")
	require.NotNil(t, confirmed)
	assert.GreaterOrEqual(t, confirmed.FinishTime, confirmed.SubmitTime)
	successes++
	balance -= 50_000
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()

	responseStatus.Store(http.StatusGatewayTimeout)
	submit("account-a", `{"code":1,"result":"timeout-replay"}`)
	checkTraffic(successes, failures)
	responseStatus.Store(http.StatusOK)
	submit("account-a", `{"code":21,"result":"timeout-replay","properties":{"status":"SUCCESS","imageUrl":"delivered.png"}}`)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "timeout-replay").Update("created_at", old.Unix()).Error)
	service.RunTaskPollingOnce(t.Context(), nil)
	checkDelivery("timeout-replay", model.TaskStatusSuccess, "delivered.png")
	successes++
	balance -= 50_000
	checkBalance(balance)
	checkUsage()
	checkTraffic(successes, failures)

	// A dead initial charge must leave delivery pollable past both sweeps.
	require.NoError(t, db.Exec("CREATE TRIGGER fail_charge BEFORE UPDATE ON billing_operations FOR EACH ROW WHEN (NEW.kind='mj_charge' AND NEW.state='settled') EXECUTE FUNCTION fail_mj_write()").Error)
	submit("account-a", `{"code":21,"result":"dead"}`)
	submit("account-a", `{"code":22,"result":"dead"}`)
	require.NoError(t, db.Exec("DROP TRIGGER fail_charge ON billing_operations").Error)
	var charged model.Task
	require.NoError(t, db.Where("task_id = ? AND billing_initial_pending", "dead").First(&charged).Error)
	dead := charged.Midjourney()
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", dead.BillingOperationKey).Update("state", model.BillingDead).Error)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "dead").Updates(map[string]any{"created_at": old.Unix(), "submit_time": old.UnixMilli()}).Error)
	// Both the free replay and the blocked charge precede the next eligible
	// timeout. Even a one-row sweep must reach the unrelated job.
	later := model.Task{TaskID: "unrelated-timeout", Platform: "test", UserId: user.Id, Status: model.TaskStatusSubmitted, CreatedAt: old.Unix(), SubmitTime: old.Unix()}
	require.NoError(t, db.Create(&later).Error)
	candidates, err := model.GetTaskTimeoutCandidates(t.Context(), time.Now().Add(-72*time.Hour).Unix(), 1)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, later.ID, candidates[0].ID)
	service.RunTaskPollingOnce(t.Context(), nil)
	pollResult.Store(`[]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	checkTraffic(successes, failures)
	pollResult.Store(`[{"id":"dead","status":"SUCCESS","imageUrl":"dead.png"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	dead = model.GetMidjourneyByRowAndMJId(dead.Id, "dead")
	require.NotNil(t, dead)
	require.Equal(t, model.TaskStatusSuccess, dead.Status)
	assert.True(t, dead.BillingChargePending)
	assert.Equal(t, "dead.png", dead.ImageUrl)
	submit("account-a", `{"code":21,"result":"dead","properties":{"status":"FAILURE"}}`)
	checkDelivery("dead", model.TaskStatusSuccess, "dead.png")
	successes++
	balance -= 50_000
	checkTraffic(successes, failures)
	checkBalance(balance)
	resolve(model.TaskBillingTarget{TaskID: int64(dead.Id)}, "settle", 50_000)
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()

	responseStatus.Store(http.StatusGatewayTimeout)
	require.NoError(t, db.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION fail_mj_write()").Error)
	failed := send("account-a", `{"code":1,"result":"lost"}`)
	require.NotNil(t, failed)
	require.Equal(t, "insert_midjourney_task_failed", failed.Description)
	require.NoError(t, db.Exec("DROP TRIGGER fail_insert ON tasks").Error)
	checkTraffic(successes, failures)
	checkBalance(balance - 50_000)
	var orphan model.BillingOperation
	require.NoError(t, db.Where("reference_id = 0 AND state = ? AND task_delivery_required", model.BillingSettled).First(&orphan).Error)
	require.NoError(t, db.Model(&orphan).UpdateColumn("updated_at", old.Unix()).Error)
	resolve(model.TaskBillingTarget{OperationKey: orphan.OperationKey}, "refund", 0)
	failures++
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()
	responseStatus.Store(http.StatusOK)
	submit("account-a", `{"code":21,"result":"lost","properties":{"status":"SUCCESS","imageUrl":"not-delivered.png"}}`)
	checkDelivery("lost", model.TaskStatusFailure, "")
	checkTraffic(successes, failures)
	checkBalance(balance)

	// The original reservation survives the insert failure. The replay
	// restores that row without acquiring a second charge or a second sample.
	require.NoError(t, db.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION fail_mj_write()").Error)
	failed = send("account-a", `{"code":22,"result":"orphan-replay"}`)
	require.NotNil(t, failed)
	require.NoError(t, db.Exec("DROP TRIGGER fail_insert ON tasks").Error)
	checkBalance(balance - 50_000)
	var unbound model.BillingOperation
	require.NoError(t, db.Where("reference_id = 0 AND state = ? AND task_delivery_required", model.BillingSettled).First(&unbound).Error)
	assert.NotContains(t, unbound.BillingContext, "account-a")
	require.NoError(t, db.Model(&unbound).UpdateColumn("updated_at", old.Unix()).Error)
	target := model.TaskBillingTarget{OperationKey: unbound.OperationKey}
	view, err := service.GetTaskBillingReview(target)
	require.NoError(t, err)
	_, _, err = service.ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: "settle", FinalQuota: 50_000,
		ExpectedFingerprint: view.Fingerprint, Reason: "checked", Evidence: "ticket", IdempotencyKey: "no-image"}, root.Id, root.Role, false, "")
	require.ErrorIs(t, err, model.ErrBillingOperationConflict)
	checkTraffic(successes, failures)
	submit("account-a", `{"code":21,"result":"orphan-replay","properties":{"status":"FAILURE"}}`)
	submit("account-a", `{"code":21,"result":"orphan-replay","properties":{"status":"SUCCESS","imageUrl":"replay.png"}}`)
	checkDelivery("orphan-replay", model.TaskStatusFailure, "")
	for range 2 {
		require.NoError(t, service.RecoverBillingOperations(t.Context(), 100))
	}
	failures++
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()

	require.NoError(t, db.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION fail_mj_write()").Error)
	failed = send("account-a", `{"code":22,"result":"failed-before-insert","properties":{"status":"FAILURE"}}`)
	require.NotNil(t, failed)
	require.NoError(t, db.Exec("DROP TRIGGER fail_insert ON tasks").Error)
	checkBalance(balance - 50_000)
	for range 2 {
		require.NoError(t, service.RecoverBillingOperations(t.Context(), 100))
	}
	failures++
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()
	submit("account-a", `{"code":21,"result":"failed-before-insert","properties":{"status":"SUCCESS","imageUrl":"invalid.png"}}`)
	checkDelivery("failed-before-insert", model.TaskStatusFailure, "")
	checkTraffic(successes, failures)

	submit("account-a", `{"code":22,"result":"two-reservations"}`)
	submit("account-a", `{"code":1,"result":"two-reservations"}`)
	checkBalance(balance - 100_000)
	submit("account-a", `{"code":21,"result":"two-reservations","properties":{"status":"FAILURE"}}`)
	checkDelivery("two-reservations", model.TaskStatusFailure, "")
	failures++
	checkTraffic(successes, failures)
	checkBalance(balance)
	checkUsage()

	// An accepted charge can lose its insert after the owner was created.
	// No client replay should be needed to refund it or log it once.
	loseInsert := func(body string) model.BillingOperation {
		t.Helper()
		require.NoError(t, db.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION fail_mj_write()").Error)
		err := send("account-a", body)
		require.NoError(t, db.Exec("DROP TRIGGER fail_insert ON tasks").Error)
		require.NotNil(t, err)
		require.Equal(t, "insert_midjourney_task_failed", err.Description)
		var op model.BillingOperation
		require.NoError(t, db.Where("reference_id = 0 AND state = ? AND task_delivery_required", model.BillingSettled).First(&op).Error)
		return op
	}
	recoverTwice := func() {
		t.Helper()
		for range 2 {
			require.NoError(t, service.RecoverBillingOperations(t.Context(), 100))
		}
	}
	logsFor := func(kind int) int64 {
		t.Helper()
		var num int64
		require.NoError(t, db.Model(&model.Log{}).Where("type = ?", kind).Count(&num).Error)
		return num
	}
	debits, refunds := logsFor(model.LogTypeConsume), logsFor(model.LogTypeRefund)
	submit("account-a", `{"code":22,"result":"two-paid"}`)
	loseInsert(`{"code":1,"result":"two-paid"}`)
	checkBalance(balance - 100000)
	pollResult.Store(`[{"id":"two-paid","status":"FAILURE"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	recoverTwice()
	checkBalance(balance)
	checkUsage()
	failures++
	checkTraffic(successes, failures)
	assert.Equal(t, debits+2, logsFor(model.LogTypeConsume))
	assert.Equal(t, refunds+2, logsFor(model.LogTypeRefund))
	loseInsert(`{"code":1,"properties":{"status":"FAILURE"}}`)
	recoverTwice()
	checkBalance(balance)
	checkUsage()
	failures++
	checkTraffic(successes, failures)
	assert.Equal(t, debits+3, logsFor(model.LogTypeConsume))
	assert.Equal(t, refunds+3, logsFor(model.LogTypeRefund))

	// Retrying an unbound charge after the initial settlement also failed
	// owns exactly one debit log and the matching failure refund.
	require.NoError(t, db.Exec("CREATE TRIGGER fail_insert BEFORE INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION fail_mj_write()").Error)
	require.NoError(t, db.Exec("CREATE TRIGGER fail_unbound BEFORE UPDATE ON billing_operations FOR EACH ROW WHEN (NEW.kind='request' AND NEW.state='settled') EXECUTE FUNCTION fail_mj_write()").Error)
	failure := send("account-a", `{"code":1,"result":"retry-unbound","properties":{"status":"FAILURE"}}`)
	require.NotNil(t, failure)
	require.Equal(t, "insert_midjourney_task_failed", failure.Description)
	require.NoError(t, db.Exec("DROP TRIGGER fail_insert ON tasks").Error)
	require.NoError(t, db.Exec("DROP TRIGGER fail_unbound ON billing_operations").Error)
	checkBalance(balance - 50000)
	recoverTwice()
	checkBalance(balance)
	checkUsage()
	failures++
	checkTraffic(successes, failures)
	assert.Equal(t, debits+4, logsFor(model.LogTypeConsume))
	assert.Equal(t, refunds+4, logsFor(model.LogTypeRefund))

	// A provider failure was already durable, but its insert rolled back.
	// A contradictory poll must not win the race with the recovery worker.
	submit("account-a", `{"code":22,"result":"failed-early"}`)
	loseInsert(`{"code":1,"result":"failed-early","properties":{"status":"FAILURE"}}`)
	pollResult.Store(`[{"id":"failed-early","status":"SUCCESS","imageUrl":"late.png"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	submit("account-a", `{"code":21,"result":"failed-early"}`)
	checkDelivery("failed-early", model.TaskStatusFailure, "")
	checkBalance(balance)
	failures++
	checkTraffic(successes, failures)

	// The delivery existed before the orphan. Both manual and automatic
	// recovery must reuse it, including the frozen price and original payer.
	for _, id := range []string{"known-auto", "known-manual"} {
		submit("account-a", `{"code":21,"result":"`+id+`","properties":{"status":"SUCCESS","imageUrl":"ready.png"}}`)
		op := loseInsert(`{"code":22,"result":"` + id + `"}`)
		if id == "known-manual" {
			require.NoError(t, db.Model(&op).UpdateColumn("updated_at", old.Unix()).Error)
			resolve(model.TaskBillingTarget{OperationKey: op.OperationKey}, "settle", 50000)
		}
		recoverTwice()
		paid, err := model.GetBillingOperation(op.OperationKey)
		require.NoError(t, err)
		require.Positive(t, paid.ReferenceId)
		row := model.GetMidjourneyByRowAndMJId(int(paid.ReferenceId), id)
		require.NotNil(t, row)
		assert.Equal(t, "ready.png", row.ImageUrl)
		assert.True(t, row.TrafficExcluded)
		successes++
		balance -= 50000
		checkBalance(balance)
		checkTraffic(successes, failures)
	}

	responseStatus.Store(504)
	submit("account-a", `{"code":1,"result":"delivered-504","properties":{"status":"SUCCESS","imageUrl":"instant.png"}}`)
	checkDelivery("delivered-504", model.TaskStatusSuccess, "instant.png")
	successes++
	balance -= 50000
	submit("account-a", `{"code":23,"result":"delivered-504"}`)
	responseStatus.Store(200)
	checkBalance(balance)
	failures++
	checkTraffic(successes, failures)
	rows, err = model.GetByMJIds(user.Id, []string{"delivered-504"})
	require.NoError(t, err)
	require.Len(t, rows, 1)

	submit("account-a", `{"code":22,"result":"draft"}`)
	pollResult.Store(`[{"id":"draft","status":"IN_PROGRESS","progress":"25%","imageUrl":"draft.png"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "draft").Update("created_at", old.Unix()).Error)
	service.RunTaskPollingOnce(t.Context(), nil)
	submit("account-a", `{"code":21,"result":"draft","properties":{"status":"SUCCESS","imageUrl":"late.png"}}`)
	checkDelivery("draft", model.TaskStatusFailure, "")
	checkBalance(balance)
	failures++
	checkTraffic(successes, failures)

	// The provider can use the exact same English text as the local sweep.
	require.NoError(t, db.Exec("CREATE TRIGGER fail_charge BEFORE UPDATE ON billing_operations FOR EACH ROW WHEN (NEW.kind='mj_charge' AND NEW.state='settled') EXECUTE FUNCTION fail_mj_write()").Error)
	submit("account-a", `{"code":22,"result":"provider-timeout"}`)
	require.NoError(t, db.Exec("DROP TRIGGER fail_charge ON billing_operations").Error)
	provider, err := model.GetByMJId(user.Id, "provider-timeout")
	require.NoError(t, err)
	require.NotNil(t, provider)
	require.NoError(t, db.Model(&model.BillingOperation{}).Where("operation_key = ?", provider.BillingOperationKey).Update("state", model.BillingDead).Error)
	pollResult.Store(`[{"id":"provider-timeout","status":"FAILURE","failReason":"Task timed out"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	provider, err = model.GetByMJId(user.Id, "provider-timeout")
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusFailure, provider.Status)
	checkBalance(balance - 50000)
	resolve(model.TaskBillingTarget{TaskID: int64(provider.Id)}, "refund", 0)
	checkBalance(balance)
	failures++
	checkTraffic(successes, failures)

	// Multiple identities with the same provider ID cannot be selected by
	// ID alone. A response with an action may only finish that action.
	submit("account-a", `{"code":22,"result":"actions"}`)
	mjErr, _ := sendAction("account-a", `{"code":22,"result":"actions"}`, "/mj/submit/blend", "mj_blend", `{"base64Array":["a","b"]}`, relayconstant.RelayModeMidjourneyBlend)
	require.Nil(t, mjErr)
	pollResult.Store(`[{"id":"actions","status":"SUCCESS","imageUrl":"unknown.png"},{"id":"actions","action":"IMAGINE","status":"SUCCESS","imageUrl":"cat.png"},{"id":"actions","action":"BLEND","status":"FAILURE"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	rows, err = model.GetByMJIds(user.Id, []string{"actions"})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "cat.png", rows[0].ImageUrl)
	assert.Equal(t, model.TaskStatusFailure, rows[1].Status)
	assert.Empty(t, rows[1].ImageUrl)
	balance -= 50000
	checkBalance(balance)
	successes++
	checkTraffic(successes, failures)
	assert.Equal(t, [2]int64{0, 1}, counts("mj_blend"))
	for _, id := range []string{"shared", "actions"} {
		for _, mode := range []int{relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition, relayconstant.RelayModeMidjourneyTaskImageSeed} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/mj/task/list-by-condition", strings.NewReader(`{"ids":["`+id+`"]}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("id", user.Id)
			c.Params = gin.Params{{Key: "id", Value: id}}
			var failure *dto.MidjourneyResponse
			if mode == relayconstant.RelayModeMidjourneyTaskImageSeed {
				failure = relay.RelayMidjourneyTaskImageSeed(c)
			} else {
				failure = relay.RelayMidjourneyTask(c, mode)
			}
			require.NotNil(t, failure)
			assert.Equal(t, "ambiguous_midjourney_task_id", failure.Description)
		}
		failure, _ := sendAction("account-a", "", "/mj/submit/video", "mj_video", `{"taskId":"`+id+`"}`, relayconstant.RelayModeMidjourneyVideo)
		require.NotNil(t, failure)
		assert.Equal(t, "ambiguous_midjourney_task_id", failure.Description)
	}
	jobs, err := model.LookupMidjourneyJobs(user.Id, []string{"two-paid"})
	require.NoError(t, err)
	require.Len(t, jobs, 1)

	mjErr, raw := sendAction("account-a", `{"code":1,"result":[]}`, "/mj/submit/upload-discord-images", "mj_upload", `{"base64Array":["a"]}`, relayconstant.RelayModeMidjourneyUpload)
	require.Nil(t, mjErr)
	assert.Equal(t, "FAILURE", gjson.GetBytes(raw, "properties.status").String())
	assert.Equal(t, [2]int64{0, 1}, counts("mj_upload"))
	checkBalance(balance)
	mjErr, raw = sendAction("account-a", `{"code":1,"result":["ok.png"]}`, "/mj/submit/upload-discord-images", "mj_upload", `{"base64Array":["a"]}`, relayconstant.RelayModeMidjourneyUpload)
	require.Nil(t, mjErr)
	assert.Equal(t, "ok.png", gjson.GetBytes(raw, "result.0").String())
	assert.Equal(t, [2]int64{1, 1}, counts("mj_upload"))
	mjErr, raw = sendAction("account-a", `{"code":1,"result":"text","properties":{"status":"SUCCESS"}}`, "/mj/submit/describe", "mj_describe", `{"base64":"a"}`, relayconstant.RelayModeMidjourneyDescribe)
	require.Nil(t, mjErr)
	assert.False(t, gjson.GetBytes(raw, "properties.status").Exists())
	assert.Equal(t, [2]int64{}, counts("mj_describe"))
	pollResult.Store(`[{"id":"text","status":"SUCCESS","promptEn":"a kitten"}]`)
	runMidjourneyTaskUpdateOnce(t.Context(), nil)
	assert.Equal(t, [2]int64{1, 0}, counts("mj_describe"))
	balance -= 50000
	checkBalance(balance)
	checkUsage()
}
