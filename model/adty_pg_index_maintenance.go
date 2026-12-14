package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// MaintainManagedIndexes opens only the configured databases. It runs without
// the HTTP server, ordinary startup migrations or background workers.
func MaintainManagedIndexes(ctx context.Context) error {
	separate := strings.TrimSpace(os.Getenv("LOG_SQL_DSN")) != ""
	primary := primaryManagedIndexSpecs()
	if !separate {
		primary = append(primary, logManagedIndexSpecs()...)
	}
	run := func(env string, specs []adtyHotPathIndexSpec) error {
		db, _, err := chooseDB(env, false)
		if err != nil {
			return err
		}
		defer closeDB(db)
		if err := checkPostgreSQLServerVersion(db.WithContext(ctx), env); err != nil {
			return err
		}
		return maintainPGIndexes(db.WithContext(ctx), specs)
	}
	if err := run("SQL_DSN", primary); err != nil {
		return fmt.Errorf("primary index maintenance: %w", err)
	}
	if separate {
		if err := run("LOG_SQL_DSN", logManagedIndexSpecs()); err != nil {
			return fmt.Errorf("log index maintenance: %w", err)
		}
	}
	return nil
}

func maintainPGIndexes(db *gorm.DB, specs []adtyHotPathIndexSpec) error {
	return db.Connection(func(conn *gorm.DB) error {
		// End the physical session even on cancellation or network failure. No
		// lock or session GUC may survive this call in a shared database/sql pool.
		pinned := conn.Statement.ConnPool.(*sql.Conn)
		defer pinned.Raw(func(any) error { return driver.ErrBadConn })
		if err := conn.Exec("SET lock_timeout = '5s'").Error; err != nil {
			return err
		}
		if err := conn.Exec("SET statement_timeout = '30min'").Error; err != nil {
			return err
		}
		var acquired bool
		if err := conn.Raw("SELECT pg_try_advisory_lock(hashtext('adty:managed-indexes'), hashtext(current_schema()))").Scan(&acquired).Error; err != nil {
			return err
		}
		if !acquired {
			return fmt.Errorf("another index maintenance session owns this schema")
		}
		schema, err := managedSchema(conn)
		if err != nil {
			return err
		}
		for table, set := range specsByTable(specs) {
			exists, err := managedTableExists(conn, schema, table)
			if err != nil {
				return err
			}
			if !exists {
				continue
			}
			shapes, err := expectedIndexShapes(conn, schema, table, set)
			if err != nil {
				return fmt.Errorf("resolve expected indexes for %s.%s: %w", schema, table, err)
			}
			for _, spec := range set {
				if err := maintainPGIndex(conn, schema, spec, shapes[spec.indexName]); err != nil {
					return fmt.Errorf("maintain index %s on %s.%s: %w", spec.indexName, schema, table, err)
				}
			}
		}
		return nil
	})
}

func maintainPGIndex(db *gorm.DB, schema string, spec adtyHotPathIndexSpec, shape string) error {
	// The names fit PG's 63-byte limit even when the canonical name does not
	// leave space for a suffix. A new expected definition owns a distinct build.
	hash := sha256.Sum256([]byte(spec.indexName + "\x00" + shape))
	staged := fmt.Sprintf("adty_build_%x", hash[:12])
	backup := fmt.Sprintf("adty_old_%x", hash[:12])
	marker := fmt.Sprintf("adty index maintenance %x", hash[:12])
	ownerMarker := "adty managed index: " + spec.indexName
	q := func(name string) string { return pgx.Identifier{schema, name}.Sanitize() }
	inspect := func(name string) (pgManagedIndex, error) {
		idx, err := inspectManagedIndex(db, schema, name)
		if err == nil && idx.TableName != "" && idx.TableName != spec.table {
			err = fmt.Errorf("index %s belongs to table %s", name, idx.TableName)
		}
		return idx, err
	}
	drop := func(name string, idx pgManagedIndex) error {
		if idx.TableName == "" {
			return nil
		}
		if idx.Protected {
			return fmt.Errorf("index %s is used by a constraint, replica identity or cluster order", name)
		}
		return db.Exec("DROP INDEX CONCURRENTLY " + q(name)).Error
	}
	current, err := inspect(spec.indexName)
	if err != nil {
		return err
	}
	old, err := inspect(backup)
	if err != nil {
		return err
	}
	if old.TableName != "" && old.Comment != marker {
		return fmt.Errorf("reserved backup name %s already in use", backup)
	}
	matches := func(idx pgManagedIndex) bool { return idx.Shape == shape && idx.Ready && idx.Valid }
	if !matches(current) {
		if old.TableName != "" || current.Protected {
			return fmt.Errorf("cannot safely replace existing index; inspect %s and %s", spec.indexName, backup)
		}
		if current.TableName != "" && current.Shape != shape && current.Comment != ownerMarker {
			knownLegacy := false
			if spec.table == "tasks" && spec.indexName == "idx_tasks_mj_unfinished" {
				legacy := spec
				legacy.whereClause = "platform = 'midjourney' AND progress <> '100%'"
				shapes, err := expectedIndexShapes(db, schema, spec.table, []adtyHotPathIndexSpec{legacy})
				if err != nil {
					return err
				}
				knownLegacy = current.Shape == shapes[spec.indexName]
			}
			for _, logSpec := range logCompositeIndexSpecs {
				if spec.table != logSpec.table || spec.indexName != logSpec.indexName {
					continue
				}
				logSpec.columns = logSpec.columns[:2]
				shapes, err := expectedIndexShapes(db, schema, spec.table, []adtyHotPathIndexSpec{logSpec})
				if err != nil {
					return err
				}
				knownLegacy = current.Shape == shapes[spec.indexName]
				break
			}
			if !knownLegacy {
				return fmt.Errorf("index %s has an unknown definition and no application ownership marker; preserving it for operator review", spec.indexName)
			}
		}
		candidate, err := inspect(staged)
		if err != nil {
			return err
		}
		if candidate.TableName != "" && candidate.Shape != shape {
			return fmt.Errorf("reserved build name %s has an unexpected definition", staged)
		}
		if !matches(candidate) {
			if err := drop(staged, candidate); err != nil {
				return err
			}
			// Each concurrent statement must run in its own implicit transaction.
			// Keep a failed statement's GORM error off the pinned handle so the
			// following catalog read and cleanup can use the same SQL session.
			if err := db.Session(&gorm.Session{}).Exec(spec.createDDL(q(spec.table), staged, "CONCURRENTLY")).Error; err != nil {
				failed, inspectErr := inspect(staged)
				if inspectErr == nil && failed.TableName != "" && failed.Shape == shape && !failed.Valid {
					inspectErr = drop(staged, failed)
				} else if inspectErr == nil && failed.TableName != "" {
					inspectErr = fmt.Errorf("candidate is valid or has an unexpected definition; preserving it")
				}
				if inspectErr != nil {
					return fmt.Errorf("concurrent build %s failed: %w; cleanup failed: %v; inspect this candidate before resuming writes because an invalid unique index may still enforce uniqueness", staged, err, inspectErr)
				}
				return fmt.Errorf("concurrent build %s failed; invalid candidate removed: %w", staged, err)
			}
			candidate, err = inspect(staged)
			if err != nil {
				return err
			}
			if !matches(candidate) {
				return fmt.Errorf("concurrent build %s failed validation", staged)
			}
		}
		if candidate.Protected {
			return fmt.Errorf("reserved build index %s is in use", staged)
		}
		// The old and new names change atomically. A timeout rolls both renames
		// back, leaving the verified candidate available for the next invocation.
		if err := db.Transaction(func(tx *gorm.DB) error {
			if current.TableName != "" {
				if err := tx.Exec("ALTER INDEX " + q(spec.indexName) + " RENAME TO " + pgx.Identifier{backup}.Sanitize()).Error; err != nil {
					return err
				}
				if err := tx.Exec("COMMENT ON INDEX " + q(backup) + " IS '" + marker + "'").Error; err != nil {
					return err
				}
			}
			if err := tx.Exec("ALTER INDEX " + q(staged) + " RENAME TO " + pgx.Identifier{spec.indexName}.Sanitize()).Error; err != nil {
				return err
			}
			return tx.Exec("COMMENT ON INDEX " + q(spec.indexName) + " IS '" + ownerMarker + "'").Error
		}); err != nil {
			return err
		}
		current, err = inspect(spec.indexName)
		if err != nil {
			return err
		}
		if !matches(current) {
			return fmt.Errorf("replacement failed validation; preserving old index")
		}
		old, err = inspect(backup)
		if err != nil {
			return err
		}
	}
	if old.TableName != "" && old.Comment != marker {
		return fmt.Errorf("unexpected backup index %s", backup)
	}
	if err := drop(backup, old); err != nil {
		return err
	}
	if spec.legacyName != "" {
		idx, err := inspect(spec.legacyName)
		if err != nil {
			return err
		}
		if idx.TableName != "" {
			// The retired name is not ownership evidence. Only the known v1
			// definition may be removed; an operator may have reused the name.
			legacy := adtyHotPathIndexSpec{
				table: spec.table, indexName: spec.legacyName,
				expression:  "LOWER(TRIM(account_no)), site_id, id DESC",
				whereClause: "domain IN ('site_owner', 'site_owner_margin_refund') AND account_no <> ''",
			}
			shapes, err := expectedIndexShapes(db, schema, spec.table, []adtyHotPathIndexSpec{legacy})
			if err != nil {
				return err
			}
			if idx.Shape != shapes[spec.legacyName] {
				return fmt.Errorf("legacy index %s has an unknown definition; preserving it for operator review", spec.legacyName)
			}
		}
		return drop(spec.legacyName, idx)
	}
	return nil
}
