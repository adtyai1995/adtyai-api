package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/pquerna/otp/totp"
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
	user := User{Username: "twofa-lockout", Password: "password"}
	require.NoError(t, db.Create(&user).Error)
	twoFA := TwoFA{
		UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true,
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
	code, err := totp.GenerateCode(twoFA.Secret, time.Now())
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

	code, err = totp.GenerateCode(twoFA.Secret, time.Now())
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
