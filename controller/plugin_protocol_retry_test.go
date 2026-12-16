package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const retryProtocolPlugin = `
export const meta = {
  apiVersion:1, key:"PROVIDER", name:"PROVIDER", version:"1.0.0", author:{name:"Test"},
  models:["shared-retry","mapped-b"], fetchMode:"per_task",
  protocols:["openai_image", {name:"openai_responses", supports:["sync","stream","background"]}],
  usageSchema:{
    units:{type:"number",unit:"UNIT",description:{en:"Generation unit price",zh:"生成单价"}},
    premium:{type:"boolean",description:{en:"Premium quality enabled",zh:"启用高画质"}}
  }
};
function decodeRequest(ctx) {
  const intent = {kind:"submit",model:ctx.model};
  if (meta.key === "retry-a") {
    intent.requestBody = {provider:meta.key};
    intent.action = "first-provider";
  }
  if (ctx.body.value.origin) intent.originTaskIds = [ctx.body.value.origin];
  return intent;
}
function output(ctx,task){return meta.key+"/"+task.data.vendor;}
export const protocols = {
  openai_image:{decodeRequest,render(ctx,task){return {data:[{url:"https://example.invalid/"+output(ctx,task)}]};}},
  openai_responses:{decodeRequest,
    renderFinal(ctx,task){return utils.protocol.renderResponsesFinal(output(ctx,task));},
    renderEvents(ctx,task,state){return utils.protocol.renderProgressEvents(ctx,task,state,{outputText:output});}}
};
export function buildSubmitRequest(ctx){
  if (meta.key !== "retry-a" && (ctx.requestBody || ctx.action)) throw new Error("previous intent leaked");
  return {method:"POST",url:ctx.baseUrl+"/"+meta.key,body:{}};
}
export function parseSubmitResponse(ctx,res){
  if (res.body.code) throw new Error("rejected");
  const result = {taskId:"private-job",taskData:res.body};
  if (!res.body.pending) result.immediate = {status:"SUCCESS",progress:"100%"};
  return result;
}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/query/"+meta.key};}
export function parseTaskResult(ctx,body){return {status:"SUCCESS",url:"https://example.invalid/"+meta.key+"/"+body.vendor};}
export function extractUsage(){return {units:1,premium:PREMIUM};}
export function extractUsageOnComplete(){return {units:2};}`

func TestPG18TaskPluginRetryContract(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedControllerPG18DB(t)
	model.InitColumnNames()
	model.ResetAdtyTableExistsCache()
	t.Cleanup(model.ResetAdtyTableExistsCache)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.AdtyGroup{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Task{}, &model.TaskPlugin{}, &model.Log{}, &model.Option{},
		&model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.AdtyOperatingPrincipalEvent{}, &model.PaymentOrder{},
		&model.AdtySiteEarningEvent{}, &model.AdtySite{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyBalanceLedger{}, &model.AdtyAnomalyDisposition{}))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	oldAdaptor := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	t.Cleanup(func() { service.GetTaskAdaptorFunc = oldAdaptor })
	oldRegistry, oldRetries, oldLogs := jsplugin.DefaultRegistry, common.RetryTimes, constant.ErrorLogEnabled
	oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldPrices, err := common.Marshal(billing_setting.GetPluginBillingExprCopy())
	require.NoError(t, err)
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	constant.ErrorLogEnabled = false
	t.Cleanup(func() {
		jsplugin.DefaultRegistry, common.RetryTimes, constant.ErrorLogEnabled = oldRegistry, oldRetries, oldLogs
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
		service.ResetChannelCooldowns()
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: string(oldPrices)}))
	})
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	const price = `u("premium") ? u("units") * 0.0004 : u("units") * 0.0002`
	const images = "/v1/images/generations"
	const responses = "/v1/responses"
	for _, tc := range []struct {
		name, path, flags, priceB, unitB, winner string
	}{
		{"DataInspectionFailed", images, "", price, "count", "retry-b"},
		{"insufficient_quota", images, "", price, "count", "retry-b"},
		{"different price", images, "", `u("units") * 0.0006`, "count", ""},
		{"same estimate different settlement", images, "", `u("units") == 1 ? 0.0002 : 0.001`, "count", ""},
		{"different unit", images, "", price, "second", ""},
		{"different option", images, `,"premium":true`, price, "count", ""},
		{"no candidate price", images, "", "", "count", ""},
		{"origin channel only once", images, `,"origin":"task_prior"`, price, "count", ""},
		{"image", images, "", price, "count", "retry-b"},
		{"polled image", images, `,"async":true`, price, "count", "retry-b"},
		{"image edit", "/v1/images/edits", "", price, "count", "retry-b"},
		{"skip incompatible without spending retry", images, "", `u("units") * 0.0001`, "count", "retry-c"},
		{"sync", responses, "", price, "count", "retry-b"},
		{"stream", responses, `,"stream":true`, price, "count", "retry-b"},
		{"background", responses, `,"background":true`, price, "count", "retry-b"},
		{"background stream", responses, `,"background":true,"stream":true`, price, "count", "retry-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.RetryTimes = 1
			service.ResetChannelCooldowns()
			polled := strings.Contains(tc.flags, `"async"`)
			embedded := tc.name == "DataInspectionFailed" || tc.name == "insufficient_quota"
			jsplugin.DefaultRegistry = jsplugin.NewRegistry()
			user := model.User{Username: common.GetUUID()[:12], Status: common.UserStatusEnabled, Quota: 10000}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{Key: common.GetUUID(), UserId: user.Id, Status: common.TokenStatusEnabled, RemainQuota: 10000, Group: "default"}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), user.Username, 10000, 0))
			var mu sync.Mutex
			var calls []string
			var accepted model.BillingOperation
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				key := strings.TrimPrefix(r.URL.Path, "/")
				calls = append(calls, key)
				w.Header().Set("Content-Type", "application/json")
				if key == "retry-a" {
					assert.NoError(t, db.Where("user_id = ?", user.Id).First(&accepted).Error)
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"message":"busy"}`)
					return
				}
				if embedded {
					fmt.Fprintf(w, `{"code":%q}`, tc.name)
					return
				}
				if polled && r.Method == http.MethodPost {
					fmt.Fprint(w, `{"pending":true}`)
					return
				}
				fmt.Fprintf(w, `{"vendor":%q}`, strings.TrimPrefix(key, "query/"))
			}))
			defer upstream.Close()
			prices := map[string]string{}
			keys := []string{"retry-a", "retry-b"}
			if tc.winner == "retry-c" {
				keys = append(keys, tc.winner)
			}
			for i, key := range keys {
				unit, expr, premium := "count", price, "false"
				if key == "retry-b" {
					unit, expr = tc.unitB, tc.priceB
					if strings.Contains(tc.flags, "premium") {
						premium = "true"
					}
				}
				plugin, err := jsplugin.DefaultRegistry.Register(strings.NewReplacer("PROVIDER", key, "UNIT", unit, "PREMIUM", premium).Replace(retryProtocolPlugin), jsplugin.Options{Key: key})
				require.NoError(t, err)
				jsplugin.DefaultRegistry.CacheVersion(plugin)
				ch := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: key, Status: common.ChannelStatusEnabled, Key: "local-test", BaseURL: &upstream.URL,
					Group: "default", Models: "shared-retry", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(float64(i + 1)), AutoBan: common.GetPointer(0)}
				pricingModel := "shared-retry"
				if key == "retry-b" {
					pricingModel = "mapped-b"
					ch.ModelMapping = common.GetPointer(`{"shared-retry":"mapped-b"}`)
				}
				if expr != "" {
					prices[billing_setting.PluginBillingExprKey(key, pricingModel)] = expr
				}
				ch.SetSetting(dto.ChannelSettings{TaskPluginKey: key})
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, ch.AddAbilities(db))
				t.Cleanup(func() {
					require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", ch.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
				})
				if i == 0 && strings.Contains(tc.flags, "origin") {
					require.NoError(t, db.Create(&model.Task{TaskID: "task_prior", UserId: user.Id, Platform: "retry-a", ChannelId: ch.Id, Status: model.TaskStatusSuccess}).Error)
				}
			}
			encoded, err := common.Marshal(prices)
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: string(encoded)}))
			engine := gin.New()
			engine.Use(func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
				common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				c.Next()
			})
			engine.POST(tc.path, middleware.RouteTaskPluginEndpoint(), middleware.PrepareTaskPluginEndpoint(), middleware.Distribute(), func(c *gin.Context) {
				if polled {
					pinned, ok := common.GetContextKeyType[jsplugin.PinnedEndpoint](c, jsplugin.ContextKeyPinnedEndpoint)
					require.True(t, ok)
					serveTaskPluginImageProtocol(c, pinned, pluginProtocolBridgeDeps{imagePollInterval: time.Millisecond, submissionTimeout: 3 * time.Second})
					return
				}
				RelayTaskPluginEndpoint(c, func(*gin.Context) { t.Fatal("unexpected relay fallback") })
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"model":"shared-retry","prompt":"test"`+tc.flags+`}`))
			req.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(rec, req)
			mu.Lock()
			defer mu.Unlock()
			wantCalls := []string{"retry-a"}
			if tc.winner != "" {
				wantCalls = append(wantCalls, tc.winner)
			}
			if polled {
				wantCalls = append(wantCalls, "query/"+tc.winner)
			}
			require.Equal(t, wantCalls, calls, rec.Body.String())
			require.Equal(t, 100, accepted.ReservedQuota)
			var operations []model.BillingOperation
			require.NoError(t, db.Where("user_id = ? AND kind = ?", user.Id, "request").Find(&operations).Error)
			require.Len(t, operations, 1)
			op := operations[0]
			require.NotNil(t, accepted.RequestPriceSnapshot())
			require.NotNil(t, op.RequestPriceSnapshot())
			if embedded {
				// An ambiguous submission has no final consumption until review.
				require.Equal(t, model.BillingSettlePending, op.State)
				assert.Equal(t, accepted.RequestPriceSnapshot(), op.RequestPriceSnapshot())
			} else {
				assert.Equal(t, accepted.RequestPriceSnapshot().WithConsumedQuota(op.AppliedQuota), op.RequestPriceSnapshot())
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			var tasks []model.Task
			require.NoError(t, db.Where("user_id = ? AND task_id <> ?", user.Id, "task_prior").Find(&tasks).Error)
			if embedded {
				require.Len(t, tasks, 1)
				task := tasks[0]
				require.EqualValues(t, model.TaskStatusSubmitted, task.Status)
				require.Empty(t, task.Data)
				assert.Equal(t, tc.name == "DataInspectionFailed", task.PrivateData.SubmitTrafficExcluded)
				require.NoError(t, db.AutoMigrate(&model.AuditIntent{}, &model.AuditLog{}))
				root := model.User{Username: common.GetUUID()[:12], Status: common.UserStatusEnabled, Role: common.RoleRootUser}
				require.NoError(t, db.Create(&root).Error)
				cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
				previous := *cfg
				t.Cleanup(func() { *cfg = previous })
				cfg.UptimeKumaEnabled, cfg.TrafficEnabled = true, true
				cfg.UptimeKumaGroups = `[{"groupId":"default","trafficScope":"group","monitorMode":"traffic"}]`
				failures := func() int64 {
					rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", "shared-retry", time.Now().Unix())
					require.NoError(t, err)
					var count int64
					for _, row := range rows {
						count += row.Failure
					}
					return count
				}
				before := failures()
				target := model.TaskBillingTarget{TaskID: task.ID}
				v, err := service.GetTaskBillingReview(target)
				require.NoError(t, err)
				_, _, err = service.ResolveTaskBillingReviewForActor(model.TaskBillingResolutionRequest{TaskBillingTarget: target, Decision: "refund", Reason: "rejected", Evidence: "provider", ExpectedFingerprint: v.Fingerprint, IdempotencyKey: tc.name}, root.Id, root.Role, false, "")
				require.NoError(t, err)
				if tc.name == "insufficient_quota" {
					before++
				}
				assert.Equal(t, before, failures())
				require.NoError(t, db.Where("operation_key = ?", op.OperationKey).First(&op).Error)
				assert.Equal(t, model.BillingRefunded, op.State)
				assert.Equal(t, accepted.RequestPriceSnapshot().WithConsumedQuota(0), op.RequestPriceSnapshot())
				require.NoError(t, db.First(&user, user.Id).Error)
				assert.Equal(t, 10000, user.Quota)
				return
			}
			if tc.winner == "" {
				assert.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
				assert.Equal(t, model.BillingRefunded, op.State)
				assert.Empty(t, tasks)
				assert.Equal(t, 10000, user.Quota)
				assert.Equal(t, 10000, token.RemainQuota)
				return
			}
			require.Len(t, tasks, 1)
			task := tasks[0]
			assert.Equal(t, model.BillingSettled, op.State)
			if polled {
				assert.Equal(t, 100, op.AppliedQuota)
			} else {
				assert.Equal(t, 200, op.AppliedQuota)
			}
			assert.Equal(t, 9800, user.Quota)
			assert.Equal(t, 9800, token.RemainQuota)
			require.Equal(t, constant.TaskPlatform(tc.winner), task.Platform)
			require.NotNil(t, task.TaskPluginSnapshot())
			assert.Equal(t, tc.winner, task.TaskPluginSnapshot().Key)
			require.NotNil(t, task.PrivateData.BillingContext)
			snap := task.PrivateData.BillingContext.TieredSnapshot
			require.NotNil(t, snap)
			assert.Equal(t, price, snap.ExprString)
			assert.Equal(t, tc.winner, snap.PluginKey)
			if tc.winner == "retry-b" {
				assert.Equal(t, "mapped-b", snap.UpstreamModelName)
			}
			assert.Equal(t, 200, task.Quota)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			marker := tc.winner + "/" + tc.winner
			if tc.path != responses {
				assert.Contains(t, rec.Body.String(), marker)
				assert.Equal(t, !polled, task.PrivateData.ResultDiscarded)
				if polled {
					assert.JSONEq(t, `{"vendor":"retry-b"}`, string(task.Data))
				} else {
					assert.Empty(t, task.Data)
				}
				return
			}
			assert.True(t, task.ResultRetrievable())
			responseID := "resp_" + strings.TrimPrefix(task.TaskID, "task_")
			assert.Contains(t, rec.Body.String(), responseID)
			if strings.Contains(tc.flags, `"stream"`) {
				assert.Contains(t, rec.Body.String(), "response.completed")
				assert.Contains(t, rec.Body.String(), marker)
			} else if tc.flags == "" {
				assert.Contains(t, rec.Body.String(), marker)
			}
			assert.Equal(t, strings.Contains(tc.flags, "background"), task.PrivateData.ResponsesBackground)
			engine.GET("/v1/responses/:response_id", RetrieveTaskPluginResponse)
			retrieve := httptest.NewRecorder()
			engine.ServeHTTP(retrieve, httptest.NewRequest(http.MethodGet, responses+"/"+responseID, nil))
			require.Equal(t, http.StatusOK, retrieve.Code, retrieve.Body.String())
			assert.Contains(t, retrieve.Body.String(), marker)
		})
	}
}
