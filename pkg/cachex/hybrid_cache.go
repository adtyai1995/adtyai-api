package cachex

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultRedisOpTimeout   = 2 * time.Second
	defaultRedisScanTimeout = 30 * time.Second
	defaultRedisDelTimeout  = 10 * time.Second
	redisUnlinkBatchSize    = 500
)

type HybridCacheConfig[V any] struct {
	Namespace Namespace

	// Redis is used when RedisEnabled returns true (or RedisEnabled is nil) and Redis is not nil.
	Redis        *redis.Client
	RedisCodec   ValueCodec[V]
	RedisEnabled func() bool

	// Memory builds an in-memory LRU cache used when Redis is disabled. Keys stored in memory are fully namespaced.
	Memory func() *LRUCache[string, V]
}

// HybridCache is a small helper that uses Redis when enabled, otherwise falls back to an in-memory LRU cache.
type HybridCache[V any] struct {
	ns Namespace

	redis        *redis.Client
	redisCodec   ValueCodec[V]
	redisEnabled func() bool

	memOnce sync.Once
	memInit func() *LRUCache[string, V]
	mem     *LRUCache[string, V]
}

func NewHybridCache[V any](cfg HybridCacheConfig[V]) *HybridCache[V] {
	return &HybridCache[V]{
		ns:           cfg.Namespace,
		redis:        cfg.Redis,
		redisCodec:   cfg.RedisCodec,
		redisEnabled: cfg.RedisEnabled,
		memInit:      cfg.Memory,
	}
}

func (c *HybridCache[V]) redisOn() bool {
	if c.redis == nil || c.redisCodec == nil {
		return false
	}
	if c.redisEnabled == nil {
		return true
	}
	return c.redisEnabled()
}

func (c *HybridCache[V]) memCache() *LRUCache[string, V] {
	c.memOnce.Do(func() {
		if c.memInit != nil {
			c.mem = c.memInit()
		}
		if c.mem == nil {
			c.mem = NewLRUCache[string, V](1, 0)
		}
	})
	return c.mem
}

func (c *HybridCache[V]) Get(key string) (value V, found bool, err error) {
	full := c.ns.FullKey(key)
	if full == "" {
		var zero V
		return zero, false, nil
	}

	if c.redisOn() {
		ctx, cancel := context.WithTimeout(context.Background(), defaultRedisOpTimeout)
		defer cancel()

		raw, e := c.redis.Get(ctx, full).Result()
		if e == nil {
			v, decErr := c.redisCodec.Decode(raw)
			if decErr != nil {
				var zero V
				return zero, false, decErr
			}
			return v, true, nil
		}
		if errors.Is(e, redis.Nil) {
			var zero V
			return zero, false, nil
		}
		var zero V
		return zero, false, e
	}

	v, ok := c.memCache().Get(full)
	return v, ok, nil
}

func (c *HybridCache[V]) SetWithTTL(key string, v V, ttl time.Duration) error {
	full := c.ns.FullKey(key)
	if full == "" {
		return nil
	}

	if c.redisOn() {
		raw, err := c.redisCodec.Encode(v)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), defaultRedisOpTimeout)
		defer cancel()
		return c.redis.Set(ctx, full, raw, ttl).Err()
	}

	c.memCache().SetWithTTL(full, v, ttl)
	return nil
}

// Keys returns keys with valid values. In Redis, it returns all matching keys.
func (c *HybridCache[V]) Keys() ([]string, error) {
	if c.redisOn() {
		return c.scanKeys(c.ns.matchPattern())
	}
	return c.memCache().Keys(), nil
}

// ScanKeys streams matching keys to visit without buffering the entire keyspace
// in memory. If maxKeys > 0, scanning stops once maxKeys keys have been visited.
func (c *HybridCache[V]) ScanKeys(maxKeys int, visit func(key string) bool) error {
	if visit == nil {
		return nil
	}
	if !c.redisOn() {
		for _, k := range c.memCache().keysLimit(maxKeys) {
			if !visit(k) {
				break
			}
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultRedisScanTimeout)
	defer cancel()

	var cursor uint64
	visited := 0
	pattern := c.ns.matchPattern()
	for {
		batch, next, err := c.redis.Scan(ctx, cursor, pattern, 1000).Result()
		if err != nil {
			return err
		}
		for _, k := range batch {
			if maxKeys > 0 && visited >= maxKeys {
				return nil
			}
			visited++
			if !visit(k) {
				return nil
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return nil
}

// ClearAll deletes matching keys in bounded streaming batches using pipelined single-key Redis UNLINK
// so clearing large caches never buffers all keys in memory at once.
func (c *HybridCache[V]) ClearAll(maxKeys int) (int, error) {
	if c.ns.prefix() == "" {
		return 0, errors.New("cachex: refusing to clear cache with empty namespace")
	}
	if !c.redisOn() {
		return c.memCache().purgeCount(maxKeys), nil
	}
	return c.clearByPattern(c.ns.matchPattern(), maxKeys)
}

func (c *HybridCache[V]) clearByPattern(pattern string, maxKeys int) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultRedisScanTimeout)
	defer cancel()

	var cursor uint64
	totalDeleted := 0
	scanned := 0
	for {
		batch, next, err := c.redis.Scan(ctx, cursor, pattern, 1000).Result()
		if err != nil {
			return totalDeleted, err
		}
		if len(batch) > 0 {
			if maxKeys > 0 && scanned+len(batch) > maxKeys {
				batch = batch[:maxKeys-scanned]
			}
			scanned += len(batch)
			del, delErr := c.unlinkBatch(batch)
			totalDeleted += del
			if delErr != nil {
				return totalDeleted, delErr
			}
			if maxKeys > 0 && scanned >= maxKeys {
				break
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return totalDeleted, nil
}

func (c *HybridCache[V]) scanKeys(match string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), defaultRedisScanTimeout)
	defer cancel()

	var cursor uint64
	keys := make([]string, 0, 1024)
	for {
		k, next, err := c.redis.Scan(ctx, cursor, match, 1000).Result()
		if err != nil {
			return keys, err
		}
		keys = append(keys, k...)
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return keys, nil
}

func (c *HybridCache[V]) unlinkBatch(keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultRedisDelTimeout)
	defer cancel()

	deleted := 0
	for start := 0; start < len(keys); start += redisUnlinkBatchSize {
		end := min(start+redisUnlinkBatchSize, len(keys))
		batch := keys[start:end]
		pipe := c.redis.Pipeline()
		cmds := make([]*redis.IntCmd, len(batch))
		for i, k := range batch {
			cmds[i] = pipe.Unlink(ctx, k)
		}
		_, err := pipe.Exec(ctx)
		var firstErr error
		if err != nil && !errors.Is(err, redis.Nil) {
			firstErr = err
		}
		for i := range batch {
			cmdErr := cmds[i].Err()
			if cmdErr == nil {
				deleted += int(cmds[i].Val())
			} else if firstErr == nil && !errors.Is(cmdErr, redis.Nil) {
				firstErr = cmdErr
			}
		}
		if firstErr != nil {
			return deleted, firstErr
		}
	}
	return deleted, nil
}

func (c *HybridCache[V]) Purge() error {
	if c.ns.prefix() == "" {
		return errors.New("cachex: refusing to purge cache with empty namespace")
	}
	if c.redisOn() {
		_, err := c.clearByPattern(c.ns.matchPattern(), 0)
		return err
	}

	c.memCache().Purge()
	return nil
}

func (c *HybridCache[V]) DeleteByPrefix(prefix string) (int, error) {
	return c.DeleteByPrefixLimit(prefix, 0)
}

// DeleteByPrefixLimit deletes keys matching prefix in streaming SCAN + pipelined UNLINK batches.
// If maxKeys > 0, at most maxKeys matching keys are processed.
func (c *HybridCache[V]) DeleteByPrefixLimit(prefix string, maxKeys int) (int, error) {
	fullPrefix := c.ns.FullKey(prefix)
	if fullPrefix == "" {
		return 0, nil
	}
	if !strings.HasSuffix(fullPrefix, ":") {
		fullPrefix += ":"
	}

	if c.redisOn() {
		match := escapeRedisGlob(fullPrefix) + "*"
		return c.clearByPattern(match, maxKeys)
	}

	return c.memCache().deleteFunc(func(k string) bool {
		return strings.HasPrefix(k, fullPrefix)
	}, maxKeys), nil
}

// DeleteMany accepts either fully namespaced keys or raw keys and deletes them.
// It returns a map keyed by fully namespaced keys indicating per-key removal.
func (c *HybridCache[V]) DeleteMany(keys []string) (map[string]bool, error) {
	res := make(map[string]bool, len(keys))
	if len(keys) == 0 {
		return res, nil
	}

	fullKeys := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		k = c.ns.FullKey(k)
		if k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		fullKeys = append(fullKeys, k)
	}
	if len(fullKeys) == 0 {
		return res, nil
	}

	if c.redisOn() {
		ctx, cancel := context.WithTimeout(context.Background(), defaultRedisDelTimeout)
		defer cancel()

		for start := 0; start < len(fullKeys); start += redisUnlinkBatchSize {
			end := min(start+redisUnlinkBatchSize, len(fullKeys))
			batch := fullKeys[start:end]
			pipe := c.redis.Pipeline()
			cmds := make([]*redis.IntCmd, len(batch))
			for i, k := range batch {
				cmds[i] = pipe.Unlink(ctx, k)
			}
			_, err := pipe.Exec(ctx)
			var firstErr error
			if err != nil && !errors.Is(err, redis.Nil) {
				firstErr = err
			}
			for i, k := range batch {
				cmdErr := cmds[i].Err()
				if cmdErr == nil {
					res[k] = cmds[i].Val() > 0
				} else if firstErr == nil && !errors.Is(cmdErr, redis.Nil) {
					firstErr = cmdErr
				}
			}
			if firstErr != nil {
				return res, firstErr
			}
		}
		return res, nil
	}

	return c.memCache().DeleteMany(fullKeys), nil
}

func (c *HybridCache[V]) Capacity() (mainCacheCapacity int, missingCacheCapacity int) {
	if c.redisOn() {
		return 0, 0
	}
	return c.memCache().Capacity(), 0
}

func (c *HybridCache[V]) Algorithm() (mainCacheAlgorithm string, missingCacheAlgorithm string) {
	if c.redisOn() {
		return "redis", ""
	}
	return c.memCache().Algorithm(), ""
}
