package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupFundBatchFixTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&Option{},
		&User{},
		&AdtySite{},
		&AdtyTeamMember{},
		&AdtyFundBatch{},
		&AdtyFundAllocation{},
		&AdtyBalanceLedger{},
	))

	oldDB := DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	DB = db
	t.Cleanup(func() {
		DB = oldDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		_ = sqlDB.Close()
	})
	return db
}

func TestSumAdtyFundBatchRemainingExcludesExpiredOverdueAndInFlightHolds(t *testing.T) {
	db := setupFundBatchFixTestDB(t)
	loc := AdtyBusinessLocation(db)
	now := time.Now().In(loc)
	todayUnix := AdtyGiftExpiryMidnightUnix(now.Unix(), loc)
	overdueExp := now.Unix() - 1 // overdue, not yet swept
	futureExp1 := time.Unix(todayUnix, 0).In(loc).AddDate(0, 0, 3).Unix()
	futureExp2 := time.Unix(todayUnix, 0).In(loc).AddDate(0, 0, 7).Unix()

	uid := 501
	principalBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindPrincipal, Source: "ord-p", Original: 1000, Remaining: 1000, Status: AdtyFundBatchStatusActive,
	}
	permBonusBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindBonus, GiftCategory: AdtyGiftCategoryPermanent, Source: "ord-b", Original: 500, Remaining: 500, Status: AdtyFundBatchStatusActive,
	}
	expiredStatusBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindBonus, GiftCategory: AdtyGiftCategoryExpiring, Source: "gift-expired-status",
		Original: 400, Remaining: 400, ExpiresAt: &futureExp1, Status: AdtyFundBatchStatusExpired,
	}
	overdueUnsweptBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindBonus, GiftCategory: AdtyGiftCategoryExpiring, Source: "gift-overdue",
		Original: 600, Remaining: 600, ExpiresAt: &overdueExp, Status: AdtyFundBatchStatusActive,
	}
	fullyHeldExpiringBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindBonus, GiftCategory: AdtyGiftCategoryExpiring, Source: "gift-held",
		Original: 300, Remaining: 300, ExpiresAt: &futureExp1, Status: AdtyFundBatchStatusActive,
	}
	activeExpiringBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindBonus, GiftCategory: AdtyGiftCategoryExpiring, Source: "gift-active",
		Original: 700, Remaining: 700, ExpiresAt: &futureExp2, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&principalBatch).Error)
	require.NoError(t, db.Create(&permBonusBatch).Error)
	require.NoError(t, db.Create(&expiredStatusBatch).Error)
	require.NoError(t, db.Create(&overdueUnsweptBatch).Error)
	require.NoError(t, db.Create(&fullyHeldExpiringBatch).Error)
	require.NoError(t, db.Create(&activeExpiringBatch).Error)

	// Active in-flight holds: 250 on principal, 100 on perm bonus, 300 (full) on futureExp1, 200 on futureExp2.
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: principalBatch.Id, OperationId: "op1", Seq: 1, Kind: AdtyFundBatchKindPrincipal, Source: principalBatch.Source, Held: 350, Settled: 100,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: permBonusBatch.Id, OperationId: "op2", Seq: 1, Kind: AdtyFundBatchKindBonus, Source: permBonusBatch.Source, Held: 100, Settled: 0,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: fullyHeldExpiringBatch.Id, OperationId: "op3", Seq: 1, Kind: AdtyFundBatchKindBonus, Source: fullyHeldExpiringBatch.Source, Held: 300, Settled: 0,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: activeExpiringBatch.Id, OperationId: "op4", Seq: 1, Kind: AdtyFundBatchKindBonus, Source: activeExpiringBatch.Source, Held: 200, Settled: 0,
	}).Error)

	got, err := SumAdtyFundBatchRemainingByKind(uid)
	require.NoError(t, err)
	assert.True(t, got.HasLots)
	assert.Equal(t, int64(750), got.Principal, "principal should subtract 250 active hold")
	assert.Equal(t, int64(400), got.Bonus, "permanent bonus should subtract 100 active hold")
	assert.Equal(t, int64(500), got.ExpiringBonus, "expiring bonus should exclude expired-status, overdue unswept, and held quotas")
	assert.Equal(t, futureExp2, got.NextExpiresAt, "next_expires_at should skip expired, overdue, and fully-held lots")
}

func TestExpireAdtyGiftBatchesFiltersUserOwnerTypeAndCompletesWithoutLooping(t *testing.T) {
	db := setupFundBatchFixTestDB(t)
	loc := AdtyBusinessLocation(db)
	now := time.Now().In(loc)
	expiredAt := AdtyGiftExpiryMidnightUnix(now.Unix(), loc) + 12*3600 + 17

	require.NoError(t, db.Create(&User{
		Id:       601,
		Username: "expuser",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Quota:    1000,
	}).Error)
	// User expiring lot should be cleared.
	require.NoError(t, db.Create(&AdtyFundBatch{
		OwnerType:    AdtyBalanceOwnerUser,
		OwnerId:      601,
		UserId:       601,
		Kind:         AdtyFundBatchKindBonus,
		GiftCategory: AdtyGiftCategoryExpiring,
		Source:       "user-exp-1",
		Original:     600,
		Remaining:    600,
		ExpiresAt:    &expiredAt,
		Status:       AdtyFundBatchStatusActive,
	}).Error)
	// Non-user (team) lot with ExpiresAt set must be ignored by owner_type = 'user' filter.
	require.NoError(t, db.Create(&AdtyFundBatch{
		OwnerType:    AdtyBalanceOwnerTeam,
		OwnerId:      900,
		UserId:       601,
		Kind:         AdtyFundBatchKindBonus,
		GiftCategory: AdtyGiftCategoryExpiring,
		Source:       "team-exp-1",
		Original:     400,
		Remaining:    400,
		ExpiresAt:    &expiredAt,
		Status:       AdtyFundBatchStatusActive,
	}).Error)

	before := time.Unix(expiredAt-1, 0).In(loc)
	items, err := ExpireAdtyGiftBatches(before)
	require.NoError(t, err)
	require.Empty(t, items)
	cleared, err := ExpireOverdueAdtyGiftBatchesForUserTx(db, 601, before)
	require.NoError(t, err)
	require.Zero(t, cleared)
	unavailable, err := overdueUnsweptExpiringGiftQuotaTx(db, 601, before)
	require.NoError(t, err)
	require.Zero(t, unavailable)
	items, err = ExpireAdtyGiftBatches(time.Unix(expiredAt, 0).In(loc))
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "user-exp-1", items[0].Source)
	assert.Equal(t, int64(600), items[0].ExpiredQuota)

	var teamLot AdtyFundBatch
	require.NoError(t, db.Where("source = ?", "team-exp-1").First(&teamLot).Error)
	assert.Equal(t, int64(400), teamLot.Remaining, "team lot must remain untouched")
}
