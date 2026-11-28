package model

import (
	"fmt"

	"gorm.io/gorm"
)

// ensureConditionalUniqueIndex enforces uniqueness only for matching rows.
// MySQL 5.7 has no partial indexes, but supports indexed generated columns.
// Use STORED: 5.7.8-rc can omit existing values from virtual-column indexes.
// NULL outside the predicate permits any number of non-matching rows.
// Names and predicates come only from the migration's fixed schema definitions.
func ensureConditionalUniqueIndex(db *gorm.DB, table, index, column, predicate string) error {
	return ensureConditionalUniqueIndexOn(db, table, index, nil, column, predicate)
}

func ensureConditionalUniqueIndexOn(db *gorm.DB, table, index string, prefixColumns []string, column, predicate string) error {
	statement := &gorm.Statement{DB: db}
	quotedTable := statement.Quote(table)
	quotedIndex := statement.Quote(index)
	quotedColumn := statement.Quote(column)
	quotedColumns := quoteIndexColumns(statement, prefixColumns, column)
	if db.Dialector.Name() != "mysql" {
		return createExprUniqueIndexIdempotent(db, table, index, quotedColumns, predicate)
	}

	valueColumn := "adty_" + index + "_value"
	columns, err := inspectMySQLColumns(db, table, []string{column, valueColumn})
	if err != nil {
		return fmt.Errorf("inspect conditional index source %s.%s: %w", table, column, err)
	}
	source := columns[column]
	generated := columns[valueColumn]
	if source.ColumnType == "" {
		return fmt.Errorf("conditional index source %s.%s is missing", table, column)
	}
	if generated.ColumnType != source.ColumnType || generated.CharacterSetName != source.CharacterSetName || generated.CollationName != source.CollationName {
		// Preserve the original column's comparison and length semantics. A
		// fixed-width digest or index prefix could reject distinct identities.
		dataType := mysqlColumnDataType(statement, source.ColumnType, source)
		expr := fmt.Sprintf("CASE WHEN %s THEN %s ELSE NULL END", predicate, quotedColumn)
		if err := upsertMySQLStoredGeneratedColumn(db, table, valueColumn, dataType, expr, generated.ColumnName != ""); err != nil {
			return fmt.Errorf("add conditional index value %s: %w", index, err)
		}
	}
	if db.Migrator().HasIndex(table, index) {
		return nil
	}
	quotedIndexColumns := quoteIndexColumns(statement, prefixColumns, valueColumn)
	return db.Exec(fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)", quotedIndex, quotedTable, quotedIndexColumns)).Error
}

func dropMySQLGeneratedColumnIfExists(db *gorm.DB, table, column string) error {
	if db == nil || db.Dialector.Name() != "mysql" || table == "" || column == "" {
		return nil
	}
	var count int64
	if err := db.Raw(`
			SELECT COUNT(*) FROM information_schema.columns
			WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`,
		table, column).Scan(&count).Error; err != nil {
		return fmt.Errorf("inspect generated column %s.%s: %w", table, column, err)
	}
	if count == 0 {
		return nil
	}
	statement := &gorm.Statement{DB: db}
	return db.Exec(fmt.Sprintf("ALTER TABLE %s DROP COLUMN %s", statement.Quote(table), statement.Quote(column))).Error
}
