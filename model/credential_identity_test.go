package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenCreationRequiresCurrentBrowserSession(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &UserSession{}, &UserAccessToken{}, &AdtySite{})
	user := User{Username: "token-owner", Status: common.UserStatusEnabled, AuthVersion: 2}
	require.NoError(t, db.Create(&user).Error)
	session := UserSession{SID: "token-session", UserID: user.Id, Version: 1, UserAuthVersion: 2,
		Status: UserSessionStatusActive, ExpiresAt: time.Now().Add(time.Hour).Unix()}
	require.NoError(t, db.Create(&session).Error)
	identity := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 2, SessionVersion: 1}
	stale := identity
	stale.UserAuthVersion--
	require.ErrorIs(t, CreateUserAccessToken(stale, &UserAccessToken{TokenHash: "unused"}, 1), ErrUserSessionInactive)
	require.NoError(t, CreateUserAccessToken(identity, &UserAccessToken{TokenHash: "active"}, 1))
}

func TestPasswordResetRequiresOriginalChallengeIdentity(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &AdtySite{}, &UserSession{}, &UserAccessToken{})
	user := User{Username: "reset-owner", Email: "reset@example.com", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, AuthVersion: 1, Password: "original-hash"}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Model(&user).UpdateColumn("username", "renamed-user").Error)
	user.Username = "reset-owner"
	outcome, err := ResetUserPasswordForChallenge(&user, "NewAccountPassword", 0)
	require.ErrorIs(t, err, ErrEmailNotFound)
	assert.Equal(t, PasswordResetNotCommitted, outcome.State)
	var stored User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, "original-hash", stored.Password)
}
