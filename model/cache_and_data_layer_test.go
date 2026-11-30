package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupDataLayerTestDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", t.Name(), time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	if len(models) > 0 {
		require.NoError(t, db.AutoMigrate(models...))
	}

	oldDB, oldLogDB := DB, LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMem := common.RedisEnabled, common.MemoryCacheEnabled
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	initCol()
	ResetAdtyTableExistsCache()

	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldMem
		initCol()
		ResetAdtyTableExistsCache()
		_ = sqlDB.Close()
	})
	return db
}

func TestSaveQuotaDataCacheBatchUpsert(t *testing.T) {
	db := setupDataLayerTestDB(t, &QuotaData{})

	CacheQuotaDataLock.Lock()
	oldCache := CacheQuotaData
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	t.Cleanup(func() {
		CacheQuotaDataLock.Lock()
		CacheQuotaData = oldCache
		CacheQuotaDataLock.Unlock()
	})

	ts := int64(1764000000)
	LogQuotaData(QuotaDataLogParams{UserID: 1, Username: "alice", ModelName: "gpt-4o", Quota: 100, CreatedAt: ts, TokenUsed: 50, CacheReadTokens: 10, CacheCreationTokens: 5, UseGroup: "default", TokenID: 1, ChannelID: 2, NodeName: "n1"})
	LogQuotaData(QuotaDataLogParams{UserID: 2, Username: "bob", ModelName: "claude-3", Quota: 200, CreatedAt: ts, TokenUsed: 80, UseGroup: "vip", TokenID: 2, ChannelID: 3, NodeName: "n1"})
	SaveQuotaDataCache()

	// Second flush for the same bucket must accumulate via ON CONFLICT DO UPDATE.
	LogQuotaData(QuotaDataLogParams{UserID: 1, Username: "alice", ModelName: "gpt-4o", Quota: 150, CreatedAt: ts + 10, TokenUsed: 70, CacheReadTokens: 20, CacheCreationTokens: 15, UseGroup: "default", TokenID: 1, ChannelID: 2, NodeName: "n1"})
	SaveQuotaDataCache()

	var rows []QuotaData
	require.NoError(t, db.Order("user_id ASC").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, 2, rows[0].Count)
	assert.Equal(t, 250, rows[0].Quota)
	assert.Equal(t, 120, rows[0].TokenUsed)
	assert.Equal(t, int64(30), rows[0].CacheReadTokens)
	assert.Equal(t, int64(20), rows[0].CacheCreationTokens)
	assert.Equal(t, 1, rows[1].Count)
	assert.Equal(t, 200, rows[1].Quota)
}

func TestGetRandomSatisfiedChannelLinearTierSelection(t *testing.T) {
	oldMem := common.MemoryCacheEnabled
	oldSnap := channelCacheSnap.Load()
	t.Cleanup(func() {
		common.MemoryCacheEnabled = oldMem
		channelCacheSnap.Store(oldSnap)
	})
	common.MemoryCacheEnabled = true

	pHigh, pMid, pLow := int64(20), int64(10), int64(1)
	w10, w5 := uint(10), uint(5)
	c1 := &Channel{Id: 1, Status: common.ChannelStatusEnabled, Priority: &pHigh, Weight: &w10}
	c2 := &Channel{Id: 2, Status: common.ChannelStatusEnabled, Priority: &pHigh, Weight: &w5}
	c3 := &Channel{Id: 3, Status: common.ChannelStatusEnabled, Priority: &pMid, Weight: &w10}
	c4 := &Channel{Id: 4, Status: common.ChannelStatusEnabled, Priority: &pLow, Weight: &w10}

	channelCacheSnap.Store(&channelCacheSnapshot{
		group2model2channels: map[string]map[string][]int{
			"default": {"gpt-4o": {1, 2, 3, 4}},
		},
		channelsIDM: map[int]*Channel{1: c1, 2: c2, 3: c3, 4: c4},
	})

	ch0, err := GetRandomSatisfiedChannel("default", "gpt-4o", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, ch0)
	assert.Contains(t, []int{1, 2}, ch0.Id)

	ch1, err := GetRandomSatisfiedChannel("default", "gpt-4o", 1, nil)
	require.NoError(t, err)
	require.NotNil(t, ch1)
	assert.Equal(t, 3, ch1.Id)

	chClamped, err := GetRandomSatisfiedChannel("default", "gpt-4o", 9, nil)
	require.NoError(t, err)
	require.NotNil(t, chClamped)
	assert.Equal(t, 4, chClamped.Id)
}

func TestAdtyOptionSecretCipherCachingAndKeyRotation(t *testing.T) {
	key1 := "0123456789abcdef0123456789abcdef"
	key2 := "fedcba9876543210fedcba9876543210"

	t.Setenv("CRYPTO_SECRET", key1)
	sealed1, err := SealAdtyPurposeSecret("test", "hello-secret")
	require.NoError(t, err)
	opened1, err := OpenAdtyPurposeSecret("test", sealed1)
	require.NoError(t, err)
	assert.Equal(t, "hello-secret", opened1)

	t.Setenv("CRYPTO_SECRET", key2)
	_, err = OpenAdtyPurposeSecret("test", sealed1)
	assert.Error(t, err, "rotating CRYPTO_SECRET must invalidate cached AEAD cipher")

	sealed2, err := SealAdtyPurposeSecret("test", "hello-secret-2")
	require.NoError(t, err)
	opened2, err := OpenAdtyPurposeSecret("test", sealed2)
	require.NoError(t, err)
	assert.Equal(t, "hello-secret-2", opened2)
}

func TestAllOptionExcludesAdtyStorePrefix(t *testing.T) {
	db := setupDataLayerTestDB(t, &Option{})
	require.NoError(t, db.Create(&Option{Key: "SystemName", Value: "ADTY"}).Error)
	require.NoError(t, db.Create(&Option{Key: AdtyStoreOptionPrefix + "internal_blob", Value: `{"k":1}`}).Error)

	opts, err := AllOption()
	require.NoError(t, err)
	require.Len(t, opts, 1)
	assert.Equal(t, "SystemName", opts[0].Key)
}

func TestListAdtyGroupsNewestFirst(t *testing.T) {
	db := setupDataLayerTestDB(t, &AdtyGroup{})
	rows := []AdtyGroup{
		{ID: "a-old", CreatedAt: 100, UpdatedAt: 900},
		{ID: "b-legacy", CreatedAt: 200},
		{ID: "z-new", CreatedAt: 200, CreatedAtNanos: 123},
	}
	for i := range rows {
		rows[i].Names = adtyFillLangs("Group")
		rows[i].Descs = adtyFillLangs("")
	}
	require.NoError(t, db.Create(&rows).Error)
	for _, includeDeleted := range []bool{false, true} {
		list, err := ListAdtyGroups(includeDeleted)
		require.NoError(t, err)
		require.Len(t, list, 3)
		assert.Equal(t, []string{"z-new", "b-legacy", "a-old"}, []string{list[0].ID, list[1].ID, list[2].ID})
	}
}

func TestGetGroupsEnabledModelsBatchAndKeyLimitLockTx(t *testing.T) {
	db := setupDataLayerTestDB(t, &Ability{}, &Token{})
	require.NoError(t, db.Create(&Ability{Group: "g1", Model: "m1", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&Ability{Group: "g1", Model: "m2", ChannelId: 1, Enabled: false}).Error)
	require.NoError(t, db.Create(&Ability{Group: "g2", Model: "m3", ChannelId: 2, Enabled: true}).Error)
	require.NoError(t, db.Create(&Ability{Group: "g3", Model: "m4", ChannelId: 3, Enabled: true}).Error)

	models := GetGroupsEnabledModels([]string{"g1", "g2", "g1", ""})
	assert.ElementsMatch(t, []string{"m1", "m3"}, models)
	assert.Nil(t, GetGroupsEnabledModels(nil))

	tok := Token{UserId: 1, Key: "sk-limit-test", Name: "t1", Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&tok).Error)
	require.NoError(t, SaveAdtyKeyLimits(tok.Id, 60, 10000, 5))
	got, err := GetAdtyKeyLimits(tok.Id)
	require.NoError(t, err)
	assert.Equal(t, 60, got.PerMinute)
	assert.Equal(t, 10000, got.TPM)
	assert.Equal(t, 5, got.Concurrency)
	require.NoError(t, ClearAdtyKeyLimit(tok.Id))
	got, err = GetAdtyKeyLimits(tok.Id)
	require.NoError(t, err)
	assert.Zero(t, got.PerMinute)
}

func TestDeliverPendingAuditIntentsClaimLeaseAndDelivery(t *testing.T) {
	db := setupDataLayerTestDB(t, &AuditIntent{}, &AuditLog{})
	entry := PrepareAuditLog(nil, AuditLog{
		EventId:   "evt-claim-1",
		UserId:    1,
		Username:  "alice",
		ActorRole: common.RoleRootUser,
		Category:  AuditCategoryOperation,
		Action:    "test.action",
		Success:   true,
	})
	require.NoError(t, AppendAuditIntentTx(db, entry))

	delivered, err := DeliverPendingAuditIntents(context.Background(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, delivered)

	var stored AuditLog
	require.NoError(t, db.Where("event_id = ?", "evt-claim-1").Take(&stored).Error)
	assert.Equal(t, "test.action", stored.Action)
	assert.False(t, HasPendingAuditIntents())
}
