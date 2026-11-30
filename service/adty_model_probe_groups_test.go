package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/require"
)

func TestRemovedGroupModelSkipsManualAndScheduledProbes(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AdtyGroup{}, &model.Channel{})
	for _, id := range []string{"current", "other"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
	}
	ch := model.Channel{Group: "current", Models: "moved-model", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	settings := console_setting.GetConsoleSetting()
	prev := settings.UptimeKumaGroups
	t.Cleanup(func() { settings.UptimeKumaGroups = prev })
	settings.UptimeKumaGroups = `[{"groupId":"current","models":["moved-model"]}]`
	require.NoError(t, db.Model(&ch).Update("group", "other").Error)
	for _, scheduled := range []bool{false, true} {
		result, err := runAdtyModelProbes(t.Context(), "current", scheduled)
		require.NoError(t, err)
		require.Zero(t, result.Probed)
		rows, err := model.ListAdtyModelProbesSince(0)
		require.NoError(t, err)
		require.Empty(t, rows)
	}
}
