package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P1_01_ReplaceBackupCodesRevokesUserPATsAndBumpsAuthVersion(t *testing.T) {
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	db := setupB2ModelTestDB(t, &User{}, &UserSession{}, &TwoFA{}, &UserAccessToken{})

	user := User{Username: "twofa_pat_user", Password: "fixture", Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	session := UserSession{
		SID: "sess-1", UserID: user.Id, Version: 1, UserAuthVersion: 1,
		Status: UserSessionStatusActive, LoginMethod: "password", RefreshHash: strings.Repeat("b", 64),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&session).Error)
	sealed, err := SealTwoFASecret(user.Id, enrollmentTestSecret)
	require.NoError(t, err)
	require.NoError(t, db.Create(&TwoFA{UserId: user.Id, Secret: sealed, IsEnabled: true}).Error)

	pat := UserAccessToken{
		UserId:    user.Id,
		Name:      "existing-pat",
		TokenHint: "pat_1234",
		TokenHash: strings.Repeat("c", 64),
		Scopes:    "profile:read",
		CreatedAt: time.Now().Unix(),
	}
	require.NoError(t, db.Create(&pat).Error)

	identity := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1}
	err = ReplaceBackupCodesForSession(identity, []string{"ABCD-EFGH", "IJKL-MNOP"})
	require.NoError(t, err)

	var updated User
	require.NoError(t, db.First(&updated, user.Id).Error)
	assert.Equal(t, int64(2), updated.AuthVersion)

	var patCount int64
	require.NoError(t, db.Model(&UserAccessToken{}).Where("user_id = ?", user.Id).Count(&patCount).Error)
	assert.Zero(t, patCount, "regenerating 2FA backup codes must delete all existing user PATs")
}
