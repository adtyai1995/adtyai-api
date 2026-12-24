package controller

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
)

type sourceDetails struct {
	console_setting.OfficialSource
	ServerTime      int64            `json:"serverTime"`
	ValidUntil      int64            `json:"validUntil,omitempty"`
	OfficialImpacts map[string]int64 `json:"officialImpacts,omitempty"`
	PresetMatch     bool             `json:"presetMatch"`
	LastCheckedAt   int64            `json:"lastCheckedAt,omitempty"`
	LastError       string           `json:"lastError,omitempty"`
	Status          string           `json:"status"`
}

func GetOfficialSources(c *gin.Context) {
	settings := console_setting.GetConsoleSetting()
	details := make([]sourceDetails, 0)
	now := time.Now().Unix()
	var reader service.OfficialStatusReader
	for _, src := range console_setting.OfficialSources(settings.OfficialStatusSources) {
		item := sourceDetails{OfficialSource: src, PresetMatch: src.MatchesPreset(), ServerTime: now, Status: "unknown"}
		if item.StatusMap == nil {
			item.StatusMap = map[string]string{}
		}
		if settings.UptimeKumaEnabled && settings.OfficialStatusEnabled && src.Enabled && (!src.RequiresRegion() || strings.TrimSpace(src.Region) != "") {
			rows, lastErr := reader.Read(c.Request.Context(), src)
			item.LastError = lastErr
			if len(rows) > 0 {
				latest := rows[len(rows)-1]
				item.LastCheckedAt = latest.Time
				item.Status = officialHealth(latest, now, settings.StatusStaleMinutes, lastErr)
				if item.Status != "unknown" && item.Status != "stale" {
					item.ValidUntil, item.OfficialImpacts = officialDeadlines(latest, now, settings.StatusStaleMinutes)
				}
			}
		}
		details = append(details, item)
	}
	groups, err := model.ListAdtyGroups(false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	suggestions := make(map[string]string)
	for _, g := range groups {
		id := console_setting.SuggestedSource(g.Names["en"], g.Names["zh-CN"], g.ID)
		if id != "" && slices.ContainsFunc(details, func(s sourceDetails) bool { return s.ID == id && s.Enabled && s.PresetMatch }) {
			suggestions[g.ID] = id
		}
	}
	common.ApiSuccess(c, gin.H{"sources": details, "allowedHosts": console_setting.OfficialHosts(), "groups": console_setting.ParseMonitorGroups(settings.UptimeKumaGroups, settings.OfficialStatusSources), "suggestions": suggestions})
}

func TestOfficialSource(c *gin.Context) {
	var src console_setting.OfficialSource
	if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10), &src); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := console_setting.ValidateOfficialSource(src); err != nil {
		common.ApiError(c, err)
		return
	}
	sample, err := service.TestOfficialStatus(c.Request.Context(), src)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"status": sample.Status, "time": sample.Time})
}

func SyncOfficialSources(c *gin.Context) {
	var request struct {
		ID string `json:"id"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil || request.ID == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	settings := console_setting.GetConsoleSetting()
	if !settings.UptimeKumaEnabled || !settings.OfficialStatusEnabled {
		common.ApiErrorT(c, "Official status synchronization is disabled")
		return
	}
	sources := console_setting.OfficialSources(settings.OfficialStatusSources)
	index := slices.IndexFunc(sources, func(s console_setting.OfficialSource) bool { return s.ID == request.ID && s.Enabled })
	if index < 0 {
		common.ApiErrorT(c, "Unknown or disabled official status source")
		return
	}
	target := sources[index]
	if target.RequiresRegion() && strings.TrimSpace(target.Region) == "" {
		common.ApiError(c, common.NewMessage("Set a region on this source before binding it."))
		return
	}
	// A single HTTP response may contain every component for this provider.
	var targets []console_setting.OfficialSource
	for _, src := range sources {
		if src.Enabled && console_setting.OfficialURLKey(src.URL) == console_setting.OfficialURLKey(target.URL) {
			targets = append(targets, src)
		}
	}
	err := service.SyncOfficialStatus(c.Request.Context(), targets)
	InvalidateUptimeStatusCache()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

type trafficReading struct {
	minutes          []service.TrafficMinute
	status           string
	success, failure int64
}

func trafficForGroup(ctx context.Context, reader service.MonitorTrafficReader, siteID int, g console_setting.UptimeKumaGroup, now int64, settings *console_setting.ConsoleSetting) trafficReading {
	if !settings.UptimeKumaEnabled || !settings.TrafficEnabled {
		return trafficReading{status: "disabled"}
	}
	groupID := g.GroupID
	if groupID == "" {
		groupID = g.CategoryName
	}
	name := g.EffectiveProbeModel()
	if g.TrafficScope == "group" {
		name = ""
	} else if name == "" {
		return trafficReading{status: "no_data"}
	}
	minutes, err := reader.Read(ctx, siteID, groupID, name, now)
	if err != nil {
		return trafficReading{status: "unavailable"}
	}
	result := trafficReading{minutes: minutes}
	for _, m := range minutes {
		if hourIndex(now, m.Time) >= 0 {
			result.success += m.Success
			result.failure += m.Failure
		}
	}
	result.status = trafficDataStatus(result.success+result.failure, settings.StatusMinSamples)
	return result
}

func trafficDataStatus(total int64, threshold int) string {
	switch {
	case total == 0:
		return "no_data"
	case total < int64(threshold):
		return "insufficient_samples"
	default:
		return "available"
	}
}

// Absolute counts are only for the Root diagnostics endpoint.
func GetMonitorStatistics(c *gin.Context) {
	settings := console_setting.GetConsoleSetting()
	siteID, now := resolveUptimeSiteID(c), time.Now().Unix()
	data := make([]gin.H, 0)
	reader := service.NewMonitorTrafficReader(c.Request.Context())
	for _, g := range console_setting.ParseMonitorGroups(settings.UptimeKumaGroups, settings.OfficialStatusSources) {
		if g.GroupID == "" {
			g.GroupID = g.CategoryName
		}
		if !g.IsEnabled() || (g.MonitorMode != "traffic" && g.MonitorMode != "hybrid") || (siteID > 0 && !service.SiteGroupAllowed(siteID, g.GroupID)) {
			continue
		}
		reading := trafficForGroup(c.Request.Context(), reader, siteID, g, now, settings)
		data = append(data, gin.H{"groupId": g.GroupID, "trafficScope": g.TrafficScope, "probeModel": g.EffectiveProbeModel(), "success": reading.success, "failure": reading.failure, "trafficDataStatus": reading.status})
	}
	common.ApiSuccess(c, data)
}

func officialFreshness(latest service.OfficialSample, staleMinutes int) int64 {
	until := latest.Time + int64(staleMinutes)*60
	if latest.FreshUntil > 0 {
		until = min(until, latest.FreshUntil)
	}
	return until
}

// Report the independent deadlines of overlapping incidents so a dashboard
// can re-evaluate them without a poll or an extension of the observation.
func officialDeadlines(latest service.OfficialSample, now int64, staleMinutes int) (int64, map[string]int64) {
	fresh := officialFreshness(latest, staleMinutes)
	deadline := fresh
	if latest.ValidUntil > 0 {
		deadline = min(deadline, latest.ValidUntil)
	}
	var impacts map[string]int64
	for status, until := range latest.Impacts {
		if until == 0 || until > fresh {
			until = fresh
		}
		if until > now {
			if impacts == nil {
				impacts = make(map[string]int64)
			}
			impacts[status] = until
		}
	}
	return deadline, impacts
}

func officialHealth(latest service.OfficialSample, now int64, staleMinutes int, lastErr string) string {
	if latest.Time <= 0 || latest.Time > now {
		return "unknown"
	}
	if now >= officialFreshness(latest, staleMinutes) || latest.ValidUntil > 0 && now >= latest.ValidUntil {
		return "stale"
	}
	if lastErr != "" {
		return "unknown"
	}
	return latest.Status
}

func statusCode(health string) (int, string) {
	switch health {
	case "operational":
		return UptimeStatusUp, "up"
	case "degraded", "partial_outage":
		return UptimeStatusDown, "degraded"
	case "maintenance", "major_outage":
		return UptimeStatusDown, "down"
	default:
		return UptimeStatusUnknown, "unknown"
	}
}

// A rolling 24-hour window, with half-open hour buckets (start,end].
func hourIndex(now, at int64) int {
	if at <= now-uptimeWindowSeconds || at > now {
		return -1
	}
	return 23 - int((now-at)/3600)
}

type monitorHour struct {
	official            string
	successes, failures int64
	latencySum          float64
	latencyCount        int64
}

func (h monitorHour) heartbeat(at int64, active bool) UptimeHeartbeat {
	hb := UptimeHeartbeat{Health: "unknown", Source: "unknown", Time: time.Unix(at, 0).UTC().Format(time.RFC3339)}
	if h.official != "" && h.official != "unknown" {
		hb.Health, hb.Source = h.official, "official"
	}
	if h.successes+h.failures > 0 {
		hb.Source = "traffic"
		if active {
			hb.Source = "active"
		}
		switch {
		case h.failures == 0:
			hb.Health = "operational"
		case h.successes == 0:
			hb.Health = "major_outage"
		case h.failures*5 > h.successes+h.failures:
			hb.Health = "partial_outage"
		default:
			hb.Health = "degraded"
		}
		if h.latencyCount > 0 {
			avg := math.Round(h.latencySum / float64(h.latencyCount))
			hb.Ping = &avg
		}
	}
	hb.Status, _ = statusCode(hb.Health)
	return hb
}

// Retain the deadline of the evidence that established the state. A lone
// success cannot restore service when earlier failures leave the window.
func recentTrafficHealth(minutes []service.TrafficMinute, now int64, settings *console_setting.ConsoleSetting, enough bool) (string, int64) {
	health := "unknown"
	var since int64
	good, bad := 0, 0
	// The longest configurable streak is 20. Only the start time of the
	// most recent qualifying run is needed, even for a very busy model.
	times := make([]int64, max(1, settings.StatusRecoveryThreshold, settings.StatusFailureThreshold+2))
	for _, m := range minutes {
		for i, ok := range m.Streak {
			at := m.OutcomeTime(i)
			if at <= now-service.TrafficHealthSeconds || at > now {
				continue
			}
			if ok {
				good++
				bad = 0
			} else {
				bad++
				good = 0
			}
			n := max(good, bad)
			times[(n-1)%len(times)] = at
			switch {
			case good >= max(1, settings.StatusRecoveryThreshold):
				if !enough {
					health = "unknown"
					continue
				}
				health = "operational"
				since = times[(n-max(1, settings.StatusRecoveryThreshold))%len(times)]
			case bad >= settings.StatusFailureThreshold+2:
				health = "major_outage"
				since = times[(n-settings.StatusFailureThreshold-2)%len(times)]
			case bad >= max(1, settings.StatusFailureThreshold) && health != "major_outage":
				health = "degraded"
				since = times[(n-max(1, settings.StatusFailureThreshold))%len(times)]
			}
		}
	}
	return health, since + service.TrafficHealthSeconds
}

func applyTraffic(item *UptimeGroupResult, minutes []service.TrafficMinute, now int64, settings *console_setting.ConsoleSetting, hours *[24]monitorHour) {
	var successes, failures, count, first, last int64
	var latency float64
	var kind string
	for _, m := range minutes {
		idx := hourIndex(now, m.Time)
		if idx < 0 {
			continue
		}
		at := max(m.FirstAt, m.Time)
		if first == 0 || at < first {
			first = at
		}
		successes += m.Success
		failures += m.Failure
		h := &hours[idx]
		h.successes += m.Success
		h.failures += m.Failure
		last = max(last, m.LastAt, m.Time)
		if m.LatencyCount > 0 {
			if kind == "" {
				kind = m.LatencyKind
			} else if kind != m.LatencyKind {
				kind = "mixed"
			}
			latency += m.LatencySumMs
			count += m.LatencyCount
			h.latencySum += m.LatencySumMs
			h.latencyCount += m.LatencyCount
		}
	}
	total := successes + failures
	item.TrafficDataStatus = trafficDataStatus(total, settings.StatusMinSamples)
	enough := item.TrafficDataStatus == "available"
	if enough {
		// At the first departure the ratio and latency can change even if
		// the ten-minute recovery streak remains valid.
		item.TrafficValidUntil = first + uptimeWindowSeconds
		rate := float64(successes) / float64(total)
		item.Uptime = &rate
		if count > 0 && kind != "mixed" {
			avg := math.Round(latency / float64(count))
			item.AvgPingMs = &avg
			item.LatencyKind = kind
		}
	}
	for i := range hours {
		if !enough || kind == "mixed" {
			hours[i].latencyCount = 0
		}
		if !enough && hours[i].failures < int64(settings.StatusFailureThreshold) {
			hours[i].successes, hours[i].failures = 0, 0
		}
	}
	health, deadline := recentTrafficHealth(minutes, now, settings, enough)
	item.TrafficStatus = health
	if item.TrafficStatus != "unknown" {
		item.Health, item.StatusReason = item.TrafficStatus, "traffic"
		item.ValidUntil = deadline
		if health == "operational" {
			item.ValidUntil = min(deadline, item.TrafficValidUntil)
		}
		item.LastCheckedAt = time.Unix(last, 0).UTC().Format(time.RFC3339)
	}
}

// An hour describes observed impact, independently of the latest poll.
func applyOfficial(item *UptimeGroupResult, src console_setting.OfficialSource, rows []service.OfficialSample, lastErr string, now int64, staleMinutes int, hours *[24]monitorHour) {
	item.OfficialName = src.Name
	item.OfficialStatus = "unknown"
	item.OfficialDataStatus = "no_data"
	if lastErr != "" {
		item.OfficialDataStatus = "unavailable"
	}
	if len(rows) == 0 {
		return
	}
	if lastErr == "" {
		item.OfficialDataStatus = "available"
	}
	for _, sample := range rows {
		impact := sample.HistoricalStatus()
		if i := hourIndex(now, sample.Time); i >= 0 && service.OfficialStatusSeverity(impact) > service.OfficialStatusSeverity(hours[i].official) {
			hours[i].official = impact
		}
	}
	latest := rows[len(rows)-1]
	item.OfficialStatus = officialHealth(latest, now, staleMinutes, lastErr)
	item.Health = item.OfficialStatus
	item.StatusReason = "official"
	item.OfficialCheckedAt = time.Unix(latest.Time, 0).UTC().Format(time.RFC3339)
	item.LastCheckedAt = item.OfficialCheckedAt
	if item.OfficialStatus == "unknown" || item.OfficialStatus == "stale" {
		if hours[23].official == "operational" {
			hours[23].official = "unknown"
		}
		return
	}
	item.OfficialValidUntil, item.OfficialImpacts = officialDeadlines(latest, now, staleMinutes)
	item.ValidUntil = item.OfficialValidUntil
	if src.UptimePeriod != "" && latest.Uptime != nil && *latest.Uptime >= 0 && *latest.Uptime <= 1 {
		item.OfficialUptime = latest.Uptime
		item.OfficialPeriod = src.UptimePeriod
	}
}

func buildMonitorResults(ctx context.Context, settings *console_setting.ConsoleSetting, groups []console_setting.UptimeKumaGroup, byGroup map[string][]string, siteID int, now int64) []UptimeGroupResult {
	var reader service.MonitorTrafficReader
	if settings.TrafficEnabled && slices.ContainsFunc(groups, func(g console_setting.UptimeKumaGroup) bool {
		return g.IsEnabled() && (g.MonitorMode == "traffic" || g.MonitorMode == "hybrid")
	}) {
		reader = service.NewMonitorTrafficReader(ctx)
	}
	var probes []model.AdtyModelProbe
	var probeErr error
	if settings.ActiveProbeEnabled && slices.ContainsFunc(groups, func(g console_setting.UptimeKumaGroup) bool { return g.IsEnabled() && g.MonitorMode == "active" }) {
		probes, probeErr = model.ListAdtyModelProbesSince(now - uptimeWindowSeconds)
		if probeErr != nil {
			common.SysError(common.LogText("list adty model probes: %s", probeErr.Error()))
			probes = nil
		} else {
			probes = slices.DeleteFunc(probes, func(p model.AdtyModelProbe) bool {
				return hourIndex(now, p.CheckedAt) < 0
			})
			probes = service.FilterAdtyProbeHistory(groups, probes)
		}
	}
	sources := make(map[string]console_setting.OfficialSource)
	for _, source := range console_setting.OfficialSources(settings.OfficialStatusSources) {
		sources[source.ID] = source
	}
	type history struct {
		samples []service.OfficialSample
		lastErr string
	}
	var officialReader service.OfficialStatusReader
	histories := make(map[string]history)
	results := make([]UptimeGroupResult, 0, len(groups))
	for _, g := range groups {
		if !g.IsEnabled() {
			continue
		}
		id := g.GroupID
		if id == "" {
			id = g.CategoryName
		}
		if siteID > 0 && !service.SiteGroupAllowed(siteID, id) {
			continue
		}
		active := g.MonitorMode == "active" && settings.ActiveProbeEnabled
		var records []model.AdtyModelProbe
		if active {
			records = probes
		}
		base := buildBuiltInUptimeResults([]console_setting.UptimeKumaGroup{g}, records, byGroup)
		if len(base) == 0 {
			continue
		}
		item := base[0]
		item.ServerTime = now
		item.MonitorMode, item.TrafficScope = g.MonitorMode, g.TrafficScope
		item.Health, item.StatusReason = "unknown", "unknown"
		var hours [24]monitorHour
		if g.MonitorMode == "active" {
			switch {
			case !active:
				item.ActiveDataStatus = "disabled"
			case probeErr != nil:
				item.ActiveDataStatus = "unavailable"
			case item.Status == UptimeStatusUnknown:
				item.ActiveDataStatus = "no_data"
			default:
				item.ActiveDataStatus = "available"
			}
		}
		if active && item.ProbeModel != "" {
			for _, p := range records {
				if p.GroupId != id || p.ModelName != item.ProbeModel || p.ProbeType != item.ProbeType {
					continue
				}
				idx := hourIndex(now, p.CheckedAt)
				if idx < 0 {
					continue
				}
				if (p.Status == model.AdtyModelProbeStatusUp || p.Status == model.AdtyModelProbeStatusDown) && item.ActiveMetricsValidUntil == 0 {
					// History is sorted by completion time. This rate changes when
					// the oldest sample leaves, independently of the latest verdict.
					item.ActiveMetricsValidUntil = p.CheckedAt + uptimeWindowSeconds
				}
				if p.Status == model.AdtyModelProbeStatusUp {
					hours[idx].successes++
					hours[idx].latencySum += p.PingMs
					hours[idx].latencyCount++
				} else if p.Status == model.AdtyModelProbeStatusDown {
					hours[idx].failures++
				}
			}
			if item.Status != UptimeStatusUnknown {
				item.StatusReason = "active"
				item.Health = "major_outage"
				if item.Status == UptimeStatusUp {
					item.Health = "operational"
				}
				interval := settings.ModelProbeIntervalMinutes
				if item.ProbeType == "image" {
					interval = settings.ImageProbeIntervalMinutes
				}
				checked, err := time.Parse(time.RFC3339, item.LastCheckedAt)
				expires := checked.Unix() + int64(interval*2+2)*60
				if err != nil || checked.Unix() > now || now >= expires {
					item.Health = "stale"
					item.ActiveMetricsValidUntil = 0
					item.Uptime = nil
					item.AvgPingMs = nil
				} else {
					item.ValidUntil = expires
				}
			}
		}
		if g.MonitorMode == "official" || g.MonitorMode == "hybrid" {
			item.OfficialStatus = "unknown"
			src, found := sources[g.SourceID]
			if found {
				item.OfficialName = src.Name
				if g.Platform == "" {
					item.Platform = src.Platform
				}
			}
			switch {
			case !settings.OfficialStatusEnabled || found && !src.Enabled:
				item.OfficialDataStatus = "disabled"
			case !found || src.RequiresRegion() && strings.TrimSpace(src.Region) == "":
				item.OfficialDataStatus = "unavailable"
			case item.ProbeModel == "" && g.EffectiveProbeModel() != "":
				item.OfficialDataStatus = "no_data"
			default:
				h, loaded := histories[src.ID]
				if !loaded {
					h.samples, h.lastErr = officialReader.Read(ctx, src)
					histories[src.ID] = h
				}
				applyOfficial(&item, src, h.samples, h.lastErr, now, settings.StatusStaleMinutes, &hours)
			}
		}
		if g.MonitorMode == "traffic" || g.MonitorMode == "hybrid" {
			item.TrafficStatus = "unknown"
			item.TrafficDataStatus = "no_data"
			if !settings.TrafficEnabled {
				item.TrafficDataStatus = "disabled"
			} else if item.ProbeModel != "" || g.TrafficScope == "group" {
				reading := trafficForGroup(ctx, reader, siteID, g, now, settings)
				item.TrafficDataStatus = reading.status
				if len(reading.minutes) > 0 {
					applyTraffic(&item, reading.minutes, now, settings, &hours)
				}
			}
		}
		item.Status, item.StatusLabel = statusCode(item.Health)
		item.Heartbeats = make([]UptimeHeartbeat, 24)
		for i, h := range hours {
			item.Heartbeats[i] = h.heartbeat(now-int64(23-i)*3600, active)
		}
		// Keep legacy consumers on the same primary data, without assigning whole-group statistics to individual models.
		for i := range item.Models {
			m := &item.Models[i]
			if m.Model != item.ProbeModel || (g.TrafficScope == "group" && !active) {
				continue
			}
			m.Uptime, m.Status, m.StatusLabel, m.AvgPingMs, m.Heartbeats = item.Uptime, item.Status, item.StatusLabel, item.AvgPingMs, item.Heartbeats
			if t, err := time.Parse(time.RFC3339, item.LastCheckedAt); err == nil {
				m.LastCheckedAt = t.Unix()
			}
			item.Monitors[i].Status = item.Status
			item.Monitors[i].Heartbeats = item.Heartbeats
			item.Monitors[i].Uptime = 0
			if item.Uptime != nil {
				item.Monitors[i].Uptime = *item.Uptime
			}
		}
		results = append(results, item)
	}
	return results
}
