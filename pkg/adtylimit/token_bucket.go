package adtylimit

import (
	"context"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// tokenBucketScript implements a Redis server-time token bucket limiter.
// KEYS[1]: bucket key
// ARGV[1]: requested tokens
// ARGV[2]: refill rate (tokens per second)
// ARGV[3]: bucket capacity
var tokenBucketScript = redis.NewScript(`
if redis.replicate_commands then
  redis.replicate_commands()
end
local key = KEYS[1]
local requested = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local capacity = tonumber(ARGV[3])

local now = redis.call('TIME')
local nowInSeconds = tonumber(now[1])

local bucket = redis.call('HMGET', key, 'tokens', 'last_time')
local tokens = tonumber(bucket[1])
local last_time = tonumber(bucket[2])

if not tokens or not last_time then
    tokens = capacity
    last_time = nowInSeconds
else
    local elapsed = nowInSeconds - last_time
    if elapsed < 0 then
        elapsed = 0
    end
    tokens = math.min(capacity, tokens + elapsed * rate)
    last_time = nowInSeconds
end

local allowed = false
if tokens >= requested then
    tokens = tokens - requested
    allowed = true
end

redis.call('HSET', key, 'tokens', tokens, 'last_time', last_time)
local ttl = 60
if rate > 0 then
    ttl = math.max(1, math.ceil(capacity / rate) + 60)
end
redis.call('EXPIRE', key, ttl)

return allowed and 1 or 0
`)

// AllowTokenBucketRedis checks and consumes requested tokens from a Redis token
// bucket using Redis server time (clamping clock rollback) and automatic TTL.
func AllowTokenBucketRedis(parentCtx context.Context, client *redis.Client, key string, capacity, rate, requested int64) (bool, error) {
	if client == nil {
		return false, errors.New("rate limit failed: redis client is nil")
	}
	if key == "" {
		return false, errors.New("rate limit failed: key is empty")
	}
	if capacity <= 0 || rate <= 0 || requested <= 0 {
		return false, fmt.Errorf("rate limit failed: invalid limiter config (capacity=%d, rate=%d, requested=%d)", capacity, rate, requested)
	}
	ctx, cancel := redisTimeoutContext(parentCtx)
	defer cancel()

	result, err := tokenBucketScript.Run(ctx, client, []string{key}, requested, rate, capacity).Int()
	if err != nil {
		return false, fmt.Errorf("rate limit failed: %w", err)
	}
	return result == 1, nil
}
