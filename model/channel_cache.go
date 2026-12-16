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
	assignedModels               map[string]map[string]bool  // also includes temporarily disabled channels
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
	assigned := make(map[string]map[string]bool)
	for _, channel := range channels {
		models := channel.GetModels()
		for _, group := range channel.GetGroups() {
			if assigned[group] == nil {
				assigned[group] = make(map[string]bool)
			}
			for _, name := range models {
				assigned[group][strings.TrimSpace(name)] = true
			}
			if channel.Status != common.ChannelStatusEnabled || channel.ValidateRoutingConfiguration() != nil {
				continue
			}
			if newGroup2model2channels[group] == nil {
				newGroup2model2channels[group] = make(map[string][]int)
			}
			for _, model := range models {
				if _, ok := newGroup2model2channels[group][model]; !ok {
					newGroup2model2channels[group][model] = make([]int, 0)
				}
				newGroup2model2channels[group][model] = append(newGroup2model2channels[group][model], channel.Id)
			}
		}
	}

	// Keep the cache index in the same deterministic order as the routing
	// contract. Equal-cost candidates are randomized later once per request.
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				left := newChannelId2channel[channels[i]]
				right := newChannelId2channel[channels[j]]
				leftValid := left.ValidateRoutingConfiguration() == nil
				rightValid := right.ValidateRoutingConfiguration() == nil
				if leftValid != rightValid {
					return leftValid
				}
				if leftValid {
					leftSource, rightSource := channelSourceOrder(left.ChannelSource), channelSourceOrder(right.ChannelSource)
					if leftSource != rightSource {
						return leftSource < rightSource
					}
					if *left.SupplyCostMultiplier != *right.SupplyCostMultiplier {
						return *left.SupplyCostMultiplier < *right.SupplyCostMultiplier
					}
				}
				return left.Id < right.Id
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
		assignedModels:               assigned,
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

// ChannelSelectOptions contains request filters and temporary exclusions for
// one candidate lookup. Cost routing itself is always applied by the selector.
type ChannelSelectOptions struct {
	Filters    []dto.ChannelFilter
	ExcludeIDs map[int]struct{}
	CoolingIDs map[int]struct{}
}

func GetRandomSatisfiedChannel(group string, modelName string, _ int, filters []dto.ChannelFilter) (*Channel, error) {
	return SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{Filters: filters})
}

// SelectSatisfiedChannels returns the request's eligible channels in routing
// order. Equal source and cost values are randomized once in this returned
// slice; a caller that needs retries should retain this slice for the request.
func SelectSatisfiedChannels(group string, modelName string, filters []dto.ChannelFilter) ([]*Channel, error) {
	if !common.MemoryCacheEnabled {
		return SelectSatisfiedChannelsFromDB(group, modelName, filters)
	}
	snap := loadChannelCacheSnapshot()
	if snap != nil && snap.invalid {
		return SelectSatisfiedChannelsFromDB(group, modelName, filters)
	}
	if snap == nil {
		return nil, nil
	}

	modelNames := []string{modelName}
	if normalizedModel := ratio_setting.RoutingMatchModelName(modelName); normalizedModel != "" && normalizedModel != modelName {
		modelNames = append(modelNames, normalizedModel)
	}
	for _, candidateModel := range modelNames {
		ids := snap.group2model2channels[group][candidateModel]
		eligible := make([]*Channel, 0, len(ids))
		for _, channelID := range ids {
			channel := snap.channelsIDM[channelID]
			if channel == nil || channel.Status != common.ChannelStatusEnabled || channel.ValidateRoutingConfiguration() != nil {
				continue
			}
			if ok, _ := ChannelSatisfiesFilters(channel, modelName, filters); !ok {
				continue
			}
			eligible = append(eligible, channel)
		}
		if len(eligible) > 0 {
			return orderChannelsBySupplyCost(eligible), nil
		}
	}
	return nil, nil
}

func SelectSatisfiedChannel(group string, modelName string, opts ChannelSelectOptions) (*Channel, error) {
	channels, err := SelectSatisfiedChannels(group, modelName, opts.Filters)
	if err != nil {
		return nil, err
	}
	return selectFirstAvailableChannel(channels, opts), nil
}

func selectFirstAvailableChannel(channels []*Channel, opts ChannelSelectOptions) *Channel {
	eligible := make([]*Channel, 0, len(channels))
	for _, channel := range channels {
		if _, excluded := opts.ExcludeIDs[channel.Id]; excluded {
			continue
		}
		eligible = append(eligible, channel)
	}
	if len(eligible) == 0 {
		return nil
	}

	if len(eligible) > 1 && len(opts.CoolingIDs) > 0 {
		healthy := make([]*Channel, 0, len(eligible))
		for _, channel := range eligible {
			if _, cooling := opts.CoolingIDs[channel.Id]; !cooling {
				healthy = append(healthy, channel)
			}
		}
		if len(healthy) > 0 {
			eligible = healthy
		}
	}
	return shallowCopyChannel(eligible[0])
}

func orderChannelsBySupplyCost(channels []*Channel) []*Channel {
	eligible := make([]*Channel, 0, len(channels))
	for _, channel := range channels {
		if channel != nil && channel.ValidateRoutingConfiguration() == nil {
			eligible = append(eligible, channel)
		}
	}
	sort.Slice(eligible, func(i, j int) bool {
		left, right := eligible[i], eligible[j]
		leftSource, rightSource := channelSourceOrder(left.ChannelSource), channelSourceOrder(right.ChannelSource)
		if leftSource != rightSource {
			return leftSource < rightSource
		}
		if *left.SupplyCostMultiplier != *right.SupplyCostMultiplier {
			return *left.SupplyCostMultiplier < *right.SupplyCostMultiplier
		}
		return left.Id < right.Id
	})

	for start := 0; start < len(eligible); {
		end := start + 1
		sourceOrder := channelSourceOrder(eligible[start].ChannelSource)
		cost := *eligible[start].SupplyCostMultiplier
		for end < len(eligible) && channelSourceOrder(eligible[end].ChannelSource) == sourceOrder && *eligible[end].SupplyCostMultiplier == cost {
			end++
		}
		rand.Shuffle(end-start, func(i, j int) {
			eligible[start+i], eligible[start+j] = eligible[start+j], eligible[start+i]
		})
		start = end
	}
	return eligible
}

func channelSourceOrder(source ChannelSource) int {
	switch source {
	case ChannelSourceOfficialPool:
		return 0
	case ChannelSourceUpstreamRelay:
		return 1
	default:
		return 2
	}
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
		assignedModels:               prev.assignedModels,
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
	var assigned map[string]map[string]bool
	invalid := false
	if prev != nil {
		invalid = prev.invalid
		nextG2M = prev.group2model2channels
		assigned = prev.assignedModels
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
		assignedModels:               assigned,
		group2model2channels:         nextG2M,
		channelsIDM:                  nextIDM,
		channel2advancedCustomConfig: nextAdv,
	})
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	channelSyncLock.Unlock()
	InvalidatePricingCache()
	publishChannelCacheReload()
}
