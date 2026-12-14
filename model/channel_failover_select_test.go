package model

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCostRoutingChannel(t *testing.T, id int, source string, cost *float64) *Channel {
	t.Helper()
	var raw any
	if cost != nil {
		raw = *cost
	}
	data, err := json.Marshal(map[string]any{
		"id":                     id,
		"type":                   1,
		"key":                    "sk-test",
		"name":                   "gpt-5",
		"status":                 common.ChannelStatusEnabled,
		"group":                  "default",
		"models":                 "gpt-5",
		"channel_source":         source,
		"supply_cost_multiplier": raw,
	})
	require.NoError(t, err)
	var channel Channel
	require.NoError(t, json.Unmarshal(data, &channel))
	return &channel
}

func TestSelectSatisfiedChannels_OrdersSourceThenSupplyCost(t *testing.T) {
	const group, modelName = "default", "gpt-5"
	cost02, cost03, cost07 := 0.2, 0.3, 0.7
	channels := []*Channel{
		newCostRoutingChannel(t, 1, "upstream_relay", &cost02),
		newCostRoutingChannel(t, 2, "official_pool", &cost07),
		newCostRoutingChannel(t, 3, "official_pool", &cost03),
		newCostRoutingChannel(t, 4, "", &cost02),
		newCostRoutingChannel(t, 5, "official_pool", nil),
	}

	for _, backend := range []string{"memory_cache", "database"} {
		t.Run(backend, func(t *testing.T) {
			if backend == "memory_cache" {
				oldMem := common.MemoryCacheEnabled
				oldSnap := channelCacheSnap.Load()
				t.Cleanup(func() {
					common.MemoryCacheEnabled = oldMem
					channelCacheSnap.Store(oldSnap)
				})
				common.MemoryCacheEnabled = true
				channelsIDM := make(map[int]*Channel, len(channels))
				ids := make([]int, 0, len(channels))
				for _, channel := range channels {
					channelsIDM[channel.Id] = channel
					ids = append(ids, channel.Id)
				}
				channelCacheSnap.Store(&channelCacheSnapshot{
					group2model2channels: map[string]map[string][]int{group: {modelName: ids}},
					channelsIDM:          channelsIDM,
				})
			} else {
				db := setupDataLayerTestDB(t, &Channel{}, &Ability{})
				for _, channel := range channels {
					require.NoError(t, db.Create(channel).Error)
					require.NoError(t, channel.AddAbilities(db))
				}
			}

			selected, err := SelectSatisfiedChannels(group, modelName, nil)
			require.NoError(t, err)
			require.Len(t, selected, 3, "channels with missing routing configuration are not eligible")
			assert.Equal(t, []int{3, 2, 1}, []int{selected[0].Id, selected[1].Id, selected[2].Id})
		})
	}
}

func TestSelectSatisfiedChannelsFallsBackAfterExactCandidatesAreFiltered(t *testing.T) {
	for _, cacheEnabled := range []bool{false, true} {
		for _, missing := range []string{"source", "cost"} {
			t.Run(fmt.Sprintf("cache_%t_missing_%s", cacheEnabled, missing), func(t *testing.T) {
				db := setupDataLayerTestDB(t, &Channel{}, &Ability{})
				cost := 0.5
				exact := newCostRoutingChannel(t, 1, "official_pool", &cost)
				exact.Models = "gpt-4o-gizmo-session"
				if missing == "source" {
					exact.ChannelSource = ""
				} else {
					exact.SupplyCostMultiplier = nil
				}
				fallback := newCostRoutingChannel(t, 2, "official_pool", &cost)
				fallback.Models = "gpt-4o-gizmo-*"
				for _, channel := range []*Channel{exact, fallback} {
					require.NoError(t, db.Create(channel).Error)
					require.NoError(t, channel.AddAbilities(db))
				}
				oldSnapshot := channelCacheSnap.Load()
				oldMemoryCacheEnabled := common.MemoryCacheEnabled
				t.Cleanup(func() {
					channelCacheSnap.Store(oldSnapshot)
					common.MemoryCacheEnabled = oldMemoryCacheEnabled
				})
				common.MemoryCacheEnabled = cacheEnabled
				if cacheEnabled {
					require.NoError(t, InitChannelCache())
				}
				selected, err := SelectSatisfiedChannels("default", exact.Models, nil)
				require.NoError(t, err)
				require.Len(t, selected, 1)
				assert.Equal(t, fallback.Id, selected[0].Id)
			})
		}
	}
}

func TestSelectSatisfiedChannel_CoolingSoftExclusionAndFallback(t *testing.T) {
	const group, modelName = "default", "gpt-5"
	cost01, cost02 := 0.1, 0.2
	channels := []*Channel{
		newCostRoutingChannel(t, 1, "official_pool", &cost01),
		newCostRoutingChannel(t, 2, "official_pool", &cost02),
		newCostRoutingChannel(t, 3, "upstream_relay", &cost01),
	}
	oldMem := common.MemoryCacheEnabled
	oldSnap := channelCacheSnap.Load()
	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldMem
		channelCacheSnap.Store(oldSnap)
	})
	common.MemoryCacheEnabled = true
	channelsIDM := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		channelsIDM[channel.Id] = channel
	}
	channelCacheSnap.Store(&channelCacheSnapshot{
		group2model2channels: map[string]map[string][]int{group: {modelName: {1, 2, 3}}},
		channelsIDM:          channelsIDM,
	})

	channel, err := SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{CoolingIDs: map[int]struct{}{1: {}}})
	require.NoError(t, err)
	require.NotNil(t, channel)
	assert.Equal(t, 2, channel.Id)

	channel, err = SelectSatisfiedChannel(group, modelName, ChannelSelectOptions{CoolingIDs: map[int]struct{}{1: {}, 2: {}, 3: {}}})
	require.NoError(t, err)
	require.NotNil(t, channel)
	assert.Equal(t, 1, channel.Id, "fall back to cost order if every channel is cooling")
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
