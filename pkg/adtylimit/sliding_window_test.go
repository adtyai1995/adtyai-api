package adtylimit

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSlidingWindowLimiterRequestReserveAndExpiration(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	l := &SlidingWindowLimiter{
		nowFn: func() time.Time { return now },
	}
	l.Init(10 * time.Millisecond)
	defer l.Close()

	// Sliding window Request allows up to maxRequestNum then blocks until expired.
	assert.True(t, l.Request("k1", 2, 60))
	assert.True(t, l.Request("k1", 2, 60))
	assert.False(t, l.Request("k1", 2, 60))

	now = now.Add(60 * time.Second)
	assert.True(t, l.Request("k1", 2, 60))

	// Reserve counts active in-flight slots; failed requests release the slot,
	// successful requests record into the sliding window.
	r1 := l.Reserve("s1", 2, 60)
	require.NotNil(t, r1)
	r2 := l.Reserve("s1", 2, 60)
	require.NotNil(t, r2)
	assert.Nil(t, l.Reserve("s1", 2, 60))

	// Failure frees the slot (and duplicate Complete is a no-op).
	r1.Complete(false)
	r1.Complete(true)
	var nilRes *SlidingWindowReservation
	nilRes.Complete(true)

	r3 := l.Reserve("s1", 2, 60)
	require.NotNil(t, r3)
	assert.Nil(t, l.Reserve("s1", 2, 60))

	// Both r2 and r3 succeed -> window is full for 60s.
	r2.Complete(true)
	r3.Complete(true)
	assert.Nil(t, l.Reserve("s1", 2, 60))

	now = now.Add(60 * time.Second)
	r4 := l.Reserve("s1", 2, 60)
	require.NotNil(t, r4)
	r4.Complete(false)

	// Calling Close multiple times is safe and joins the cleanup goroutine.
	l.Close()
	l.Close()
}

func TestSlidingWindowLimiterCapAndFailClosed(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)

	// Fail-closed rejects new keys when live buckets fill capacity.
	closedLimiter := &SlidingWindowLimiter{
		maxEntries: 2,
		nowFn:      func() time.Time { return now },
	}
	closedLimiter.Init(0)
	closedLimiter.SetFailClosedOnCap(true)
	assert.True(t, closedLimiter.Request("a", 5, 60))
	assert.True(t, closedLimiter.Request("b", 5, 60))
	assert.False(t, closedLimiter.Request("c", 5, 60), "fail-closed limiter must reject new keys at cap")

	// After buckets expire, capacity is reclaimed automatically.
	now = now.Add(61 * time.Second)
	assert.True(t, closedLimiter.Request("c", 5, 60))

	// Fail-open evicts oldest unreserved LRU entry but never evicts reserved keys.
	openLimiter := &SlidingWindowLimiter{
		maxEntries: 2,
		nowFn:      func() time.Time { return now },
	}
	openLimiter.Init(0)
	resA := openLimiter.Reserve("a", 2, 60)
	require.NotNil(t, resA)
	assert.True(t, openLimiter.Request("b", 5, 60))
	assert.True(t, openLimiter.Request("c", 5, 60), "should evict unreserved b while keeping reserved a")
	assert.Contains(t, openLimiter.store, "a")
	assert.NotContains(t, openLimiter.store, "b")
	assert.Contains(t, openLimiter.store, "c")
	resA.Complete(false)
}

func TestScopedConcurrencyLimiter(t *testing.T) {
	l := NewScopedConcurrencyLimiter()

	rel1, ok := l.Acquire("1.1.1.1", 3, 2)
	require.True(t, ok)
	rel2, ok := l.Acquire("1.1.1.1", 3, 2)
	require.True(t, ok)
	// Per-key cap (2) blocks third request from same IP.
	_, ok = l.Acquire("1.1.1.1", 3, 2)
	assert.False(t, ok)

	// Different IP can take the 3rd global slot, then global cap (3) blocks a 4th.
	rel3, ok := l.Acquire("2.2.2.2", 3, 2)
	require.True(t, ok)
	_, ok = l.Acquire("3.3.3.3", 3, 2)
	assert.False(t, ok)

	// Idempotent release restores counts and prunes empty key entries.
	rel1()
	rel1()
	rel2()
	rel3()

	l.mu.Lock()
	assert.Equal(t, 0, l.global)
	assert.Empty(t, l.byKey)
	l.mu.Unlock()
}

func TestTokenBucketRedisAllowReloadValidationAndClockRollback(t *testing.T) {
	ctx := context.Background()

	_, err := AllowTokenBucketRedis(ctx, nil, "k", 2, 1, 1)
	assert.Error(t, err)

	mr1 := miniredis.RunT(t)
	c1 := redis.NewClient(&redis.Options{Addr: mr1.Addr()})
	t.Cleanup(func() { _ = c1.Close() })

	ok, err := AllowTokenBucketRedis(ctx, c1, "bucket:1", 2, 1, 1)
	require.NoError(t, err)
	assert.True(t, ok)

	// Flush Redis script cache; redis.Script must transparently reload and succeed.
	require.NoError(t, c1.ScriptFlush(ctx).Err())

	ok, err = AllowTokenBucketRedis(ctx, c1, "bucket:1", 2, 1, 1)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = AllowTokenBucketRedis(ctx, c1, "bucket:1", 2, 1, 1)
	require.NoError(t, err)
	assert.False(t, ok)

	// Independent client must not share script-load state issues.
	mr2 := miniredis.RunT(t)
	c2 := redis.NewClient(&redis.Options{Addr: mr2.Addr()})
	t.Cleanup(func() { _ = c2.Close() })

	ok, err = AllowTokenBucketRedis(ctx, c2, "bucket:1", 1, 1, 1)
	require.NoError(t, err)
	assert.True(t, ok)

	// Invalid configs must fail validation.
	for _, tc := range [][3]int64{
		{0, 1, 1},
		{-5, 1, 1},
		{5, 0, 1},
		{5, -1, 1},
		{5, 1, 0},
		{5, 1, -2},
	} {
		allowed, vErr := AllowTokenBucketRedis(ctx, c1, "invalid:bucket", tc[0], tc[1], tc[2])
		assert.False(t, allowed)
		assert.Error(t, vErr)
	}

	// Simulate clock rollback: stored last_time is far in the future.
	mr1.HSet("rollback:bucket", "tokens", "2", "last_time", "4102444800")
	ok, err = AllowTokenBucketRedis(ctx, c1, "rollback:bucket", 5, 1, 1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "1", mr1.HGet("rollback:bucket", "tokens"))
	assert.Greater(t, mr1.TTL("rollback:bucket").Seconds(), 0.0)
}

func TestSlidingWindowReservationRedis(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	winKey := "rateLimit:MRRLS:{u1}:win"
	inflightKey := "rateLimit:MRRLS:{u1}:inflight"

	// maxCount <= 0 bypasses without error.
	ok, err := ReserveSlidingWindowRedis(ctx, nil, winKey, inflightKey, 0, 60, "r0")
	require.NoError(t, err)
	assert.True(t, ok)

	// Reserve 2 concurrent slots out of maxCount=2.
	ok, err = ReserveSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 2, 60, "r1")
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = ReserveSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 2, 60, "r2")
	require.NoError(t, err)
	assert.True(t, ok)

	// 3rd concurrent request blocked while 2 are in flight.
	ok, err = ReserveSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 2, 60, "r3")
	require.NoError(t, err)
	assert.False(t, ok)

	// Completing r1 as failed frees the slot immediately.
	require.NoError(t, CompleteSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 60, "r1", false))

	ok, err = ReserveSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 2, 60, "r3")
	require.NoError(t, err)
	assert.True(t, ok)

	// Completing r2 and r3 as succeeded records both in winKey; r4 is now blocked.
	require.NoError(t, CompleteSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 60, "r2", true))
	require.NoError(t, CompleteSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 60, "r3", true))

	ok, err = ReserveSlidingWindowRedis(ctx, rdb, winKey, inflightKey, 2, 60, "r4")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestFixedWindowAndMinuteBucketRedis(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	allowed, count, ttl, err := AllowFixedWindowRedis(ctx, rdb, "fw:1", 2, 60)
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.Equal(t, int64(1), count)
	assert.Greater(t, ttl, int64(0))

	allowed, count, _, err = AllowFixedWindowRedis(ctx, rdb, "fw:1", 2, 60)
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.Equal(t, int64(2), count)

	allowed, count, _, err = AllowFixedWindowRedis(ctx, rdb, "fw:1", 2, 60)
	require.NoError(t, err)
	assert.False(t, allowed)
	assert.Equal(t, int64(3), count)

	c, err := IncrMinuteBucketRedis(ctx, rdb, "mb:1", 10, 120)
	require.NoError(t, err)
	assert.Equal(t, int64(10), c)
	assert.Greater(t, mr.TTL("mb:1").Seconds(), 0.0)
}
