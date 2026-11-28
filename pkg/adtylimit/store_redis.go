package adtylimit

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-redis/redis/v8"
)

const (
	redisOpTimeout      = 3 * time.Second
	redisRenewBatchSize = 200
	minuteKeyTTLSeconds = 70
)

// RedisStore 把计数存在 Redis 里，多实例共享。
// 不用 common.RedisIncr：键不存在时它什么都不做（common/redis.go）。
type RedisStore struct {
	handleID atomic.Uint64
	client   *redis.Client
}

// NewRedisStore 用现有的 Redis 连接。
func NewRedisStore(client *redis.Client) *RedisStore {
	s := &RedisStore{client: client}
	s.handleID.Store(nextStoreHandleID.Add(1))
	return s
}

func (s *RedisStore) storeHandleID() uint64 {
	return allocateStoreHandleID(&s.handleID)
}

func redisOpContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), redisOpTimeout)
}

// INCR 之后第一次才设过期，原子完成。
var incrWithTTL = redis.NewScript(`
local value = redis.call('INCRBY', KEYS[1], ARGV[1])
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
return value`)

// 清掉过期成员，没满就登记，返回 1 表示登记成功。使用 Redis 服务端 TIME 避免节点时钟漂移。
var acquireScript = redis.NewScript(`
if redis.replicate_commands then
  redis.replicate_commands()
end
local t = redis.call('TIME')
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local ttl_ms = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now_ms)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[1]) then
  return 0
end
redis.call('ZADD', KEYS[1], now_ms + ttl_ms, ARGV[2])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[4]))
return 1`)

var renewScript = redis.NewScript(`
if redis.replicate_commands then
  redis.replicate_commands()
end
if redis.call('ZSCORE', KEYS[1], ARGV[1]) == false then
  return 0
end
local t = redis.call('TIME')
local now_ms = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local ttl_ms = tonumber(ARGV[2])
redis.call('ZADD', KEYS[1], now_ms + ttl_ms, ARGV[1])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[3]))
return 1`)

func redisLeaseTTLArgs(ttl time.Duration) (ttlMs int64, expireSec int64) {
	ttlMs = max(ttl.Milliseconds(), int64(1))
	expireSec = max(int64(ttl/time.Second)+60, int64(60))
	return ttlMs, expireSec
}

func (s *RedisStore) IncrRPM(userID int, minute int64) (int64, error) {
	ctx, cancel := redisOpContext()
	defer cancel()
	return incrWithTTL.Run(ctx, s.client, []string{rpmKey(userID, minute)}, 1, minuteKeyTTLSeconds).Int64()
}

func (s *RedisStore) TPM(userID int, minute int64) (int64, error) {
	ctx, cancel := redisOpContext()
	defer cancel()
	value, err := s.client.Get(ctx, tpmKey(userID, minute)).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return value, err
}

func (s *RedisStore) AddTPM(userID int, minute int64, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	ctx, cancel := redisOpContext()
	defer cancel()
	return incrWithTTL.Run(ctx, s.client, []string{tpmKey(userID, minute)}, tokens, minuteKeyTTLSeconds).Err()
}

func (s *RedisStore) Renew(userID int, member string, _ time.Time, ttl time.Duration) error {
	ctx, cancel := redisOpContext()
	defer cancel()
	ttlMs, expireSec := redisLeaseTTLArgs(ttl)
	return renewScript.Run(ctx, s.client, []string{concurrencyKey(userID)}, member, ttlMs, expireSec).Err()
}

func (s *RedisStore) RenewBatch(entries []leaseBatchEntry, ttl time.Duration) error {
	if len(entries) == 0 {
		return nil
	}
	ttlMs, expireSec := redisLeaseTTLArgs(ttl)
	var firstErr error
	for start := 0; start < len(entries); start += redisRenewBatchSize {
		end := min(start+redisRenewBatchSize, len(entries))
		chunk := entries[start:end]
		ctx, cancel := redisOpContext()
		pipe := s.client.Pipeline()
		for _, entry := range chunk {
			renewScript.EvalSha(ctx, pipe, []string{concurrencyKey(entry.userID)}, entry.member, ttlMs, expireSec)
		}
		_, err := pipe.Exec(ctx)
		if err != nil && strings.Contains(err.Error(), "NOSCRIPT") {
			if loadErr := renewScript.Load(ctx, s.client).Err(); loadErr == nil {
				retryPipe := s.client.Pipeline()
				for _, entry := range chunk {
					renewScript.EvalSha(ctx, retryPipe, []string{concurrencyKey(entry.userID)}, entry.member, ttlMs, expireSec)
				}
				_, err = retryPipe.Exec(ctx)
			}
		}
		cancel()
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *RedisStore) Acquire(userID int, member string, limit int, _ time.Time, ttl time.Duration) (bool, error) {
	ctx, cancel := redisOpContext()
	defer cancel()
	ttlMs, expireSec := redisLeaseTTLArgs(ttl)
	result, err := acquireScript.Run(ctx, s.client, []string{concurrencyKey(userID)}, limit, member, ttlMs, expireSec).Int()
	return result == 1, err
}

func (s *RedisStore) Release(userID int, member string) error {
	ctx, cancel := redisOpContext()
	defer cancel()
	return s.client.ZRem(ctx, concurrencyKey(userID), member).Err()
}
