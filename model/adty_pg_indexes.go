package model

import (
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

type adtyHotPathIndexSpec struct {
	table        string
	indexName    string
	columns      []string
	predicateCol string
	whereClause  string
	unique       bool
}

var adtyOutboxEventKeyUniqueIndexSpec = adtyHotPathIndexSpec{
	table:       "adty_outbox_deliveries",
	indexName:   "idx_adty_outbox_deliveries_event_key_uniq",
	columns:     []string{"event_key"},
	whereClause: "event_key <> ''",
	unique:      true,
}

// EnsureAdtySystemEmailEventKeyUniqueIndex installs the partial unique index
// on non-empty event_key values so PostgreSQL 18 ON CONFLICT (event_key)
// WHERE event_key <> '' matches a valid arbiter index (compatible with SQLite).
func EnsureAdtySystemEmailEventKeyUniqueIndex(db *gorm.DB) error {
	return ensureAdtyHotPathIndexSpecs(db, []adtyHotPathIndexSpec{adtyOutboxEventKeyUniqueIndexSpec})
}

func adtyHotPathIndexSpecs() []adtyHotPathIndexSpec {
	return []adtyHotPathIndexSpec{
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
		{table: "tasks", indexName: "idx_tasks_mj_unfinished", columns: []string{"id"}, whereClause: "platform = 'midjourney' AND progress <> '100%'"},
		{table: "tasks", indexName: "idx_tasks_billing_pending", columns: []string{"id"}, predicateCol: "billing_pending", whereClause: "billing_pending = true"},
		{table: "tasks", indexName: "idx_tasks_billing_initial_pending", columns: []string{"id"}, predicateCol: "billing_initial_pending", whereClause: "billing_initial_pending = true"},
		{table: "adty_operating_principal_events", indexName: "idx_adty_op_principal_unsettled", columns: []string{"event_type", "site_id", "created_at"}, predicateCol: "settled", whereClause: "settled = false"},
		{table: "adty_site_earning_events", indexName: "idx_adty_site_earning_unprojected", columns: []string{"site_id", "created_at"}, predicateCol: "projected", whereClause: "projected = false"},
		{table: "adty_ticket_images", indexName: "idx_adty_ticket_images_delete_pending", columns: []string{"id"}, predicateCol: "delete_pending", whereClause: "delete_pending = true"},
		{table: "adty_notifications", indexName: "idx_adty_notifications_telegram_pending", columns: []string{"id"}, predicateCol: "telegram_pending", whereClause: "notice_kind = 'ticket' AND telegram_pending = true"},
		{table: "adty_notifications", indexName: "idx_adty_notifications_kind_target_site_created", columns: []string{"notice_kind", "target_site_id", "created_at"}},
		{table: "adty_outbox_deliveries", indexName: "idx_adty_outbox_deliveries_retry", columns: []string{"channel", "status", "next_retry_at"}, whereClause: "status IN ('pending', 'failed', 'sending')"},
		adtyOutboxEventKeyUniqueIndexSpec,
		{table: "adty_balance_ledgers", indexName: "idx_adty_balance_ledgers_owner_created", columns: []string{"owner_type", "owner_id", "created_at"}},
		{table: "adty_fund_batches", indexName: "idx_adty_fund_batches_owner_status", columns: []string{"owner_type", "owner_id", "status"}},
		{table: "referral_affiliates", indexName: "ux_referral_affiliates_invite_code", columns: []string{"invite_code"}, whereClause: "invite_code <> ''", unique: true},
		{table: "adty_account_ledgers", indexName: "idx_adty_account_ledgers_domain_site_created", columns: []string{"domain", "site_id", "created_at"}},
		{table: "adty_account_ledgers", indexName: "idx_adty_account_ledgers_domain_owner_created", columns: []string{"domain", "owner_id", "created_at"}},
		{table: "adty_account_ledgers", indexName: "idx_adty_account_ledgers_domain_comm", columns: []string{"domain", "commission_id"}, whereClause: "commission_id > 0"},
		{table: "adty_withdrawals", indexName: "idx_adty_withdrawals_domain_site_status_id", columns: []string{"domain", "site_id", "status", "id"}},
		{table: "adty_withdrawals", indexName: "idx_adty_withdrawals_domain_user_status_id", columns: []string{"domain", "user_id", "status", "id"}},
		{table: "referral_commissions", indexName: "idx_referral_commissions_prog_parent_src", columns: []string{"program_kind", "parent_commission_id", "source_type"}, whereClause: "parent_commission_id > 0"},
		{table: "referral_commissions", indexName: "idx_referral_commissions_prog_aff_status", columns: []string{"program_kind", "affiliate_user_id", "status"}},
		{table: "quota_data", indexName: "idx_quota_data_user_created", columns: []string{"user_id", "created_at"}},
		{table: "quota_data", indexName: "idx_quota_data_username_created", columns: []string{"username", "created_at"}},
		{table: "payment_orders", indexName: "idx_payment_orders_user_status_expire", columns: []string{"user_id", "status", "expire_at"}},
		{table: "payment_orders", indexName: "idx_payment_orders_status_expire", columns: []string{"status", "expire_at"}},
		{table: "payment_orders", indexName: "idx_payment_orders_site_complete", columns: []string{"site_id", "complete_time"}},
		{table: "payment_orders", indexName: "idx_payment_orders_team_status", columns: []string{"team_id", "status"}},
		{table: "payment_orders", indexName: "idx_payment_orders_provider_tx_hash", columns: []string{"provider", "paid_tx_hash"}, whereClause: "paid_tx_hash <> ''"},
		{table: "payment_orders", indexName: "idx_payment_orders_provider_gw_trade", columns: []string{"provider", "gateway_trade_id"}, whereClause: "gateway_trade_id <> ''"},
		{table: "payment_orders", indexName: "idx_payment_orders_epay_daily_complete", columns: []string{"channel_id", "method", "status", "complete_time"}, whereClause: "channel_id > 0"},
		{table: "payment_orders", indexName: "idx_payment_orders_epay_daily_created", columns: []string{"channel_id", "method", "status", "created_at"}, whereClause: "channel_id > 0"},
		{table: "payment_orders", indexName: "idx_payment_orders_provider_status_query", columns: []string{"provider", "status", "last_query_at", "id"}, whereClause: "status IN ('pending', 'expired', 'failed', 'canceled')"},
		{table: "payment_orders", indexName: "idx_payment_orders_site_status_created", columns: []string{"site_id", "status", "created_at", "id"}},
	}
}

type existingSchemaIndex struct {
	Name    string
	Table   string
	Columns []string
	Valid   bool
	Ready   bool
}

func splitIndexColumns(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func loadExistingSchemaIndexes(db *gorm.DB) (map[string]existingSchemaIndex, error) {
	existing := make(map[string]existingSchemaIndex)
	if db == nil {
		return existing, nil
	}
	dialector := ""
	if db.Dialector != nil {
		dialector = db.Dialector.Name()
	}
	switch dialector {
	case "postgres":
		var rows []struct {
			IndexName  string `gorm:"column:index_name"`
			TableName  string `gorm:"column:table_name"`
			IsValid    bool   `gorm:"column:is_valid"`
			IsReady    bool   `gorm:"column:is_ready"`
			KeyColumns string `gorm:"column:key_columns"`
		}
		err := db.Raw(`
			SELECT
				c.relname AS index_name,
				tbl.relname AS table_name,
				i.indisvalid AS is_valid,
				i.indisready AS is_ready,
				COALESCE(
					(SELECT string_agg(COALESCE(a.attname, ''), ',' ORDER BY k.ord)
					 FROM unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
					 LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
					 WHERE k.ord <= i.indnkeyatts),
					''
				) AS key_columns
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			JOIN pg_class tbl ON tbl.oid = i.indrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = current_schema()`).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.IndexName == "" {
				continue
			}
			existing[row.IndexName] = existingSchemaIndex{
				Name:    row.IndexName,
				Table:   row.TableName,
				Columns: splitIndexColumns(row.KeyColumns),
				Valid:   row.IsValid,
				Ready:   row.IsReady,
			}
		}
	default:
		var rows []struct {
			Name    string `gorm:"column:name"`
			TblName string `gorm:"column:tbl_name"`
		}
		if err := db.Raw("SELECT name, tbl_name FROM sqlite_master WHERE type = 'index'").Scan(&rows).Error; err != nil {
			return nil, err
		}
		statement := &gorm.Statement{DB: db}
		for _, row := range rows {
			if row.Name == "" {
				continue
			}
			var cols []struct {
				Seqno int    `gorm:"column:seqno"`
				Name  string `gorm:"column:name"`
			}
			if err := db.Raw(fmt.Sprintf("PRAGMA index_info(%s)", statement.Quote(row.Name))).Scan(&cols).Error; err != nil {
				return nil, err
			}
			colNames := make([]string, 0, len(cols))
			for _, col := range cols {
				if col.Name != "" {
					colNames = append(colNames, col.Name)
				}
			}
			existing[row.Name] = existingSchemaIndex{
				Name:    row.Name,
				Table:   row.TblName,
				Columns: colNames,
				Valid:   true,
				Ready:   true,
			}
		}
	}
	return existing, nil
}

// EnsureAdtyHotPathIndexes installs all high-frequency partial and composite
// indexes required for PostgreSQL hot paths and background scanners (S03-P1-07 / S03-P2-05).
func EnsureAdtyHotPathIndexes(db *gorm.DB) error {
	return ensureAdtyHotPathIndexSpecs(db, adtyHotPathIndexSpecs())
}

func ensureAdtyHotPathIndexSpecs(db *gorm.DB, specs []adtyHotPathIndexSpec) error {
	if db == nil || len(specs) == 0 {
		return nil
	}
	// Preload existing index metadata (table, ordered columns, valid/ready state) in one catalog query
	// so restarts skip matching indexes while halting migration on table/column/invalid drift.
	existingIndexes, err := loadExistingSchemaIndexes(db)
	if err != nil {
		return err
	}
	statement := &gorm.Statement{DB: db}
	for _, spec := range specs {
		if existing, ok := existingIndexes[spec.indexName]; ok {
			if existing.Table != spec.table {
				return fmt.Errorf("hot-path index %s belongs to table %q, expected %q", spec.indexName, existing.Table, spec.table)
			}
			if !existing.Valid || !existing.Ready {
				return fmt.Errorf("hot-path index %s on %s is not ready/valid (valid=%v ready=%v)", spec.indexName, spec.table, existing.Valid, existing.Ready)
			}
			if !slices.Equal(existing.Columns, spec.columns) {
				return fmt.Errorf("hot-path index %s on %s has columns %v, expected %v", spec.indexName, spec.table, existing.Columns, spec.columns)
			}
			continue
		}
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
		if allColsExist && spec.predicateCol != "" {
			ok, err := AdtyColumnExists(db, spec.table, spec.predicateCol)
			if err != nil {
				return err
			}
			if !ok {
				allColsExist = false
			}
		}
		if !allColsExist {
			continue
		}
		quotedTable := statement.Quote(spec.table)
		quotedIndex := statement.Quote(spec.indexName)
		quotedCols := quoteIdentifierList(statement, spec.columns)
		createPrefix := "CREATE INDEX IF NOT EXISTS"
		if spec.unique {
			createPrefix = "CREATE UNIQUE INDEX IF NOT EXISTS"
		}
		var ddl string
		if spec.whereClause != "" {
			ddl = fmt.Sprintf("%s %s ON %s (%s) WHERE %s", createPrefix, quotedIndex, quotedTable, quotedCols, spec.whereClause)
		} else {
			ddl = fmt.Sprintf("%s %s ON %s (%s)", createPrefix, quotedIndex, quotedTable, quotedCols)
		}
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("create hot-path index %s on %s: %w", spec.indexName, spec.table, err)
		}
		existingIndexes[spec.indexName] = existingSchemaIndex{
			Name:    spec.indexName,
			Table:   spec.table,
			Columns: slices.Clone(spec.columns),
			Valid:   true,
			Ready:   true,
		}
	}
	return nil
}

var logCompositeIndexSpecs = []adtyHotPathIndexSpec{
	{table: "logs", indexName: "idx_logs_model_time", columns: []string{"model_name", "created_at", "id"}},
	{table: "logs", indexName: "idx_logs_channel_time", columns: []string{"channel_id", "created_at", "id"}},
	{table: "logs", indexName: "idx_logs_username_time", columns: []string{"username", "created_at", "id"}},
	{table: "logs", indexName: "idx_logs_user_time", columns: []string{"user_id", "created_at", "id"}},
	{table: "logs", indexName: "idx_logs_token_time", columns: []string{"token_id", "created_at", "id"}},
}

func isStrictColumnPrefix(have, want []string) bool {
	if len(have) == 0 || len(have) >= len(want) {
		return false
	}
	return slices.Equal(have, want[:len(have)])
}

// EnsureLogCompositeIndexes verifies that the 5 keyset-pagination composite
// indexes on logs belong to table logs, are valid/ready, and match the exact
// 3-column sequence (<dim>, created_at, id). Legacy 2-column prefixes and
// invalid/unready indexes on logs are rebuilt safely; conflicting indexes on
// other tables or with mismatched column order halt migration explicitly.
func EnsureLogCompositeIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	hasLogs, err := AdtyTableExists(db, "logs")
	if err != nil || !hasLogs {
		return err
	}
	existingIndexes, err := loadExistingSchemaIndexes(db)
	if err != nil {
		return fmt.Errorf("inspect log indexes: %w", err)
	}
	statement := &gorm.Statement{DB: db}
	for _, spec := range logCompositeIndexSpecs {
		existing, exists := existingIndexes[spec.indexName]
		if exists {
			if existing.Table != spec.table {
				return fmt.Errorf("log index %s belongs to table %q, expected %q", spec.indexName, existing.Table, spec.table)
			}
			if existing.Valid && existing.Ready && slices.Equal(existing.Columns, spec.columns) {
				continue
			}
			// Safe automatic rebuild is allowed only for invalid/unready indexes on logs
			// or legacy prefix indexes (e.g. 2-column (<dim>, created_at)).
			canRebuild := !existing.Valid || !existing.Ready || isStrictColumnPrefix(existing.Columns, spec.columns)
			if !canRebuild {
				return fmt.Errorf("log index %s on %s has unexpected columns %v, expected %v", spec.indexName, spec.table, existing.Columns, spec.columns)
			}
			if err := db.Exec(fmt.Sprintf("DROP INDEX IF EXISTS %s", statement.Quote(spec.indexName))).Error; err != nil {
				return fmt.Errorf("drop legacy/invalid log index %s: %w", spec.indexName, err)
			}
		}
		ddl := fmt.Sprintf(
			"CREATE INDEX IF NOT EXISTS %s ON %s (%s)",
			statement.Quote(spec.indexName),
			statement.Quote(spec.table),
			quoteIdentifierList(statement, spec.columns),
		)
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("create 3-col log index %s: %w", spec.indexName, err)
		}
	}
	return nil
}

// EnsureAdtyPartnerAndWithdrawalExprIndexes installs partial expression indexes
// for pending partner-lead uniqueness (username/email/subdomain) and normalized
// site-owner payout account lookup on PostgreSQL 18 and SQLite test databases.
func EnsureAdtyPartnerAndWithdrawalExprIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	hasLeads, err := AdtyTableExists(db, "adty_partner_leads")
	if err != nil {
		return err
	}
	if hasLeads {
		for _, spec := range []struct {
			name  string
			expr  string
			where string
		}{
			{
				name:  "ux_adty_partner_leads_pending_username",
				expr:  "LOWER(owner_username)",
				where: "status = 'pending' AND owner_username <> ''",
			},
			{
				name:  "ux_adty_partner_leads_pending_email",
				expr:  "LOWER(owner_email)",
				where: "status = 'pending' AND owner_email <> ''",
			},
			{
				name:  "ux_adty_partner_leads_pending_subdomain",
				expr:  "LOWER(desired_subdomain)",
				where: "status = 'pending' AND desired_subdomain <> ''",
			},
		} {
			if err := createExprUniqueIndexIdempotent(db, "adty_partner_leads", spec.name, spec.expr, spec.where); err != nil {
				return fmt.Errorf("create partner lead unique index %s: %w", spec.name, err)
			}
		}
	}
	hasWithdrawals, err := AdtyTableExists(db, "adty_withdrawals")
	if err != nil {
		return err
	}
	if hasWithdrawals {
		statement := &gorm.Statement{DB: db}
		// P1-13: Replace legacy (LOWER(TRIM(account_no)), site_id, id DESC) index with
		// (LOWER(TRIM(account_no)), id DESC) and exclude terminal canceled/rejected rows
		// so partner payout overlap lookups use ordered index scans under PG generic plans.
		dropLegacy := fmt.Sprintf("DROP INDEX IF EXISTS %s", statement.Quote("idx_adty_withdrawals_site_owner_acct_norm"))
		if err := db.Exec(dropLegacy).Error; err != nil {
			return fmt.Errorf("drop legacy withdrawal normalized account index: %w", err)
		}
		ddl := fmt.Sprintf(
			"CREATE INDEX IF NOT EXISTS %s ON %s (LOWER(TRIM(account_no)), id DESC) WHERE domain IN ('site_owner', 'site_owner_margin_refund') AND account_no <> '' AND status NOT IN ('canceled', 'cancelled', 'rejected')",
			statement.Quote("idx_adty_withdrawals_site_owner_acct_norm_v2"),
			statement.Quote("adty_withdrawals"),
		)
		if err := db.Exec(ddl).Error; err != nil {
			return fmt.Errorf("create withdrawal normalized account index: %w", err)
		}
	}
	return nil
}
