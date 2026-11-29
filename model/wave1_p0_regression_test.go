package model

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupWave1ModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &AdtyKeyLimits{}, &AuditLog{}))

	oldDB := DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	DB = db
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false

	t.Cleanup(func() {
		DB = oldDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		_ = sqlDB.Close()
	})
	return db
}

func TestIsAllowedWritableOptionKeyBlocksInternalAndUnknown(t *testing.T) {
	// B1-P0-13: Internal locks/anchors and arbitrary unknown keys must be rejected.
	for _, blocked := range []string{
		"",
		"metadata_sync_lock",
		"custom_sync_lock",
		"adty_migration_v9",
		"adty_schema_hash",
		"CompletionRatioMeta",
		"ModelRatio",
		"CompletionRatio",
		"ModelPrice",
		"CacheRatio",
		"CreateCacheRatio",
		"AudioRatio",
		"AudioCompletionRatio",
		"ImageRatio",
		"LegacyAccessTokenRetireAt",
		"TelegramBotToken",
		"completely_unknown_option_key",
		" SystemName ",
	} {
		assert.False(t, IsAllowedWritableOptionKey(blocked), "expected key %q to be blocked", blocked)
	}

	// Known system options remain writable.
	for _, allowed := range []string{
		"SystemName",
		"billing_setting.billing_expr",
		"theme.frontend",
		"GroupRatio",
		"DisplayInCurrencyEnabled",
	} {
		assert.True(t, IsAllowedWritableOptionKey(allowed), "expected key %q to be allowed", allowed)
	}
}

func TestQuotaDataTruncateAndUnrecoverableDetection(t *testing.T) {
	// B1-P0-15: Long multibyte fields truncate on a valid UTF-8 rune boundary <= 255 bytes.
	longChinese := strings.Repeat("模型测试", 100)
	truncated := truncateQuotaDataField(longChinese, quotaDataMaxStringBytes)
	assert.LessOrEqual(t, len(truncated), quotaDataMaxStringBytes)
	assert.True(t, utf8.ValidString(truncated))

	// PG string_data_right_truncation (22001) and constraint errors must be treated as unrecoverable.
	assert.True(t, isUnrecoverableQuotaDataError(&pgconn.PgError{Code: "22001", Message: "value too long"}))
	assert.True(t, isUnrecoverableQuotaDataError(&pgconn.PgError{Code: "23502", Message: "not null violation"}))
	assert.False(t, isUnrecoverableQuotaDataError(&pgconn.PgError{Code: "40001", Message: "serialization failure"}))
}

func TestApplyTokenMetadataUpdateNeverResurrectsDisabledToken(t *testing.T) {
	// B1-P0-07: Concurrent status disable must not be overwritten by metadata edit.
	db := setupWave1ModelTestDB(t)

	user := User{
		Username: "wave1_token_user",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Group:    "default",
	}
	require.NoError(t, db.Create(&user).Error)

	tok := Token{
		UserId:      user.Id,
		Key:         "sk-wave1-regression-test-key-000001",
		Status:      common.TokenStatusEnabled,
		Name:        "before-edit",
		RemainQuota: 5000,
		ExpiredTime: -1,
		Group:       "default",
	}
	require.NoError(t, db.Create(&tok).Error)

	// Concurrently disable the token.
	disabled, err := UpdateTokenStatus(user.Id, tok.Id, common.TokenStatusDisabled, nil)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, disabled.Status)

	// Now apply a metadata rename (even with stale RequestedStatus = Enabled).
	updated, _, _, err := ApplyTokenMetadataUpdate(user.Id, tok.Id, TokenMetadataUpdate{
		Name:            "after-edit",
		ExpiredTime:     -1,
		RequestedStatus: common.TokenStatusEnabled,
	}, AdtyKeyLimitPatch{})
	require.NoError(t, err)
	assert.Equal(t, "after-edit", updated.Name)
	assert.Equal(t, common.TokenStatusDisabled, updated.Status, "metadata edit must never resurrect a concurrently disabled token")

	var persisted Token
	require.NoError(t, db.First(&persisted, tok.Id).Error)
	assert.Equal(t, common.TokenStatusDisabled, persisted.Status)
	assert.Equal(t, "after-edit", persisted.Name)
	assert.Equal(t, 5000, persisted.RemainQuota)
}

func TestP220UnifiedAuditPushdownPaginationAndDedupCount(t *testing.T) {
	db := setupWave1ModelTestDB(t)
	require.NoError(t, db.AutoMigrate(&AuditIntent{}))
	oldLogDB := LOG_DB
	LOG_DB = db
	t.Cleanup(func() { LOG_DB = oldLogDB })

	siteID := 77
	baseTS := int64(1795900000)

	// 1. Insert 6 delivered site audits in audit_logs (timestamps baseTS+1 .. baseTS+6).
	for i := 1; i <= 6; i++ {
		entry, err := PrepareOfficialAuditLog(nil, OfficialAuditWrite{
			UserId:     10,
			SiteID:     OfficialAuditSiteIDPointer(siteID),
			ObjectType: AdtyAuditObjectSiteAudit,
			ObjectID:   "77",
			Action:     "adty.site.staff.update",
			Category:   AuditCategoryOperation,
			Content:    "adty.site.staff.update",
			Result:     AuditResultSuccess,
			Success:    true,
			CreatedAt:  baseTS + int64(i),
			Other: AuditOther{
				Op: &AuditOperation{
					Action: "adty.site.staff.update",
					Params: AuditFields{adtySiteAuditActionParamKey: "staff.update"},
				},
			},
		})
		require.NoError(t, err)
		require.NoError(t, db.Create(&entry).Error)
		// Duplicate the newest row into audit_intents with delivered_at=0 to verify deduped total count.
		if i == 6 {
			require.NoError(t, AppendAuditIntentTx(db, entry))
		}
	}

	// 2. Add 2 undelivered site audits only present in audit_intents (timestamps baseTS+7, baseTS+8).
	for i := 7; i <= 8; i++ {
		_, err := RecordAdtySiteAuditTx(db, AdtySiteAudit{
			SiteId:     siteID,
			Action:     "staff.create",
			OperatorId: 10,
			CreatedAt:  baseTS + int64(i),
		})
		require.NoError(t, err)
	}

	// Page 1 (offset 0, limit 3) should return baseTS+8, +7, +6 with exact deduped total = 8.
	page1, total, err := ListAdtySiteAudits(db, siteID, "staff.", 0, 3)
	require.NoError(t, err)
	assert.Equal(t, int64(8), total)
	require.Len(t, page1, 3)
	assert.Equal(t, baseTS+8, page1[0].CreatedAt)
	assert.Equal(t, baseTS+7, page1[1].CreatedAt)
	assert.Equal(t, baseTS+6, page1[2].CreatedAt)

	// Page 2 (offset 3, limit 3) should return baseTS+5, +4, +3 with exact total = 8.
	page2, total2, err := ListAdtySiteAudits(db, siteID, "staff.", 3, 3)
	require.NoError(t, err)
	assert.Equal(t, int64(8), total2)
	require.Len(t, page2, 3)
	assert.Equal(t, baseTS+5, page2[0].CreatedAt)
	assert.Equal(t, baseTS+4, page2[1].CreatedAt)
	assert.Equal(t, baseTS+3, page2[2].CreatedAt)

	// Excessive depth beyond unifiedAuditMaxFetchWindow returns empty slice safely with accurate total.
	deepPage, deepTotal, err := ListAdtySiteAudits(db, siteID, "staff.", unifiedAuditMaxFetchWindow+100, 20)
	require.NoError(t, err)
	assert.Empty(t, deepPage)
	assert.Equal(t, int64(8), deepTotal)

	// CountAdtySiteAuditActions matches exact SQL + undelivered deduped counts.
	cntAll, err := CountAdtySiteAuditActions(db, siteID, "", 10, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(8), cntAll)
	cntCreate, err := CountAdtySiteAuditActions(db, siteID, "staff.create", 10, baseTS+8)
	require.NoError(t, err)
	assert.Equal(t, int64(1), cntCreate)

	// 3. Price revisions push down object_id prefix (siteID:userID:) cleanly.
	_, err = RecordAdtyPriceRevisionAuditTx(db, AdtyPriceRevision{SiteId: siteID, UserId: 101, ActorId: 10, Version: 1, CreatedAt: baseTS + 1})
	require.NoError(t, err)
	_, err = RecordAdtyPriceRevisionAuditTx(db, AdtyPriceRevision{SiteId: siteID, UserId: 101, ActorId: 10, Version: 2, CreatedAt: baseTS + 2})
	require.NoError(t, err)
	_, err = RecordAdtyPriceRevisionAuditTx(db, AdtyPriceRevision{SiteId: siteID, UserId: 202, ActorId: 10, Version: 1, CreatedAt: baseTS + 3})
	require.NoError(t, err)

	revs, revTotal, err := ListAdtyPriceRevisions(siteID, 101, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), revTotal)
	require.Len(t, revs, 1)
	assert.Equal(t, int64(2), revs[0].Version)
}
