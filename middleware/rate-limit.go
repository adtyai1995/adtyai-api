package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-contrib/static"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

const redisRateLimitNamespace = "rateLimit:v2"

// Redis rate limiting intentionally uses a fixed window. The single Lua script
// makes increment, expiry, and the limit decision atomic, while retaining the
// simple fixed-window behavior: traffic at a window boundary can burst up to
// twice the configured limit. Do not replace this with a sliding-window ZSET
// unless that externally visible behavior is intentionally changed.
var redisFixedWindowScript = redis.NewScript(`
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

var inMemoryRateLimiter common.InMemoryRateLimiter
var criticalInMemoryRateLimiter common.InMemoryRateLimiter
var userCriticalInMemoryRateLimiter common.InMemoryRateLimiter

func initCriticalInMemoryRateLimiter() {
	criticalInMemoryRateLimiter.Init(common.RateLimitKeyExpirationDuration)
	criticalInMemoryRateLimiter.SetFailClosedOnCap(true)
}

var defNext = func(c *gin.Context) {
	c.Next()
}

func redisIPRateLimitKey(mark string, clientIP string) string {
	return fmt.Sprintf("%s:ip:%s:%s", redisRateLimitNamespace, mark, clientIP)
}

func redisUserRateLimitKey(mark string, userID int) string {
	return fmt.Sprintf("%s:user:%s:%d", redisRateLimitNamespace, mark, userID)
}

func redisReplyInteger(value any) (int64, error) {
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

func redisFixedWindowTake(ctx context.Context, key string, maxRequestNum int, duration int64) (bool, int64, int64, error) {
	if common.RDB == nil {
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

	values, err := redisFixedWindowScript.Run(
		ctx,
		common.RDB,
		[]string{key},
		maxRequestNum,
		duration,
	).Slice()
	if err != nil {
		return false, 0, 0, err
	}
	if len(values) != 3 {
		return false, 0, 0, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}

	allowedValue, err := redisReplyInteger(values[0])
	if err != nil {
		return false, 0, 0, err
	}
	count, err := redisReplyInteger(values[1])
	if err != nil {
		return false, 0, 0, err
	}
	ttlSeconds, err := redisReplyInteger(values[2])
	if err != nil {
		return false, 0, 0, err
	}

	return allowedValue == 1, count, ttlSeconds, nil
}

func redisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, mark string) {
	allowed, _, ttlSeconds, err := redisFixedWindowTake(
		c.Request.Context(),
		redisIPRateLimitKey(mark, c.ClientIP()),
		maxRequestNum,
		duration,
	)
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("rate limit check failed (mark=%s): %v", mark, err))
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if !allowed {
		writeRateLimited(c, ttlSeconds)
	}
}

func memoryRateLimiterWith(limiter *common.InMemoryRateLimiter, c *gin.Context, maxRequestNum int, duration int64, mark string) {
	key := mark + c.ClientIP()
	if !limiter.Request(key, maxRequestNum, duration) {
		writeRateLimited(c, duration)
		return
	}
}

// writeRateLimited rejects the request with 429 and a Retry-After hint so
// clients can back off instead of treating the rejection as a fatal error.
// The in-memory limiter cannot report the remaining window, so callers
// without a TTL pass the full window duration as a conservative upper bound.
func writeRateLimited(c *gin.Context, retryAfterSeconds int64) {
	if retryAfterSeconds > 0 {
		c.Header("Retry-After", strconv.FormatInt(retryAfterSeconds, 10))
	}
	c.Status(http.StatusTooManyRequests)
	c.Abort()
}

func rateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	return rateLimitFactoryWith(&inMemoryRateLimiter, false, maxRequestNum, duration, mark)
}

func rateLimitFactoryWith(limiter *common.InMemoryRateLimiter, failClosed bool, maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			redisRateLimiter(c, maxRequestNum, duration, mark)
		}
	}
	// It's safe to call multi times.
	limiter.Init(common.RateLimitKeyExpirationDuration)
	if failClosed {
		limiter.SetFailClosedOnCap(true)
	}
	return func(c *gin.Context) {
		memoryRateLimiterWith(limiter, c, maxRequestNum, duration, mark)
	}
}

// GlobalWebRateLimit limits dashboard pages and other fallback paths per IP.
// Files that exist in the frontend build count against a separate static
// limiter instead, so lazy-loaded chunks and icons do not use up the page
// budget. The static limiter is disabled by default.
func GlobalWebRateLimit(frontendFS ...static.ServeFileSystem) func(c *gin.Context) {
	webLimit := defNext
	if common.GlobalWebRateLimitEnable {
		webLimit = rateLimitFactory(common.GlobalWebRateLimitNum, common.GlobalWebRateLimitDuration, "GW")
	}
	staticLimit := defNext
	if common.GlobalStaticRateLimitEnable {
		staticLimit = rateLimitFactory(common.GlobalStaticRateLimitNum, common.GlobalStaticRateLimitDuration, "GS")
	}
	var fs static.ServeFileSystem
	if len(frontendFS) > 0 {
		fs = frontendFS[0]
	}
	return func(c *gin.Context) {
		if fs != nil && fs.Exists("/", c.Request.URL.Path) {
			staticLimit(c)
			return
		}
		webLimit(c)
	}
}

func GlobalAPIRateLimit() func(c *gin.Context) {
	if common.GlobalApiRateLimitEnable {
		return rateLimitFactory(common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration, "GA")
	}
	return defNext
}

func CriticalRateLimit() func(c *gin.Context) {
	if common.CriticalRateLimitEnable {
		return rateLimitFactoryWith(&criticalInMemoryRateLimiter, true, common.CriticalRateLimitNum, common.CriticalRateLimitDuration, "CT")
	}
	return defNext
}

// 匿名支付回调按 IP 限流。网关回调要用 URL 里的 channelId 先查通道、再拿 merchant_key 验签，
// 查库发生在验签之前，所以这条没有凭据的入口必须自己带资源约束：「签名挡得住伪造入账」
// 挡不住「每次请求两条 SQL」——那是两个问题。
//
// 额度不套 CT：CT 是 20 次/20 分钟，按登录类入口的尝试量级定的；网关会重发回调，
// 正常回调的突发行远高于此，套上去会把合法回调打成 429。这里按合法回调的突发量级留余量，
// 同时把单 IP 的放大率封在 10 条 SQL/秒（每次回调两条）以内。
var (
	PaymentNotifyRateLimitNum            = 300
	PaymentNotifyRateLimitDuration int64 = 60
)

func PaymentNotifyRateLimit() gin.HandlerFunc {
	return rateLimitFactory(PaymentNotifyRateLimitNum, PaymentNotifyRateLimitDuration, "PN")
}

// TelegramWebhookRateLimit guards Telegram webhook deliveries with a dedicated
// high-throughput per-IP limiter (300 req/min/IP, aligned with PaymentNotifyRateLimit)
// so legitimate bot webhook bursts are not throttled by CriticalRateLimit (20/20m).
var (
	TelegramWebhookRateLimitNum            = 300
	TelegramWebhookRateLimitDuration int64 = 60
)

func TelegramWebhookRateLimit() gin.HandlerFunc {
	return rateLimitFactory(TelegramWebhookRateLimitNum, TelegramWebhookRateLimitDuration, "TGW")
}

// InternalEndpointRateLimit throttles shared-secret internal operational
// endpoints (/api/adty/internal/flush-batch, /api/adty/internal/edge/manifest)
// per client IP to hinder online token brute-forcing while leaving ample
// headroom for legitimate edge polling and maintenance flushes.
var (
	InternalEndpointRateLimitNum            = 60
	InternalEndpointRateLimitDuration int64 = 60
)

func InternalEndpointRateLimit() gin.HandlerFunc {
	return rateLimitFactoryWith(&criticalInMemoryRateLimiter, true, InternalEndpointRateLimitNum, InternalEndpointRateLimitDuration, "INT")
}

// MidjourneyImageRateLimit guards the unauthenticated signed Midjourney image
// proxy (/mj/image/:id) with both per-IP request rate limiting and bounded
// per-IP/global in-flight concurrency.
var (
	MidjourneyImageRateLimitNum            = 60
	MidjourneyImageRateLimitDuration int64 = 60
	MidjourneyImageGlobalConcurrency       = 64
	MidjourneyImageIPConcurrency           = 8
)

type midjourneyImageConcurrencyLimiter struct {
	mu     sync.Mutex
	global int
	byIP   map[string]int
}

var mjImageConcurrency = &midjourneyImageConcurrencyLimiter{
	byIP: make(map[string]int),
}

func (l *midjourneyImageConcurrencyLimiter) acquire(ip string, maxGlobal, maxPerIP int) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if (maxGlobal > 0 && l.global >= maxGlobal) || (maxPerIP > 0 && l.byIP[ip] >= maxPerIP) {
		return nil, false
	}
	l.global++
	l.byIP[ip]++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.global--
			l.byIP[ip]--
			if l.byIP[ip] <= 0 {
				delete(l.byIP, ip)
			}
		})
	}, true
}

func MidjourneyImageRateLimit() gin.HandlerFunc {
	ipRateLimit := rateLimitFactory(MidjourneyImageRateLimitNum, MidjourneyImageRateLimitDuration, "MJI")
	return func(c *gin.Context) {
		ipRateLimit(c)
		if c.IsAborted() {
			return
		}
		ip := c.ClientIP()
		if ip == "" {
			ip = "unknown"
		}
		release, ok := mjImageConcurrency.acquire(ip, MidjourneyImageGlobalConcurrency, MidjourneyImageIPConcurrency)
		if !ok {
			writeRateLimited(c, MidjourneyImageRateLimitDuration)
			return
		}
		defer release()
		c.Next()
	}
}

func UserCriticalRateLimit(scope string) func(c *gin.Context) {
	if !common.CriticalRateLimitEnable {
		return defNext
	}
	return userRateLimitFactoryWith(
		&userCriticalInMemoryRateLimiter,
		true,
		common.CriticalRateLimitNum,
		common.CriticalRateLimitDuration,
		"UC:"+scope,
	)
}

// userRateLimitFactory creates a rate limiter keyed by authenticated user ID
// instead of client IP, making it resistant to proxy rotation attacks.
// Must be used AFTER authentication middleware (UserAuth).
func userRateLimitFactory(maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	return userRateLimitFactoryWith(&inMemoryRateLimiter, false, maxRequestNum, duration, mark)
}

func userRateLimitFactoryWith(limiter *common.InMemoryRateLimiter, failClosed bool, maxRequestNum int, duration int64, mark string) func(c *gin.Context) {
	if common.RedisEnabled {
		return func(c *gin.Context) {
			userID := c.GetInt("id")
			if userID == 0 {
				c.Status(http.StatusUnauthorized)
				c.Abort()
				return
			}
			userRedisRateLimiter(c, maxRequestNum, duration, redisUserRateLimitKey(mark, userID))
		}
	}
	// It's safe to call multi times.
	limiter.Init(common.RateLimitKeyExpirationDuration)
	if failClosed {
		limiter.SetFailClosedOnCap(true)
	}
	return func(c *gin.Context) {
		userID := c.GetInt("id")
		if userID == 0 {
			c.Status(http.StatusUnauthorized)
			c.Abort()
			return
		}
		key := fmt.Sprintf("%s:user:%d", mark, userID)
		if !limiter.Request(key, maxRequestNum, duration) {
			writeRateLimited(c, duration)
			return
		}
	}
}

// userRedisRateLimiter is like redisRateLimiter but accepts a pre-built key
// (to support user-ID-based keys).
func userRedisRateLimiter(c *gin.Context, maxRequestNum int, duration int64, key string) {
	allowed, _, ttlSeconds, err := redisFixedWindowTake(c.Request.Context(), key, maxRequestNum, duration)
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("rate limit check failed (key=%s): %v", key, err))
		c.Status(http.StatusInternalServerError)
		c.Abort()
		return
	}
	if !allowed {
		writeRateLimited(c, ttlSeconds)
	}
}

// SearchRateLimit returns a per-user rate limiter for search endpoints.
// Configurable via SEARCH_RATE_LIMIT_ENABLE / SEARCH_RATE_LIMIT / SEARCH_RATE_LIMIT_DURATION.
func SearchRateLimit() func(c *gin.Context) {
	if !common.SearchRateLimitEnable {
		return defNext
	}
	return userRateLimitFactory(common.SearchRateLimitNum, common.SearchRateLimitDuration, "SR")
}
