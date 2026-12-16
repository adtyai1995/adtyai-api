package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

// ResellerWriteMu orders commit and publication of reseller settings within a node.
var ResellerWriteMu sync.Mutex

func LockResellerOptionsTx(tx *gorm.DB) error {
	if tx.Dialector.Name() == "postgres" {
		return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", adty_setting.ResellerSettingModule).Error
	}
	return nil
}

func resellerOptionVersionToken(optionKey, storedValue string) string {
	if isAdtySecretOption(optionKey) {
		// Derive an opaque keyed HMAC token so read-only snapshots never perform
		// DB write upgrades on GET and never expose an unkeyed hash of secret material.
		mac := hmac.New(sha256.New, common.DerivePurposeKey("reseller-option-version"))
		mac.Write([]byte(optionKey))
		mac.Write([]byte{0})
		mac.Write([]byte(storedValue))
		return fmt.Sprintf("%x", mac.Sum(nil))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(storedValue)))
}

// ResellerOptionSnapshot reads one database snapshot, including an opaque change
// token for encrypted credentials without mutating the database on read or
// exposing credential values to the client.
func ResellerOptionSnapshot(tx *gorm.DB) (map[string]string, map[string]string, error) {
	prefix := adty_setting.ResellerSettingModule + "."
	var rows []Option
	if err := tx.Where(tx.Statement.Quote("key")+" LIKE ?", prefix+"%").Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	values, versions := map[string]string{}, map[string]string{}
	for _, row := range rows {
		key, ok := strings.CutPrefix(row.Key, prefix)
		if !ok {
			continue
		}
		stored := row.Value
		versions[key] = resellerOptionVersionToken(row.Key, stored)
		value := stored
		if isAdtySecretOption(row.Key) {
			if stored == "" || strings.HasPrefix(stored, "adty:secret:") {
				var err error
				value, err = decodeAdtyOptionSecret(row.Key, stored)
				if err != nil {
					value = ""
				} // existing credential-reentry warning remains visible
			}
			// Legacy plaintext rows remain readable in memory without mutating DB during GET.
		}
		values[key] = value
	}
	return values, versions, nil
}
