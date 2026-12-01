package authz

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupAuthzHardeningDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(&model.AuthzPolicy{}, &model.Option{}))

	oldMaster := common.IsMasterNode
	oldRedis := common.RedisEnabled
	oldRDB := common.RDB
	oldSnap := currentPolicy.Load()
	policyDBMu.Lock()
	oldDB := policyDB
	policyDBMu.Unlock()

	common.IsMasterNode = true
	common.RedisEnabled = false

	t.Cleanup(func() {
		common.IsMasterNode = oldMaster
		common.RedisEnabled = oldRedis
		common.RDB = oldRDB
		currentPolicy.Store(oldSnap)
		policyDBMu.Lock()
		policyDB = oldDB
		policyDBMu.Unlock()
		_ = sqlDB.Close()
	})
	return db
}

func TestResetBuiltInRolePoliciesClearsRoleRowsAndRetainsUserOverrides(t *testing.T) {
	db := setupAuthzHardeningDB(t)

	rules := []model.AuthzPolicy{
		{Subject: RoleSubject(BuiltInRoleAdmin), Resource: ResourceChannel, Action: ActionRead, Effect: EffectAllow},
		{Subject: RoleSubject(BuiltInRoleAdmin), Resource: ResourceChannel, Action: ActionWrite, Effect: EffectAllow},
		{Subject: UserSubject(42), Resource: ResourceChannel, Action: ActionRead, Effect: EffectDeny},
	}
	require.NoError(t, db.Create(&rules).Error)

	require.NoError(t, resetBuiltInRolePolicies(db))

	var remaining []model.AuthzPolicy
	require.NoError(t, db.Order("id asc").Find(&remaining).Error)
	require.Len(t, remaining, 1)
	assert.Equal(t, UserSubject(42), remaining[0].Subject)
	assert.Equal(t, EffectDeny, remaining[0].Effect)
}

func TestCapabilitiesInTxFiltersSubjectsAndSeesTxWrites(t *testing.T) {
	db := setupAuthzHardeningDB(t)
	require.NoError(t, Init(db))

	// Insert an invalid rule for an unrelated user to prove CapabilitiesInTx
	// filters authz_policies by subject IN (...) rather than scanning the entire table.
	require.NoError(t, db.Create(&model.AuthzPolicy{
		Subject:  UserSubject(99999),
		Resource: ResourceChannel,
		Action:   ActionRead,
		Effect:   "invalid_effect_should_be_skipped_by_subject_filter",
	}).Error)

	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, SetUserPermissionsInTx(tx, 10, PermissionsMap{
			ResourceChannel: {
				ActionRead:   false,
				ActionDelete: true,
			},
		}))

		caps, err := CapabilitiesInTx(tx, 10, common.RoleAdminUser)
		require.NoError(t, err)
		assert.False(t, caps[ResourceChannel][ActionRead])
		assert.True(t, caps[ResourceChannel][ActionDelete])

		rootCaps, err := CapabilitiesInTx(tx, 1, common.RoleRootUser)
		require.NoError(t, err)
		assert.True(t, rootCaps[ResourceChannel][ActionRead])

		commonCaps, err := CapabilitiesInTx(tx, 20, common.RoleCommonUser)
		require.NoError(t, err)
		assert.False(t, commonCaps[ResourceChannel][ActionRead])

		require.NoError(t, ClearUserAuthorizationInTx(tx, 10))
		clearedCaps, err := CapabilitiesInTx(tx, 10, common.RoleAdminUser)
		require.NoError(t, err)
		assert.Equal(t, permissionsForRoleHas(BuiltInRoleAdmin, ChannelRead), clearedCaps[ResourceChannel][ActionRead])
		assert.Equal(t, permissionsForRoleHas(BuiltInRoleAdmin, ChannelDelete), clearedCaps[ResourceChannel][ActionDelete])
		return nil
	})
	require.NoError(t, err)
}

func TestConcurrentReloadPolicyNeverResurrectsRevokedPermission(t *testing.T) {
	db := setupAuthzHardeningDB(t)
	require.NoError(t, Init(db))

	// Grant ChannelDelete to admin user 77, reload, verify allowed.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return SetUserPermissionsInTx(tx, 77, PermissionsMap{
			ResourceChannel: {ActionDelete: true},
		})
	}))
	require.NoError(t, ReloadPolicy())
	require.True(t, Can(77, common.RoleAdminUser, ChannelDelete))

	// Concurrently fire ReloadPolicy while revoking ChannelDelete in DB.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				_ = ReloadPolicy()
				_ = Can(77, common.RoleAdminUser, ChannelDelete)
			}
		}()
	}

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return SetUserPermissionsInTx(tx, 77, PermissionsMap{
			ResourceChannel: {ActionDelete: false},
		})
	}))
	wg.Wait()

	// Final reload after revocation must strictly observe deny.
	require.NoError(t, ReloadPolicy())
	assert.False(t, Can(77, common.RoleAdminUser, ChannelDelete))
	// Root always short-circuits to allow.
	assert.True(t, Can(1, common.RoleRootUser, ChannelDelete))
}

func permissionsForRoleHas(roleKey string, perm Permission) bool {
	for _, p := range PermissionsForRole(roleKey) {
		if p == perm {
			return true
		}
	}
	return false
}

func TestSubscribePolicyReloadRespectsContextCancellation(t *testing.T) {
	oldRedis := common.RedisEnabled
	oldRDB := common.RDB
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		common.RDB = oldRDB
	})

	common.RedisEnabled = true
	common.RDB = nil

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	subscribePolicyReload(ctx)
}

func TestAdtyResourcesDropUserQuotaAndStaleSiteCopy(t *testing.T) {
	for _, res := range adtyResources {
		switch res.Resource {
		case ResourceAdtyUser:
			for _, act := range res.Actions {
				assert.NotEqual(t, ActionQuota, act.Action, "manual quota adjustment must be Root-only and not assignable via adty_user catalog")
			}
		case ResourceAdtySite:
			for _, act := range res.Actions {
				lower := strings.ToLower(act.DescriptionKey)
				assert.NotContains(t, lower, "markup limit")
				assert.NotContains(t, lower, "pause")
				assert.NotContains(t, lower, "resume")
				assert.NotContains(t, lower, "sender domains")
			}
		}
	}
}
