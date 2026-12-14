package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const adtyEdgeCertEnvironmentIndex = "idx_adty_edge_cert_environment"

// Establish the replacement identity before GORM sees legacy single-column
// uniqueness. Every change, including normalization, rolls back on unsafe data
// or an unexpected existing index; certificate materials and timestamps stay put.
func migrateAdtyEdgeCertEnvironment(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" || !db.Migrator().HasTable(&AdtyEdgeCert{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`LOCK TABLE adty_edge_certs IN ACCESS EXCLUSIVE MODE`).Error; err != nil {
			return err
		}
		if !tx.Migrator().HasColumn(&AdtyEdgeCert{}, "environment") {
			if err := tx.Exec(`ALTER TABLE adty_edge_certs ADD COLUMN environment varchar(16)`).Error; err != nil {
				return err
			}
		}
		var rows []struct {
			Id          int
			CertName    string
			Environment *string
		}
		if err := tx.Table("adty_edge_certs").Select("id, cert_name, environment").Find(&rows).Error; err != nil {
			return err
		}
		type identity struct{ name, env string }
		seen := make(map[identity]bool, len(rows))
		for _, row := range rows {
			env := AdtyEdgeACMEEnvProduction
			if row.Environment != nil && strings.TrimSpace(*row.Environment) != "" {
				env = strings.ToLower(strings.TrimSpace(*row.Environment))
			}
			if env != AdtyEdgeACMEEnvProduction && env != AdtyEdgeACMEEnvStaging {
				return fmt.Errorf("edge certificate row %d has unknown environment", row.Id)
			}
			name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(row.CertName)), ".")
			key := identity{name, env}
			if name == "" || seen[key] {
				return fmt.Errorf("edge certificate row %d has empty or duplicate normalized identity", row.Id)
			}
			seen[key] = true
		}
		for _, row := range rows {
			env := AdtyEdgeACMEEnvProduction
			if row.Environment != nil && strings.TrimSpace(*row.Environment) != "" {
				env = strings.ToLower(strings.TrimSpace(*row.Environment))
			}
			if row.Environment == nil || *row.Environment != env {
				if err := tx.Table("adty_edge_certs").Where("id = ?", row.Id).UpdateColumns(map[string]any{"environment": env}).Error; err != nil {
					return err
				}
			}
		}
		if err := tx.Exec(`ALTER TABLE adty_edge_certs ALTER COLUMN environment SET DEFAULT 'production', ALTER COLUMN environment SET NOT NULL`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_adty_edge_cert_environment ON adty_edge_certs(cert_name, environment)`).Error; err != nil {
			return err
		}
		var valid bool
		if err := tx.Raw(`SELECT EXISTS (
SELECT 1 FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relname = ? AND n.nspname = current_schema()
AND i.indrelid = 'adty_edge_certs'::regclass
AND i.indisunique AND i.indisvalid AND i.indisready
AND i.indpred IS NULL AND i.indexprs IS NULL AND i.indnkeyatts = 2 AND i.indnatts = 2
AND (SELECT array_agg(a.attname::text ORDER BY k.ord)
     FROM unnest(i.indkey) WITH ORDINALITY k(attnum, ord)
     JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum)
    = ARRAY['cert_name', 'environment']::text[]
)`, adtyEdgeCertEnvironmentIndex).Scan(&valid).Error; err != nil {
			return err
		}
		if !valid {
			return fmt.Errorf("edge certificate environment index has an unsafe definition")
		}
		var legacy []struct {
			IndexName      string
			ConstraintName string
		}
		if err := tx.Raw(`SELECT c.relname AS index_name, COALESCE(con.conname, '') AS constraint_name
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
LEFT JOIN pg_catalog.pg_constraint con ON con.conindid = i.indexrelid AND con.conrelid = i.indrelid
WHERE i.indrelid = 'adty_edge_certs'::regclass AND i.indisunique AND i.indnkeyatts = 1
AND i.indpred IS NULL AND i.indexprs IS NULL
AND i.indkey[0] = (SELECT attnum FROM pg_catalog.pg_attribute WHERE attrelid = i.indrelid AND attname = 'cert_name')`).Scan(&legacy).Error; err != nil {
			return err
		}
		statement := &gorm.Statement{DB: tx}
		for _, old := range legacy {
			query := "DROP INDEX " + statement.Quote(old.IndexName)
			if old.ConstraintName != "" {
				query = "ALTER TABLE adty_edge_certs DROP CONSTRAINT " + statement.Quote(old.ConstraintName)
			}
			if err := tx.Exec(query).Error; err != nil {
				return err
			}
		}
		// The old cert_name-only index can forbid valid cross-environment case
		// variants. Normalize names only after the verified composite index has
		// replaced it. The preflight above already rejected normalized duplicates.
		for _, row := range rows {
			name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(row.CertName)), ".")
			if row.CertName != name {
				if err := tx.Table("adty_edge_certs").Where("id = ?", row.Id).UpdateColumns(map[string]any{"cert_name": name}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}
