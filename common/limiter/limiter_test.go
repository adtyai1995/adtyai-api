package limiter

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedisLimiterAllowAndReloadAfterScriptFlush(t *testing.T) {
	ctx := context.Background()

	_, err := New(ctx, nil).Allow(ctx, "k")
	assert.Error(t, err)

	mr1 := miniredis.RunT(t)
	c1 := redis.NewClient(&redis.Options{Addr: mr1.Addr()})
	t.Cleanup(func() { _ = c1.Close() })

	rl1 := New(ctx, c1)
	ok, err := rl1.Allow(ctx, "bucket:1", WithCapacity(2), WithRate(1), WithRequested(1))
	require.NoError(t, err)
	assert.True(t, ok)

	// Flush Redis script cache; redis.Script must transparently reload and succeed.
	require.NoError(t, c1.ScriptFlush(ctx).Err())

	ok, err = rl1.Allow(ctx, "bucket:1", WithCapacity(2), WithRate(1), WithRequested(1))
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = rl1.Allow(ctx, "bucket:1", WithCapacity(2), WithRate(1), WithRequested(1))
	require.NoError(t, err)
	assert.False(t, ok)

	// Constructing a limiter for a new client must not reuse a stale sync.Once singleton.
	mr2 := miniredis.RunT(t)
	c2 := redis.NewClient(&redis.Options{Addr: mr2.Addr()})
	t.Cleanup(func() { _ = c2.Close() })

	rl2 := New(ctx, c2)
	ok, err = rl2.Allow(ctx, "bucket:1", WithCapacity(1), WithRate(1), WithRequested(1))
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestRedisLimiterValidationAndClockRollback(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	rl := New(ctx, client)

	for _, opts := range [][]Option{
		{WithCapacity(0), WithRate(1), WithRequested(1)},
		{WithCapacity(-5), WithRate(1), WithRequested(1)},
		{WithCapacity(5), WithRate(0), WithRequested(1)},
		{WithCapacity(5), WithRate(-1), WithRequested(1)},
		{WithCapacity(5), WithRate(1), WithRequested(0)},
		{WithCapacity(5), WithRate(1), WithRequested(-2)},
	} {
		allowed, err := rl.Allow(ctx, "invalid:bucket", opts...)
		assert.False(t, allowed)
		assert.Error(t, err)
	}

	// Simulate clock rollback: stored last_time is far in the future.
	mr.HSet("rollback:bucket", "tokens", "2", "last_time", "4102444800")
	ok, err := rl.Allow(ctx, "rollback:bucket", WithCapacity(5), WithRate(1), WithRequested(1))
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "1", mr.HGet("rollback:bucket", "tokens"))
	assert.Greater(t, mr.TTL("rollback:bucket").Seconds(), 0.0)
}
