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
