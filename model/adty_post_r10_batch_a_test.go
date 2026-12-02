package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostR10_P0_01_And_P1_01_SelfServicePasswordResetEligibilityAndBreakGlassGuard(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &AdtySite{}, &UserSession{}, &UserAccessToken{})

	rootHash, err := common.HashAccountPassword("RootOrig123!")
	require.NoError(t, err)
	root := User{
		Id: 1, Username: "root", Password: rootHash, Email: "root@example.com",
		Role: common.RoleRootUser, Status: common.UserStatusEnabled, MustChangePassword: true,
	}
	admin := User{
		Id: 2, Username: "admin1", Password: rootHash, Email: "admin@example.com",
		Role: common.RoleAdminUser, Status: common.UserStatusEnabled,
	}
	staff := User{
		Id: 3, Username: "staff1", Password: rootHash, Email: "staff@example.com",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, StaffSiteId: 10, SiteId: 10,
	}
	activeOwner := User{
		Id: 4, Username: "owner_active", Password: rootHash, Email: "owner.active@example.com",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0,
	}
	archivedOwner := User{
		Id: 5, Username: "owner_archived", Password: rootHash, Email: "owner.archived@example.com",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0,
	}
	mainCustomer := User{
		Id: 6, Username: "cust_main", Password: rootHash, Email: "cust@example.com",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0,
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&admin).Error)
	require.NoError(t, db.Create(&staff).Error)
	require.NoError(t, db.Create(&activeOwner).Error)
	require.NoError(t, db.Create(&archivedOwner).Error)
	require.NoError(t, db.Create(&mainCustomer).Error)

	require.NoError(t, db.Create(&AdtySite{Id: 10, OwnerUserId: activeOwner.Id, Subdomain: "sub-act", Status: AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&AdtySite{Id: 11, OwnerUserId: archivedOwner.Id, Subdomain: "sub-arc", Status: AdtySiteStatusClosed}).Error)

	// Root, Admin, and Staff MUST be excluded from self-service password reset everywhere.
	for _, tc := range []struct {
		u      *User
		siteID int
		want   bool
	}{
		{&root, 0, false},
		{&admin, 0, false},
		{&staff, 10, false},
		// Active subsite owner blocked on main site (0), allowed on own subsite (10).
		{&activeOwner, 0, false},
		{&activeOwner, 10, true},
		// Purely closed/archived owner allowed on main site (0).
		{&archivedOwner, 0, true},
		// Standard main customer allowed on main site (0).
		{&mainCustomer, 0, true},
	} {
		ok, eligErr := IsEligibleForSelfServicePasswordReset(tc.u, tc.siteID)
		require.NoError(t, eligErr)
		assert.Equal(t, tc.want, ok, "user=%s siteID=%d", tc.u.Username, tc.siteID)
	}

	// Attempting transaction-layer password reset for Root MUST fail and MUST preserve MustChangePassword=true.
	_, err = ResetUserPasswordByIdentity(root.Email, root.Username, "AttackerPass123!", 0)
	require.Error(t, err)
	var reloadedRoot User
	require.NoError(t, db.First(&reloadedRoot, root.Id).Error)
	assert.True(t, reloadedRoot.MustChangePassword, "Root Break-Glass must_change_password must not be cleared")
	assert.Equal(t, rootHash, reloadedRoot.Password, "Root password must remain unchanged")

	// Active subsite owner MUST NOT reset password on main site (siteID=0), but CAN on own subsite (siteID=10).
	_, err = ResetUserPasswordByIdentity(activeOwner.Email, activeOwner.Username, "NewOwnerPass123!", 0)
	require.Error(t, err)
	outcome, err := ResetUserPasswordByIdentity(activeOwner.Email, activeOwner.Username, "NewOwnerPass123!", 10)
	require.NoError(t, err)
	assert.Equal(t, PasswordResetCommitted, outcome.State)
}

func TestPostR10_P0_02_AsyncTaskOveragePreservesTokenUnlimited(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &Token{}, &Task{}, &BillingOperation{}, &AdtyBalanceLedger{}, &AdtyFundBatch{}, &AdtyFundAllocation{})

	user := User{
		Id: 7001, Username: "unlimited_task_user", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Quota: 10_000_000, // $20
	}
	tok := Token{
		Id: 8001, UserId: user.Id, Name: "unlim-key", Key: "sk-unlim-task-test",
		Status: common.TokenStatusEnabled, UnlimitedQuota: true, RemainQuota: 0,
	}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&tok).Error)

	rootKey := "request:r10-unlim-task-1"
	require.NoError(t, db.Create(&BillingOperation{
		OperationKey: rootKey, EarningRootKey: rootKey, UserId: user.Id, TokenId: tok.Id,
		TokenUnlimited: true, Kind: "request", PayerKind: BillingPayerPersonal,
		State: BillingSettled, ReservedQuota: 1_000_000, ActualQuota: 1_000_000, AppliedQuota: 1_000_000,
	}).Error)

	task := &Task{
		ID: 9001, UserId: user.Id, Quota: 1_000_000,
		PrivateData: TaskPrivateData{
			TokenId:             tok.Id,
			BillingOperationKey: rootKey,
		},
	}
	require.NoError(t, db.Create(task).Error)

	// Task finishes with higher actual cost (2_500_000 -> overage delta +1_500_000).
	opKey, err := QueueTaskBillingOperation(task, 2_500_000, false)
	require.NoError(t, err)

	var queued BillingOperation
	require.NoError(t, db.Where("operation_key = ?", opKey).First(&queued).Error)
	assert.True(t, queued.TokenUnlimited, "queued task adjustment must inherit TokenUnlimited=true from root operation")

	settled, applied, err := ApplyBillingSettlement(opKey)
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, BillingSettled, settled.State)
	assert.Equal(t, 0, settled.Shortfall, "unlimited API key overage must NOT be clamped to 0")
	assert.Equal(t, 2_500_000, settled.AppliedQuota)

	var afterUser User
	require.NoError(t, db.First(&afterUser, user.Id).Error)
	assert.Equal(t, 8_500_000, afterUser.Quota, "user wallet must be debited full 1_500_000 overage")
}
