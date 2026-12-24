package controller

import (
	"context"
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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroupHealthUsesLatestPrimaryProbe(t *testing.T) {
	groups := []console_setting.UptimeKumaGroup{
		{GroupID: "group", CategoryName: "Group", ProbeModel: "primary", Models: []string{"secondary"}},
	}
	targets := map[string][]string{"group": {"primary", "secondary"}}
	for _, tc := range []struct {
		name        string
		statuses    []int
		wantStatus  int
		wantLabel   string
		wantSamples int
	}{
		{"recovered", []int{0, 1, 2}, 1, "up", 2},
		{"failed", []int{1, 0}, 0, "down", 2},
		{"no valid primary result", []int{-1}, -1, "unknown", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probes []model.AdtyModelProbe
			for i, status := range tc.statuses {
				probes = append(probes, model.AdtyModelProbe{
					GroupId: "group", ProbeType: "text", ModelName: "primary", Status: status, CheckedAt: int64(i + 1),
				})
			}
			probes = append(probes, model.AdtyModelProbe{GroupId: "group", ProbeType: "text", ModelName: "secondary", Status: 1, CheckedAt: 4})
			probes = append(probes,
				model.AdtyModelProbe{GroupId: "group", ModelName: "primary", ProbeType: "image", Status: 1, CheckedAt: 5},
				model.AdtyModelProbe{GroupId: "group", ModelName: "primary", Status: 1, CheckedAt: 6},
			)
			results := buildBuiltInUptimeResults(groups, probes, targets)
			require.Len(t, results, 1)
			group := results[0]
			assert.Equal(t, tc.wantStatus, group.Status)
			assert.Equal(t, tc.wantLabel, group.StatusLabel)
			assert.Len(t, group.Heartbeats, tc.wantSamples)
			if tc.wantSamples == 0 {
				assert.Nil(t, group.Uptime)
				assert.Empty(t, group.LastCheckedAt)
			} else {
				require.NotNil(t, group.Uptime)
				assert.Equal(t, 0.5, *group.Uptime)
				assert.Equal(t, "1970-01-01T00:00:02Z", group.LastCheckedAt)
			}
		})
	}
}

func TestMonitorHybridPriorityAndThresholds(t *testing.T) {
	settings := console_setting.GetConsoleSetting()
	settings.StatusMinSamples, settings.StatusFailureThreshold, settings.StatusRecoveryThreshold = 100, 3, 3
	const now int64 = 120000
	src := console_setting.OfficialSource{Name: "Vendor", UptimePeriod: "90d"}
	ratio := 0.999
	for _, tc := range []struct {
		name, official, health, reason string
		count                          int64
		tail                           []bool
		exposed                        bool
	}{
		{"sparse", "operational", "operational", "official", 5, []bool{true}, false},
		{"failure below threshold", "operational", "degraded", "traffic", 0, []bool{false, false, false}, false},
		{"outage", "operational", "major_outage", "traffic", 0, []bool{false, false, false, false, false}, false},
		{"recovering", "operational", "degraded", "traffic", 100, []bool{false, false, false, true, true}, true},
		{"recovered", "major_outage", "operational", "traffic", 100, []bool{false, false, false, true, true, true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var item UptimeGroupResult
			var hours [24]monitorHour
			applyOfficial(&item, src, []service.OfficialSample{{Time: now - 60, Status: tc.official, Uptime: &ratio}}, "", now, 15, &hours)
			var failures int64
			for _, ok := range tc.tail {
				if !ok {
					failures++
				}
			}
			applyTraffic(&item, []service.TrafficMinute{{Time: now, Success: tc.count, Failure: failures, Streak: tc.tail, LatencyKind: "ttft", LatencyCount: tc.count, LatencySumMs: float64(tc.count) * 20}}, now, settings, &hours)
			assert.Equal(t, now+840, item.OfficialValidUntil)
			assert.Equal(t, time.Unix(now-60, 0).UTC().Format(time.RFC3339), item.OfficialCheckedAt)
			if tc.reason == "traffic" {
				assert.Equal(t, time.Unix(now, 0).UTC().Format(time.RFC3339), item.LastCheckedAt)
				assert.Equal(t, now+600, item.ValidUntil)
			} else {
				assert.Equal(t, item.OfficialCheckedAt, item.LastCheckedAt)
				assert.Equal(t, item.OfficialValidUntil, item.ValidUntil)
			}
			assert.Equal(t, tc.health, item.Health)
			assert.Equal(t, tc.reason, item.StatusReason)
			assert.Equal(t, tc.official, item.OfficialStatus)
			assert.Equal(t, &ratio, item.OfficialUptime)
			if tc.exposed {
				require.NotNil(t, item.Uptime)
				assert.InDelta(t, float64(tc.count)/float64(tc.count+failures), *item.Uptime, 0.00001)
				require.NotNil(t, item.AvgPingMs)
				assert.Equal(t, 20.0, *item.AvgPingMs)
			} else {
				assert.Nil(t, item.Uptime)
				assert.Nil(t, item.AvgPingMs)
				assert.Nil(t, hours[23].heartbeat(now, false).Ping)
			}
		})
	}
	var result UptimeGroupResult
	var hours [24]monitorHour
	applyOfficial(&result, src, []service.OfficialSample{{Time: now - 900, Status: "operational", Uptime: &ratio}}, "", now, 15, &hours)
	assert.Equal(t, "stale", result.Health)
	assert.Nil(t, result.OfficialUptime)
	assert.Equal(t, -1, hours[23].heartbeat(now, false).Status)
	assert.Equal(t, "unknown", officialHealth(service.OfficialSample{Time: now - 1, Status: "operational"}, now, 15, "timeout"))
}

func TestMonitorMigrationNoPaidFallback(t *testing.T) {
	groups := console_setting.ParseUptimeKumaGroups(`[ {"groupId":"g1","categoryName":"Codex-GPT-2","probeModel":"m"},{"groupId":"g2","categoryName":"Other","probeModel":"m"} ]`)
	require.Len(t, groups, 2)
	assert.Equal(t, "hybrid", groups[0].MonitorMode)
	assert.Equal(t, "codex-api", groups[0].SourceID)
	assert.Equal(t, "traffic", groups[1].MonitorMode)
	settings := console_setting.GetConsoleSetting()
	require.False(t, settings.ActiveProbeEnabled)
	settings.TrafficEnabled = false
	settings.OfficialStatusEnabled = false
	groups = append(groups, console_setting.UptimeKumaGroup{GroupID: "g3", CategoryName: "test", Platform: "future", MonitorMode: "active", ProbeModel: "m"})
	for i := range groups {
		groups[i].Platform = "future"
	}
	items := buildMonitorResults(t.Context(), settings, groups, map[string][]string{"g1": {"m"}, "g2": {"m"}, "g3": {"m"}}, 0, 120000)
	require.Len(t, items, 3)
	for _, item := range items {
		assert.Equal(t, "unknown", item.Health)
		assert.Equal(t, "future", item.Platform)
		assert.Nil(t, item.Uptime)
		require.Len(t, item.Heartbeats, 24)
		for _, h := range item.Heartbeats {
			assert.Equal(t, -1, h.Status)
		}
	}
	assert.Equal(t, -1, hourIndex(120000, 120000-86400))
	assert.Equal(t, 0, hourIndex(120000, 120001-86400))
	assert.Equal(t, 23, hourIndex(120000, 120000))
}

func TestManualPaidProbeRejectsAmbiguousSelectors(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	snapshot, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	prefix := `{"expected_version":"` + snapshot.Version + `",`
	for _, tc := range []struct {
		body string
		want int
	}{
		{"", 400}, {`null`, 400}, {`{"all":true}`, 409},
		{prefix + `"model":"a"}`, 400}, {prefix + `"all":false}`, 400}, {prefix + `"groupId":"a","model":"m"}`, 400},
		{prefix + `"group_id":" ","model":"m"}`, 400}, {prefix + `"group_id":"a","model":"m "}`, 400},
		{prefix + `"group_id":"a","model":"m","all":true}`, 400}, {prefix + `"all":true,"all":true}`, 400}, {prefix + `"all":true} {}`, 400},
		{`{"expected_version":"stale","all":true}`, 409}, {prefix + `"all":true}`, 403}, {prefix + `"group_id":"a","model":"m"}`, 403},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/uptime/probe", strings.NewReader(tc.body))
		PostAdtyModelProbeRun(c)
		assert.Equal(t, tc.want, w.Code, tc.body)
	}
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	snapshot, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	for _, selector := range []string{`"group_id":"gone","model":"m"`, `"all":true`} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/uptime/probe", strings.NewReader(`{"expected_version":"`+snapshot.Version+`",`+selector+`}`))
		PostAdtyModelProbeRun(c)
		assert.Equal(t, http.StatusConflict, w.Code)
	}
}

func TestManualPaidProbeBatchPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedControllerPG18DB(t)
	model.InitColumnNames()
	setupOptionControllerTest(t, db)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.AdtyGroup{}, &model.Ability{}))
	var calls atomic.Int32
	var disableLast sync.Once
	// Hold the first four slots until the queued target has lost its route.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodConnect, r.Method)
		calls.Add(1)
		disableLast.Do(func() {
			assert.NoError(t, db.Model(&model.Channel{}).Where("name = ?", "last").Update("status", common.ChannelStatusManuallyDisabled).Error)
		})
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	var groups []console_setting.UptimeKumaGroup
	for _, id := range []string{"first", "second", "third", "fourth", "last"} {
		groups = append(groups, console_setting.UptimeKumaGroup{GroupID: id, CategoryName: id, MonitorMode: "active", ProbeModel: "canvas", ProbeType: "auto"})
		t.Cleanup(func() { service.ResetAdtyModelProbeGroup(id) })
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
		ch := model.Channel{Type: constant.ChannelTypeOpenAI, Group: id, Name: id, Models: "canvas", Key: "local", BaseURL: common.GetPointer("https://9.9.9.9/tenant"),
			ModelMapping: common.GetPointer(`{"canvas":"nano-banana"}`), ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0)}
		ch.SetSetting(dto.ChannelSettings{Proxy: proxy.URL})
		if id == "last" {
			ch.Status = common.ChannelStatusManuallyDisabled
		}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	raw, err := common.Marshal(groups)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.uptime_kuma_groups", Value: string(raw)}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	snapshot, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	post := func(key, selector string, code int) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", 1)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/uptime/probe", strings.NewReader(`{"expected_version":"`+snapshot.Version+`",`+selector+`}`))
		if key != "" {
			c.Request.Header.Set("Idempotency-Key", key)
		}
		PostAdtyModelProbeRun(c)
		require.Equal(t, code, w.Code, w.Body.String())
		return w.Body.String()
	}
	const all = `"all":true`
	post("", all, http.StatusConflict)
	post(" ", all, http.StatusBadRequest)
	require.Zero(t, calls.Load())
	require.NoError(t, db.Model(&model.Channel{}).Where("name = ?", "last").Update("status", common.ChannelStatusEnabled).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where(`"group" = ?`, "last").Update("enabled", true).Error)
	post("stale", all, http.StatusConflict)
	require.Zero(t, calls.Load())
	snapshot, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	body := post("confirmation", all, http.StatusOK)
	var response struct {
		Success bool                             `json:"success"`
		Data    service.AdtyModelProbeRunSummary `json:"data"`
	}
	require.NoError(t, common.UnmarshalJsonStr(body, &response))
	assert.True(t, response.Success)
	assert.True(t, response.Data.Partial)
	assert.Equal(t, 4, response.Data.Probed)
	assert.Equal(t, 4, response.Data.Down)
	require.Len(t, response.Data.Results, 5)
	assert.Equal(t, service.AdtyModelProbeResult{GroupID: "first", Model: "canvas", Sent: true, Status: "down"}, response.Data.Results[0])
	assert.Equal(t, service.AdtyModelProbeResult{GroupID: "last", Model: "canvas", Status: "skipped"}, response.Data.Results[4])
	assert.JSONEq(t, body, post("confirmation", all, http.StatusOK))
	post("confirmation", `"group_id":"first","model":"canvas"`, http.StatusConflict)
	assert.Equal(t, int32(4), calls.Load())

	// A newer text sample must not replace the image sample for the alias.
	now := time.Now().Unix()
	first, ok := snapshot.ProbeRoute("first")
	require.True(t, ok)
	require.NoError(t, model.InsertAdtyModelProbe(&model.AdtyModelProbe{RouteRevision: first.Revision, GroupId: "first", ModelName: "canvas", ProbeType: "text", Status: 1, CheckedAt: now}))
	cfg := console_setting.GetConsoleSetting()
	cfg.UptimeKumaEnabled, cfg.ActiveProbeEnabled = true, true
	cfg.ModelProbeIntervalMinutes, cfg.ImageProbeIntervalMinutes = 10, 60
	items := buildMonitorResults(t.Context(), cfg, groups[:1], map[string][]string{"first": {"canvas"}}, 0, now+30*60)
	require.Len(t, items, 1)
	assert.Equal(t, "image", items[0].ProbeType)
	assert.Equal(t, "major_outage", items[0].Health)
	assert.Equal(t, "available", items[0].ActiveDataStatus)
	require.Len(t, items[0].Models, 1)
	assert.Equal(t, "down", items[0].Models[0].StatusLabel)
	assert.Equal(t, int32(4), calls.Load())
}

func TestPaidProbeStatusKeepsMediaSeparate(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}, &model.Channel{}, &model.Ability{}))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "probe", Names: model.AdtyLangText{"en": "Probe"}, Descs: model.AdtyLangText{}}).Error)
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Group: "probe", Models: "m", Key: "local", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0), BaseURL: common.GetPointer("https://9.9.9.9")}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(db))
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	t.Cleanup(func() { common.RedisEnabled, common.RDB = oldRedis, oldClient })
	common.RedisEnabled = false
	cfg := console_setting.GetConsoleSetting()
	cfg.UptimeKumaEnabled = true
	cfg.ActiveProbeEnabled = true
	groups := []console_setting.UptimeKumaGroup{{GroupID: "probe", CategoryName: "Probe", Platform: "openai", MonitorMode: "active", ProbeModel: "m", ProbeType: "text"}}
	now := time.Now().Unix()
	raw, err := common.Marshal(groups)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.uptime_kuma_groups", Value: string(raw)}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	snapshot, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	route, ok := snapshot.ProbeRoute("probe")
	require.True(t, ok)
	read := func() UptimeGroupResult {
		rows := buildMonitorResults(t.Context(), cfg, groups, map[string][]string{"probe": {"m"}}, 0, now)
		require.Len(t, rows, 1)
		return rows[0]
	}
	require.NoError(t, model.InsertAdtyModelProbe(&model.AdtyModelProbe{RouteRevision: route.Revision, GroupId: "probe", ModelName: "m", ProbeType: "text", Status: 1, CheckedAt: now - 1, PingMs: 12}))
	text := read()
	assert.Equal(t, "available", text.ActiveDataStatus)
	assert.Equal(t, "operational", text.Health)
	groups[0].ProbeType = "image"
	image := read()
	assert.Equal(t, "no_data", image.ActiveDataStatus)
	assert.Nil(t, image.Uptime)
	assert.Nil(t, image.AvgPingMs)
	assert.Equal(t, "unknown", image.Health)
	require.Len(t, image.Heartbeats, 24)
	assert.Equal(t, "unknown", image.Heartbeats[23].Health)
	groups[0].ProbeType = "text"
	require.NoError(t, db.Model(&channel).Update("model_mapping", `{"m":"o3"}`).Error)
	assert.Equal(t, "no_data", read().ActiveDataStatus)
	require.NoError(t, db.Model(&channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
	assert.Equal(t, "no_data", read().ActiveDataStatus)
	cfg.ActiveProbeEnabled = false
	assert.Equal(t, "disabled", read().ActiveDataStatus)
	cfg.ActiveProbeEnabled = true
	client := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	require.NoError(t, client.Close())
	common.RedisEnabled, common.RDB = true, client
	assert.Equal(t, "unavailable", read().ActiveDataStatus)
}

func TestMonitorCompleteFailureWindowAndScope(t *testing.T) {
	var options redis.Options
	if socket := os.Getenv("ADTY_TEST_REDIS_SOCKET"); socket != "" {
		options.Network, options.Addr = "unix", socket
	} else {
		options.Addr = miniredis.RunT(t).Addr()
	}
	client := redis.NewClient(&options)
	savedRedis, savedClient := common.RedisEnabled, common.RDB
	cfg := config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting)
	saved := *cfg
	t.Cleanup(func() { *cfg = saved; common.RedisEnabled, common.RDB = savedRedis, savedClient; _ = client.Close() })
	common.RedisEnabled, common.RDB = true, client
	cfg.TrafficEnabled, cfg.UptimeKumaEnabled = true, true
	cfg.StatusMinSamples, cfg.StatusFailureThreshold, cfg.StatusRecoveryThreshold = 100, 3, 3
	cfg.UptimeKumaGroups = `[{"groupId":"window","categoryName":"Window","monitorMode":"traffic","platform":"test","probeModel":"a"}]`
	settings := console_setting.GetConsoleSetting()
	groups := console_setting.ParseUptimeKumaGroups(settings.UptimeKumaGroups)
	targets := map[string][]string{"window": {"a", "b"}}
	get := func(ctx context.Context) UptimeGroupResult {
		rows := buildMonitorResults(ctx, settings, groups, targets, 0, time.Now().Unix())
		require.Len(t, rows, 1)
		return rows[0]
	}
	require.Empty(t, buildMonitorResults(t.Context(), settings, groups, map[string][]string{"window": {}}, 0, time.Now().Unix()))
	require.Equal(t, "no_data", get(t.Context()).TrafficDataStatus)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	require.Equal(t, "unavailable", get(canceled).TrafficDataStatus)
	settings.TrafficEnabled = false
	require.Equal(t, "disabled", get(t.Context()).TrafficDataStatus)
	settings.TrafficEnabled = true
	info := &relaycommon.RelayInfo{OriginModelName: "a", UsingGroup: "window"}
	good := func() { service.RecordRelayTraffic(&gin.Context{}, info, nil) }
	bad := func() { service.RecordUnavailableTraffic(&gin.Context{}, "window", "a") }
	for range 100 {
		good()
		service.RecordUnavailableTraffic(&gin.Context{}, "window", "b")
	}
	for range 5 {
		bad()
	}
	for range 10 {
		good()
		bad()
	}
	require.EventuallyWithT(t, func(check *assert.CollectT) {
		view := get(t.Context())
		require.NotNil(check, view.Uptime)
		assert.InDelta(check, 0.88, *view.Uptime, 0.00001)
		assert.Equal(check, "major_outage", view.Health)
		assert.Equal(check, "available", view.TrafficDataStatus)
		assert.Greater(check, view.ValidUntil, time.Now().Unix())
	}, 5*time.Second, 20*time.Millisecond)
	groups[0].TrafficScope = "group"
	whole := get(t.Context())
	require.NotNil(t, whole.Uptime)
	require.InDelta(t, 110.0/225, *whole.Uptime, 0.00001)
	groups[0].TrafficScope = "model"
	for range 3 {
		good()
	}
	require.Eventually(t, func() bool { return get(t.Context()).Health == "operational" }, 4*time.Second, 20*time.Millisecond)
	settings.StatusMinSamples = 200
	view := get(t.Context())
	require.Equal(t, "insufficient_samples", view.TrafficDataStatus)
	require.Nil(t, view.Uptime)
	require.Equal(t, "unknown", view.Health)
}
