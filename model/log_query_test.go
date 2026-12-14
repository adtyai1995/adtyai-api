package model

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// newLogQueryDatabase creates an isolated database on a loopback test server.
// The supplied DSNs identify the server; each test owns its database.
func newLogQueryDatabase(t *testing.T, kind string) *gorm.DB {
	t.Helper()
	if kind == "sqlite" {
		db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "logs.db")), newGormConfig(true))
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, pool.Close()) })
		return db
	}
	env := "TEST_" + strings.ToUpper(kind) + "_DSN"
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skip(env + " is not configured")
	}
	name := fmt.Sprintf("newapi_log_query_%d", time.Now().UnixNano())
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback())
	parsed.Path = "/" + name
	isolatedDSN := parsed.String()
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, admin.Exec("CREATE DATABASE ?", clause.Table{Name: name}).Error)
	t.Setenv("LOG_QUERY_TEST_DSN", isolatedDSN)
	db, _, err := chooseDB("LOG_QUERY_TEST_DSN", true)
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, pool.Close())
		assert.NoError(t, admin.Exec("DROP DATABASE ?", clause.Table{Name: name}).Error)
		adminPool, err := admin.DB()
		if assert.NoError(t, err) {
			assert.NoError(t, adminPool.Close())
		}
	})
	return db
}

// useLogQueryDatabase installs separate primary/log test databases and restores
// the package's database and cache settings after the test.
func useLogQueryDatabase(t *testing.T, db *gorm.DB, kind string) {
	t.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMemory, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	mainDB, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "main.db")), newGormConfig(true))
	require.NoError(t, err)
	require.NoError(t, mainDB.AutoMigrate(&Channel{}))
	require.NoError(t, mainDB.Create(&Channel{Id: 9, Name: "primary"}).Error)
	DB, LOG_DB = mainDB, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseType(kind))
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.MemoryCacheEnabled, common.RedisEnabled = previousMemory, previousRedis
		initCol()
		pool, err := mainDB.DB()
		if assert.NoError(t, err) {
			assert.NoError(t, pool.Close())
		}
	})
}

type logQueryRecorder struct {
	logger.Interface
	counts int
}

// Trace counts SQL count statements so pagination tests detect redundant counts
// regardless of whether the aggregate uses *, 1, or a column expression.
func (r *logQueryRecorder) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	sql, _ := fc()
	if strings.Contains(strings.ToUpper(sql), "COUNT(") {
		r.counts++
	}
	r.Interface.Trace(ctx, begin, fc, err)
}

// TestUsageLogPaginationDatabaseMatrix checks exact totals, row order, display
// IDs, ADTY user log projection, and omitted redundant counts.
func TestUsageLogPaginationDatabaseMatrix(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			db := newLogQueryDatabase(t, kind)
			useLogQueryDatabase(t, db, kind)
			versionSQL := "SELECT version()"
			if kind == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionSQL).Scan(&version).Error)
			t.Logf("usage-log database: %s %s", kind, version)
			for range 2 {
				require.NoError(t, migrateLOGDB())
			}
			for _, entry := range []Log{
				{UserId: 1, Username: "alice", CreatedAt: 100, ModelName: "model-a", RequestId: "r1", ChannelId: 9, Other: `{"admin_info":{"private":true}}`},
				{UserId: 1, Username: "alice", CreatedAt: 300, ModelName: "model-a", RequestId: "r2"},
				{UserId: 2, Username: "bob", CreatedAt: 300, ModelName: "model-b", RequestId: "r3"},
				{UserId: 1, Username: "alice", CreatedAt: 200, ModelName: "model-a", RequestId: "r4"},
				{UserId: 1, Username: "alice", CreatedAt: 300, ModelName: "model-a", RequestId: "r5"},
				{UserId: 1, Username: "alice", CreatedAt: 50, ModelName: "model-a", RequestId: "r6"},
			} {
				require.NoError(t, createLog(&entry))
			}
			for _, tc := range []struct {
				name         string
				filter       LogFilter
				user, offset int
				size         int
				requests     []string
				total        int64
				counts       int
			}{
				{"first full page", LogFilter{}, 0, 0, 2, []string{"r5", "r3"}, 6, 1},
				{"negative admin offset", LogFilter{}, 0, -3, 2, []string{"r5", "r3"}, 6, 1},
				{"middle full page", LogFilter{}, 0, 2, 2, []string{"r2", "r4"}, 6, 1},
				{"partial last page", LogFilter{}, 0, 4, 3, []string{"r1", "r6"}, 6, 0},
				{"beyond last page", LogFilter{}, 0, 8, 2, []string{}, 6, 1},
				{"empty first page", LogFilter{ModelName: "absent"}, 0, 0, 2, []string{}, 0, 0},
				{"sparse exact search", LogFilter{RequestId: "r1"}, 0, 0, 10, []string{"r1"}, 1, 0},
				{"mixed filters", LogFilter{StartTimestamp: 100, EndTimestamp: 250, Username: "alice", ModelName: "model-%", Channel: 9}, 0, 0, 10, []string{"r1"}, 1, 0},
				{"user full page", LogFilter{StartTimestamp: 100}, 1, 0, 3, []string{"r5", "r2", "r4"}, 4, 1},
				{"negative user offset", LogFilter{StartTimestamp: 100}, 1, -3, 3, []string{"r5", "r2", "r4"}, 4, 1},
				{"user last page", LogFilter{StartTimestamp: 100}, 1, 3, 3, []string{"r1"}, 4, 0},
				{"user beyond last page", LogFilter{StartTimestamp: 100}, 1, 10, 3, []string{}, 4, 1},
			} {
				t.Run(tc.name, func(t *testing.T) {
					recorder := &logQueryRecorder{Interface: logger.Default.LogMode(logger.Silent)}
					LOG_DB = db.Session(&gorm.Session{Logger: recorder})
					var entries []*Log
					var total int64
					var err error
					if tc.user == 0 {
						entries, total, err = GetAllLogs(tc.filter, tc.offset, tc.size)
					} else {
						entries, total, err = GetUserLogs(tc.user, tc.filter, tc.offset, tc.size)
					}
					require.NoError(t, err)
					assert.Equal(t, tc.total, total)
					requests := make([]string, len(entries))
					for i, entry := range entries {
						requests[i] = entry.RequestId
						if tc.user != 0 {
							assert.Equal(t, max(tc.offset, 0)+i+1, entry.Id)
							assert.NotContains(t, entry.Other, "admin_info")
							assert.Zero(t, entry.ChannelId)
						}
						if tc.user == 0 && entry.ChannelId == 9 {
							assert.Equal(t, "primary", entry.ChannelName)
						}
					}
					assert.Equal(t, tc.requests, requests)
					assert.Equal(t, tc.counts, recorder.counts, "only query an exact count when the page cannot establish the total")
				})
			}

			t.Run("stream pushdown limit and ordering", func(t *testing.T) {
				LOG_DB = db
				var streamedUser []string
				err := StreamUserLogs(context.Background(), 1, LogFilter{StartTimestamp: 100}, 2, func(log *Log) error {
					streamedUser = append(streamedUser, log.RequestId)
					return nil
				})
				require.NoError(t, err)
				assert.Equal(t, []string{"r5", "r2"}, streamedUser)

				var streamedAll []string
				err = StreamAllLogs(context.Background(), LogFilter{}, common.RoleRootUser, 3, func(log *Log) error {
					streamedAll = append(streamedAll, log.RequestId)
					return nil
				})
				require.NoError(t, err)
				assert.Equal(t, []string{"r5", "r3", "r2"}, streamedAll)
			})
		})
	}
}

func TestUserTopUpLogHidesOperatorIPOnListAndExport(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			db := newLogQueryDatabase(t, kind)
			useLogQueryDatabase(t, db, kind)
			require.NoError(t, migrateLOGDB())
			const operatorIP, ownIP = "203.0.113.9", "198.51.100.7"
			for _, entry := range []Log{
				{UserId: 1, Type: LogTypeTopup, Ip: operatorIP, RequestId: "credited", Other: `{"admin_info":{"caller_ip":"203.0.113.9"}}`},
				{UserId: 1, Type: LogTypeConsume, Ip: ownIP, RequestId: "consumed"},
			} {
				require.NoError(t, createLog(&entry))
			}
			check := func(entry *Log) {
				t.Helper()
				if entry.Type == LogTypeTopup {
					assert.Empty(t, entry.Ip)
					assert.NotContains(t, entry.Other, operatorIP)
				} else {
					assert.Equal(t, ownIP, entry.Ip)
				}
			}
			entries, total, err := GetUserLogs(1, LogFilter{}, 0, 10)
			require.NoError(t, err)
			require.EqualValues(t, 2, total)
			for _, entry := range entries {
				check(entry)
			}
			streamed := 0
			require.NoError(t, StreamUserLogs(context.Background(), 1, LogFilter{}, 10, func(entry *Log) error {
				check(entry)
				streamed++
				return nil
			}))
			assert.Equal(t, 2, streamed)
			admin, _, err := GetAllLogs(LogFilter{Type: LogTypeTopup}, 0, 10)
			require.NoError(t, err)
			require.Len(t, admin, 1)
			assert.Equal(t, operatorIP, admin[0].Ip)
			assert.Contains(t, admin[0].Other, operatorIP)
		})
	}
}

// TestUsageLogStatisticsTimeWindowsDatabaseMatrix keeps historical quota filters
// separate from the current RPM/TPM window across supported log databases.
func TestTaskUsageFactsAreProjectedOnlyWhenValidated(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			db := newLogQueryDatabase(t, kind)
			useLogQueryDatabase(t, db, kind)
			require.NoError(t, migrateLOGDB())

			const userID, tokenID, quota = 1, 7, 12345
			const legacyMarker, nestedMarker = "synthetic-debug-text", "synthetic-debug-object"
			for _, fixture := range []struct {
				requestID string
				facts     map[string]any
				rendered  string
				validated bool
			}{
				{
					requestID: "legacy-task-log",
					facts: map[string]any{
						"debug":  legacyMarker,
						"detail": map[string]string{"trace": nestedMarker},
					},
					rendered: "debug: " + legacyMarker + ", detail: " + nestedMarker,
				},
				{
					requestID: "validated-task-log",
					facts:     map[string]any{"seconds": 5, "quality": "standard"},
					rendered:  "seconds: 5, quality: standard",
					validated: true,
				},
			} {
				other := NewLogOther()
				other.SetPublic("is_task", true)
				other.SetPublic("task_id", "task-123")
				other.SetPublic("usage_facts", fixture.facts)
				if fixture.validated {
					other.SetAdmin("usage_facts_validated", true)
				}
				content := other.setContent([]*common.Message{
					common.NewMessage("Action {{action}}", map[string]any{"action": "generate"}),
					common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": fixture.rendered}),
				})
				require.NoError(t, createLog(&Log{
					UserId: userID, TokenId: tokenID, Type: LogTypeConsume, Quota: quota,
					RequestId: fixture.requestID, Content: content, Other: other.JSONString(),
				}))
			}

			checkPublic := func(t *testing.T, entries []*Log) {
				t.Helper()
				require.Len(t, entries, 2)
				for _, entry := range entries {
					assert.Equal(t, quota, entry.Quota)
					assert.Contains(t, entry.Content, "Action generate")
					var projected struct {
						IsTask       bool              `json:"is_task"`
						TaskID       string            `json:"task_id"`
						UsageFacts   map[string]any    `json:"usage_facts"`
						ContentParts []*common.Message `json:"content_parts"`
					}
					require.NoError(t, common.UnmarshalJsonStr(entry.Other, &projected))
					assert.True(t, projected.IsTask)
					assert.Equal(t, "task-123", projected.TaskID)
					assert.NotContains(t, entry.Other, "usage_facts_validated")
					require.NotEmpty(t, projected.ContentParts)
					require.NotNil(t, projected.ContentParts[0])
					assert.Equal(t, "Action generate", projected.ContentParts[0].Error())
					if entry.RequestId == "validated-task-log" {
						assert.Equal(t, map[string]any{"seconds": float64(5), "quality": "standard"}, projected.UsageFacts)
						continue
					}

					assert.Equal(t, "legacy-task-log", entry.RequestId)
					assert.NotContains(t, entry.Other, "\"usage_facts\"")
					assert.NotContains(t, entry.Content, "Billing parameters")
					assert.NotContains(t, entry.Other, "Billing parameters")
					for _, marker := range []string{legacyMarker, nestedMarker} {
						assert.NotContains(t, entry.Content, marker)
						assert.NotContains(t, entry.Other, marker)
					}
				}
			}

			t.Run("user list", func(t *testing.T) {
				entries, total, err := GetUserLogs(userID, LogFilter{}, 0, 10)
				require.NoError(t, err)
				assert.EqualValues(t, 2, total)
				checkPublic(t, entries)
			})
			t.Run("token list", func(t *testing.T) {
				entries, err := GetLogByTokenId(tokenID)
				require.NoError(t, err)
				checkPublic(t, entries)
			})
			t.Run("user export", func(t *testing.T) {
				var entries []*Log
				require.NoError(t, StreamUserLogs(context.Background(), userID, LogFilter{}, 10, func(entry *Log) error {
					entries = append(entries, entry)
					return nil
				}))
				checkPublic(t, entries)
			})
			t.Run("administrator audit", func(t *testing.T) {
				entries, _, err := GetAllLogs(LogFilter{RequestId: "legacy-task-log"}, 0, 10)
				require.NoError(t, err)
				require.Len(t, entries, 1)
				FormatAdminLogs(entries)
				assert.Contains(t, entries[0].Content, "Billing parameters")
				for _, marker := range []string{legacyMarker, nestedMarker} {
					assert.Contains(t, entries[0].Content, marker)
					assert.Contains(t, entries[0].Other, marker)
				}
			})
		})
	}
}

func TestUsageLogStatisticsTimeWindowsDatabaseMatrix(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres"} {
		t.Run(kind, func(t *testing.T) {
			db := newLogQueryDatabase(t, kind)
			useLogQueryDatabase(t, db, kind)
			require.NoError(t, migrateLOGDB())
			now := time.Now().Unix()
			for _, entry := range []Log{
				{CreatedAt: now - 300, Type: LogTypeConsume, ModelName: "model-a", Username: "alice", Quota: 7, PromptTokens: 11, CompletionTokens: 3},
				{CreatedAt: now - 1, Type: LogTypeConsume, ModelName: "model-a", Username: "alice", Quota: 13, PromptTokens: 17, CompletionTokens: 5},
				{CreatedAt: now - 1, Type: LogTypeConsume, ModelName: "model-b", Username: "bob", Quota: 19, PromptTokens: 23, CompletionTokens: 7},
				{CreatedAt: now - 1, Type: LogTypeError, ModelName: "model-a", Username: "alice", Quota: 29, PromptTokens: 31, CompletionTokens: 11},
			} {
				require.NoError(t, createLog(&entry))
			}
			for _, tc := range []struct {
				name, model string
				end         int64
				want        Stat
			}{
				{"historical quota and current rate", "model-a", now - 120, Stat{Quota: 7, Rpm: 1, Tpm: 22}},
				{"all quota excludes errors", "model-a", now, Stat{Quota: 20, Rpm: 1, Tpm: 22}},
				{"empty history keeps current rate", "model-b", now - 120, Stat{Quota: 0, Rpm: 1, Tpm: 30}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					stat, err := SumUsedQuota(LogTypeUnknown, now-3600, tc.end, tc.model, "", "", 0, "", 0)
					require.NoError(t, err)
					assert.Equal(t, tc.want, stat)
				})
			}
		})
	}
}

// logQueryIndexColumns reads declared index-key order, using relation-scoped
// catalog metadata for PostgreSQL.
func logQueryIndexColumns(t *testing.T, db *gorm.DB) map[string][]string {
	t.Helper()
	indexes, err := db.Migrator().GetIndexes(&Log{})
	require.NoError(t, err)
	columns := make(map[string][]string, len(indexes))
	for _, index := range indexes {
		columns[index.Name()] = index.Columns()
	}
	if db.Dialector.Name() == "postgres" {
		var ordered []struct{ IndexName, ColumnName string }
		require.NoError(t, db.Raw(`SELECT index_relation.relname AS index_name, attribute.attname AS column_name
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS index_relation ON index_relation.oid = index_meta.indexrelid
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS index_column(attnum, ordinal_position)
JOIN pg_catalog.pg_attribute AS attribute
  ON attribute.attrelid = index_meta.indrelid AND attribute.attnum = index_column.attnum
WHERE index_meta.indrelid = to_regclass(?)
ORDER BY index_relation.relname, index_column.ordinal_position`, "logs").Scan(&ordered).Error)
		clear(columns)
		for _, column := range ordered {
			columns[column.IndexName] = append(columns[column.IndexName], column.ColumnName)
		}
	}
	return columns
}

// TestUsageLogLegacyIndexMigrationDatabaseMatrix verifies that repeated primary
// and separate log migrations preserve expected composite indexes and stored data.
func TestUsageLogLegacyIndexMigrationDatabaseMatrix(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres"} {
		for _, storage := range []string{"primary", "separate"} {
			t.Run(kind+"/"+storage, func(t *testing.T) {
				db := newLogQueryDatabase(t, kind)
				useLogQueryDatabase(t, db, kind)
				if storage == "primary" {
					DB = db
					common.SetMainDatabaseType(common.DatabaseType(kind))
					initCol()
				}
				require.NoError(t, db.AutoMigrate(&Log{}))
				require.NoError(t, db.Exec("CREATE UNIQUE INDEX ? ON ? (?, ?)", clause.Column{Name: "fixture_request_unique"}, clause.Table{Name: "logs"}, clause.Column{Name: "request_id"}, clause.Column{Name: "username"}).Error)
				entry := Log{CreatedAt: 100, RequestId: "preserved", Quota: 17, Other: `{"preserved":true}`}
				require.NoError(t, createLog(&entry))
				originalIndexes := logQueryIndexColumns(t, db)
				for range 2 {
					if storage == "primary" {
						require.NoError(t, migrateDB())
					} else {
						require.NoError(t, migrateLOGDB())
					}
					indexes := logQueryIndexColumns(t, db)
					for _, column := range []string{"model_name", "channel_id", "username", "user_id"} {
						found := false
						for _, columns := range indexes {
							if len(columns) >= 2 && columns[0] == column && columns[1] == "created_at" {
								found = true
								break
							}
						}
						assert.True(t, found, "%s time-range searches need a matching composite index", column)
					}
					assert.Equal(t, []string{"created_at", "id"}, indexes["idx_created_at_id"])
					for name, columns := range originalIndexes {
						if name != "idx_created_at_id" {
							assert.Equal(t, columns, indexes[name], "unrelated indexes must remain unchanged")
						}
					}
					var stored Log
					require.NoError(t, db.Where("request_id = ?", entry.RequestId).First(&stored).Error)
					assert.Equal(t, entry, stored)
				}
				assert.Error(t, db.Create(&Log{RequestId: entry.RequestId}).Error, "upgrades must preserve existing uniqueness guarantees")
			})
		}
	}
}
