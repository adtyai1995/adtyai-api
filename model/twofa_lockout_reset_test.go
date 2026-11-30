package model

import (
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTOTPVerificationIgnoresLegacyLockoutAndRejectsReplay(t *testing.T) {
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
	user := User{Username: "twofa-legacy-lock", Password: "password"}
	require.NoError(t, db.Create(&user).Error)
	lockedUntil := time.Now().Add(time.Minute)
	twoFA := TwoFA{
		UserId: user.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true,
		FailedAttempts: 5, LockedUntil: &lockedUntil,
	}
	require.NoError(t, db.Create(&twoFA).Error)

	for range 6 {
		valid, err := twoFA.ValidateTOTPAndUpdateUsage("invalid")
		require.NoError(t, err)
		assert.False(t, valid)
	}
	code, err := totp.GenerateCode(twoFA.Secret, time.Now())
	require.NoError(t, err)
	valid, err := twoFA.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	require.True(t, valid)
	valid, err = twoFA.ValidateTOTPAndUpdateUsage(code)
	require.NoError(t, err)
	assert.False(t, valid)
}
