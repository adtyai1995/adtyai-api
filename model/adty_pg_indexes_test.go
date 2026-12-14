package model

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPG18ManagedIndexStartupRefusesDrift(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for the PostgreSQL 18 migration test")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.NoError(t, db.Exec("CREATE TABLE adty_outbox_deliveries (event_key text, extra int)").Error)
	require.NoError(t, db.Exec("INSERT INTO adty_outbox_deliveries VALUES ('keep', 1)").Error)
	const name = "idx_adty_outbox_deliveries_event_key_uniq"
	for _, tc := range []struct{ name, ddl string }{
		{"missing", ""},
		{"nonunique", "CREATE INDEX %s ON adty_outbox_deliveries(event_key) WHERE event_key <> ''"},
		{"predicate", "CREATE UNIQUE INDEX %s ON adty_outbox_deliveries(event_key) WHERE event_key <> ' '"},
		{"sort", "CREATE UNIQUE INDEX %s ON adty_outbox_deliveries(event_key DESC) WHERE event_key <> ''"},
		{"nulls", "CREATE UNIQUE INDEX %s ON adty_outbox_deliveries(event_key NULLS FIRST) WHERE event_key <> ''"},
		{"include", "CREATE UNIQUE INDEX %s ON adty_outbox_deliveries(event_key) INCLUDE(extra) WHERE event_key <> ''"},
		{"expression", "CREATE UNIQUE INDEX %s ON adty_outbox_deliveries(lower(event_key)) WHERE event_key <> ''"},
		{"method", "CREATE INDEX %s ON adty_outbox_deliveries USING hash(event_key) WHERE event_key <> ''"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Exec("DROP INDEX IF EXISTS "+name).Error)
			if tc.ddl != "" {
				require.NoError(t, db.Exec(fmt.Sprintf(tc.ddl, name)).Error)
			}
			before, _, err := readIndexDefinition(db, name)
			require.NoError(t, err)
			assert.Error(t, EnsureAdtySystemEmailEventKeyUniqueIndex(db))
			after, _, err := readIndexDefinition(db, name)
			require.NoError(t, err)
			assert.Equal(t, before, after, "startup must preserve the existing definition")
		})
	}
}

func TestPG18ManagedIndexMaintenanceRetry(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for the PostgreSQL 18 migration test")
	}
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.Exec("CREATE TABLE adty_outbox_deliveries (id int PRIMARY KEY, event_key text)").Error)
	const name = "idx_adty_outbox_deliveries_event_key_uniq"
	require.NoError(t, db.Exec("CREATE INDEX "+name+" ON adty_outbox_deliveries(event_key)").Error)
	require.NoError(t, db.Exec("COMMENT ON INDEX "+name+" IS 'adty managed index: "+name+"'").Error)
	require.NoError(t, db.Exec("INSERT INTO adty_outbox_deliveries VALUES (1, 'duplicate'), (2, 'duplicate')").Error)
	before, _, err := readIndexDefinition(db, name)
	require.NoError(t, err)
	specs := []adtyHotPathIndexSpec{adtyOutboxEventKeyUniqueIndexSpec}
	require.Error(t, maintainPGIndexes(db, specs))
	after, _, err := readIndexDefinition(db, name)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var ids []int
	require.NoError(t, db.Raw("SELECT id FROM adty_outbox_deliveries WHERE event_key = 'duplicate' ORDER BY id").Scan(&ids).Error)
	assert.Equal(t, []int{1, 2}, ids)
	const invalidIndexes = "SELECT count(*) FROM pg_index WHERE indrelid = 'adty_outbox_deliveries'::regclass AND NOT indisvalid"
	var invalid int
	require.NoError(t, db.Raw(invalidIndexes).Scan(&invalid).Error)
	assert.Zero(t, invalid, "a failed build must not leave a unique candidate that can constrain writers")
	require.NoError(t, db.Exec("UPDATE adty_outbox_deliveries SET event_key = 'different' WHERE id = 2").Error)
	require.NoError(t, maintainPGIndexes(db, specs))
	require.NoError(t, maintainPGIndexes(db, specs))
	require.NoError(t, EnsureAdtySystemEmailEventKeyUniqueIndex(db))
	require.NoError(t, db.Raw(invalidIndexes).Scan(&invalid).Error)
	assert.Zero(t, invalid)
	require.NoError(t, db.Exec("INSERT INTO adty_outbox_deliveries VALUES (3, ''), (4, '')").Error)
	require.Error(t, db.Exec("INSERT INTO adty_outbox_deliveries VALUES (5, 'duplicate')").Error)
}

func TestPG18ManagedLogIndexesAcrossDatabases(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for the PostgreSQL 18 migration test")
	}
	primary, logs := openIsolatedPG18Schema(t, dsn), openIsolatedPG18Schema(t, dsn)
	t.Setenv("SQL_DSN", primary.Dialector.(*postgres.Dialector).DSN)
	t.Setenv("LOG_SQL_DSN", logs.Dialector.(*postgres.Dialector).DSN)
	previous := LOG_DB
	LOG_DB = logs
	t.Cleanup(func() { LOG_DB = previous })
	require.NoError(t, migrateLOGDB())
	require.NoError(t, logs.Exec("INSERT INTO logs (id, user_id, created_at) VALUES (19, 25, 100)").Error)
	require.NoError(t, logs.Exec("DROP INDEX idx_logs_user_time").Error)
	require.NoError(t, logs.Exec("CREATE INDEX idx_logs_user_time ON logs(user_id, created_at)").Error)
	require.NoError(t, logs.Exec("DROP INDEX idx_audit_category_time_id").Error)
	require.Error(t, migrateLOGDB(), "existing audit table must stop before GORM can create its tagged index")
	assert.False(t, logs.Migrator().HasIndex(&AuditLog{}, "idx_audit_category_time_id"))
	old, _, err := readIndexDefinition(logs, "idx_logs_user_time")
	require.NoError(t, err)
	require.Error(t, EnsureLogCompositeIndexes(logs))
	preserved, _, err := readIndexDefinition(logs, "idx_logs_user_time")
	require.NoError(t, err)
	assert.Equal(t, old, preserved)
	require.NoError(t, MaintainManagedIndexes(context.Background()))
	require.NoError(t, migrateLOGDB())
	require.NoError(t, migrateLOGDB())
	assert.False(t, primary.Migrator().HasTable(&Log{}))
	actual, _, err := readIndexDefinition(logs, "idx_logs_user_time")
	require.NoError(t, err)
	assert.Contains(t, actual, "(user_id, created_at, id)")
	var id int
	require.NoError(t, logs.Raw("SELECT id FROM logs WHERE user_id = 25 AND created_at = 100").Scan(&id).Error)
	assert.Equal(t, 19, id)
}

func TestPG18ManagedIndexUpgradeBoundaries(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for the PostgreSQL 18 migration test")
	}
	t.Run("quoted_schema", func(t *testing.T) {
		db := openIsolatedPG18Schema(t, dsn)
		tx := db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		var base string
		require.NoError(t, tx.Raw("SELECT current_schema()").Scan(&base).Error)
		// base is the schema generated by openIsolatedPG18Schema.
		quoted := fmt.Sprintf(`"%s Case"`, base)
		require.NoError(t, tx.Exec("CREATE SCHEMA "+quoted).Error)
		require.NoError(t, tx.Exec("SET LOCAL search_path TO "+quoted).Error)
		require.NoError(t, tx.Exec("CREATE TABLE adty_outbox_deliveries(event_key text)").Error)
		require.NoError(t, tx.Exec("CREATE UNIQUE INDEX idx_adty_outbox_deliveries_event_key_uniq ON adty_outbox_deliveries(event_key) WHERE event_key <> ''").Error)
		require.NoError(t, EnsureAdtySystemEmailEventKeyUniqueIndex(tx))
	})
	t.Run("repurposed_legacy_name", func(t *testing.T) {
		db := openIsolatedPG18Schema(t, dsn)
		require.NoError(t, db.Exec("CREATE TABLE adty_withdrawals(id bigint PRIMARY KEY, account_no text, domain text, status text, site_id bigint, external_ref text)").Error)
		const legacy = "idx_adty_withdrawals_site_owner_acct_norm"
		require.NoError(t, db.Exec("CREATE UNIQUE INDEX "+legacy+" ON adty_withdrawals(external_ref)").Error)
		require.NoError(t, db.Exec("INSERT INTO adty_withdrawals(id, external_ref) VALUES (1, 'retained')").Error)
		before, _, err := readIndexDefinition(db, legacy)
		require.NoError(t, err)
		assert.Error(t, maintainPGIndexes(db, partnerWithdrawalSpecs))
		after, _, err := readIndexDefinition(db, legacy)
		require.NoError(t, err)
		assert.Equal(t, before, after)
		require.Error(t, db.Exec("INSERT INTO adty_withdrawals(id, external_ref) VALUES (2, 'retained')").Error)
	})
	t.Run("missing_index_column", func(t *testing.T) {
		db := openIsolatedPG18Schema(t, dsn)
		previous := LOG_DB
		LOG_DB = db
		t.Cleanup(func() { LOG_DB = previous })
		require.NoError(t, migrateLOGDB())
		require.NoError(t, db.Exec("INSERT INTO logs(id, request_id) VALUES (7, 'preserved')").Error)
		require.NoError(t, db.Exec("ALTER TABLE logs DROP COLUMN upstream_request_id").Error)
		err := migrateLOGDB()
		require.ErrorContains(t, err, "maintain-indexes")
		require.True(t, db.Migrator().HasColumn(&Log{}, "upstream_request_id"))
		require.False(t, db.Migrator().HasIndex(&Log{}, "idx_logs_upstream_request_id"))
		require.NoError(t, maintainPGIndexes(db, logManagedIndexSpecs()))
		require.NoError(t, migrateLOGDB())
		var id int
		require.NoError(t, db.Raw("SELECT id FROM logs WHERE request_id = 'preserved'").Scan(&id).Error)
		assert.Equal(t, 7, id)
	})
	t.Run("repurposed_canonical_name", func(t *testing.T) {
		db := openIsolatedPG18Schema(t, dsn)
		require.NoError(t, db.Exec("CREATE TABLE logs(id bigint PRIMARY KEY, user_id bigint, created_at bigint, request_id text)").Error)
		const name = "idx_logs_user_time"
		require.NoError(t, db.Exec("CREATE UNIQUE INDEX "+name+" ON logs(request_id)").Error)
		require.NoError(t, db.Exec("INSERT INTO logs VALUES (1, 9, 100, 'retained')").Error)
		before, _, err := readIndexDefinition(db, name)
		require.NoError(t, err)
		assert.Error(t, maintainPGIndexes(db, []adtyHotPathIndexSpec{logCompositeIndexSpecs[3]}))
		after, _, err := readIndexDefinition(db, name)
		require.NoError(t, err)
		assert.Equal(t, before, after)
		require.Error(t, db.Exec("INSERT INTO logs VALUES (2, 9, 100, 'retained')").Error)
	})
	t.Run("multiple_tables_missing_index_columns", func(t *testing.T) {
		db := openIsolatedPG18Schema(t, dsn)
		previous := LOG_DB
		LOG_DB = db
		t.Cleanup(func() { LOG_DB = previous })
		require.NoError(t, migrateLOGDB())
		require.NoError(t, db.Exec("INSERT INTO logs(id, request_id) VALUES (7, 'preserved')").Error)
		require.NoError(t, db.Exec("ALTER TABLE audit_logs DROP COLUMN approval_ref").Error)
		require.NoError(t, db.Exec("ALTER TABLE logs DROP COLUMN upstream_request_id").Error)
		require.ErrorContains(t, migrateLOGDB(), "maintain-indexes")
		require.True(t, db.Migrator().HasColumn(&AuditLog{}, "approval_ref"))
		require.True(t, db.Migrator().HasColumn(&Log{}, "upstream_request_id"))
		require.NoError(t, maintainPGIndexes(db, logManagedIndexSpecs()))
		require.NoError(t, migrateLOGDB())
		var id int
		require.NoError(t, db.Raw("SELECT id FROM logs WHERE request_id = 'preserved'").Scan(&id).Error)
		assert.Equal(t, 7, id)
	})
}

func TestPG18IntegratedStartupWithSeparateLogs(t *testing.T) {
	primaryDSN := os.Getenv("ADTY_TEST_PG18_DSN")
	logDSN := os.Getenv("ADTY_TEST_PG_LOG_DSN")
	if primaryDSN == "" || logDSN == "" {
		t.Skip("separate PostgreSQL 18 primary and log databases required")
	}
	primary, logs := openIsolatedPG18Schema(t, primaryDSN), openIsolatedPG18Schema(t, logDSN)
	var databaseNames []string
	for _, db := range []*gorm.DB{primary, logs} {
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		var name string
		require.NoError(t, db.Raw("SELECT current_database()").Scan(&name).Error)
		databaseNames = append(databaseNames, name)
	}
	require.NotEqual(t, databaseNames[0], databaseNames[1])
	oldDB, oldLogs := DB, LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogs
		common.SetDatabaseTypes(oldMain, oldLog)
		initCol()
		ResetAdtyTableExistsCache()
	})
	t.Setenv("LOG_SQL_DSN", logDSN)
	DB, LOG_DB = primary, logs
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	initCol()
	ResetAdtyTableExistsCache()
	catalog := func(db *gorm.DB) []string {
		t.Helper()
		var names []string
		require.NoError(t, db.Raw(`SELECT tablename FROM pg_catalog.pg_tables WHERE schemaname = current_schema() ORDER BY tablename`).Scan(&names).Error)
		return names
	}
	for pass := 1; pass <= 2; pass++ {
		require.NoError(t, migrateDB())
		require.NoError(t, migrateLOGDB())
		tables := catalog(primary)
		require.Contains(t, tables, "adty_team_price_rules")
		require.Contains(t, tables, "adty_site_debt_repayments")
		require.NotContains(t, tables, "setups")
		require.NotContains(t, tables, "audit_logs")
		require.NotContains(t, tables, "logs")
		require.Len(t, tables, 66, "startup %d: %v", pass, tables)
		require.Equal(t, []string{"audit_logs", "logs"}, catalog(logs))
		if pass == 1 {
			require.NoError(t, primary.Create(&Option{Key: "startup.sample", Value: "retained"}).Error)
		}
		var count int64
		require.NoError(t, primary.Model(&Option{}).Where(`"key" = ? AND value = ?`, "startup.sample", "retained").Count(&count).Error)
		require.EqualValues(t, 1, count)
	}
}

func TestAdtyPgIndexesAllTablesAndColumnsExist(t *testing.T) {
	primaryDSN := fmt.Sprintf("file:%s_primary?mode=memory&cache=shared", t.Name())
	primaryDB, err := gorm.Open(sqlite.Open(primaryDSN), &gorm.Config{})
	require.NoError(t, err)
	primarySQL, err := primaryDB.DB()
	require.NoError(t, err)
	primarySQL.SetMaxOpenConns(1)

	logDSN := fmt.Sprintf("file:%s_log?mode=memory&cache=shared", t.Name())
	logDB, err := gorm.Open(sqlite.Open(logDSN), &gorm.Config{})
	require.NoError(t, err)
	logSQL, err := logDB.DB()
	require.NoError(t, err)
	logSQL.SetMaxOpenConns(1)

	oldDB := DB
	oldLogDB := LOG_DB
	DB = primaryDB
	LOG_DB = logDB
	ResetAdtyTableExistsCache()
	t.Setenv("LOG_SQL_DSN", "postgres://separate-log-db")
	t.Cleanup(func() {
		DB = oldDB
		LOG_DB = oldLogDB
		ResetAdtyTableExistsCache()
		_ = primarySQL.Close()
		_ = logSQL.Close()
	})

	require.NoError(t, migrateDB())
	require.NoError(t, migrateLOGDB())

	var primaryTables []string
	require.NoError(t, primaryDB.Raw("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name").Scan(&primaryTables).Error)
	var logTables []string
	require.NoError(t, logDB.Raw("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name").Scan(&logTables).Error)

	t.Logf("PRIMARY_DB_TABLE_COUNT=%d: %s", len(primaryTables), strings.Join(primaryTables, ", "))
	t.Logf("LOG_DB_TABLE_COUNT=%d: %s", len(logTables), strings.Join(logTables, ", "))
	assert.LessOrEqual(t, len(primaryTables), 75, "primary DB table count must be <= 75")
	assert.Equal(t, []string{"audit_logs", "logs"}, logTables)

	primarySet := make(map[string]map[string]bool, len(primaryTables))
	for _, tbl := range primaryTables {
		var cols []struct {
			Name string `gorm:"column:name"`
		}
		require.NoError(t, primaryDB.Raw("PRAGMA table_info("+tbl+")").Scan(&cols).Error)
		colSet := make(map[string]bool, len(cols))
		for _, c := range cols {
			colSet[c.Name] = true
		}
		primarySet[tbl] = colSet
	}

	var existingIndexes []string
	require.NoError(t, primaryDB.Raw("SELECT name FROM sqlite_master WHERE type='index'").Scan(&existingIndexes).Error)
	indexSet := make(map[string]bool, len(existingIndexes))
	for _, idx := range existingIndexes {
		indexSet[idx] = true
	}

	// Verify 100% of adtyHotPathIndexSpecs point to existing tables and columns, and were installed.
	identRe := regexp.MustCompile(`[a-z_][a-z0-9_]*`)
	sqlKeywords := map[string]bool{
		"and": true, "or": true, "not": true, "in": true, "is": true,
		"null": true, "true": true, "false": true,
	}
	quotedLitRe := regexp.MustCompile(`'[^']*'`)

	specs := adtyHotPathIndexSpecs()
	seenNames := make(map[string]bool, len(specs))
	for _, spec := range specs {
		assert.False(t, seenNames[spec.indexName], "duplicate index name %s", spec.indexName)
		seenNames[spec.indexName] = true

		cols, tableExists := primarySet[spec.table]
		require.True(t, tableExists, "index %s references missing table %q", spec.indexName, spec.table)
		for _, col := range spec.columns {
			assert.True(t, cols[col], "index %s references missing column %s.%s", spec.indexName, spec.table, col)
		}
		if spec.predicateCol != "" {
			assert.True(t, cols[spec.predicateCol], "index %s references missing predicate column %s.%s", spec.indexName, spec.table, spec.predicateCol)
		}
		if spec.whereClause != "" {
			stripped := quotedLitRe.ReplaceAllString(spec.whereClause, " ")
			for _, tok := range identRe.FindAllString(strings.ToLower(stripped), -1) {
				if sqlKeywords[tok] {
					continue
				}
				assert.True(t, cols[tok], "index %s WHERE clause references missing column %s.%s (clause: %s)", spec.indexName, spec.table, tok, spec.whereClause)
			}
		}
		assert.True(t, indexSet[spec.indexName], "index %s was not installed on table %s", spec.indexName, spec.table)
	}

	// Verify partial unique index ux_referral_affiliates_invite_code allows multiple empty invite codes
	// (subsite affiliates) while rejecting duplicate non-empty invite codes (main-site affiliates).
	require.NoError(t, primaryDB.Create(&ReferralAffiliate{SiteId: 1, UserId: 101, InviteCode: ""}).Error)
	require.NoError(t, primaryDB.Create(&ReferralAffiliate{SiteId: 1, UserId: 102, InviteCode: ""}).Error)
	require.NoError(t, primaryDB.Create(&ReferralAffiliate{SiteId: 0, UserId: 201, InviteCode: "UNIQCODE1"}).Error)
	dupErr := primaryDB.Create(&ReferralAffiliate{SiteId: 0, UserId: 202, InviteCode: "UNIQCODE1"}).Error
	assert.Error(t, dupErr, "duplicate non-empty invite_code must be rejected by ux_referral_affiliates_invite_code")

	// Also verify EnsureAdtySystemEmailEventKeyUniqueIndex and repeated EnsureAdtyHotPathIndexes stay idempotent.
	require.NoError(t, EnsureAdtySystemEmailEventKeyUniqueIndex(primaryDB))
	require.NoError(t, EnsureAdtyHotPathIndexes(primaryDB))

	// Verify MigrateAuditLogs installed idx_audit_category_time_id on the separate LOG_DB.
	var logIndexes []string
	require.NoError(t, logDB.Raw("SELECT name FROM sqlite_master WHERE type='index'").Scan(&logIndexes).Error)
	assert.Contains(t, logIndexes, "idx_audit_category_time_id")

	sort.Strings(primaryTables)
	assert.Contains(t, primaryTables, "adty_team_price_rules")
	assert.Contains(t, primaryTables, "adty_site_debt_repayments")
	assert.Len(t, primaryTables, 66)
}

func TestAdtyPgIndexesValidateTableAndColumnOrder(t *testing.T) {
	openMem := func(suffix string) *gorm.DB {
		t.Helper()
		db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s_%s?mode=memory&cache=shared", t.Name(), suffix)), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
		return db
	}

	// 1) Hot-path index on wrong table must fail explicitly.
	t.Run("hotpath_wrong_table_fails", func(t *testing.T) {
		db := openMem("hot_wrong_table")
		require.NoError(t, db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, quota_pending INTEGER)").Error)
		require.NoError(t, db.Exec("CREATE TABLE other_tbl (id INTEGER PRIMARY KEY)").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_users_quota_pending_nonzero ON other_tbl (id)").Error)
		err := ensureAdtyHotPathIndexSpecs(db, []adtyHotPathIndexSpec{
			{table: "users", indexName: "idx_users_quota_pending_nonzero", columns: []string{"id"}, whereClause: "quota_pending <> 0"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "belongs to table")
	})

	// 2) Hot-path index with wrong column order must fail explicitly.
	t.Run("hotpath_wrong_column_order_fails", func(t *testing.T) {
		db := openMem("hot_wrong_cols")
		require.NoError(t, db.Exec("CREATE TABLE adty_fund_allocations (id INTEGER PRIMARY KEY, user_id INTEGER, batch_id INTEGER, held INTEGER, settled INTEGER)").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_adty_fund_alloc_open_holds ON adty_fund_allocations (batch_id, user_id)").Error)
		err := ensureAdtyHotPathIndexSpecs(db, []adtyHotPathIndexSpec{
			{table: "adty_fund_allocations", indexName: "idx_adty_fund_alloc_open_holds", columns: []string{"user_id", "batch_id"}, whereClause: "held > settled"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "has columns")
	})

	// 3) Log composite index preserves legacy 2-col prefix, rejects wrong table, and rejects swapped 3-col order.
	t.Run("log_index_preserves_prefix_and_rejects_conflicts", func(t *testing.T) {
		db := openMem("log_upgrade")
		require.NoError(t, db.Exec("CREATE TABLE logs (id INTEGER PRIMARY KEY, model_name TEXT, channel_id INTEGER, username TEXT, user_id INTEGER, token_id INTEGER, created_at INTEGER)").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_logs_user_time ON logs (user_id, created_at)").Error)
		require.Error(t, EnsureLogCompositeIndexes(db))
		loaded, err := loadExistingSchemaIndexes(db)
		require.NoError(t, err)
		assert.Equal(t, []string{"user_id", "created_at"}, loaded["idx_logs_user_time"].Columns)

		// Wrong 3-column order must halt migration instead of skipping or silently dropping.
		require.NoError(t, db.Exec("DROP INDEX idx_logs_user_time").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_logs_user_time ON logs (created_at, user_id, id)").Error)
		err = EnsureLogCompositeIndexes(db)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected columns")

		// Same index name on another table must halt migration and never drop the foreign index.
		require.NoError(t, db.Exec("DROP INDEX idx_logs_user_time").Error)
		require.NoError(t, db.Exec("CREATE TABLE other_logs (id INTEGER PRIMARY KEY, user_id INTEGER, created_at INTEGER)").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_logs_user_time ON other_logs (user_id, created_at)").Error)
		err = EnsureLogCompositeIndexes(db)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "belongs to table")
		loadedAfter, err := loadExistingSchemaIndexes(db)
		require.NoError(t, err)
		assert.Equal(t, "other_logs", loadedAfter["idx_logs_user_time"].Table)
	})
}

func TestPG18MidjourneyIndexUpgrade(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("requires isolated PG18")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.Equal(t, 18, version/10000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.NoError(t, migrateManagedModels(db, &Task{}))
	require.NoError(t, db.Create(&Task{Platform: "mj", TaskID: "queued", Progress: "0%"}).Error)
	const name = "idx_tasks_mj_unfinished"
	check := func() {
		t.Helper()
		ddl, _, err := readIndexDefinition(db, name)
		require.NoError(t, err)
		require.Contains(t, ddl, "'mj'")
		require.NoError(t, migrateManagedModels(db, &Task{}))
	}
	check()
	require.NoError(t, db.Exec("DROP INDEX "+name).Error)
	require.NoError(t, db.Exec("CREATE INDEX "+name+" ON tasks(id) WHERE platform='midjourney' AND progress <> '100%'").Error)
	require.Error(t, migrateManagedModels(db, &Task{}))
	for range 2 {
		require.NoError(t, maintainPGIndexes(db, specsByTable(primaryManagedIndexSpecs())["tasks"]))
	}
	check()
	var task Task
	require.NoError(t, db.Where("task_id = ?", "queued").First(&task).Error)
	assert.Equal(t, "0%", task.Progress)
}
