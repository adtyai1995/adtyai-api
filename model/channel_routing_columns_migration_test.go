package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type legacyChannelRoutingColumns struct {
	ID       int    `gorm:"primaryKey"`
	Name     string `gorm:"index"`
	Key      string `gorm:"not null"`
	Weight   *uint  `gorm:"default:0"`
	Priority *int64 `gorm:"default:0"`
}

func (legacyChannelRoutingColumns) TableName() string { return "channels" }

type legacyAbilityRoutingColumns struct {
	Group     string `gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string `gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int    `gorm:"primaryKey;autoIncrement:false"`
	Enabled   bool
	Priority  *int64 `gorm:"default:0;index"`
	Weight    uint   `gorm:"default:0;index"`
}

func (legacyAbilityRoutingColumns) TableName() string { return "abilities" }

func testLegacyChannelRoutingUpgrade(t *testing.T, db *gorm.DB, migrate func() error) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&legacyChannelRoutingColumns{}, &legacyAbilityRoutingColumns{}))
	priority, weight := int64(5), uint(10)
	legacy := legacyChannelRoutingColumns{Name: "legacy", Key: "legacy-key", Priority: &priority, Weight: &weight}
	require.NoError(t, db.Create(&legacy).Error)
	ability := legacyAbilityRoutingColumns{
		Group: "default", Model: "gpt-4o", ChannelId: legacy.ID, Enabled: true, Priority: &priority, Weight: weight,
	}
	require.NoError(t, db.Create(&ability).Error)
	require.NoError(t, migrate())

	var migrated Channel
	require.NoError(t, db.First(&migrated, legacy.ID).Error)
	assert.Empty(t, migrated.ChannelSource, "migration must not infer a source")
	assert.Nil(t, migrated.SupplyCostMultiplier, "migration must not invent a cost")
	require.NoError(t, db.Model(&migrated).Updates(map[string]any{
		"channel_source": ChannelSourceOfficialPool, "supply_cost_multiplier": 0,
	}).Error)
	require.NoError(t, migrate())
	require.NoError(t, db.First(&migrated, legacy.ID).Error)
	assert.Equal(t, ChannelSourceOfficialPool, migrated.ChannelSource)
	require.NotNil(t, migrated.SupplyCostMultiplier)
	assert.Zero(t, *migrated.SupplyCostMultiplier)

	var stored legacyChannelRoutingColumns
	var mapping legacyAbilityRoutingColumns
	require.NoError(t, db.First(&stored, legacy.ID).Error)
	require.NoError(t, db.First(&mapping).Error)
	assert.Equal(t, legacy, stored)
	assert.Equal(t, ability, mapping)
	assert.True(t, db.Migrator().HasIndex(&legacyAbilityRoutingColumns{}, "Priority"))
	assert.True(t, db.Migrator().HasIndex(&legacyAbilityRoutingColumns{}, "Weight"))
}

func TestMigrateChannelRoutingColumnsPreservesLegacyValues(t *testing.T) {
	db := setupDataLayerTestDB(t)
	testLegacyChannelRoutingUpgrade(t, db, func() error {
		return migrateManagedModels(db, &Channel{}, &Ability{})
	})
}

func TestDeleteModelMetadataAfterRoutingColumnsRemoved(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Ability{}, &Model{}, &Option{}, &Vendor{})
	record := Model{ModelName: "gpt-4o", NameRule: NameRuleExact}
	require.NoError(t, db.Create(&record).Error)
	cost := 0.5
	channel := Channel{Name: "models", Key: "key", Models: "gpt-4o,gpt-5", Group: "default", Status: 1, ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(db))
	result, err := DeleteModelMetadata([]int{record.Id}, ModelDeleteOptions{RemoveFromChannels: true})
	require.NoError(t, err)
	assert.Equal(t, 1, result.DeletedCount)
	assert.Equal(t, 1, result.UpdatedChannels)
	require.NoError(t, db.First(&channel, channel.Id).Error)
	assert.Equal(t, "gpt-5", channel.Models)
	var abilities []Ability
	require.NoError(t, db.Find(&abilities).Error)
	require.Len(t, abilities, 1)
	assert.Equal(t, "gpt-5", abilities[0].Model)
}

func TestChannelRoutingColumnsMigrationPostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN to run PostgreSQL 18 channel migration verification")
	}

	oldDB, oldLogDB := DB, LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		initCol()
		ResetAdtyTableExistsCache()
	})
	t.Setenv("LOG_SQL_DSN", "")
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	initCol()
	for _, schema := range []string{"legacy", "fresh"} {
		t.Run(schema, func(t *testing.T) {
			db := openIsolatedPG18Schema(t, dsn)
			DB, LOG_DB = db, db
			ResetAdtyTableExistsCache()
			var version int
			require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
			t.Logf("PostgreSQL server_version_num=%d", version)
			require.GreaterOrEqual(t, version, 180000)
			require.Less(t, version, 190000)
			if schema == "legacy" {
				testLegacyChannelRoutingUpgrade(t, db, migrateDB)
				return
			}
			for range 2 {
				require.NoError(t, migrateDB())
			}
			assert.True(t, db.Migrator().HasColumn(&Channel{}, "channel_source"))
			assert.True(t, db.Migrator().HasColumn(&Channel{}, "supply_cost_multiplier"))
			for _, table := range []string{"channels", "abilities"} {
				assert.False(t, db.Migrator().HasColumn(table, "weight"))
				assert.False(t, db.Migrator().HasColumn(table, "priority"))
			}
		})
	}
}
