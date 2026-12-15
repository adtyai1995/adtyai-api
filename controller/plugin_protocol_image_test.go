package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageProtocolDisconnectCancelsDefaultDownload(t *testing.T) {
	previous := system_setting.GetFetchSetting()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"fetch_setting.enable_ssrf_protection": "false"}))
	previousWorker := system_setting.WorkerUrl
	system_setting.WorkerUrl = ""
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": strconv.FormatBool(previous.EnableSSRFProtection),
		}))
		system_setting.WorkerUrl = previousWorker
	})
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("synthetic image bytes"))
		}
	}))
	clientCtx, cancelClient := context.WithCancel(context.Background())
	done := make(chan struct{})
	launched := false
	t.Cleanup(func() {
		cancelClient()
		close(release)
		server.Close()
		if launched {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("image protocol worker did not stop after releasing the fixture")
			}
		}
	})
	const source = `export const meta={apiVersion:1,key:"cancel-image",name:"Cancel image",version:"1.0.0",author:{name:"Test"},models:["image"],fetchMode:"per_task",protocols:["openai_image"]};
export const protocols={openai_image:{decodeRequest(){return {kind:"submit",model:"image",requestBody:{}};},render(ctx,task){return task.data;}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{}};}
export function parseSubmitResponse(){return {taskId:"upstream-image",taskData:{}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/query"};}
export function parseTaskResult(){return {status:"SUCCESS"};}`
	plugin, err := jsplugin.NewRegistry().Register(source, jsplugin.Options{Key: "cancel-image"})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil).WithContext(clientCtx)
	c.Set(jsplugin.ContextKeyProtocolRequest, jsplugin.ProtocolRequestContext{
		Protocol: "openai_image", RouteRequestContext: jsplugin.RouteRequestContext{
			Body: map[string]any{"kind": "json", "value": map[string]any{"response_format": "b64_json"}},
		},
	})
	task := &model.Task{TaskID: "durable-image", Platform: constant.TaskPlatform(plugin.Meta.Key), Status: model.TaskStatusSuccess}
	task.SetData(map[string]any{"data": []any{map[string]any{"url": server.URL + "/image.png"}}})
	deps := defaultPluginProtocolBridgeDeps()
	deps.submit = func(_ *gin.Context, info *relaycommon.RelayInfo) (*taskSubmissionOutcome, *dto.TaskError) {
		return &taskSubmissionOutcome{Task: task, RelayInfo: info}, nil
	}
	launched = true
	go func() {
		defer close(done)
		serveTaskPluginImageProtocol(c, jsplugin.PinnedEndpoint{Plugin: plugin, Protocol: "openai_image"}, deps)
	}()
	deadline, cancelDeadline := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDeadline()
	select {
	case <-started:
	case <-done:
		t.Fatalf("image download was not attempted: %s", recorder.Body.String())
	case <-deadline.Done():
		t.Fatal("image download did not reach the local fixture")
	}
	cancelClient()
	select {
	case <-canceled:
	case <-deadline.Done():
		t.Fatal("canceling the image client did not cancel the active download")
	}
	select {
	case <-done:
	case <-deadline.Done():
		t.Fatal("the image bridge did not return after download cancellation")
	}
	assert.Empty(t, recorder.Body.String())
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), task.Status)
	assert.Equal(t, "durable-image", task.TaskID)
}

func TestPG18ImageProtocolWaitUsesDurableWinner(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	for _, timing := range []string{"before_poll", "during_poll"} {
		t.Run(timing, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			submitted := model.Task{UserId: 8, Platform: "alibaba", TaskID: timing, Status: model.TaskStatusSubmitted, BillingInitialPending: true, Quota: 500}
			require.NoError(t, db.Create(&submitted).Error)
			// Mimic the row changed by settlement while the caller holds the insert snapshot.
			require.NoError(t, db.Model(&model.Task{}).Where("id = ?", submitted.ID).Updates(map[string]any{"billing_initial_pending": false, "quota": 300}).Error)
			complete := func() {
				var winner model.Task
				require.NoError(t, db.First(&winner, submitted.ID).Error)
				winner.Status = model.TaskStatusSuccess
				winner.SetData(map[string]any{"images": []string{"winner.png"}})
				won, err := winner.UpdateWithStatus(model.TaskStatusSubmitted)
				require.NoError(t, err)
				require.True(t, won)
			}
			if timing == "before_poll" {
				complete()
			}
			deps := defaultPluginProtocolBridgeDeps()
			deps.submissionTimeout, deps.imagePollInterval = 2*time.Second, time.Millisecond
			polls := 0
			deps.pollTask = func(ctx context.Context, current *model.Task) error {
				polls++
				require.Equal(t, "during_poll", timing)
				require.False(t, current.BillingInitialPending)
				require.Equal(t, 300, current.Quota)
				complete()
				return service.ApplyPolledTaskResult(ctx, nil, current, http.StatusOK, []byte(`{"status":"failed"}`), &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "lost CAS"})
			}
			require.Nil(t, waitTaskPluginImageTask(c, &submitted, deps))
			assert.Equal(t, timing == "during_poll", polls == 1)
			assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), submitted.Status)
			assert.JSONEq(t, `{"images":["winner.png"]}`, string(submitted.Data))
			assert.Equal(t, 300, submitted.Quota)
		})
	}
}

func TestPG18BatchOnlyImageWaitAndDuplicateIDs(t *testing.T) {
	db, _, registry := setupPG18TaskPluginLifecycle(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundAllocation{}, &model.QuotaData{},
		&model.AdtyOperatingPrincipalEvent{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyAnomalyDisposition{}))
	cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	old, cache := *cfg, common.MemoryCacheEnabled
	t.Cleanup(func() { *cfg, common.MemoryCacheEnabled = old, cache })
	common.MemoryCacheEnabled = false
	group := "batch-" + common.GetUUID()[:8]
	cfg.UptimeKumaEnabled, cfg.TrafficEnabled = true, true
	cfg.UptimeKumaGroups = `[{"groupId":"` + group + `","trafficScope":"group","monitorMode":"traffic"}]`
	finish := time.Now().Add(-2 * time.Minute).Unix()
	const source = `export const meta={apiVersion:1,key:"batch-images",name:"Batch images",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"batch",protocols:["openai_image"]};
export const protocols={openai_image:{decodeRequest(){return {kind:"submit",model:"m"};},render(ctx,task){return {data:[{url:task.data.url}]};}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/create"};}
export function parseSubmitResponse(ctx,resp){return {taskId:resp.body.id};}
export function buildBatchQueryRequest(ctx,tasks){return {url:ctx.baseUrl+"/images/"+tasks.map(t=>t.taskId).join(","),headers:{"X-Account":ctx.apiKey}};}
export function parseBatchResult(ctx,body){return body.map(item=>({taskId:item.id,status:"SUCCESS",data:item,url:item.url,finishTime:item.finishTime}));}`
	plugin, err := registry.Register(source, jsplugin.Options{Key: "batch-images"})
	require.NoError(t, err)
	registry.CacheVersion(plugin)
	var mu sync.Mutex
	var queries []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		account := r.Header.Get("X-Account")
		ids := strings.TrimPrefix(r.URL.Path, "/images/")
		mu.Lock()
		queries = append(queries, account+"/"+ids)
		mu.Unlock()
		var response []map[string]any
		for id := range strings.SplitSeq(ids, ",") {
			if id == "empty" {
				response = append(response, map[string]any{"id": id, "finishTime": finish})
				continue
			}
			response = append(response, map[string]any{"id": id, "url": fmt.Sprintf("https://cdn.example/%s/%s.png", account, id), "finishTime": finish})
			if id == "conflict" {
				response = append(response, map[string]any{"id": id, "url": "https://cdn.example/ambiguous.png"})
			}
		}
		data, err := common.Marshal(response)
		assert.NoError(t, err)
		_, _ = w.Write(data)
	}))
	defer upstream.Close()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	ch := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "batch images", Key: "account-one", BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	user := model.User{Id: 100, Username: "batch-customer", Status: common.UserStatusEnabled, Quota: 1000}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "image-funds", 1000, 0))
	jobs := map[string]*model.Task{}
	create := func(public, id, account string) *model.Task {
		t.Helper()
		op := "request:batch-image-" + public
		_, err := model.ReserveBillingOperation(model.BillingOperation{OperationKey: op, UserId: user.Id, TaskDeliveryRequired: true}, 100)
		require.NoError(t, err)
		job := &model.Task{TaskID: public, Platform: "batch-images", Group: group, SubmitTime: finish-10, UserId: user.Id, ChannelId: ch.Id, Status: model.TaskStatusSubmitted, Quota: 100,
			Properties: model.Properties{OriginModelName: "m"}, PrivateData: model.TaskPrivateData{Key: account, UpstreamTaskID: id, BillingOperationKey: op,
				Execution:      &model.TaskExecutionSnapshot{RequestPath: "/v1/images/generations", TaskPlugin: &model.TaskPluginSnapshot{Key: "batch-images", Version: plugin.Meta.Version}},
				BillingContext: &model.TaskBillingContext{PerCallBilling: true}}}
		require.NoError(t, job.Insert())
		_, _, err = model.ApplyBillingSettlement(op)
		require.NoError(t, err)
		require.NoError(t, db.First(job, job.ID).Error)
		jobs[public] = job
		return job
	}
	create("a", "shared", "one")
	create("b", "shared", "one")
	create("c", "other", "one")
	create("d", "shared", "two")
	create("e", "conflict", "two")
	create("f", "empty", "one")
	service.DispatchPlatformUpdate(t.Context(), "batch-images", map[int][]string{ch.Id: {"a", "b", "c", "d", "e", "f"}}, jobs)
	for _, job := range jobs {
		var saved model.Task
		require.NoError(t, db.First(&saved, job.ID).Error)
		if job.GetUpstreamTaskID() == "conflict" {
			assert.EqualValues(t, model.TaskStatusSubmitted, saved.Status)
			assert.Equal(t, 1, saved.PrivateData.PollFailures)
			continue
		}
		if job.GetUpstreamTaskID() == "empty" {
			assert.EqualValues(t, model.TaskStatusFailure, saved.Status)
			assert.Zero(t, saved.Quota)
			assert.Empty(t, saved.PrivateData.ResultURL)
			assert.False(t, saved.BillingPending)
			continue
		}
		assert.EqualValues(t, model.TaskStatusSuccess, saved.Status)
		assert.Equal(t, "https://cdn.example/"+job.PrivateData.Key+"/"+job.GetUpstreamTaskID()+".png", saved.PrivateData.ResultURL)
		assert.False(t, saved.BillingPending)
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 500, user.Quota) // four delivered submissions and one pending reservation
	for _, modelName := range []string{"m", ""} {
		rows, err := service.ReadMonitorTraffic(t.Context(), 0, group, modelName, finish)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, finish, rows[0].FirstAt)
		assert.EqualValues(t, 3, rows[0].Success) // one observation per upstream identity
		assert.EqualValues(t, 1, rows[0].Failure)
	}
	image := create("inline", "waiting", "two")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	deps := defaultPluginProtocolBridgeDeps()
	deps.submissionTimeout, deps.imagePollInterval = 3*time.Second, time.Millisecond
	require.Nil(t, waitTaskPluginImageTask(c, image, deps))
	assert.EqualValues(t, model.TaskStatusSuccess, image.Status)
	assert.Equal(t, "https://cdn.example/two/waiting.png", image.PrivateData.ResultURL)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"one/shared,other,empty", "two/shared,conflict", "two/waiting"}, queries)
}
