package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestRealtimeTrafficOwnership(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	traffic := service.RealtimeTrafficFor(c)
	assert.False(t, service.RealtimeTrafficStarted(c), "a dial failure belongs to the HTTP recorder")
	var wg sync.WaitGroup
	wg.Go(func() { service.StartRealtimeTraffic(c, &relaycommon.RelayInfo{}) })
	wg.Go(func() { _ = service.RealtimeTrafficStarted(c); traffic.End(false) })
	wg.Wait()
	assert.True(t, service.RealtimeTrafficStarted(c), "even an idle established session must skip the HTTP outcome")
}

func wsTrafficTotals(t *testing.T, name string) service.TrafficMinute {
	t.Helper()
	rows, err := service.ReadMonitorTraffic(t.Context(), 0, "default", name, time.Now().Unix())
	require.NoError(t, err)
	var total service.TrafficMinute
	for _, row := range rows {
		total.Success += row.Success
		total.Failure += row.Failure
		total.LatencyCount += row.LatencyCount
		total.LatencySumMs += row.LatencySumMs
		if row.LatencyCount > 0 {
			total.LatencyKind = row.LatencyKind
		}
	}
	return total
}

func TestWebSocketTrafficThroughRelay(t *testing.T) {
	var db *gorm.DB
	if os.Getenv("ADTY_TEST_PG_DSN") == "" {
		db = setupGuardsTestDB(t)
	} else {
		t.Cleanup(model.InitColumnNames)
		db = openIsolatedControllerPG18DB(t)
		model.InitColumnNames()
		oldRedis, oldCache := common.RedisEnabled, common.MemoryCacheEnabled
		common.RedisEnabled, common.MemoryCacheEnabled = false, false
		t.Cleanup(func() {
			common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldCache
			model.InvalidatePricingCache()
			model.ResetAdtyTableExistsCache()
		})
		model.InvalidatePricingCache()
		model.ResetAdtyTableExistsCache()
		tables := []any{&model.Option{}, &model.User{}, &model.AdtySite{}, &model.AdtySiteStaff{}, &model.AdtyWithdrawal{},
			&model.AdtyBalanceLedger{}, &model.AdtyGroup{}, &model.AdtyTeam{}, &model.AdtyTeamMember{},
			&model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}}
		require.NoError(t, db.AutoMigrate(append(tables, model.ReferralTables()...)...))
	}
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtyOperatingPrincipalEvent{}, &model.AdtyAnomalyDisposition{}, &model.Log{}))
	cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	site := config.GlobalConfig.Get("adty_site_setting").(*adty_setting.SiteSetting)
	oldSettings, oldURL, oldBatch, oldErrors := *cfg, site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	t.Cleanup(func() {
		*cfg, site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled = oldSettings, oldURL, oldBatch, oldErrors
	})
	cfg.UptimeKumaEnabled, cfg.TrafficEnabled = true, true
	cfg.UptimeKumaGroups = `[{"groupId":"default","monitorMode":"traffic","probeModel":"gpt-4o"}]`
	site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled = "https://api.ws.test", false, false
	user := model.User{Username: "ws_traffic_user", Group: "default", Status: common.UserStatusEnabled, Quota: 10_000_000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "syntheticws", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "ws-funds", 10_000_000, 0))

	targets := make(chan *websocket.Conn, 1)
	var reject atomic.Pointer[http.HandlerFunc]
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler := reject.Load(); handler != nil {
			(*handler)(w, r)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			targets <- conn
		}
	}))
	t.Cleanup(upstream.Close)
	cost, setting := 1.0, `{"responses_websocket_enabled":true}`
	ch := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "local-ws", Key: "synthetic", BaseURL: &upstream.URL, Setting: &setting, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o,gpt-realtime-2.1,gpt-6.1-sol", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	t.Cleanup(func() { service.ClearChannelCooldown(ch.Id) })
	engine := gin.New()
	ended := make(chan bool, 1)
	engine.Use(func(c *gin.Context) { c.Next(); ended <- service.RealtimeTrafficStarted(c) }, middleware.RequestId(), middleware.TokenAuth())
	engine.GET("/v1/responses", ResponsesWebSocket)
	engine.GET("/v1/realtime", middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIRealtime) })
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	headers := http.Header{"Host": {"api.ws.test"}, "Authorization": {"Bearer " + token.Key}}
	dial := func(t *testing.T, path string) *websocket.Conn {
		t.Helper()
		client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+path, headers)
		if resp != nil {
			defer resp.Body.Close()
		}
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		require.NoError(t, client.SetReadDeadline(time.Now().Add(10*time.Second)))
		return client
	}
	getTarget := func(t *testing.T, client *websocket.Conn) *websocket.Conn {
		t.Helper()
		var target *websocket.Conn
		select {
		case target = <-targets:
		case <-time.After(5 * time.Second):
			_, data, err := client.ReadMessage()
			t.Fatalf("missing local upstream connection, received %s (%v)", data, err)
		}
		t.Cleanup(func() { _ = target.Close() })
		require.NoError(t, target.SetReadDeadline(time.Now().Add(10*time.Second)))
		return target
	}
	waitEnd := func(t *testing.T, started bool) {
		t.Helper()
		select {
		case got := <-ended:
			assert.Equal(t, started, got)
		case <-time.After(5 * time.Second):
			t.Fatal("websocket relay did not exit")
		}
	}
	const responseCreate = `{"type":"response.create","model":"gpt-4o","input":"hello"}`
	for _, tc := range []struct {
		name        string
		enabled     bool
		wantSamples int64
	}{
		{"realtime_usage", true, 5},
		{"realtime_usage_disabled", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := wsTrafficTotals(t, "gpt-4o")
			cfg.TrafficEnabled = tc.enabled
			t.Cleanup(func() { cfg.TrafficEnabled = true })
			var account model.User
			require.NoError(t, db.First(&account, user.Id).Error)
			balance := account.Quota
			client := dial(t, "/v1/realtime?model=gpt-4o")
			target := getTarget(t, client)
			const create = `{"type":"response.create"}`
			const first = `{"type":"response.done","response":{"id":"first","status":"completed","usage":{"input_tokens":20,"output_tokens":10}}}`
			forward := func(from, to *websocket.Conn, body string) {
				t.Helper()
				require.NoError(t, from.WriteMessage(websocket.TextMessage, []byte(body)))
				_, msg, err := to.ReadMessage()
				require.NoError(t, err)
				require.JSONEq(t, body, string(msg))
			}
			forward(client, target, create)
			forward(target, client, first)
			require.NoError(t, db.First(&account, user.Id).Error)
			firstBalance := account.Quota
			assert.Less(t, firstBalance, balance)
			forward(target, client, first)
			forward(client, target, create)
			forward(target, client, first) // replay while the next create has no ID yet
			require.NoError(t, db.First(&account, user.Id).Error)
			assert.Equal(t, firstBalance, account.Quota)
			const second = `{"type":"response.completed","response":{"id":"second","usage":{"input_tokens":40,"output_tokens":30,"output_token_details":{"audio_tokens":30}}}}`
			forward(target, client, second)
			forward(target, client, strings.Replace(second, "response.completed", "response.done", 1))
			// Server VAD can start without a client create. A late replay must
			// not consume its local estimate or replace the provider's usage.
			forward(target, client, `{"type":"response.created","response":{"id":"voice"}}`)
			forward(target, client, `{"type":"response.audio.delta","response_id":"voice","delta":"`+strings.Repeat("A", 64000)+`"}`)
			forward(target, client, first)
			forward(target, client, `{"type":"response.done","response":{"id":"voice","usage":{"input_tokens":60,"output_tokens":50,"output_token_details":{"audio_tokens":50}}}}`)
			for range 2 {
				forward(client, target, create)
				forward(target, client, `{"type":"response.done","response":{"usage":{"input_tokens":5,"output_tokens":3}}}`)
			}
			forward(client, target, create)
			forward(target, client, `{"type":"response.created","response":{"id":"cancel"}}`)
			forward(client, target, `{"type":"response.cancel","response_id":"cancel"}`)
			for range 2 {
				forward(target, client, `{"type":"response.done","response":{"id":"cancel","status":"cancelled","usage":{"input_tokens":8,"output_tokens":2}}}`)
			}
			require.NoError(t, client.Close())
			_, _, err := target.ReadMessage()
			require.Error(t, err)
			waitEnd(t, true)
			cfg.TrafficEnabled = true
			after := wsTrafficTotals(t, "gpt-4o")
			assert.Equal(t, tc.wantSamples, after.Success-before.Success)
			assert.Equal(t, before.Failure, after.Failure)
			var log model.Log
			require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Last(&log).Error)
			assert.Equal(t, 138, log.PromptTokens)
			assert.Equal(t, 98, log.CompletionTokens)
			assert.Equal(t, int64(80), gjson.Get(log.Other, "audio_output").Int())
			require.NoError(t, db.First(&account, user.Id).Error)
			assert.Positive(t, log.Quota)
			assert.Equal(t, log.Quota, balance-account.Quota)
		})
	}

	// Exercise the wire shape at both ends of the gateway. A leading > sends
	// a client frame. A leading - injects a stale frame that must not reach
	// the client (the next read must still match the following frame).
	const (
		rtCreate   = `>{"type":"response.create","event_id":"createA","response":{"conversation":"none"}}`
		rtNext     = `>{"type":"response.create","event_id":"createB","response":{"conversation":"auto"}}`
		startA     = `{"type":"response.created","response":{"id":"A","status":"in_progress","conversation_id":null}}`
		startB     = `{"type":"response.created","response":{"id":"B","status":"in_progress","conversation_id":"conv"}}`
		textA      = `{"type":"response.output_text.delta","response_id":"A","item_id":"msg_A","delta":"hello world"}`
		argsA      = `{"type":"response.function_call_arguments.delta","event_id":"argsA","response_id":"A","item_id":"item_A","call_id":"call_a","delta":"{\"city\":\"London\",\"units\":\"Celsius\"}"}`
		estimateA  = `{"type":"response.done","response":{"id":"A","status":"completed"}}`
		doneA      = `{"type":"response.done","response":{"id":"A","status":"completed","usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}}`
		measuredA  = `{"type":"response.completed","response":{"id":"A","status":"completed","usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}}`
		measuredB  = `{"type":"response.completed","response":{"id":"B","status":"completed","usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}}`
		cancelA    = `>{"type":"response.cancel","event_id":"ca","response_id":"A"}`
		rejectA    = `{"type":"error","error":{"event_id":"ca","type":"invalid_request_error","code":"response_not_active"}}`
		cancelB    = `>{"type":"response.cancel","event_id":"cb","response_id":"B"}`
		cancelledB = `{"type":"response.done","response":{"id":"B","status":"cancelled","usage":{"input_tokens":5,"output_tokens":1}}}`
		wsCreate   = ">" + responseCreate
		deltaA     = `{"type":"response.output_text.delta","item_id":"msg_A","output_index":0,"content_index":0,"delta":"one two three four five","sequence_number":3,"logprobs":[]}`
		outputB    = `{"type":"response.completed","response":{"id":"B","status":"completed","output":[{"id":"msg_B","type":"message","content":[{"type":"output_text","text":"yes"}]}]}}`
		failedA    = `{"type":"response.failed","response":{"id":"A","status":"failed","error":{"type":"server_error","code":"server_error"},"usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}}`
	)
	pcm := strings.Repeat("A", 64000)
	cleared := []string{`>{"type":"input_audio_buffer.append","audio":"` + pcm + `"}`, `>{"type":"input_audio_buffer.clear"}`, `{"type":"input_audio_buffer.cleared"}`}
	replay := []string{rtCreate, startA, argsA, doneA, argsA, measuredA}
	cachedAudio := `{"type":"response.done","response":{"id":"A","status":"completed","usage":{"input_tokens":2048,"output_tokens":16,"total_tokens":2064,"input_token_details":{"audio_tokens":1024,"text_tokens":1024,"cached_tokens":1024,"cached_tokens_details":{"image_tokens":0,"audio_tokens":1024,"text_tokens":0}},"output_token_details":{"text_tokens":16}}}}`
	cachedText := strings.Replace(cachedAudio, `"audio_tokens":1024,"text_tokens":0`, `"audio_tokens":0,"text_tokens":1024`, 1)
	for _, tc := range []struct {
		name                        string
		frames                      []string
		input, output, quota        int
		successes, failures, firsts int64
	}{
		{"rt_replay", replay, 20, 10, 160, 1, 0, 1},
		{"rt_replay_off", replay, 20, 10, 160, 0, 0, 0},
		{"rt_clear", cleared, 0, 0, 0, 0, 0, 0},
		{"rt_clear_off", cleared, 0, 0, 0, 0, 0, 0},
		{"rt_interleave_ab", []string{rtCreate, startA, rtNext, startB, argsA, estimateA, measuredB}, 20, 20, 280, 2, 0, 1},
		{"rt_interleave_ba", []string{rtCreate, startA, rtNext, startB, argsA, measuredB, estimateA}, 20, 20, 280, 2, 0, 1},
		{"rt_cached_audio", []string{rtCreate, startA, cachedAudio}, 2048, 16, 2445, 1, 0, 0},
		{"rt_cached_text", []string{rtCreate, startA, cachedText}, 2048, 16, 16781, 1, 0, 0},
		{"rt_ga_audio", []string{rtCreate, startA, `{"type":"response.output_audio.delta","response_id":"A","delta":"` + pcm + `"}`, estimateA}, 0, 13, 416, 1, 0, 1},
		{"rt_ga_text", []string{rtCreate, startA, textA, estimateA}, 0, 2, 24, 1, 0, 1},
		{"rt_supplement", []string{rtCreate, startA, textA, estimateA, measuredA, doneA}, 20, 10, 160, 1, 0, 1},
		{"rt_supplement_refund", []string{rtCreate, startA, argsA, estimateA, `{"type":"response.completed","response":{"id":"A","status":"completed","usage":{"input_tokens":1,"output_tokens":1}}}`}, 1, 1, 14, 1, 0, 1},
		{"rt_delta_replay", []string{rtCreate, startA, argsA, argsA, estimateA}, 0, 10, 120, 1, 0, 1},
		{"rt_committed_audio", []string{cleared[0], `>{"type":"input_audio_buffer.commit"}`, cleared[0], `{"type":"input_audio_buffer.committed"}`, cleared[1], rtNext, startB, `{"type":"response.done","response":{"id":"B","status":"completed"}}`}, 27, 0, 432, 1, 0, 0},
		{"rt_cancel_zero_usage", []string{rtCreate, startA, argsA, `{"type":"response.done","response":{"id":"A","status":"cancelled","usage":{"total_tokens":0,"input_tokens":0,"output_tokens":0}}}`}, 0, 0, 0, 0, 0, 0},
		{"rt_failed_usage", []string{rtCreate, startA, failedA, doneA}, 20, 10, 160, 0, 1, 0},
		// Each turn is below 272k, even though the connection sum exceeds it.
		{"rt_supplement_tiers", []string{rtCreate, startA, textA, estimateA, rtNext, startB, `{"type":"response.completed","response":{"id":"B","status":"completed","usage":{"input_tokens":150000,"output_tokens":10}}}`, `{"type":"response.done","response":{"id":"A","status":"completed","usage":{"input_tokens":150000,"output_tokens":10}}}`}, 300000, 20, 300100, 2, 0, 1},
		{"rt_supplement_empty", []string{rtCreate, startA, estimateA, measuredA}, 20, 10, 160, 1, 0, 0},
		{"rt_cancel_default", []string{rtCreate, startA, rtNext, startB, `>{"type":"response.cancel"}`, cancelledB, textA, doneA}, 25, 11, 182, 1, 0, 1},
		{"rt_cancel_rejected", []string{rtCreate, startA, `>{"type":"response.cancel","response_id":"A"}`, `{"type":"error","error":{"type":"invalid_request_error","code":"response_not_active"}}`, textA, doneA}, 20, 10, 160, 1, 0, 1},
		{"rt_refusal", []string{rtCreate, startA, `{"type":"response.refusal.delta","response_id":"A","delta":"declined"}`, doneA}, 20, 10, 160, 0, 0, 0},
		{"rt_terminal_refusal", []string{rtCreate, startA, textA, `{"type":"response.done","response":{"id":"A","status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"declined"}]}],"usage":{"input_tokens":20,"output_tokens":10}}}`}, 20, 10, 160, 0, 0, 0},
		{"ws_stale_item", []string{wsCreate, startA, deltaA, measuredA, wsCreate, startB, "-" + deltaA, outputB}, 21, 11, 81, 2, 0, 2},
		{"ws_late_rejection", []string{wsCreate, startA, cancelA, rejectA, measuredA, wsCreate, startB, rejectA, measuredB}, 40, 20, 150, 2, 0, 0},
		{"ws_parallel_cancel", []string{wsCreate, startA, measuredA, wsCreate, startB, cancelA, cancelB, rejectA, cancelledB}, 25, 11, 86, 1, 0, 0},
		{"ws_warmup", []string{`>{"type":"response.create","model":"gpt-4o","input":"hello","generate":false}`, startA, `{"type":"response.completed","response":{"id":"A","status":"completed","output":[],"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`}, 0, 0, 0, 0, 0, 0},
		{"ws_failed_first", []string{wsCreate, failedA}, 20, 10, 75, 0, 1, 0},
		{"ws_failed_after_create", []string{wsCreate, startA, failedA}, 20, 10, 75, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldCount, oldTraffic := constant.CountToken, cfg.TrafficEnabled
			constant.CountToken = true
			cfg.TrafficEnabled = !strings.HasSuffix(tc.name, "_off")
			t.Cleanup(func() { constant.CountToken, cfg.TrafficEnabled = oldCount, oldTraffic })
			realtime := strings.HasPrefix(tc.name, "rt_")
			name, path := "gpt-4o", "/v1/responses"
			if realtime {
				name = "gpt-realtime-2.1"
				if tc.name == "rt_supplement_tiers" {
					name = "gpt-6.1-sol"
				}
				path = "/v1/realtime?model=" + name
			}
			before, group := wsTrafficTotals(t, name), wsTrafficTotals(t, "")
			var account model.User
			require.NoError(t, db.First(&account, user.Id).Error)
			balance := account.Quota
			var lastID int
			require.NoError(t, db.Model(&model.Log{}).Select("COALESCE(MAX(id),0)").Scan(&lastID).Error)
			client := dial(t, path)
			var target *websocket.Conn
			for _, frame := range tc.frames {
				body, fromClient := strings.CutPrefix(frame, ">")
				body, stale := strings.CutPrefix(body, "-")
				from, to := target, client
				if fromClient {
					from, to = client, target
				}
				require.NoError(t, from.WriteMessage(websocket.TextMessage, []byte(body)))
				if stale {
					continue
				}
				if target == nil {
					target = getTarget(t, client)
					to = target
				}
				_, msg, err := to.ReadMessage()
				require.NoError(t, err)
				if tc.name == "ws_failed_first" && body == failedA {
					require.Equal(t, "error", gjson.GetBytes(msg, "type").String())
					require.Equal(t, int64(502), gjson.GetBytes(msg, "status").Int())
				} else if fromClient && !realtime && gjson.Get(body, "type").String() == "response.create" {
					require.Equal(t, "response.create", gjson.GetBytes(msg, "type").String())
					if gjson.Get(body, "generate").Exists() {
						require.Equal(t, "false", gjson.GetBytes(msg, "generate").Raw)
					}
				} else {
					require.JSONEq(t, body, string(msg))
				}
			}
			require.NoError(t, client.Close())
			_, _, err := target.ReadMessage()
			require.Error(t, err)
			waitEnd(t, realtime)
			require.NoError(t, db.First(&account, user.Id).Error)
			assert.Equal(t, tc.quota, balance-account.Quota)
			var logs []model.Log
			require.NoError(t, db.Where("user_id = ? AND type = ? AND id > ?", user.Id, model.LogTypeConsume, lastID).Find(&logs).Error)
			var totals model.Log
			for _, entry := range logs {
				totals.PromptTokens += entry.PromptTokens
				totals.CompletionTokens += entry.CompletionTokens
				totals.Quota += entry.Quota
			}
			assert.Equal(t, tc.input, totals.PromptTokens)
			assert.Equal(t, tc.output, totals.CompletionTokens)
			assert.Equal(t, tc.quota, totals.Quota)
			for modelName, prev := range map[string]service.TrafficMinute{name: before, "": group} {
				after := wsTrafficTotals(t, modelName)
				assert.Equal(t, tc.successes, after.Success-prev.Success, modelName)
				assert.Equal(t, tc.failures, after.Failure-prev.Failure, modelName)
				assert.Equal(t, tc.firsts, after.LatencyCount-prev.LatencyCount, modelName)
			}
		})
	}
	t.Run("responses_rejections", func(t *testing.T) {
		client := dial(t, "/v1/responses")
		var target *websocket.Conn
		for _, tc := range []struct {
			frame            string
			status, failures int64
		}{
			{`{"type":"error","status_code":503,"message":"busy"}`, 503, 1},
			{`{"type":"response.failed","status_code":503,"error":{"type":"server_error"}}`, 503, 1},
			{`{"type":"response.failed","response":{"status":"failed","status_details":{"error":{"type":"invalid_request_error","code":"context_length_exceeded"}}}}`, 400, 0},
		} {
			before := wsTrafficTotals(t, "gpt-4o")
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(responseCreate)))
			if target == nil {
				target = getTarget(t, client)
			}
			_, _, err := target.ReadMessage()
			require.NoError(t, err)
			require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(tc.frame)))
			_, msg, err := client.ReadMessage()
			require.NoError(t, err)
			assert.Equal(t, tc.status, gjson.GetBytes(msg, "status").Int(), string(msg))
			after := wsTrafficTotals(t, "gpt-4o")
			assert.Equal(t, tc.failures, after.Failure-before.Failure, tc.frame)
			assert.Equal(t, before.Success, after.Success)
		}
		require.NoError(t, client.Close())
		waitEnd(t, false)
	})
	for _, path := range []string{"/v1/responses", "/v1/realtime?model=gpt-4o"} {
		realtime := strings.HasPrefix(path, "/v1/realtime")
		create := responseCreate
		if realtime {
			create = `{"type":"response.create"}`
		}
		for _, tc := range []struct {
			name, body string
			status     int
			attempts   int32
			failures   int64
		}{
			{"quota", `{"error":{"code":"insufficient_balance","type":"invalid_request_error","message":"private upstream detail"}}`, 400, 1, 1},
			{"quota_message", `{"error":{"message":"insufficient balance"}}`, 400, 1, 1},
			{"rate_limit", `{"error":{"code":"insufficient_quota"}}`, 429, 3, 1},
			{"cancel_during_upgrade", "", 0, 1, 0},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				var attempts atomic.Int32
				started, release := make(chan struct{}), make(chan struct{})
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if attempts.Add(1) == 1 {
						close(started)
					}
					if tc.status == 0 {
						select {
						case <-r.Context().Done():
						case <-release:
						}
						return
					}
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				})
				reject.Store(&handler)
				t.Cleanup(func() { reject.Store(nil); close(release); service.ClearChannelCooldown(ch.Id) })
				before := wsTrafficTotals(t, "gpt-4o")
				group := wsTrafficTotals(t, "")
				client := dial(t, path)
				if !realtime {
					require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
				}
				if tc.status == 0 {
					select {
					case <-started:
					case <-time.After(5 * time.Second):
						t.Fatal("missing upstream handshake")
					}
					if realtime {
						require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{}}`)))
						require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
						require.NoError(t, client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second)))
					} else {
						require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel"}`)))
					}
				}
				_, msg, err := client.ReadMessage()
				if tc.status == 0 && realtime {
					require.True(t, websocket.IsCloseError(err, websocket.CloseNormalClosure))
				} else {
					require.NoError(t, err)
					require.Equal(t, "error", gjson.GetBytes(msg, "type").String())
					assert.NotContains(t, string(msg), "private upstream detail")
					if tc.status == 0 {
						assert.Equal(t, int64(499), gjson.GetBytes(msg, "status").Int())
					} else {
						assert.Equal(t, "do_request_failed", gjson.GetBytes(msg, "error.code").String())
					}
				}
				_ = client.Close()
				waitEnd(t, false)
				assert.Equal(t, tc.attempts, attempts.Load())
				assert.Equal(t, tc.failures, wsTrafficTotals(t, "gpt-4o").Failure-before.Failure)
				assert.Equal(t, tc.failures, wsTrafficTotals(t, "").Failure-group.Failure)
			})
		}
		t.Run(path+"/failover", func(t *testing.T) {
			var attempts atomic.Int32
			first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(first.Close)
			cost := 0.5
			cheap := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "first-ws", Key: "synthetic", BaseURL: &first.URL, Setting: &setting, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
			require.NoError(t, db.Create(&cheap).Error)
			require.NoError(t, cheap.AddAbilities(db))
			t.Cleanup(func() {
				service.ClearChannelCooldown(cheap.Id)
				require.NoError(t, db.Where("channel_id = ?", cheap.Id).Delete(&model.Ability{}).Error)
				require.NoError(t, db.Delete(&cheap).Error)
			})
			before := wsTrafficTotals(t, "gpt-4o")
			client := dial(t, path)
			if realtime {
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{}}`)))
			}
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
			target := getTarget(t, client)
			if realtime {
				_, msg, err := target.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "session.update", gjson.GetBytes(msg, "type").String())
			}
			_, msg, err := target.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "response.create", gjson.GetBytes(msg, "type").String())
			require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"retry","status":"completed"}}`)))
			_, msg, err = client.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "response.done", gjson.GetBytes(msg, "type").String())
			_ = client.Close()
			_, _, err = target.ReadMessage()
			require.Error(t, err)
			waitEnd(t, realtime)
			assert.Equal(t, int32(1), attempts.Load())
			after := wsTrafficTotals(t, "gpt-4o")
			assert.Equal(t, before.Success+1, after.Success)
			assert.Equal(t, before.Failure, after.Failure)
		})
		t.Run(path, func(t *testing.T) {
			if !realtime {
				old := constant.StreamingTimeout
				constant.StreamingTimeout = 1
				t.Cleanup(func() { constant.StreamingTimeout = old })
			}
			before := wsTrafficTotals(t, "gpt-4o")
			client := dial(t, path)
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
			target := getTarget(t, client)
			readCreate := func() {
				t.Helper()
				_, data, err := target.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "response.create", gjson.GetBytes(data, "type").String())
			}
			send := func(frame string) {
				t.Helper()
				require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(frame)))
				_, data, err := client.ReadMessage()
				require.NoError(t, err)
				require.JSONEq(t, frame, string(data))
			}
			begin := func(id string) {
				t.Helper()
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
				readCreate()
				send(`{"type":"response.created","response":{"id":"` + id + `"}}`)
			}
			forward := func(frame string) {
				t.Helper()
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(frame)))
				_, data, err := target.ReadMessage()
				require.NoError(t, err)
				require.JSONEq(t, frame, string(data))
			}
			readCreate()
			if realtime {
				send(`{"type":"session.created","session":{}}`)
			}
			send(`{"type":"response.created","response":{"id":"r1"}}`)
			send(`{"type":"response.output_text.delta","response_id":"r1","delta":"ok"}`)
			send(`{"type":"response.done","response":{"id":"r1","status":"completed","usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`)
			if realtime {
				// Voice activity detection can create a turn while another
				// response is outstanding. The two finish in reverse order.
				send(`{"type":"response.created","response":{"id":"vad"}}`)
				require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
				readCreate()
				send(`{"type":"response.created","response":{"id":"manual"}}`)
				send(`{"type":"response.output_audio.delta","response_id":"vad","delta":"AA=="}`)
				send(`{"type":"error","error":{"type":"invalid_request_error","event_id":"other-event"}}`)
				send(`{"type":"response.done","response":{"id":"manual","status":"failed","status_details":{"error":{"type":"invalid_request_error"}}}}`)
				send(`{"type":"response.done","response":{"id":"vad","status":"completed"}}`)

				begin("update")
				forward(`{"type":"session.update","session":{"unknown_param":1}}`)
				send(`{"type":"error","error":{"type":"invalid_request_error","param":"session.unknown_param"}}`)
				send(`{"type":"response.output_text.done","response_id":"update","text":"hello"}`)
				send(`{"type":"response.done","response":{"id":"update","status":"completed"}}`)
				begin("unrelated")
				forward(`{"type":"session.update","session":{"instructions":"ok"}}`)
				send(`{"type":"error","error":{"type":"server_error","param":"session.instructions"}}`)
				send(`{"type":"response.done","response":{"id":"unrelated","status":"completed"}}`)
				begin("quota_error")
				send(`{"type":"error","error":{"type":"invalid_request_error","message":"insufficient balance"}}`)
				begin("final_text")
				send(`{"type":"response.done","response":{"id":"final_text","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}]}}`)
				begin("quota")
				send(`{"type":"response.done","response":{"id":"quota","status":"failed","status_details":{"error":{"type":"invalid_request_error","message":"insufficient balance"}}}}`)
			} else {
				begin("second")
				forward(`{"type":"response.cancel","event_id":"late","response_id":"r1"}`)
				send(`{"type":"error","event_id":"late","response_id":"r1","error":{"type":"invalid_request_error","code":"response_already_completed"}}`)
				require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","response_id":"r1","delta":"stale"}`)))
				send(`{"type":"response.completed","response":{"id":"second","status":"completed"}}`)
				begin("new")
				forward(`{"type":"response.cancel","event_id":"old-cancel","response_id":"second"}`)
				snapshot := wsTrafficTotals(t, "gpt-4o")
				send(`{"type":"error","error":{"type":"server_error"}}`)
				assert.Equal(t, snapshot.Failure+1, wsTrafficTotals(t, "gpt-4o").Failure)
				begin("nested")
				// The cancel rejection arrives during a third turn, with only
				// the original control event ID for correlation.
				send(`{"type":"error","error":{"event_id":"old-cancel","type":"invalid_request_error","code":"response_already_completed"}}`)
				snapshot = wsTrafficTotals(t, "gpt-4o")
				send(`{"type":"response.done","response":{"id":"nested","status":"failed","status_details":{"error":{"type":"server_error"}}}}`)
				assert.Equal(t, snapshot.Failure+1, wsTrafficTotals(t, "gpt-4o").Failure)
				begin("nested-client")
				snapshot = wsTrafficTotals(t, "gpt-4o")
				send(`{"type":"response.done","response":{"id":"nested-client","status":"failed","status_details":{"error":{"type":"invalid_request_error","code":"context_length_exceeded"}}}}`)
				assert.Equal(t, snapshot.Failure, wsTrafficTotals(t, "gpt-4o").Failure)
				begin("quota")
				require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"id":"r1","status":"completed"}}`)))
				send(`{"type":"response.failed","response":{"id":"quota","status":"failed","error":{"type":"invalid_request_error","message":"insufficient balance"}}}`)
				begin("rejected")
				send(`{"type":"response.error","status":400,"error":{"type":"invalid_request_error","code":"context_length_exceeded"}}`)
			}
			for _, terminal := range []string{
				`{"type":"response.done","response":{"id":"r2","status":"failed","status_details":{"error":{"type":"server_error"}}}}`,
				`{"type":"response.cancelled","response":{"id":"r3"}}`,
				`{"type":"response.done","response":{"id":"aborted","status":"canceled"}}`,
				`{"type":"response.done","response":{"id":"r4","status":"completed"}}`,
				`{"type":"response.incomplete","response":{"id":"r5","incomplete_details":{"reason":"max_output_tokens"}}}`,
			} {
				begin(gjson.Get(terminal, "response.id").String())
				send(terminal)
			}
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
			readCreate()
			send(`{"type":"response.created","response":{"id":"r6"}}`)
			if realtime {
				require.NoError(t, target.Close())
			}
			_, _, err := client.ReadMessage()
			if realtime {
				require.Error(t, err)
			} else {
				require.ErrorContains(t, err, "upstream response timed out")
			}
			waitEnd(t, realtime)
			after := wsTrafficTotals(t, "gpt-4o")
			successes, failures, withOutput := int64(3), int64(5), int64(1)
			if realtime {
				successes, failures, withOutput = 6, 4, 4
			}
			assert.Equal(t, successes, after.Success-before.Success)
			assert.Equal(t, failures, after.Failure-before.Failure)
			assert.Equal(t, withOutput, after.LatencyCount-before.LatencyCount)
			assert.Greater(t, after.LatencySumMs, before.LatencySumMs)
			assert.Equal(t, "ttft", after.LatencyKind)
		})
	}
	for _, tc := range []struct {
		name                   string
		success, failure, ttft int64
	}{
		{"broken_audio", 0, 1, 0},
		{"cancel_before_created", 0, 0, 0},
		{"completed_settlement_error", 1, 0, 1},
		{"disconnect_settlement_error", 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := wsTrafficTotals(t, "gpt-4o")
			path, create := "/v1/responses", responseCreate
			realtime := tc.name == "broken_audio"
			if realtime {
				path, create = "/v1/realtime?model=gpt-4o", `{"type":"response.create"}`
			}
			client := dial(t, path)
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(create)))
			target := getTarget(t, client)
			_, msg, err := target.ReadMessage()
			require.NoError(t, err)
			require.Equal(t, "response.create", gjson.GetBytes(msg, "type").String())
			switch tc.name {
			case "broken_audio":
				require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.audio.delta","response_id":"audio","delta":"****"}`)))
				_, _, err = client.ReadMessage()
				require.Error(t, err)
			case "cancel_before_created":
				// The second rejection proves the first control arrived before EOF.
				for range 2 {
					require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.cancel"}`)))
				}
				_, msg, err = client.ReadMessage()
				require.NoError(t, err)
				require.Contains(t, string(msg), "already pending")
				require.NoError(t, target.Close())
				_, msg, err = client.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "error", gjson.GetBytes(msg, "type").String())
			default:
				require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","response_id":"settle","delta":"hello"}`)))
				_, msg, err = client.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "hello", gjson.GetBytes(msg, "delta").String())
				if db.Dialector.Name() == "postgres" {
					require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION fail_ws_wallet() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'offline wallet write error'; END; $$`).Error)
					require.NoError(t, db.Exec(`CREATE TRIGGER reject_ws_settlement BEFORE UPDATE OF quota ON users FOR EACH ROW EXECUTE FUNCTION fail_ws_wallet()`).Error)
					t.Cleanup(func() { require.NoError(t, db.Exec(`DROP TRIGGER reject_ws_settlement ON users`).Error) })
				} else {
					require.NoError(t, db.Exec(`CREATE TRIGGER reject_ws_settlement BEFORE UPDATE OF quota ON users BEGIN SELECT RAISE(ABORT,'offline wallet write error'); END;`).Error)
					t.Cleanup(func() { require.NoError(t, db.Exec(`DROP TRIGGER reject_ws_settlement`).Error) })
				}
				if tc.name == "completed_settlement_error" {
					require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"settle","status":"completed","usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`)))
				} else {
					require.NoError(t, target.Close())
				}
				_, msg, err = client.ReadMessage()
				require.NoError(t, err)
				require.Equal(t, "update_data_error", gjson.GetBytes(msg, "error.code").String())
			}
			_ = client.Close()
			waitEnd(t, realtime)
			after := wsTrafficTotals(t, "gpt-4o")
			assert.Equal(t, tc.success, after.Success-before.Success)
			assert.Equal(t, tc.failure, after.Failure-before.Failure)
			assert.Equal(t, tc.ttft, after.LatencyCount-before.LatencyCount)
		})
	}
	t.Run("unassigned model", func(t *testing.T) {
		before := wsTrafficTotals(t, "")
		client := dial(t, "/v1/responses")
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"not-assigned","input":"hello"}`)))
		_, data, err := client.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, int64(503), gjson.GetBytes(data, "status").Int(), string(data))
		_ = client.Close()
		waitEnd(t, false)
		assert.Equal(t, before.Failure, wsTrafficTotals(t, "").Failure)
	})
	t.Run("strict binding unavailable", func(t *testing.T) {
		settings := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
		previous := *settings
		t.Cleanup(func() { *settings = previous })
		*settings = operation_setting.ChannelAffinitySetting{
			Enabled: true, SessionMode: "strict", MaxEntries: 100, DefaultTTLSeconds: 60,
			Rules: []operation_setting.ChannelAffinityRule{{
				Name: "strict-ws", ModelRegex: []string{"^gpt-4o$"}, SessionMode: "strict",
				KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session"}},
			}},
		}
		seed, _ := gin.CreateTestContext(httptest.NewRecorder())
		seed.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
		seed.Request.Header.Set("X-Session", "ws-binding")
		_, _ = service.GetPreferredChannelByAffinity(seed, "gpt-4o", "default")
		service.RecordChannelAffinity(seed, 999)
		before := wsTrafficTotals(t, "gpt-4o")
		req := httptest.NewRequest(http.MethodGet, "/v1/realtime?model=gpt-4o", nil)
		req.Host = "api.ws.test"
		req.Header = headers.Clone()
		req.Header.Set("X-Session", "ws-binding")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "strict_session_binding_unavailable")
		assert.False(t, <-ended)
		assert.Equal(t, before.Failure+1, wsTrafficTotals(t, "gpt-4o").Failure)

		service.RecordChannelAffinity(seed, 999)
		client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", req.Header)
		require.NoError(t, err)
		defer client.Close()
		require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"gpt-4o","input":"hello"}`)))
		_, data, err := client.ReadMessage()
		require.NoError(t, err)
		require.Equal(t, int64(http.StatusServiceUnavailable), gjson.GetBytes(data, "status").Int(), string(data))
		assert.Equal(t, before.Failure+2, wsTrafficTotals(t, "gpt-4o").Failure)
		require.NoError(t, client.Close())
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("responses session did not close")
		}
	})
}
