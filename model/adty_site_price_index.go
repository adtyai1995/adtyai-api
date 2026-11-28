package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const (
	adtySitePriceUniqueIndex = "idx_site_price_model"
	adtySitePriceLegacyIndex = "idx_site_price"
)

// EnsureAdtySitePriceUniqueIndex installs a unique index on
// (site_id, user_id, group, model) so a site cannot store two rows for the
// same customer, group, and model. Existing rows have an implicit empty
// model (the site/user/group default for all models). The new index is
// created before the legacy (site_id, user_id, group) index is dropped, so
// uniqueness is never loosened. Historical rows are not rewritten except
// to replace a NULL model with an empty string, which matches the implicit
// default. idx_site_price_model is the live uniqueness constraint.
func EnsureAdtySitePriceUniqueIndex(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("site price unique index: database is nil")
	}
	hasSitePriceTable, err := AdtyTableExists(db, &AdtySitePrice{})
	if err != nil {
		return err
	}
	if !hasSitePriceTable {
		return nil
	}
	hasModelCol, err := AdtyColumnExists(db, &AdtySitePrice{}, "model")
	if err != nil {
		return err
	}
	if hasModelCol {
		if err := db.Model(&AdtySitePrice{}).Where("model IS NULL").Update("model", "").Error; err != nil {
			return fmt.Errorf("backfill empty site price model: %w", err)
		}
	}
	if err := ensureAdtySitePriceModelUniqueIndex(db); err != nil {
		return err
	}
	// ensureAdtySitePriceModelUniqueIndex only returns nil once the new index is
	// verified current, so dropping the legacy index here cannot loosen uniqueness.
	if err := dropModelIndexIfExists(db, &AdtySitePrice{}, adtySitePriceLegacyIndex); err != nil {
		return fmt.Errorf("drop legacy site price unique index: %w", err)
	}
	return nil
}

func ensureAdtySitePriceModelUniqueIndex(db *gorm.DB) error {
	current, err := adtySitePriceUniqueIndexIsCurrent(db)
	if err != nil {
		return err
	}
	if current {
		return nil
	}
	columns := []string{"site_id", "user_id", "group", "model"}
	if err := createUniqueIndexIdempotent(db, AdtySitePrice{}.TableName(), adtySitePriceUniqueIndex, columns, ""); err != nil {
		return fmt.Errorf("create site price unique index: %w", err)
	}
	// Both MySQL and PostgreSQL treat "an index with this name already exists"
	// as a skipped statement rather than an error, so a clean Exec does not mean
	// the constraint is in place. Re-inspect the definition before claiming success.
	installed, err := adtySitePriceUniqueIndexIsCurrent(db)
	if err != nil {
		return err
	}
	if !installed {
		return fmt.Errorf(
			"create site price unique index %s: existing index does not enforce uniqueness on (site_id, user_id, group, model)",
			adtySitePriceUniqueIndex,
		)
	}
	return nil
}

func adtySitePriceUniqueIndexIsCurrent(db *gorm.DB) (bool, error) {
	if !db.Migrator().HasIndex(&AdtySitePrice{}, adtySitePriceUniqueIndex) {
		return false, nil
	}
	definition, supported, err := readIndexDefinition(db, adtySitePriceUniqueIndex)
	if err != nil {
		return false, fmt.Errorf("inspect site price unique index: %w", err)
	}
	if !supported {
		return true, nil
	}
	normalized := strings.ToLower(definition)
	return strings.Contains(normalized, "unique") &&
		strings.Contains(normalized, "site_id") &&
		strings.Contains(normalized, "user_id") &&
		strings.Contains(normalized, "group") &&
		strings.Contains(normalized, "model"), nil
}
