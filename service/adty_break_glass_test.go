package service

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParseBreakGlassCLIArgsRejectsCleartextPasswordFlag(t *testing.T) {
	_, err := ParseBreakGlassCLIArgs([]string{"--reset-password", "--password=Secret123456!", "--reason", "lost"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--password")

	_, err = ParseBreakGlassCLIArgs([]string{"--reset-password", "--password", "Secret123456!", "--reason", "lost"}, nil)
	require.Error(t, err)

	opts, err := ParseBreakGlassCLIArgs([]string{"--reset-password", "--password-stdin", "--reason", "lost"}, strings.NewReader("NewStrongPass#2026!\n"))
	require.NoError(t, err)
	assert.True(t, opts.ResetPassword)
	assert.Equal(t, "NewStrongPass#2026!", opts.NewPassword)
}

func TestBreakGlassStdinPasswordLengthCountsUnicodeCharacters(t *testing.T) {
	for _, tc := range []struct {
		count int
		valid bool
	}{{11, false}, {12, true}, {128, true}, {129, false}} {
		password := strings.Repeat("字", tc.count)
		_, err := ParseBreakGlassCLIArgs([]string{"--password-stdin", "--reason", "recovery"}, strings.NewReader(password))
		if tc.valid {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}

func TestExecuteBreakGlassActionRequiresLogDBAndEnforcesRedlines(t *testing.T) {
	db := setupW1AHardeningTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.UserSession{}, &model.UserAccessToken{}, &model.AuditIntent{}, &model.AuditLog{}))

	origLogDB := model.LOG_DB
	defer func() { model.LOG_DB = origLogDB }()

	root := model.User{
		Username:    "root_bg",
		Password:    "oldhash",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 2,
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: root.Id, Secret: "dummy", IsEnabled: true}).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID:             "sess-bg-1",
		UserID:          root.Id,
		UserAuthVersion: 2,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     strings.Repeat("a", 64),
		LoginMethod:     "password",
		ExpiresAt:       time.Now().Add(time.Hour).Unix(),
	}).Error)

	// Without LOG_DB, break-glass must refuse to continue silently.
	model.LOG_DB = nil
	_, err := ExecuteBreakGlassAction(BreakGlassOptions{
		Username:      "root_bg",
		Reason:        "lost authenticator",
		Reset2FA:      true,
		ResetPassword: true,
	})
	require.Error(t, err)

	// With LOG_DB initialized, break-glass succeeds, bumps auth_version, sets flags,
	// clears 2FA, revokes sessions, and delivers immutable audit log.
	model.LOG_DB = db
	var out, errBuf bytes.Buffer
	code := ExecuteBreakGlassCLI([]string{"--username", "root_bg", "--reset-2fa", "--generate-password", "--reason", "lost device"}, nil, &out, &errBuf)
	require.Equal(t, 0, code, "stderr=%s", errBuf.String())
	assert.Contains(t, out.String(), "One-time temporary password")

	var updated model.User
	require.NoError(t, db.First(&updated, root.Id).Error)
	assert.Equal(t, int64(3), updated.AuthVersion)
	assert.True(t, updated.MustChangePassword)
	assert.True(t, updated.TwoFARebindRequired)

	var twoFACount int64
	require.NoError(t, db.Model(&model.TwoFA{}).Where("user_id = ?", root.Id).Count(&twoFACount).Error)
	assert.Equal(t, int64(0), twoFACount)

	var activeSess int64
	require.NoError(t, db.Model(&model.UserSession{}).Where("user_id = ? AND status <> ?", root.Id, model.UserSessionStatusRevoked).Count(&activeSess).Error)
	assert.Equal(t, int64(0), activeSess)

	var auditCount int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "root.break_glass").Count(&auditCount).Error)
	assert.Equal(t, int64(1), auditCount)
}

func TestRootWith2FACannotDowngradeToPasswordOnHighRiskScope(t *testing.T) {
	stateWith2FA := model.UserVerificationState{
		Role:        common.RoleRootUser,
		HasPassword: true,
		HasEmail:    true,
		HasTwoFA:    true,
	}
	methods := importantOperationMethodsForScope(VerificationScopeOptionSecurityUpdate, stateWith2FA, []string{VerificationMethodTwoFA})
	assert.Equal(t, []string{VerificationMethodTwoFA}, methods)

	methodsChannel := importantOperationMethodsForScope(VerificationScopeChannelKeyRead, stateWith2FA, []string{VerificationMethodTwoFA})
	assert.Equal(t, []string{VerificationMethodTwoFA}, methodsChannel)

	stateWithout2FA := model.UserVerificationState{
		Role:        common.RoleRootUser,
		HasPassword: true,
		HasEmail:    true,
		HasTwoFA:    false,
	}
	methodsNo2FA := importantOperationMethodsForScope(VerificationScopeOptionSecurityUpdate, stateWithout2FA, nil)
	assert.Equal(t, []string{VerificationMethodPassword}, methodsNo2FA)
}

func TestBreakGlassCLICommitStillPrintsPasswordAndWarningsOnPostCommitFailure(t *testing.T) {
	t.Run("DeliverAuditIntent failure still outputs credentials and audit event id", func(t *testing.T) {
		db := setupW1AHardeningTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.UserSession{}, &model.UserAccessToken{}, &model.AuditIntent{}, &model.AuditLog{}))

		// Separate broken LOG_DB missing audit_logs table so primary commit succeeds but DeliverAuditIntent fails.
		brokenLogDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		brokenSQLDB, err := brokenLogDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = brokenSQLDB.Close() })

		origLogDB := model.LOG_DB
		model.LOG_DB = brokenLogDB
		t.Cleanup(func() { model.LOG_DB = origLogDB })

		root := model.User{
			Username:    "root_bg_logfail",
			Password:    "oldhash",
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			AuthVersion: 1,
		}
		require.NoError(t, db.Create(&root).Error)

		var out, errBuf bytes.Buffer
		code := ExecuteBreakGlassCLI([]string{"--username", "root_bg_logfail", "--generate-password", "--reason", "audit outage test"}, nil, &out, &errBuf)
		assert.Equal(t, 1, code)
		assert.Contains(t, out.String(), "audit_event_id=")
		assert.Contains(t, out.String(), "One-time temporary password (shown once):")
		assert.Contains(t, errBuf.String(), "LOG_DB audit delivery failed")

		var updated model.User
		require.NoError(t, db.First(&updated, root.Id).Error)
		assert.Equal(t, int64(2), updated.AuthVersion)
		assert.True(t, updated.MustChangePassword)
	})

	t.Run("PublishUserAuthCache failure still outputs credentials and audit event id", func(t *testing.T) {
		db := setupW1AHardeningTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.UserSession{}, &model.UserAccessToken{}, &model.AuditIntent{}, &model.AuditLog{}))

		origLogDB := model.LOG_DB
		origRedis := common.RedisEnabled
		origRDB := common.RDB
		model.LOG_DB = db

		mr := miniredis.RunT(t)
		client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
		mr.Close() // Force Redis auth cache publish to fail after primary DB commit.
		common.RedisEnabled = true
		common.RDB = client
		t.Cleanup(func() {
			model.LOG_DB = origLogDB
			common.RedisEnabled = origRedis
			common.RDB = origRDB
			_ = client.Close()
		})

		root := model.User{
			Username:    "root_bg_redisfail",
			Password:    "oldhash",
			Role:        common.RoleRootUser,
			Status:      common.UserStatusEnabled,
			AuthVersion: 1,
		}
		require.NoError(t, db.Create(&root).Error)

		var out, errBuf bytes.Buffer
		code := ExecuteBreakGlassCLI([]string{"--username", "root_bg_redisfail", "--generate-password", "--reason", "redis outage test"}, nil, &out, &errBuf)
		assert.Equal(t, 1, code)
		assert.Contains(t, out.String(), "audit_event_id=")
		assert.Contains(t, out.String(), "One-time temporary password (shown once):")
		assert.Contains(t, errBuf.String(), "Redis auth cache broadcast failed")
	})
}

func TestRootHighRiskStepUpRejectsBackupCodesAnd2FALockout(t *testing.T) {
	db := setupW1AHardeningTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.AuthFlow{}, &model.UserSession{}, &model.UserAccessToken{}))

	root := model.User{
		Username:    "root_totp_strict",
		Password:    "hashed",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&root).Error)

	const secret = "JBSWY3DPEHPK3PXP"
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	sealedSeed, err := model.SealTwoFASecret(root.Id, secret)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TwoFA{
		UserId:    root.Id,
		Secret:    sealedSeed,
		IsEnabled: true,
	}).Error)
	backupPlain := "ABCD-1234"
	require.NoError(t, model.ReplaceBackupCodesWithAuthVersion(root.Id, []string{backupPlain}))

	var refreshedRoot model.User
	require.NoError(t, db.First(&refreshedRoot, root.Id).Error)
	bundle, err := CreateLoginSessionOnSite(refreshedRoot.Id, 0, "password", "127.0.0.1", "break-glass-test")
	require.NoError(t, err)
	identity, err := ParseAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	op := OptionSecurityUpdateOperation("SMTPServer")

	// Root with 2FA on high-risk scope MUST reject valid backup recovery codes without consuming them.
	_, err = VerifySecurityInput(identity, VerificationInput{
		Method:  VerificationMethodTwoFA,
		Scope:   op.Scope,
		Context: op.Context,
		Code:    backupPlain,
	})
	require.ErrorIs(t, err, ErrVerificationFailed)
	unusedCount, err := model.GetUnusedBackupCodeCount(refreshedRoot.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, unusedCount, "rejected backup code must not be consumed")

	// Live 6-digit TOTP succeeds on the same high-risk scope.
	liveCode, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	proof, err := VerifySecurityInput(identity, VerificationInput{
		Method:  VerificationMethodTwoFA,
		Scope:   op.Scope,
		Context: op.Context,
		Code:    liveCode,
	})
	require.NoError(t, err)
	require.NotNil(t, proof)

	// 5 consecutive wrong 2FA guesses via CheckLoginTwoFactor trigger temporary lockout.
	twoFA, err := model.GetTwoFAByUserId(refreshedRoot.Id)
	require.NoError(t, err)
	for range common.MaxFailAttempts - 1 {
		_, _, err = CheckLoginTwoFactor(twoFA, "000000")
		require.ErrorIs(t, err, ErrVerificationFailed)
	}
	_, _, err = CheckLoginTwoFactor(twoFA, "000000")
	require.ErrorIs(t, err, ErrVerificationLocked)
	assert.ErrorIs(t, err, model.ErrTwoFALocked)

	// Once locked, even VerifyTwoFactorCode rejects a valid TOTP.
	liveCode2, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	err = VerifyTwoFactorCode(twoFA, liveCode2)
	require.ErrorIs(t, err, ErrVerificationLocked)
}
