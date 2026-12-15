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

	// Half-initialized state (Root exists without mode options): must NOT backfill setup marker.
	CheckSetup()
	assert.False(t, constant.Setup)
	assert.Nil(t, GetSetup())

	// Once both mode options are persisted, CheckSetup backfills the setup marker into options.
	require.NoError(t, SaveOptionsTx(db, map[string]string{
		"SelfUseModeEnabled": "false",
		"DemoSiteEnabled":    "false",
	}))
	CheckSetup()
	assert.True(t, constant.Setup)

	var opt Option
	require.NoError(t, db.Where("key = ?", adtyStoreSetupKey).First(&opt).Error)
	assert.NotEmpty(t, opt.Value)
}

func TestEvaluatePostgreSQLServerVersionAllowNewerEscapeHatch(t *testing.T) {
	t.Setenv("ADTY_ALLOW_PG_NEWER", "")
	assert.NoError(t, evaluatePostgreSQLServerVersion(180001, "primary", true))
	errOld := evaluatePostgreSQLServerVersion(170005, "primary", true)
	require.Error(t, errOld)
	assert.NotContains(t, errOld.Error(), "ADTY_ALLOW_PG_NEWER=true")
	errNew := evaluatePostgreSQLServerVersion(190000, "primary", true)
	require.Error(t, errNew)
	assert.Contains(t, errNew.Error(), "ADTY_ALLOW_PG_NEWER=true")

	t.Setenv("ADTY_ALLOW_PG_NEWER", "true")
	assert.NoError(t, evaluatePostgreSQLServerVersion(190000, "primary", true))
	assert.Error(t, evaluatePostgreSQLServerVersion(170005, "primary", true))

	// PreflightLogDB skips when LOG_SQL_DSN is unset and fails fast on non-PostgreSQL DSN.
	t.Setenv("LOG_SQL_DSN", "")
	assert.NoError(t, PreflightLogDB())
	t.Setenv("LOG_SQL_DSN", "mysql://user:pass@localhost:3306/logdb")
	assert.Error(t, PreflightLogDB())
}

func TestMigrateAdtySiteStaffManagerRoleToFinance(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, db.AutoMigrate(&AdtySiteStaff{}))
	require.NoError(t, db.Create(&AdtySiteStaff{
		SiteId: 1, OwnerUserId: 10, UserId: 100, Username: "legacy_mgr",
		DisplayName: "Mgr", Role: "manager", Permissions: `["customers.read"]`, Status: "enabled", Version: 1,
	}).Error)
	require.NoError(t, db.Create(&AdtySiteStaff{
		SiteId: 1, OwnerUserId: 10, UserId: 101, Username: "cur_support",
		DisplayName: "Sup", Role: "support", Permissions: `["customers.read"]`, Status: "enabled", Version: 1,
	}).Error)

	// Run twice to confirm idempotency.
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, true))
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, true))

	var mgr, sup AdtySiteStaff
	require.NoError(t, db.Where("username = ?", "legacy_mgr").First(&mgr).Error)
	require.NoError(t, db.Where("username = ?", "cur_support").First(&sup).Error)
	assert.Equal(t, "finance", mgr.Role)
	assert.Equal(t, "support", sup.Role)
}

func TestOfficialAuditRedactsSecurityProofWithoutBreakingPayoutProof(t *testing.T) {
	assert.True(t, shouldRedactAuditField("X-Security-Proof", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("security_proof", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("proof_token", "opaque-proof-123"))
	assert.True(t, shouldRedactAuditField("custom_security_proof", "opaque-proof-123"))
	// Normal payout receipt proof field MUST NOT be false-positive redacted.
	assert.False(t, shouldRedactAuditField("proof", "txhash-0xabc123"))
	assert.False(t, shouldRedactAuditField("payout_proof", "txhash-0xabc123"))

	redacted := RedactAuditText(`header X-Security-Proof: abcdef123456 and payout proof: tx-999`)
	assert.NotContains(t, redacted, "abcdef123456")
	assert.Contains(t, redacted, "tx-999")
}
