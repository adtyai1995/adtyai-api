package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	uptimeWindowSeconds = 24 * 3600
	manualProbeTimeout  = 120 * time.Second
	maxRecentHeartbeats = 24
	UptimeStatusUnknown = -1
	UptimeStatusDown    = 0
	UptimeStatusUp      = 1
)

type UptimeHeartbeat struct {
	Health string   `json:"health,omitempty"`
	Source string   `json:"source,omitempty"`
	Status int      `json:"status"`
	Time   string   `json:"time"`
	Ping   *float64 `json:"ping"`
}

type Monitor struct {
	Name       string            `json:"name"`
	Uptime     float64           `json:"uptime"`
	Status     int               `json:"status"`
	Group      string            `json:"group,omitempty"`
	Heartbeats []UptimeHeartbeat `json:"heartbeats,omitempty"`
}

type UptimeModelStatus struct {
	Model         string            `json:"model"`
	MonitorName   string            `json:"monitorName,omitempty"`
	Status        int               `json:"status"`
	StatusLabel   string            `json:"statusLabel"`
	Uptime        *float64          `json:"uptime"`
	AvgPingMs     *float64          `json:"avgPingMs,omitempty"`
	LastCheckedAt int64             `json:"lastCheckedAt,omitempty"`
	LastMessage   string            `json:"lastMessage,omitempty"`
	Heartbeats    []UptimeHeartbeat `json:"heartbeats"`
}

type UptimeGroupResult struct {
	ServerTime              int64               `json:"serverTime"`
	OfficialImpacts         map[string]int64    `json:"officialImpacts,omitempty"`
	ActiveMetricsValidUntil int64               `json:"activeMetricsValidUntil,omitempty"`
	OfficialDataStatus      string              `json:"officialDataStatus,omitempty"`
	ActiveDataStatus        string              `json:"activeDataStatus,omitempty"`
	OfficialCheckedAt       string              `json:"officialCheckedAt,omitempty"`
	OfficialValidUntil      int64               `json:"officialValidUntil,omitempty"`
	TrafficValidUntil       int64               `json:"trafficValidUntil,omitempty"`
	TrafficDataStatus       string              `json:"trafficDataStatus,omitempty"`
	ValidUntil              int64               `json:"validUntil,omitempty"`
	MonitorMode             string              `json:"monitorMode,omitempty"`
	TrafficScope            string              `json:"trafficScope,omitempty"`
	OfficialStatus          string              `json:"officialStatus,omitempty"`
	OfficialName            string              `json:"officialName,omitempty"`
	OfficialPeriod          string              `json:"officialPeriod,omitempty"`
	OfficialUptime          *float64            `json:"officialUptime,omitempty"`
	TrafficStatus           string              `json:"trafficStatus,omitempty"`
	StatusReason            string              `json:"statusReason,omitempty"`
	Health                  string              `json:"health,omitempty"`
	LatencyKind             string              `json:"latencyKind,omitempty"`
	GroupID                 string              `json:"groupId,omitempty"`
	CategoryName            string              `json:"categoryName"`
	Description             string              `json:"description,omitempty"`
	Platform                string              `json:"platform,omitempty"`
	ProbeType               string              `json:"probeType,omitempty"`
	ProbeModel              string              `json:"probeModel,omitempty"`
	GroupRatio              *float64            `json:"groupRatio,omitempty"`
	Status                  int                 `json:"status"`
	StatusLabel             string              `json:"statusLabel"`
	Uptime                  *float64            `json:"uptime"`
	AvgPingMs               *float64            `json:"avgPingMs,omitempty"`
	LastCheckedAt           string              `json:"lastCheckedAt,omitempty"`
	Heartbeats              []UptimeHeartbeat   `json:"heartbeats,omitempty"`
	Monitors                []Monitor           `json:"monitors"`
	Models                  []UptimeModelStatus `json:"models,omitempty"`
}

// Coalesce concurrent requests, but do not reuse completed verdicts. A remote
// worker can publish a loss notice or an official sync failure at any time.
var uptimeRefresh singleflight.Group
var uptimeGeneration atomic.Uint64

// InvalidateUptimeStatusCache separates new requests from a refresh that
// started before a local configuration change or manual probe.
func InvalidateUptimeStatusCache() {
	uptimeGeneration.Add(1)
}

type uptimeProbeSummary struct {
	status           int
	statusLabel      string
	uptime           *float64
	avgPingMs        *float64
	lastCheckedUnix  int64
	lastCheckedAtRFC string
	lastMessage      string
	heartbeats       []UptimeHeartbeat
}

func summarizeUptimeProbeRows(rows []model.AdtyModelProbe) uptimeProbeSummary {
	if len(rows) == 0 {
		return uptimeProbeSummary{
			status:      UptimeStatusUnknown,
			statusLabel: "unknown",
			heartbeats:  []UptimeHeartbeat{},
		}
	}

	upCount := 0
	pingSum := 0.0
	pingCount := 0
	for _, row := range rows {
		if row.Status == model.AdtyModelProbeStatusUp {
			upCount++
			pingSum += row.PingMs
			pingCount++
		}
	}

	uptimeVal := float64(upCount) / float64(len(rows))
	var avgPingPtr *float64
	if pingCount > 0 {
		avg := math.Round((pingSum/float64(pingCount))*100) / 100
		avgPingPtr = &avg
	}

	latest := rows[len(rows)-1]
	label := "down"
	if latest.Status == model.AdtyModelProbeStatusUp {
		label = "up"
	}

	startIdx := max(0, len(rows)-maxRecentHeartbeats)
	recentRows := rows[startIdx:]
	heartbeats := make([]UptimeHeartbeat, 0, len(recentRows))
	for _, row := range recentRows {
		ping := row.PingMs
		heartbeats = append(heartbeats, UptimeHeartbeat{
			Status: row.Status,
			Time:   time.Unix(row.CheckedAt, 0).UTC().Format(time.RFC3339),
			Ping:   &ping,
		})
	}

	var lastCheckedAtRFC string
	if latest.CheckedAt > 0 {
		lastCheckedAtRFC = time.Unix(latest.CheckedAt, 0).UTC().Format(time.RFC3339)
	}

	return uptimeProbeSummary{
		status:           latest.Status,
		statusLabel:      label,
		uptime:           &uptimeVal,
		avgPingMs:        avgPingPtr,
		lastCheckedUnix:  latest.CheckedAt,
		lastCheckedAtRFC: lastCheckedAtRFC,
		lastMessage:      latest.Message,
		heartbeats:       heartbeats,
	}
}

func resolveUptimeGroupDisplayName(group console_setting.UptimeKumaGroup) string {
	if name := strings.TrimSpace(group.CategoryName); name != "" {
		return name
	}
	groupID := strings.TrimSpace(group.GroupID)
	if groupID == "" {
		return ""
	}
	if adtyGroup, err := model.GetAdtyGroup(groupID); err == nil && adtyGroup != nil {
		if name := strings.TrimSpace(adtyGroup.Names["en"]); name != "" {
			return name
		}
		if name := strings.TrimSpace(adtyGroup.Names["zh-CN"]); name != "" {
			return name
		}
		for _, lang := range model.AdtyContentLangs {
			if name := strings.TrimSpace(adtyGroup.Names[lang]); name != "" {
				return name
			}
		}
	}
	return groupID
}

func sanitizePublicProbeMessage(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return ""
	}
	switch trimmed {
	case "timeout", "network error", "tls error", "dns error", "connection refused", "no available channel":
		return trimmed
	}
	if strings.HasPrefix(trimmed, "HTTP ") && len(trimmed) >= 8 {
		code := trimmed[5:8]
		if code[0] >= '1' && code[0] <= '5' && code[1] >= '0' && code[1] <= '9' && code[2] >= '0' && code[2] <= '9' {
			return "HTTP " + code
		}
	}
	return "probe failed"
}

func buildBuiltInUptimeResults(groups []console_setting.UptimeKumaGroup, probes []model.AdtyModelProbe, byGroup map[string][]string) []UptimeGroupResult {
	type probeKey struct {
		probeType string
		groupID   string
		modelName string
	}
	grouped := make(map[probeKey][]model.AdtyModelProbe)
	// Active rows are already filtered against a single current route snapshot.
	// Never re-query all channels for every model in the public projection.
	activeKinds := make(map[[2]string]string)
	for _, p := range probes {
		if p.ProbeType == "" || (p.Status != model.AdtyModelProbeStatusUp && p.Status != model.AdtyModelProbeStatusDown) {
			continue
		}
		key := probeKey{
			probeType: p.ProbeType,
			groupID:   strings.TrimSpace(p.GroupId),
			modelName: strings.TrimSpace(p.ModelName),
		}
		grouped[key] = append(grouped[key], p)
		activeKinds[[2]string{key.groupID, key.modelName}] = key.probeType
	}

	results := make([]UptimeGroupResult, 0, len(groups))
	for _, group := range groups {
		if !group.IsEnabled() {
			continue
		}
		groupKey := strings.TrimSpace(group.GroupID)
		if groupKey == "" {
			groupKey = strings.TrimSpace(group.CategoryName)
		}
		if len(byGroup[groupKey]) == 0 {
			continue
		}
		displayName := resolveUptimeGroupDisplayName(group)
		probeModel := group.EffectiveProbeModel()
		if !slices.Contains(byGroup[groupKey], probeModel) {
			probeModel = ""
		}

		historyType := func(name string) string {
			if group.MonitorMode == "active" && (group.ProbeType == "" || group.ProbeType == "auto") {
				return activeKinds[[2]string{groupKey, name}]
			}
			if service.IsAdtyImageProbe(group, name) {
				return "image"
			}
			return "text"
		}
		probeType := historyType(probeModel)
		platform := service.ResolveAdtyGroupPlatform(group, probeModel)

		// Build backwards-compatible model list (ensure primary probeModel is included).
		modelList := make([]string, 0, len(group.Models)+1)
		seenModels := make(map[string]struct{}, len(group.Models)+1)
		if probeModel != "" {
			seenModels[probeModel] = struct{}{}
			modelList = append(modelList, probeModel)
		}
		for _, m := range group.Models {
			m = strings.TrimSpace(m)
			if m == "" || !slices.Contains(byGroup[groupKey], m) {
				continue
			}
			if _, dup := seenModels[m]; dup {
				continue
			}
			seenModels[m] = struct{}{}
			modelList = append(modelList, m)
		}

		models := make([]UptimeModelStatus, 0, len(modelList))
		monitors := make([]Monitor, 0, len(modelList))
		for _, modelName := range modelList {
			kind := probeType
			if modelName != probeModel {
				kind = historyType(modelName)
			}
			summary := summarizeUptimeProbeRows(grouped[probeKey{probeType: kind, groupID: groupKey, modelName: modelName}])
			uptimeNum := 0.0
			if summary.uptime != nil {
				uptimeNum = *summary.uptime
			}
			models = append(models, UptimeModelStatus{
				Model:         modelName,
				MonitorName:   modelName,
				Status:        summary.status,
				StatusLabel:   summary.statusLabel,
				Uptime:        summary.uptime,
				AvgPingMs:     summary.avgPingMs,
				LastCheckedAt: summary.lastCheckedUnix,
				LastMessage:   summary.lastMessage,
				Heartbeats:    summary.heartbeats,
			})
			monitors = append(monitors, Monitor{
				Name:       modelName,
				Uptime:     uptimeNum,
				Status:     summary.status,
				Heartbeats: summary.heartbeats,
			})
		}

		var primarySummary uptimeProbeSummary
		if probeModel != "" {
			primarySummary = summarizeUptimeProbeRows(grouped[probeKey{probeType: probeType, groupID: groupKey, modelName: probeModel}])
		} else {
			primarySummary = summarizeUptimeProbeRows(nil)
		}

		results = append(results, UptimeGroupResult{
			GroupID:       groupKey,
			CategoryName:  displayName,
			Description:   group.Description,
			Platform:      platform,
			ProbeType:     probeType,
			ProbeModel:    probeModel,
			Status:        primarySummary.status,
			StatusLabel:   primarySummary.statusLabel,
			Uptime:        primarySummary.uptime,
			AvgPingMs:     primarySummary.avgPingMs,
			LastCheckedAt: primarySummary.lastCheckedAtRFC,
			Heartbeats:    primarySummary.heartbeats,
			Monitors:      monitors,
			Models:        models,
		})
	}
	return results
}

func resolveUptimeSiteID(c *gin.Context) int {
	siteID := service.AdtyRequestSiteID(c)
	if siteID == 0 {
		if userID := c.GetInt("id"); userID > 0 {
			if user, err := model.GetUserMetadataCache(userID); err == nil && user != nil && user.SiteId > 0 {
				siteID = user.SiteId
			}
		}
	}
	return siteID
}

func resolveUptimeGroupRatios(c *gin.Context, siteID int, items []UptimeGroupResult) map[string]float64 {
	if len(items) == 0 {
		return nil
	}
	baseRatios := ratio_setting.GetGroupRatioCopy()
	groupRatio := make(map[string]float64, len(items))
	for _, item := range items {
		gID := strings.TrimSpace(item.GroupID)
		if gID == "" || gID == "auto" {
			continue
		}
		// Like GetUserGroups, quote only groups present in GroupRatio. Zero is a valid price.
		if r, ok := baseRatios[gID]; ok {
			groupRatio[gID] = r
		}
	}
	if len(groupRatio) == 0 {
		return nil
	}

	if _, err := service.AdtyDisplayPricing(c, siteID, groupRatio, nil); err != nil {
		common.SysError(common.LogText("uptime status pricing failed: %s", err.Error()))
		return nil
	}
	return groupRatio
}

func prepareUptimeResultsForRequest(c *gin.Context, results []UptimeGroupResult, siteID int) []UptimeGroupResult {
	if len(results) == 0 {
		return []UptimeGroupResult{}
	}
	role := c.GetInt("role")
	canSeeRawProbeMessage := (role >= common.RoleRootUser ||
		(role >= common.RoleAdminUser && authz.Can(c.GetInt("id"), role, authz.ChannelRead))) &&
		adtyFieldScopeAllows(c, authz.ChannelRead)
	filtered := make([]UptimeGroupResult, 0, len(results))
	for _, item := range results {
		groupKey := strings.TrimSpace(item.GroupID)
		if groupKey == "" {
			groupKey = strings.TrimSpace(item.CategoryName)
		}
		if siteID > 0 && (groupKey == "" || !service.SiteGroupAllowed(siteID, groupKey)) {
			continue
		}
		// Copy struct so per-request GroupRatio and message redaction never mutate the shared cache.
		if !canSeeRawProbeMessage && len(item.Models) > 0 {
			modelsCopy := make([]UptimeModelStatus, len(item.Models))
			for i, m := range item.Models {
				m.LastMessage = sanitizePublicProbeMessage(m.LastMessage)
				modelsCopy[i] = m
			}
			item.Models = modelsCopy
		}
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		return filtered
	}
	ratios := resolveUptimeGroupRatios(c, siteID, filtered)
	if len(ratios) > 0 {
		for i := range filtered {
			if gID := strings.TrimSpace(filtered[i].GroupID); gID != "" {
				if r, ok := ratios[gID]; ok {
					val := r
					filtered[i].GroupRatio = &val
				}
			}
		}
	}
	return filtered
}

func GetUptimeKumaStatus(c *gin.Context) {
	settings := console_setting.GetConsoleSetting()
	if !settings.UptimeKumaEnabled {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": []UptimeGroupResult{}})
		return
	}
	groups := console_setting.ParseMonitorGroups(settings.UptimeKumaGroups, settings.OfficialStatusSources)
	if len(groups) == 0 {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": []UptimeGroupResult{}})
		return
	}

	siteID := resolveUptimeSiteID(c)
	// Request traffic is scoped to a single site. Only public vendor readings are shared.
	raw, _ := common.Marshal(settings)
	flightKey := fmt.Sprintf("%d\x00%d\x00%s", uptimeGeneration.Load(), siteID, raw)
	refresh := uptimeRefresh.DoChan(flightKey, func() (any, error) {
		byGroup, err := model.AdtyProbeModelsByGroup(model.DB)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return buildMonitorResults(ctx, settings, groups, byGroup, siteID, time.Now().Unix()), nil
	})
	select {
	case <-c.Request.Context().Done():
		return
	case result := <-refresh:
		if result.Err != nil {
			common.ApiError(c, result.Err)
			return
		}
		prepared := prepareUptimeResultsForRequest(c, result.Val.([]UptimeGroupResult), siteID)
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": prepared})
	}
}

func GetAdtyProbeModelsByGroup(c *gin.Context) {
	includeActive := c.Query("include_active") == "true"
	catalog, err := model.LoadAdtyProbeModelCatalog(model.DB.WithContext(c.Request.Context()), includeActive)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if includeActive {
		common.ApiSuccess(c, catalog)
		return
	}
	common.ApiSuccess(c, catalog.Assigned)
}

// A missing selector must never widen a single paid request to every group.
func PostAdtyModelProbeRun(c *gin.Context) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10))
	var fields map[string]any
	if err != nil || common.ValidateJSONNoDuplicateOrFoldedKeys(raw, nil) != nil || common.Unmarshal(raw, &fields) != nil || fields == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	for key := range fields {
		switch key {
		case "expected_version", "group_id", "model", "all":
		default:
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
	}
	version, ok := fields["expected_version"].(string)
	if !ok || version == "" || version != strings.TrimSpace(version) {
		common.ApiErrorStatus(c, http.StatusConflict, model.ErrMonitorConflict)
		return
	}
	group, _ := fields["group_id"].(string)
	name, _ := fields["model"].(string)
	all, _ := fields["all"].(bool)
	single := len(fields) == 3 && group != "" && name != "" && group == strings.TrimSpace(group) && name == strings.TrimSpace(name)
	if !single && !(all && len(fields) == 2) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	keys := c.Request.Header.Values("Idempotency-Key")
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(keys) > 1 || len(keys) == 1 && (key == "" || len(key) > 64 || strings.Contains(key, ",")) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid idempotency key"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), manualProbeTimeout)
	defer cancel()
	summary, err := service.RunAdtyModelProbesOnce(ctx, service.AdtyModelProbeRequest{
		ExpectedVersion: version, GroupID: group, Model: name, All: all,
		OperatorID: c.GetInt("id"), IdempotencyKey: key,
	})
	if summary.Probed > 0 || summary.Partial {
		InvalidateUptimeStatusCache()
	}
	switch {
	case summary.Partial:
		common.ApiSuccess(c, summary)
	case errors.Is(err, model.ErrMonitorConflict), errors.Is(err, service.ErrAdtyModelProbeAlreadyRunning):
		common.ApiErrorStatus(c, http.StatusConflict, err)
	case errors.Is(err, service.ErrAdtyPaidProbesDisabled):
		common.ApiErrorStatus(c, http.StatusForbidden, err)
	case err != nil:
		common.SysError(common.LogText("manual model probe failed: %s", err.Error()))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Internal server error"))
	default:
		common.ApiSuccess(c, summary)
	}
}
