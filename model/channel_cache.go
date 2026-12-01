package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

// channelCacheSnapshot is an immutable point-in-time snapshot of all channels and
// routing indices. Writers build a fresh snapshot under channelSyncLock and publish
// it via channelCacheSnap.Store; hot-path readers perform a single lock-free atomic
// load and shallow-copy only the top-level Channel header when returning to callers.
type channelCacheSnapshot struct {
	invalid                      bool
	group2model2channels         map[string]map[string][]int // enabled channels
	channelsIDM                  map[int]*Channel            // all channels including disabled
	channel2advancedCustomConfig map[int]*dto.AdvancedCustomConfig
}

const channelsReloadRedisChannel = "adty:channels:reload"

var (
	channelCacheSnap       atomic.Pointer[channelCacheSnapshot]
	channelSyncLock        sync.Mutex
	channelCacheGeneration uint64
	channelCacheNodeID     = common.GetRandomString(16)
)

func publishChannelCacheReload() {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	if err := common.RDB.Publish(ctx, common.RedisPubSubTopic(channelsReloadRedisChannel), channelCacheNodeID).Err(); err != nil {
		common.SysError(common.LogText("failed to publish channel cache reload event: %s", err.Error()))
	}
}

func listenChannelCacheReloadPubSub(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			common.SysError(common.LogText("channel cache reload pubsub listener panicked: %v", r))
		}
	}()
	for {
		if ctx.Err() != nil || !common.RedisEnabled || common.RDB == nil {
			return
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysError(common.LogText("channel cache reload pubsub handler panicked: %v", r))
				}
			}()
			pubsub := common.RDB.Subscribe(ctx, common.RedisPubSubTopic(channelsReloadRedisChannel))
			defer func() {
				_ = pubsub.Close()
			}()
			ch := pubsub.Channel()
			for {
				select {
				case <-ctx.Done():
					return
				case msg, ok := <-ch:
					if !ok {
						return
					}
					if msg != nil && msg.Payload == channelCacheNodeID {
						continue
					}
					common.SysLog(common.LogText("received remote channel reload notification; reloading channels"))
					syncChannelCacheOnce()
				}
			}
		}()
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func loadChannelCacheSnapshot() *channelCacheSnapshot {
	return channelCacheSnap.Load()
}

// RefreshChannelCache follows a committed configuration change. Until a new
// snapshot is published, readers use the database instead of revoked routes.
func RefreshChannelCache() error {
	channelSyncLock.Lock()
	prev := channelCacheSnap.Load()
	next := &channelCacheSnapshot{invalid: true}
	if prev != nil {
		next.group2model2channels = prev.group2model2channels
		next.channelsIDM = prev.channelsIDM
		next.channel2advancedCustomConfig = prev.channel2advancedCustomConfig
	}
	channelCacheSnap.Store(next)
	channelCacheGeneration++
	channelSyncLock.Unlock()
	if err := InitChannelCache(); err != nil {
		// These views must also lose the old configuration when reload fails.
		InvalidatePricingCache()
		rebuildTaskAliasView()
		publishChannelCacheReload()
		return err
	}
	publishChannelCacheReload()
	return nil
}

// InitChannelCache also serves periodic synchronization: a failed query leaves
// an otherwise valid snapshot available. It never clears a pending invalidation.
func InitChannelCache() error {
	if !common.MemoryCacheEnabled {
		InvalidatePricingCache()
		rebuildTaskAliasView()
		return nil
	}
	channelSyncLock.Lock()
	generation := channelCacheGeneration
	channelSyncLock.Unlock()
	newChannelId2channel := make(map[int]*Channel)
	newChannel2advancedCustomConfig := make(map[int]*dto.AdvancedCustomConfig)
	var channels []*Channel
	if err := DB.Find(&channels).Error; err != nil {
		common.SysError(common.LogText("failed to sync channels: %s", err.Error()))
		return err
	}
	for _, channel := range channels {
		newChannelId2channel[channel.Id] = channel
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
				newChannel2advancedCustomConfig[channel.Id] = config
			}
		}
	}
	newGroup2model2channels := make(map[string]map[string][]int)
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled {
			continue // skip disabled channels
		}
		for _, group := range channel.GetGroups() {
			group = strings.TrimSpace(group)
			if group == "" {
				continue
			}
			if newGroup2model2channels[group] == nil {
				newGroup2model2channels[group] = make(map[string][]int)
			}
			models := channel.GetModels()
			for _, model := range models {
				if _, ok := newGroup2model2channels[group][model]; !ok {
					newGroup2model2channels[group][model] = make([]int, 0)
				}
				newGroup2model2channels[group][model] = append(newGroup2model2channels[group][model], channel.Id)
			}
		}
	}

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				return newChannelId2channel[channels[i]].GetPriority() > newChannelId2channel[channels[j]].GetPriority()
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	channelSyncLock.Lock()
	if generation != channelCacheGeneration {
		channelSyncLock.Unlock()
		return errors.New("channel cache changed during reload")
	}
	prevSnap := channelCacheSnap.Load()
	var prevIDM map[int]*Channel
	if prevSnap != nil {
		prevIDM = prevSnap.channelsIDM
	}
	for i, channel := range newChannelId2channel {
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = channel.GetKeys()
			if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				if oldChannel, ok := prevIDM[i]; ok {
					// 存在旧的渠道，如果是多key且轮询，保留轮询索引信息
					if oldChannel.ChannelInfo.IsMultiKey && oldChannel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
						channel.ChannelInfo.MultiKeyPollingIndex = oldChannel.ChannelInfo.MultiKeyPollingIndex
					}
				}
			}
		}
	}
	channelCacheSnap.Store(&channelCacheSnapshot{
		invalid:                      false,
		group2model2channels:         newGroup2model2channels,
		channelsIDM:                  newChannelId2channel,
		channel2advancedCustomConfig: newChannel2advancedCustomConfig,
	})
	channelSyncLock.Unlock()
	InvalidatePricingCache()
	rebuildTaskAliasView()
	common.SysLog(common.LogText("channels synced from database"))
	return nil
}

func SyncChannelCache(frequency int) {
	SyncChannelCacheWithContext(context.Background(), frequency)
}

func SyncChannelCacheWithContext(ctx context.Context, frequency int) {
	if ctx == nil {
		ctx = context.Background()
	}
	if frequency < 1 {
		frequency = 60
	}
	var pubsubWG sync.WaitGroup
	if common.RedisEnabled && common.RDB != nil {
		pubsubWG.Go(func() {
			listenChannelCacheReloadPubSub(ctx)
		})
	}
	defer pubsubWG.Wait()
	ticker := time.NewTicker(time.Duration(frequency) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			syncChannelCacheOnce()
		}
	}
}

func syncChannelCacheOnce() {
	defer func() {
		if recovered := recover(); recovered != nil {
			common.SysError(common.LogText("syncing channels panicked: %v", recovered))
		}
	}()
	common.SysLog(common.LogText("syncing channels from database"))
	InitChannelCache()
}

// ChannelSelectOptions customizes channel selection for normal routing and
// failover retries.
type ChannelSelectOptions struct {
	Retry           int
	Filters         []dto.ChannelFilter
	ExcludeIDs      map[int]struct{}
	CoolingIDs      map[int]struct{}
	PreferMaxWeight bool
}

func GetRandomSatisfiedChannel(
	group string,
	model string,
	retry int,
	filters []dto.ChannelFilter,
) (*Channel, error) {
	return SelectSatisfiedChannel(group, model, ChannelSelectOptions{
		Retry:   retry,
		Filters: filters,
	})
}

func SelectSatisfiedChannel(
	group string,
	model string,
	opts ChannelSelectOptions,
) (*Channel, error) {
	// if memory cache is disabled, get channel directly from database
	if !common.MemoryCacheEnabled {
		return SelectChannelFromDB(group, model, opts)
	}

	normalizedModel := ratio_setting.RoutingMatchModelName(model)

	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		return SelectChannelFromDB(group, model, opts)
	}
	if snap == nil {
		return nil, nil
	}

	// First, try to find channels with the exact model name.
	channels, _ := filterCandidateIDsFromMap(snap.channelsIDM, snap.group2model2channels[group][model], model, opts.Filters)

	// If no channels found, try to find channels with the normalized model name.
	if len(channels) == 0 && normalizedModel != "" && normalizedModel != model {
		channels, _ = filterCandidateIDsFromMap(snap.channelsIDM, snap.group2model2channels[group][normalizedModel], model, opts.Filters)
	}

	if len(channels) == 0 {
		return nil, nil
	}

	// Hard-exclude channels that have already failed within this request.
	if len(opts.ExcludeIDs) > 0 {
		remaining := make([]int, 0, len(channels))
		for _, channelID := range channels {
			if _, excluded := opts.ExcludeIDs[channelID]; !excluded {
				remaining = append(remaining, channelID)
			}
		}
		channels = remaining
		if len(channels) == 0 {
			return nil, nil
		}
	}

	// Soft-exclude channels currently in short-term failure cooldown; fall back
	// to all remaining candidates when every non-excluded channel is cooling.
	if len(opts.CoolingIDs) > 0 && len(channels) > 1 {
		healthy := make([]int, 0, len(channels))
		for _, channelID := range channels {
			if _, cooling := opts.CoolingIDs[channelID]; !cooling {
				healthy = append(healthy, channelID)
			}
		}
		if len(healthy) > 0 {
			channels = healthy
		}
	}

	if len(channels) == 1 {
		if channel, ok := snap.channelsIDM[channels[0]]; ok {
			return shallowCopyChannel(channel), nil
		}
		return nil, fmt.Errorf("database consistency error: channel #%d does not exist, please contact the administrator", channels[0])
	}

	// channels is already sorted by descending priority inside InitChannelCache,
	// so select the target priority tier (clamped to the lowest tier) in one
	// linear scan with zero map or slice allocations.
	// During failover (PreferMaxWeight or ExcludeIDs present), always drain the
	// highest available priority tier first before falling down to lower tiers.
	targetTier := max(opts.Retry, 0)
	if opts.PreferMaxWeight || len(opts.ExcludeIDs) > 0 {
		targetTier = 0
	}
	tierIndex := 0
	tierStart := 0
	tierEnd := 0
	var tierPriority int64
	sumWeight := 0
	for i, channelId := range channels {
		channel, ok := snap.channelsIDM[channelId]
		if !ok {
			return nil, fmt.Errorf("database consistency error: channel #%d does not exist, please contact the administrator", channelId)
		}
		priority := channel.GetPriority()
		if i == 0 {
			tierPriority = priority
			tierStart = 0
			tierEnd = 1
			sumWeight = channel.GetWeight()
			continue
		}
		if priority == tierPriority {
			tierEnd = i + 1
			sumWeight += channel.GetWeight()
			continue
		}
		if tierIndex == targetTier {
			break
		}
		tierIndex++
		tierPriority = priority
		tierStart = i
		tierEnd = i + 1
		sumWeight = channel.GetWeight()
	}

	tierCount := tierEnd - tierStart
	if tierCount <= 0 {
		return nil, fmt.Errorf("no channel found, group: %s, model: %s, priority: %d", group, model, tierPriority)
	}
	if tierCount == 1 {
		return shallowCopyChannel(snap.channelsIDM[channels[tierStart]]), nil
	}

	// Strategy A failover: pick the highest-weight channel in the selected tier
	// (breaking equal max-weight ties uniformly at random).
	if opts.PreferMaxWeight {
		maxWeight := -1
		topChannels := make([]*Channel, 0, tierCount)
		for _, channelId := range channels[tierStart:tierEnd] {
			channel := snap.channelsIDM[channelId]
			w := channel.GetWeight()
			if w > maxWeight {
				maxWeight = w
				topChannels = append(topChannels[:0], channel)
			} else if w == maxWeight {
				topChannels = append(topChannels, channel)
			}
		}
		if len(topChannels) == 0 {
			return nil, errors.New("channel not found")
		}
		if len(topChannels) == 1 {
			return shallowCopyChannel(topChannels[0]), nil
		}
		return shallowCopyChannel(topChannels[rand.Intn(len(topChannels))]), nil
	}

	// smoothing factor and adjustment
	smoothingFactor := 1
	smoothingAdjustment := 0

	if sumWeight == 0 {
		// when all channels have weight 0, set sumWeight to the number of channels and set smoothing adjustment to 100
		// each channel's effective weight = 100
		sumWeight = tierCount * 100
		smoothingAdjustment = 100
	} else if sumWeight/tierCount < 10 {
		// when the average weight is less than 10, set smoothing factor to 100
		smoothingFactor = 100
	}

	// Calculate the total weight of all channels in the selected priority tier
	totalWeight := sumWeight * smoothingFactor

	// Generate a random value in the range [0, totalWeight)
	randomWeight := rand.Intn(totalWeight)

	// Find a channel based on its weight
	for _, channelId := range channels[tierStart:tierEnd] {
		channel := snap.channelsIDM[channelId]
		randomWeight -= channel.GetWeight()*smoothingFactor + smoothingAdjustment
		if randomWeight < 0 {
			return shallowCopyChannel(channel), nil
		}
	}
	// return null if no channel is not found
	return nil, errors.New("channel not found")
}

// shallowCopyChannel copies only the top-level Channel struct header; its Keys slice
// and ChannelInfo maps point into the immutable published snapshot and are never
// mutated in place on hot read paths.
func shallowCopyChannel(src *Channel) *Channel {
	if src == nil {
		return nil
	}
	copied := *src
	return &copied
}

// CacheGetChannel returns a lock-free shallow copy of the immutable cached channel.
func CacheGetChannel(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		return GetChannelById(id, true)
	}
	if snap == nil {
		return GetChannelById(id, true)
	}
	c, ok := snap.channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("channel #%d no longer exists: %w", id, gorm.ErrRecordNotFound)
	}
	return shallowCopyChannel(c), nil
}

// CacheGetChannelClone returns a deep clone of the cached channel for callers that
// intend to mutate ChannelInfo maps or Keys slice locally.
func CacheGetChannelClone(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		return GetChannelById(id, true)
	}
	if snap == nil {
		return GetChannelById(id, true)
	}
	c, ok := snap.channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("channel #%d no longer exists: %w", id, gorm.ErrRecordNotFound)
	}
	return cloneChannelForCache(c), nil
}

// cacheGetChannelInfo returns a cloned ChannelInfo snapshot so callers never
// hold pointers into shared cache maps.
func cacheGetChannelInfo(id int) (ChannelInfo, bool, error) {
	if !common.MemoryCacheEnabled {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return ChannelInfo{}, false, err
		}
		return cloneChannelInfo(channel.ChannelInfo), false, nil
	}
	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return ChannelInfo{}, false, err
		}
		return cloneChannelInfo(channel.ChannelInfo), false, nil
	}
	if snap == nil {
		return ChannelInfo{}, false, fmt.Errorf("channel #%d no longer exists", id)
	}
	c, ok := snap.channelsIDM[id]
	if !ok {
		return ChannelInfo{}, false, fmt.Errorf("channel #%d no longer exists", id)
	}
	return cloneChannelInfo(c.ChannelInfo), true, nil
}

func cloneChannelInfo(src ChannelInfo) ChannelInfo {
	copied := src
	if src.MultiKeyStatusList != nil {
		copied.MultiKeyStatusList = maps.Clone(src.MultiKeyStatusList)
	}
	if src.MultiKeyDisabledReason != nil {
		copied.MultiKeyDisabledReason = maps.Clone(src.MultiKeyDisabledReason)
	}
	if src.MultiKeyDisabledTime != nil {
		copied.MultiKeyDisabledTime = maps.Clone(src.MultiKeyDisabledTime)
	}
	return copied
}

func cloneChannelForCache(src *Channel) *Channel {
	if src == nil {
		return nil
	}
	copied := *src
	copied.ChannelInfo = cloneChannelInfo(src.ChannelInfo)
	if src.Keys != nil {
		copied.Keys = append([]string(nil), src.Keys...)
	}
	return &copied
}

func CacheUpdateChannelStatus(id int, status int) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	channelCacheGeneration++
	prev := channelCacheSnap.Load()
	if prev == nil {
		channelSyncLock.Unlock()
		publishChannelCacheReload()
		return
	}
	nextIDM := maps.Clone(prev.channelsIDM)
	if channel, ok := nextIDM[id]; ok && channel != nil {
		cloned := cloneChannelForCache(channel)
		cloned.Status = status
		nextIDM[id] = cloned
	}
	nextG2M := prev.group2model2channels
	if status != common.ChannelStatusEnabled && len(prev.group2model2channels) > 0 {
		nextG2M = make(map[string]map[string][]int, len(prev.group2model2channels))
		for group, model2channels := range prev.group2model2channels {
			var nextModels map[string][]int
			for modelName, channels := range model2channels {
				idx := -1
				for i, channelId := range channels {
					if channelId == id {
						idx = i
						break
					}
				}
				if idx >= 0 {
					if nextModels == nil {
						nextModels = maps.Clone(model2channels)
					}
					next := make([]int, 0, len(channels)-1)
					next = append(next, channels[:idx]...)
					next = append(next, channels[idx+1:]...)
					nextModels[modelName] = next
				}
			}
			if nextModels != nil {
				nextG2M[group] = nextModels
			} else {
				nextG2M[group] = model2channels
			}
		}
	}
	channelCacheSnap.Store(&channelCacheSnapshot{
		invalid:                      prev.invalid,
		group2model2channels:         nextG2M,
		channelsIDM:                  nextIDM,
		channel2advancedCustomConfig: prev.channel2advancedCustomConfig,
	})
	channelSyncLock.Unlock()
	publishChannelCacheReload()
}

func CacheUpdateChannel(channel *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	if channel == nil {
		channelSyncLock.Unlock()
		return
	}
	channel = cloneChannelForCache(channel)
	channelCacheGeneration++

	prev := channelCacheSnap.Load()
	var nextIDM map[int]*Channel
	var nextAdv map[int]*dto.AdvancedCustomConfig
	var nextG2M map[string]map[string][]int
	invalid := false
	if prev != nil {
		invalid = prev.invalid
		nextG2M = prev.group2model2channels
		nextIDM = maps.Clone(prev.channelsIDM)
		nextAdv = maps.Clone(prev.channel2advancedCustomConfig)
	}
	if nextIDM == nil {
		nextIDM = make(map[int]*Channel)
	}
	if oldChannel, ok := nextIDM[channel.Id]; ok {
		logger.LogDebug(nil, "CacheUpdateChannel before: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, oldChannel.ChannelInfo.MultiKeyPollingIndex)
	}
	nextIDM[channel.Id] = channel
	if nextAdv == nil {
		nextAdv = make(map[int]*dto.AdvancedCustomConfig)
	}
	delete(nextAdv, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			nextAdv[channel.Id] = config
		}
	}
	channelCacheSnap.Store(&channelCacheSnapshot{
		invalid:                      invalid,
		group2model2channels:         nextG2M,
		channelsIDM:                  nextIDM,
		channel2advancedCustomConfig: nextAdv,
	})
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	channelSyncLock.Unlock()
	InvalidatePricingCache()
	publishChannelCacheReload()
}
