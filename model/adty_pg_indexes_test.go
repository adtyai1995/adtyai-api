package model

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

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
	assert.Equal(t, 64, len(primaryTables))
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

	// 3) Log composite index upgrades legacy 2-col prefix, rejects wrong table, and rejects swapped 3-col order.
	t.Run("log_index_prefix_upgrade_and_conflict_rejection", func(t *testing.T) {
		db := openMem("log_upgrade")
		require.NoError(t, db.Exec("CREATE TABLE logs (id INTEGER PRIMARY KEY, model_name TEXT, channel_id INTEGER, username TEXT, user_id INTEGER, token_id INTEGER, created_at INTEGER)").Error)
		require.NoError(t, db.Exec("CREATE INDEX idx_logs_user_time ON logs (user_id, created_at)").Error)
		require.NoError(t, EnsureLogCompositeIndexes(db))
		loaded, err := loadExistingSchemaIndexes(db)
		require.NoError(t, err)
		assert.Equal(t, []string{"user_id", "created_at", "id"}, loaded["idx_logs_user_time"].Columns)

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
