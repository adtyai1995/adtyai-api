package model

import (
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// migrateLogTimeIndex repairs the known legacy (id, created_at) index. GORM
// creates missing indexes but does not reorder an existing named index.
func migrateLogTimeIndex(db *gorm.DB) error {
	const indexName = "idx_created_at_id"
	var columns []string
	var unique bool
	if db.Dialector.Name() == "postgres" {
		// GetIndexes neither preserves key order nor scopes same-named
		// relations to a schema. Resolve both properties from the actual logs
		// relation so an unrelated schema cannot affect a unique index.
		var err error
		columns, unique, err = readPostgresIndexColumns(db, "logs", indexName)
		if err != nil {
			return err
		}
	} else {
		indexes, err := db.Migrator().GetIndexes(&Log{})
		if err != nil {
			return err
		}
		for _, index := range indexes {
			if index.Name() == indexName {
				columns = index.Columns()
				unique, _ = index.Unique()
				break
			}
		}
	}
	if unique || !slices.Equal(columns, []string{"id", "created_at"}) {
		return ensureLogTokenTimeIndex(db)
	}
	if db.Dialector.Name() == "mysql" {
		// MySQL implicitly commits DDL. Replace the index in one ALTER so
		// a failed creation cannot leave the legacy index missing.
		if err := db.Exec("ALTER TABLE ? DROP INDEX ?, ADD INDEX ? (?, ?)",
			clause.Table{Name: "logs"}, clause.Column{Name: indexName},
			clause.Column{Name: indexName}, clause.Column{Name: "created_at"}, clause.Column{Name: "id"}).Error; err != nil {
			return err
		}
		return ensureLogTokenTimeIndex(db)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Migrator().DropIndex(&Log{}, indexName); err != nil {
			return err
		}
		return tx.Migrator().CreateIndex(&Log{}, indexName)
	}); err != nil {
		return err
	}
	return ensureLogTokenTimeIndex(db)
}

func ensureLogTokenTimeIndex(db *gorm.DB) error {
	return ensureModelIndexIfMissing(db, &Log{}, "idx_logs_token_time")
}
