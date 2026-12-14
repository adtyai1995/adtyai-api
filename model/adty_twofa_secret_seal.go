package model

import (
	"fmt"

	"gorm.io/gorm"
)

// SealLegacyTwoFASecrets seals every two-factor seed that is still stored in the
// clear and returns how many it sealed. Seeds written before sealing existed, or
// put into the table by hand, are in that state. Startup runs it so the seeds can
// then be refused when they are not sealed: refusing first would lock those users
// out of their accounts.
//
// It is safe to run repeatedly and from several nodes at once: a row is rewritten
// only if it still holds the value that was read, and a sealed row is never
// touched. It needs the encryption key only when there is something to seal, and
// fails without changing anything when the key is missing.
func SealLegacyTwoFASecrets(db *gorm.DB) (int, error) {
	if db == nil {
		return 0, nil
	}
	exists, err := AdtyTableExists(db, &TwoFA{})
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	sealed := 0
	lastID := 0
	for {
		var rows []TwoFA
		if err := db.Unscoped().Select("id", "user_id", "secret").
			Where("id > ? AND secret <> '' AND secret NOT LIKE ?", lastID, adtySecretPrefix+"%").
			Order("id ASC").Limit(200).Find(&rows).Error; err != nil {
			return sealed, err
		}
		if len(rows) == 0 {
			return sealed, nil
		}
		for _, row := range rows {
			lastID = row.Id
			value, err := SealTwoFASecret(row.UserId, row.Secret)
			if err != nil {
				return sealed, fmt.Errorf("seal the two-factor seed of user %d: %w", row.UserId, err)
			}
			result := db.Unscoped().Model(&TwoFA{}).
				Where("id = ? AND secret = ?", row.Id, row.Secret).
				Update("secret", value)
			if result.Error != nil {
				return sealed, result.Error
			}
			sealed += int(result.RowsAffected)
		}
	}
}
