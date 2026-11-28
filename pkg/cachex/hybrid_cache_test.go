package cachex

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHybridCacheMemoryAndNilFactoryGuard(t *testing.T) {
	// S06-P3-02: cfg.Memory returning nil must safely fall back to a default cache instead of panicking.
	c := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace: Namespace("test_mem:v1"),
		Memory: func() *hot.HotCache[string, int] {
			return nil
		},
	})

	require.NoError(t, c.SetWithTTL("a", 123, time.Minute))
	val, found, err := c.Get("a")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, 123, val)

	mainCap, _ := c.Capacity()
	assert.GreaterOrEqual(t, mainCap, 1)
	algo, _ := c.Algorithm()
	assert.NotEmpty(t, algo)

	// Empty namespace refuses Purge.
	emptyNS := NewHybridCache[int](HybridCacheConfig[int]{})
	require.Error(t, emptyNS.Purge())

	// Normal sized memory cache operations.
	mem := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace: Namespace("aff:v1"),
		Memory: func() *hot.HotCache[string, int] {
			return hot.NewHotCache[string, int](hot.LRU, 64).Build()
		},
	})
	require.NoError(t, mem.SetWithTTL("rule1:u1", 1, time.Minute))
	require.NoError(t, mem.SetWithTTL("rule1:u2", 2, time.Minute))
	require.NoError(t, mem.SetWithTTL("rule2:u1", 3, time.Minute))

	keys, err := mem.Keys()
	require.NoError(t, err)
	assert.Len(t, keys, 3)

	deleted, err := mem.DeleteByPrefix("rule1")
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)

	_, found, err = mem.Get("rule2:u1")
	require.NoError(t, err)
	assert.True(t, found)

	require.NoError(t, mem.Purge())
	keys, err = mem.Keys()
	require.NoError(t, err)
	assert.Empty(t, keys)
}

func TestHybridCacheRedisDeleteManyExactSemantics(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	c := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace:  Namespace("ns"),
		Redis:      rdb,
		RedisCodec: IntCodec{},
	})

	require.NoError(t, c.SetWithTTL("k1", 10, time.Minute))
	require.NoError(t, c.SetWithTTL("k3", 30, time.Minute))

	// S06-P1-05: DeleteMany must accurately map each existing/missing key instead of
	// marking the first N keys true based on aggregate UNLINK count.
	res, err := c.DeleteMany([]string{"k1", "k2", "k3", "k4", "k1"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{
		"ns:k1": true,
		"ns:k2": false,
		"ns:k3": true,
		"ns:k4": false,
	}, res)

	_, found1, err := c.Get("k1")
	require.NoError(t, err)
	assert.False(t, found1)
	_, found3, err := c.Get("k3")
	require.NoError(t, err)
	assert.False(t, found3)
}

func TestHybridCacheRedisPrefixPurgeAndJSONCodec(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	type item struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}

	c := NewHybridCache[item](HybridCacheConfig[item]{
		Namespace:  Namespace("items:v1"),
		Redis:      rdb,
		RedisCodec: JSONCodec[item]{},
	})
	other := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace:  Namespace("other:v1"),
		Redis:      rdb,
		RedisCodec: IntCodec{},
	})

	require.NoError(t, c.SetWithTTL("grp[a]:1", item{ID: 1, Name: "one"}, time.Minute))
	require.NoError(t, c.SetWithTTL("grp[a]:2", item{ID: 2, Name: "two"}, time.Minute))
	require.NoError(t, c.SetWithTTL("grpa:3", item{ID: 3, Name: "three"}, time.Minute))
	require.NoError(t, other.SetWithTTL("keep", 99, time.Minute))

	got, found, err := c.Get("grp[a]:1")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, item{ID: 1, Name: "one"}, got)

	algo, _ := c.Algorithm()
	assert.Equal(t, "redis", algo)

	// Glob metacharacters in prefix must be escaped so "grp[a]" does not match "grpa".
	deleted, err := c.DeleteByPrefix("grp[a]")
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)

	_, found, err = c.Get("grpa:3")
	require.NoError(t, err)
	assert.True(t, found)

	// Purge clears only this namespace and leaves sibling namespace intact.
	require.NoError(t, c.Purge())
	keys, err := c.Keys()
	require.NoError(t, err)
	assert.Empty(t, keys)

	keepVal, keepFound, err := other.Get("keep")
	require.NoError(t, err)
	assert.True(t, keepFound)
	assert.Equal(t, 99, keepVal)
}
