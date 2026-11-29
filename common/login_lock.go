package common

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// 口令失败计数：凡是「拿口令换凭据」的入口都必须共用这一份，否则那个入口就是
// 绕开失败锁定与限流的密码预言机（ISS-R4-0105）。
//
// 有这个计数之后，同一个用户名在所有入口上的失败次数合在一起算：登录、团队
// 注册链接这类匿名入口都一样。多副本共享靠 Redis；没开 Redis 时退回进程内存，
// 语义是「每个进程各自计数」。

// LoginLockLimit 是同一个用户名在 LoginLockWindow 内的最大失败次数。
const LoginLockLimit = 8

// LoginLockWindow 是失败计数的滑动窗口：每次失败都从当下重新计时。
const LoginLockWindow = 15 * time.Minute

// ErrLoginLockUnavailable 表示计数存不上（配置了 Redis 却连不上）。这种情况下
// 入口必须失败关闭，不能悄悄放行。
var ErrLoginLockUnavailable = errors.New("login lock store unavailable")

type loginFailure struct {
	count int
	until time.Time
}

const (
	loginFailureSweepThreshold = 10000
	loginFailureSweepInterval  = 30 * time.Second
	maxLoginFailureEntries     = 50000
)

var (
	loginFailuresMu          sync.Mutex
	loginFailures            = map[string]loginFailure{}
	loginFailuresLockedCount int
	loginFailuresLastSweep   time.Time
)

func sweepExpiredLoginFailuresLocked(now time.Time) {
	loginFailuresLastSweep = now
	for name, stored := range loginFailures {
		if now.After(stored.until) {
			if stored.count >= LoginLockLimit {
				loginFailuresLockedCount--
			}
			delete(loginFailures, name)
		}
	}
}

func evictUnlockedLoginFailuresLocked(now time.Time, excludeKey string) {
	// If active lockouts alone already fill capacity and we swept recently,
	// short-circuit in O(1) instead of rescanning all 50k entries under mutex.
	if loginFailuresLockedCount >= maxLoginFailureEntries && now.Sub(loginFailuresLastSweep) < loginFailureSweepInterval {
		return
	}
	sweepExpiredLoginFailuresLocked(now)
	if len(loginFailures) < maxLoginFailureEntries || loginFailuresLockedCount >= len(loginFailures) {
		return
	}
	// Batch-evict unlocked entries only (preferring single-failure noise first)
	// so random-username floods never evict active lockouts or scan per request.
	targetSize := maxLoginFailureEntries - maxLoginFailureEntries/10
	if targetSize < 0 {
		targetSize = 0
	}
	for name, stored := range loginFailures {
		if len(loginFailures) <= targetSize {
			break
		}
		if stored.count == 1 && name != excludeKey {
			delete(loginFailures, name)
		}
	}
	if len(loginFailures) >= maxLoginFailureEntries {
		for name, stored := range loginFailures {
			if len(loginFailures) <= targetSize {
				break
			}
			if stored.count < LoginLockLimit && name != excludeKey {
				delete(loginFailures, name)
			}
		}
	}
}

func loginLockNameKey(username string) string {
	norm := strings.ToLower(strings.TrimSpace(username))
	if norm == "" {
		return ""
	}
	return "name:" + norm
}

func loginLockIdentifierKey(identifier string, siteID int) string {
	norm := strings.ToLower(strings.TrimSpace(identifier))
	if norm == "" {
		return ""
	}
	if strings.Contains(norm, "@") {
		if siteID < 0 {
			siteID = 0
		}
		return fmt.Sprintf("site:%d:email:%s", siteID, norm)
	}
	return "name:" + norm
}

func loginLockUserKey(userID int) string {
	if userID <= 0 {
		return ""
	}
	return fmt.Sprintf("uid:%d", userID)
}

func loginLockRedisKey(scopedKey string) string {
	return "adty:login-fail:" + scopedKey
}

func loginLockUsesRedis() bool {
	return RedisEnabled && RDB != nil
}

func loginLockedScoped(key string) bool {
	if key == "" {
		return false
	}
	if RedisEnabled && RDB == nil {
		return true
	}
	if loginLockUsesRedis() {
		ctx, cancel := redisOpContext()
		n, err := RDB.Get(ctx, loginLockRedisKey(key)).Int()
		cancel()
		if err == redis.Nil {
			return false
		}
		if err != nil {
			return true
		}
		return n >= LoginLockLimit
	}
	loginFailuresMu.Lock()
	defer loginFailuresMu.Unlock()
	now := time.Now()
	entry, ok := loginFailures[key]
	if ok {
		if now.After(entry.until) {
			if entry.count >= LoginLockLimit {
				loginFailuresLockedCount--
			}
			delete(loginFailures, key)
			return false
		}
		return entry.count >= LoginLockLimit
	}
	if len(loginFailures) >= maxLoginFailureEntries {
		evictUnlockedLoginFailuresLocked(now, key)
		if len(loginFailures) >= maxLoginFailureEntries {
			// Saturated by active lockouts: fail closed before password verification.
			return true
		}
	}
	return false
}

// recordLoginFailureScript atomically increments the Redis failure counter and
// refreshes the sliding lockout window TTL on every failed attempt, matching
// the in-memory sliding window semantics and preventing permanent lockouts from
// keys without a TTL.
var recordLoginFailureScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
return count
`)

func recordLoginFailureScoped(key string) error {
	if key == "" {
		return nil
	}
	if RedisEnabled && RDB == nil {
		return ErrLoginLockUnavailable
	}
	if loginLockUsesRedis() {
		ctx, cancel := redisOpContext()
		defer cancel()
		redisKey := loginLockRedisKey(key)
		ttlSeconds := max(int64(1), int64(LoginLockWindow/time.Second))
		if err := recordLoginFailureScript.Run(ctx, RDB, []string{redisKey}, ttlSeconds).Err(); err != nil {
			return err
		}
		return nil
	}
	loginFailuresMu.Lock()
	defer loginFailuresMu.Unlock()
	now := time.Now()
	entry, exists := loginFailures[key]
	wasLocked := exists && entry.count >= LoginLockLimit
	if exists && now.After(entry.until) {
		if wasLocked {
			loginFailuresLockedCount--
			wasLocked = false
		}
		delete(loginFailures, key)
		entry = loginFailure{}
		exists = false
	}
	if !exists && len(loginFailures) >= maxLoginFailureEntries {
		evictUnlockedLoginFailuresLocked(now, key)
		if len(loginFailures) >= maxLoginFailureEntries {
			return ErrLoginLockUnavailable
		}
	}
	entry.count++
	entry.until = now.Add(LoginLockWindow)
	if !wasLocked && entry.count >= LoginLockLimit {
		loginFailuresLockedCount++
	}
	loginFailures[key] = entry
	if len(loginFailures) > loginFailureSweepThreshold && now.Sub(loginFailuresLastSweep) >= loginFailureSweepInterval {
		sweepExpiredLoginFailuresLocked(now)
	}
	return nil
}

func clearLoginFailuresScoped(key string) {
	if key == "" {
		return
	}
	if loginLockUsesRedis() {
		ctx, cancel := redisOpContext()
		_ = RDB.Del(ctx, loginLockRedisKey(key)).Err()
		cancel()
	}
	loginFailuresMu.Lock()
	if stored, ok := loginFailures[key]; ok {
		if stored.count >= LoginLockLimit {
			loginFailuresLockedCount--
		}
		delete(loginFailures, key)
	}
	loginFailuresMu.Unlock()
}

// LoginLocked reports whether this user-supplied username/email has used up its password attempts.
// 配了 Redis 却连不上时失败关闭：宁可拦下入口，也不能让猜口令无限次。
func LoginLocked(username string) bool {
	return loginLockedScoped(loginLockNameKey(username))
}

// LoginLockedUser reports whether this account ID has used up its password attempts.
func LoginLockedUser(userID int) bool {
	return loginLockedScoped(loginLockUserKey(userID))
}

// RecordLoginFailure 记一次口令猜错（按用户输入的登录标识隔离命名空间）。
func RecordLoginFailure(username string) error {
	return recordLoginFailureScoped(loginLockNameKey(username))
}

// RecordLoginFailureUser 记一次口令猜错（按内部账号 ID 隔离命名空间）。
func RecordLoginFailureUser(userID int) error {
	return recordLoginFailureScoped(loginLockUserKey(userID))
}

// ClearLoginFailures 在一个口令验证成功之后清掉这个用户名的失败计数。
func ClearLoginFailures(username string) {
	clearLoginFailuresScoped(loginLockNameKey(username))
}

// ClearLoginFailuresUser 在一个口令验证成功之后清掉该账号 ID 的失败计数。
func ClearLoginFailuresUser(userID int) {
	clearLoginFailuresScoped(loginLockUserKey(userID))
}

// LoginLockedForSite reports whether this login identifier has exhausted its
// password attempts. Email identifiers are scoped by siteID (DEC-022 / A.15)
// while globally unique usernames use the username namespace.
func LoginLockedForSite(identifier string, siteID int) bool {
	return loginLockedScoped(loginLockIdentifierKey(identifier, siteID))
}

// RecordLoginFailureForSite records one failed password attempt for identifier,
// scoping email-shaped identifiers by siteID so cross-site accounts cannot bleed lockout.
func RecordLoginFailureForSite(identifier string, siteID int) error {
	return recordLoginFailureScoped(loginLockIdentifierKey(identifier, siteID))
}

// ClearLoginFailuresForSite clears failed password attempts for identifier on siteID.
func ClearLoginFailuresForSite(identifier string, siteID int) {
	clearLoginFailuresScoped(loginLockIdentifierKey(identifier, siteID))
}

// ClearAccountLoginFailures clears all password lockout counters associated with
// one account (user ID, username, and site-scoped email).
func ClearAccountLoginFailures(userID int, username, email string, siteID int) {
	if userID > 0 {
		ClearLoginFailuresUser(userID)
	}
	if strings.TrimSpace(username) != "" {
		ClearLoginFailures(username)
	}
	if strings.TrimSpace(email) != "" {
		ClearLoginFailuresForSite(email, siteID)
	}
}

// ResetLoginFailuresForTest 清空进程内的失败计数（测试用，等价于换一个进程）。
func ResetLoginFailuresForTest() {
	loginFailuresMu.Lock()
	defer loginFailuresMu.Unlock()
	loginFailures = map[string]loginFailure{}
	loginFailuresLockedCount = 0
	loginFailuresLastSweep = time.Time{}
}
