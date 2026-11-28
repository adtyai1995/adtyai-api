package model

import (
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AdtySchemaMigration records one-time historical data backfills and dedupe
// steps so startup does not re-scan full tables on every restart (S03-P2-01).
type AdtySchemaMigration struct {
	Key       string `gorm:"primaryKey;type:varchar(96)"`
	AppliedAt int64  `gorm:"not null"`
}

func (AdtySchemaMigration) TableName() string { return "adty_schema_migrations" }

func ensureAdtySchemaMigrationTable(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return db.AutoMigrate(&AdtySchemaMigration{})
}

func isAdtyMigrationApplied(db *gorm.DB, key string) (bool, error) {
	if db == nil || key == "" {
		return false, nil
	}
	hasTable, err := AdtyTableExists(db, &AdtySchemaMigration{})
	if err != nil || !hasTable {
		return false, err
	}
	var marker int
	res := db.Model(&AdtySchemaMigration{}).Select("1").Where("key = ?", key).Limit(1).Scan(&marker)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func markAdtyMigrationApplied(db *gorm.DB, key string) error {
	if db == nil || key == "" {
		return nil
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&AdtySchemaMigration{
		Key:       key,
		AppliedAt: time.Now().Unix(),
	}).Error
}

func runAdtyMigrationOnce(db *gorm.DB, key string, fn func(*gorm.DB) error) error {
	if db == nil {
		return nil
	}
	if err := ensureAdtySchemaMigrationTable(db); err != nil {
		return err
	}
	applied, err := isAdtyMigrationApplied(db, key)
	if err != nil {
		return err
	}
	if applied {
		return nil
	}
	if err := fn(db); err != nil {
		return err
	}
	return markAdtyMigrationApplied(db, key)
}

type adtyHotPathIndexSpec struct {
	table       string
	indexName   string
	columns     []string
	whereClause string
}

// EnsureAdtyHotPathIndexes installs all high-frequency partial and composite
// indexes required for PostgreSQL hot paths and background scanners (S03-P1-07 / S03-P2-05).
func EnsureAdtyHotPathIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	specs := []adtyHotPathIndexSpec{
		{table: "users", indexName: "idx_users_quota_pending_nonzero", columns: []string{"id"}, whereClause: "quota_pending <> 0"},
		{table: "tokens", indexName: "idx_tokens_quota_pending_nonzero", columns: []string{"id"}, whereClause: "quota_pending <> 0"},
		{table: "adty_fund_allocations", indexName: "idx_adty_fund_alloc_open_holds", columns: []string{"user_id", "batch_id"}, whereClause: "held > settled"},
		{table: "adty_anomaly_dispositions", indexName: "idx_adty_anomaly_reviewing_order", columns: []string{"status", "order_ref"}, whereClause: "status = 'reviewing'"},
		{table: "adty_anomaly_dispositions", indexName: "idx_adty_anomaly_reviewing_account", columns: []string{"status", "account_id"}, whereClause: "status = 'reviewing'"},
		{table: "adty_anomaly_dispositions", indexName: "idx_adty_anomaly_reviewing_team", columns: []string{"status", "team_id"}, whereClause: "status = 'reviewing'"},
		{table: "adty_anomaly_dispositions", indexName: "idx_adty_anomaly_reviewing_site", columns: []string{"status", "site_id"}, whereClause: "status = 'reviewing'"},
		// billing_operations primary key is operation_key (no id column).
		{table: "billing_operations", indexName: "idx_billing_ops_shortfall_user", columns: []string{"user_id", "operation_key"}, whereClause: "shortfall > 0"},
		{table: "billing_operations", indexName: "idx_billing_ops_state_retry", columns: []string{"state", "next_retry_at"}},
		{table: "tasks", indexName: "idx_tasks_unfinished", columns: []string{"id"}, whereClause: "status NOT IN ('SUCCESS', 'FAILURE')"},
		{table: "midjourneys", indexName: "idx_midjourneys_unfinished", columns: []string{"id"}, whereClause: "progress <> '100%'"},
		{table: "adty_system_email_deliveries", indexName: "idx_adty_sys_email_deliveries_retry", columns: []string{"status", "next_retry_at"}, whereClause: "status IN ('pending', 'failed', 'sending')"},
		{table: "quota_data", indexName: "idx_quota_data_user_created", columns: []string{"user_id", "created_at"}},
		{table: "quota_data", indexName: "idx_quota_data_username_created", columns: []string{"username", "created_at"}},
	}
	statement := &gorm.Statement{DB: db}
	for _, spec := range specs {
		hasTable, err := AdtyTableExists(db, spec.table)
		if err != nil {
			return err
		}
		if !hasTable {
			continue
		}
		allColsExist := true
		for _, col := range spec.columns {
			ok, err := AdtyColumnExists(db, spec.table, col)
			if err != nil {
				return err
			}
			if !ok {
				allColsExist = false
				break
			}
		}
		if !allColsExist {
			continue
		}
		quotedTable := statement.Quote(spec.table)
		quotedIndex := statement.Quote(spec.indexName)
		quotedCols := quoteIdentifierList(statement, spec.columns)
		var ddl string
		if spec.whereClause != "" {
			ddl = fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s) WHERE %s", quotedIndex, quotedTable, quotedCols, spec.whereClause)
		} else {
			ddl = fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", quotedIndex, quotedTable, quotedCols)
		}
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("create hot-path index %s on %s: %w", spec.indexName, spec.table, err)
		}
	}
	return nil
}
