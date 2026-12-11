package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInsertWithHookRollsBackTheUserWhenTheHookFails(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{})

	hookErr := errors.New("consent audit could not be written")
	user := &User{Username: "hook_fails", Password: "Password123", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	err := user.InsertWithHook(0, func(tx *gorm.DB, created *User) error {
		assert.Positive(t, created.Id, "the hook must see the new user's id")
		return hookErr
	})
	require.ErrorIs(t, err, hookErr)

	var count int64
	require.NoError(t, db.Model(&User{}).Where("username = ?", "hook_fails").Count(&count).Error)
	assert.Zero(t, count, "a user whose required record failed must not exist")
}

func TestInsertWithHookKeepsTheUserAndTheHookWritesTogether(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{})
	type hookNote struct {
		ID     int `gorm:"primaryKey"`
		UserID int
	}
	require.NoError(t, db.AutoMigrate(&hookNote{}))

	user := &User{Username: "hook_passes", Password: "Password123", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, user.InsertWithHook(0, func(tx *gorm.DB, created *User) error {
		return tx.Create(&hookNote{UserID: created.Id}).Error
	}))

	var stored User
	require.NoError(t, db.Where("username = ?", "hook_passes").First(&stored).Error)
	var notes []hookNote
	require.NoError(t, db.Find(&notes).Error)
	require.Len(t, notes, 1)
	assert.Equal(t, stored.Id, notes[0].UserID)
}

func TestInsertWithoutHookStillCreatesTheUser(t *testing.T) {
	db := setupB2ModelTestDB(t, &User{})

	user := &User{Username: "no_hook", Password: "Password123", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, user.Insert(0))

	var count int64
	require.NoError(t, db.Model(&User{}).Where("username = ?", "no_hook").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
