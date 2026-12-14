package model

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const sealTestKey = "0123456789abcdef0123456789abcdef"

func openTwoFASealTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&User{}, &TwoFA{}))
	return db
}

// A stored seed that is not in the sealed format is never used: whoever can edit
// the database could otherwise write a seed they know and compute the codes.
func TestTwoFASeedMustBeSealedToBeUsed(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", sealTestKey)

	unsealed := TwoFA{UserId: 11, Secret: enrollmentTestSecret}
	_, err := unsealed.OpenSecret(nil)
	require.ErrorIs(t, err, ErrTwoFASecretNotSealed, "an unsealed seed must be refused")

	sealed, err := SealTwoFASecret(11, enrollmentTestSecret)
	require.NoError(t, err)
	assert.NotContains(t, sealed, enrollmentTestSecret)
	own := TwoFA{UserId: 11, Secret: sealed}
	opened, err := own.OpenSecret(nil)
	require.NoError(t, err)
	assert.Equal(t, enrollmentTestSecret, opened)

	// The seal is bound to the account: copied onto another user it does not open.
	moved := TwoFA{UserId: 12, Secret: sealed}
	_, err = moved.OpenSecret(nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrTwoFASecretNotSealed)

	empty := TwoFA{UserId: 11}
	_, err = empty.OpenSecret(nil)
	require.Error(t, err)
}

func TestSealLegacyTwoFASecretsSealsOnlyUnsealedRowsAndIsRepeatable(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", sealTestKey)
	db := openTwoFASealTestDB(t)
	previousDB := DB
	DB = db
	t.Cleanup(func() { DB = previousDB })

	alreadySealed, err := SealTwoFASecret(2, enrollmentTestSecret)
	require.NoError(t, err)
	require.NoError(t, db.Create(&TwoFA{UserId: 1, Secret: enrollmentTestSecret, IsEnabled: true}).Error)
	require.NoError(t, db.Create(&TwoFA{UserId: 2, Secret: alreadySealed, IsEnabled: true}).Error)
	require.NoError(t, db.Create(&TwoFA{UserId: 3, Secret: "JBSWY3DPEHPK3PXQ", IsEnabled: false}).Error)
	// A soft-deleted row is still a stored seed.
	deleted := TwoFA{UserId: 4, Secret: "JBSWY3DPEHPK3PXR", IsEnabled: true}
	require.NoError(t, db.Create(&deleted).Error)
	require.NoError(t, db.Delete(&deleted).Error)

	sealed, err := SealLegacyTwoFASecrets(db)
	require.NoError(t, err)
	assert.Equal(t, 3, sealed)

	want := map[int]string{1: enrollmentTestSecret, 2: enrollmentTestSecret, 3: "JBSWY3DPEHPK3PXQ", 4: "JBSWY3DPEHPK3PXR"}
	var rows []TwoFA
	require.NoError(t, db.Unscoped().Order("user_id ASC").Find(&rows).Error)
	require.Len(t, rows, 4)
	for _, row := range rows {
		assert.True(t, strings.HasPrefix(row.Secret, adtySecretPrefix), "user %d must be sealed", row.UserId)
		plain, openErr := row.OpenSecret(nil)
		require.NoError(t, openErr, "user %d", row.UserId)
		assert.Equal(t, want[row.UserId], plain, "user %d keeps the same seed", row.UserId)
		if row.UserId == 2 {
			assert.Equal(t, alreadySealed, row.Secret, "a sealed row must not be rewritten")
		}
	}

	// Nothing is left to seal on the next start.
	again, err := SealLegacyTwoFASecrets(db)
	require.NoError(t, err)
	assert.Zero(t, again)

	// The sealed seed still produces working codes for the owner.
	var owner TwoFA
	require.NoError(t, db.Where("user_id = ?", 1).First(&owner).Error)
	code, err := totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	valid, err := owner.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.True(t, valid)
}

func TestSealLegacyTwoFASecretsNeedsNoKeyWhenThereIsNothingToSeal(t *testing.T) {
	noEncryptionKey(t)
	db := openTwoFASealTestDB(t)
	require.NoError(t, db.Create(&TwoFA{UserId: 1, Secret: adtySecretPrefix + "already-sealed"}).Error)
	require.NoError(t, db.Create(&TwoFA{UserId: 2, Secret: ""}).Error)

	sealed, err := SealLegacyTwoFASecrets(db)
	require.NoError(t, err)
	assert.Zero(t, sealed)

	// A database without the table at all (a partial test schema) is fine too.
	bare, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sealed, err = SealLegacyTwoFASecrets(bare)
	require.NoError(t, err)
	assert.Zero(t, sealed)
}

func TestSealLegacyTwoFASecretsFailsClosedWithoutTheKey(t *testing.T) {
	noEncryptionKey(t)
	db := openTwoFASealTestDB(t)
	require.NoError(t, db.Create(&TwoFA{UserId: 1, Secret: enrollmentTestSecret, IsEnabled: true}).Error)

	sealed, err := SealLegacyTwoFASecrets(db)
	require.Error(t, err)
	assert.Zero(t, sealed)
	assert.NotContains(t, err.Error(), enrollmentTestSecret, "the error must not carry the seed")

	var row TwoFA
	require.NoError(t, db.First(&row).Error)
	assert.Equal(t, enrollmentTestSecret, row.Secret, "without the key nothing is changed")
}

func noEncryptionKey(t *testing.T) {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "")
	previous := common.CryptoSecret
	common.CryptoSecret = ""
	t.Cleanup(func() { common.CryptoSecret = previous })
}

// The startup migration is what seals the seeds, so it has to be wired into it:
// refusing unsealed seeds without it would lock their owners out.
func TestAdtyMigrationSealsLegacyTwoFASecretsPostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN to run PostgreSQL 18 schema/migration verification")
	}
	t.Setenv("CRYPTO_SECRET", sealTestKey)
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &PaymentOrder{}, &TwoFA{}))
	require.NoError(t, db.Create(&TwoFA{UserId: 21, Secret: enrollmentTestSecret, IsEnabled: true}).Error)

	require.NoError(t, MigrateAdtyTablesOn(db))

	var row TwoFA
	require.NoError(t, db.Where("user_id = ?", 21).First(&row).Error)
	assert.True(t, strings.HasPrefix(row.Secret, adtySecretPrefix))
	plain, err := row.OpenSecret(nil)
	require.NoError(t, err)
	assert.Equal(t, enrollmentTestSecret, plain)

	sealedValue := row.Secret
	require.NoError(t, MigrateAdtyTablesOn(db), "a second start must be a no-op")
	require.NoError(t, db.Where("user_id = ?", 21).First(&row).Error)
	assert.Equal(t, sealedValue, row.Secret)
}
