package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayCostFailoverThroughDistributor(t *testing.T) {
	settings := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	original := *settings
	t.Cleanup(func() { *settings = original })
	settings.UptimeKumaEnabled, settings.TrafficEnabled = true, true
	settings.UptimeKumaGroups = `[{"groupId":"default","monitorMode":"traffic","probeModel":"gpt-4o"}]`
	totals := func(t *testing.T) (int64, int64) {
		t.Helper()
		rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", "gpt-4o", time.Now().Unix())
		require.NoError(t, err)
		var success, failure int64
		for _, row := range rows {
			success += row.Success
			failure += row.Failure
		}
		return success, failure
	}
	for _, tc := range []struct {
		name string

		kinds      []string
		requests   []string
		attempts   int
		unassigned bool
		success    bool
	}{
		{name: "no_available_channel"},
		{name: "unassigned_model", unassigned: true},
		{name: "success_after_retry", kinds: []string{"200", "503"}, requests: []string{"1", "0"}, attempts: 2, success: true},
		{name: "malformed_operations_never_reach_upstream", kinds: []string{"malformed"}, attempts: 3},
		{name: "zero_async_retries_do_not_truncate_sync_rounds", kinds: []string{"503", "503", "503"}, requests: []string{"1", "0", "2", "1", "0", "2", "1", "0", "2"}, attempts: 9},
		{name: "configuration_errors_do_not_send_requests", kinds: []string{"503", "config"}, requests: []string{"0", "0", "0"}, attempts: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGuardsTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtyOperatingPrincipalEvent{}, &model.AdtyAnomalyDisposition{}))
			oldRetries, oldErrors, oldBatch := common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled
			common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled = 0, false, false
			t.Cleanup(func() {
				common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled = oldRetries, oldErrors, oldBatch
			})
			user := model.User{Username: "failover_user", Status: common.UserStatusEnabled, Quota: 10_000_000}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "synthetic-failover-key", Status: common.TokenStatusEnabled, UnlimitedQuota: true, Group: "default"}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "failover-funds", 10_000_000, 0))
			var mu sync.Mutex
			var requests []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
				mu.Lock()
				requests = append(requests, index)
				mu.Unlock()
				i, err := strconv.Atoi(index)
				if err != nil || i < 0 || i >= len(tc.kinds) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				status, _ := strconv.Atoi(tc.kinds[i])
				if status == 0 {
					status = http.StatusInternalServerError
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if status == http.StatusOK {
					_, _ = w.Write([]byte(`{"id":"chatcmpl-test","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`))
					return
				}
				_, _ = w.Write([]byte(`{"error":{"message":"synthetic upstream rejection","type":"upstream_error"}}`))
			}))
			t.Cleanup(upstream.Close)
			if len(tc.kinds) == 0 && !tc.unassigned {
				ch := model.Channel{Group: "default", Models: "gpt-4o", Status: common.ChannelStatusManuallyDisabled}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, ch.AddAbilities(db))
			}
			channels := make([]model.Channel, len(tc.kinds))
			for i, kind := range tc.kinds {
				base, cost := upstream.URL+"/"+strconv.Itoa(i), float64(len(tc.kinds)-i)
				channels[i] = model.Channel{Type: constant.ChannelTypeOpenAI, Name: "failover_" + strconv.Itoa(i), Key: "synthetic-upstream-key", BaseURL: &base, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
				if i == 2 {
					channels[i].ChannelSource = model.ChannelSourceUpstreamRelay
				}
				if kind == "config" {
					override := `{"operations":[{"mode":"unknown","path":"x"}]}`
					channels[i].ParamOverride = &override
				}
				if kind == "malformed" {
					override := `{"operations":[{"mode":"delete","path":"messages"},{"mode":"return_error","value":"blocked"},{"path":"secret"}]}`
					channels[i].ParamOverride = &override
				}
				require.NoError(t, db.Create(&channels[i]).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-4o", ChannelId: channels[i].Id, Enabled: true}).Error)
				t.Cleanup(func() { service.ClearChannelCooldown(channels[i].Id) })
			}
			service.InitHttpClient()
			w := httptest.NewRecorder()
			engine := gin.New()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":1}`))
			req.Header.Set("Content-Type", "application/json")
			engine.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
				common.SetContextKey(c, constant.ContextKeyTokenUnlimited, true)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
			}, middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				Relay(c, types.RelayFormatOpenAI)
				assert.Equal(t, tc.attempts, service.RequestPolicy(c).Attempts)
			})
			beforeSuccess, beforeFailure := totals(t)
			engine.ServeHTTP(w, req)
			success, failure := totals(t)
			if tc.success {
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.Equal(t, beforeSuccess+1, success)
				assert.Equal(t, beforeFailure, failure)
			} else if tc.unassigned {
				require.Equal(t, http.StatusServiceUnavailable, w.Code)
				assert.Equal(t, beforeSuccess, success)
				assert.Equal(t, beforeFailure, failure, "a model outside this group is a customer error")
			} else {
				assert.Equal(t, beforeSuccess, success)
				assert.Equal(t, beforeFailure+1, failure, "all channel attempts are one terminal failure")
			}
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.requests, requests, w.Body.String())
		})
	}
}

func TestRelayFinalTrafficPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedControllerPG18DB(t)
	model.InitColumnNames()
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.AdtyGroup{}, &model.Option{}, &model.Log{},
		&model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{},
		&model.AdtyOperatingPrincipalEvent{}, &model.AdtyAnomalyDisposition{}, &model.AdtyBalanceLedger{},
		&model.AdtySite{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.Model{}, &model.Vendor{},
	))
	require.NoError(t, db.AutoMigrate(model.ReferralTables()...))
	settings := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	original := *settings
	redis, memory, batch, logs := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	t.Cleanup(func() {
		*settings = original
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = redis, memory, batch, logs
	})
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = false, false, false, false
	settings.UptimeKumaEnabled, settings.TrafficEnabled = true, true
	settings.UptimeKumaGroups = `[{"groupId":"default","monitorMode":"traffic","probeModel":"gpt-4o"}]`
	service.InitHttpClient()
	user := model.User{Username: "relay_final", Group: "default", Status: common.UserStatusEnabled, Quota: 10_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, UnlimitedQuota: true, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "relay-funds", int64(user.Quota), 0))
	mapping := `{"400":502,"429":400}`
	cost := 1.0
	channels := []model.Channel{
		{Type: constant.ChannelTypeOpenAI, Models: "gpt-4o,gpt-image-1,tts-1,text-embedding-3-small"},
		{Type: constant.ChannelTypeAnthropic, Models: "claude-sonnet-4"},
		{Type: constant.ChannelTypeGemini, Models: "gemini-embedding-001,gemini-2.5-flash"},
	}
	for i := range channels {
		ch := &channels[i]
		ch.Group, ch.Status, ch.Name, ch.Key = "default", common.ChannelStatusEnabled, ch.Models, "local"
		ch.ChannelSource, ch.SupplyCostMultiplier, ch.StatusCodeMapping = model.ChannelSourceOfficialPool, &cost, &mapping
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	type counts struct{ success, failure, latency int64 }
	totals := func(t *testing.T, name string) counts {
		t.Helper()
		rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", name, time.Now().Unix())
		require.NoError(t, err)
		var result counts
		for _, row := range rows {
			result.success += row.Success
			result.failure += row.Failure
			result.latency += row.LatencyCount
		}
		return result
	}
	const chat = `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":10}`
	const image = `{"model":"gpt-image-1","prompt":"a tree"}`
	const usage = `"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}`
	const geminiLimit = `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"busy"}}`
	const refused = `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"declined"}]}],` + usage + `}`
	const streamChat = `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"stream":true,"stream_options":{"include_usage":false}}`
	const resStream = `{"model":"gpt-4o","input":"hello","stream":true}`
	const claude = `{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hello"}],"max_tokens":10}`
	const chatUsage = `"usage":{"prompt_tokens":100,"completion_tokens":4,"total_tokens":104}`
	const failed = `data: {"type":"response.failed","response":{"status":"failed","status_details":{"error":{"code":"context_length_exceeded"}}}}`
	const gemini = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	const gemPath = "/v1beta/models/gemini-2.5-flash:generateContent"
	const claudeStart = `data: {"type":"message_start","message":{"role":"assistant","content":[],"usage":{"input_tokens":100,"output_tokens":0}}}` + "\n\n"
	const chatPath = "/v1/chat/completions"
	const responsesPath = "/v1/responses"
	const chatFmt = types.RelayFormatOpenAI
	const gemStream = "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse"
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	const respFmt = types.RelayFormatOpenAIResponses
	for _, tc := range []struct {
		name, path, model      string
		format                 types.RelayFormat
		request, body          string
		upstream, status, hits int
		failure                int64
		paid                   bool
	}{
		{"empty image", "/v1/images/generations", "gpt-image-1", types.RelayFormatOpenAIImage, image, `{"data":[],` + usage + `}`, 200, 500, 3, 1, false},
		{"empty stream image", "/v1/images/generations", "gpt-image-1", types.RelayFormatOpenAIImage, `{"model":"gpt-image-1","prompt":"tree","stream":true}`, `data: {"type":"image_generation.completed","revised_prompt":"tree",` + usage + `}`, 200, 200, 1, 1, false},
		{"quota code", "/v1/chat/completions", "gpt-4o", types.RelayFormatOpenAI, chat, `{"error":{"code":"insufficient_quota"}}`, 400, 502, 1, 1, false},
		{"balance text", "/v1/chat/completions", "gpt-4o", types.RelayFormatOpenAI, chat, `insufficient balance private-upstream-detail`, 400, 502, 1, 1, false},
		{"native embedding", "/v1beta/models/gemini-embedding-001:embedContent", "gemini-embedding-001", types.RelayFormatGemini, `{"content":{"parts":[{"text":"hello"}]}}`, geminiLimit, 200, 400, 3, 1, false},
		{"native batch embedding", "/v1beta/models/gemini-embedding-001:batchEmbedContents", "gemini-embedding-001", types.RelayFormatGemini, `{"requests":[{"model":"models/gemini-embedding-001","content":{"parts":[{"text":"hello"}]}}]}`, geminiLimit, 200, 400, 3, 1, false},
		{"compatible embedding", "/v1/embeddings", "gemini-embedding-001", types.RelayFormatEmbedding, `{"model":"gemini-embedding-001","input":"hello"}`, geminiLimit, 200, 400, 3, 1, false},
		{"native bad input", "/v1beta/models/gemini-2.5-flash:generateContent", "gemini-2.5-flash", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad input"}}`, 200, 502, 3, 0, false},
		{"chat refusal", "/v1/chat/completions", "gpt-4o", types.RelayFormatOpenAI, chat, `{"choices":[{"message":{"role":"assistant","content":null,"refusal":"declined"},"finish_reason":"stop"}]}`, 200, 200, 1, 0, false},
		{"chat stream refusal", "/v1/chat/completions", "gpt-4o", types.RelayFormatOpenAI, strings.TrimSuffix(chat, "}") + `,"stream":true}`, `data: {"choices":[{"delta":{"refusal":"declined"},"finish_reason":"stop"}]}`, 200, 200, 1, 0, false},
		{"responses refusal", "/v1/responses", "gpt-4o", types.RelayFormatOpenAIResponses, `{"model":"gpt-4o","input":"hello"}`, refused, 200, 200, 1, 0, false},
		{"responses stream refusal", "/v1/responses", "gpt-4o", types.RelayFormatOpenAIResponses, `{"model":"gpt-4o","input":"hello","stream":true}`, `data: {"type":"response.refusal.delta","delta":"declined"}` + "\n\n" + `data: {"type":"response.completed","response":{"status":"completed",` + usage + `}}`, 200, 200, 1, 0, false},
		{"strict assigned", "/v1/chat/completions", "gpt-4o", types.RelayFormatOpenAI, chat, "", 0, 503, 0, 1, false},
		{"strict unassigned", "/v1/chat/completions", "unassigned", types.RelayFormatOpenAI, strings.Replace(chat, "gpt-4o", "unassigned", 1), "", 0, 503, 0, 0, false},
		{"key without message", chatPath, "gpt-4o", chatFmt, chat, `{"error":{"code":"invalid_api_key"}}`, 400, 502, 3, 1, false},
		{"context without message", chatPath, "gpt-4o", chatFmt, chat, `{"error":{"code":"context_length_exceeded"}}`, 500, 500, 3, 0, false},
		{"mapped 429 balance", chatPath, "gpt-4o", chatFmt, chat, `{"error":{"code":"insufficient_quota","message":"no credit"}}`, 429, 400, 3, 1, false},
		{"chat JSON error on stream", chatPath, "gpt-4o", chatFmt, streamChat, `{"error":{"code":"context_length_exceeded"}}`, 200, 502, 3, 0, false},
		{"chat empty", chatPath, "gpt-4o", chatFmt, chat, `{"choices":[{"message":{"content":""},"finish_reason":"stop"}],` + chatUsage + `}`, 200, 502, 3, 1, false},
		{"chat hidden usage only", chatPath, "gpt-4o", chatFmt, streamChat, `data: {"choices":[],` + chatUsage + `}` + "\n\ndata: [DONE]", 200, 502, 3, 1, false},
		{"chat blank stream", chatPath, "gpt-4o", chatFmt, streamChat, `data: {"choices":[{"delta":{"content":"  "},"finish_reason":"stop"}],` + chatUsage + `}`, 200, 200, 1, 1, false},
		{"chat tool", chatPath, "gpt-4o", chatFmt, chat, `{"choices":[{"message":{"content":null,"tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],` + chatUsage + `}`, 200, 200, 1, 0, true},
		{"chat split event", chatPath, "gpt-4o", chatFmt, streamChat, "data: {\"choices\":[\r\n" + `data: {"index":0,"delta":{"content":"hello"},"finish_reason":"stop"}],` + chatUsage + `}` + "\r\n\r\ndata: [DONE]", 200, 200, 1, 0, true},
		{"chat after output", chatPath, "gpt-4o", chatFmt, streamChat, `data: {"choices":[{"delta":{"content":"hello"}}]}` + "\n\n" + `data: {"error":{"code":"server_error","message":"truncated"}}`, 200, 200, 1, 1, true},
		{"duplicate candidate", chatPath, "gpt-4o", chatFmt, strings.TrimSuffix(chat, "}") + `,"n":2}`, `{"choices":[{"index":0,"message":{"content":"a"},"finish_reason":"stop"},{"index":0,"message":{"content":"b"},"finish_reason":"stop"}],` + chatUsage + `}`, 200, 200, 1, 1, true},
		{"empty responses", responsesPath, "gpt-4o", respFmt, `{"model":"gpt-4o","input":"hello"}`, `{"status":"completed","output":[],` + usage + `}`, 200, 502, 3, 1, false},
		{"empty responses stream", responsesPath, "gpt-4o", respFmt, resStream, `data: {"type":"response.completed","response":{"status":"completed","output":[],` + usage + `}}`, 200, 502, 3, 1, false},
		{"responses detail", responsesPath, "gpt-4o", respFmt, resStream, failed, 200, 502, 3, 0, false},
		{"responses detail after start", responsesPath, "gpt-4o", respFmt, resStream, `data: {"type":"response.created","response":{"status":"in_progress"}}` + "\n\n" + failed, 200, 200, 1, 0, false},
		{"responses detail HTTP", responsesPath, "gpt-4o", respFmt, `{"model":"gpt-4o","input":"hello"}`, `{"status":"failed","status_details":{"error":{"code":"context_length_exceeded"}},` + usage + `}`, 200, 502, 3, 0, false},
		{"responses content part", responsesPath, "gpt-4o", respFmt, resStream, `data: {"type":"response.content_part.done","part":{"type":"output_text","text":"hello"}}` + "\n\n" + `data: {"type":"response.completed","response":{"status":"completed","output":[],` + usage + `}}`, 200, 200, 1, 0, true},
		{"empty Claude", "/v1/messages", "claude-sonnet-4", types.RelayFormatClaude, claude, `{"type":"message","content":[],"stop_reason":"end_turn",` + usage + `}`, 200, 502, 3, 1, false},
		{"Claude quota", "/v1/messages", "claude-sonnet-4", types.RelayFormatClaude, claude, `{"type":"error","error":{"code":"insufficient_quota"}}`, 200, 502, 1, 1, false},
		{"Claude after output", "/v1/messages", "claude-sonnet-4", types.RelayFormatClaude, strings.TrimSuffix(claude, "}") + `,"stream":true}`, claudeStart + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}` + "\n\n" + `data: {"type":"error","error":{"type":"overloaded_error","message":"truncated"}}`, 200, 200, 1, 1, true},
		{"empty Gemini", gemPath, "gemini-2.5-flash", types.RelayFormatGemini, gemini, `{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}],"usageMetadata":{"promptTokenCount":100}}`, 200, 502, 3, 1, false},
		{"Gemini status", gemPath, "gemini-2.5-flash", types.RelayFormatGemini, gemini, `{"error":{"code":400,"status":"RESOURCE_EXHAUSTED","message":"busy"}}`, 400, 502, 3, 1, false},
		{"empty vectors", "/v1/embeddings", "text-embedding-3-small", types.RelayFormatEmbedding, `{"model":"text-embedding-3-small","input":"hello"}`, `{"data":[],"usage":{"prompt_tokens":1000,"total_tokens":1000}}`, 200, 502, 3, 1, false},
		{"empty native vector", "/v1beta/models/gemini-embedding-001:embedContent", "gemini-embedding-001", types.RelayFormatGemini, `{"content":{"parts":[{"text":"hi"}]}}`, `{"embedding":{"values":[]},"usageMetadata":{"promptTokenCount":100}}`, 200, 502, 3, 1, false},
		{"responses cancelled", responsesPath, "gpt-4o", respFmt, `{"model":"gpt-4o","input":"hello"}`, `{"status":"cancelled","output":[],` + usage + `}`, 200, 200, 1, 0, false},
		{"responses partial", responsesPath, "gpt-4o", respFmt, `{"model":"gpt-4o","input":"hello"}`, `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}],` + usage + `}`, 200, 200, 1, 1, true},
		{"empty Claude stream", "/v1/messages", "claude-sonnet-4", types.RelayFormatClaude, strings.TrimSuffix(claude, "}") + `,"stream":true}`, claudeStart + `data: {"type":"message_stop"}`, 200, 200, 1, 1, false},
		{"empty Gemini stream", gemStream, "gemini-2.5-flash", types.RelayFormatGemini, gemini, `data: {"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100}}`, 200, 200, 1, 1, false},
		{"Gemini image", gemStream, "gemini-2.5-flash", types.RelayFormatGemini, gemini, `data: {"candidates":[{"index":0,"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"` + png + `"}}]}}]}` + "\n\n" + `data: {"candidates":[{"index":0,"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":4,"totalTokenCount":104}}`, 200, 200, 1, 0, true},
		{"chat tool monitoring off", chatPath, "gpt-4o", chatFmt, chat, `{"choices":[{"message":{"content":null,"tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}],` + chatUsage + `}`, 200, 200, 1, 0, true},
		{"empty speech", "/v1/audio/speech", "tts-1", types.RelayFormatOpenAIAudio, `{"model":"tts-1","voice":"alloy","input":"hello","stream_format":"sse"}`, `data: {"type":"speech.audio.done",` + usage + `}`, 200, 502, 3, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "chat tool monitoring off" {
				settings.TrafficEnabled = false
				t.Cleanup(func() { settings.TrafficEnabled = true })
			}
			var hits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				switch {
				case strings.HasPrefix(tc.body, "data:"):
					w.Header().Set("Content-Type", "text/event-stream")
				case !strings.HasPrefix(tc.body, "{"):
					w.Header().Set("Content-Type", "text/plain")
				default:
					w.Header().Set("Content-Type", "application/json")
				}
				if tc.upstream != 0 {
					w.WriteHeader(tc.upstream)
				}
				_, _ = w.Write([]byte(tc.body + "\n\n"))
			}))
			t.Cleanup(upstream.Close)
			for i := range channels {
				require.NoError(t, db.Model(&channels[i]).Update("base_url", upstream.URL).Error)
				service.ClearChannelCooldown(channels[i].Id)
			}
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.request))
			req.Header.Set("Content-Type", "application/json")
			if tc.hits == 0 {
				affinity := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
				old := *affinity
				t.Cleanup(func() { *affinity = old })
				*affinity = operation_setting.ChannelAffinitySetting{
					Enabled: true, SessionMode: "strict", MaxEntries: 100, DefaultTTLSeconds: 60,
					Rules: []operation_setting.ChannelAffinityRule{{
						Name: "strict-http", ModelRegex: []string{".*"}, SessionMode: "strict",
						KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
					}},
				}
				req.Header.Set("X-Session", common.GetUUID())
				seed, _ := gin.CreateTestContext(httptest.NewRecorder())
				seed.Request = req
				_, _ = service.GetPreferredChannelByAffinity(seed, tc.model, "default")
				service.RecordChannelAffinity(seed, 999)
			}
			id := common.NewRequestId()
			engine := gin.New()
			engine.POST("/*path", func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				c.Set(common.RequestIdKey, id)
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
				common.SetContextKey(c, constant.ContextKeyTokenUnlimited, true)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) { Relay(c, tc.format) })
			var before model.User
			require.NoError(t, db.First(&before, user.Id).Error)
			group, individual := totals(t, ""), totals(t, tc.model)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Equal(t, int32(tc.hits), hits.Load(), w.Body.String())
			assert.NotContains(t, w.Body.String(), "private-upstream-detail")
			if tc.paid && tc.failure == 0 && settings.TrafficEnabled {
				group.success++
				individual.success++
				group.latency++
				individual.latency++
			}
			group.failure += tc.failure
			individual.failure += tc.failure
			assert.Equal(t, group, totals(t, ""))
			assert.Equal(t, individual, totals(t, tc.model))
			if tc.hits == 0 {
				assert.Contains(t, w.Body.String(), "strict_session_binding_unavailable")
			} else if tc.paid {
				var after model.User
				require.NoError(t, db.First(&after, user.Id).Error)
				var op model.BillingOperation
				require.NoError(t, db.Where("operation_key = ?", "request:"+id).First(&op).Error)
				assert.Equal(t, model.BillingSettled, op.State)
				assert.Positive(t, op.AppliedQuota)
				assert.Equal(t, op.AppliedQuota, before.Quota-after.Quota)
				switch tc.name {
				case "chat tool", "chat tool monitoring off":
					// Default gpt-4o price, 100 input and 4 output tokens.
					assert.Equal(t, 145, op.AppliedQuota)
				case "Gemini image":
					rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", tc.model, time.Now().Unix())
					require.NoError(t, err)
					require.NotEmpty(t, rows)
					assert.Equal(t, "image", rows[len(rows)-1].LatencyKind)
				}
				if strings.HasSuffix(tc.name, "after output") {
					assert.Contains(t, w.Body.String(), "truncated")
				}
				if tc.name == "chat split event" {
					assert.Contains(t, w.Body.String(), "hello")
					assert.Equal(t, 2, strings.Count(w.Body.String(), "data:"))
				}
			} else if !strings.HasSuffix(tc.name, "refusal") {
				var after model.User
				require.NoError(t, db.First(&after, user.Id).Error)
				assert.Equal(t, before.Quota, after.Quota)
				var op model.BillingOperation
				require.NoError(t, db.Where("operation_key = ?", "request:"+id).First(&op).Error)
				assert.Equal(t, model.BillingRefunded, op.State)
				assert.Zero(t, op.AppliedQuota)
				if tc.format == types.RelayFormatOpenAIImage {
					assert.Contains(t, w.Body.String(), string(types.ErrorCodeEmptyResponse))
				}
			} else {
				assert.Contains(t, w.Body.String(), "declined")
			}
		})
	}
}
