package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdtyTranslationChecksNegationInBothDirections(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{})
	for _, tc := range []struct {
		source  string
		english string
		keep    bool
	}{
		{"可以继续", "You may continue.", true},
		{"可以继续", "You may not continue.", false},
		{"不可继续", "You may continue.", false},
		{"不可继续", "You may not continue.", true},
		{"链接无效", "The link is invalid.", true},
		{"申请已拒绝", "The request was rejected.", true},
		{"可以查看。禁止修改。", "Viewing is allowed. Changes are prohibited.", true},
		{"可以查看。禁止修改。", "Viewing is not allowed. Changes are prohibited.", false},
		{"查看。然后继续。", "View and continue.", true},
		{"状态为 blocked", "The status is blocked.", true},
		{"订单号 123456", "Order No. 123456", true},
		{"请访问 https://example.com/not/", "Visit https://example.com/not/", true},
		{"请访问 https://example.com/not/", "Do not visit https://example.com/not/", false},
		{"请勿使用 {{no}}", "Use {{no}}", false},
	} {
		t.Run(tc.source+"_"+tc.english, func(t *testing.T) {
			require.Equal(t, tc.keep, adtyTranslationKeepsFactsWithDB(db, tc.source, tc.english))
		})
	}
}

func TestAdtyTranslationRequiresQuotaConfigBeforeCallingProvider(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{})
	orig := adtyTranslateProviderCall
	t.Cleanup(func() { adtyTranslateProviderCall = orig })
	calls := 0
	adtyTranslateProviderCall = func(_, _ string, allowDisabled bool) (string, error) {
		calls++
		require.True(t, allowDisabled)
		return "Connection test", nil
	}
	_, err := callAdtyTranslatorForTest("translator", "连接测试")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Zero(t, calls)

	for _, cfg := range []model.AdtyTranslationConfig{{DailyQuota: 1}, {Concurrency: 1}} {
		require.NoError(t, model.SaveAdtyTranslationConfigRow(db, cfg))
		_, err = callAdtyTranslatorForTest("translator", "连接测试")
		require.ErrorIs(t, err, ErrAdtyTranslationInvalid)
		require.Zero(t, calls)
	}
	require.NoError(t, model.SaveAdtyTranslationConfigRow(db, model.AdtyTranslationConfig{
		Concurrency: 1, DailyQuota: 1,
	}))
	readErr := errors.New("temporary config read error")
	failNext := true
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_config_read", func(tx *gorm.DB) {
		if failNext {
			failNext = false
			tx.AddError(readErr)
		}
	}))
	_, err = callAdtyTranslatorForTest("translator", "连接测试")
	require.ErrorIs(t, err, readErr)
	require.Zero(t, calls)
	usage, err := AdtyTranslationUsageToday()
	require.NoError(t, err)
	require.Zero(t, usage.Calls)

	_, err = callAdtyTranslatorForTest("translator", "连接测试")
	require.NoError(t, err)
	_, err = callAdtyTranslatorForTest("translator", "连接测试")
	require.ErrorIs(t, err, ErrAdtyTranslationQuota)
	require.Equal(t, 1, calls)
}

func TestAdtyTranslationSlotsExpireIndependently(t *testing.T) {
	server := miniredis.RunT(t)
	now := time.Unix(1000, 0)
	server.SetTime(now)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	long, err := acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, long)
	short, err := acquireAdtyTranslationSlot(client, 2, time.Second)
	require.NoError(t, err)
	require.NotNil(t, short)
	require.Equal(t, time.Minute, server.TTL(translationLeasesKey))

	denied, err := acquireAdtyTranslationSlot(client, 2, time.Second)
	require.NoError(t, err)
	require.Nil(t, denied)

	server.SetTime(now.Add(time.Second))
	server.FastForward(time.Second)
	next, err := acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next)
	short()
	denied, err = acquireAdtyTranslationSlot(client, 2, time.Minute)
	require.NoError(t, err)
	require.Nil(t, denied)

	long()
	next()
	require.False(t, server.Exists(translationLeasesKey))
}
