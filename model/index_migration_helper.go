package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// quoteIdentifierList quotes each identifier using the active GORM dialector
// and joins them for SQL column lists.
func quoteIdentifierList(statement *gorm.Statement, columns []string) string {
	parts := make([]string, 0, len(columns))
	for _, name := range columns {
		parts = append(parts, statement.Quote(name))
	}
	return strings.Join(parts, ", ")
}

func quoteIndexColumns(statement *gorm.Statement, prefixColumns []string, column string) string {
	parts := make([]string, 0, len(prefixColumns)+1)
	for _, name := range prefixColumns {
		parts = append(parts, statement.Quote(name))
	}
	parts = append(parts, statement.Quote(column))
	return strings.Join(parts, ", ")
}

// readIndexDefinition fetches the stored index DDL on dialects that expose it
// (PostgreSQL pg_indexes and SQLite sqlite_master). Dialects without a single
// DDL string (such as MySQL) return supported=false.
func readIndexDefinition(db *gorm.DB, indexName string) (definition string, supported bool, err error) {
	switch db.Dialector.Name() {
	case "postgres":
		err = db.Raw(
			"SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?",
			indexName,
		).Scan(&definition).Error
		return definition, true, err
	case "sqlite":
		err = db.Raw(
			"SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?",
			indexName,
		).Scan(&definition).Error
		return definition, true, err
	default:
		return "", false, nil
	}
}

// dropIndexIfExists drops an index idempotently across PostgreSQL, SQLite, and
// MySQL (ignoring MySQL's missing-index error on older versions without IF EXISTS).
func dropIndexIfExists(db *gorm.DB, table, indexName string) error {
	statement := &gorm.Statement{DB: db}
	quotedName := statement.Quote(indexName)
	var err error
	switch db.Dialector.Name() {
	case "mysql":
		err = db.Exec(fmt.Sprintf("ALTER TABLE %s DROP INDEX %s", statement.Quote(table), quotedName)).Error
	default:
		err = db.Exec(fmt.Sprintf("DROP INDEX IF EXISTS %s", quotedName)).Error
	}
	if err != nil {
		if db.Dialector.Name() == "mysql" && strings.Contains(strings.ToLower(err.Error()), "check that it exists") {
			return nil
		}
		return err
	}
	return nil
}

// dropModelIndexIfExists drops a named GORM-managed index only when present.
func dropModelIndexIfExists(db *gorm.DB, modelDst any, indexName string) error {
	if !db.Migrator().HasIndex(modelDst, indexName) {
		return nil
	}
	return db.Migrator().DropIndex(modelDst, indexName)
}

// ensureModelIndexIfMissing creates a named GORM-managed index only when absent.
func ensureModelIndexIfMissing(db *gorm.DB, modelDst any, indexName string) error {
	if db.Migrator().HasIndex(modelDst, indexName) {
		return nil
	}
	return db.Migrator().CreateIndex(modelDst, indexName)
}

// createUniqueIndexIdempotent creates a unique index on plain columns across
// PostgreSQL, SQLite, and MySQL. An optional wherePredicate is applied on
// dialects supporting partial indexes (PostgreSQL / SQLite).
func createUniqueIndexIdempotent(db *gorm.DB, table, indexName string, columns []string, wherePredicate string) error {
	statement := &gorm.Statement{DB: db}
	quotedTable := statement.Quote(table)
	quotedIndex := statement.Quote(indexName)
	quotedCols := quoteIdentifierList(statement, columns)
	if wherePredicate != "" {
		return db.Exec(fmt.Sprintf(
			"CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s) WHERE %s",
			quotedIndex, quotedTable, quotedCols, wherePredicate,
		)).Error
	}
	switch db.Dialector.Name() {
	case "mysql":
		return db.Exec(fmt.Sprintf("ALTER TABLE %s ADD UNIQUE INDEX %s (%s)", quotedTable, quotedIndex, quotedCols)).Error
	default:
		return db.Exec(fmt.Sprintf("CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s)", quotedIndex, quotedTable, quotedCols)).Error
	}
}

// createExprUniqueIndexIdempotent creates a unique index over a pre-formatted
// expression list (e.g. "LOWER(username)" or "site_id, LOWER(email), inherited_from_site_id")
// with an optional partial-index WHERE predicate on PostgreSQL / SQLite.
func createExprUniqueIndexIdempotent(db *gorm.DB, table, indexName, exprSpec, wherePredicate string) error {
	statement := &gorm.Statement{DB: db}
	quotedTable := statement.Quote(table)
	quotedIndex := statement.Quote(indexName)
	if db.Dialector.Name() == "mysql" {
		return db.Exec(fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)", quotedIndex, quotedTable, exprSpec)).Error
	}
	if wherePredicate != "" {
		return db.Exec(fmt.Sprintf(
			"CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s) WHERE %s",
			quotedIndex, quotedTable, exprSpec, wherePredicate,
		)).Error
	}
	return db.Exec(fmt.Sprintf(
		"CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s)",
		quotedIndex, quotedTable, exprSpec,
	)).Error
}

type mysqlColumnDefinition struct {
	ColumnName       string
	ColumnType       string
	CharacterSetName string
	CollationName    string
}

func inspectMySQLColumns(db *gorm.DB, table string, columnNames []string) (map[string]mysqlColumnDefinition, error) {
	var rows []mysqlColumnDefinition
	if err := db.Raw(`
			SELECT COLUMN_NAME AS column_name, COLUMN_TYPE AS column_type, CHARACTER_SET_NAME AS character_set_name, COLLATION_NAME AS collation_name
			FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND column_name IN ?`,
		table, columnNames).Scan(&rows).Error; err != nil {
		return nil, err
	}
	result := make(map[string]mysqlColumnDefinition, len(rows))
	for _, row := range rows {
		result[row.ColumnName] = row
	}
	return result, nil
}

func mysqlColumnDataType(statement *gorm.Statement, baseType string, source mysqlColumnDefinition) string {
	dataType := baseType
	if source.CharacterSetName != "" {
		dataType += " CHARACTER SET " + statement.Quote(source.CharacterSetName)
	}
	if source.CollationName != "" {
		dataType += " COLLATE " + statement.Quote(source.CollationName)
	}
	return dataType
}

func upsertMySQLStoredGeneratedColumn(db *gorm.DB, table, valueColumn, dataType, expr string, exists bool) error {
	statement := &gorm.Statement{DB: db}
	operation := "ADD"
	if exists {
		operation = "MODIFY"
	}
	return db.Exec(fmt.Sprintf(
		"ALTER TABLE %s %s COLUMN %s %s GENERATED ALWAYS AS (%s) STORED",
		statement.Quote(table), operation, statement.Quote(valueColumn), dataType, expr,
	)).Error
}

// readPostgresIndexColumns returns the ordered key column names and uniqueness
// flag of a PostgreSQL index scoped to tableName via to_regclass.
func readPostgresIndexColumns(db *gorm.DB, tableName, indexName string) ([]string, bool, error) {
	var keys []struct {
		ColumnName string
		IsUnique   bool
	}
	if err := db.Raw(`SELECT attribute.attname AS column_name, index_meta.indisunique AS is_unique
FROM pg_catalog.pg_index AS index_meta
JOIN pg_catalog.pg_class AS index_relation ON index_relation.oid = index_meta.indexrelid
CROSS JOIN LATERAL unnest(index_meta.indkey) WITH ORDINALITY AS index_column(attnum, ordinal_position)
JOIN pg_catalog.pg_attribute AS attribute
  ON attribute.attrelid = index_meta.indrelid AND attribute.attnum = index_column.attnum
WHERE index_meta.indrelid = to_regclass(?) AND index_relation.relname = ?
ORDER BY index_column.ordinal_position`, tableName, indexName).Scan(&keys).Error; err != nil {
		return nil, false, err
	}
	columns := make([]string, 0, len(keys))
	unique := false
	for _, key := range keys {
		columns = append(columns, key.ColumnName)
		unique = key.IsUnique
	}
	return columns, unique, nil
}
