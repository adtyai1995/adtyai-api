package model

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

var partnerWithdrawalSpecs = []adtyHotPathIndexSpec{
	{table: "adty_partner_leads", indexName: "ux_adty_partner_leads_pending_username", expression: "LOWER(owner_username)", whereClause: "status = 'pending' AND owner_username <> ''", unique: true},
	{table: "adty_partner_leads", indexName: "ux_adty_partner_leads_pending_email", expression: "LOWER(owner_email)", whereClause: "status = 'pending' AND owner_email <> ''", unique: true},
	{table: "adty_partner_leads", indexName: "ux_adty_partner_leads_pending_subdomain", expression: "LOWER(desired_subdomain)", whereClause: "status = 'pending' AND desired_subdomain <> ''", unique: true},
	{table: "adty_withdrawals", indexName: "idx_adty_withdrawals_site_owner_acct_norm_v2", legacyName: "idx_adty_withdrawals_site_owner_acct_norm", expression: "LOWER(TRIM(account_no)), id DESC", whereClause: "domain IN ('site_owner', 'site_owner_margin_refund') AND account_no <> '' AND status NOT IN ('canceled', 'cancelled', 'rejected')"},
}

func primaryManagedIndexSpecs() []adtyHotPathIndexSpec {
	return append(adtyHotPathIndexSpecs(), partnerWithdrawalSpecs...)
}

func logManagedIndexSpecs() []adtyHotPathIndexSpec {
	return append([]adtyHotPathIndexSpec{
		{table: "logs", indexName: "idx_created_at_id", columns: []string{"created_at", "id"}},
		{table: "logs", indexName: "idx_created_at_type", columns: []string{"created_at", "type"}},
		{table: "logs", indexName: "idx_logs_request_id", columns: []string{"request_id"}},
		{table: "logs", indexName: "idx_logs_upstream_request_id", columns: []string{"upstream_request_id"}},
		{table: "audit_logs", indexName: "idx_audit_logs_event_id", columns: []string{"event_id"}, unique: true},
		{table: "audit_logs", indexName: "idx_audit_logs_username", columns: []string{"username"}},
		{table: "audit_logs", indexName: "idx_audit_logs_request_id", columns: []string{"request_id"}},
		{table: "audit_logs", indexName: "idx_audit_logs_approval_ref", columns: []string{"approval_ref"}},
		{table: "audit_logs", indexName: "idx_audit_category_time_id", columns: []string{"category", "created_at", "id"}},
		{table: "audit_logs", indexName: "idx_audit_token_time", columns: []string{"token_ref", "created_at"}},
		{table: "audit_logs", indexName: "idx_audit_user_time", columns: []string{"user_id", "created_at"}},
		{table: "audit_logs", indexName: "idx_audit_site_time", columns: []string{"site_id", "created_at"}},
		{table: "audit_logs", indexName: "idx_audit_time_event", columns: []string{"created_at", "event_id"}},
		{table: "audit_logs", indexName: "idx_audit_object", columns: []string{"object_type", "object_id"}},
	}, logCompositeIndexSpecs...)
}

func (s adtyHotPathIndexSpec) createDDL(quotedTable, name, mode string) string {
	keys := s.expression
	if keys == "" {
		columns := make([]string, len(s.columns))
		for i, col := range s.columns {
			columns[i] = pgx.Identifier{col}.Sanitize()
		}
		keys = strings.Join(columns, ", ")
	}
	prefix := "CREATE INDEX"
	if s.unique {
		prefix = "CREATE UNIQUE INDEX"
	}
	if mode != "" {
		prefix += " " + mode
	}
	query := fmt.Sprintf("%s %s ON %s (%s)", prefix, pgx.Identifier{name}.Sanitize(), quotedTable, keys)
	if s.whereClause != "" {
		query += " WHERE " + s.whereClause
	}
	return query
}

type pgManagedIndex struct {
	TableName string
	Shape     string
	Valid     bool
	Ready     bool
	Protected bool
	Comment   string
}

func inspectManagedIndex(db *gorm.DB, schema, name string) (pgManagedIndex, error) {
	var idx pgManagedIndex
	err := db.Raw(`
SELECT t.relname AS table_name, i.indisvalid AS valid, i.indisready AND i.indislive AS ready,
       (i.indisprimary OR i.indisreplident OR i.indisclustered OR EXISTS
          (SELECT 1 FROM pg_catalog.pg_constraint c WHERE c.conindid = r.oid)) AS protected,
       COALESCE(pg_catalog.obj_description(r.oid, 'pg_class'), '') AS comment,
       jsonb_build_array(am.amname, i.indisunique, i.indnullsnotdistinct, i.indnkeyatts,
           ARRAY(SELECT pg_catalog.pg_get_indexdef(r.oid, n, false)
                 FROM generate_series(1, i.indnatts) n ORDER BY n),
           i.indclass::text, i.indcollation::text, i.indoption::text,
           pg_catalog.pg_get_expr(i.indpred, t.oid, false))::text AS shape
FROM pg_catalog.pg_class r
JOIN pg_catalog.pg_index i ON i.indexrelid = r.oid
JOIN pg_catalog.pg_class t ON t.oid = i.indrelid AND t.relnamespace = r.relnamespace
JOIN pg_catalog.pg_namespace ns ON ns.oid = r.relnamespace
JOIN pg_catalog.pg_am am ON am.oid = r.relam
WHERE ns.nspname = ? AND r.relname = ?`, schema, name).Scan(&idx).Error
	return idx, err
}

func managedSchema(db *gorm.DB) (string, error) {
	var schema string
	if err := db.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil {
		return "", err
	}
	if schema == "" {
		return "", fmt.Errorf("no current PostgreSQL schema")
	}
	return schema, nil
}

func managedTableExists(db *gorm.DB, schema, table string) (bool, error) {
	var exists bool
	err := db.Raw("SELECT to_regclass(?) IS NOT NULL", pgx.Identifier{schema, table}.Sanitize()).Scan(&exists).Error
	return exists, err
}

// Let this server parse the expected expressions and predicates with the real
// column types and collations. pg_get_expr preserves grouping and literals.
// Only empty, transaction-local reference tables receive these ordinary indexes.
func expectedIndexShapes(db *gorm.DB, schema, table string, specs []adtyHotPathIndexSpec) (map[string]string, error) {
	shapes := make(map[string]string, len(specs))
	err := db.Transaction(func(tx *gorm.DB) error {
		const tempTable = "adty_managed_index_reference"
		if err := tx.Exec("CREATE TEMP TABLE " + tempTable + " (LIKE " + pgx.Identifier{schema, table}.Sanitize() + ") ON COMMIT DROP").Error; err != nil {
			return err
		}
		var tempSchema string
		if err := tx.Raw("SELECT nspname FROM pg_catalog.pg_namespace WHERE oid = pg_my_temp_schema()").Scan(&tempSchema).Error; err != nil {
			return err
		}
		for i, spec := range specs {
			name := fmt.Sprintf("adty_reference_index_%d", i)
			if err := tx.Exec(spec.createDDL("pg_temp."+tempTable, name, "")).Error; err != nil {
				return err
			}
			idx, err := inspectManagedIndex(tx, tempSchema, name)
			if err != nil {
				return err
			}
			if idx.Shape == "" {
				return fmt.Errorf("cannot inspect reference index for %s", spec.indexName)
			}
			shapes[spec.indexName] = idx.Shape
		}
		// A nested GORM transaction releases a savepoint. Remove the reference
		// here as callers may check another table in the same outer transaction.
		return tx.Exec("DROP TABLE pg_temp." + tempTable).Error
	})
	return shapes, err
}

func specsByTable(specs []adtyHotPathIndexSpec) map[string][]adtyHotPathIndexSpec {
	tables := make(map[string][]adtyHotPathIndexSpec)
	for _, s := range specs {
		tables[s.table] = append(tables[s.table], s)
	}
	return tables
}

func verifyPGManagedIndexes(db *gorm.DB, specs []adtyHotPathIndexSpec) error {
	schema, err := managedSchema(db)
	if err != nil {
		return err
	}
	for table, set := range specsByTable(specs) {
		exists, err := managedTableExists(db, schema, table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := checkTableIndexes(db, schema, table, set, false); err != nil {
			return err
		}
	}
	return nil
}

func checkTableIndexes(db *gorm.DB, schema, table string, specs []adtyHotPathIndexSpec, newTable bool) error {
	shapes, err := expectedIndexShapes(db, schema, table, specs)
	if err != nil {
		return fmt.Errorf("resolve expected indexes on %s.%s: %w", schema, table, err)
	}
	for _, spec := range specs {
		idx, err := inspectManagedIndex(db, schema, spec.indexName)
		if err != nil {
			return err
		}
		if newTable && idx.TableName == "" {
			if err := db.Exec(spec.createDDL(pgx.Identifier{schema, table}.Sanitize(), spec.indexName, "")).Error; err != nil {
				return err
			}
			idx, err = inspectManagedIndex(db, schema, spec.indexName)
			if err != nil {
				return err
			}
		}
		if idx.TableName != table || idx.Shape != shapes[spec.indexName] || !idx.Valid || !idx.Ready {
			return fmt.Errorf("index %s on %s.%s missing or mismatched (owner=%q valid=%t ready=%t); run maintain-indexes", spec.indexName, schema, table, idx.TableName, idx.Valid, idx.Ready)
		}
	}
	return nil
}

// Check existing tables before GORM can issue CREATE INDEX from a model tag.
// New tables and their indexes become visible together at commit.
func migrateManagedModels(db *gorm.DB, models ...any) error {
	if db.Dialector.Name() != "postgres" {
		return db.AutoMigrate(models...)
	}
	if err := preparePGManagedModelColumns(db, models...); err != nil {
		return err
	}
	specs := specsByTable(append(primaryManagedIndexSpecs(), logManagedIndexSpecs()...))
	schema, err := managedSchema(db)
	if err != nil {
		return err
	}
	for _, model := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return err
		}
		table := stmt.Schema.Table
		set := specs[table]
		if len(set) == 0 {
			continue
		}
		exists, err := managedTableExists(db, schema, table)
		if err != nil {
			return err
		}
		if exists {
			if err := checkTableIndexes(db, schema, table, set, false); err != nil {
				return err
			}
			continue
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Migrator().CreateTable(model); err != nil {
				return err
			}
			return checkTableIndexes(tx, schema, table, set, true)
		}); err != nil {
			return err
		}
	}
	return db.AutoMigrate(models...)
}

// Prepare all existing managed tables before the first index check can stop
// startup. AddColumn cannot create the model's tagged indexes.
func preparePGManagedModelColumns(db *gorm.DB, models ...any) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	schema, err := managedSchema(db)
	if err != nil {
		return err
	}
	var rows []struct{ TableName, ColumnName string }
	if err := db.Raw("SELECT table_name, column_name FROM information_schema.columns WHERE table_schema = ?", schema).Scan(&rows).Error; err != nil {
		return err
	}
	columns := make(map[string]map[string]bool)
	for _, row := range rows {
		if columns[row.TableName] == nil {
			columns[row.TableName] = make(map[string]bool)
		}
		columns[row.TableName][row.ColumnName] = true
	}
	managed := specsByTable(append(primaryManagedIndexSpecs(), logManagedIndexSpecs()...))
	for _, model := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return err
		}
		table := stmt.Schema.Table
		if len(managed[table]) == 0 || columns[table] == nil {
			continue
		}
		for _, field := range stmt.Schema.Fields {
			if field.DBName == "" || field.IgnoreMigration || columns[table][field.DBName] {
				continue
			}
			if err := db.Migrator().AddColumn(model, field.DBName); err != nil {
				return fmt.Errorf("add column %s.%s: %w", table, field.DBName, err)
			}
			columns[table][field.DBName] = true
		}
	}
	return nil
}

func primaryManagedIndexModels() []any {
	return []any{
		&User{}, &Token{}, &AdtyFundAllocation{}, &AdtyAnomalyDisposition{},
		&BillingOperation{}, &Task{}, &AdtyOperatingPrincipalEvent{}, &AdtySiteEarningEvent{},
		&AdtyTicketImage{}, &AdtyNotificationPublication{}, &AdtyOutboxDelivery{},
		&AdtyBalanceLedger{}, &AdtyFundBatch{}, &ReferralAffiliate{}, &AdtyAccountLedger{},
		&AdtyWithdrawal{}, &ReferralCommission{}, &QuotaData{}, &PaymentOrder{}, &AdtyPartnerLead{},
	}
}
