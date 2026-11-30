package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestProbeGroupModelAssignment(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{})
	for _, id := range []string{"one", "two"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{"en": id}, Descs: AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&Channel{Group: "one,two", Models: "shared", Status: common.ChannelStatusManuallyDisabled}).Error)
	require.NoError(t, db.Create(&Channel{Group: "two", Models: "other", Status: common.ChannelStatusEnabled}).Error)
	const key = "console_setting.uptime_kuma_groups"
	good := `[{"groupId":"one","probeModel":"shared"}]`
	require.NoError(t, SaveOptionsTx(db, map[string]string{key: good}))
	for _, invalid := range []string{
		`[{"groupId":"one","probeModel":"other"}]`,
		`[{"groupId":"one","models":["shared","other"]}]`,
	} {
		require.Error(t, SaveOptionsTx(db, map[string]string{key: invalid}))
	}
	var stored Option
	require.NoError(t, db.First(&stored, "key = ?", key).Error)
	require.Equal(t, good, stored.Value)
}
