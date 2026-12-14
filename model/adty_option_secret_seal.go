package model

import (
	"fmt"
	"slices"

	"gorm.io/gorm"
)

// SealLegacyOptionSecrets encrypts, in the database itself, every credential option that an
// older release stored as plaintext, and returns how many rows it sealed. Reading such a row
// only checks that it could be encrypted and keeps using the plaintext, so without this a
// database backup still carries the credential even though the deployment key is configured.
//
// It is safe to run repeatedly and from several nodes at once: rows are visited in key order,
// a row is rewritten only if it still holds the value that was read, and a row that is already
// sealed (or any other "adty:secret:" value, which the read path refuses) is never touched. It
// needs the encryption key only when there is something to seal, and then changes nothing when
// the key is missing. The credential is never part of an error.
func SealLegacyOptionSecrets(db *gorm.DB) (int, error) {
	if db == nil {
		return 0, nil
	}
	exists, err := AdtyTableExists(db, &Option{})
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	keys := slices.Clone(adtySecretOptionKeys)
	slices.Sort(keys)
	// Quote with this connection's own dialect: commonKeyCol follows the process-wide main database.
	keyCol := db.Statement.Quote("key")
	var rows []Option
	if err := db.Where(keyCol+" IN ? AND value <> '' AND value NOT LIKE ?", keys, "adty:secret:%").
		Order(keyCol).Find(&rows).Error; err != nil {
		return 0, err
	}
	sealed := 0
	for _, row := range rows {
		value, err := encodeAdtyOptionSecret(row.Key, row.Value)
		if err != nil {
			return sealed, fmt.Errorf("seal the stored credential %s: %w", row.Key, err)
		}
		result := db.Model(&Option{}).
			Where(keyCol+" = ? AND value = ?", row.Key, row.Value).
			Update("value", value)
		if result.Error != nil {
			return sealed, result.Error
		}
		sealed += int(result.RowsAffected)
	}
	return sealed, nil
}
