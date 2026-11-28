package middleware

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/adtylimit"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// AdtyKeyRateLimit enforces per-key request (RPM), token (TPM), and concurrency
// caps when configured. A key with no row is not extra-limited. This does not
// replace the user limit. When midjourney is true, 429 and 503 responses use
// the Midjourney error shape.
func AdtyKeyRateLimit(midjourney ...bool) gin.HandlerFunc {
	isMJ := len(midjourney) > 0 && midjourney[0]
	return func(c *gin.Context) {
		tokenID := c.GetInt("token_id")
		if tokenID <= 0 {
			c.Next()
			return
		}
		limit, err := model.GetAdtyKeyLimits(tokenID)
		if err != nil {
			common.SysError(common.LogText("adty key limit config unavailable token=%d: %s", tokenID, err.Error()))
			adtyAbortUnavailable(c, isMJ)
			return
		}
		if limit.PerMinute <= 0 && limit.TPM <= 0 && limit.Concurrency <= 0 {
			c.Next()
			return
		}
		reqCtx := context.Background()
		if c.Request != nil {
			reqCtx = c.Request.Context()
		}
		now := adtyCurrentTime()
		if limit.TPM > 0 {
			allowed, err := adtyKeyTPMAllowWithContext(reqCtx, tokenID, limit.TPM, now)
			if err != nil {
				common.SysError(common.LogText("adty key tpm limit store unavailable token=%d: %s", tokenID, err.Error()))
				adtyAbortUnavailable(c, isMJ)
				return
			}
			if !allowed {
				adtyRejectLimited(c, adtylimit.ReasonTPM, now, isMJ)
				return
			}
		}
		var release func()
		if limit.Concurrency > 0 {
			var allowed bool
			release, allowed, err = adtyKeyConcurrencyAcquire(c, tokenID, limit.Concurrency, now)
			if err != nil {
				common.SysError(common.LogText("adty key concurrency limit store unavailable token=%d: %s", tokenID, err.Error()))
				adtyAbortUnavailable(c, isMJ)
				return
			}
			if !allowed {
				adtyRejectLimited(c, adtylimit.ReasonConcurrency, now, isMJ)
				return
			}
		}
		if release != nil {
			defer release()
		}
		if limit.PerMinute > 0 {
			allowed, err := adtyKeyRateAllowWithContext(reqCtx, tokenID, limit.PerMinute, now)
			if err != nil {
				common.SysError(common.LogText("adty key limit store unavailable token=%d: %s", tokenID, err.Error()))
				adtyAbortUnavailable(c, isMJ)
				return
			}
			if !allowed {
				adtyRejectLimited(c, adtylimit.ReasonRPM, now, isMJ)
				return
			}
		}
		c.Next()
		if !c.GetBool("adty_key_tpm_recorded") {
			if usedTokens := extractContextKeyTokens(c); usedTokens > 0 {
				_ = RecordAdtyKeyTPM(tokenID, usedTokens, now)
			}
		}
	}
}

func extractContextKeyTokens(c *gin.Context) int {
	if c == nil {
		return 0
	}
	if total := c.GetInt("adty_key_tokens"); total > 0 {
		return total
	}
	if total := c.GetInt("total_tokens"); total > 0 {
		return total
	}
	prompt := c.GetInt("prompt_tokens")
	completion := c.GetInt("completion_tokens")
	if prompt+completion > 0 {
		return prompt + completion
	}
	return 0
}

// adtyKeyRateBucket is one key's counter inside a single minute window. The minute is
// stored next to the count so an expired window can be dropped instead of kept forever.
type adtyKeyRateBucket struct {
	minute int64
	count  int
}

const (
	adtyKeyRateTTLSeconds    = 120
	adtyKeyLimitRedisTimeout = 2 * time.Second
)

var (
	adtyKeyRateMemory            = map[int]adtyKeyRateBucket{}
	adtyKeyRateMemorySwept int64 = -1
	adtyKeyRateMemoryMu    sync.Mutex

	adtyKeyTPMMemory            = map[int]adtyKeyRateBucket{}
	adtyKeyTPMMemorySwept int64 = -1
	adtyKeyTPMMemoryMu    sync.Mutex

	adtyKeyConcurrencySeq atomic.Uint64

	adtyKeyRateTTLArg      any = adtyKeyRateTTLSeconds
	adtyKeyRateIncrWithTTL     = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if redis.call('TTL', KEYS[1]) < 0 then
  local res = redis.pcall('EXPIRE', KEYS[1], ARGV[1])
  if type(res) == 'table' and res.err ~= nil then
    redis.pcall('DEL', KEYS[1])
    return res
  end
  if res ~= 1 or redis.call('TTL', KEYS[1]) <= 0 then
    redis.pcall('DEL', KEYS[1])
    return redis.error_reply('ERR failed to set key rate limit ttl')
  end
end
return count`)
	adtyKeyTPMIncrByWithTTL = redis.NewScript(`
local count = redis.call('INCRBY', KEYS[1], ARGV[1])
if redis.call('TTL', KEYS[1]) < 0 then
  local res = redis.pcall('EXPIRE', KEYS[1], ARGV[2])
  if type(res) == 'table' and res.err ~= nil then
    redis.pcall('DEL', KEYS[1])
    return res
  end
  if res ~= 1 or redis.call('TTL', KEYS[1]) <= 0 then
    redis.pcall('DEL', KEYS[1])
    return redis.error_reply('ERR failed to set key tpm ttl')
  end
end
return count`)
)

func adtyKeyRateRedisKey(tokenID int, now time.Time) string {
	return fmt.Sprintf("ADTY:KEYRPM:%d:%d", tokenID, now.Unix()/60)
}

func adtyKeyTPMRedisKey(tokenID int, now time.Time) string {
	return fmt.Sprintf("ADTY:KEYTPM:%d:%d", tokenID, now.Unix()/60)
}

func adtyKeyRateAllow(tokenID, perMinute int, now time.Time) (bool, error) {
	return adtyKeyRateAllowWithContext(context.Background(), tokenID, perMinute, now)
}

func adtyKeyRateAllowWithContext(parentCtx context.Context, tokenID, perMinute int, now time.Time) (bool, error) {
	if common.RedisEnabled {
		if common.RDB == nil {
			return false, errAdtyLimitStoreUnavailable
		}
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(parentCtx, adtyKeyLimitRedisTimeout)
		defer cancel()
		key := adtyKeyRateRedisKey(tokenID, now)
		count, err := adtyKeyRateIncrWithTTL.Run(ctx, common.RDB, []string{key}, adtyKeyRateTTLArg).Int64()
		if err != nil {
			lowerErr := strings.ToLower(err.Error())
			if strings.Contains(lowerErr, "noperm") && strings.Contains(lowerErr, "eval") {
				return adtyKeyRateAllowFallback(ctx, key, perMinute)
			}
			return false, err
		}
		return count <= int64(perMinute), nil
	}
	minute := now.Unix() / 60
	adtyKeyRateMemoryMu.Lock()
	defer adtyKeyRateMemoryMu.Unlock()
	// The Redis branch gives every per-minute bucket a two-minute TTL. The memory branch
	// has to expire the same way, otherwise it keeps one bucket per key per minute for the
	// life of the process. Sweeping only when the minute changes keeps that to one pass per
	// minute, and the map then holds at most two windows instead of every window ever seen.
	if minute != adtyKeyRateMemorySwept {
		adtyKeyRateMemorySwept = minute
		for id, bucket := range adtyKeyRateMemory {
			if bucket.minute < minute-1 {
				delete(adtyKeyRateMemory, id)
			}
		}
	}
	bucket := adtyKeyRateMemory[tokenID]
	if bucket.minute != minute {
		bucket = adtyKeyRateBucket{minute: minute}
	}
	bucket.count++
	adtyKeyRateMemory[tokenID] = bucket
	return bucket.count <= perMinute, nil
}

func adtyKeyRateAllowFallback(ctx context.Context, key string, perMinute int) (bool, error) {
	count, err := common.RDB.Incr(ctx, key).Result()
	if err != nil {
		return false, err
	}
	ttl, err := common.RDB.TTL(ctx, key).Result()
	if err != nil {
		_ = common.RDB.Del(ctx, key).Err()
		return false, err
	}
	if ttl <= 0 {
		ok, expErr := common.RDB.Expire(ctx, key, adtyKeyRateTTLSeconds*time.Second).Result()
		if expErr != nil {
			_ = common.RDB.Del(ctx, key).Err()
			return false, expErr
		}
		if !ok {
			_ = common.RDB.Del(ctx, key).Err()
			return false, errors.New("failed to set key rate limit ttl")
		}
	}
	return count <= int64(perMinute), nil
}

func adtyKeyTPMRecordFallback(ctx context.Context, key string, tokens int64) error {
	if _, err := common.RDB.IncrBy(ctx, key, tokens).Result(); err != nil {
		return err
	}
	ttl, err := common.RDB.TTL(ctx, key).Result()
	if err != nil {
		_ = common.RDB.Del(ctx, key).Err()
		return err
	}
	if ttl <= 0 {
		ok, expErr := common.RDB.Expire(ctx, key, adtyKeyRateTTLSeconds*time.Second).Result()
		if expErr != nil {
			_ = common.RDB.Del(ctx, key).Err()
			return expErr
		}
		if !ok {
			_ = common.RDB.Del(ctx, key).Err()
			return errors.New("failed to set key tpm ttl")
		}
	}
	return nil
}

// RecordAdtyKeyTPM adds consumed tokens to the per-key minute bucket.
func RecordAdtyKeyTPM(tokenID, tokens int, nowOpt ...time.Time) error {
	if tokenID <= 0 || tokens <= 0 {
		return nil
	}
	now := adtyCurrentTime()
	if len(nowOpt) > 0 {
		now = nowOpt[0]
	}
	if common.RedisEnabled {
		if common.RDB == nil {
			return errAdtyLimitStoreUnavailable
		}
		ctx, cancel := context.WithTimeout(context.Background(), adtyKeyLimitRedisTimeout)
		defer cancel()
		key := adtyKeyTPMRedisKey(tokenID, now)
		if _, err := adtyKeyTPMIncrByWithTTL.Run(ctx, common.RDB, []string{key}, int64(tokens), adtyKeyRateTTLArg).Int64(); err != nil {
			lowerErr := strings.ToLower(err.Error())
			if strings.Contains(lowerErr, "noperm") && strings.Contains(lowerErr, "eval") {
				return adtyKeyTPMRecordFallback(ctx, key, int64(tokens))
			}
			return err
		}
		return nil
	}
	minute := now.Unix() / 60
	adtyKeyTPMMemoryMu.Lock()
	defer adtyKeyTPMMemoryMu.Unlock()
	if minute != adtyKeyTPMMemorySwept {
		adtyKeyTPMMemorySwept = minute
		for id, bucket := range adtyKeyTPMMemory {
			if bucket.minute < minute-1 {
				delete(adtyKeyTPMMemory, id)
			}
		}
	}
	bucket := adtyKeyTPMMemory[tokenID]
	if bucket.minute != minute {
		bucket = adtyKeyRateBucket{minute: minute}
	}
	bucket.count += tokens
	adtyKeyTPMMemory[tokenID] = bucket
	return nil
}

var (
	adtyKeyTPMLogsReadyDB atomic.Pointer[gorm.DB]
	adtyKeyTPMLogFlight   singleflight.Group
)

func adtyKeyTPMAllow(tokenID, tpmLimit int, now time.Time) (bool, error) {
	return adtyKeyTPMAllowWithContext(context.Background(), tokenID, tpmLimit, now)
}

func adtyKeyTPMAllowWithContext(parentCtx context.Context, tokenID, tpmLimit int, now time.Time) (bool, error) {
	var used int64
	if common.RedisEnabled {
		if common.RDB == nil {
			return false, errAdtyLimitStoreUnavailable
		}
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(parentCtx, adtyKeyLimitRedisTimeout)
		defer cancel()
		key := adtyKeyTPMRedisKey(tokenID, now)
		raw, err := common.RDB.Get(ctx, key).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return false, err
		}
		if errors.Is(err, redis.Nil) {
			logUsed, logErr := adtyKeyTPMLogTokens(tokenID, now)
			if logErr != nil {
				return false, logErr
			}
			used = logUsed
			_ = common.RDB.SetNX(ctx, key, logUsed, adtyKeyRateTTLSeconds*time.Second).Err()
		} else if raw != "" {
			parsed, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil {
				return false, parseErr
			}
			used = parsed
		}
	} else {
		minute := now.Unix() / 60
		cacheHit := false
		adtyKeyTPMMemoryMu.Lock()
		if minute != adtyKeyTPMMemorySwept {
			adtyKeyTPMMemorySwept = minute
			for id, bucket := range adtyKeyTPMMemory {
				if bucket.minute < minute-1 {
					delete(adtyKeyTPMMemory, id)
				}
			}
		}
		if bucket, ok := adtyKeyTPMMemory[tokenID]; ok && bucket.minute == minute {
			used = int64(bucket.count)
			cacheHit = true
		}
		adtyKeyTPMMemoryMu.Unlock()
		if !cacheHit {
			logUsed, logErr := adtyKeyTPMLogTokens(tokenID, now)
			if logErr != nil {
				return false, logErr
			}
			used = logUsed
			adtyKeyTPMMemoryMu.Lock()
			bucket, ok := adtyKeyTPMMemory[tokenID]
			if !ok || bucket.minute != minute {
				adtyKeyTPMMemory[tokenID] = adtyKeyRateBucket{minute: minute, count: int(logUsed)}
			} else if int64(bucket.count) > used {
				used = int64(bucket.count)
			}
			adtyKeyTPMMemoryMu.Unlock()
		}
	}
	return used < int64(tpmLimit), nil
}

func adtyKeyTPMLogTokens(tokenID int, now time.Time) (int64, error) {
	logDB := model.LOG_DB
	if !common.GetLogConsumeEnabled() || logDB == nil {
		return 0, nil
	}
	minuteStart := (now.Unix() / 60) * 60
	flightKey := fmt.Sprintf("%p:%d:%d", logDB, tokenID, minuteStart)
	v, err, _ := adtyKeyTPMLogFlight.Do(flightKey, func() (any, error) {
		if adtyKeyTPMLogsReadyDB.Load() != logDB {
			hasLogsTable, tblErr := model.AdtyTableExists(logDB, "logs")
			if tblErr != nil {
				return int64(0), tblErr
			}
			if !hasLogsTable {
				return int64(0), nil
			}
			adtyKeyTPMLogsReadyDB.Store(logDB)
		}
		var sum int64
		if qErr := logDB.Table("logs").
			Select("COALESCE(SUM(prompt_tokens + completion_tokens), 0)").
			Where("token_id = ? AND created_at >= ? AND created_at < ?", tokenID, minuteStart, minuteStart+60).
			Scan(&sum).Error; qErr != nil {
			return int64(0), qErr
		}
		return sum, nil
	})
	if err != nil {
		return 0, err
	}
	return v.(int64), nil
}

func init() {
	model.AdtyOnConsumeKeyTokens = func(tokenID int, tokens int) {
		if tokenID > 0 && tokens > 0 {
			_ = RecordAdtyKeyTPM(tokenID, tokens, time.Now())
		}
	}
}

func adtyKeyConcurrencyAcquire(c *gin.Context, tokenID, maxConcurrency int, now time.Time) (func(), bool, error) {
	store, err := adtyStore()
	if err != nil {
		return nil, false, err
	}
	seq := adtyKeyConcurrencySeq.Add(1)
	reqID := ""
	if c != nil {
		reqID = c.GetString(common.RequestIdKey)
	}
	member := fmt.Sprintf("%s:%d", reqID, seq)
	release, reason, err := adtylimit.CheckKey(store, tokenID, adtylimit.Limits{Concurrency: maxConcurrency}, member, now)
	if err != nil {
		return nil, false, err
	}
	if reason != adtylimit.ReasonNone {
		return nil, false, nil
	}
	return release, true, nil
}
