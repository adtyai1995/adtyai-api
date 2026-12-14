package model

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRetiredGroupOptionsStayHistoricalOnReload(t *testing.T) {
	db := setupDataLayerTestDB(t, &Option{})
	common.OptionMapRWMutex.Lock()
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() { common.OptionMapRWMutex.Lock(); common.OptionMap = oldMap; common.OptionMapRWMutex.Unlock() })
	old := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":2}`))
	for _, key := range []string{"TopupGroupRatio", "GroupGroupRatio", "group_ratio_setting.group_group_ratio", "group_ratio_setting.group_ratio"} {
		raw := `{"old":{"default":0.25}}`
		if key == "TopupGroupRatio" || key == "group_ratio_setting.group_ratio" {
			raw = `{"old":0.25}`
		}
		require.NoError(t, db.Create(&Option{Key: key, Value: raw}).Error)
		require.NoError(t, updateOptionMap(key, raw))
		common.OptionMapRWMutex.RLock()
		_, loaded := common.OptionMap[key]
		common.OptionMapRWMutex.RUnlock()
		assert.False(t, loaded, "retired option %s must not become active", key)
		assert.False(t, IsAllowedWritableOptionKey(key))
		require.Error(t, UpdateOption(key, `{}`))
		var stored Option
		require.NoError(t, db.Where(commonKeyCol+" = ?", key).First(&stored).Error)
		assert.Equal(t, raw, stored.Value)
	}
	assert.Equal(t, 2.0, ratio_setting.GetGroupRatio("default"))
	for _, id := range []string{"retired-invalid-identifier-that-exceeds-thirty-two", " leading"} {
		t.Run(id, func(t *testing.T) {
			require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", "TopupGroupRatio").Update("value", `{"`+id+`":1}`).Error)
			require.NoError(t, db.AutoMigrate(&AdtyGroup{}))
			require.ErrorContains(t, SeedAdtyGroups(), "invalid historical group ID")
			var count int64
			require.NoError(t, db.Unscoped().Model(&AdtyGroup{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestCanonicalGroupRatioSurvivesLegacyAliasReload(t *testing.T) {
	db := setupDataLayerTestDB(t, &Option{})
	old := ratio_setting.GroupRatio2JSONString()
	common.OptionMapRWMutex.Lock()
	priorMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(old))
		common.OptionMapRWMutex.Lock()
		common.OptionMap = priorMap
		common.OptionMapRWMutex.Unlock()
	})
	require.NoError(t, db.Create(&[]Option{
		{Key: "GroupRatio", Value: `{"default":2.5}`},
		{Key: "group_ratio_setting.group_ratio", Value: `{"default":2.5}`},
		{Key: retiredGroupMigrationKey, Value: "1"},
	}).Error)
	loadOptionsFromDatabase()
	assert.Equal(t, 2.5, ratio_setting.GetGroupRatio("default"))
	require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", "GroupRatio").Update("value", `{"default":4}`).Error)
	loadOptionsFromDatabase()
	assert.Equal(t, 4.0, ratio_setting.GetGroupRatio("default"), "a migrated historical alias must not restore an obsolete price")
	var alias Option
	require.NoError(t, db.Where(commonKeyCol+" = ?", "group_ratio_setting.group_ratio").First(&alias).Error)
	assert.JSONEq(t, `{"default":2.5}`, alias.Value, "historical rows stay intact")
}

func TestPG18RetiredGroupMigrationPreservesIDsAndRollsBackConflicts(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	var db *gorm.DB
	if dsn == "" {
		db = setupDataLayerTestDB(t)
	} else {
		db = openIsolatedPG18Schema(t, dsn)
		oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
		common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
		initCol()
		t.Cleanup(func() { common.SetDatabaseTypes(oldMain, oldLog); initCol() })
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		t.Logf("PostgreSQL server_version_num=%d", version)
	}
	require.NoError(t, db.AutoMigrate(&Option{}, &AdtyGroup{}, &User{}, &Token{}, &Channel{}, &AdtySite{}))
	oldDB := DB
	DB = db
	ResetAdtyTableExistsCache()
	t.Cleanup(func() { DB = oldDB; ResetAdtyTableExistsCache() })
	deleted := AdtyGroup{ID: "deleted", Names: AdtyLangText{"en": "Keep original"}, Descs: AdtyLangText{}, DeletedAt: gorm.DeletedAt{Time: time.Unix(100, 0), Valid: true}}
	require.NoError(t, db.Create(&deleted).Error)
	options := []Option{
		{Key: "GroupRatio", Value: `{"default":1,"live":2.5}`},
		{Key: "TopupGroupRatio", Value: `{"archived":0.5,"deleted":0.75}`},
		{Key: "GroupGroupRatio", Value: `{"outer":{"inner":0.25}}`},
		{Key: "group_ratio_setting.group_group_ratio", Value: `{"alias":{"live":0.2,"conflict":0.1}}`},
	}
	require.NoError(t, db.Create(&options).Error)
	// Missing, actively used IDs must not inherit an invented default price.
	require.NoError(t, db.Create(&User{Username: "legacy-user", Group: "conflict"}).Error)
	require.NoError(t, db.Create(&Channel{Group: "live", Models: "model"}).Error)
	require.NoError(t, db.Create(&Token{Key: "legacy-token", Group: "token-group"}).Error)
	require.NoError(t, db.Create(&AdtySite{Subdomain: "legacy-site", Status: AdtySiteStatusActive, AllowedGroups: `["site-group"]`}).Error)
	require.ErrorContains(t, SeedAdtyGroups(), "no valid current ratio")
	var count int64
	require.NoError(t, db.Unscoped().Model(&AdtyGroup{}).Count(&count).Error)
	assert.Equal(t, int64(1), count, "failed migration must roll back every inserted group")
	var marker Option
	require.ErrorIs(t, db.Where(commonKeyCol+" = ?", AdtyStoreOptionPrefix+"retired_group_options_v1").First(&marker).Error, gorm.ErrRecordNotFound)
	require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", "GroupRatio").Update("value", `{"default":1,"live":2.5,"conflict":3,"token-group":1.5,"site-group":4}`).Error)
	require.NoError(t, SeedAdtyGroups())
	var rows []AdtyGroup
	require.NoError(t, db.Unscoped().Order("id ASC").Find(&rows).Error)
	byID := map[string]AdtyGroup{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	for _, id := range []string{"archived", "outer", "inner", "alias"} {
		require.Contains(t, byID, id)
		assert.True(t, byID[id].Deleted(), "history-only ID %s must stay unavailable", id)
	}
	for _, id := range []string{"live", "conflict", "token-group", "site-group"} {
		require.Contains(t, byID, id)
		assert.False(t, byID[id].Deleted())
	}
	assert.Equal(t, "Keep original", byID["deleted"].Names["en"])
	assert.Equal(t, int64(100), byID["deleted"].DeletedAt.Time.Unix())
	require.NoError(t, SeedAdtyGroups())
	var repeated []AdtyGroup
	require.NoError(t, db.Unscoped().Order("id ASC").Find(&repeated).Error)
	assert.Equal(t, rows, repeated)
	for _, key := range []string{"TopupGroupRatio", "GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
		var row Option
		require.NoError(t, db.Where(commonKeyCol+" = ?", key).First(&row).Error)
		for _, original := range options {
			if original.Key == key {
				assert.Equal(t, original.Value, row.Value)
			}
		}
	}
	// The completed migration no longer interprets retired rows on restarts.
	require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", "TopupGroupRatio").Update("value", "invalid archived JSON").Error)
	require.NoError(t, SeedAdtyGroups())
}

func TestRetiredGroupMigrationUsesCurrentPricesWithoutInventingReferences(t *testing.T) {
	for _, tc := range []struct {
		name, ratios, alias, userGroup, tokenGroup string
		legacy, wantError                          bool
	}{
		{name: "empty-retired-config", ratios: `{"default":1}`, userGroup: "live", wantError: true},
		{name: "effective-alias", ratios: `{"default":1}`, alias: `{"default":1,"live":2.5}`, userGroup: "live", legacy: true},
		{name: "null-current-ratio", ratios: `{"default":1,"live":null}`, userGroup: "live", legacy: true, wantError: true},
		{name: "single-id-with-comma", ratios: `{"default":1,"a,b":1.5}`, userGroup: "a,b", tokenGroup: "a,b", legacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupDataLayerTestDB(t, &Option{}, &AdtyGroup{}, &User{}, &Token{}, &Channel{}, &AdtySite{})
			if dsn := os.Getenv("ADTY_TEST_PG18_DSN"); dsn != "" {
				db = openIsolatedPG18Schema(t, dsn)
				require.NoError(t, db.AutoMigrate(&Option{}, &AdtyGroup{}, &User{}, &Token{}, &Channel{}, &AdtySite{}))
				DB = db
				oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
				common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
				initCol()
				ResetAdtyTableExistsCache()
				t.Cleanup(func() { common.SetDatabaseTypes(oldMain, oldLog); initCol(); ResetAdtyTableExistsCache() })
			}
			previous := ratio_setting.GroupRatio2JSONString()
			t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous)) })
			require.NoError(t, db.Create(&AdtyGroup{ID: "default", Names: adtyFillLangs("default"), Descs: adtyFillLangs("")}).Error)
			require.NoError(t, db.Create(&Option{Key: "GroupRatio", Value: tc.ratios}).Error)
			if tc.alias != "" {
				require.NoError(t, db.Create(&Option{Key: "group_ratio_setting.group_ratio", Value: tc.alias}).Error)
			}
			if tc.legacy {
				require.NoError(t, db.Create(&Option{Key: "TopupGroupRatio", Value: `{"archived":1}`}).Error)
			}
			if tc.userGroup != "" {
				require.NoError(t, db.Create(&User{Username: "legacy-case", Group: tc.userGroup}).Error)
			}
			if tc.tokenGroup != "" {
				require.NoError(t, db.Create(&Token{Key: "legacy-case-key", Group: tc.tokenGroup}).Error)
			}
			if tc.name == "single-id-with-comma" {
				require.NoError(t, db.Create(&AdtyGroup{ID: "a,b", Names: adtyFillLangs("a,b"), Descs: adtyFillLangs("")}).Error)
			}
			err := SeedAdtyGroups()
			if tc.wantError {
				require.Error(t, err)
				var count int64
				require.NoError(t, db.Model(&Option{}).Where(commonKeyCol+" = ?", retiredGroupMigrationKey).Count(&count).Error)
				assert.Zero(t, count)
				return
			}
			require.NoError(t, err)
			if tc.name == "effective-alias" {
				require.NoError(t, SyncActiveAdtyGroupsToOptions())
				var option Option
				require.NoError(t, db.Where(commonKeyCol+" = ?", "GroupRatio").First(&option).Error)
				ratios := map[string]float64{}
				require.NoError(t, common.UnmarshalJsonStr(option.Value, &ratios))
				assert.Equal(t, 2.5, ratios["live"])
			}
		})
	}
}
