package model

import (
	"errors"
	"maps"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

func setupTestOptionDB(t *testing.T, driver gorm.Dialector) *gorm.DB {
	t.Helper()
	previousDB := DB
	previousType := common.MainDatabaseType()
	previousRegistry := jsplugin.DefaultRegistry
	previousTaskPluginEnabled := constant.TaskPluginEnabled
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = previousRegistry
		constant.TaskPluginEnabled = previousTaskPluginEnabled
	})
	previousGeneral := *operation_setting.GetGeneralSetting()
	common.OptionMapRWMutex.Lock()
	previousOptions := maps.Clone(common.OptionMap)
	previousCurrency := common.DisplayInCurrencyEnabled
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.DisplayInCurrencyEnabled = previousCurrency
		if gs, ok := config.GlobalConfig.Get("general_setting").(*operation_setting.GeneralSetting); ok && gs != nil {
			*gs = previousGeneral
		}
		common.OptionMapRWMutex.Unlock()
		DB = previousDB
		common.SetMainDatabaseType(previousType)
		initCol()
	})
	db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "quota_display_test_"}})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		assert.NoError(t, db.Migrator().DropTable(&Option{}, &AuditIntent{}))
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&Option{}, &AuditIntent{}))
	DB = db
	common.SetMainDatabaseType(common.DatabaseType(driver.Name()))
	initCol()
	return db
}

// User decision B13: legacy display inputs must normalize to fixed USD across
// atomic writes, audited writes and reloads, without changing payment FX.
func TestQuotaDisplayTypeNormalizesLegacyModesToUSD(t *testing.T) {
	setupTestOptionDB(t, sqlite.Open(":memory:"))
	InitOptionMap()

	// 1. Updating both keys simultaneously (as the web settings form does)
	err := UpdateOptionsBulk(map[string]string{
		"general_setting.quota_display_type": "CNY",
		"DisplayInCurrencyEnabled":           "true",
	})
	require.NoError(t, err)
	require.Equal(t, "USD", operation_setting.GetQuotaDisplayType(), "Bulk update must normalize legacy display modes")

	// 2. loadOptionsFromDatabase / InitOptionMap (simulating container restart)
	// Both compatibility keys must retain the fixed USD policy after reload.
	InitOptionMap()
	require.Equal(t, "USD", operation_setting.GetQuotaDisplayType(), "Startup init must retain USD")

	// 3. Updating via ADTY's UpdateOptionWithAudit (HTTP PUT /api/option/ path)
	err = UpdateOptionWithAudit("general_setting.quota_display_type", "CUSTOM", AuditLog{
		EventId:   "test-quota-display-audit-1",
		CreatedAt: time.Now().Unix(),
		Action:    "option.update",
		Content:   "update quota display type",
	})
	require.NoError(t, err)
	require.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
	require.True(t, common.DisplayInCurrencyEnabled)

	// 4. A stale legacy flag cannot switch currency display back to raw tokens.
	err = UpdateOption("DisplayInCurrencyEnabled", "false")
	require.NoError(t, err)
	require.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
	require.True(t, common.DisplayInCurrencyEnabled)

	// 5. The legacy true flag also retains USD.
	err = UpdateOption("DisplayInCurrencyEnabled", "true")
	require.NoError(t, err)
	require.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
}

func TestQuotaDisplayTypeDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			}
			db := setupTestOptionDB(t, driver)
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)

			// A fresh database has no legacy row to update yet.
			require.NoError(t, UpdateOption("general_setting.quota_display_type", "CNY"))
			for _, enabled := range []string{"true", "false", "true"} {
				require.NoError(t, UpdateOption("DisplayInCurrencyEnabled", enabled))
				before := operation_setting.GetQuotaDisplayType()
				assert.Equal(t, "USD", before)
				loadOptionsFromDatabase()
				assert.Equal(t, before, operation_setting.GetQuotaDisplayType(), "legacy updates survive reload")
			}

			// Existing inconsistent rows must load correctly in either DB order,
			// without writing back from the reload handler.
			for _, descending := range []bool{false, true} {
				require.NoError(t, db.Save(&Option{Key: "general_setting.quota_display_type", Value: "CNY"}).Error)
				require.NoError(t, db.Save(&Option{Key: "DisplayInCurrencyEnabled", Value: "false"}).Error)
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register("quota_load_order", func(tx *gorm.DB) {
					if tx.Statement.Table == "quota_display_test_options" {
						tx.Statement.AddClause(clause.OrderBy{Columns: []clause.OrderByColumn{{Column: clause.Column{Name: "key"}, Desc: descending}}})
					}
				}))
				loadOptionsFromDatabase()
				require.NoError(t, db.Callback().Query().Remove("quota_load_order"))
				assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
				assert.True(t, common.DisplayInCurrencyEnabled)
				assert.Equal(t, "true", common.OptionMap["DisplayInCurrencyEnabled"])
				var legacy Option
				require.NoError(t, db.Where(&Option{Key: "DisplayInCurrencyEnabled"}).First(&legacy).Error)
				assert.Equal(t, "false", legacy.Value, "reload must not write to the database")
			}

			for _, bulk := range []bool{false, true} {
				for _, display := range []string{"CNY", "CUSTOM", "USD", "TOKENS"} {
					t.Run(display+"/bulk="+strconv.FormatBool(bulk), func(t *testing.T) {
						const key = "general_setting.quota_display_type"
						currency := true
						require.NoError(t, UpdateOption("DisplayInCurrencyEnabled", strconv.FormatBool(!currency)))
						if bulk {
							values := map[string]string{key: display, "DisplayInCurrencyEnabled": strconv.FormatBool(!currency)}
							original := maps.Clone(values)
							require.NoError(t, UpdateOptionsBulk(values))
							assert.Equal(t, original, values, "do not mutate the caller's input")
						} else {
							require.NoError(t, UpdateOption(key, display))
						}
						var legacy, modern Option
						require.NoError(t, db.Where(&Option{Key: "DisplayInCurrencyEnabled"}).First(&legacy).Error)
						require.NoError(t, db.Where(&Option{Key: key}).First(&modern).Error)
						assert.Equal(t, "USD", modern.Value)
						assert.Equal(t, strconv.FormatBool(currency), legacy.Value)
						for _, rows := range [][]Option{{legacy, modern}, {modern, legacy}} {
							for _, row := range rows {
								require.NoError(t, updateOptionMap(row.Key, row.Value))
							}
							assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
							assert.Equal(t, currency, common.DisplayInCurrencyEnabled)
						}
						loadOptionsFromDatabase()
						InitOptionMap()
						assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
						assert.Equal(t, strconv.FormatBool(currency), common.OptionMap["DisplayInCurrencyEnabled"])
					})
				}
			}

			// Reject the second save to prove both rows roll back together.
			require.NoError(t, UpdateOption("general_setting.quota_display_type", "TOKENS"))
			// Seed genuine pre-upgrade rows. The failed upgrade must leave both
			// stored values intact while runtime display remains normalized.
			require.NoError(t, db.Save(&Option{Key: "general_setting.quota_display_type", Value: "TOKENS"}).Error)
			require.NoError(t, db.Save(&Option{Key: "DisplayInCurrencyEnabled", Value: "false"}).Error)
			loadOptionsFromDatabase()
			writes := 0
			require.NoError(t, db.Callback().Create().Before("gorm:create").Register("quota_save_failure", func(tx *gorm.DB) {
				if tx.Statement.Table == "quota_display_test_options" {
					writes++
					if writes == 2 {
						tx.AddError(errors.New("injected second save failure"))
					}
				}
			}))
			assert.Error(t, UpdateOption("general_setting.quota_display_type", "CNY"))
			require.NoError(t, db.Callback().Create().Remove("quota_save_failure"))
			assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
			var stored Option
			require.NoError(t, db.Where(&Option{Key: "general_setting.quota_display_type"}).First(&stored).Error)
			assert.Equal(t, "TOKENS", stored.Value)
			var legacy Option
			require.NoError(t, db.Where(&Option{Key: "DisplayInCurrencyEnabled"}).First(&legacy).Error)
			assert.Equal(t, "false", legacy.Value)
			assert.True(t, common.DisplayInCurrencyEnabled)
			assert.Equal(t, "true", common.OptionMap["DisplayInCurrencyEnabled"])
		})
	}
}

func TestQuotaDisplayConcurrentUpdatesAndReload(t *testing.T) {
	t.Run("concurrent_updates", func(t *testing.T) {
		db := setupTestOptionDB(t, sqlite.Open(":memory:"))
		require.NoError(t, UpdateOption("general_setting.quota_display_type", "CNY"))
		entered, release := make(chan struct{}), make(chan struct{})
		var paused atomic.Bool
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("quota_pause", func(tx *gorm.DB) {
			if tx.Statement.Table == "quota_display_test_options" && paused.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
		}))
		defer db.Callback().Create().Remove("quota_pause")
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- UpdateOption("DisplayInCurrencyEnabled", "false") }()
		<-entered
		go func() { second <- UpdateOption("DisplayInCurrencyEnabled", "true") }()
		time.Sleep(50 * time.Millisecond)
		close(release)
		require.NoError(t, <-first)
		require.NoError(t, <-second)
		assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
		var stored Option
		require.NoError(t, db.Where(&Option{Key: "general_setting.quota_display_type"}).First(&stored).Error)
		assert.Equal(t, "USD", stored.Value)
		assert.True(t, common.DisplayInCurrencyEnabled)
	})

	t.Run("concurrent_reload", func(t *testing.T) {
		db := setupTestOptionDB(t, sqlite.Open(":memory:"))
		require.NoError(t, UpdateOption("general_setting.quota_display_type", "TOKENS"))
		entered, release := make(chan struct{}), make(chan struct{})
		var paused atomic.Bool
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("quota_reload_pause", func(tx *gorm.DB) {
			if tx.Statement.Table == "quota_display_test_options" && paused.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
		}))
		defer db.Callback().Query().Remove("quota_reload_pause")
		reloaded, updated := make(chan struct{}, 1), make(chan error, 1)
		go func() {
			loadOptionsFromDatabase()
			reloaded <- struct{}{}
		}()
		<-entered
		go func() { updated <- UpdateOption("general_setting.quota_display_type", "CNY") }()
		time.Sleep(50 * time.Millisecond)
		close(release)
		<-reloaded
		require.NoError(t, <-updated)
		assert.Equal(t, "USD", operation_setting.GetQuotaDisplayType())
		assert.Equal(t, "USD", common.OptionMap["general_setting.quota_display_type"])
		assert.True(t, common.DisplayInCurrencyEnabled)
		var stored Option
		require.NoError(t, db.Where(&Option{Key: "general_setting.quota_display_type"}).First(&stored).Error)
		assert.Equal(t, "USD", stored.Value)
	})
}
