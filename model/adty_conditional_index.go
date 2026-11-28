package model

import (
	"gorm.io/gorm"
)

// ensureConditionalUniqueIndex enforces uniqueness only for matching rows via a
// partial unique index (PostgreSQL and SQLite tests).
// Names and predicates come only from the migration's fixed schema definitions.
func ensureConditionalUniqueIndex(db *gorm.DB, table, index, column, predicate string) error {
	return ensureConditionalUniqueIndexOn(db, table, index, nil, column, predicate)
}

func ensureConditionalUniqueIndexOn(db *gorm.DB, table, index string, prefixColumns []string, column, predicate string) error {
	statement := &gorm.Statement{DB: db}
	quotedColumns := quoteIndexColumns(statement, prefixColumns, column)
	return createExprUniqueIndexIdempotent(db, table, index, quotedColumns, predicate)
}
