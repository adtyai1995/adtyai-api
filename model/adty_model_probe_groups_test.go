package model

import (
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestProbeGroupModelAssignment(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
	for _, id := range []string{"one", "two"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{"en": id}, Descs: AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&Channel{Group: "one,two", Models: "shared", Type: constant.ChannelTypeAzure, Status: common.ChannelStatusManuallyDisabled}).Error)
	require.NoError(t, db.Create(&Channel{Group: "two", Models: "other", Status: common.ChannelStatusEnabled}).Error)
	const key = "console_setting.uptime_kuma_groups"
	good := `[{"groupId":"one","probeModel":"shared"}]`
	require.NoError(t, saveProbeSettings(t, db, map[string]string{key: good}))
	for _, invalid := range []string{
		`[{"groupId":"one","probeModel":"other"}]`,
		`[{"groupId":"one","models":["shared","other"]}]`,
	} {
		require.Error(t, saveProbeSettings(t, db, map[string]string{key: invalid}))
	}
	const unsupportedPaid = `[{"groupId":"one","monitorMode":"active","models":["shared"]}]`
	require.EqualError(t, saveProbeSettings(t, db, map[string]string{key: unsupportedPaid}), "Model shared is not supported by group one")
	var stored Option
	require.NoError(t, db.First(&stored, "key = ?", key).Error)
	require.Equal(t, good, stored.Value)
}

func TestActiveProbeModelAssignments(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
	for _, id := range []string{"one", "two"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&Channel{Group: "one,two", Models: "azure,shared", Type: constant.ChannelTypeAzure}).Error)
	require.NoError(t, db.Create(&Channel{Group: "one", Models: " shared ,gemini", Type: constant.ChannelTypeGemini, Status: common.ChannelStatusManuallyDisabled}).Error)
	catalog, err := LoadAdtyProbeModelCatalog(db, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"azure", "gemini", "shared"}, catalog.Assigned["one"])
	assert.Equal(t, []string{"gemini", "shared"}, catalog.Active["one"])
	assert.Equal(t, []string{}, catalog.Active["two"])

	// Only the representative model needs a supported protocol. Legacy secondary
	// models must still be assigned, even when the representative is explicit.
	const valid = `[{"groupId":"one","monitorMode":"active","models":["azure","shared"],"probeModel":"shared"}]`
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: valid}))
	for _, tc := range []struct{ raw, message string }{
		{`[{"groupId":"one","monitorMode":"active","models":["azure","shared"]}]`, "Model azure is not supported by group one"},
		{`[{"groupId":"one","monitorMode":"active","models":["missing"],"probeModel":"shared"}]`, "Model missing is not supported by group one"},
		{`[{"groupId":"two","monitorMode":"active","probeModel":"shared"}]`, "Model shared is not supported by group two"},
	} {
		require.EqualError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: tc.raw}), tc.message)
	}
}

func TestMonitorRequiresModelOnEnable(t *testing.T) {
	const missing = "Select a model for this monitoring mode."
	for _, tc := range []struct{ mode, fields string }{
		{"official", `"monitorMode":"official","sourceId":"codex-api"`},
		{"traffic", `"monitorMode":"traffic","trafficScope":"group"`},
		{"hybrid", `"monitorMode":"hybrid","trafficScope":"group","sourceId":"codex-api"`},
		{"active", `"monitorMode":"active"`},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
			require.NoError(t, db.Create(&AdtyGroup{ID: "one", Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
			require.NoError(t, db.Create(&Channel{Group: "one", Models: "m", Type: constant.ChannelTypeOpenAI}).Error)
			save := func(fields string) error {
				return saveProbeSettings(t, db, map[string]string{monitorGroupsKey: `[{"groupId":"one",` + tc.fields + fields + `}]`})
			}
			require.EqualError(t, save(""), missing)
			require.NoError(t, save(`,"enabled":false`))
			require.EqualError(t, save(`,"enabled":true,"probeModel":"  "`), missing)
			require.EqualError(t, save(`,"probeModel":"other"`), "Model other is not supported by group one")
			require.NoError(t, save(`,"models":[" "," m "]`))
			require.EqualError(t, save(`,"models":[]`), missing)
		})
	}
}

func TestMonitorKeepsLegacyModelLessGroups(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
	for _, id := range []string{"one", "two", "three", "four"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&Channel{Group: "one,two,three", Models: "m"}).Error)
	const hybrid = `{"groupId":"four","monitorMode":"hybrid","sourceId":"codex-api","trafficScope":"group"}`
	const legacy = `[{"groupId":"one","monitorMode":"official","sourceId":"codex-api"},{"categoryName":"two"},` + hybrid + `]`
	// Seed the stored JSON from before model selection became mandatory.
	require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&Option{Key: monitorGroupsKey, Value: legacy}).Error)
	require.NoError(t, saveProbeSettings(t, db, map[string]string{"console_setting.model_probe_interval_minutes": "20"}))
	const edited = `[{"groupId":"two","monitorMode":"traffic","trafficScope":"group"},{"groupId":"one","monitorMode":"official","sourceId":"codex-api","description":"Updated"},` + hybrid + `]`
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: edited}))
	for _, invalid := range []string{
		strings.Replace(edited, `"two"`, `"three"`, 1),
		strings.Replace(edited, `"trafficScope":"group"`, `"trafficScope":"model"`, 1),
	} {
		require.EqualError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: invalid}), "Select a model for this monitoring mode.")
	}
	stopped := strings.ReplaceAll(edited, `"groupId"`, `"enabled":false,"groupId"`)
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: stopped}))
	require.EqualError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: edited}), "Select a model for this monitoring mode.")
}

func TestMonitorSourceAndGroupReferences(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
	require.NoError(t, db.Create(&AdtyGroup{ID: "one", Names: AdtyLangText{"en": "one"}, Descs: AdtyLangText{}}).Error)
	require.NoError(t, db.Create(&Channel{Group: "one", Models: "m", Status: common.ChannelStatusEnabled}).Error)
	const group = `[{"groupId":"one","probeModel":"m","platform":"future-vendor","monitorMode":"hybrid","sourceId":"future"}]`
	const catalog = `[{"id":"future","platform":"future-vendor","name":"Example","url":"https://status.example.com/data","format":"json","statusPath":"state","enabled":true}]`
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorSourcesKey: catalog}))
	t.Setenv("ADTY_OFFICIAL_STATUS_HOSTS", "status.example.com")
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group, monitorSourcesKey: catalog}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorSourcesKey: "[]"}))
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: "[]", monitorSourcesKey: "[]"}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{"console_setting.active_probe_enabled": "yes"}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{"console_setting.status_min_samples": "0"}))
}

func TestMonitorAssignmentsWhenGroupDisabledOrUnassigned(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &AdtyGroup{})
	require.NoError(t, db.Create(&AdtyGroup{ID: "empty", Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
	require.NoError(t, validateAdtyProbeModelAssignments(db, `[{"groupId":"removed","enabled":false,"probeModel":"stale","models":["old"]}]`))
	for _, raw := range []string{
		`[{"groupId":"empty","monitorMode":"traffic","trafficScope":"group","probeModel":"m"}]`,
		`[{"groupId":"absent","monitorMode":"official","sourceId":"codex-api","probeModel":"m"}]`,
	} {
		require.ErrorContains(t, validateAdtyProbeModelAssignments(db, raw), "has no assigned models")
	}
}

func monitorTestAudit(_, _ MonitorOptions) AuditLog {
	return AuditLog{EventId: common.GetUUID(), CreatedAt: common.GetTimestamp(), Category: "manage", Action: "option.update"}
}

func saveProbeSettings(t *testing.T, db *gorm.DB, changes map[string]string) error {
	t.Helper()
	base, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	return db.Transaction(func(tx *gorm.DB) error {
		_, err := saveMonitorOptionsTx(tx, base.Version, changes, monitorTestAudit)
		return err
	})
}

func TestMonitorSourceBindingPolicy(t *testing.T) {
	db := setupDataLayerTestDB(t, &Channel{}, &Option{}, &AdtyGroup{}, &AuditIntent{})
	for _, id := range []string{"one", "two"} {
		require.NoError(t, db.Create(&AdtyGroup{ID: id, Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
	}
	require.NoError(t, db.Create(&Channel{Group: "one,two", Models: "m"}).Error)
	const group = `[{"groupId":"one","monitorMode":"official","sourceId":"vertex-gemini","probeModel":"m"}]`
	const src = `[{"id":"vertex-gemini","name":"Gemini","platform":"gemini","format":"cloud","component":"Vertex","url":"https://status.cloud.google.com/incidents.json","region":"west","enabled":true}]`
	disabled := strings.Replace(src, "true", "false", 1)
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group, monitorSourcesKey: strings.Replace(src, "west", "  ", 1)}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group, monitorSourcesKey: disabled}))
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group, monitorSourcesKey: src}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorSourcesKey: strings.Replace(src, "west", "", 1)}))
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorSourcesKey: disabled}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: strings.Replace(group, "one", "two", 1)}))
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: strings.Replace(group, `"groupId"`, `"enabled":false,"groupId"`, 1)}))
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: group}))
}

func TestMonitorOptionsPG18ConcurrentVersionAndRollback(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN to test concurrent monitoring writes")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	initCol()
	t.Cleanup(func() { common.SetDatabaseTypes(mainType, logType); initCol() })
	require.NoError(t, db.AutoMigrate(&Option{}, &AuditIntent{}))
	base, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	first := db.Begin()
	require.NoError(t, first.Error)
	defer first.Rollback()
	var pid int
	require.NoError(t, first.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	const threshold = "console_setting.status_min_samples"
	const active = "console_setting.active_probe_enabled"
	winner, err := saveMonitorOptionsTx(first, base.Version, map[string]string{threshold: "50", monitorSourcesKey: "[]"}, monitorTestAudit)
	require.NoError(t, err)
	// Bypass the process-local publication mutex, as a second API node would.
	done := make(chan error, 1)
	go func() {
		done <- db.Transaction(func(tx *gorm.DB) error {
			_, err := saveMonitorOptionsTx(tx, base.Version, map[string]string{threshold: "250", active: "true"}, monitorTestAudit)
			return err
		})
	}()
	assert.Eventually(t, func() bool {
		var blocked bool
		return db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "second writer must wait for the first transaction")
	during, readErr := ReadMonitorOptions(db)
	commitErr := first.Commit().Error
	losingErr := <-done
	require.NoError(t, readErr)
	assert.Equal(t, base, during)
	require.NoError(t, commitErr)
	require.ErrorIs(t, losingErr, ErrMonitorConflict)
	// Fail after the option upserts. Neither the new revision nor its values can survive.
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := saveMonitorOptionsTx(tx, winner.Version, map[string]string{active: "true", threshold: "75"}, func(_, _ MonitorOptions) AuditLog { return AuditLog{} })
		return err
	})
	require.ErrorContains(t, err, "audit intent requires")
	current, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	assert.Equal(t, winner, current)
	assert.Equal(t, "50", current.Values[threshold])
	assert.Equal(t, "false", current.Values[active])
	assert.Empty(t, current.Sources)
	var count int64
	require.NoError(t, db.Model(&AuditIntent{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestMonitorOptionsReplicaReload(t *testing.T) {
	db := setupDataLayerTestDB(t, &Option{}, &AuditIntent{})
	original, err := config.ConfigToMap(console_setting.GetConsoleSetting())
	require.NoError(t, err)
	oldMap, oldPolicy := common.OptionMap, requestPolicySnapshot.Load()
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() {
		common.OptionMap = oldMap
		requestPolicySnapshot.Store(oldPolicy)
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("console_setting"), original))
	})
	const active = "console_setting.active_probe_enabled"
	const interval = "console_setting.model_probe_interval_minutes"
	const groups = `[{"groupId":"gone","enabled":false,"models":["stale"]}]`
	require.NoError(t, saveProbeSettings(t, db, map[string]string{active: "true", interval: "17", monitorSourcesKey: "[]", monitorGroupsKey: groups}))
	loadOptionsFromDatabase()
	runtime := console_setting.GetConsoleSetting()
	assert.True(t, runtime.ActiveProbeEnabled)
	assert.Equal(t, 17, runtime.ModelProbeIntervalMinutes)
	assert.Equal(t, groups, runtime.UptimeKumaGroups)
	assert.Equal(t, "[]", runtime.OfficialStatusSources)
	before := maps.Clone(common.OptionMap)
	require.NoError(t, db.Model(&Option{}).Where("key = ?", active).Update("value", "false").Error)
	require.NoError(t, db.Model(&Option{}).Where("key = ?", interval).Update("value", "invalid").Error)
	loadOptionsFromDatabase()
	assert.Equal(t, runtime, console_setting.GetConsoleSetting())
	assert.Equal(t, before, common.OptionMap)
	require.Error(t, saveProbeSettings(t, db, map[string]string{monitorSourcesKey: "[]", active: "true"}))
	var row Option
	require.NoError(t, db.First(&row, "key = ?", active).Error)
	assert.Equal(t, "false", row.Value)
}

func TestMonitorSwitchOnlyRechecksPaidModelPG18(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("ADTY_TEST_PG18_DSN not set")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	mainType, logType := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	initCol()
	t.Cleanup(func() { common.SetDatabaseTypes(mainType, logType); initCol() })
	require.NoError(t, db.AutoMigrate(&Option{}, &Channel{}, &AdtyGroup{}, &AuditIntent{}))
	require.NoError(t, db.Create(&AdtyGroup{ID: "one", Names: AdtyLangText{}, Descs: AdtyLangText{}}).Error)
	ch := Channel{Type: constant.ChannelTypeOpenAI, Group: "one", Models: "original"}
	require.NoError(t, db.Create(&ch).Error)
	const paid = "console_setting.active_probe_enabled"
	const interval = "console_setting.model_probe_interval_minutes"
	require.NoError(t, saveProbeSettings(t, db, map[string]string{monitorGroupsKey: `[{"groupId":"one","monitorMode":"active","probeModel":"original"}]`, paid: "false", interval: "60"}))
	require.NoError(t, db.Model(&ch).Update("models", "other").Error)
	before, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	require.Error(t, saveProbeSettings(t, db, map[string]string{paid: "true", interval: "1"}))
	after, err := ReadMonitorOptions(db)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.NoError(t, saveProbeSettings(t, db, map[string]string{paid: "false"}), "a stale assignment cannot block an emergency stop")
}
