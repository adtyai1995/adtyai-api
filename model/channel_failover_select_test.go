package model

import (
	"sort"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failoverChannelSpec struct {
	id       int
	priority int64
	weight   uint
}

func makeFailoverTestChannels(group, modelName string, specs []failoverChannelSpec) []*Channel {
	channels := make([]*Channel, 0, len(specs))
	for _, spec := range specs {
		p := spec.priority
		w := spec.weight
		channels = append(channels, &Channel{
			Id:       spec.id,
			Name:     modelName,
			Key:      "sk-test",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: &p,
			Weight:   &w,
		})
	}
	return channels
}

func setupFailoverChannelCache(t *testing.T, group, modelName string, specs []failoverChannelSpec) {
	t.Helper()
	oldMem := common.MemoryCacheEnabled
	oldSnap := channelCacheSnap.Load()
	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldMem
		channelCacheSnap.Store(oldSnap)
	})
	common.MemoryCacheEnabled = true

	channels := makeFailoverTestChannels(group, modelName, specs)
	channelsIDM := make(map[int]*Channel, len(channels))
	ids := make([]int, 0, len(channels))
	for _, ch := range channels {
		channelsIDM[ch.Id] = ch
		ids = append(ids, ch.Id)
	}
	// 与 InitChannelCache 一致：按优先级降序排列。
	sort.SliceStable(ids, func(i, j int) bool {
		return channelsIDM[ids[i]].GetPriority() > channelsIDM[ids[j]].GetPriority()
	})

	channelCacheSnap.Store(&channelCacheSnapshot{
		group2model2channels: map[string]map[string][]int{
			group: {modelName: ids},
		},
		channelsIDM: channelsIDM,
	})
}

func setupFailoverChannelDB(t *testing.T, group, modelName string, specs []failoverChannelSpec) {
	t.Helper()
	db := setupDataLayerTestDB(t, &Channel{}, &Ability{})
	channels := makeFailoverTestChannels(group, modelName, specs)
	for _, ch := range channels {
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
}

func runWithBothSelectBackends(t *testing.T, group, modelName string, specs []failoverChannelSpec, fn func(t *testing.T)) {
	t.Helper()
	t.Run("memory_cache", func(t *testing.T) {
		setupFailoverChannelCache(t, group, modelName, specs)
		fn(t)
	})
	t.Run("database", func(t *testing.T) {
		setupFailoverChannelDB(t, group, modelName, specs)
		fn(t)
	})
}

func TestSelectSatisfiedChannel_FailoverPreferMaxWeightDrainsPriorityTier(t *testing.T) {
	const (
		group     = "default"
		modelName = "gpt-5"
	)
	specs := []failoverChannelSpec{
		{id: 1, priority: 10, weight: 100},
		{id: 2, priority: 10, weight: 80},
		{id: 3, priority: 10, weight: 40},
		{id: 4, priority: 5, weight: 200},
	}

	runWithBothSelectBackends(t, group, modelName, specs, func(t *testing.T) {
		// 排除 #1 且开启策略 A：必须先排空 p10 并确定性选中权重最大的 #2（即使 Retry > 0 也不提前降级到 p5）。
		for i := 0; i < 20; i++ {
			ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
				Retry:           1,
				ExcludeIDs:      map[int]struct{}{1: {}},
				PreferMaxWeight: true,
			})
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 2, ch.Id)
		}

		// 排除 #1, #2：p10 仅剩 #3，仍先排空 p10 选出 #3。
		for i := 0; i < 10; i++ {
			ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
				Retry:           2,
				ExcludeIDs:      map[int]struct{}{1: {}, 2: {}},
				PreferMaxWeight: true,
			})
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 3, ch.Id)
		}

		// 排除 #1, #2, #3：p10 已排空，降级到 p5 选出 #4。
		ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
			Retry:           3,
			ExcludeIDs:      map[int]struct{}{1: {}, 2: {}, 3: {}},
			PreferMaxWeight: true,
		})
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 4, ch.Id)

		// 全部排除时返回 nil, nil。
		ch, err = SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
			Retry:           4,
			ExcludeIDs:      map[int]struct{}{1: {}, 2: {}, 3: {}, 4: {}},
			PreferMaxWeight: true,
		})
		require.NoError(t, err)
		assert.Nil(t, ch)
	})
}

func TestSelectSatisfiedChannel_PreferMaxWeightTieBreaksRandomly(t *testing.T) {
	const (
		group     = "default"
		modelName = "gpt-5"
	)
	specs := []failoverChannelSpec{
		{id: 1, priority: 10, weight: 100},
		{id: 2, priority: 10, weight: 80},
		{id: 3, priority: 10, weight: 80},
		{id: 4, priority: 10, weight: 20},
	}

	runWithBothSelectBackends(t, group, modelName, specs, func(t *testing.T) {
		counts := map[int]int{}
		for i := 0; i < 200; i++ {
			ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
				Retry:           1,
				ExcludeIDs:      map[int]struct{}{1: {}},
				PreferMaxWeight: true,
			})
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.NotEqual(t, 4, ch.Id, "权重更低的 #4 不应被选中")
			assert.Contains(t, []int{2, 3}, ch.Id, "仅应从同最大权重的 #2/#3 中随机选择")
			counts[ch.Id]++
		}
		assert.Positive(t, counts[2], "多次调用后 #2 应至少被选中一次")
		assert.Positive(t, counts[3], "多次调用后 #3 应至少被选中一次")
	})
}

func TestSelectSatisfiedChannel_CoolingSoftExclusionAndFallback(t *testing.T) {
	const (
		group     = "default"
		modelName = "gpt-5"
	)
	specs := []failoverChannelSpec{
		{id: 1, priority: 10, weight: 100},
		{id: 2, priority: 10, weight: 40},
		{id: 3, priority: 5, weight: 200},
	}

	runWithBothSelectBackends(t, group, modelName, specs, func(t *testing.T) {
		// 存在同层级健康渠道时，跳过更高权重的冷却渠道 #1，选中健康渠道 #2。
		for i := 0; i < 20; i++ {
			ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
				CoolingIDs:      map[int]struct{}{1: {}},
				PreferMaxWeight: true,
			})
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 2, ch.Id)
		}

		// 高优先级整个层级都在冷却时，跳过 p10（#1, #2），选择低优先级健康渠道 #3。
		for i := 0; i < 20; i++ {
			ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
				CoolingIDs: map[int]struct{}{1: {}, 2: {}},
			})
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, 3, ch.Id)
		}

		// 所有非排除渠道都在冷却时，自动兜底返回可用渠道，绝不误报 nil。
		ch, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
			CoolingIDs:      map[int]struct{}{1: {}, 2: {}, 3: {}},
			PreferMaxWeight: true,
		})
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 1, ch.Id)

		// 硬排除 #1 且其余全部非排除渠道 (#2, #3) 均处于冷却时，兜底返回 p10 的 #2，且不返回被硬排除的 #1。
		ch, err = SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
			ExcludeIDs:      map[int]struct{}{1: {}},
			CoolingIDs:      map[int]struct{}{2: {}, 3: {}},
			PreferMaxWeight: true,
		})
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 2, ch.Id)

		// 仅剩单个非排除渠道 #3 且它也在冷却中，仍应兜底返回 #3。
		ch, err = SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{
			ExcludeIDs:      map[int]struct{}{1: {}, 2: {}},
			CoolingIDs:      map[int]struct{}{3: {}},
			PreferMaxWeight: true,
		})
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 3, ch.Id)
	})
}

func TestBuildRequestPolicy_FailureCooldownSeconds(t *testing.T) {
	t.Run("default_is_30", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(nil)
		require.NoError(t, err)
		require.NotNil(t, snapshot)
		assert.Equal(t, 30, snapshot.Affinity.FailureCooldownSeconds)
	})

	t.Run("override_zero_allowed", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{
			"channel_affinity_setting.failure_cooldown_seconds": "0",
		})
		require.NoError(t, err)
		require.NotNil(t, snapshot)
		assert.Equal(t, 0, snapshot.Affinity.FailureCooldownSeconds)
	})

	t.Run("override_positive_allowed", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{
			"channel_affinity_setting.failure_cooldown_seconds": "120",
		})
		require.NoError(t, err)
		require.NotNil(t, snapshot)
		assert.Equal(t, 120, snapshot.Affinity.FailureCooldownSeconds)
	})

	t.Run("negative_rejected", func(t *testing.T) {
		for _, rawVal := range []string{"-1", "-30"} {
			snapshot, err := BuildRequestPolicy(map[string]string{
				"channel_affinity_setting.failure_cooldown_seconds": rawVal,
			})
			assert.Error(t, err, "负值 %s 必须返回校验错误", rawVal)
			assert.Nil(t, snapshot)
		}
	})

	t.Run("non_integer_rejected", func(t *testing.T) {
		snapshot, err := BuildRequestPolicy(map[string]string{
			"channel_affinity_setting.failure_cooldown_seconds": `"abc"`,
		})
		assert.Error(t, err)
		assert.Nil(t, snapshot)
	})
}
