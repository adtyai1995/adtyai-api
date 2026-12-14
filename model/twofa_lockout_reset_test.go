package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTOTPVerificationEnforcesLockoutResetsOnSuccessAndRejectsReplay(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&User{}, &TwoFA{}))
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	user := User{Username: "twofa-lockout", Password: "password"}
	require.NoError(t, db.Create(&user).Error)
	sealedSeed, err := SealTwoFASecret(user.Id, enrollmentTestSecret)
	require.NoError(t, err)
	twoFA := TwoFA{
		UserId: user.Id, Secret: sealedSeed, IsEnabled: true,
	}
	require.NoError(t, db.Create(&twoFA).Error)

	// 4 wrong guesses do not lock yet.
	for i := 1; i < common.MaxFailAttempts; i++ {
		valid, err := twoFA.ValidateTOTPAndUpdateUsage("000000")
		require.NoError(t, err)
		assert.False(t, valid)
		assert.Equal(t, i, twoFA.FailedAttempts)
		assert.False(t, twoFA.IsLocked())
	}

	// 5th consecutive wrong guess locks 2FA for LockoutDuration (300s).
	valid, err := twoFA.ValidateTOTPAndUpdateUsage("000000")
	require.ErrorIs(t, err, ErrTwoFALocked)
	assert.ErrorIs(t, err, ErrPasswordVerificationLocked)
	assert.False(t, valid)
	require.NotNil(t, twoFA.LockedUntil)
	assert.True(t, twoFA.IsLocked())
	assert.InDelta(t, float64(common.LockoutDuration), time.Until(*twoFA.LockedUntil).Seconds(), 15)

	// Even a valid TOTP code must be rejected while locked.
	code, err := totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	valid, err = twoFA.ValidateTOTPAndUpdateUsage(code)
	require.ErrorIs(t, err, ErrTwoFALocked)
	assert.False(t, valid)

	// Once lockout expires, a wrong guess starts a new window (count=1), and a
	// subsequent valid TOTP clears failed_attempts & locked_until and blocks replay.
	expired := time.Now().Add(-time.Second)
	require.NoError(t, db.Model(&TwoFA{}).Where("id = ?", twoFA.Id).Update("locked_until", &expired).Error)
	valid, err = twoFA.ValidateTOTPAndUpdateUsage("000000")
	require.NoError(t, err)
	assert.False(t, valid)
	assert.Equal(t, 1, twoFA.FailedAttempts)
	assert.Nil(t, twoFA.LockedUntil)

	code, err = totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	valid, err = twoFA.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	require.True(t, valid)
	assert.Equal(t, 0, twoFA.FailedAttempts)
	assert.Nil(t, twoFA.LockedUntil)

	var persisted TwoFA
	require.NoError(t, db.First(&persisted, twoFA.Id).Error)
	assert.Equal(t, 0, persisted.FailedAttempts)
	assert.Nil(t, persisted.LockedUntil)

	// Replay of the same TOTP step must still be rejected.
	valid, err = twoFA.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.False(t, valid)
}

const enrollmentTestSecret = "JBSWY3DPEHPK3PXP"

func setupPendingEnrollment(t *testing.T) (*gorm.DB, AuthSessionIdentity, string) {
	t.Helper()
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	db := setupB2ModelTestDB(t, &User{}, &UserSession{}, &TwoFA{}, &AuthFlow{}, &UserAccessToken{})
	user := User{Username: "enroll", Password: "fixture", Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&user).Error)
	session := UserSession{
		SID: "enroll-session", UserID: user.Id, Version: 1, UserAuthVersion: 1,
		Status: UserSessionStatusActive, LoginMethod: "password", RefreshHash: strings.Repeat("a", 64),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&session).Error)
	identity := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1}
	proof := &AuthFlowAuthorization{AuthSessionIdentity: identity, ProofID: 1}
	flow, err := CreateTwoFAEnrollment(identity, proof, enrollmentTestSecret, nil, time.Now().Add(time.Minute))
	require.NoError(t, err)
	return db, identity, flow
}

func TestTwoFAEnrollmentConsumesChallengeAfterFiveMixedInvalidCodes(t *testing.T) {
	_, identity, flow := setupPendingEnrollment(t)
	now := time.Now()
	var numeric string
	for i := 0; ; i++ {
		numeric = fmt.Sprintf("%06d", i)
		_, current := common.MatchTOTPStep(enrollmentTestSecret, numeric, now)
		_, next := common.MatchTOTPStep(enrollmentTestSecret, numeric, now.Add(30*time.Second))
		if !current && !next {
			break
		}
	}
	for _, code := range []string{"bad", numeric, "bad", numeric} {
		require.ErrorIs(t, EnableTwoFAEnrollment(identity, flow, code), ErrTwoFACodeInvalid)
	}
	require.ErrorIs(t, EnableTwoFAEnrollment(identity, flow, "bad"), ErrTwoFASetupInvalid)
	valid, err := totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, EnableTwoFAEnrollment(identity, flow, valid), ErrTwoFASetupInvalid)
	pending, err := GetTwoFAByUserId(identity.UserID)
	require.NoError(t, err)
	require.NotNil(t, pending)
	require.False(t, pending.IsEnabled)
	require.Equal(t, common.MaxFailAttempts, pending.FailedAttempts)
}

func TestTwoFAChangesPreserveCommittedOutcomeWhenCachePublicationFails(t *testing.T) {
	db, identity, flow := setupPendingEnrollment(t)
	priorClient := common.RDB
	client := redis.NewClient(&redis.Options{})
	require.NoError(t, client.Close())
	common.RDB = client
	common.RedisEnabled = true
	t.Cleanup(func() { common.RDB = priorClient })

	valid, err := totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, EnableTwoFAEnrollment(identity, flow, valid), ErrTwoFACommittedCacheSync)
	enabled, err := IsTwoFAEnabled(identity.UserID)
	require.NoError(t, err)
	require.True(t, enabled)
	require.ErrorIs(t, DisableTwoFAWithAuthVersionForActor(identity.UserID, common.RoleRootUser, false), ErrTwoFACommittedCacheSync)
	factor, err := GetTwoFAByUserId(identity.UserID)
	require.NoError(t, err)
	require.Nil(t, factor)
	var updated User
	require.NoError(t, db.First(&updated, identity.UserID).Error)
	require.Equal(t, int64(3), updated.AuthVersion)
	err = DisableTwoFAWithAuthVersionForActor(identity.UserID, common.RoleRootUser, false)
	require.ErrorIs(t, err, ErrTwoFANotEnabled)
	require.NotErrorIs(t, err, ErrTwoFACommittedCacheSync)
}

func TestApprovedTwoFAEnrollmentRevokesExistingPersonalAccessTokens(t *testing.T) {
	db, identity, flow := setupPendingEnrollment(t)
	require.NoError(t, db.Create(&UserAccessToken{UserId: identity.UserID, TokenHash: "before-twofa"}).Error)
	code, err := totp.GenerateCode(enrollmentTestSecret, time.Now())
	require.NoError(t, err)
	require.NoError(t, EnableTwoFAEnrollment(identity, flow, code))
	var count int64
	require.NoError(t, db.Model(&UserAccessToken{}).Where("user_id = ?", identity.UserID).Count(&count).Error)
	require.Zero(t, count, "enabling 2FA must revoke tokens issued before enrollment")
}

func TestApprovedRootTwoFAResetRechecksActorInsideTransaction(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{}, &TwoFA{}, &UserAccessToken{})
	for _, user := range []User{
		{Id: 1, Username: "reset-root-actor", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1},
		{Id: 2, Username: "reset-root-target", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1},
	} {
		require.NoError(t, db.Create(&user).Error)
	}
	require.NoError(t, db.Create(&TwoFA{UserId: 2, Secret: "fixture", IsEnabled: true}).Error)
	require.ErrorIs(t, DisableTwoFAWithAuthVersionForActor(2, common.RoleRootUser, false, 1), ErrRootTwoFARequired)
	active, err := IsTwoFAEnabled(2)
	require.NoError(t, err)
	require.True(t, active)
	require.NoError(t, db.Create(&TwoFA{UserId: 1, Secret: "fixture-actor", IsEnabled: true}).Error)
	require.NoError(t, DisableTwoFAWithAuthVersionForActor(2, common.RoleRootUser, false, 1))
	active, err = IsTwoFAEnabled(2)
	require.NoError(t, err)
	require.False(t, active)
}

func TestVerificationTakesUserBeforeFlow(t *testing.T) {
	db, identity, enrollment := setupPendingEnrollment(t)
	login, _, err := CreateAuthFlow(AuthFlowCreate{
		Purpose: AuthFlowPurposeLoginVerification, UserId: identity.UserID, ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	var order []string
	trace := func(tx *gorm.DB) {
		if table := tx.Statement.Table; table == "users" || table == "auth_flows" {
			order = append(order, table)
		}
	}
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:query_order", trace))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:update_order", trace))
	require.ErrorIs(t, EnableTwoFAEnrollment(identity, enrollment, "bad"), ErrTwoFACodeInvalid)
	require.Contains(t, order, "auth_flows")
	require.Equal(t, "users", order[0])
	order = nil
	err = CreateUserSessionFromLoginFlow(login, &UserSession{UserID: identity.UserID, UserAuthVersion: 1},
		func(*gorm.DB, *AuthFlow, *UserVerificationState) error { return ErrTwoFACodeInvalid })
	require.ErrorIs(t, err, ErrTwoFACodeInvalid)
	require.Contains(t, order, "auth_flows")
	require.Equal(t, "users", order[0])
	_, err = ConsumeAuthFlow(login, AuthFlowMatch{Purpose: AuthFlowPurposeLoginVerification, UserId: identity.UserID})
	require.NoError(t, err, "failed verification must roll back the claim")
}
