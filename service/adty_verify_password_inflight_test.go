package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The password step-up must take the same in-flight attempt slots as the login:
// checking the lock and counting a failure are separate steps, so without the
// slots a burst of concurrent requests would each get a password guess.
func TestVerifySecurityInputPasswordTakesInFlightAttemptSlots(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}, &model.AdtySite{}, &model.AdtySiteDomain{}))

	oldDB := model.DB
	oldSecret := common.SessionSecret
	oldRedis := common.RedisEnabled
	oldClient := common.RDB
	oldPassLogin := common.PasswordLoginEnabled
	model.DB = db
	common.SessionSecret = "test-secret-password-inflight"
	common.RedisEnabled, common.RDB = false, nil
	common.PasswordLoginEnabled = true
	common.ResetLoginFailuresForTest()
	InvalidateAdtySiteCache()
	t.Cleanup(func() {
		common.ResetLoginFailuresForTest()
		model.DB = oldDB
		common.SessionSecret = oldSecret
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		common.PasswordLoginEnabled = oldPassLogin
		InvalidateAdtySiteCache()
		_ = sqlDB.Close()
	})

	const password = "InFlightPass123!"
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)
	user := model.User{
		Username:    "inflight_user",
		Password:    hash,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)
	bundle, err := CreateLoginSessionOnSite(user.Id, 0, "password", "127.0.0.1", "inflight-test")
	require.NoError(t, err)
	identity, _, err := ParseDashboardAccessToken(bundle.AccessToken)
	require.NoError(t, err)

	verify := func() error {
		_, verifyErr := VerifySecurityInput(identity, VerificationInput{
			Method:   VerificationMethodPassword,
			Password: password,
			Scope:    VerificationScopeTwoFASetup,
		})
		return verifyErr
	}

	// Concurrent guesses that have not been counted yet occupy every slot.
	var held []*common.LoginAttempt
	for i := 0; i < common.LoginLockLimit; i++ {
		attempt, ok := common.BeginLoginAttempt(user.Username, user.SiteId, user.Id)
		require.True(t, ok)
		held = append(held, attempt)
	}
	err = verify()
	assert.ErrorIs(t, err, model.ErrPasswordVerificationLocked,
		"a password comparison must not run while the in-flight slots are used up")

	// Once the other attempts are done the correct password works again.
	for _, attempt := range held {
		attempt.Done()
	}
	require.NoError(t, verify())

	// A finished verification returns its slot: the full budget is free again.
	for i := 0; i < common.LoginLockLimit; i++ {
		attempt, ok := common.BeginLoginAttempt(user.Username, user.SiteId, user.Id)
		require.True(t, ok, "slot %d was not returned by the finished verification", i)
		defer attempt.Done()
	}
}
