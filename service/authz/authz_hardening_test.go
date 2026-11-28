package authz

import (
	"context"
	"strings"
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

	require.NoError(t, db.AutoMigrate(&model.AuthzRole{}, &model.CasbinRule{}, &model.Option{}, &model.AuthzActionCatalogState{}))

	oldMaster := common.IsMasterNode
	oldRedis := common.RedisEnabled
	oldRDB := common.RDB
	enforcerMu.Lock()
	oldEnforcer := enforcer
	enforcerMu.Unlock()

	common.IsMasterNode = true
	common.RedisEnabled = false

	t.Cleanup(func() {
		common.IsMasterNode = oldMaster
		common.RedisEnabled = oldRedis
		common.RDB = oldRDB
		enforcerMu.Lock()
		enforcer = oldEnforcer
		enforcerMu.Unlock()
		_ = sqlDB.Close()
	})
	return db
}

func TestResetBuiltInRolePoliciesClearsAllScopeAndRetainsLegacyScoped(t *testing.T) {
	db := setupAuthzHardeningDB(t)

	rules := []model.CasbinRule{
		{Ptype: "p", V0: RoleSubject(BuiltInRoleAdmin), V1: ResourceChannel, V2: ActionRead, V3: EffectAllow, V4: ""},
		{Ptype: "p", V0: RoleSubject(BuiltInRoleAdmin), V1: ResourceChannel, V2: ActionWrite, V3: EffectAllow, V4: "all"},
		{Ptype: "p", V0: RoleSubject(BuiltInRoleAdmin), V1: ResourceChannel, V2: ActionSecretView, V3: EffectAllow, V4: "own"},
		{Ptype: "p", V0: UserSubject(42), V1: ResourceChannel, V2: ActionRead, V3: EffectDeny, V4: "all"},
	}
	require.NoError(t, db.Create(&rules).Error)

	require.NoError(t, resetBuiltInRolePolicies(db))

	var remaining []model.CasbinRule
	require.NoError(t, db.Order("id asc").Find(&remaining).Error)
	require.Len(t, remaining, 2)
	assert.Equal(t, RoleSubject(BuiltInRoleAdmin), remaining[0].V0)
	assert.Equal(t, "own", remaining[0].V4)
	assert.Equal(t, UserSubject(42), remaining[1].V0)
	assert.Equal(t, "all", remaining[1].V4)
}

func TestCapabilitiesInTxFiltersSubjectsAndSeesTxWrites(t *testing.T) {
	db := setupAuthzHardeningDB(t)
	require.NoError(t, Init(db))

	// Insert an invalid rule for an unrelated user to prove CapabilitiesInTx
	// filters casbin_rules by v0 IN (...) rather than scanning the entire table.
	require.NoError(t, db.Create(&model.CasbinRule{
		Ptype: "p",
		V0:    UserSubject(99999),
		V1:    ResourceChannel,
		V2:    ActionRead,
		V3:    "invalid_effect_should_be_skipped_by_subject_filter",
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
