package model

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_02_ResellerOptionSnapshotReadOnlyAndKeyedVersion(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	db := setupB2ModelTestDB(t, &Option{})

	secretKey := adty_setting.ResellerSettingModule + "." + adty_setting.ResellerKeyCloudflareTok
	require.NoError(t, db.Create(&Option{Key: secretKey, Value: "legacy-plain-cf-token"}).Error)

	values, versions, err := ResellerOptionSnapshot(db)
	require.NoError(t, err)
	assert.Equal(t, "legacy-plain-cf-token", values[adty_setting.ResellerKeyCloudflareTok], "legacy plaintext secret must stay readable on read-only snapshot")
	rawSHA := fmt.Sprintf("%x", sha256.Sum256([]byte("legacy-plain-cf-token")))
	assert.NotEmpty(t, versions[adty_setting.ResellerKeyCloudflareTok])
	assert.NotEqual(t, rawSHA, versions[adty_setting.ResellerKeyCloudflareTok], "secret version token must use keyed HMAC instead of raw SHA-256")

	// Verify DB row was NOT mutated during read-only snapshot.
	var persisted Option
	require.NoError(t, db.Where(&Option{Key: secretKey}).First(&persisted).Error)
	assert.Equal(t, "legacy-plain-cf-token", persisted.Value)
}
