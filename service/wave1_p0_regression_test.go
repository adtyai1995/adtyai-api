package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteOwnerPATVerificationScopeMapping(t *testing.T) {
	// G.14 #6: PATs are unconditionally barred from obtaining or consuming step-up proofs.
	db := setupW1AHardeningTestDB(t)

	owner := model.User{
		Username:    "wave1_site_owner",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&owner).Error)

	ownerPAT := model.UserAccessToken{
		UserId:       owner.Id,
		Name:         "owner-setting-pat",
		TokenHash:    "wave1-owner-pat-hash-001",
		TokenHint:    "0001",
		Scopes:       `["site_owner_setting:write"]`,
		ScopeVersion: model.AccessTokenScopeVersion,
		CreatedAt:    time.Now().Unix(),
	}
	require.NoError(t, db.Create(&ownerPAT).Error)

	plainPAT := model.UserAccessToken{
		UserId:       owner.Id,
		Name:         "plain-profile-pat",
		TokenHash:    "wave1-plain-pat-hash-002",
		TokenHint:    "0002",
		Scopes:       `["profile:read"]`,
		ScopeVersion: model.AccessTokenScopeVersion,
		CreatedAt:    time.Now().Unix(),
	}
	require.NoError(t, db.Create(&plainPAT).Error)

	scope, listed := AccessTokenVerificationScope(VerificationScopeAdtySiteOwnerManage)
	assert.True(t, listed)
	assert.Empty(t, scope)

	ownerID := AuthIdentity{
		UserID:          owner.Id,
		SessionID:       model.AccessTokenSessionID(ownerPAT.Id),
		UserAuthVersion: owner.AuthVersion,
		SessionVersion:  model.AccessTokenSessionVersion,
	}
	assert.ErrorIs(t, requireAccessTokenVerificationScope(ownerID, VerificationScopeAdtySiteOwnerManage), ErrVerificationForbidden)

	plainID := AuthIdentity{
		UserID:          owner.Id,
		SessionID:       model.AccessTokenSessionID(plainPAT.Id),
		UserAuthVersion: owner.AuthVersion,
		SessionVersion:  model.AccessTokenSessionVersion,
	}
	assert.ErrorIs(t, requireAccessTokenVerificationScope(plainID, VerificationScopeAdtySiteOwnerManage), ErrVerificationForbidden)
}

func TestStopAdtyBackgroundTasksRepeatedNoWaitGroupPanic(t *testing.T) {
	// B1-P0-14: Timed-out stop followed immediately by new background tasks must not panic
	// with "sync: WaitGroup is reused before previous Wait has returned".
	unblock := make(chan struct{})
	defer close(unblock)

	GoAdtySafe("wave1_slow_task", func() {
		<-unblock
	})

	shortCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	assert.NotPanics(t, func() {
		StopAdtyBackgroundTasksWithContext(shortCtx)
	})

	// Launch a new generation of background work while the first task is still running.
	done := make(chan struct{})
	assert.NotPanics(t, func() {
		GoAdtySafe("wave1_second_gen_task", func() {
			close(done)
		})
	})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second generation background task did not execute")
	}

	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cleanCancel()
	assert.NotPanics(t, func() {
		StopAdtyBackgroundTasksWithContext(cleanCtx)
	})
}
