package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestChannelSupplyCostMigration(t *testing.T) {
	db := newLogQueryDatabase(t, "postgres")
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	require.True(t, db.Migrator().HasColumn(&Channel{}, "supply_cost_multiplier"))

	// Recreate a channel from before this column existed, then simulate two startups.
	require.NoError(t, db.Migrator().DropColumn(&Channel{}, "SupplyCostMultiplier"))
	legacy := Channel{Name: "existing", Status: common.ChannelStatusManuallyDisabled, UsedQuota: 1700}
	require.NoError(t, db.Omit("SupplyCostMultiplier").Create(&legacy).Error)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&Channel{}))
	}
	require.True(t, db.Migrator().HasIndex(&Channel{}, "Name"))
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })
	read := func() *Channel {
		t.Helper()
		ch, err := GetChannelById(legacy.Id, false)
		require.NoError(t, err)
		require.Equal(t, int64(1700), ch.UsedQuota)
		return ch
	}
	require.Nil(t, read().SupplyCostMultiplier)
	cost := 0.701
	patch := &Channel{Id: legacy.Id, SupplyCostMultiplier: &cost}
	require.NoError(t, patch.Update())
	require.Equal(t, &cost, read().SupplyCostMultiplier)
	require.NoError(t, (&Channel{Id: legacy.Id, Name: "renamed"}).Update())
	require.Equal(t, &cost, read().SupplyCostMultiplier)
	zero := 0.0
	require.NoError(t, (&Channel{Id: legacy.Id, SupplyCostMultiplier: &zero}).Update())
	require.Equal(t, &zero, read().SupplyCostMultiplier)
	require.NoError(t, (&Channel{Id: legacy.Id}).UpdateWithClearFlags(false, false, true))
	require.Nil(t, read().SupplyCostMultiplier)
}
