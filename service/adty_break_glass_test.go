package service

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
