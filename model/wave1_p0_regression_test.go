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
