package service

import (
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"golang.org/x/sync/errgroup"
)

const (
	adtyModelProbeConcurrency         = 4
	adtyModelProbeRetentionSeconds    = 25 * 3600
	adtyModelProbeStartupDelay        = 20 * time.Second
	adtyModelProbeSchedulerTick       = 1 * time.Minute
	adtyModelProbeScheduledRunTimeout = 5 * time.Minute
	adtyModelProbeMaxBodyBytes        = 1 << 20
	adtyImageProbeMaxBodyBytes        = 16 << 20
)

var (
	adtyModelProbeOnce        sync.Once
	adtyModelProbeRunning     atomic.Bool
	ErrAdtyPaidProbesDisabled = common.NewMessage("Paid model probes are disabled")

	adtyModelProbeDistributedLockKey = "adty:model_probes:run_lock"
	adtyModelProbeLockReleaseScript  = `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`

	adtyModelProbeGroupLastRunMu sync.Mutex
	adtyModelProbeGroupLastRun   = make(map[string]int64)

	// ErrAdtyModelProbeAlreadyRunning is returned when a manual probe overlaps
	// an in-flight scheduled or manual probe run (B2-P2-07).
	ErrAdtyModelProbeAlreadyRunning = common.NewMessage("A model probe run is already in progress. Please retry shortly.")

	adtyMarkdownImageURLRegex = regexp.MustCompile(`(?i)!\[[^\]]*\]\((https?://[^)\s]+|data:image/[^)\s]+)\)`)
)

// ResetAdtyModelProbeGroup removes a deleted group's cached last-run timestamps
// so re-creating or inspecting probes never sees stale scheduler state.
func ResetAdtyModelProbeGroup(groupID string) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return
	}
	prefix := groupID + "\x00"
	adtyModelProbeGroupLastRunMu.Lock()
	defer adtyModelProbeGroupLastRunMu.Unlock()
	for k := range adtyModelProbeGroupLastRun {
		if k == groupID || strings.HasPrefix(k, prefix) {
			delete(adtyModelProbeGroupLastRun, k)
		}
	}
}

// Probed counts published samples. Sent also covers attempts whose result
// could not be confirmed, so a retry decision never relies on Probed alone.
type AdtyModelProbeRunSummary struct {
	Probed    int                    `json:"probed"`
	Up        int                    `json:"up"`
	Down      int                    `json:"down"`
	CheckedAt int64                  `json:"checked_at"`
	Partial   bool                   `json:"partial"`
	Results   []AdtyModelProbeResult `json:"results"`
}

type AdtyModelProbeResult = model.AdtyModelProbeResult

func summarizeProbeResults(results []AdtyModelProbeResult, checkedAt int64) AdtyModelProbeRunSummary {
	summary := AdtyModelProbeRunSummary{Results: results, CheckedAt: checkedAt}
	for _, result := range results {
		switch result.Status {
		case "up":
			summary.Up++
		case "down":
			summary.Down++
		}
	}
	summary.Probed = summary.Up + summary.Down
	summary.Partial = summary.Probed < len(results) && slices.ContainsFunc(results, func(r AdtyModelProbeResult) bool { return r.Sent })
	return summary
}

func isAdtyEmbeddingModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	return strings.Contains(lower, "embedding") || strings.Contains(lower, "embed-") || strings.HasPrefix(lower, "embed")
}

func isAdtyImageModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "gemini-") && strings.Contains(lower, "image") {
		return true
	}
	for _, kw := range []string{
		"dall-e", "gpt-image", "gpt-4o-image", "imagen", "flux", "ideogram",
		"midjourney", "mj_", "mj-", "stable-diffusion", "sdxl", "kolors",
		"recraft", "seedream", "jimeng", "cogview", "qwen-image", "wanx",
		"nano-banana", "sora_image", "-image",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isAdtyChatStyleImageModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "gemini-") && strings.Contains(lower, "image") {
		return true
	}
	for _, kw := range []string{"gpt-4o-image", "nano-banana", "sora_image"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// IsAdtyImageProbe determines whether the group+model pair should use the real
// image generation prober (and image probe schedule interval).
func IsAdtyImageProbe(group console_setting.UptimeKumaGroup, modelName string) bool {
	switch strings.ToLower(strings.TrimSpace(group.ProbeType)) {
	case "image":
		return true
	case "text":
		return false
	default:
		if strings.TrimSpace(modelName) == "" {
			modelName = group.EffectiveProbeModel()
		}
		return isAdtyImageModel(modelName)
	}
}

// FilterAdtyProbeHistory returns only observations from the current paid
// route. Historical rows without a revision cannot identify that route.
func FilterAdtyProbeHistory(groups []console_setting.UptimeKumaGroup, rows []model.AdtyModelProbe) []model.AdtyModelProbe {
	if len(rows) == 0 || len(groups) == 0 || model.DB == nil {
		return nil
	}
	snap, err := model.ReadMonitorOptions(model.DB)
	if err != nil || snap.Values["console_setting.uptime_kuma_enabled"] != "true" || snap.Values["console_setting.active_probe_enabled"] != "true" {
		return nil
	}
	current := make(map[string]modelProbeGroup, len(snap.Groups))
	for _, g := range snap.Groups {
		current[effectiveProbeGroupKey(g)] = g
	}
	allowed := make(map[string]model.AdtyModelProbe)
	for _, g := range groups {
		id := effectiveProbeGroupKey(g)
		route, ok := snap.ProbeRoute(id)
		if !ok || !g.IsEnabled() || g.MonitorMode != "active" || g.EffectiveProbeModel() != route.Model {
			continue
		}
		image := IsAdtyImageProbe(current[id], route.Upstream)
		if image != IsAdtyImageProbe(g, route.Upstream) {
			continue
		}
		target := probeTarget{groupID: id, modelName: route.Model, isImage: image, revision: route.Revision}
		allowed[id] = target.row()
	}
	valid := make([]model.AdtyModelProbe, 0, len(rows))
	for _, row := range rows {
		target, ok := allowed[row.GroupId]
		if ok && row.ModelName == target.ModelName && row.RouteRevision == target.RouteRevision && row.ProbeType == target.ProbeType {
			valid = append(valid, row)
		}
	}
	return valid
}

func isAdtyModelMissingMessage(errCode, errType, errMsg string) bool {
	combined := strings.ToLower(strings.TrimSpace(errCode + " " + errType + " " + errMsg))
	for _, needle := range []string{
		"model_not_found",
		"does not exist",
		"not found",
		"unknown model",
		"invalid model",
		"no such model",
		"no available channel",
		"model is not supported",
	} {
		if strings.Contains(combined, needle) {
			return true
		}
	}
	return false
}

type modelProbeGroup = console_setting.UptimeKumaGroup

type probeTarget struct {
	groupID, modelName, version, revision, runID, channelWrite string
	isImage, scheduled                                         bool
}

func (target probeTarget) row() model.AdtyModelProbe {
	kind := "text"
	if target.isImage {
		kind = "image"
	}
	return model.AdtyModelProbe{RunID: target.runID, ChannelWrite: target.channelWrite, GroupId: target.groupID, ModelName: target.modelName, ProbeType: kind, RouteRevision: target.revision}
}

func effectiveProbeGroupKey(g modelProbeGroup) string {
	if id := strings.TrimSpace(g.GroupID); id != "" {
		return id
	}
	return strings.TrimSpace(g.CategoryName)
}

// Cache only after resolving the actual media type. A miss must still reserve
// the target in the primary database before sending.
func (target probeTarget) cacheKey() string {
	return target.groupID + "\x00" + target.modelName + "\x00" + target.row().ProbeType
}

func (target probeTarget) recentlySent(now int64, settings model.MonitorOptions) bool {
	interval, err := settings.ProbeInterval(target.row().ProbeType)
	if err != nil {
		return false
	}
	adtyModelProbeGroupLastRunMu.Lock()
	defer adtyModelProbeGroupLastRunMu.Unlock()
	last := adtyModelProbeGroupLastRun[target.cacheKey()]
	return last > 0 && now-last < int64(interval/time.Second)
}

func (target probeTarget) reserve(ctx context.Context, ch *model.Channel) (bool, error) {
	ok, err := model.ReserveAdtyModelProbe(model.DB.WithContext(ctx), target.version, target.row(), ch, target.scheduled)
	if ok {
		adtyModelProbeGroupLastRunMu.Lock()
		adtyModelProbeGroupLastRun[target.cacheKey()] = time.Now().Unix()
		adtyModelProbeGroupLastRunMu.Unlock()
	}
	return ok, err
}

func (p *preparedAdtyProbe) run(ctx context.Context, result *AdtyModelProbeResult) error {
	status, pingMs, message, err := p.dispatch(ctx)
	if status == probeSkipped {
		return err
	}
	result.Sent, result.Status = true, "unconfirmed"
	if err := ctx.Err(); err != nil {
		return err
	}
	row := p.target.row()
	row.Status, row.PingMs, row.Message, row.CheckedAt = status, math.Round(pingMs*100)/100, message, time.Now().Unix()
	if err := model.PublishAdtyModelProbe(model.DB.WithContext(ctx), p.target.version, &row, p.channel); err != nil {
		return err
	}
	result.Status = "down"
	if status == model.AdtyModelProbeStatusUp {
		result.Status = "up"
	}
	return nil
}

func runAdtyModelProbes(ctx context.Context, manual *AdtyModelProbeRequest) (AdtyModelProbeRunSummary, error) {
	now := time.Now().Unix()
	summary := AdtyModelProbeRunSummary{CheckedAt: now}
	db := model.DB.WithContext(ctx)
	settings, err := model.ReadMonitorOptions(db)
	if err != nil {
		return summary, err
	}
	if manual != nil && manual.ExpectedVersion != settings.Version {
		return summary, model.ErrMonitorConflict
	}
	if settings.Values["console_setting.uptime_kuma_enabled"] != "true" || settings.Values["console_setting.active_probe_enabled"] != "true" {
		if manual != nil {
			return summary, ErrAdtyPaidProbesDisabled
		}
		return summary, nil
	}
	if err := ValidateAdtyGroupProbeIdentity(AdtyGroupProbeIdentity, AdtyGroupProbeUserID, ""); err != nil {
		return summary, err
	}
	timeoutValue := settings.Values["console_setting.model_probe_timeout_seconds"]
	if err := console_setting.ValidateModelProbeTimeoutSeconds(timeoutValue); err != nil {
		return summary, err
	}
	seconds, err := strconv.Atoi(timeoutValue)
	if err != nil {
		return summary, err
	}
	timeout := time.Duration(seconds) * time.Second
	var targets []modelProbeGroup
	seen := make(map[string]bool)
	for _, g := range settings.Groups {
		id, name := effectiveProbeGroupKey(g), g.EffectiveProbeModel()
		if !g.IsEnabled() || g.MonitorMode != "active" {
			continue
		}
		if manual != nil && !manual.All && (manual.GroupID != id || manual.Model != name) {
			continue
		}
		if id == "" || name == "" || seen[id] {
			if manual != nil {
				return summary, model.ErrMonitorConflict
			}
			continue
		}
		seen[id] = true
		targets = append(targets, g)
	}
	if len(targets) == 0 {
		if manual != nil {
			return summary, model.ErrMonitorConflict
		}
		return summary, nil
	}
	// Each route comes from an enabled ability joined to its live group and
	// assigned channel. Prepare the entire manual batch before any dispatch.
	batch := make([]*preparedAdtyProbe, 0, len(targets))
	for _, g := range targets {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		id, name := effectiveProbeGroupKey(g), g.EffectiveProbeModel()
		route, ok := settings.ProbeRoute(id)
		if !ok || route.Model != name {
			if manual != nil {
				return summary, model.ErrMonitorConflict
			}
			continue
		}
		protocol, endpoint, key, err := resolveAdtyProbeCandidate(route)
		if err != nil {
			if manual != nil {
				return summary, model.ErrMonitorConflict
			}
			continue
		}
		channel, upstream := route.Channel, route.Upstream
		target := probeTarget{groupID: id, modelName: name, version: settings.ProbeConfigVersion(), revision: route.Revision, channelWrite: route.ChannelWrite, isImage: IsAdtyImageProbe(g, upstream), scheduled: manual == nil}
		if _, err := settings.ProbeInterval(target.row().ProbeType); err != nil {
			if manual != nil {
				return summary, model.ErrMonitorConflict
			}
			continue
		}
		if target.scheduled && target.recentlySent(now, settings) {
			continue
		}
		probe, err := prepareAdtyModelProbe(target, channel, upstream, protocol, endpoint, key, timeout)
		if err != nil {
			if manual != nil {
				return summary, err
			}
			continue
		}
		batch = append(batch, probe)
	}
	if manual != nil {
		if err := model.PreflightAdtyModelProbes(db, settings.Version); err != nil {
			return summary, err
		}
	}
	results := make([]AdtyModelProbeResult, len(batch))
	for i, p := range batch {
		results[i] = AdtyModelProbeResult{GroupID: p.target.groupID, Model: p.target.modelName, Status: "skipped"}
	}
	if manual != nil && manual.runID != "" {
		journal := model.AdtyProbeJournal{Results: results, CheckedAt: now}
		// A superseded preflight may not recreate a journal already retired
		// by recovery on another node.
		raw, err := common.Marshal(journal)
		if err != nil {
			return summary, err
		}
		result := db.Model(&model.Option{}).Where("key = ?", model.ProbeJournalKey(manual.runID)).Update("value", string(raw))
		if result.Error != nil {
			return summary, result.Error
		}
		if result.RowsAffected != 1 {
			return summary, model.ErrMonitorConflict
		}
		for _, p := range batch {
			p.target.runID = manual.runID
		}
	}
	var eg errgroup.Group
	eg.SetLimit(adtyModelProbeConcurrency)
	for i, probe := range batch {
		eg.Go(func() error { return probe.run(ctx, &results[i]) })
	}
	err = eg.Wait()
	summary = summarizeProbeResults(results, time.Now().Unix())
	if pruneErr := model.PruneAdtyModelProbesBefore(summary.CheckedAt - adtyModelProbeRetentionSeconds); pruneErr != nil {
		common.SysError(common.LogText("prune model probes: %s", pruneErr.Error()))
	}
	return summary, err
}

func acquireAdtyModelProbeDistributedLock() (release func(), acquired bool) {
	if !common.RedisEnabled || common.RDB == nil {
		return func() {}, true
	}
	token := common.NodeName + ":" + common.GetUUID()
	ctx, cancel := common.RedisOpContext()
	ok, err := common.RDB.SetNX(ctx, adtyModelProbeDistributedLockKey, token, adtyModelProbeScheduledRunTimeout+30*time.Second).Result()
	cancel()
	if err != nil {
		common.SysError(common.LogText("adty model probe distributed lock failed: %s", err.Error()))
		return func() {}, false
	}
	if !ok {
		return func() {}, false
	}
	return func() {
		if !common.RedisEnabled || common.RDB == nil {
			return
		}
		relCtx, relCancel := common.RedisOpContext()
		defer relCancel()
		_ = common.RDB.Eval(relCtx, adtyModelProbeLockReleaseScript, []string{adtyModelProbeDistributedLockKey}, token).Err()
	}, true
}

func runScheduledAdtyModelProbes(parentCtx context.Context) {
	if !adtyModelProbeRunning.CompareAndSwap(false, true) {
		return
	}
	defer adtyModelProbeRunning.Store(false)

	releaseLock, acquired := acquireAdtyModelProbeDistributedLock()
	if !acquired {
		return
	}
	defer releaseLock()

	if parentCtx == nil {
		parentCtx = adtyBackgroundContext()
	}
	ctx, cancel := context.WithTimeout(parentCtx, adtyModelProbeScheduledRunTimeout)
	defer cancel()
	if _, err := runAdtyModelProbes(ctx, nil); err != nil && !errors.Is(err, model.ErrMonitorConflict) {
		if parentCtx.Err() != nil {
			return
		}
		common.SysError(common.LogText("adty model probe scheduled run failed: %s", err.Error()))
	}
}

// StartAdtyModelProbes starts the master-node periodic model connectivity probe loop.
func StartAdtyModelProbes() {
	if !common.IsMasterNode {
		return
	}
	adtyModelProbeOnce.Do(func() {
		ctx := adtyBackgroundContext()
		GoAdtySafe("model_probes", func() {
			startupTimer := time.NewTimer(adtyModelProbeStartupDelay)
			select {
			case <-ctx.Done():
				if !startupTimer.Stop() {
					select {
					case <-startupTimer.C:
					default:
					}
				}
				return
			case <-startupTimer.C:
			}

			runAdtyTaskStep("model_probes_startup", ctx, runScheduledAdtyModelProbes)

			ticker := time.NewTicker(adtyModelProbeSchedulerTick)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					runAdtyTaskStep("model_probes_tick", ctx, runScheduledAdtyModelProbes)
				}
			}
		})
	})
}

func isOpenAIReasoningModelName(lower string) bool {
	if idx := strings.LastIndex(lower, "/"); idx >= 0 {
		lower = lower[idx+1:]
	}
	for _, prefix := range []string{"o1", "o3", "o4"} {
		if lower == prefix || strings.HasPrefix(lower, prefix+"-") || strings.HasPrefix(lower, prefix+".") {
			return true
		}
	}
	return false
}

func inferAdtyPlatformFromModel(modelName string) string {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if lower == "" {
		return ""
	}
	switch {
	case strings.Contains(lower, "claude"):
		return "anthropic"
	case strings.Contains(lower, "gemini"),
		strings.Contains(lower, "imagen"),
		strings.Contains(lower, "veo"),
		strings.Contains(lower, "gemma"),
		strings.Contains(lower, "nano-banana"):
		return "gemini"
	case strings.Contains(lower, "deepseek"):
		return "deepseek"
	case strings.Contains(lower, "glm"), strings.Contains(lower, "智谱"),
		strings.Contains(lower, "cogview"),
		strings.Contains(lower, "cogvideo"),
		strings.Contains(lower, "zhipu"):
		return "zhipu"
	case strings.Contains(lower, "moonshot"),
		strings.Contains(lower, "kimi"):
		return "moonshot"
	case strings.Contains(lower, "grok"):
		return "xai"
	case strings.Contains(lower, "azure"):
		return "azure"
	case strings.Contains(lower, "gpt-"),
		strings.Contains(lower, "gpt4"),
		strings.Contains(lower, "chatgpt"),
		strings.Contains(lower, "dall-e"),
		strings.Contains(lower, "text-embedding"),
		strings.Contains(lower, "whisper"),
		strings.Contains(lower, "tts-"),
		strings.Contains(lower, "sora"),
		strings.Contains(lower, "codex"),
		strings.Contains(lower, "openai"),
		isOpenAIReasoningModelName(lower):
		return "openai"
	default:
		return ""
	}
}

func inferAdtyPlatformFromChannelType(channelType int) string {
	switch channelType {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeCodex:
		return "openai"
	case constant.ChannelTypeAnthropic:
		return "anthropic"
	case constant.ChannelTypeGemini, constant.ChannelTypeVertexAi:
		return "gemini"
	case constant.ChannelTypeZhipu:
		return "zhipu"
	case constant.ChannelTypeDeepSeek:
		return "deepseek"
	case constant.ChannelTypeMoonshot:
		return "moonshot"
	case constant.ChannelTypeXai:
		return "xai"
	case constant.ChannelTypeAzure:
		return "azure"
	default:
		return ""
	}
}

func lookupAdtyGroupChannelType(groupKey, modelName string) (int, error) {
	if model.DB == nil || groupKey == "" {
		return 0, nil
	}
	hasChannelTable, err := model.AdtyTableExists(model.DB, &model.Channel{})
	if err != nil {
		return 0, err
	}
	if !hasChannelTable {
		return 0, nil
	}
	groupCol := model.AdtyGroupColumn()
	if groupCol == "" {
		groupCol = `"group"`
	}
	hasAbilityTable, err := model.AdtyTableExists(model.DB, &model.Ability{})
	if err != nil {
		return 0, err
	}
	if hasAbilityTable {
		var channelType int
		if modelName != "" {
			res := model.DB.Table("abilities").
				Select("channels.type").
				Joins("JOIN channels ON channels.id = abilities.channel_id").
				Where("abilities.enabled = ? AND abilities."+groupCol+" = ? AND abilities.model = ? AND channels.status = ? AND channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL",
					true, groupKey, modelName, common.ChannelStatusEnabled, []model.ChannelSource{model.ChannelSourceOfficialPool, model.ChannelSourceUpstreamRelay}).
				Order("CASE channels.channel_source WHEN 'official_pool' THEN 0 WHEN 'upstream_relay' THEN 1 ELSE 2 END ASC, channels.supply_cost_multiplier ASC, channels.id ASC").
				Limit(1).
				Scan(&channelType)
			if res.Error != nil {
				return 0, res.Error
			}
			if res.RowsAffected > 0 && channelType > 0 {
				return channelType, nil
			}
		}
		res := model.DB.Table("abilities").
			Select("channels.type").
			Joins("JOIN channels ON channels.id = abilities.channel_id").
			Where("abilities.enabled = ? AND abilities."+groupCol+" = ? AND channels.status = ? AND channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL",
				true, groupKey, common.ChannelStatusEnabled, []model.ChannelSource{model.ChannelSourceOfficialPool, model.ChannelSourceUpstreamRelay}).
			Order("CASE channels.channel_source WHEN 'official_pool' THEN 0 WHEN 'upstream_relay' THEN 1 ELSE 2 END ASC, channels.supply_cost_multiplier ASC, channels.id ASC").
			Limit(1).
			Scan(&channelType)
		if res.Error != nil {
			return 0, res.Error
		}
		if res.RowsAffected > 0 && channelType > 0 {
			return channelType, nil
		}
	}
	return 0, nil
}

// ResolveAdtyGroupPlatform resolves a group's public platform family from explicit
// configuration, probe model name, or channel type without exposing internal channels.
func ResolveAdtyGroupPlatform(group console_setting.UptimeKumaGroup, probeModel string) string {
	if p := strings.ToLower(strings.TrimSpace(group.Platform)); p != "" {
		return p
	}
	if strings.TrimSpace(probeModel) == "" {
		probeModel = group.EffectiveProbeModel()
	}
	if p := inferAdtyPlatformFromModel(probeModel); p != "" {
		return p
	}
	chType, err := lookupAdtyGroupChannelType(effectiveProbeGroupKey(group), probeModel)
	if err != nil {
		common.SysError(common.LogText("lookup group %s channel type failed: %s", effectiveProbeGroupKey(group), err.Error()))
	} else if chType > 0 {
		if p := inferAdtyPlatformFromChannelType(chType); p != "" {
			return p
		}
	}
	if inferAdtyPlatformFromModel(group.CategoryName) == "zhipu" {
		return "zhipu"
	}
	return "other"
}
