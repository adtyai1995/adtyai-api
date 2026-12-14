package model

import (
	"os"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openOptionSealTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&Option{}))
	return db
}

func storedOptionValue(t *testing.T, db *gorm.DB, key string) string {
	t.Helper()
	var row Option
	require.NoError(t, db.Where(commonKeyCol+" = ?", key).First(&row).Error)
	return row.Value
}

func TestSealLegacyOptionSecretsSealsOnlyPlaintextCredentialsAndIsRepeatable(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", sealTestKey)
	db := openOptionSealTestDB(t)

	alreadySealed, err := encodeAdtyOptionSecret("ResendApiKey", "resend-key")
	require.NoError(t, err)
	for key, value := range map[string]string{
		"SMTPToken":          "smtp-token",
		"TurnstileSecretKey": "turnstile-secret",
		"ResendApiKey":       alreadySealed,
		"WorkerValidKey":     "",
		"SMTPServer":         "smtp.example.invalid",
		"Notice":             "adty:secret:v1:looks-sealed-but-is-not-a-credential",
	} {
		require.NoError(t, db.Create(&Option{Key: key, Value: value}).Error)
	}

	sealed, err := SealLegacyOptionSecrets(db)
	require.NoError(t, err)
	assert.Equal(t, 2, sealed, "only the two plaintext credentials are sealed")

	for key, want := range map[string]string{"SMTPToken": "smtp-token", "TurnstileSecretKey": "turnstile-secret", "ResendApiKey": "resend-key"} {
		stored := storedOptionValue(t, db, key)
		assert.True(t, strings.HasPrefix(stored, adtySecretPrefix), "%s must be sealed", key)
		assert.NotContains(t, stored, want)
		plain, err := decodeAdtyOptionSecret(key, stored)
		require.NoError(t, err)
		assert.Equal(t, want, plain, "%s keeps its value", key)
	}
	assert.Equal(t, alreadySealed, storedOptionValue(t, db, "ResendApiKey"), "a sealed row is not rewritten")
	assert.Empty(t, storedOptionValue(t, db, "WorkerValidKey"), "an empty credential stays empty")
	assert.Equal(t, "smtp.example.invalid", storedOptionValue(t, db, "SMTPServer"), "a non-credential option is left alone")
	assert.Equal(t, "adty:secret:v1:looks-sealed-but-is-not-a-credential", storedOptionValue(t, db, "Notice"))

	again, err := SealLegacyOptionSecrets(db)
	require.NoError(t, err)
	assert.Zero(t, again, "nothing is left to seal on the next start")
}

// A sealed value is bound to its option key, so moving it to another option does not open.
func TestSealedOptionSecretIsBoundToItsKey(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", sealTestKey)
	db := openOptionSealTestDB(t)
	require.NoError(t, db.Create(&Option{Key: "SMTPToken", Value: "smtp-token"}).Error)
	_, err := SealLegacyOptionSecrets(db)
	require.NoError(t, err)
	_, err = decodeAdtyOptionSecret("ResendApiKey", storedOptionValue(t, db, "SMTPToken"))
	require.Error(t, err)
}

func TestSealLegacyOptionSecretsFailsClosedWithoutTheKey(t *testing.T) {
	noEncryptionKey(t)
	db := openOptionSealTestDB(t)
	require.NoError(t, db.Create(&Option{Key: "SMTPToken", Value: "smtp-token"}).Error)

	sealed, err := SealLegacyOptionSecrets(db)
	require.Error(t, err)
	assert.Zero(t, sealed)
	assert.NotContains(t, err.Error(), "smtp-token", "the error must not carry the credential")
	assert.Equal(t, "smtp-token", storedOptionValue(t, db, "SMTPToken"), "without the key nothing is changed")
}

func TestSealLegacyOptionSecretsNeedsNoKeyWhenThereIsNothingToSeal(t *testing.T) {
	noEncryptionKey(t)
	db := openOptionSealTestDB(t)
	require.NoError(t, db.Create(&Option{Key: "SMTPToken", Value: adtySecretPrefix + "already-sealed"}).Error)
	require.NoError(t, db.Create(&Option{Key: "SMTPServer", Value: "smtp.example.invalid"}).Error)

	sealed, err := SealLegacyOptionSecrets(db)
	require.NoError(t, err)
	assert.Zero(t, sealed)

	bare, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sealed, err = SealLegacyOptionSecrets(bare)
	require.NoError(t, err)
	assert.Zero(t, sealed, "a database without the options table is fine")
}

// The startup migration is what seals the credentials, so it has to be wired into it. Run it on
// the installed PostgreSQL 18 schema twice: the second start must change nothing.
func TestAdtyMigrationSealsLegacyPlaintextOptionSecretsPostgres18(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ADTY_TEST_PG18_DSN"))
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN to run PostgreSQL 18 schema/migration verification")
	}
	t.Setenv("CRYPTO_SECRET", sealTestKey)
	db := openIsolatedPG18Schema(t, dsn)
	require.NoError(t, db.AutoMigrate(&Option{}, &User{}, &Token{}, &PaymentOrder{}, &TwoFA{}))
	require.NoError(t, db.Create(&Option{Key: "SMTPToken", Value: "legacy-smtp-token"}).Error)
	require.NoError(t, db.Create(&Option{Key: "ResendApiKey", Value: "legacy-resend-key"}).Error)
	require.NoError(t, db.Create(&Option{Key: "SMTPServer", Value: "smtp.example.invalid"}).Error)

	require.NoError(t, MigrateAdtyTablesOn(db))

	sealedValues := map[string]string{}
	for key, plain := range map[string]string{"SMTPToken": "legacy-smtp-token", "ResendApiKey": "legacy-resend-key"} {
		var row Option
		require.NoError(t, db.Where("key = ?", key).First(&row).Error)
		assert.True(t, strings.HasPrefix(row.Value, adtySecretPrefix), "%s must be sealed in the database", key)
		assert.NotContains(t, row.Value, plain)
		opened, err := decodeAdtyOptionSecret(key, row.Value)
		require.NoError(t, err)
		assert.Equal(t, plain, opened, "%s keeps its value", key)
		sealedValues[key] = row.Value
	}
	var plainOption Option
	require.NoError(t, db.Where("key = ?", "SMTPServer").First(&plainOption).Error)
	assert.Equal(t, "smtp.example.invalid", plainOption.Value, "an option that is not a credential is left alone")

	require.NoError(t, MigrateAdtyTablesOn(db), "a second start must be a no-op")
	for key, want := range sealedValues {
		var row Option
		require.NoError(t, db.Where("key = ?", key).First(&row).Error)
		assert.Equal(t, want, row.Value, "%s is not rewritten on the second start", key)
	}
}
