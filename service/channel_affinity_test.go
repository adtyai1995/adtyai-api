package service

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setTestChannelAffinitySetting(t *testing.T, next operation_setting.ChannelAffinitySetting) {
	t.Helper()
	raw := config.GlobalConfig.Get("channel_affinity_setting")
	ptr, ok := raw.(*operation_setting.ChannelAffinitySetting)
	require.True(t, ok, "expected *operation_setting.ChannelAffinitySetting in GlobalConfig")

	orig := *operation_setting.GetChannelAffinitySetting()
	config.WithWriteLock(func() {
		*ptr = next
	})
	t.Cleanup(func() {
		config.WithWriteLock(func() {
			*ptr = orig
		})
		channelAffinityCachePtr.Store(nil)
		channelAffinityUsageCacheStatsPtr.Store(nil)
		channelAffinityRegexSnapshotPtr.Store(nil)
	})
}

func withTestRedisDisabled(t *testing.T) {
	t.Helper()
	origEnabled := common.RedisEnabled
	origRDB := common.RDB
	common.RedisEnabled = false
	common.RDB = nil
	channelAffinityCachePtr.Store(nil)
	channelAffinityUsageCacheStatsPtr.Store(nil)
	t.Cleanup(func() {
		common.RedisEnabled = origEnabled
		common.RDB = origRDB
		channelAffinityCachePtr.Store(nil)
		channelAffinityUsageCacheStatsPtr.Store(nil)
	})
}

func withTestMiniredis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	origEnabled := common.RedisEnabled
	origRDB := common.RDB
	common.RedisEnabled = true
	common.RDB = rdb
	channelAffinityCachePtr.Store(nil)
	channelAffinityUsageCacheStatsPtr.Store(nil)
	t.Cleanup(func() {
		common.RedisEnabled = origEnabled
		common.RDB = origRDB
		channelAffinityCachePtr.Store(nil)
		channelAffinityUsageCacheStatsPtr.Store(nil)
		_ = rdb.Close()
	})
	return mr, rdb
}

func newAffinityTestContext(path string, headerKey, headerVal string) *gin.Context {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, path, nil)
	if headerKey != "" {
		req.Header.Set(headerKey, headerVal)
	}
	c.Request = req
	return c
}

func TestChannelAffinityHotReloadConfigChanges(t *testing.T) {
	withTestRedisDisabled(t)

	rule := operation_setting.ChannelAffinityRule{
		Name:              "session_rule",
		ModelRegex:        []string{"^gpt-.*$"},
		PathRegex:         []string{"^/v1/responses$"},
		KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Session-ID"}},
		IncludeRuleName:   true,
		IncludeUsingGroup: true,
	}

	setTestChannelAffinitySetting(t, operation_setting.ChannelAffinitySetting{
		Enabled:           true,
		MaxEntries:        16,
		DefaultTTLSeconds: 600,
		Rules:             []operation_setting.ChannelAffinityRule{rule},
	})

	c1 := newAffinityTestContext("/v1/responses", "X-Session-ID", "sess-1")
	_, found := GetPreferredChannelByAffinity(c1, "gpt-4o", "default")
	assert.False(t, found)
	RecordChannelAffinity(c1, 42)

	stats, err := GetChannelAffinityCacheStats()
	require.NoError(t, err)
	assert.True(t, stats.Enabled)
	assert.Equal(t, 16, stats.CacheCapacity)
	assert.Equal(t, "lru", stats.CacheAlgo)
	assert.Equal(t, 1, stats.Total)
	assert.Equal(t, 1, stats.ByRuleName["session_rule"])

	// Hot-reload MaxEntries & DefaultTTLSeconds -> rebuilds bounded cache immediately.
	raw := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
	config.WithWriteLock(func() {
		raw.MaxEntries = 64
		raw.DefaultTTLSeconds = 120
	})

	statsAfterResize, err := GetChannelAffinityCacheStats()
	require.NoError(t, err)
	assert.Equal(t, 64, statsAfterResize.CacheCapacity)
	assert.Equal(t, 0, statsAfterResize.Total)

	// Store again under resized cache, then toggle Enabled=false -> drops old cache bindings.
	c2 := newAffinityTestContext("/v1/responses", "X-Session-ID", "sess-2")
	_, _ = GetPreferredChannelByAffinity(c2, "gpt-4o", "default")
	RecordChannelAffinity(c2, 77)
	chID, found := GetPreferredChannelByAffinity(newAffinityTestContext("/v1/responses", "X-Session-ID", "sess-2"), "gpt-4o", "default")
	assert.True(t, found)
	assert.Equal(t, 77, chID)

	config.WithWriteLock(func() {
		raw.Enabled = false
	})
	_, found = GetPreferredChannelByAffinity(newAffinityTestContext("/v1/responses", "X-Session-ID", "sess-2"), "gpt-4o", "default")
	assert.False(t, found)

	// Re-enable -> starts fresh without resurrecting stale bindings from before disable.
	config.WithWriteLock(func() {
		raw.Enabled = true
	})
	_, found = GetPreferredChannelByAffinity(newAffinityTestContext("/v1/responses", "X-Session-ID", "sess-2"), "gpt-4o", "default")
	assert.False(t, found)
}

func TestChannelAffinityRegexSnapshotReplacesOnRulesUpdate(t *testing.T) {
	channelAffinityRegexSnapshotPtr.Store(nil)
	t.Cleanup(func() {
		channelAffinityRegexSnapshotPtr.Store(nil)
	})

	rulesV1 := []operation_setting.ChannelAffinityRule{
		{
			Name:       "r1",
			ModelRegex: []string{"^gpt-4.*$", "[invalid-regex"},
			PathRegex:  []string{"^/v1/chat$"},
			ValueRegex: "^usr_[0-9]+$",
		},
	}
	snap1 := getChannelAffinityRegexSnapshot(rulesV1)
	require.NotNil(t, snap1)
	assert.True(t, matchAnyRegexSnapshot(snap1, rulesV1[0].ModelRegex, "gpt-4o"))
	assert.False(t, matchAnyRegexSnapshot(snap1, []string{"[invalid-regex"}, "anything"))
	assert.Contains(t, snap1.compiled, "^gpt-4.*$")
	assert.Contains(t, snap1.compiled, "[invalid-regex")
	assert.Nil(t, snap1.compiled["[invalid-regex"])

	// Steady-state call returns exact same immutable snapshot pointer.
	snap1Again := getChannelAffinityRegexSnapshot(rulesV1)
	assert.Same(t, snap1, snap1Again)

	// Updating rules replaces the entire immutable map so old patterns cannot leak.
	rulesV2 := []operation_setting.ChannelAffinityRule{
		{
			Name:       "r2",
			ModelRegex: []string{"^claude-.*$"},
			PathRegex:  []string{"^/v1/messages$"},
		},
	}
	snap2 := getChannelAffinityRegexSnapshot(rulesV2)
	require.NotNil(t, snap2)
	assert.NotSame(t, snap1, snap2)
	assert.NotContains(t, snap2.compiled, "^gpt-4.*$")
	assert.Contains(t, snap2.compiled, "^claude-.*$")
	assert.True(t, matchAnyRegexSnapshot(snap2, rulesV2[0].ModelRegex, "claude-sonnet-4"))

	// Concurrent reads + rule swaps must be race-free.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				if (id+i)%2 == 0 {
					s := getChannelAffinityRegexSnapshot(rulesV1)
					_ = matchAnyRegexSnapshot(s, rulesV1[0].ModelRegex, "gpt-4o")
				} else {
					s := getChannelAffinityRegexSnapshot(rulesV2)
					_ = matchAnyRegexSnapshot(s, rulesV2[0].ModelRegex, "claude-opus")
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestChannelAffinityUsageCacheStatsRedisAtomicConcurrency(t *testing.T) {
	mr, _ := withTestMiniredis(t)

	statsCtx := ChannelAffinityStatsContext{
		RuleName:       "codex_rule",
		UsingGroup:     "pro",
		KeyFingerprint: "abcd1234",
		TTLSeconds:     300,
	}

	const goroutines = 20
	const perWorker = 10
	const totalCalls = goroutines * perWorker

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			mode := cacheTokenRateModeCachedOverPrompt
			if id%2 == 1 {
				mode = cacheTokenRateModeCachedOverPromptPlusCached
			}
			for i := 0; i < perWorker; i++ {
				usage := &dto.Usage{
					PromptTokens:     100,
					CompletionTokens: 25,
					TotalTokens:      125,
				}
				if i%2 == 0 {
					usage.PromptTokensDetails.CachedTokens = 40
					usage.PromptCacheHitTokens = 10
				}
				observeChannelAffinityUsageCache(statsCtx, usage, mode)
			}
		}(g)
	}
	wg.Wait()

	got := GetChannelAffinityUsageCacheStats("codex_rule", "pro", "abcd1234")
	assert.Equal(t, int64(totalCalls), got.Total)
	assert.Equal(t, int64(totalCalls/2), got.Hit)
	assert.Equal(t, int64(totalCalls*100), got.PromptTokens)
	assert.Equal(t, int64(totalCalls*25), got.CompletionTokens)
	assert.Equal(t, int64(totalCalls*125), got.TotalTokens)
	assert.Equal(t, int64((totalCalls/2)*40), got.CachedTokens)
	assert.Equal(t, int64((totalCalls/2)*10), got.PromptCacheHitTokens)
	assert.Equal(t, int64(300), got.WindowSeconds)
	assert.Equal(t, cacheTokenRateModeMixed, got.CachedTokenRateMode)
	assert.Greater(t, got.LastSeenAt, int64(0))

	hashKey := channelAffinityUsageRedisHashKey(channelAffinityUsageCacheEntryKey("codex_rule", "pro", "abcd1234"))
	assert.True(t, mr.Exists(hashKey))
	assert.Greater(t, mr.TTL(hashKey).Seconds(), float64(0))
}

func TestChannelAffinityUsageCacheStatsMemoryMode(t *testing.T) {
	withTestRedisDisabled(t)

	c := newAffinityTestContext("/v1/messages", "", "")
	setChannelAffinityContext(c, channelAffinityMeta{
		CacheKey:       channelAffinityCacheNamespace + ":claude_rule:default:k1",
		TTLSeconds:     180,
		RuleName:       "claude_rule",
		UsingGroup:     "default",
		KeyFingerprint: "fp9999",
	})

	ObserveChannelAffinityUsageCacheByRelayFormat(c, &dto.Usage{
		InputTokens:        80,
		OutputTokens:       20,
		InputTokensDetails: &dto.InputTokenDetails{CachedTokens: 30},
	}, types.RelayFormatClaude)
	ObserveChannelAffinityUsageCacheByRelayFormat(c, &dto.Usage{
		PromptTokens:     50,
		CompletionTokens: 10,
		TotalTokens:      60,
	}, types.RelayFormatOpenAI)

	got := GetChannelAffinityUsageCacheStats("claude_rule", "default", "fp9999")
	assert.Equal(t, int64(2), got.Total)
	assert.Equal(t, int64(1), got.Hit)
	assert.Equal(t, int64(130), got.PromptTokens)
	assert.Equal(t, int64(30), got.CompletionTokens)
	assert.Equal(t, int64(160), got.TotalTokens)
	assert.Equal(t, int64(30), got.CachedTokens)
	assert.Equal(t, cacheTokenRateModeMixed, got.CachedTokenRateMode)
}

func TestChannelAffinityCacheStatsAndClearStreamingRedis(t *testing.T) {
	mr, _ := withTestMiniredis(t)

	setTestChannelAffinitySetting(t, operation_setting.ChannelAffinitySetting{
		Enabled:           true,
		MaxEntries:        100,
		DefaultTTLSeconds: 600,
		Rules: []operation_setting.ChannelAffinityRule{
			{
				Name:              "rule_alpha",
				ModelRegex:        []string{"^gpt-.*$"},
				PathRegex:         []string{"^/v1/responses$"},
				KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Sess"}},
				IncludeRuleName:   true,
				IncludeUsingGroup: true,
			},
			{
				Name:              "rule_beta",
				ModelRegex:        []string{"^claude-.*$"},
				PathRegex:         []string{"^/v1/messages$"},
				KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Sess"}},
				IncludeRuleName:   true,
				IncludeUsingGroup: true,
			},
		},
	})

	// Unrelated key in Redis must remain untouched by clears.
	require.NoError(t, mr.Set("other_namespace:keep", "1"))

	for i := 0; i < 5; i++ {
		c := newAffinityTestContext("/v1/responses", "X-Sess", "a-"+strconv.Itoa(i))
		_, _ = GetPreferredChannelByAffinity(c, "gpt-4o", "g1")
		RecordChannelAffinity(c, 10+i)
	}
	for i := 0; i < 3; i++ {
		c := newAffinityTestContext("/v1/messages", "X-Sess", "b-"+strconv.Itoa(i))
		_, _ = GetPreferredChannelByAffinity(c, "claude-sonnet", "g1")
		RecordChannelAffinity(c, 20+i)
	}

	stats, err := GetChannelAffinityCacheStats()
	require.NoError(t, err)
	assert.Equal(t, "redis", stats.CacheAlgo)
	assert.Equal(t, 8, stats.Total)
	assert.Equal(t, 5, stats.ByRuleName["rule_alpha"])
	assert.Equal(t, 3, stats.ByRuleName["rule_beta"])

	deletedAlpha, err := ClearChannelAffinityCacheByRuleName("rule_alpha")
	require.NoError(t, err)
	assert.Equal(t, 5, deletedAlpha)

	statsAfterAlpha, err := GetChannelAffinityCacheStats()
	require.NoError(t, err)
	assert.Equal(t, 3, statsAfterAlpha.Total)
	assert.Equal(t, 0, statsAfterAlpha.ByRuleName["rule_alpha"])
	assert.Equal(t, 3, statsAfterAlpha.ByRuleName["rule_beta"])

	deletedAll, err := ClearChannelAffinityCacheAll()
	require.NoError(t, err)
	assert.Equal(t, 3, deletedAll)

	assert.True(t, mr.Exists("other_namespace:keep"))
}
