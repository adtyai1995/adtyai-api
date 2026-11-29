package adtylimit

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// FixedWindowRedisTimeout bounds all fixed-window and minute-bucket Redis calls
	// so a degraded Redis node cannot stall API goroutines indefinitely.
	FixedWindowRedisTimeout = 2 * time.Second
)

var fixedWindowScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  ttl = redis.call('TTL', KEYS[1])
end
if count > tonumber(ARGV[1]) then
  return {0, count, ttl}
end
return {1, count, ttl}
`)

var incrWithTTLScript = redis.NewScript(`
local count = redis.call('INCRBY', KEYS[1], ARGV[1])
if redis.call('TTL', KEYS[1]) < 0 then
  local res = redis.pcall('EXPIRE', KEYS[1], ARGV[2])
  if type(res) == 'table' and res.err ~= nil then
    redis.pcall('DEL', KEYS[1])
    return res
  end
  if res ~= 1 or redis.call('TTL', KEYS[1]) <= 0 then
    redis.pcall('DEL', KEYS[1])
    return redis.error_reply('ERR failed to set rate limit ttl')
  end
end
return count`)

func redisTimeoutContext(parentCtx context.Context) (context.Context, context.CancelFunc) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	return context.WithTimeout(parentCtx, FixedWindowRedisTimeout)
}

func replyInt64(value any) (int64, error) {
	switch typed := value.(type) {
	case int64:
		return typed, nil
	case string:
		return strconv.ParseInt(typed, 10, 64)
	case []byte:
		return strconv.ParseInt(string(typed), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer reply type %T", value)
	}
}

// AllowFixedWindowRedis atomically increments key and checks maxRequestNum
// within duration seconds using a bounded timeout context.
func AllowFixedWindowRedis(parentCtx context.Context, client *redis.Client, key string, maxRequestNum int, duration int64) (allowed bool, count int64, ttlSeconds int64, err error) {
	if client == nil {
		return false, 0, 0, errors.New("Redis client is not initialized")
	}
	if key == "" {
		return false, 0, 0, errors.New("rate limit key is empty")
	}
	if maxRequestNum <= 0 {
		return false, 0, 0, errors.New("rate limit maximum must be positive")
	}
	if duration <= 0 {
		return false, 0, 0, errors.New("rate limit duration must be positive")
	}
	ctx, cancel := redisTimeoutContext(parentCtx)
	defer cancel()

	values, err := fixedWindowScript.Run(ctx, client, []string{key}, maxRequestNum, duration).Slice()
	if err != nil {
		return false, 0, 0, err
	}
	if len(values) != 3 {
		return false, 0, 0, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}
	allowedValue, err := replyInt64(values[0])
	if err != nil {
		return false, 0, 0, err
	}
	count, err = replyInt64(values[1])
	if err != nil {
		return false, 0, 0, err
	}
	ttlSeconds, err = replyInt64(values[2])
	if err != nil {
		return false, 0, 0, err
	}
	return allowedValue == 1, count, ttlSeconds, nil
}

// IncrMinuteBucketRedis atomically increments a per-minute counter by delta and
// guarantees a TTL of ttlSeconds (falling back to INCRBY+EXPIRE when Redis ACL
// denies EVAL).
func IncrMinuteBucketRedis(parentCtx context.Context, client *redis.Client, key string, delta int64, ttlSeconds int64) (int64, error) {
	if client == nil {
		return 0, errors.New("Redis client is not initialized")
	}
	ctx, cancel := redisTimeoutContext(parentCtx)
	defer cancel()

	count, err := incrWithTTLScript.Run(ctx, client, []string{key}, delta, ttlSeconds).Int64()
	if err == nil {
		return count, nil
	}
	lowerErr := strings.ToLower(err.Error())
	if !strings.Contains(lowerErr, "noperm") || !strings.Contains(lowerErr, "eval") {
		return 0, err
	}
	count, err = client.IncrBy(ctx, key, delta).Result()
	if err != nil {
		return 0, err
	}
	ttl, err := client.TTL(ctx, key).Result()
	if err != nil {
		_ = client.Del(ctx, key).Err()
		return 0, err
	}
	if ttl <= 0 {
		ok, expErr := client.Expire(ctx, key, time.Duration(ttlSeconds)*time.Second).Result()
		if expErr != nil {
			_ = client.Del(ctx, key).Err()
			return 0, expErr
		}
		if !ok {
			_ = client.Del(ctx, key).Err()
			return 0, errors.New("failed to set rate limit ttl")
		}
	}
	return count, nil
}

type minuteBucketEntry struct {
	minute int64
	count  int64
}

// MemoryMinuteBucket stores per-subject counters for the active minute window
// and automatically drops stale windows when the minute advances.
type MemoryMinuteBucket struct {
	mu      sync.Mutex
	sweptAt int64
	entries map[int]minuteBucketEntry
}

func NewMemoryMinuteBucket() *MemoryMinuteBucket {
	return &MemoryMinuteBucket{
		sweptAt: -1,
		entries: make(map[int]minuteBucketEntry),
	}
}

func (b *MemoryMinuteBucket) sweepLocked(minute int64) {
	if minute == b.sweptAt {
		return
	}
	b.sweptAt = minute
	for id, entry := range b.entries {
		if entry.minute < minute-1 {
			delete(b.entries, id)
		}
	}
}

func (b *MemoryMinuteBucket) Add(id int, minute int64, delta int64) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries == nil {
		b.entries = make(map[int]minuteBucketEntry)
	}
	b.sweepLocked(minute)
	entry := b.entries[id]
	if entry.minute != minute {
		entry = minuteBucketEntry{minute: minute}
	}
	entry.count += delta
	b.entries[id] = entry
	return entry.count
}

func (b *MemoryMinuteBucket) Get(id int, minute int64) (int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweepLocked(minute)
	entry, ok := b.entries[id]
	if !ok || entry.minute != minute {
		return 0, false
	}
	return entry.count, true
}

func (b *MemoryMinuteBucket) SeedIfMissingOrHigher(id int, minute int64, val int64) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.entries == nil {
		b.entries = make(map[int]minuteBucketEntry)
	}
	b.sweepLocked(minute)
	entry, ok := b.entries[id]
	if !ok || entry.minute != minute {
		b.entries[id] = minuteBucketEntry{minute: minute, count: val}
		return val
	}
	if entry.count > val {
		return entry.count
	}
	b.entries[id] = minuteBucketEntry{minute: minute, count: val}
	return val
}

func (b *MemoryMinuteBucket) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sweptAt = -1
	b.entries = make(map[int]minuteBucketEntry)
}
