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

// readIndexDefinition fetches the stored index DDL on PostgreSQL (pg_indexes)
// and SQLite (sqlite_master, for tests).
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

// dropIndexIfExists drops an index idempotently across PostgreSQL and SQLite.
func dropIndexIfExists(db *gorm.DB, _ string, indexName string) error {
	statement := &gorm.Statement{DB: db}
	quotedName := statement.Quote(indexName)
	return db.Exec(fmt.Sprintf("DROP INDEX IF EXISTS %s", quotedName)).Error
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
// PostgreSQL and SQLite (tests), with an optional partial-index WHERE predicate.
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
	return db.Exec(fmt.Sprintf(
		"CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (%s)",
		quotedIndex, quotedTable, quotedCols,
	)).Error
}

// createExprUniqueIndexIdempotent creates a unique index over a pre-formatted
// expression list (e.g. "LOWER(username)" or "site_id, LOWER(email), inherited_from_site_id")
// with an optional partial-index WHERE predicate on PostgreSQL / SQLite.
func createExprUniqueIndexIdempotent(db *gorm.DB, table, indexName, exprSpec, wherePredicate string) error {
	statement := &gorm.Statement{DB: db}
	quotedTable := statement.Quote(table)
	quotedIndex := statement.Quote(indexName)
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
