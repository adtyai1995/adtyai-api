package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R5_01_SaveMonitorOptionsLocksUnionInSingleCanonicalPass(t *testing.T) {
	db := setupDataLayerTestDB(t, &Option{}, &AuditIntent{}, &Channel{}, &Ability{}, &AdtyGroup{})
	origDB := DB
	DB = db
	t.Cleanup(func() { DB = origDB })

	require.NoError(t, db.Create(&AdtyGroup{ID: "alpha", Names: AdtyLangText{"en": "alpha"}, Descs: AdtyLangText{}}).Error)
	require.NoError(t, db.Create(&AdtyGroup{ID: "beta", Names: AdtyLangText{"en": "beta"}, Descs: AdtyLangText{}}).Error)

	// Channel IDs inverted relative to before -> after switch on alpha (ch 20 -> ch 10),
	// plus newly added beta on ch 30. A two-pass lock would lock ch 20 then ch 10 (AB-BA
	// risk with MigrateAdtyGroup/DeleteAdtyGroup); single-pass union locks adty_groups(alpha,beta)
	// once and channels(10,20,30) once in ascending order.
	cost := 1.0
	ch10 := Channel{Id: 10, Name: "alpha-new", Type: constant.ChannelTypeOpenAI, Key: "sk-10", Group: "alpha", Models: "gpt-4.1", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	ch20 := Channel{Id: 20, Name: "alpha-old", Type: constant.ChannelTypeOpenAI, Key: "sk-20", Group: "alpha", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	ch30 := Channel{Id: 30, Name: "beta-new", Type: constant.ChannelTypeOpenAI, Key: "sk-30", Group: "beta", Models: "gpt-4o", Status: common.ChannelStatusEnabled, ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	for _, ch := range []Channel{ch10, ch20, ch30} {
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&Ability{Group: ch.Group, Model: ch.Models, ChannelId: ch.Id, Enabled: true}).Error)
	}

	initialGroups := `[{"groupId":"alpha","enabled":true,"monitorMode":"active","probeModel":"gpt-4o"}]`
	require.NoError(t, db.Create(&Option{Key: monitorGroupsKey, Value: initialGroups}).Error)

	snapBefore, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	rBefore, ok := snapBefore.ProbeRoute("alpha")
	require.True(t, ok)
	assert.Equal(t, 20, rBefore.Channel.Id)

	// Verify conflict precedence still wins over invalid change values and does not seed empty option rows.
	_, conflictErr := saveMonitorOptionsTx(db, "stale-version", map[string]string{
		"console_setting.uptime_kuma_enabled": "not-a-bool",
	}, func(before, after MonitorOptions) AuditLog { return AuditLog{} })
	require.ErrorIs(t, conflictErr, ErrMonitorConflict)
	var seededCount int64
	require.NoError(t, db.Model(&Option{}).Where("key = ?", "console_setting.uptime_kuma_enabled").Count(&seededCount).Error)
	assert.Equal(t, int64(0), seededCount, "conflicting update must not seed empty monitor option rows")

	// Count adty_groups and channels probe lock queries during a valid before->after switch.
	var groupSelects, channelIDLockSelects int
	cbName := "modef_r5_count_probe_locks"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		sqlStr := strings.ToLower(tx.Statement.SQL.String())
		if strings.Contains(sqlStr, "from `adty_groups`") || strings.Contains(sqlStr, `from "adty_groups"`) {
			if strings.Contains(sqlStr, "deleted_at is null") && !strings.Contains(sqlStr, "join ") {
				groupSelects++
			}
		}
		if (strings.Contains(sqlStr, "from `channels`") || strings.Contains(sqlStr, `from "channels"`)) &&
			!strings.Contains(sqlStr, "join ") && strings.Contains(sqlStr, "order by id asc") {
			channelIDLockSelects++
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(cbName) })

	nextGroups := `[{"groupId":"alpha","enabled":true,"monitorMode":"active","probeModel":"gpt-4.1"},{"groupId":"beta","enabled":true,"monitorMode":"active","probeModel":"gpt-4o"}]`
	var after MonitorOptions
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var saveErr error
		after, saveErr = saveMonitorOptionsTx(tx, snapBefore.Version, map[string]string{
			monitorGroupsKey: nextGroups,
		}, func(before, after MonitorOptions) AuditLog {
			bRoute, bOK := before.ProbeRoute("alpha")
			assert.True(t, bOK)
			assert.Equal(t, 20, bRoute.Channel.Id)
			aRoute, aOK := after.ProbeRoute("alpha")
			assert.True(t, aOK)
			assert.Equal(t, 10, aRoute.Channel.Id)
			betaRoute, betaOK := after.ProbeRoute("beta")
			assert.True(t, betaOK)
			assert.Equal(t, 30, betaRoute.Channel.Id)
			return monitorTestAudit(before, after)
		})
		return saveErr
	}))

	assert.Equal(t, 1, groupSelects, "saveMonitorOptionsTx must lock union adty_groups in exactly ONE pass")
	assert.Equal(t, 1, channelIDLockSelects, "saveMonitorOptionsTx must lock union channels in exactly ONE pass")
	rAlpha, ok := after.ProbeRoute("alpha")
	require.True(t, ok)
	assert.Equal(t, 10, rAlpha.Channel.Id)
	rBeta, ok := after.ProbeRoute("beta")
	require.True(t, ok)
	assert.Equal(t, 30, rBeta.Channel.Id)

	// Double-check projected targets helper directly with disabled/non-active groups filtered out.
	disabled := false
	enabled := true
	targets := collectAdtyProbeTargets([]console_setting.UptimeKumaGroup{
		{GroupID: "alpha", Enabled: &disabled, MonitorMode: "active", ProbeModel: "gpt-4o"},
		{GroupID: "alpha", Enabled: &enabled, MonitorMode: "traffic", ProbeModel: "gpt-4o"},
		{GroupID: "alpha", Enabled: &enabled, MonitorMode: "active", ProbeModel: "gpt-4.1"},
	})
	require.Len(t, targets, 1)
	assert.Equal(t, adtyProbeTarget{groupID: "alpha", probeModel: "gpt-4.1"}, targets[0])
}
