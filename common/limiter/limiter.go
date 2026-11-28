package limiter

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/go-redis/redis/v8"
)

//go:embed lua/rate_limit.lua
var rateLimitScriptSource string

var rateLimitScript = redis.NewScript(rateLimitScriptSource)

type RedisLimiter struct {
	client *redis.Client
}

func New(_ context.Context, r *redis.Client) *RedisLimiter {
	return &RedisLimiter{
		client: r,
	}
}

func (rl *RedisLimiter) Allow(ctx context.Context, key string, opts ...Option) (bool, error) {
	if rl == nil || rl.client == nil {
		return false, fmt.Errorf("rate limit failed: redis client is nil")
	}

	// 默认配置
	config := &Config{
		Capacity:  10,
		Rate:      1,
		Requested: 1,
	}

	// 应用选项模式
	for _, opt := range opts {
		opt(config)
	}
	if config.Capacity <= 0 || config.Rate <= 0 || config.Requested <= 0 {
		return false, fmt.Errorf("rate limit failed: invalid limiter config (capacity=%d, rate=%d, requested=%d)", config.Capacity, config.Rate, config.Requested)
	}

	// 执行限流（redis.Script 自动处理 EVALSHA 及 NOSCRIPT 回退）
	result, err := rateLimitScript.Run(
		ctx,
		rl.client,
		[]string{key},
		config.Requested,
		config.Rate,
		config.Capacity,
	).Int()
	if err != nil {
		return false, fmt.Errorf("rate limit failed: %w", err)
	}
	return result == 1, nil
}

// Config 配置选项模式
type Config struct {
	Capacity  int64
	Rate      int64
	Requested int64
}

type Option func(*Config)

func WithCapacity(c int64) Option {
	return func(cfg *Config) { cfg.Capacity = c }
}

func WithRate(r int64) Option {
	return func(cfg *Config) { cfg.Rate = r }
}

func WithRequested(n int64) Option {
	return func(cfg *Config) { cfg.Requested = n }
}
