package service

import (
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdtyTranslationSharedAdmissionFailureDoesNotCallProvider(t *testing.T) {
	for _, failure := range []string{"lease", "site_quota", "missing_client"} {
		t.Run(failure, func(t *testing.T) {
			db := setupAdtyServiceTestDB(t, &model.Option{}, &model.AdtyTranslationHead{})
			if os.Getenv("ADTY_TEST_PG_DSN") != "" {
				db = openIsolatedServicePG18DB(t)
				require.NoError(t, db.AutoMigrate(&model.AdtyTranslationHead{}))
				var version int
				require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
				require.Less(t, version, 190000)
				t.Logf("PostgreSQL server_version_num=%d", version)
			}
			require.NoError(t, model.SaveAdtyTranslationConfigRow(db, model.AdtyTranslationConfig{Concurrency: 1, DailyQuota: 4}))
			server := miniredis.RunT(t)
			client := redis.NewClient(&redis.Options{Addr: server.Addr()})
			oldClient, oldProvider := common.RDB, adtyTranslateProviderCall
			common.RDB, common.RedisEnabled = client, true
			calls := 0
			adtyTranslateProviderCall = func(_, _ string, _ bool) (string, error) {
				calls++
				return "Synthetic translation", nil
			}
			t.Cleanup(func() {
				common.RDB, adtyTranslateProviderCall = oldClient, oldProvider
				_ = client.Close()
			})
			const siteID = 42
			day := model.AdtyTranslationDay(time.Now())
			siteKey := "adty:translation:site_calls:" + day + ":" + strconv.Itoa(siteID)
			switch failure {
			case "lease":
				require.NoError(t, server.Set(translationLeasesKey, "invalid lease type"))
			case "site_quota":
				require.NoError(t, server.Set(siteKey, "invalid counter"))
			case "missing_client":
				common.RDB = nil
			}
			_, err := callAdtyTranslatorForSite("synthetic-translator", "合成原文", siteID)
			assert.Error(t, err, "shared admission failure must not fall back to local counters")
			assert.Zero(t, calls)
			usage, err := model.GetAdtyTranslationUsage(day)
			require.NoError(t, err)
			assert.Zero(t, usage.Calls, "rejected admission must not consume the daily budget")

			common.RDB = client
			server.Del(translationLeasesKey)
			server.Del(siteKey)
			_, err = callAdtyTranslatorForSite("synthetic-translator", "合成原文", siteID)
			require.NoError(t, err, "recovery should allow a new admitted call")
			assert.Equal(t, 1, calls)
			_, err = callAdtyTranslatorForSite("synthetic-translator", "合成原文", siteID)
			assert.ErrorIs(t, err, ErrAdtyTranslationQuota, "the shared site budget still applies after recovery")
			assert.Equal(t, 1, calls)
		})
	}
}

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

func TestAdtyTranslationPreservesURLFacts(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{})
	const base = "https://t.example/g"
	for _, tc := range []struct {
		name, source, english string
		keep                  bool
	}{
		{"value", "?topic=billing", "?topic=security", false},
		{"key", "?topic=billing", "?page=billing", false},
		{"removed_parameter", "?topic=billing&lang=en", "?topic=billing", false},
		{"added_parameter", "?topic=billing", "?topic=billing&lang=en", false},
		{"encoded_value", "?q=a%2Fb", "?q=a%2Fc", false},
		{"fragment", "?topic=billing#fees", "?topic=billing#terms", false},
		{"query_punctuation", "?q=a,b;c!d", "?q=a,b;c!x", false},
		{"same_full_url", "?q=a%2Fb&topic=billing#fees。", "?q=a%2Fb&topic=billing#fees.", true},
		{"short_link_question", "？", "?", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.keep, adtyTranslationKeepsFactsWithDB(db, "查看 "+base+tc.source, "See "+base+tc.english))
		})
	}
}

func TestAdtyTranslationPreservesNumericFactsInsideOrderLikeAmounts(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{})
	for _, tc := range []struct {
		source, english string
		keep            bool
	}{
		{"调整金额 -$10。", "Adjustment +$10.", false},
		{"金额 10 USD 和 20 CNY。", "Amounts: 10 CNY and 20 USD.", false},
		{"金额 10 USD 和 20 CNY。", "Amounts: CNY 20 and USD 10.", true},
		{"调整金额 -10 USD。", "Adjustment USD-10.", true},
		{"调整金额 -$10。", "Adjustment $-10.", true},
		{"调整金额 -100000 USD。", "Adjustment +100000 USD.", false},
		{"调整比例 100000%。", "Adjustment 100000.", false},
		{"调整金额 -100000.25 USD。", "Adjustment +100000.25 USD.", false},
		{"订单 ABC123456，调整金额 -100000 USD。", "Order ABC123456, adjustment -100000 USD.", true},
		{"订单号 123456。", "Order No. 123456.", true},
	} {
		t.Run(tc.source, func(t *testing.T) {
			assert.Equal(t, tc.keep, adtyTranslationKeepsFactsWithDB(db, tc.source, tc.english))
		})
	}
}

func TestAdtyTranslationGlossarySecretsNeverReachProviderPayload(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.Option{})
	const secret = "sk-synthetic-glossary-credential"
	const source = "合成术语"
	for _, pair := range [][2]string{{source, secret}, {secret, "synthetic term"}} {
		_, err := UpsertAdtyGlossaryTerm(0, pair[0], AdtyOfficialGlossaryLocaleEN, pair[1])
		assert.Error(t, err, "new glossary entries must reject credentials on either side")
	}
	// An upgraded database can contain unsafe historical entries even after the
	// write guard is installed. The outbound payload must still reject them.
	require.NoError(t, model.SaveAdtyGlossaryStore(db, model.AdtyGlossaryStore{
		NextID: 2, Items: []model.AdtyGlossaryTerm{{Id: 1, Source: source, Locale: AdtyOfficialGlossaryLocaleEN, Target: secret}},
	}))
	for _, protocol := range []string{adtyTranslationProtocolOpenAI, adtyTranslationProtocolAnthropic} {
		payload, err := adtyTranslationPayload(protocol, "synthetic-translator", source)
		assert.Error(t, err, "legacy glossary credentials must not enter an upstream request")
		assert.Nil(t, payload)
	}
	_, err := UpsertAdtyGlossaryTerm(1, source, AdtyOfficialGlossaryLocaleEN, "synthetic term")
	require.NoError(t, err)
	payload, err := adtyTranslationPayload(adtyTranslationProtocolOpenAI, "synthetic-translator", source)
	require.NoError(t, err)
	raw, err := common.Marshal(payload)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "synthetic term", "ordinary glossary terminology remains usable")
	assert.NotContains(t, string(raw), secret)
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
