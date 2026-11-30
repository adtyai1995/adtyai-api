package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCheckSetupPersistsToOptionsNotLegacySetupsTable(t *testing.T) {
	dsn := "file:TestCheckSetupPersistsToOptions?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, db.AutoMigrate(&Option{}, &User{}))
	// Explicitly do NOT create a legacy "setups" table.
	require.NoError(t, db.Create(&User{
		Username: "root_setup_test",
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}).Error)

	oldDB := DB
	oldSetup := constant.Setup
	DB = db
	constant.Setup = false
	t.Cleanup(func() {
		DB = oldDB
		constant.Setup = oldSetup
	})

	CheckSetup()
	assert.True(t, constant.Setup)

	var opt Option
	require.NoError(t, db.Where("key = ?", adtyStoreSetupKey).First(&opt).Error)
	assert.NotEmpty(t, opt.Value)
}

func TestEvaluatePostgreSQLServerVersionAllowNewerEscapeHatch(t *testing.T) {
	t.Setenv("ADTY_ALLOW_PG_NEWER", "")
	assert.NoError(t, evaluatePostgreSQLServerVersion(180001, "primary", true))
	assert.Error(t, evaluatePostgreSQLServerVersion(170005, "primary", true))
	assert.Error(t, evaluatePostgreSQLServerVersion(190000, "primary", true))

	t.Setenv("ADTY_ALLOW_PG_NEWER", "true")
	assert.NoError(t, evaluatePostgreSQLServerVersion(190000, "primary", true))
	assert.Error(t, evaluatePostgreSQLServerVersion(170005, "primary", true))
}

func TestOfficialAuditRedactsSecurityProofWithoutBreakingPayoutProof(t *testing.T) {
	assert.True(t, shouldRedactAuditField("X-Security-Proof", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("security_proof", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("proof_token", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("custom_security_proof", "opaque-proof-123"))
	// Normal payout receipt proof field MUST NOT be false-positive redacted.
	assert.False(t, shouldRedactAuditField("proof", "txhash-0xabc123"))
	assert.False(t, shouldRedactAuditField("payout_proof", "txhash-0xabc123"))

	redacted := sanitizeOfficialAuditText(`header X-Security-Proof: abcdef123456 and payout proof: tx-999`)
	assert.NotContains(t, redacted, "abcdef123456")
	assert.Contains(t, redacted, "tx-999")
}
