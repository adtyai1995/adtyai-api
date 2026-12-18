package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R4_02_AdtyProbeRoutesLockedPreservesPriorityRanking(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Ability{}, &AdtyGroup{})

	require.NoError(t, db.Create(&AdtyGroup{ID: "alpha", Names: AdtyLangText{"en": "alpha"}, Descs: AdtyLangText{}}).Error)
	require.NoError(t, db.Create(&AdtyGroup{ID: "beta", Names: AdtyLangText{"en": "beta"}, Descs: AdtyLangText{}}).Error)

	// Channel IDs intentionally inverted relative to priority order:
	// - Channel 10: upstream_relay, cost=0.5 (lower ID, lower priority than official_pool)
	// - Channel 20: official_pool, cost=1.0 (higher ID, highest priority for alpha)
	// - Channel 30: upstream_relay, cost=2.0 (lower ID, higher cost for beta)
	// - Channel 40: upstream_relay, cost=0.8 (higher ID, lower cost for beta)
	c10Cost, c20Cost, c30Cost, c40Cost := 0.5, 1.0, 2.0, 0.8
	ch10 := Channel{Id: 10, Name: "relay-cheap", Type: constant.ChannelTypeOpenAI, Key: "sk-10", Group: "alpha", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: &c10Cost}
	ch20 := Channel{Id: 20, Name: "official-pool", Type: constant.ChannelTypeOpenAI, Key: "sk-20", Group: "alpha", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: &c20Cost}
	ch30 := Channel{Id: 30, Name: "relay-expensive", Type: constant.ChannelTypeOpenAI, Key: "sk-30", Group: "beta", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: &c30Cost}
	ch40 := Channel{Id: 40, Name: "relay-cheaper", Type: constant.ChannelTypeOpenAI, Key: "sk-40", Group: "beta", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: &c40Cost}
	for _, ch := range []Channel{ch10, ch20, ch30, ch40} {
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&Ability{Group: ch.Group, Model: "gpt-4o", ChannelId: ch.Id, Enabled: true}).Error)
	}

	enabled := true
	groups := []console_setting.UptimeKumaGroup{
		{GroupID: "alpha", Enabled: &enabled, MonitorMode: "active", ProbeModel: "gpt-4o"},
		{GroupID: "beta", Enabled: &enabled, MonitorMode: "active", ProbeModel: "gpt-4o"},
	}

	routes, err := adtyProbeRoutes(db, groups, true)
	require.NoError(t, err)
	require.Contains(t, routes, "alpha")
	require.Contains(t, routes, "beta")
	assert.Equal(t, 20, routes["alpha"].Channel.Id, "official_pool must outrank upstream_relay even with higher channel id")
	assert.Equal(t, 40, routes["beta"].Channel.Id, "lower supply_cost_multiplier must win even with higher channel id")
}
