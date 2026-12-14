package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	pluginadaptor "github.com/QuantumNous/new-api/relay/channel/task/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestImmediatePluginUsageFailureStaysInFinancialReview(t *testing.T) {
	for _, tc := range []struct {
		name, completion string
		review           bool
	}{
		{"hook failure", `throw new Error("synthetic usage unavailable");`, true},
		{"invalid facts", `return {image_count:-1};`, true},
		{"measured usage", `return {image_count:1};`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGuardsTestDB(t)
			if dsn := os.Getenv("ADTY_TEST_PG18_DSN"); dsn != "" {
				admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
				require.NoError(t, err)
				adminSQL, err := admin.DB()
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, adminSQL.Close()) })
				var version int
				require.NoError(t, admin.Raw("SHOW server_version_num").Scan(&version).Error)
				require.GreaterOrEqual(t, version, 180000)
				require.Less(t, version, 190000)
				t.Logf("PostgreSQL server_version_num=%d", version)
				schema := fmt.Sprintf("immediate_usage_%d", time.Now().UnixNano())
				require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
				t.Cleanup(func() { assert.NoError(t, admin.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
				parsed, err := url.Parse(dsn)
				require.NoError(t, err)
				query := parsed.Query()
				query.Set("search_path", schema)
				parsed.RawQuery = query.Encode()
				db, err = gorm.Open(postgres.Open(parsed.String()), &gorm.Config{})
				require.NoError(t, err)
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
				model.DB, model.LOG_DB = db, db
				require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.Channel{}, &model.AdtySite{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyBalanceLedger{}, &model.AdtyAnomalyDisposition{}))
			}
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Token{}, &model.Log{}, &model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.AdtyOperatingPrincipalEvent{}, &model.PaymentOrder{}, &model.AdtySiteEarningEvent{}))
			require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
			oldBatch, oldLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
			common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false
			t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLog })
			user := model.User{Username: "usage-review", Status: common.UserStatusEnabled, Quota: 10_000}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "synthetic-usage-key", Status: common.TokenStatusEnabled, RemainQuota: 10_000}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "synthetic-funds", 10_000, 0))
			channel := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "usage-review", Key: "synthetic-upstream", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&channel).Error)
			source := `export const meta={apiVersion:1,key:"usage-review",name:"Usage review",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task",usageSchema:{image_count:{type:"number",unit:"count"}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{}};}
export function parseSubmitResponse(){return {taskId:"upstream-1",taskData:{images:1},immediate:{status:"SUCCESS",progress:"100%"}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/task/"+ctx.taskId};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function extractUsageOnComplete(){` + tc.completion + `}`
			plugin, err := jsplugin.NewRegistry().Register(source, jsplugin.Options{Key: "usage-review"})
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: "m", UsingGroup: "default", StartTime: time.Now(),
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelType: channel.Type, ChannelBaseUrl: "https://upstream.example", UpstreamModelName: "m", ApiKey: "synthetic-upstream"},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "usage-review-task", LockedChannel: &channel}}
			info.PriceData.Quota = 200
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/native/submit", strings.NewReader(`{}`))
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
			billing, billingErr := service.NewBillingSession(c, info, 200)
			require.Nil(t, billingErr)
			info.Billing = billing
			adaptor := pluginadaptor.New(plugin)
			adaptor.Init(info)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}
			parsed, parseErr := adaptor.ParseResponse(c, resp, info)
			require.Nil(t, parseErr)
			require.NotNil(t, parsed)
			outcome, taskErr := executeTaskSubmissionWith(c, info, func(_ *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				return &relay.TaskSubmitResult{Platform: "usage-review", Quota: 200, UpstreamTaskID: parsed.UpstreamTaskID, TaskData: parsed.TaskData, Immediate: parsed.Immediate}, nil
			})
			require.Nil(t, taskErr)
			require.NotNil(t, outcome)
			var saved model.Task
			require.NoError(t, db.First(&saved, outcome.Task.ID).Error)
			assert.Equal(t, model.TaskStatusSuccess, string(saved.Status), "successful delivery must be preserved")
			assert.Equal(t, tc.review, model.TaskBillingNeedsReview(&saved, nil), "usage uncertainty must block financial finalization")
			if tc.review {
				assert.NotEmpty(t, saved.PrivateData.BillingReviewReason)
			}
			if db.Dialector.Name() == "postgres" {
				assert.Equal(t, tc.review, saved.ReferralFinalizedAt == 0, "unresolved completion usage cannot acquire the accounting finalization clock")
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 9_800, user.Quota, "uncertain usage retains the actual reservation without refunding delivered work")
		})
	}
}

func TestPG18ResponsesBackgroundIsDurableBeforeClientDisconnect(t *testing.T) {
	for _, background := range []bool{true, false} {
		t.Run(fmt.Sprintf("background=%t", background), func(t *testing.T) {
			db, _, _ := setupPG18TaskPluginLifecycle(t)
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundAllocation{},
				&model.AdtyOperatingPrincipalEvent{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyAnomalyDisposition{}))
			oldBatch, oldLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
			common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false
			t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLog })
			user := model.User{Id: 100, Username: "background-customer", Status: common.UserStatusEnabled, Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "background-test-token", Status: common.TokenStatusEnabled, RemainQuota: 1000}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "background-test-funds", 1000, 0))
			channel := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "Background test", Key: "background-test-upstream", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&channel).Error)
			info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: "m", UsingGroup: "default", StartTime: time.Now(),
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelType: channel.Type, ChannelBaseUrl: "https://upstream.example", UpstreamModelName: "m", ApiKey: channel.Key},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "background-task", LockedChannel: &channel}}
			info.PriceData.Quota = 100
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			observer, cancelObserver := context.WithCancel(t.Context())
			defer cancelObserver()
			// The bridge detaches submission from its observing client. Disconnect
			// after acceptance but before insertion must preserve the requested mode.
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{}`)).WithContext(context.WithoutCancel(observer))
			c.Set(jsplugin.ContextKeyProtocolRequest, jsplugin.ProtocolRequestContext{
				Protocol: "openai_responses", Operation: "create", Model: "m",
				RouteRequestContext: jsplugin.RouteRequestContext{Body: map[string]any{"kind": "json", "value": map[string]any{"background": background}}},
			})
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
			billing, billingErr := service.NewBillingSession(c, info, 100)
			require.Nil(t, billingErr)
			info.Billing = billing
			outcome, taskErr := executeTaskSubmissionWith(c, info, func(_ *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				cancelObserver()
				return &relay.TaskSubmitResult{Platform: "background-test", Quota: 100, UpstreamTaskID: "background-upstream", TaskData: []byte(`{}`)}, nil
			})
			require.Nil(t, taskErr)
			require.NotNil(t, outcome)
			require.ErrorIs(t, observer.Err(), context.Canceled)
			var saved model.Task
			require.NoError(t, db.First(&saved, outcome.Task.ID).Error)
			assert.Equal(t, background, saved.PrivateData.ResponsesBackground, "the first durable task must carry its response mode")
			assert.Equal(t, background, outcome.Task.PrivateData.ResponsesBackground)
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, 900, user.Quota, "disconnecting does not undo accepted work")
		})
	}
}

func TestPG18TaskPluginLogsOnlyDeclaredUsageFacts(t *testing.T) {
	db, _, registry := setupPG18TaskPluginLifecycle(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyAnomalyDisposition{}))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	oldBatch, oldLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, true
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLog })

	user := model.User{Id: 100, Username: "usage-log-customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 10_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "usage-log-test-token", Status: common.TokenStatusEnabled, RemainQuota: 10_000}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "usage-log-funds", 10_000, 0))
	channel := model.Channel{Type: constant.ChannelTypeTaskPlugin, Name: "Usage log test", Key: "usage-log-test-upstream", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)

	const key = "usage-log-profile"
	const source = `export const meta = {
  apiVersion:1, key:"usage-log-profile", name:"Usage log test", version:"1.0.0",
  author:{name:"Test"}, models:["client-model","upstream-model"], fetchMode:"per_task",
  usageSchema:{default_units:{type:"number",unit:"count"}},
  usageProfiles:[{models:["upstream-model"],schema:{public_units:{type:"number",unit:"count"}}}]
};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{}};}
export function parseSubmitResponse(){return {taskId:"upstream-usage-log-task",taskData:{}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/task/"+ctx.taskId};}
export function parseTaskResult(){return {status:"SUCCESS"};}
function usage(units) {
  return {
    public_units:units, default_units:3, legacy_number:0, legacy_flag:false, legacy_enum:"standard",
    extra_text:"synthetic text marker", extra_object:{label:"synthetic object marker"},
    "synthetic field marker":2
  };
}
export function extractUsage(){return usage(1);}
export function extractUsageOnComplete(){return usage(2);}`
	plugin, err := registry.Register(source, jsplugin.Options{Key: key})
	require.NoError(t, err)
	pinned := jsplugin.PinnedPlugin{Plugin: plugin, Generation: registry.Generation()}
	registry.CacheVersion(plugin)
	newSource := strings.Replace(source, `version:"1.0.0"`, `version:"2.0.0"`, 1)
	newSource = strings.Replace(newSource, `public_units:{type:"number",unit:"count"}`, `legacy_number:{type:"number",unit:"count"}`, 1)
	_, err = registry.Register(newSource, jsplugin.Options{Key: key})
	require.NoError(t, err)

	info := &relaycommon.RelayInfo{
		UserId: user.Id, TokenId: token.Id, OriginModelName: "client-model", UsingGroup: "default", StartTime: time.Now(),
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelType: channel.Type, ChannelBaseUrl: "https://upstream.example", UpstreamModelName: "upstream-model", ApiKey: channel.Key},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "usage-log-task", LockedChannel: &channel},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/native/submit", strings.NewReader(`{}`))
	c.Set(jsplugin.ContextKeyPinnedPlugin, pinned)
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	adaptor := pluginadaptor.New(plugin)
	adaptor.Init(info)
	facts, err := adaptor.ExtractUsageFactsValidated(c, info)
	require.NoError(t, err)
	const expression = `u("legacy_enum") == "standard" && u("legacy_flag") == false && u("legacy_number") == 0 ? u("public_units") * 0.0002 : 0.01`
	snapshot := &billingexpr.BillingSnapshot{
		ModelName: info.OriginModelName, PluginKey: key, UpstreamModelName: info.UpstreamModelName,
		ExprString: expression, ExprHash: billingexpr.ExprHashString(expression),
		GroupRatio: 1, TaskUsageBilling: true, UsageFacts: facts,
	}
	reserved, _, err := service.EvaluateTaskCompletionUsage(snapshot, nil)
	require.NoError(t, err)
	require.Equal(t, 100, reserved.ActualQuotaAfterGroup)
	snapshot.EstimatedQuotaAfterGroup = reserved.ActualQuotaAfterGroup
	info.TieredBillingSnapshot, info.PriceData.Quota = snapshot, reserved.ActualQuotaAfterGroup
	billing, billingErr := service.NewBillingSession(c, info, reserved.ActualQuotaAfterGroup)
	require.Nil(t, billingErr)
	info.Billing = billing

	const responseBody = `{}`
	response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(responseBody))}
	parsed, parseErr := adaptor.ParseResponse(c, response, info)
	require.Nil(t, parseErr)
	require.NotNil(t, parsed)
	outcome, taskErr := executeTaskSubmissionWith(c, info, func(_ *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{Platform: key, Quota: reserved.ActualQuotaAfterGroup, UpstreamTaskID: parsed.UpstreamTaskID, TaskData: parsed.TaskData}, nil
	})
	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	var task model.Task
	require.NoError(t, db.First(&task, outcome.Task.ID).Error)
	require.NotNil(t, task.TaskPluginSnapshot())
	require.Equal(t, "1.0.0", task.TaskPluginSnapshot().Version)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.Equal(t, 9_900, user.Quota)

	pollAdaptor := service.ResolveTaskPollingAdaptor(&task, task.Platform)
	require.NotNil(t, pollAdaptor)
	pollAdaptor.Init(info)
	pollCtx, cancel := service.TaskPollContext(context.Background())
	defer cancel()
	result, err := pollAdaptor.ParseTaskResult(pollCtx, &task, response, []byte(responseBody))
	require.NoError(t, err)
	require.Empty(t, result.UsageExtractError)
	require.NoError(t, service.ApplyPolledTaskResult(context.Background(), pollAdaptor, &task, http.StatusOK, []byte(responseBody), result))
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, 9_800, user.Quota)

	var logs []model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Order("id").Find(&logs).Error)
	require.Len(t, logs, 2)
	assert.Contains(t, logs[0].Content, "public_units")
	for i, want := range []float64{1, 2} {
		assert.Equal(t, 100, logs[i].Quota)
		var other struct {
			UsageFacts map[string]any `json:"usage_facts"`
		}
		require.NoError(t, common.UnmarshalJsonStr(logs[i].Other, &other))
		assert.Equal(t, map[string]any{"public_units": want}, other.UsageFacts)
		for _, hidden := range []string{"default_units", "legacy_number", "legacy_flag", "legacy_enum",
			"extra_text", "extra_object", "synthetic text marker", "synthetic object marker", "synthetic field marker"} {
			assert.NotContains(t, logs[i].Content, hidden)
			assert.NotContains(t, logs[i].Other, hidden)
		}
	}

	// A same-version replacement must not change the schema of an in-flight request.
	sameVersionSource := strings.Replace(newSource, `version:"2.0.0"`, `version:"1.0.0"`, 1)
	replacement, err := registry.Register(sameVersionSource, jsplugin.Options{Key: key})
	require.NoError(t, err)
	current, ok := registry.GetVersion(key, plugin.Meta.Version)
	require.True(t, ok)
	require.Same(t, replacement, current)

	legacyInfo := *info
	legacyInfo.TieredBillingSnapshot = nil
	legacyInfo.Billing = nil
	legacyInfo.PriceData.AddOtherRatio("public_units", 2)
	legacyInfo.PriceData.AddOtherRatio("legacy_number", 4)
	legacyInfo.PriceData.AddOtherRatio("synthetic field marker", 3)
	service.LogTaskConsumption(c, &legacyInfo, &task)

	var legacyLog model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ? AND id > ?", user.Id, model.LogTypeConsume, logs[1].Id).
		Order("id DESC").First(&legacyLog).Error)
	assert.Contains(t, legacyLog.Content, "public_units: 2.00")
	assert.NotContains(t, legacyLog.Content, "legacy_number")
	assert.NotContains(t, legacyLog.Other, "legacy_number")
	assert.NotContains(t, legacyLog.Content, "synthetic field marker")
	assert.NotContains(t, legacyLog.Other, "synthetic field marker")
}

func TestPG18TaskPluginFailureRefundsReservation(t *testing.T) {
	db, _, registry := setupPG18TaskPluginLifecycle(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{}, &model.AdtySiteEarningEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyAnomalyDisposition{}))
	require.NoError(t, model.EnsureTaskReferralFinalizationClock(db))
	oldBatch, oldLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = false, true
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLog })

	const key = "refund-check"
	const originalQuota, reservation = 1000, 100
	user := model.User{Id: 100, Username: "refund-check", Status: common.UserStatusEnabled, Quota: originalQuota}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "test-refund-token", Status: common.TokenStatusEnabled, RemainQuota: originalQuota}
	require.NoError(t, db.Create(&token).Error)
	const source = "refund-fixture-funds"
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), source, originalQuota, 0))
	const syntheticKey = "sk-RefundFixture00000000000000000000"
	const queryToken = "unit-test-refund-query"
	const diagnosticIP = "192.0.2.46"
	const channelKey = "test-refund-channel"
	const upstreamURL = "https://private-task-vendor.invalid"
	const helpURL = "https://docs.example.org/errors/cancelled"
	const reason = "Job cancelled " + syntheticKey + " " + upstreamURL + "/job?token=" + queryToken + " at " + diagnosticIP + " " + channelKey + " " + upstreamURL + "/v1/jobs " + helpURL
	channel := model.Channel{Name: "Refund check", Key: channelKey, Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, BaseURL: common.GetPointer(upstreamURL)}
	require.NoError(t, db.Create(&channel).Error)
	failureResult := fmt.Sprintf(`return { status: "FAILURE", reason: %q }`, reason)
	pluginSource := strings.Replace(wave2MinimalTaskPluginJS(key, "1.0.0"), `return { status: "SUCCESS" }`, failureResult, 1)
	plugin, err := registry.Register(pluginSource, jsplugin.Options{Key: key})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{
		UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, OriginModelName: "wave2-model-" + key, UsingGroup: "default", StartTime: time.Now(),
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: channel.Id, ChannelType: channel.Type, ChannelBaseUrl: "https://example.invalid", UpstreamModelName: "wave2-model-" + key, ApiKey: channel.Key},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "refund-fixture-task", LockedChannel: &channel},
	}
	info.PriceData.Quota = reservation
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/native/submit", strings.NewReader(`{}`))
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Plugin: plugin, Generation: registry.Generation()})
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
	billing, billingErr := service.NewBillingSession(c, info, reservation)
	require.Nil(t, billingErr)
	info.Billing = billing
	outcome, taskErr := executeTaskSubmissionWith(c, info, func(_ *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{Platform: key, Quota: reservation, UpstreamTaskID: "refund-upstream-job", TaskData: []byte(`{}`)}, nil
	})
	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	checkBalance := func(want int) {
		t.Helper()
		var batch model.AdtyFundBatch
		require.NoError(t, db.Where("user_id = ? AND source = ?", user.Id, source).First(&batch).Error)
		require.NoError(t, db.First(&user, user.Id).Error)
		require.NoError(t, db.First(&token, token.Id).Error)
		require.EqualValues(t, want, batch.Remaining)
		require.Equal(t, want, user.Quota)
		require.Equal(t, want, token.RemainQuota)
	}
	checkBalance(originalQuota - reservation)

	var task model.Task
	require.NoError(t, db.First(&task, outcome.Task.ID).Error)
	// The task keeps the original address boundary even after channel changes.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("base_url", "https://replacement.invalid").Error)
	adaptor := pluginadaptor.New(plugin)
	adaptor.Init(info)
	pollCtx, cancel := service.TaskPollContext(context.Background())
	defer cancel()
	body := []byte(`{}`)
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(body))}
	result, err := adaptor.ParseTaskResult(pollCtx, &task, resp, body)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusFailure, result.Status)
	oldDebug := common.DebugEnabled
	common.DebugEnabled = true
	t.Cleanup(func() { common.DebugEnabled = oldDebug })
	require.NoError(t, service.ApplyPolledTaskResult(context.Background(), adaptor, &task, resp.StatusCode, body, result))
	require.NoError(t, db.First(&task, task.ID).Error)
	require.Equal(t, model.TaskStatusFailure, string(task.Status))
	require.Equal(t, reason, task.FailReason)
	checkBalance(originalQuota)
	var refund model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeRefund).First(&refund).Error)
	require.Equal(t, reservation, refund.Quota)
	var metadata struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal([]byte(refund.Other), &metadata))
	assert.True(t, strings.HasPrefix(metadata.Reason, "Job cancelled"))
	assert.Contains(t, metadata.Reason, helpURL)
	for _, marker := range []string{syntheticKey, queryToken, diagnosticIP, channelKey, "private-task-vendor.invalid", "/v1/jobs"} {
		assert.NotContains(t, refund.Content, marker)
		assert.NotContains(t, refund.Other, marker)
	}
}

func TestPG18TaskFailureReasonCustomerProjections(t *testing.T) {
	db, _, _ := setupPG18TaskPluginLifecycle(t)
	const userID = 100
	const fixtureKey = "sk-UnitTestOnly00000000000000000000"
	const fixtureIP = "192.0.2.57"
	const fixtureToken = "unit-test-query-token"
	const knownKey = "fixture-upstream-value"
	const upstreamURL = "https://private-vendor.example"
	const helpURL = "https://docs.example.org/errors/cancelled"
	const historicalReason = "Job cancelled " + fixtureKey + " " + upstreamURL + "/job?token=" + fixtureToken + " at " + fixtureIP + " " + knownKey + " " + upstreamURL + "/v1/jobs " + helpURL
	const reason = historicalReason
	checkPublic := func(surface, value string, markers ...string) {
		t.Helper()
		for _, marker := range markers {
			assert.False(t, strings.Contains(value, marker), "%s exposed a fixture marker", surface)
		}
	}
	markers := []string{fixtureKey, fixtureIP, fixtureToken, knownKey, "private-vendor.example", "/v1/jobs"}
	channel := model.Channel{Name: "Historical failure source", Type: constant.ChannelTypeTaskPlugin, BaseURL: common.GetPointer(upstreamURL)}
	require.NoError(t, db.Create(&channel).Error)

	for _, status := range []string{model.TaskStatusFailure, model.TaskStatusSuccess} {
		task := model.Task{TaskID: "fixture-" + status, Platform: "projection-fixture", UserId: userID,
			ChannelId: channel.Id, Status: model.TaskStatus(status), FailReason: reason, PrivateData: model.TaskPrivateData{Key: knownKey}}
		require.NoError(t, db.Create(&task).Error)
		// Native task.Data payloads have their own rendering contract.
		view, err := service.BuildTaskPluginView(&task)
		require.NoError(t, err)
		require.Equal(t, task.TaskID, view.TaskID)
		checkPublic("plugin task view", view.FailReason, markers...)
		if status == model.TaskStatusSuccess {
			assert.Empty(t, view.FailReason)
		} else {
			assert.Contains(t, view.FailReason, helpURL)
		}

		for _, surface := range []struct {
			name    string
			handler gin.HandlerFunc
		}{{"detail", GetTask}, {"list", GetUserTask}} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set("id", userID)
			c.Params = gin.Params{{Key: "key", Value: task.TaskID}}
			c.Request = httptest.NewRequest(http.MethodGet, "/?task_id="+task.TaskID, nil)
			surface.handler(c)
			require.Equal(t, http.StatusOK, rec.Code)
			var item dto.TaskDto
			if surface.name == "detail" {
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &item))
			} else {
				var response struct {
					Data struct{ Items []dto.TaskDto } `json:"data"`
				}
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
				require.Len(t, response.Data.Items, 1)
				item = response.Data.Items[0]
			}
			require.Equal(t, task.TaskID, item.TaskID)
			require.Equal(t, status, item.Status)
			checkPublic(surface.name, rec.Body.String(), markers...)
			if status == model.TaskStatusSuccess {
				assert.Empty(t, item.FailReason)
			} else {
				assert.Contains(t, item.FailReason, helpURL)
			}
		}
	}

	var orphanedTask model.Task
	require.NoError(t, db.Where("task_id = ?", "fixture-"+model.TaskStatusFailure).First(&orphanedTask).Error)
	// Public preset endpoints retain the relay's established readable contract.
	require.NoError(t, db.Model(&channel).Update("base_url", "https://api.openai.com").Error)
	publicDiagnostic := orphanedTask
	publicDiagnostic.FailReason = "Quota exhausted at https://api.openai.com/v1/jobs " + helpURL
	assert.Equal(t, publicDiagnostic.FailReason, publicDiagnostic.PublicFailReason())
	require.NoError(t, db.Delete(&channel).Error)
	assert.Equal(t, "Task failed", orphanedTask.PublicFailReason(), "a removed legacy channel cannot provide a trustworthy address boundary")

	other, err := common.Marshal(map[string]any{"is_task": true, "reason": historicalReason,
		"admin_info": map[string]any{"task_failure_reason_validated": true}})
	require.NoError(t, err)
	legacy := model.Log{UserId: userID, Type: model.LogTypeRefund, Quota: 123, Other: string(other)}
	require.NoError(t, db.Create(&legacy).Error)
	filter := model.LogFilter{Type: model.LogTypeRefund}
	checkLog := func(surface string, row *model.Log) {
		t.Helper()
		require.Equal(t, legacy.Quota, row.Quota)
		checkPublic(surface, row.Content+" "+row.Other, markers...)
	}
	logs, count, err := model.GetUserLogs(userID, filter, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.Len(t, logs, 1)
	checkLog("customer refund list", logs[0])
	var exported int
	require.NoError(t, model.StreamUserLogs(context.Background(), userID, filter, 10, func(row *model.Log) error {
		exported++
		checkLog("customer refund export", row)
		return nil
	}))
	assert.Equal(t, 1, exported)
}

func TestNativePluginIncompleteSSEStaysAmbiguous(t *testing.T) {
	const source = `export const meta={apiVersion:1,key:"submit-sse-review",name:"SSE review",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task",submitResponseTypes:["sse"]};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/submit",body:{},responseType:"sse"};}
export function parseSubmitEvent(ctx,event,state){if(event.data==="bad")throw new Error("synthetic parser failure");return {state:{text:event.data},done:event.data==="done"};}
export function parseSubmitResponse(ctx,response){if(!response.body)throw new Error("missing result");return {taskId:"upstream-1",taskData:response.body,immediate:{status:"SUCCESS",progress:"100%"}};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/task/"+ctx.taskId};}
export function parseTaskResult(){return {status:"SUCCESS"};}`
	for _, tc := range []struct {
		name, body string
		complete   bool
	}{
		{"comments only", ": PING\n\n", false},
		{"metadata only", "id: 1\nevent: progress\n\n", false},
		{"partial output", "data: partial\n\n", false},
		{"failed event hook", "data: bad\n\n", false},
		{"confirmed complete", "data: done\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plugin, err := jsplugin.NewRegistry().Register(source, jsplugin.Options{Key: "submit-sse-review"})
			require.NoError(t, err)
			writer := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(writer)
			c.Request = httptest.NewRequest(http.MethodPost, "/native/submit", nil)
			c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Plugin: plugin})
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example", UpstreamModelName: "m", ApiKey: "synthetic-key"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "sse-review-task"}}
			adaptor := pluginadaptor.New(plugin)
			adaptor.Init(info)
			_, err = adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			parsed, taskErr := adaptor.ParseResponse(c, resp, info)
			if tc.complete {
				require.Nil(t, taskErr)
				require.NotNil(t, parsed)
				require.NotNil(t, parsed.Immediate)
				assert.Equal(t, model.TaskStatusSuccess, parsed.Immediate.Status)
				assert.False(t, c.GetBool("task_submit_ambiguous"))
			} else {
				assert.Nil(t, parsed, "an unconfirmed stream must not manufacture a successful task")
				require.NotNil(t, taskErr)
				assert.True(t, taskErr.NoRetry, "accepted work cannot be resubmitted automatically")
				assert.True(t, c.GetBool("task_submit_ambiguous"), "the durable ambiguous path retains the reservation until review or timeout")
			}
			assert.Contains(t, writer.Body.String(), tc.body, "native framing remains visible to the client")
		})
	}
}

const modeFR7FactoryKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "kling-r7",
  name: "Kling R7 Factory",
  version: "1.0.0",
  author: { name: "Test" },
  channelTypes: [52],
  models: ["kling-r7-video"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/kling-r7/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-video", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t1", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t1" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

const modeFR7CustomKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "my-kling-r7",
  name: "My Kling R7 Override",
  version: "1.0.0",
  author: { name: "Test" },
  channelTypes: [52],
  models: ["kling-r7-video"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/my-kling-r7/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-video", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t2", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t2" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

const modeFR7CleanOverrideKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "kling-r7",
  name: "Kling R7 Non-Conflicting Override",
  version: "2.0.0",
  author: { name: "Test" },
  channelTypes: [59],
  models: ["kling-r7-alt-only"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/kling-r7-alt/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-alt-only", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t3", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t3" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

func TestModeF_R7_P2_03_FactoryReEnableAndDeleteFallbackPreflightConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TaskPlugin{},
		&model.Channel{},
		&model.Task{},
	))

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevOptMap := common.OptionMap
	prevSecret := common.SessionSecret
	prevRegistry := jsplugin.DefaultRegistry
	prevDisabled := setting.GetTaskPluginDisabledFactoryKeys()
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.RedisEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-r7-plugin"
	}
	model.DB = db

	reg := jsplugin.NewRegistry()
	jsplugin.DefaultRegistry = reg
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = prevRegistry
		_ = setting.SetTaskPluginDisabledFactoryKeysOption(prevDisabled)
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SessionSecret = prevSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	_, err = reg.RegisterFactory(modeFR7FactoryKlingPluginJS, jsplugin.Options{Key: "kling-r7", Version: "1.0.0"})
	require.NoError(t, err)

	// 1. Disable factory "kling-r7" and register live replacement "my-kling-r7" on channelType 52 / model "kling-r7-video".
	encodedDisabled, err := setting.EncodeTaskPluginDisabledFactoryKeys([]string{"kling-r7"})
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(setting.TaskPluginDisabledFactoryKeysKey, encodedDisabled))
	require.NoError(t, setting.SetTaskPluginDisabledFactoryKeysOption([]string{"kling-r7"}))
	reg.SetDisabledFactoryKeys([]string{"kling-r7"})

	_, err = reg.Register(modeFR7CustomKlingPluginJS, jsplugin.Options{Key: "my-kling-r7", Version: "1.0.0"})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "my-kling-r7",
		Version: "1.0.0",
		Source:  model.LongText(modeFR7CustomKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)

	// Direct registry preflight rejects re-enabling factory "kling-r7".
	require.Error(t, reg.PreflightFactoryKey("kling-r7"))

	rootAuth := seedEpayAdminRootAuth(t, db)

	// 2. PUT /api/task_plugins/kling-r7/status {"enabled": true} without force must fail with routing conflict,
	//    and leave "kling-r7" disabled in TaskPluginDisabledFactoryKeys.
	statusProof := rootAuth.issueProof(t, service.TaskPluginWriteOperation("status", "kling-r7"))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "key", Value: "kling-r7"}}
	c.Request = httptest.NewRequest(http.MethodPut, "/api/task_plugins/kling-r7/status", bytes.NewBufferString(`{"enabled":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	rootAuth.apply(c, statusProof)
	SetTaskPluginStatus(c)

	var statusResp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statusResp))
	assert.Equal(t, false, statusResp["success"], "re-enabling conflicting factory plugin must fail preflight: %s", w.Body.String())
	assert.Contains(t, setting.GetTaskPluginDisabledFactoryKeys(), "kling-r7", "factory key must remain disabled after rejected preflight")

	// 3. DeleteTaskPluginVersion on an active non-conflicting override when factory fallback is enabled
	//    must also preflight the factory fallback and reject before deleting.
	encodedEmpty, err := setting.EncodeTaskPluginDisabledFactoryKeys(nil)
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(setting.TaskPluginDisabledFactoryKeysKey, encodedEmpty))
	require.NoError(t, setting.SetTaskPluginDisabledFactoryKeysOption(nil))
	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "kling-r7",
		Version: "2.0.0",
		Source:  model.LongText(modeFR7CleanOverrideKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)
	_, err = reg.Register(modeFR7CleanOverrideKlingPluginJS, jsplugin.Options{Key: "kling-r7", Version: "2.0.0"})
	require.NoError(t, err)
	reg.SetDisabledFactoryKeys(nil)

	delProof := rootAuth.issueProof(t, service.TaskPluginVersionOperation("delete_version", "kling-r7", "2.0.0"))
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Params = gin.Params{{Key: "key", Value: "kling-r7"}, {Key: "version", Value: "2.0.0"}}
	c2.Request = httptest.NewRequest(http.MethodDelete, "/api/task_plugins/kling-r7/versions/2.0.0", nil)
	rootAuth.apply(c2, delProof)
	DeleteTaskPluginVersion(c2)

	var delResp map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &delResp))
	assert.Equal(t, false, delResp["success"], "deleting active override that falls back to conflicting factory must fail preflight: %s", w2.Body.String())
	stillThere, err := model.GetTaskPluginVersion("kling-r7", "2.0.0")
	require.NoError(t, err)
	assert.NotNil(t, stillThere, "override must not be deleted when fallback preflight fails")
}

func TestModeF_R8_P2_02_CascadeRollbackRestoresUnboundGatewayChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TaskPlugin{},
		&model.Channel{},
		&model.Task{},
	))

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevOptMap := common.OptionMap
	prevSecret := common.SessionSecret
	prevRegistry := jsplugin.DefaultRegistry
	prevDisabled := setting.GetTaskPluginDisabledFactoryKeys()
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.RedisEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-r8-cascade"
	}
	model.DB = db

	reg := jsplugin.NewRegistry()
	jsplugin.DefaultRegistry = reg
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = prevRegistry
		_ = setting.SetTaskPluginDisabledFactoryKeysOption(prevDisabled)
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SessionSecret = prevSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "kling-r7",
		Version: "1.0.0",
		Source:  model.LongText(modeFR7FactoryKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)

	gwCh := &model.Channel{
		Name:   "Gateway-R8",
		Type:   constant.ChannelTypeNewAPI,
		Status: common.ChannelStatusEnabled,
		Key:    "sk-gw",
	}
	gwCh.SetSetting(dto.ChannelSettings{
		TaskPluginKey:        "kling-r7",
		TaskExtendPluginKeys: []string{"other-plugin", "kling-r7"},
	})
	require.NoError(t, db.Create(gwCh).Error)

	// Verify UnbindTaskPluginWithRollback + RestoreTaskPluginBinding round-trip preserves unrelated keys.
	removedPrimary, removedExtend, changed, err := model.UnbindTaskPluginWithRollback(gwCh.Id, "kling-r7")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, removedPrimary)
	assert.True(t, removedExtend)

	var afterUnbind model.Channel
	require.NoError(t, db.First(&afterUnbind, gwCh.Id).Error)
	assert.False(t, afterUnbind.GetSetting().BindsTaskPlugin("kling-r7"))
	assert.Contains(t, afterUnbind.GetSetting().TaskExtendPluginKeys, "other-plugin")

	require.NoError(t, model.RestoreTaskPluginBinding(gwCh.Id, "kling-r7", removedPrimary, removedExtend))
	var afterRestore model.Channel
	require.NoError(t, db.First(&afterRestore, gwCh.Id).Error)
	assert.Equal(t, "kling-r7", afterRestore.GetSetting().TaskPluginKey)
	assert.Contains(t, afterRestore.GetSetting().TaskExtendPluginKeys, "kling-r7")
	assert.Contains(t, afterRestore.GetSetting().TaskExtendPluginKeys, "other-plugin")

	// End-to-end SetTaskPluginStatus failure (missing TaskPlugin row causes SetTaskPluginEnabled
	// to fail after the cascade loop already unbound gwCh) must roll back the unbound NewAPI
	// gateway channel binding.
	require.NoError(t, db.Where("key = ?", "kling-r7").Delete(&model.TaskPlugin{}).Error)
	rootAuth := seedEpayAdminRootAuth(t, db)
	proof := rootAuth.issueProof(t, service.TaskPluginWriteOperation("status", "kling-r7"))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "key", Value: "kling-r7"}}
	req := httptest.NewRequest(http.MethodPut, "/api/task_plugins/kling-r7/status?cascade=true", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	rootAuth.apply(c, proof)

	SetTaskPluginStatus(c)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, false, resp["success"], "expected SetTaskPluginEnabled failure to trigger cascade rollback: %s", w.Body.String())

	var rolledBack model.Channel
	require.NoError(t, db.First(&rolledBack, gwCh.Id).Error)
	assert.Equal(t, "kling-r7", rolledBack.GetSetting().TaskPluginKey, "gateway channel primary plugin binding must be restored on rollback")
	assert.Contains(t, rolledBack.GetSetting().TaskExtendPluginKeys, "kling-r7", "gateway channel extend plugin binding must be restored on rollback")
	assert.Contains(t, rolledBack.GetSetting().TaskExtendPluginKeys, "other-plugin")
}

func setupPG18TaskPluginLifecycle(t *testing.T) (*gorm.DB, epayAdminRootAuth, *jsplugin.Registry) {
	t.Helper()
	db := setupTopUpAdminTestDB(t, true)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.TaskPlugin{}, &model.Task{}, &model.Channel{}, &model.Ability{}))
	require.NoError(t, model.EnsureTaskPluginOneActiveIndex(db))

	previousRegistry := jsplugin.DefaultRegistry
	previousOptions := taskPluginOptionsCache.Load()
	registry := jsplugin.NewRegistry()
	jsplugin.DefaultRegistry = registry
	taskPluginSyncState.Lock()
	previousHashes, previousErrors, previousRebuild := taskPluginSyncState.hashes, taskPluginSyncState.errors, taskPluginSyncState.lastRebuild
	taskPluginSyncState.hashes = map[string]string{}
	taskPluginSyncState.errors = map[string]string{}
	taskPluginSyncState.lastRebuild = taskPluginRebuildOutcome{}
	taskPluginSyncState.Unlock()
	t.Cleanup(func() {
		taskPluginSyncState.Lock()
		taskPluginSyncState.hashes, taskPluginSyncState.errors, taskPluginSyncState.lastRebuild = previousHashes, previousErrors, previousRebuild
		taskPluginSyncState.Unlock()
		jsplugin.DefaultRegistry = previousRegistry
		taskPluginOptionsCache.Store(previousOptions)
	})
	return db, seedEpayAdminRootAuth(t, db), registry
}

type pg18TaskPluginWriteResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Channels      []model.TaskPluginChannelRef `json:"channels"`
		InFlightCount int64                        `json:"in_flight_count"`
	} `json:"data"`
}

func callPG18TaskPluginWrite(t *testing.T, auth epayAdminRootAuth, op service.VerificationOperation, path, key string, body any, handler gin.HandlerFunc) pg18TaskPluginWriteResponse {
	t.Helper()
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "key", Value: key}}
	c.Request = httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	auth.apply(c, auth.issueProof(t, op))
	handler(c)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var response pg18TaskPluginWriteResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	return response
}

func uploadPG18TaskPlugin(t *testing.T, auth epayAdminRootAuth, source string, enabled bool) pg18TaskPluginWriteResponse {
	t.Helper()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	return callPG18TaskPluginWrite(t, auth, service.TaskPluginUploadOperation("create", hash), "/api/plugin/task", "",
		map[string]any{"source": source, "enabled": enabled}, UploadTaskPlugin)
}

func TestPG18TaskPluginActivationRejectsDisabledVersionWithRoutingConflict(t *testing.T) {
	_, auth, registry := setupPG18TaskPluginLifecycle(t)
	const key, incumbentKey = "kling-r7", "my-kling-r7"
	currentSource := strings.Replace(modeFR7CleanOverrideKlingPluginJS, `version: "2.0.0"`, `version: "1.0.0"`, 1)
	targetSource := strings.Replace(modeFR7FactoryKlingPluginJS, `version: "1.0.0"`, `version: "2.0.0"`, 1)
	for _, upload := range []struct {
		source  string
		enabled bool
	}{
		{source: currentSource, enabled: true},
		{source: modeFR7CustomKlingPluginJS, enabled: true},
		{source: targetSource, enabled: false},
	} {
		response := uploadPG18TaskPlugin(t, auth, upload.source, upload.enabled)
		require.True(t, response.Success, response.Message)
	}
	current, err := model.GetTaskPluginVersion(key, "")
	require.NoError(t, err)
	require.Equal(t, "1.0.0", current.Version)
	target, err := model.GetTaskPluginVersion(key, "2.0.0")
	require.NoError(t, err)
	require.False(t, target.Active)
	require.False(t, target.Enabled)
	incumbent, ok := registry.Generation().GetByChannelType(52)
	require.True(t, ok)
	require.Equal(t, incumbentKey, incumbent.Meta.Key)

	response := callPG18TaskPluginWrite(t, auth, service.TaskPluginVersionOperation("activate", key, target.Version),
		"/api/plugin/task/"+key+"/activate", key, map[string]string{"version": target.Version}, ActivateTaskPlugin)

	assert.False(t, response.Success, response.Message)
	assert.Contains(t, response.Message, incumbentKey)
	active, err := model.GetTaskPluginVersion(key, "")
	require.NoError(t, err)
	assert.Equal(t, current.Id, active.Id)
	assert.True(t, active.Enabled)
	target, err = model.GetTaskPluginVersion(key, target.Version)
	require.NoError(t, err)
	assert.False(t, target.Active)
	assert.False(t, target.Enabled)
	live, ok := registry.Generation().GetByChannelType(59)
	if assert.True(t, ok, "the original version must remain routable") {
		assert.Equal(t, current.Version, live.Meta.Version)
		assert.Equal(t, key, live.Meta.Key)
	}
	incumbent, ok = registry.Generation().GetByChannelType(52)
	if assert.True(t, ok) {
		assert.Equal(t, incumbentKey, incumbent.Meta.Key)
	}
}

func TestPG18TaskPluginSameSourceUploadCannotDisablePluginInUse(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bound    bool
		inFlight bool
	}{
		{name: "bound_channel", bound: true},
		{name: "in_flight_task", inFlight: true},
		{name: "unused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, auth, registry := setupPG18TaskPluginLifecycle(t)
			const key, version = "lifecycle-usage", "1.0.0"
			source := wave2MinimalTaskPluginJS(key, version)
			response := uploadPG18TaskPlugin(t, auth, source, true)
			require.True(t, response.Success, response.Message)

			var channel model.Channel
			if tc.bound {
				channel = model.Channel{Name: "Bound task channel", Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Key: "synthetic-upstream"}
				channel.SetSetting(dto.ChannelSettings{TaskPluginKey: key})
				require.NoError(t, db.Create(&channel).Error)
			}
			if tc.inFlight {
				task := model.Task{TaskID: "active-plugin-task", Platform: constant.TaskPlatform(key), Status: model.TaskStatusInProgress}
				require.NoError(t, db.Create(&task).Error)
			}

			response = uploadPG18TaskPlugin(t, auth, source, false)

			inUse := tc.bound || tc.inFlight
			assert.Equal(t, !inUse, response.Success, response.Message)
			if inUse {
				assert.Equal(t, "Plugin is still in use", response.Message)
			}
			if tc.bound {
				assert.Equal(t, []model.TaskPluginChannelRef{{Id: channel.Id, Name: channel.Name, Type: channel.Type}}, response.Data.Channels)
				var storedChannel model.Channel
				require.NoError(t, db.First(&storedChannel, channel.Id).Error)
				assert.Equal(t, common.ChannelStatusEnabled, storedChannel.Status)
				assert.True(t, storedChannel.GetSetting().BindsTaskPlugin(key))
			} else {
				assert.Empty(t, response.Data.Channels)
			}
			if tc.inFlight {
				assert.EqualValues(t, 1, response.Data.InFlightCount)
			} else {
				assert.Zero(t, response.Data.InFlightCount)
			}
			active, err := model.GetTaskPluginVersion(key, "")
			require.NoError(t, err)
			assert.Equal(t, version, active.Version)
			assert.Equal(t, inUse, active.Enabled)
			_, live := registry.Generation().Get(key)
			assert.Equal(t, inUse, live)
		})
	}
}

func TestPG18TaskPluginUploadSourceAndRequestByteLimits(t *testing.T) {
	db, auth, _ := setupPG18TaskPluginLifecycle(t)
	const sourceLimit = 8 * 1024 * 1024
	for index, tc := range []struct {
		name       string
		padding    string
		escapeJSON bool
		remark     string
		wantError  string
	}{
		{name: "normal"},
		{name: "source_below_limit_with_six_byte_JSON_escapes", padding: "a", escapeJSON: true},
		{name: "ASCII_source_above_limit", padding: "a", wantError: "Plugin source exceeds the 8 MiB limit."},
		{name: "multibyte_source_above_byte_limit", padding: "中", wantError: "Plugin source exceeds the 8 MiB limit."},
		{name: "request_above_limit", remark: strings.Repeat("a", 50*1024*1024), wantError: "Plugin upload request exceeds the 50 MiB limit."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := wave2MinimalTaskPluginJS(fmt.Sprintf("upload-byte-limit-%d", index), "1.0.0")
			if tc.padding != "" {
				repeats := (sourceLimit - len(source) - len("/**/")) / len(tc.padding)
				if tc.escapeJSON {
					repeats--
				}
				if tc.wantError != "" {
					repeats++
				}
				source += "/*" + strings.Repeat(tc.padding, repeats) + "*/"
			}
			payload, err := common.Marshal(map[string]any{"source": source, "remark": tc.remark})
			require.NoError(t, err)
			if tc.escapeJSON {
				require.Less(t, len(source), sourceLimit)
				payload = bytes.ReplaceAll(payload, []byte("a"), []byte(`\u0061`))
				require.Greater(t, len(payload), 10*1024*1024)
			}
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/plugin/task", bytes.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			auth.apply(c, auth.issueProof(t, service.TaskPluginUploadOperation("create", hash)))

			UploadTaskPlugin(c)

			require.Equal(t, http.StatusOK, rec.Code)
			var response pg18TaskPluginWriteResponse
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			if tc.wantError != "" {
				assert.False(t, response.Success)
				assert.Equal(t, tc.wantError, response.Message)
				return
			}
			require.True(t, response.Success, response.Message)
			var saved model.TaskPlugin
			require.NoError(t, db.Where("source_hash = ?", hash).First(&saved).Error)
			assert.Equal(t, len(source), len(saved.Source))
			assert.Equal(t, hash, fmt.Sprintf("%x", sha256.Sum256([]byte(saved.Source))))
		})
	}
}
