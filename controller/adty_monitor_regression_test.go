package controller

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/require"
)

func TestMonitorRecoveryRequiresEvidence(t *testing.T) {
	const now int64 = 1800000030
	settings := console_setting.GetConsoleSetting()
	settings.StatusMinSamples, settings.StatusFailureThreshold, settings.StatusRecoveryThreshold = 100, 3, 3
	minutes := []service.TrafficMinute{{Time: now - 1200, Success: 100}}
	for i := range 5 {
		minutes = append(minutes, service.TrafficMinute{Time: now - 598 + int64(i), Failure: 1, Streak: []bool{false}})
	}
	minutes = append(minutes, service.TrafficMinute{Time: now - 300, Success: 1, Streak: []bool{true}})
	for _, tc := range []struct {
		offset int64
		health string
	}{{0, "major_outage"}, {3, "degraded"}, {6, "unknown"}} {
		var item UptimeGroupResult
		applyTraffic(&item, minutes, now+tc.offset, settings, &[24]monitorHour{})
		require.Equal(t, tc.health, item.TrafficStatus)
		if tc.offset == 0 {
			require.Equal(t, now+2, item.ValidUntil)
		}
	}
	minutes = append(minutes, service.TrafficMinute{Time: now, Success: 2, Streak: []bool{true, true}})
	health, deadline := recentTrafficHealth(minutes, now, settings, true)
	require.Equal(t, "operational", health)
	require.Equal(t, now+300, deadline)
}

func TestMonitorSourceDeadlinesAndHistoricalImpact(t *testing.T) {
	const now int64 = 1800000000
	src := console_setting.OfficialSource{ID: "o", Name: "Cloud", Platform: "azure"}
	rows := []service.OfficialSample{{Time: now - 12, Status: "major_outage", ValidUntil: now + 18}}
	var item UptimeGroupResult
	var hours [24]monitorHour
	applyOfficial(&item, src, rows, "", now, 15, &hours)
	require.Equal(t, now+18, item.ValidUntil)
	require.Equal(t, "stale", officialHealth(rows[0], now+18, 15, ""))
	rows = append(rows, service.OfficialSample{Time: now - 5, Status: "operational"})
	applyOfficial(&item, src, rows, "", now, 15, &hours)
	require.Equal(t, "operational", item.Health)
	require.Equal(t, "major_outage", hours[23].official)
	var failed UptimeGroupResult
	applyOfficial(&failed, src, nil, "failed", now, 15, &hours)
	require.Equal(t, "unavailable", failed.OfficialDataStatus)
	cfg := console_setting.GetConsoleSetting()
	cfg.OfficialStatusEnabled = false
	cfg.OfficialStatusSources = `[{"id":"o","platform":"azure","name":"Cloud","enabled":true}]`
	groups := []console_setting.UptimeKumaGroup{{GroupID: "g", CategoryName: "test", MonitorMode: "official", SourceID: "o", ProbeModel: "gpt-4o"}}
	got := buildMonitorResults(t.Context(), cfg, groups, map[string][]string{"g": {"gpt-4o"}}, 0, now)
	require.Len(t, got, 1)
	require.Equal(t, "azure", got[0].Platform)
	require.Equal(t, "disabled", got[0].OfficialDataStatus)
}

func TestMonitorLegacyBindingIdentity(t *testing.T) {
	const raw = `[{"groupId":"legacy","categoryName":"Codex-GPT-2"}]`
	src := console_setting.OfficialSources("")[0]
	require.True(t, src.MatchesPreset())
	src.Component = "Images"
	require.False(t, src.MatchesPreset())
	g := console_setting.ParseMonitorGroups(raw, `[{"id":"codex-api","enabled":true,"component":"Images","format":"statuspage","platform":"openai","url":"https://status.openai.com/api/v2/components.json"}]`)[0]
	require.Equal(t, "traffic", g.MonitorMode)
	require.Empty(t, g.SourceID)
	require.Equal(t, "group", g.TrafficScope)
	require.Equal(t, "https://status.openai.com/Case?q=X", console_setting.OfficialURLKey("https://STATUS.OPENAI.COM/Case?q=X"))
}

func TestMonitorMetricsExpireIndependently(t *testing.T) {
	const now int64 = 1800000030
	settings := console_setting.DefaultConsoleSetting()
	old := service.TrafficMinute{Time: now - 86400 + 2, Success: 97}
	recent := service.TrafficMinute{Time: now, Success: 3, Streak: []bool{true, true, true}, LatencyKind: "ttft", LatencySumMs: 30, LatencyCount: 3}
	for _, offset := range []int64{0, 2} {
		var item UptimeGroupResult
		applyTraffic(&item, []service.TrafficMinute{old, recent}, now+offset, &settings, &[24]monitorHour{})
		if offset == 0 {
			require.Equal(t, "operational", item.Health)
			require.Equal(t, now+2, item.TrafficValidUntil)
			require.Equal(t, now+2, item.ValidUntil)
			require.NotNil(t, item.AvgPingMs)
		} else {
			require.Equal(t, "insufficient_samples", item.TrafficDataStatus)
			require.Nil(t, item.Uptime)
			require.Nil(t, item.AvgPingMs)
			require.Equal(t, "unknown", item.TrafficStatus)
		}
	}
	var failed UptimeGroupResult
	bad := service.TrafficMinute{Time: now, Failure: 5, Streak: []bool{false, false, false, false, false}}
	applyTraffic(&failed, []service.TrafficMinute{old, bad}, now, &settings, &[24]monitorHour{})
	require.Equal(t, "major_outage", failed.Health)
	require.Equal(t, now+2, failed.TrafficValidUntil)
	require.Equal(t, now+600, failed.ValidUntil)
}

func TestMonitorIndependentIncidentExpiry(t *testing.T) {
	const now int64 = 1800000000
	latest := service.OfficialSample{Time: now, Status: "major_outage", ValidUntil: now + 300, FreshUntil: now + 900, Impacts: map[string]int64{"major_outage": now + 300, "maintenance": now + 720, "degraded": 0, "partial_outage": now - 1}}
	var hours [24]monitorHour
	var item UptimeGroupResult
	applyOfficial(&item, console_setting.OfficialSource{}, []service.OfficialSample{latest}, "", now, 30, &hours)
	require.Equal(t, now+300, item.ValidUntil)
	require.Equal(t, map[string]int64{"major_outage": now + 300, "maintenance": now + 720, "degraded": now + 900}, item.OfficialImpacts)
	latest.Status = "operational"
	latest.ValidUntil = 0
	require.Equal(t, "stale", officialHealth(latest, now+901, 30, ""))
	var mixed [24]monitorHour
	applyOfficial(&item, console_setting.OfficialSource{}, []service.OfficialSample{{Time: now - 15, Status: "maintenance"}, {Time: now - 12, Status: "degraded"}}, "", now, 15, &mixed)
	require.Equal(t, "maintenance", mixed[23].official)
}

func TestMonitorPaidRollingWindowPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedControllerPG18DB(t)
	model.InitColumnNames()
	setupOptionControllerTest(t, db)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AdtyGroup{}))
	const id = "paidwindow"
	require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": "Window"}, Descs: model.AdtyLangText{}}).Error)
	ch := model.Channel{Group: id, Models: "m", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "local", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0)}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	cfg := console_setting.DefaultConsoleSetting()
	cfg.ActiveProbeEnabled = true
	cfg.UptimeKumaGroups = `[{"groupId":"paidwindow","monitorMode":"active","probeModel":"m","probeType":"text"}]`
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.uptime_kuma_groups", Value: cfg.UptimeKumaGroups}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	snap, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	route, ok := snap.ProbeRoute(id)
	require.True(t, ok)
	now := time.Now().Unix()
	for _, sample := range []struct {
		ts     int64
		status int
	}{{now - 86400, 0}, {now - 86399, 0}, {now - 1, 1}, {now + 10, 0}} {
		require.NoError(t, model.InsertAdtyModelProbe(&model.AdtyModelProbe{GroupId: id, ModelName: "m", RouteRevision: route.Revision, ProbeType: "text", CheckedAt: sample.ts, Status: sample.status, PingMs: 17}))
	}
	read := func(at int64) UptimeGroupResult {
		items := buildMonitorResults(t.Context(), &cfg, snap.Groups, map[string][]string{id: {"m"}}, 0, at)
		require.Len(t, items, 1)
		return items[0]
	}
	item := read(now)
	require.Equal(t, now, item.ServerTime)
	require.Equal(t, now+1, item.ActiveMetricsValidUntil)
	require.Equal(t, "operational", item.Health)
	require.NotNil(t, item.Uptime)
	require.Equal(t, 0.5, *item.Uptime)
	item = read(now + 1)
	require.NotNil(t, item.Uptime)
	require.Equal(t, 1., *item.Uptime)
	require.Greater(t, item.ValidUntil, now+1)
}
