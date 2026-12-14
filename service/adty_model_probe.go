package service

import (
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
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
	adtyModelProbeMaxErrorBodyBytes   = 64 << 10
	adtyImageProbeMaxBodyBytes        = 16 << 20
)

var (
	adtyModelProbeOnce        sync.Once
	adtyModelProbeRunning     atomic.Bool
	adtyModelProbeLastRunUnix atomic.Int64

	adtyModelProbeDistributedLockKey = "adty:model_probes:run_lock"
	adtyModelProbeLockReleaseScript  = `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`

	adtyModelProbeGroupLastRunMu     sync.Mutex
	adtyModelProbeGroupLastRun       = make(map[string]int64)
	adtyModelProbeGroupLastRunSeedAt int64

	// ErrAdtyModelProbeAlreadyRunning is returned when a manual probe overlaps
	// an in-flight scheduled or manual probe run (B2-P2-07).
	ErrAdtyModelProbeAlreadyRunning = common.NewMessage("A model probe run is already in progress. Please retry shortly.")

	adtyMarkdownImageURLRegex = regexp.MustCompile(`(?i)!\[[^\]]*\]\(https?://[^)\s]+`)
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

// AdtyModelProbeRunSummary summarizes a completed probe batch.
type AdtyModelProbeRunSummary struct {
	Probed    int   `json:"probed"`
	Up        int   `json:"up"`
	Down      int   `json:"down"`
	CheckedAt int64 `json:"checked_at"`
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

func isAdtyNonChatModel(modelName string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	for _, kw := range []string{
		"dall-e", "gpt-image", "imagen", "flux", "ideogram", "midjourney", "mj_", "mj-",
		"stable-diffusion", "sdxl", "kolors", "recraft", "seedream",
		"whisper", "tts", "audio", "speech", "transcribe", "suno",
		"rerank", "moderation", "sora", "kling", "vidu", "veo", "runway", "luma", "hailuo", "jimeng", "video",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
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

func isAdtyMaxTokensParamMismatch(errMsg string) bool {
	lower := strings.ToLower(strings.TrimSpace(errMsg))
	return strings.Contains(lower, "max_completion_tokens") ||
		(strings.Contains(lower, "max_tokens") && strings.Contains(lower, "unsupported"))
}

type modelProbeGroup = console_setting.UptimeKumaGroup

func modelProbeEnabled() bool {
	return console_setting.GetConsoleSetting().UptimeKumaEnabled
}

func parseModelProbeGroups() []modelProbeGroup {
	return console_setting.ParseUptimeKumaGroups(console_setting.GetConsoleSetting().UptimeKumaGroups)
}

func effectiveProbeGroupKey(g modelProbeGroup) string {
	if id := strings.TrimSpace(g.GroupID); id != "" {
		return id
	}
	return strings.TrimSpace(g.CategoryName)
}

func adtyProbeTargetRunKey(groupKey, modelName string) string {
	return strings.TrimSpace(groupKey) + "\x00" + strings.TrimSpace(modelName)
}

func adtyProbeIntervalSecondsForGroup(g modelProbeGroup, modelName string) int64 {
	if IsAdtyImageProbe(g, modelName) {
		return int64(console_setting.GetImageProbeIntervalMinutes()) * 60
	}
	return int64(console_setting.GetModelProbeIntervalMinutes()) * 60
}

func seedAdtyModelProbeLastRunsFromDB(now int64) {
	adtyModelProbeGroupLastRunMu.Lock()
	if adtyModelProbeGroupLastRunSeedAt > 0 && now-adtyModelProbeGroupLastRunSeedAt < 60 {
		adtyModelProbeGroupLastRunMu.Unlock()
		return
	}
	adtyModelProbeGroupLastRunSeedAt = now
	adtyModelProbeGroupLastRunMu.Unlock()

	maxWindowSec := int64(console_setting.MaxImageProbeIntervalMinutes) * 60
	rows, err := model.ListAdtyModelProbesSince(now - maxWindowSec)
	if err != nil || len(rows) == 0 {
		return
	}

	adtyModelProbeGroupLastRunMu.Lock()
	defer adtyModelProbeGroupLastRunMu.Unlock()
	for _, row := range rows {
		k := adtyProbeTargetRunKey(strings.TrimSpace(row.GroupId), strings.TrimSpace(row.ModelName))
		if row.CheckedAt > adtyModelProbeGroupLastRun[k] {
			adtyModelProbeGroupLastRun[k] = row.CheckedAt
		}
	}
}

func getAdtyModelProbeGroupLastRun(groupKey, modelName string) int64 {
	adtyModelProbeGroupLastRunMu.Lock()
	defer adtyModelProbeGroupLastRunMu.Unlock()
	return adtyModelProbeGroupLastRun[adtyProbeTargetRunKey(groupKey, modelName)]
}

func setAdtyModelProbeGroupLastRun(groupKey, modelName string, checkedAt int64) {
	adtyModelProbeGroupLastRunMu.Lock()
	defer adtyModelProbeGroupLastRunMu.Unlock()
	k := adtyProbeTargetRunKey(groupKey, modelName)
	if checkedAt > adtyModelProbeGroupLastRun[k] {
		adtyModelProbeGroupLastRun[k] = checkedAt
	}
}

func hasConfiguredAdtyModelProbes() bool {
	if !modelProbeEnabled() {
		return false
	}
	for _, g := range parseModelProbeGroups() {
		if !g.IsEnabled() || g.EffectiveProbeModel() == "" {
			continue
		}
		if effectiveProbeGroupKey(g) != "" {
			return true
		}
	}
	return false
}

func hasDueAdtyModelProbes(now int64) bool {
	if !modelProbeEnabled() {
		return false
	}
	seedAdtyModelProbeLastRunsFromDB(now)
	for _, g := range parseModelProbeGroups() {
		if !g.IsEnabled() {
			continue
		}
		groupKey := effectiveProbeGroupKey(g)
		modelName := g.EffectiveProbeModel()
		if groupKey == "" || modelName == "" {
			continue
		}
		intervalSec := adtyProbeIntervalSecondsForGroup(g, modelName)
		lastRun := getAdtyModelProbeGroupLastRun(groupKey, modelName)
		if lastRun == 0 || now-lastRun >= intervalSec {
			return true
		}
	}
	return false
}

// RunAdtyModelProbesOnce executes connectivity probes for all enabled configured
// groups (each using its single primary probe model, optionally filtered to one
// filterGroupID), persists rows into adty_model_probes, and prunes records older
// than 25 hours. Manual triggers probe all matching groups regardless of interval.
func RunAdtyModelProbesOnce(ctx context.Context, filterGroupID string) (AdtyModelProbeRunSummary, error) {
	if !adtyModelProbeRunning.CompareAndSwap(false, true) {
		return AdtyModelProbeRunSummary{}, ErrAdtyModelProbeAlreadyRunning
	}
	defer adtyModelProbeRunning.Store(false)
	// GAP-P2-07: Reuse the global distributed lock on manual triggers too.
	releaseLock, acquired := acquireAdtyModelProbeDistributedLock()
	if !acquired {
		return AdtyModelProbeRunSummary{}, ErrAdtyModelProbeAlreadyRunning
	}
	defer releaseLock()
	return runAdtyModelProbes(ctx, filterGroupID, false)
}

func runAdtyModelProbes(ctx context.Context, filterGroupID string, scheduled bool) (AdtyModelProbeRunSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now().Unix()
	summary := AdtyModelProbeRunSummary{CheckedAt: now}

	if err := ValidateAdtyGroupProbeIdentity(AdtyGroupProbeIdentity, AdtyGroupProbeUserID, ""); err != nil {
		return summary, err
	}
	if model.DB == nil {
		return summary, nil
	}
	if scheduled {
		seedAdtyModelProbeLastRunsFromDB(now)
	}

	groups := parseModelProbeGroups()
	timeout := time.Duration(console_setting.GetModelProbeTimeoutSeconds()) * time.Second
	filterGroupID = strings.TrimSpace(filterGroupID)

	type probeTarget struct {
		groupID   string
		modelName string
		isImage   bool
	}
	byGroup, err := model.AdtyProbeModelsByGroup(model.DB.WithContext(ctx))
	if err != nil {
		return summary, err
	}
	targets := make([]probeTarget, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if !g.IsEnabled() {
			continue
		}
		groupKey := effectiveProbeGroupKey(g)
		modelName := g.EffectiveProbeModel()
		if groupKey == "" || modelName == "" {
			continue
		}
		if !slices.Contains(byGroup[groupKey], modelName) {
			continue
		}
		if filterGroupID != "" && groupKey != filterGroupID {
			continue
		}
		if _, dup := seen[groupKey]; dup {
			continue
		}
		seen[groupKey] = struct{}{}

		if scheduled {
			intervalSec := adtyProbeIntervalSecondsForGroup(g, modelName)
			lastRun := getAdtyModelProbeGroupLastRun(groupKey, modelName)
			if lastRun > 0 && now-lastRun < intervalSec {
				continue
			}
		}

		targets = append(targets, probeTarget{
			groupID:   groupKey,
			modelName: modelName,
			isImage:   IsAdtyImageProbe(g, modelName),
		})
	}

	if len(targets) == 0 {
		_ = model.PruneAdtyModelProbesBefore(now - adtyModelProbeRetentionSeconds)
		if filterGroupID == "" && !scheduled {
			adtyModelProbeLastRunUnix.Store(now)
		}
		return summary, nil
	}

	var (
		mu     sync.Mutex
		eg     errgroup.Group
		probed int
		up     int
		down   int
	)
	eg.SetLimit(adtyModelProbeConcurrency)

	for _, target := range targets {
		eg.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			var (
				status  int
				pingMs  float64
				message string
			)
			channel, upstreamModel, protocol, endpoint, key, err := resolveAdtyGroupProbeChannel(target.groupID, target.modelName)
			if err != nil {
				status = model.AdtyModelProbeStatusDown
				pingMs = 0
				if errors.Is(err, ErrAdtyTranslationSelf) {
					message = "upstream endpoint blocked"
				} else {
					message = "no enabled channel for group/model"
				}
			} else if idErr := ValidateAdtyGroupProbeIdentity(AdtyGroupProbeIdentity, AdtyGroupProbeUserID, key); idErr != nil {
				status = model.AdtyModelProbeStatusDown
				pingMs = 0
				message = "probe identity rejected"
			} else if target.isImage {
				status, pingMs, message = dispatchAdtyImageProbeCtx(ctx, channel, upstreamModel, protocol, endpoint, key, timeout)
			} else {
				status, pingMs, message = dispatchAdtyModelProbeCtx(ctx, channel, upstreamModel, protocol, endpoint, key, timeout)
			}

			// Do not pollute model availability history with synthetic Down rows when
			// the parent probe context was canceled (e.g., server shutdown).
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			// GAP-P2-07: Re-verify group still owns this model right before writing
			// probe history so concurrent group/model removals do not leave stale rows.
			if liveByGroup, reErr := model.AdtyProbeModelsByGroup(model.DB.WithContext(ctx)); reErr == nil && !slices.Contains(liveByGroup[target.groupID], target.modelName) {
				return nil
			}

			checkedAt := time.Now().Unix()
			setAdtyModelProbeGroupLastRun(target.groupID, target.modelName, checkedAt)
			row := &model.AdtyModelProbe{
				GroupId:   target.groupID,
				ModelName: target.modelName,
				Status:    status,
				PingMs:    math.Round(pingMs*100) / 100,
				Message:   message,
				CheckedAt: checkedAt,
			}
			if insertErr := model.InsertAdtyModelProbe(row); insertErr != nil {
				common.SysError(common.LogText("adty model probe insert (%s/%s): %s", target.groupID, target.modelName, insertErr.Error()))
			}

			mu.Lock()
			probed++
			if status == model.AdtyModelProbeStatusUp {
				up++
			} else {
				down++
			}
			mu.Unlock()
			return nil
		})
	}
	_ = eg.Wait()

	finishedAt := time.Now().Unix()
	_ = model.PruneAdtyModelProbesBefore(finishedAt - adtyModelProbeRetentionSeconds)
	if filterGroupID == "" {
		adtyModelProbeLastRunUnix.Store(finishedAt)
	}

	summary.Probed = probed
	summary.Up = up
	summary.Down = down
	summary.CheckedAt = finishedAt
	return summary, nil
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

	// Refresh shared probe timestamps after acquiring the distributed lock so
	// another master that just completed a run suppresses a duplicate sweep.
	if common.RedisEnabled && common.RDB != nil {
		adtyModelProbeGroupLastRunMu.Lock()
		adtyModelProbeGroupLastRunSeedAt = 0
		adtyModelProbeGroupLastRunMu.Unlock()
		if !hasDueAdtyModelProbes(time.Now().Unix()) {
			return
		}
	}

	if parentCtx == nil {
		parentCtx = adtyBackgroundContext()
	}
	ctx, cancel := context.WithTimeout(parentCtx, adtyModelProbeScheduledRunTimeout)
	defer cancel()
	if _, err := runAdtyModelProbes(ctx, "", true); err != nil {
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

			runAdtyTaskStep("model_probes_startup", ctx, func(stepCtx context.Context) {
				now := time.Now().Unix()
				if hasConfiguredAdtyModelProbes() {
					seedAdtyModelProbeLastRunsFromDB(now)
					if latest, err := model.LatestAdtyModelProbeCheckedAt(); err == nil && latest > 0 {
						adtyModelProbeLastRunUnix.Store(latest)
					}
					if hasDueAdtyModelProbes(now) {
						runScheduledAdtyModelProbes(stepCtx)
					}
				}
			})

			ticker := time.NewTicker(adtyModelProbeSchedulerTick)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					runAdtyTaskStep("model_probes_tick", ctx, func(stepCtx context.Context) {
						if !hasConfiguredAdtyModelProbes() {
							return
						}
						if hasDueAdtyModelProbes(time.Now().Unix()) {
							runScheduledAdtyModelProbes(stepCtx)
						}
					})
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
