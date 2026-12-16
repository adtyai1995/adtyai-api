package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTraffic(t *testing.T) *console_setting.ConsoleSetting {
	t.Helper()
	cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	orig := *cfg
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	localTraffic = localTrafficStore{}
	t.Cleanup(func() {
		*cfg = orig
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		localTraffic = localTrafficStore{}
	})
	cfg.UptimeKumaEnabled, cfg.TrafficEnabled = true, true
	cfg.UptimeKumaGroups = `[{"groupId":"all","trafficScope":"group","monitorMode":"traffic"},{"groupId":"one","monitorMode":"hybrid","probeModel":"m"},{"groupId":"active","monitorMode":"active","trafficScope":"group"},{"groupId":"off","enabled":false,"monitorMode":"traffic","trafficScope":"group"}]`
	return cfg
}

func TestMonitorTrafficStorage(t *testing.T) {
	for _, backend := range []string{"local", "redis"} {
		t.Run(backend, func(t *testing.T) {
			setupTraffic(t)
			ctx := t.Context()
			var server *miniredis.Miniredis
			if backend == "redis" {
				server = miniredis.RunT(t)
				client := redis.NewClient(&redis.Options{Addr: server.Addr()})
				t.Cleanup(func() { _ = client.Close() })
				common.RedisEnabled, common.RDB = true, client
			}
			now := time.Unix(1800000000, 0)
			write := func(site int, group, name string, when time.Time, success bool, kind string, ms float64) {
				sample := trafficSample{trafficSeries{site, group, name}, when, success, kind, ms}
				if server != nil {
					require.NoError(t, sample.writeRedis(ctx, common.RDB, common.GetUUID()))
					return
				}
				sample.record()
			}
			write(3, "g", "m", now.Add(-48*time.Hour), true, "response", 3)
			write(3, "g", "m", now.Add(-48*time.Hour+time.Minute), false, "", 0)
			write(4, "g", "m", now, true, "response", 123)
			write(3, "g:m", "x", now, true, "response", 123)
			// Deliberately out of completion order, with sub-millisecond separation.
			write(3, "g", "other", now.Add(59*time.Second), true, "image", 1200)
			for i := 20; i >= 0; i-- {
				write(3, "g", "m", now.Add(time.Duration(i)*time.Microsecond), i%2 == 0, "ttft", 12.5)
			}
			byModel, err := ReadMonitorTraffic(ctx, 3, "g", "m", now.Unix())
			require.NoError(t, err)
			require.Len(t, byModel, 2)
			assert.Equal(t, TrafficMinute{Time: now.Unix() - trafficWindowSeconds + 60, FirstAt: now.Unix() - trafficWindowSeconds + 60, Failure: 1}, byModel[0])
			tail := make([]bool, 21)
			for i := range tail {
				tail[i] = i%2 == 0
			}
			assert.Equal(t, TrafficMinute{Time: now.Unix(), FirstAt: now.Unix(), LastAt: now.Unix(), Success: 11, Failure: 10, LatencyKind: "ttft", LatencyCount: 11, LatencySumMs: 137.5, Streak: tail}, byModel[1])
			group, err := ReadMonitorTraffic(ctx, 3, "g", "", now.Unix()+59)
			require.NoError(t, err)
			require.Len(t, group, 2)
			assert.Equal(t, TrafficMinute{Time: now.Unix(), FirstAt: now.Unix(), LastAt: now.Unix() + 59, Success: 12, Failure: 10, LatencyKind: "mixed", LatencyCount: 12, LatencySumMs: 1337.5, Streak: append(tail, true), seconds: append(make([]uint8, 21), 59)}, group[1])
			write(3, "g", "m:x", now.Add(time.Minute), true, "response", 123)
			earlier, err := ReadMonitorTraffic(ctx, 3, "g", "m:x", now.Unix())
			require.NoError(t, err)
			assert.Empty(t, earlier, "exclude future and similarly named series")
			if server != nil {
				// Exercise the actual nonblocking producer in addition to the
				// deterministic Redis aggregation cases above.
				for range 8 {
					RecordUnavailableTraffic(&gin.Context{}, "all", "burst")
				}
				require.EventuallyWithT(t, func(check *assert.CollectT) {
					rows, err := ReadMonitorTraffic(ctx, 0, "all", "burst", time.Now().Unix())
					require.NoError(check, err)
					var total int64
					for _, row := range rows {
						total += row.Failure
					}
					assert.Equal(check, int64(8), total)
				}, 3*time.Second, 10*time.Millisecond)
				server.FastForward(48 * time.Hour)
				assert.Empty(t, server.Keys())
				require.NoError(t, common.RDB.Close())
				_, err = ReadMonitorTraffic(ctx, 3, "g", "m", now.Unix())
				require.Error(t, err)
			}
		})
	}
}

func TestMonitorTrafficFinalOutcomes(t *testing.T) {
	cfg := setupTraffic(t)
	request := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		c.Set(AdtySiteContextKey, &model.AdtySite{Id: 9})
		return c
	}
	start := time.Now().Add(-time.Second)
	info := &relaycommon.RelayInfo{OriginModelName: "m", UsingGroup: "one", StartTime: start, FirstResponseTime: start.Add(time.Millisecond), TrafficFirstOutputTime: start.Add(25 * time.Millisecond), IsStream: true}
	upstream := types.NewErrorWithStatusCode(errors.New("failed"), types.ErrorCodeBadResponseStatusCode, 503)
	c := request()
	policy := RequestPolicy(c)
	policy.BeginAttempt(&model.Channel{Id: 1}, "one")
	RecordPolicyFailure(c, 1, upstream, PolicyDecision{Action: "retry"})
	policy.BeginAttempt(&model.Channel{Id: 2}, "one")
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	info.StreamStatus.MarkCompleted()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	MarkRequestPolicySuccess(c, info.StreamStatus)
	RecordRelayTraffic(c, info, nil)
	RecordUnavailableTraffic(c, "one", "m")
	rows, err := ReadMonitorTraffic(t.Context(), 9, "one", "m", time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, TrafficMinute{Time: rows[0].Time, FirstAt: rows[0].LastAt, LastAt: rows[0].LastAt, Success: 1, LatencySumMs: 25, LatencyCount: 1, LatencyKind: "ttft", Streak: []bool{true}}, rows[0])
	for _, test := range []struct{ group, name string }{{"off", "m"}, {"active", "m"}, {"unknown", "m"}} {
		RecordUnavailableTraffic(request(), test.group, test.name)
		got, err := ReadMonitorTraffic(t.Context(), 9, test.group, test.name, time.Now().Unix())
		require.NoError(t, err)
		assert.Empty(t, got)
	}
	cfg.TrafficEnabled = false
	RecordUnavailableTraffic(request(), "all", "m")
	cfg.TrafficEnabled, cfg.UptimeKumaEnabled = true, false
	RecordUnavailableTraffic(request(), "all", "m")
	cfg.UptimeKumaEnabled = true
	info.UsingGroup = "all"
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	c = request()
	c.Request = c.Request.WithContext(canceled)
	RecordRelayTraffic(c, info, upstream)
	RecordRelayTraffic(request(), info, types.NewError(errors.New("quota"), types.ErrorCodeInsufficientUserQuota))
	RecordRelayTraffic(request(), info, types.WithOpenAIError(types.OpenAIError{Type: "invalid_request_error"}, 400))
	info.PerformanceBusinessRejection = true
	RecordRelayTraffic(request(), info, nil)
	info.PerformanceBusinessRejection = false
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkCancelled()
	RecordRelayTraffic(request(), info, nil)
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkFailed("content_filter", "", 400)
	RecordRelayTraffic(request(), info, nil)
	RecordTaskSubmitFailure(request(), info, &dto.TaskError{LocalError: true, Code: "invalid_request", StatusCode: 400})
	mj := request()
	common.SetContextKey(mj, constant.ContextKeyUsingGroup, "all")
	common.SetContextKey(mj, constant.ContextKeyOriginalModel, "mj_imagine")
	RecordMidjourneyPolicyResponse(mj, &dto.MidjourneyResponseWithStatusCode{StatusCode: 200, Response: dto.MidjourneyResponse{Code: 24}}, nil)
	rows, err = ReadMonitorTraffic(t.Context(), 9, "all", "", time.Now().Unix())
	require.NoError(t, err)
	assert.Empty(t, rows)
	RecordMidjourneyPolicyResponse(mj, &dto.MidjourneyResponseWithStatusCode{StatusCode: 200, Response: dto.MidjourneyResponse{Code: 23}}, nil)
	rows, err = ReadMonitorTraffic(t.Context(), 9, "all", "mj_imagine", time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(1), rows[0].Failure)
	for _, tc := range []struct {
		name          string
		end           relaycommon.StreamEndReason
		protocolError bool
	}{
		{"missing_terminal", relaycommon.StreamEndReasonEOF, false},
		{"timeout", relaycommon.StreamEndReasonTimeout, false},
		{"sse_200_failed", relaycommon.StreamEndReasonDone, true},
	} {
		info.OriginModelName = tc.name
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.RequireTerminal()
		if tc.protocolError {
			info.StreamStatus.MarkFailed("overloaded_error", "", 429)
		}
		info.StreamStatus.SetEndReason(tc.end, nil)
		RecordRelayTraffic(request(), info, nil)
		rows, err = ReadMonitorTraffic(t.Context(), 9, "all", tc.name, time.Now().Unix())
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, TrafficMinute{Time: rows[0].Time, FirstAt: rows[0].LastAt, LastAt: rows[0].LastAt, Failure: 1, Streak: []bool{false}}, rows[0])
	}
	info.OriginModelName, info.RelayMode, info.StreamStatus = "picture", relayconstant.RelayModeImagesGenerations, nil
	info.TrafficResponseTime = start.Add(500 * time.Millisecond)
	RecordRelayTraffic(request(), info, nil)
	rows, err = ReadMonitorTraffic(t.Context(), 9, "all", "picture", time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "image", rows[0].LatencyKind)
	assert.Equal(t, 500.0, rows[0].LatencySumMs)
}

func TestMonitorTrafficTaskTerminalCAS(t *testing.T) {
	setupTraffic(t)
	db := setupB2ServiceTestDB(t, &model.Task{})
	task := model.Task{TaskID: "t", Status: model.TaskStatusQueued, Group: "all", Properties: model.Properties{OriginModelName: "video", UpstreamModelName: "mapped"}, PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{SiteId: 8}}}
	require.NoError(t, db.Create(&task).Error)
	stale := task
	RecordTerminalTaskTraffic(&task, time.Time{})
	FailTasksWithoutChannel(t.Context(), []*model.Task{&task, &stale}, "channel removed")
	rows, err := ReadMonitorTraffic(t.Context(), 8, "all", "video", time.Now().Unix())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, TrafficMinute{Time: rows[0].Time, FirstAt: rows[0].LastAt, LastAt: rows[0].LastAt, Failure: 1, Streak: []bool{false}}, rows[0])
	task.Status = model.TaskStatusSuccess
	task.Properties.OriginModelName = "generated"
	finish := time.Now().Add(-time.Minute).Unix()
	task.SubmitTime, task.FinishTime = finish-7, finish
	RecordTerminalTaskTraffic(&task, time.Time{})
	rows, err = ReadMonitorTraffic(t.Context(), 8, "all", "generated", finish)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, TrafficMinute{Time: finish - finish%60, FirstAt: finish, LastAt: finish, Success: 1, LatencyKind: "task", LatencySumMs: 7000, LatencyCount: 1, Streak: []bool{true}}, rows[0])
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{RequestPath: "/v1/images/generations"}
	task.Properties.OriginModelName = "photos"
	task.SubmitTime, task.FinishTime = finish*1000, finish*1000+450
	RecordTerminalTaskTraffic(&task, time.Time{})
	rows, err = ReadMonitorTraffic(t.Context(), 8, "all", "photos", finish)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "image", rows[0].LatencyKind)
	assert.Equal(t, 450.0, rows[0].LatencySumMs)
	RecordTerminalTaskTraffic(&model.Task{
		Group: "all", Properties: model.Properties{OriginModelName: "legacy-no-billing-context"},
		Status: model.TaskStatusSuccess,
	}, time.Time{})
	rows, err = ReadMonitorTraffic(t.Context(), 0, "all", "", time.Now().Unix())
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestMonitorTrafficPolledTaskWindows(t *testing.T) {
	setupTraffic(t)
	// Read as of :30, before the poll. Both boundaries split a minute.
	now := time.Now().Truncate(time.Minute).Add(-30 * time.Second)
	day := now.Add(-24 * time.Hour)
	health := now.Add(-TrafficHealthSeconds * time.Second)
	record := func(status model.TaskStatus, submit, finish int64) {
		RecordTerminalTaskTraffic(&model.Task{
			Group: "all", Properties: model.Properties{OriginModelName: "video"},
			PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{SiteId: 8}},
			Status:      status, SubmitTime: submit, FinishTime: finish,
		}, time.Time{})
	}
	// Poll order is reversed, including two completions in the same second.
	record(model.TaskStatusSuccess, health.Unix(), health.UnixMilli()+1750)
	record(model.TaskStatusFailure, health.UnixMilli(), health.UnixMilli()+1250)
	record(model.TaskStatusFailure, health.Unix()-1, health.Unix())
	record(model.TaskStatusSuccess, day.UnixMilli()+750, day.Unix()+1)
	record(model.TaskStatusFailure, day.Unix()-1, day.Unix())

	for _, name := range []string{"video", ""} {
		rows, err := ReadMonitorTraffic(t.Context(), 8, "all", name, now.Unix())
		require.NoError(t, err)
		require.Len(t, rows, 3)
		// Keep the two sides of the 24h cutoff distinct in the 48h history.
		assert.Equal(t, TrafficMinute{Time: day.Unix(), FirstAt: day.Unix(), Failure: 1}, rows[0])
		assert.Equal(t, TrafficMinute{Time: day.Unix() + 1, FirstAt: day.Unix() + 1, Success: 1, LatencyKind: "task", LatencyCount: 1, LatencySumMs: 250}, rows[1])
		assert.Equal(t, TrafficMinute{
			Time: health.Truncate(time.Minute).Unix(), FirstAt: health.Unix(), LastAt: health.Unix() + 1,
			Success: 1, Failure: 2, LatencyKind: "task", LatencyCount: 1, LatencySumMs: 1750,
			Streak: []bool{false, true},
		}, rows[2])
	}
}

func TestMonitorTrafficTaskTimeFallback(t *testing.T) {
	setupTraffic(t)
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		sec := now.Unix()
		for _, tc := range []struct {
			name           string
			submit, finish int64
			start          time.Time
			at             int64
			ms             float64
		}{
			{"missing submit", 0, sec - 30, time.Time{}, sec - 30, 0},
			{"equal times", sec - 5, sec - 5, time.Time{}, sec - 5, 0},
			{"missing finish", sec - 2, 0, time.Time{}, sec, 2000},
			{"negative finish", sec - 2, -1, time.Time{}, sec, 0},
			{"before submit", sec - 2, sec - 3, time.Time{}, sec, 0},
			{"future finish", sec - 2, sec + 1, time.Time{}, sec, 0},
			{"future submit", sec + 1, 0, time.Time{}, sec, 0},
			{"immediate", sec - 1, sec - 1, now.Add(-1250 * time.Microsecond), sec, 1.25},
		} {
			RecordTerminalTaskTraffic(&model.Task{
				Group: "all", Properties: model.Properties{OriginModelName: tc.name},
				PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{}},
				Status:      model.TaskStatusSuccess, SubmitTime: tc.submit, FinishTime: tc.finish,
			}, tc.start)
			rows, err := ReadMonitorTraffic(t.Context(), 0, "all", tc.name, sec)
			require.NoError(t, err, tc.name)
			require.Len(t, rows, 1, tc.name)
			want := TrafficMinute{Time: tc.at - tc.at%60, FirstAt: tc.at, LastAt: tc.at, Success: 1, Streak: []bool{true}}
			if tc.ms > 0 {
				want.LatencyKind, want.LatencyCount, want.LatencySumMs = "task", 1, tc.ms
			}
			assert.Equal(t, want, rows[0], tc.name)
		}
	})
}

func TestMonitorTrafficMidjourneyFinishTime(t *testing.T) {
	setupTraffic(t)
	now := time.Now().Truncate(time.Minute).Add(-time.Minute)
	finish := now.Add(-11*time.Minute + 15*time.Second)
	price, err := model.EncodeRequestPriceSnapshot(&model.RequestPriceSnapshot{
		ModelName: "mj_imagine", BillingGroup: "all", SiteId: 8, AcceptedAt: finish.Unix() - 1,
		ModelBasePrice: "1", FinalPrice: "1", GroupRatio: "1", SiteCostFactor: "1", SiteMarkupRatio: "1",
		Currency: model.RequestPriceCurrencyUSD, BillingUnit: model.BillingUnitPerCall, RuleVersion: model.RequestPriceSnapshotVersion,
	})
	require.NoError(t, err)
	RecordMidjourneyTraffic(&model.Midjourney{
		Code: 1, Action: constant.MjActionImagine, Status: model.TaskStatusSuccess, BillingPriceSnapshot: price,
		SubmitTime: finish.UnixMilli() - 125, FinishTime: finish.UnixMilli(),
	})
	RecordTerminalTaskTraffic(&model.Task{
		Platform: constant.TaskPlatformMidjourney, Action: constant.MjActionImagine, Status: model.TaskStatusFailure,
		PrivateData: model.TaskPrivateData{MidjourneyBilling: &model.MidjourneyBillingPrivateData{BillingPriceSnapshot: price}},
		SubmitTime:  finish.UnixMilli(), FinishTime: now.Unix() - 5,
	}, time.Time{})
	rows, err := ReadMonitorTraffic(t.Context(), 8, "all", "mj_imagine", now.Unix())
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, TrafficMinute{Time: finish.Truncate(time.Minute).Unix(), FirstAt: finish.Unix(), Success: 1, LatencyKind: "image", LatencyCount: 1, LatencySumMs: 125}, rows[0])
	assert.Equal(t, TrafficMinute{Time: now.Unix() - 60, FirstAt: now.Unix() - 5, LastAt: now.Unix() - 5, Failure: 1, Streak: []bool{false}}, rows[1])
}

func TestMonitorTrafficCompletionAndSettlement(t *testing.T) {
	setupTraffic(t)
	// Three successful responses finish first but settle after three failures.
	// Preserve completion order both within the minute and across minutes.
	start := time.Now().Truncate(time.Minute).Add(-2 * time.Minute)
	settleErr := types.NewError(errors.New("settlement failed"), types.ErrorCodeUpdateDataError)
	upstream := types.WithOpenAIError(types.OpenAIError{Type: "server_error"}, 503)
	for _, n := range []int{4, 5, 6, 1, 2, 3} {
		info := &relaycommon.RelayInfo{UsingGroup: "one", OriginModelName: "m", StartTime: start, TrafficResponseTime: start.Add(time.Duration(n) * time.Second)}
		err := upstream
		if n <= 3 {
			err = settleErr
		}
		RecordRelayTraffic(&gin.Context{}, info, err)
	}
	for _, model := range []string{"m", ""} {
		rows, err := ReadMonitorTraffic(t.Context(), 0, "one", model, time.Now().Unix())
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, start.Unix(), rows[0].Time)
		assert.Equal(t, []bool{true, true, true, false, false, false}, rows[0].Streak)
		assert.Equal(t, int64(3), rows[0].LatencyCount)
		assert.Equal(t, 6000.0, rows[0].LatencySumMs)
	}
	for _, tc := range []struct {
		end            relaycommon.StreamEndReason
		success, count bool
	}{
		{relaycommon.StreamEndReasonDone, true, true},
		{relaycommon.StreamEndReasonScannerErr, false, true},
		{relaycommon.StreamEndReasonTimeout, false, true},
		{relaycommon.StreamEndReasonClientGone, false, false},
	} {
		stream := relaycommon.NewStreamStatus()
		stream.RequireTerminal()
		if tc.success {
			stream.MarkCompleted()
		}
		stream.SetEndReason(tc.end, nil)
		success, count := relayTrafficOutcome(&relaycommon.RelayInfo{IsStream: true, StreamStatus: stream}, settleErr)
		assert.Equal(t, tc.success, success, tc.end)
		assert.Equal(t, tc.count, count, tc.end)
	}
	_, count := relayTrafficOutcome(&relaycommon.RelayInfo{}, settleErr)
	assert.False(t, count, "pre-delivery local errors do not create a successful sample")
}

func TestMonitorTrafficResponsesErrors(t *testing.T) {
	for _, tc := range []struct {
		body  string
		count bool
	}{
		{`{"type":"response.failed","error":{"type":"invalid_request_error","message":"bad input"}}`, false},
		{`{"type":"response.failed","error":{"type":"invalid_request_error","message":"insufficient balance"}}`, true},
		{`{"type":"response.failed","response":{"status":"failed","error":{"type":"invalid_request_error","message":"credit balance is too low"}}}`, true},
		{`{"type":"error","code":"invalid_request_error","message":"insufficient balance"}`, true},
		{`{"type":"response.error","status":400,"message":"bad input"}`, false},
		{`{"type":"response.done","response":{"status":"canceled"}}`, false},
		{`{"type":"response.done","response":{"status":"cancelled"}}`, false},
	} {
		info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
		info.StreamStatus.RequireTerminal()
		var event kitdto.ResponsesStreamResponse
		require.NoError(t, common.UnmarshalJsonStr(tc.body, &event))
		NewResponsesUsageAccumulator(info).Observe(&event, []byte(tc.body))
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		success, count := relayTrafficOutcome(info, nil)
		assert.False(t, success, tc.body)
		assert.Equal(t, tc.count, count, tc.body)
	}
}

func TestMonitorTrafficOriginalUpstreamFailure(t *testing.T) {
	for _, tc := range []struct {
		status             int
		code, typ, message string
		want               bool
	}{
		{503, "", "", "service unreachable", true},
		{400, "", "", "malformed request", false},
		{400, "insufficient_balance", "invalid_request_error", "", true},
		{400, "", "invalid_request_error", "insufficient balance", true},
		{400, "content_policy_violation", "invalid_request_error", "", false},
	} {
		err := types.WithOpenAIError(types.OpenAIError{Code: tc.code, Type: tc.typ, Message: tc.message}, tc.status)
		ResetStatusCode(err, `{"503":400,"400":503}`)
		require.NotEqual(t, tc.status, err.StatusCode)
		success, count := relayTrafficOutcome(&relaycommon.RelayInfo{}, err)
		require.False(t, success)
		require.Equal(t, tc.want, count, tc)
	}
}

func TestMonitorTrafficScopeSwitch(t *testing.T) {
	cfg := setupTraffic(t)
	info := &relaycommon.RelayInfo{OriginModelName: "m", UsingGroup: "one"}
	for range 100 {
		RecordRelayTraffic(&gin.Context{}, info, nil)
		RecordUnavailableTraffic(&gin.Context{}, "one", "different")
	}
	cfg.UptimeKumaGroups = `[{"groupId":"one","trafficScope":"group","monitorMode":"traffic"}]`
	RecordUnavailableTraffic(&gin.Context{}, "one", "different")
	for name, want := range map[string][2]int64{"m": {100, 0}, "different": {0, 101}, "": {100, 101}} {
		rows, err := ReadMonitorTraffic(t.Context(), 0, "one", name, time.Now().Unix())
		require.NoError(t, err)
		var counts [2]int64
		for _, m := range rows {
			counts[0] += m.Success
			counts[1] += m.Failure
		}
		require.Equal(t, want, counts, name)
	}
}

func TestMonitorTrafficRedisDrainAndReplay(t *testing.T) {
	setupTraffic(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	common.RedisEnabled, common.RDB = true, client
	now := time.Unix(1800000000, 0)
	group := common.GetUUID()
	s := trafficSample{trafficSeries: trafficSeries{3, group, "a"}, at: now, success: true}
	for range 2 {
		require.NoError(t, s.writeRedis(t.Context(), client, "same-write"))
	}
	q := new(trafficQueue)
	for i := range 124 {
		s.at = now.Add(time.Duration(i+1) * time.Microsecond)
		s.success = i < 99 || (i >= 104 && i%2 == 0)
		require.True(t, q.enqueue(trafficWrite{sample: s, client: client}))
	}
	require.NoError(t, q.drain(t.Context()))
	require.False(t, q.enqueue(trafficWrite{sample: s, client: client}))
	for _, name := range []string{"a", ""} {
		rows, err := ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix())
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, int64(110), rows[0].Success)
		require.Equal(t, int64(15), rows[0].Failure)
		require.Len(t, rows[0].Streak, 125)
		require.Equal(t, []bool{true, false, false, false, false, false, true, false}, rows[0].Streak[99:107])
		rows, err = ReadMonitorTraffic(t.Context(), 3, group, name, now.Unix()+600)
		require.NoError(t, err)
		require.Empty(t, rows[0].Streak)
	}
}
