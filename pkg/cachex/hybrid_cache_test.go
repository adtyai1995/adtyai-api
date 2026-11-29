package cachex

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLRUCacheEvictionAndOrder(t *testing.T) {
	c := NewLRUCache[string, int](3, 0)
	assert.Equal(t, 3, c.Capacity())
	assert.Equal(t, time.Duration(0), c.TTL())
	assert.Equal(t, "lru", c.Algorithm())
	assert.Equal(t, 0, c.Len())
	assert.Empty(t, c.Keys())

	// Non-positive capacity clamps to 1, negative default TTL clamps to 0.
	clamped := NewLRUCache[string, int](0, -time.Second)
	assert.Equal(t, 1, clamped.Capacity())
	assert.Equal(t, time.Duration(0), clamped.TTL())
	clamped.Set("x", 1)
	clamped.Set("y", 2)
	assert.Equal(t, 1, clamped.Len())
	_, ok := clamped.Get("x")
	assert.False(t, ok)
	v, ok := clamped.Get("y")
	assert.True(t, ok)
	assert.Equal(t, 2, v)

	// Fill to capacity: MRU -> LRU = c, b, a
	c.Set("a", 1)
	c.Set("b", 2)
	c.Set("c", 3)
	assert.Equal(t, []string{"c", "b", "a"}, c.Keys())

	// Promote "a" via Get: MRU -> LRU = a, c, b
	got, ok := c.Get("a")
	require.True(t, ok)
	assert.Equal(t, 1, got)
	assert.Equal(t, []string{"a", "c", "b"}, c.Keys())

	// Promote "b" via Set overwrite: MRU -> LRU = b, a, c
	c.Set("b", 20)
	assert.Equal(t, []string{"b", "a", "c"}, c.Keys())

	// Insert "d" -> evicts LRU ("c")
	c.Set("d", 4)
	assert.Equal(t, 3, c.Len())
	_, ok = c.Get("c")
	assert.False(t, ok)
	got, ok = c.Get("b")
	assert.True(t, ok)
	assert.Equal(t, 20, got)

	// Delete existing vs missing
	assert.True(t, c.Delete("d"))
	assert.False(t, c.Delete("d"))
	assert.Equal(t, 2, c.Len())

	// Purge clears all
	c.Purge()
	assert.Equal(t, 0, c.Len())
	assert.Empty(t, c.Keys())
}

func TestLRUCacheTTLExpirationAndRangeReentrancy(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	c := NewLRUCache[string, int](4, 10*time.Second)
	c.now = func() time.Time { return now }
	assert.Equal(t, 10*time.Second, c.TTL())

	// Default TTL via Set (expires at +10s)
	c.Set("default", 1)
	// Explicit shorter TTL (expires at +5s)
	c.SetWithTTL("short", 2, 5*time.Second)
	// Explicit zero TTL (never expires)
	c.SetWithTTL("forever", 3, 0)
	// Negative TTL does not insert
	c.SetWithTTL("neg", 4, -time.Second)
	assert.Equal(t, 3, c.Len())

	// Advance 4s: all 3 live
	now = now.Add(4 * time.Second)
	assert.Equal(t, 3, c.Len())
	v, ok := c.Get("short")
	assert.True(t, ok)
	assert.Equal(t, 2, v)

	// Advance +1s (total +5s): "short" expired at exact boundary
	now = now.Add(1 * time.Second)
	_, ok = c.Get("short")
	assert.False(t, ok)
	assert.Equal(t, 2, c.Len())

	// Re-insert "short" and expire it, then verify Delete / DeleteMany return false for expired keys
	c.SetWithTTL("short", 22, 2*time.Second)
	now = now.Add(3 * time.Second) // total +8s
	assert.False(t, c.Delete("short"))
	c.SetWithTTL("exp_many", 99, 1*time.Second)
	now = now.Add(1 * time.Second) // total +9s
	delRes := c.DeleteMany([]string{"exp_many", "default", "missing", "default"})
	assert.Equal(t, map[string]bool{
		"exp_many": false,
		"default":  true,
		"missing":  false,
	}, delRes)

	// Negative TTL deletes existing live key
	c.SetWithTTL("to_remove", 7, time.Minute)
	c.SetWithTTL("to_remove", 8, -time.Second)
	_, ok = c.Get("to_remove")
	assert.False(t, ok)

	// Advance far forward: "forever" still survives
	now = now.Add(24 * time.Hour)
	v, ok = c.Get("forever")
	assert.True(t, ok)
	assert.Equal(t, 3, v)
	assert.Equal(t, 1, c.Len())

	// Range must support re-entrant cache calls without deadlocking and stop early on false.
	c.SetWithTTL("r1", 10, 0)
	c.SetWithTTL("r2", 20, 0)
	visited := 0
	c.Range(func(k string, val int) bool {
		visited++
		_, _ = c.Get(k)
		c.SetWithTTL("r_extra", 99, 0)
		return visited < 2
	})
	assert.Equal(t, 2, visited)
	v, ok = c.Get("r_extra")
	assert.True(t, ok)
	assert.Equal(t, 99, v)
}

func TestLRUCacheRealClockTTL(t *testing.T) {
	c := NewLRUCache[string, string](8, 25*time.Millisecond)
	c.Set("ephemeral", "hello")
	got, ok := c.Get("ephemeral")
	require.True(t, ok)
	assert.Equal(t, "hello", got)

	time.Sleep(45 * time.Millisecond)
	_, ok = c.Get("ephemeral")
	assert.False(t, ok)
	assert.Equal(t, 0, c.Len())
}

func TestLRUCacheConcurrentRace(t *testing.T) {
	c := NewLRUCache[string, int](64, 50*time.Millisecond)
	const workers = 16
	const opsPerWorker = 400

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < opsPerWorker; i++ {
				key := fmt.Sprintf("k:%d", (id*31+i)%128)
				switch i % 7 {
				case 0:
					c.Set(key, i)
				case 1:
					c.SetWithTTL(key, i, time.Duration((i%5)+1)*10*time.Millisecond)
				case 2:
					_, _ = c.Get(key)
				case 3:
					_ = c.Delete(key)
				case 4:
					_ = c.Keys()
				case 5:
					_ = c.Len()
				case 6:
					c.Range(func(k string, v int) bool {
						return false
					})
				}
			}
		}(w)
	}
	wg.Wait()

	assert.LessOrEqual(t, c.Len(), c.Capacity())
}

func TestHybridCacheMemoryAndNilFactoryGuard(t *testing.T) {
	// S06-P3-02: cfg.Memory returning nil must safely fall back to a default cache instead of panicking.
	c := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace: Namespace("test_mem:v1"),
		Memory: func() *LRUCache[string, int] {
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
	assert.Equal(t, "lru", algo)

	// Empty namespace refuses Purge and ClearAll.
	emptyNS := NewHybridCache[int](HybridCacheConfig[int]{})
	require.Error(t, emptyNS.Purge())
	_, err = emptyNS.ClearAll(10)
	require.Error(t, err)

	// Normal sized memory cache operations.
	mem := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace: Namespace("aff:v1"),
		Memory: func() *LRUCache[string, int] {
			return NewLRUCache[string, int](64, time.Minute)
		},
	})
	require.NoError(t, mem.SetWithTTL("rule1:u1", 1, time.Minute))
	require.NoError(t, mem.SetWithTTL("rule1:u2", 2, time.Minute))
	require.NoError(t, mem.SetWithTTL("rule2:u1", 3, time.Minute))

	keys, err := mem.Keys()
	require.NoError(t, err)
	assert.Len(t, keys, 3)

	// ScanKeys with maxKeys bound
	scanned := make([]string, 0, 2)
	require.NoError(t, mem.ScanKeys(2, func(k string) bool {
		scanned = append(scanned, k)
		return true
	}))
	assert.Len(t, scanned, 2)

	deleted, err := mem.DeleteByPrefix("rule1")
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)

	_, found, err = mem.Get("rule2:u1")
	require.NoError(t, err)
	assert.True(t, found)

	// ClearAll clears remaining keys and returns deleted count.
	cleared, err := mem.ClearAll(10)
	require.NoError(t, err)
	assert.Equal(t, 1, cleared)

	keys, err = mem.Keys()
	require.NoError(t, err)
	assert.Empty(t, keys)
}

func TestHybridCacheMemoryConcurrentRace(t *testing.T) {
	mem := NewHybridCache[int](HybridCacheConfig[int]{
		Namespace: Namespace("race:v1"),
		Memory: func() *LRUCache[string, int] {
			return NewLRUCache[string, int](32, 100*time.Millisecond)
		},
	})

	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				k := fmt.Sprintf("r%d:u%d", id%3, i%40)
				_ = mem.SetWithTTL(k, i, 50*time.Millisecond)
				_, _, _ = mem.Get(k)
				if i%15 == 0 {
					_ = mem.ScanKeys(10, func(string) bool { return true })
				}
				if i%25 == 0 {
					_, _ = mem.DeleteMany([]string{k})
				}
				if i%40 == 0 {
					_, _ = mem.DeleteByPrefixLimit(fmt.Sprintf("r%d", id%3), 5)
				}
			}
		}(g)
	}
	wg.Wait()

	mainCap, _ := mem.Capacity()
	assert.Equal(t, 32, mainCap)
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

func TestHybridCacheRedisPrefixPurgeScanAndClearAll(t *testing.T) {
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
	require.NoError(t, c.SetWithTTL("grpa:4", item{ID: 4, Name: "four"}, time.Minute))
	require.NoError(t, other.SetWithTTL("keep", 99, time.Minute))

	got, found, err := c.Get("grp[a]:1")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, item{ID: 1, Name: "one"}, got)

	algo, _ := c.Algorithm()
	assert.Equal(t, "redis", algo)

	// ScanKeys respects maxKeys cap.
	var visited []string
	require.NoError(t, c.ScanKeys(2, func(key string) bool {
		visited = append(visited, key)
		return true
	}))
	assert.Len(t, visited, 2)

	// Glob metacharacters in prefix must be escaped so "grp[a]" does not match "grpa".
	deleted, err := c.DeleteByPrefixLimit("grp[a]", 100)
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)

	_, found, err = c.Get("grpa:3")
	require.NoError(t, err)
	assert.True(t, found)

	// ClearAll with cap deletes only up to maxKeys and leaves sibling namespace intact.
	clearedOne, err := c.ClearAll(1)
	require.NoError(t, err)
	assert.Equal(t, 1, clearedOne)

	remaining, err := c.Keys()
	require.NoError(t, err)
	assert.Len(t, remaining, 1)

	// Purge clears remaining keys in this namespace only.
	require.NoError(t, c.Purge())
	keys, err := c.Keys()
	require.NoError(t, err)
	assert.Empty(t, keys)

	keepVal, keepFound, err := other.Get("keep")
	require.NoError(t, err)
	assert.True(t, keepFound)
	assert.Equal(t, 99, keepVal)
}
