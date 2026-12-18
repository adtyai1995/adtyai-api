package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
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
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R21_02_03_04_TerminalAndHiddenReasoningSettlement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Channel{},
		&model.Ability{},
		&model.AdtyGroup{},
		&model.Option{},
		&model.Log{},
		&model.BillingOperation{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.PaymentOrder{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyBalanceLedger{},
		&model.AdtySite{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.Model{},
		&model.Vendor{},
	))
	require.NoError(t, db.AutoMigrate(model.ReferralTables()...))
	origDB, origLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = origDB, origLogDB
		model.InitColumnNames()
	})
	model.InitColumnNames()

	origRedis, origMem, origBatch, origErrLog := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = false, false, false, false
	t.Cleanup(func() {
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = origRedis, origMem, origBatch, origErrLog
	})

	settings := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	origSettings := *settings
	settings.UptimeKumaEnabled, settings.TrafficEnabled = true, true
	settings.UptimeKumaGroups = `[{"groupId":"r21_group","monitorMode":"traffic","probeModel":"gpt-4o"}]`
	t.Cleanup(func() {
		*settings = origSettings
	})

	service.InitHttpClient()

	user := model.User{Username: "r21_relay", Group: "r21_group", Status: common.UserStatusEnabled, Quota: 10_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, UnlimitedQuota: true, Group: "r21_group"}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "r21-funds", int64(user.Quota), 0))

	cost := 1.0
	channels := []model.Channel{
		{Type: constant.ChannelTypeOpenAI, Models: "gpt-4o"},
		{Type: constant.ChannelTypeGemini, Models: "gemini-2.5-flash"},
	}
	for i := range channels {
		ch := &channels[i]
		ch.Group, ch.Status, ch.Name, ch.Key = "r21_group", common.ChannelStatusEnabled, ch.Models, "local"
		ch.ChannelSource, ch.SupplyCostMultiplier = model.ChannelSourceOfficialPool, &cost
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}

	const (
		chatPath      = "/v1/chat/completions"
		responsesPath = "/v1/responses"
		gemPath       = "/v1beta/models/gemini-2.5-flash:generateContent"
		gemStream     = "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse"
		chatReq       = `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":10}`
		chatStreamReq = `{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"stream":true,"stream_options":{"include_usage":true}}`
		gemChatReq    = `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hello"}]}`
		gemChatStream = `{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hello"}],"stream":true}`
		gemRespReq    = `{"model":"gemini-2.5-flash","input":"hello"}`
		gemRespStream = `{"model":"gemini-2.5-flash","input":"hello","stream":true}`
		gemNativeReq  = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
		respReq       = `{"model":"gpt-4o","input":"hello"}`
		respStreamReq = `{"model":"gpt-4o","input":"hello","stream":true}`
	)

	cases := []struct {
		name      string
		path      string
		model     string
		format    types.RelayFormat
		request   string
		body      string
		wantState string
		wantFail  int64
	}{
		{
			name:      "R21-02 responses HTTP encrypted_content reasoning incomplete is billed",
			path:      responsesPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAIResponses,
			request:   respReq,
			body:      `{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"rs_1","type":"reasoning","encrypted_content":"gAAAAAB..."}],"usage":{"input_tokens":100,"output_tokens":512,"total_tokens":612,"output_tokens_details":{"reasoning_tokens":512}}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-02 responses HTTP hidden reasoning without encrypted_content is billed",
			path:      responsesPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAIResponses,
			request:   respReq,
			body:      `{"id":"resp_2","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":100,"output_tokens":256,"total_tokens":356,"output_tokens_details":{"reasoning_tokens":256}}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-02 responses HTTP content_filter incomplete is billed without failure",
			path:      responsesPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAIResponses,
			request:   respReq,
			body:      `{"id":"resp_3","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[],"usage":{"input_tokens":100,"output_tokens":10,"total_tokens":110}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-02 responses stream hidden reasoning incomplete is billed",
			path:      responsesPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAIResponses,
			request:   respStreamReq,
			body:      `data: {"type":"response.created","response":{"id":"resp_s1","status":"in_progress"}}` + "\n\n" + `data: {"type":"response.incomplete","response":{"id":"resp_s1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":100,"output_tokens":256,"total_tokens":356,"output_tokens_details":{"reasoning_tokens":256}}}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-02 responses HTTP bare cancelled still refunds",
			path:      responsesPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAIResponses,
			request:   respReq,
			body:      `{"id":"resp_c1","status":"cancelled","output":[],"usage":{"input_tokens":100,"output_tokens":4,"total_tokens":104}}`,
			wantState: model.BillingRefunded,
			wantFail:  0,
		},
		{
			name:      "R21-03 gemini native HTTP SAFETY empty candidate delivers and settles",
			path:      gemPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatGemini,
			request:   gemNativeReq,
			body:      `{"candidates":[{"index":0,"finishReason":"SAFETY","content":{"parts":[]}}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":0,"totalTokenCount":120}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-03 gemini native stream PROHIBITED_CONTENT empty candidate delivers and settles",
			path:      gemStream,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatGemini,
			request:   gemNativeReq,
			body:      `data: {"candidates":[{"index":0,"finishReason":"PROHIBITED_CONTENT"}],"usageMetadata":{"promptTokenCount":120,"totalTokenCount":120}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-03 openai chat on gemini HTTP SAFETY delivers and settles",
			path:      chatPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatOpenAI,
			request:   gemChatReq,
			body:      `{"candidates":[{"index":0,"finishReason":"SAFETY","content":{"parts":[]}}],"usageMetadata":{"promptTokenCount":120,"totalTokenCount":120}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-03 openai chat on gemini stream SAFETY delivers and settles",
			path:      chatPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatOpenAI,
			request:   gemChatStream,
			body:      `data: {"candidates":[{"index":0,"finishReason":"SAFETY"}],"usageMetadata":{"promptTokenCount":120,"totalTokenCount":120}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-03 openai responses on gemini stream SAFETY delivers and settles",
			path:      responsesPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatOpenAIResponses,
			request:   gemRespStream,
			body:      `data: {"candidates":[{"index":0,"finishReason":"SAFETY"}],"usageMetadata":{"promptTokenCount":120,"totalTokenCount":120}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 openai chat HTTP length with reasoning_tokens delivers and settles",
			path:      chatPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAI,
			request:   chatReq,
			body:      `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":100,"completion_tokens":512,"total_tokens":612,"completion_tokens_details":{"reasoning_tokens":512}}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 openai chat stream length with reasoning_tokens delivers and settles",
			path:      chatPath,
			model:     "gpt-4o",
			format:    types.RelayFormatOpenAI,
			request:   chatStreamReq,
			body:      `data: {"id":"chatcmpl-2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n" + `data: {"id":"chatcmpl-2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}` + "\n\n" + `data: {"id":"chatcmpl-2","object":"chat.completion.chunk","model":"gpt-4o","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":512,"total_tokens":612,"completion_tokens_details":{"reasoning_tokens":512}}}` + "\n\ndata: [DONE]",
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 gemini native HTTP MAX_TOKENS with thoughtsTokenCount delivers and settles",
			path:      gemPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatGemini,
			request:   gemNativeReq,
			body:      `{"candidates":[{"index":0,"finishReason":"MAX_TOKENS","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":100,"thoughtsTokenCount":512,"totalTokenCount":612}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 gemini native stream MAX_TOKENS split usage delivers and settles",
			path:      gemStream,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatGemini,
			request:   gemNativeReq,
			body:      `data: {"candidates":[{"index":0,"finishReason":"MAX_TOKENS","content":{"role":"model"}}]}` + "\n\n" + `data: {"usageMetadata":{"promptTokenCount":100,"thoughtsTokenCount":512,"totalTokenCount":612}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 openai chat on gemini stream MAX_TOKENS split usage delivers and settles",
			path:      chatPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatOpenAI,
			request:   gemChatStream,
			body:      `data: {"candidates":[{"index":0,"finishReason":"MAX_TOKENS","content":{"role":"model"}}]}` + "\n\n" + `data: {"usageMetadata":{"promptTokenCount":100,"thoughtsTokenCount":512,"totalTokenCount":612}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
		{
			name:      "R21-04 openai responses on gemini HTTP MAX_TOKENS with thoughtsTokenCount delivers and settles",
			path:      responsesPath,
			model:     "gemini-2.5-flash",
			format:    types.RelayFormatOpenAIResponses,
			request:   gemRespReq,
			body:      `{"candidates":[{"index":0,"finishReason":"MAX_TOKENS","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":100,"thoughtsTokenCount":512,"totalTokenCount":612}}`,
			wantState: model.BillingSettled,
			wantFail:  0,
		},
	}

	failCount := func(t *testing.T, modelName string) int64 {
		t.Helper()
		rows, err := service.ReadMonitorTraffic(t.Context(), 0, "r21_group", modelName, time.Now().Unix())
		require.NoError(t, err)
		var total int64
		for _, row := range rows {
			total += row.Failure
		}
		return total
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if strings.HasPrefix(tc.body, "data:") {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body + "\n\n"))
			}))
			t.Cleanup(upstream.Close)

			for i := range channels {
				require.NoError(t, db.Model(&channels[i]).Update("base_url", upstream.URL).Error)
				service.ClearChannelCooldown(channels[i].Id)
			}

			beforeFail := failCount(t, tc.model)
			var beforeUser model.User
			require.NoError(t, db.First(&beforeUser, user.Id).Error)

			reqID := common.NewRequestId()
			engine := gin.New()
			engine.POST("/*path", func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				c.Set(common.RequestIdKey, reqID)
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
				common.SetContextKey(c, constant.ContextKeyTokenUnlimited, true)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "r21_group")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "r21_group")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "r21_group")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) { Relay(c, tc.format) })

			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.request))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code, "resp=%s", w.Body.String())
			assert.Equal(t, int32(1), hits.Load(), "must not retry; resp=%s", w.Body.String())
			assert.Equal(t, beforeFail+tc.wantFail, failCount(t, tc.model))

			var op model.BillingOperation
			require.NoError(t, db.Where("operation_key = ?", "request:"+reqID).First(&op).Error)
			assert.Equal(t, tc.wantState, op.State)
			var afterUser model.User
			require.NoError(t, db.First(&afterUser, user.Id).Error)
			if tc.wantState == model.BillingSettled {
				assert.Positive(t, op.AppliedQuota)
				assert.Equal(t, op.AppliedQuota, beforeUser.Quota-afterUser.Quota)
			} else {
				assert.Zero(t, op.AppliedQuota)
				assert.Equal(t, beforeUser.Quota, afterUser.Quota)
			}
		})
	}
}
