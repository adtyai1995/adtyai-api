package common

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrVerificationStoreUnavailable means a code cannot be stored, so it must not be sent.
var ErrVerificationStoreUnavailable = errors.New("verification code store unavailable")

type verificationValue struct {
	code     string
	time     time.Time
	failures int
}

const (
	EmailVerificationPurpose = "v"
	PasswordResetPurpose     = "r"
	AccountDeletionPurpose   = "adty_account_delete"
	SecurityStepUpPurpose    = "adty_security_stepup"
	PartnerApplyEmailPurpose = "adty_partner_apply"
)

// VerificationStatus is the outcome of checking a stored email verification code.
type VerificationStatus int

const (
	VerificationOK VerificationStatus = iota
	VerificationInvalid
	VerificationLocked
)

const (
	defaultVerificationCodeLength = 32
	maxVerificationCodeLength     = 128

	// MaxFailAttempts caps consecutive failed verification guesses per email
	// challenge (invalidating the challenge on reach) and per 2FA TOTP/backup
	// lockout window (DEC-045 / 10.2 #7, decoupled from IP/QPS rate limiting).
	MaxFailAttempts = 5
	// LockoutDuration is the 2FA TOTP temporary lockout duration in seconds.
	LockoutDuration = 300
)

var verificationMutex sync.Mutex
var verificationMap map[string]verificationValue
var verificationMapMaxSize = 1024
var verificationMapHardLimit = 50000
var verificationSweepInterval = 30 * time.Second
var verificationLastSweep time.Time
var VerificationValidMinutes = 10

func GenerateVerificationCode(length int) string {
	if length <= 0 {
		length = defaultVerificationCodeLength
	} else if length > maxVerificationCodeLength {
		length = maxVerificationCodeLength
	}
	numBytes := (length + 1) / 2
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("failed to generate verification code: %w", err))
	}
	return hex.EncodeToString(buf)[:length]
}

func verificationMemoryKey(purpose, key string) string {
	return purpose + "\x00" + key
}

func verificationRedisKey(purpose, key string) string {
	return "adty:verify:" + purpose + ":" + key
}

func verificationStoreShared() bool {
	return RedisEnabled && RDB != nil
}

// VerificationStoreReady reports whether a code can be stored. Redis enabled
// without a client must not fall back to process memory.
func VerificationStoreReady() error {
	if RedisEnabled && RDB == nil {
		return ErrVerificationStoreUnavailable
	}
	return nil
}

func formatVerificationPayload(issued time.Time, code string, failures int) string {
	return issued.UTC().Format(time.RFC3339Nano) + "\n" + code + "\n" + strconv.Itoa(failures)
}

func RegisterVerificationCodeWithKey(key string, code string, purpose string) error {
	if err := VerificationStoreReady(); err != nil {
		return err
	}
	issued := time.Now()
	if verificationStoreShared() {
		payload := formatVerificationPayload(issued, code, 0)
		ctx, cancel := redisOpContext()
		err := RDB.Set(ctx, verificationRedisKey(purpose, key), payload, time.Duration(VerificationValidMinutes)*time.Minute).Err()
		cancel()
		if err != nil {
			SysError(LogText("verification code store failed: %s", err.Error()))
			return ErrVerificationStoreUnavailable
		}
		return nil
	}
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	memKey := verificationMemoryKey(purpose, key)
	if _, exists := verificationMap[memKey]; !exists && len(verificationMap) >= verificationMapHardLimit {
		evictVerificationEntriesLocked(issued)
	}
	verificationMap[memKey] = verificationValue{
		code: code,
		time: issued,
	}
	if len(verificationMap) > verificationMapMaxSize && issued.Sub(verificationLastSweep) >= verificationSweepInterval {
		removeExpiredPairsAt(issued)
	}
	return nil
}

func VerifyCodeWithKey(key string, code string, purpose string) bool {
	return VerifyCodeWithKeyStatus(key, code, purpose) == VerificationOK
}

// VerifyCodeWithKeyStatus checks a stored code without consuming it on success.
// Wrong guesses and a locked code still increment or honor the attempt limit.
func VerifyCodeWithKeyStatus(key string, code string, purpose string) VerificationStatus {
	_, status := checkVerificationCode(key, code, purpose, false)
	return status
}

// ConsumeVerificationCodeWithKey 核对并立刻删掉验证码。同一个码只有一次能成功。
// 返回的签发时间用于失败时按原有效期放回去。
func ConsumeVerificationCodeWithKey(key string, code string, purpose string) (time.Time, bool) {
	issued, status := ConsumeVerificationCodeWithKeyStatus(key, code, purpose)
	return issued, status == VerificationOK
}

// ConsumeVerificationCodeWithKeyStatus is the status-aware form of
// ConsumeVerificationCodeWithKey. A locked code is not consumed as success.
func ConsumeVerificationCodeWithKeyStatus(key string, code string, purpose string) (time.Time, VerificationStatus) {
	return checkVerificationCode(key, code, purpose, true)
}

func checkVerificationCode(key, code, purpose string, consume bool) (time.Time, VerificationStatus) {
	if RedisEnabled && RDB == nil {
		SysError(LogText("verification code check failed: %s", ErrVerificationStoreUnavailable.Error()))
		return time.Time{}, VerificationInvalid
	}
	if verificationStoreShared() {
		return consumeSharedVerification(key, code, purpose, consume)
	}
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	return checkMemoryVerification(key, code, purpose, time.Now(), consume)
}

func checkMemoryVerification(key, code, purpose string, now time.Time, consume bool) (time.Time, VerificationStatus) {
	memKey := verificationMemoryKey(purpose, key)
	value, okay := verificationMap[memKey]
	if !okay {
		return time.Time{}, VerificationInvalid
	}
	if int(now.Sub(value.time).Seconds()) >= VerificationValidMinutes*60 {
		delete(verificationMap, memKey)
		return time.Time{}, VerificationInvalid
	}
	if value.failures >= MaxFailAttempts {
		delete(verificationMap, memKey)
		return time.Time{}, VerificationLocked
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(value.code)) != 1 {
		value.failures++
		if value.failures >= MaxFailAttempts {
			delete(verificationMap, memKey)
			return time.Time{}, VerificationLocked
		}
		verificationMap[memKey] = value
		return time.Time{}, VerificationInvalid
	}
	if consume {
		delete(verificationMap, memKey)
	}
	return value.time, VerificationOK
}

// consumeSharedVerificationScript atomically checks, counts failed guesses,
// deletes/invalidates the challenge once maxAttempts is reached, and optionally
// consumes a matching code using EVALSHA with automatic NOSCRIPT reload.
// ARGV: [code, maxAttempts, consumeFlag].
var consumeSharedVerificationScript = redis.NewScript(`
local payload = redis.call('GET', KEYS[1])
if not payload or payload == '' then
  return 'missing'
end
local sep = string.find(payload, '\n', 1, true)
if not sep then
  return 'invalid'
end
local issued = string.sub(payload, 1, sep - 1)
local rest = string.sub(payload, sep + 1)
local sep2 = string.find(rest, '\n', 1, true)
local stored = rest
local attempts = 0
if sep2 then
  stored = string.sub(rest, 1, sep2 - 1)
  attempts = tonumber(string.sub(rest, sep2 + 1)) or 0
end
local maxAttempts = tonumber(ARGV[2]) or 5
if attempts >= maxAttempts then
  redis.call('DEL', KEYS[1])
  return 'locked'
end
local function codes_match(left, right)
  if type(left) ~= 'string' or type(right) ~= 'string' then
    return false
  end
  local leftLen = #left
  local rightLen = #right
  local diff = 0
  if leftLen ~= rightLen then
    diff = 1
  end
  local limit = leftLen
  if rightLen > limit then
    limit = rightLen
  end
  for i = 1, limit do
    local leftByte = 0
    local rightByte = 0
    if i <= leftLen then
      leftByte = string.byte(left, i)
    end
    if i <= rightLen then
      rightByte = string.byte(right, i)
    end
    if leftByte ~= rightByte then
      diff = 1
    end
  end
  return diff == 0
end
if codes_match(stored, ARGV[1]) then
  if ARGV[3] == '1' then
    redis.call('DEL', KEYS[1])
  end
  return 'ok\n' .. issued
end
attempts = attempts + 1
if attempts >= maxAttempts then
  redis.call('DEL', KEYS[1])
  return 'locked'
end
local newPayload = issued .. '\n' .. stored .. '\n' .. tostring(attempts)
local ttl = redis.call('PTTL', KEYS[1])
if ttl > 0 then
  redis.call('SET', KEYS[1], newPayload, 'PX', ttl)
elseif ttl == -1 then
  redis.call('SET', KEYS[1], newPayload)
end
return 'mismatch'
`)

func consumeSharedVerification(key, code, purpose string, deleteKey bool) (time.Time, VerificationStatus) {
	redisKey := verificationRedisKey(purpose, key)
	consumeFlag := 0
	if deleteKey {
		consumeFlag = 1
	}
	ctx, cancel := redisOpContext()
	raw, err := consumeSharedVerificationScript.Run(ctx, RDB, []string{redisKey}, code, MaxFailAttempts, consumeFlag).Result()
	cancel()
	if err != nil {
		SysError(LogText("verification code check failed: %s", err.Error()))
		return time.Time{}, VerificationInvalid
	}
	payload, _ := raw.(string)
	switch {
	case payload == "locked":
		return time.Time{}, VerificationLocked
	case strings.HasPrefix(payload, "ok\n"):
		issued, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(payload, "ok\n"))
		if err != nil {
			return time.Time{}, VerificationInvalid
		}
		return issued, VerificationOK
	default:
		return time.Time{}, VerificationInvalid
	}
}

// RestoreVerificationCodeWithKey 在消费之后的写入失败时把原码放回去。
// 期间已经发了新码，或原码已经过期，就不再放回。
func RestoreVerificationCodeWithKey(key string, code string, purpose string, issued time.Time) {
	if verificationStoreShared() {
		if code == "" || issued.IsZero() || int(time.Since(issued).Seconds()) >= VerificationValidMinutes*60 {
			return
		}
		payload := formatVerificationPayload(issued, code, 0)
		ttl := time.Duration(VerificationValidMinutes)*time.Minute - time.Since(issued)
		if ttl <= 0 {
			return
		}
		ctx, cancel := redisOpContext()
		err := RDB.SetNX(ctx, verificationRedisKey(purpose, key), payload, ttl).Err()
		cancel()
		if err != nil {
			SysError(LogText("verification code restore failed: %s", err.Error()))
		}
		return
	}
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	if code == "" || issued.IsZero() {
		return
	}
	memKey := verificationMemoryKey(purpose, key)
	if _, exists := verificationMap[memKey]; exists {
		return
	}
	now := time.Now()
	if int(now.Sub(issued).Seconds()) >= VerificationValidMinutes*60 {
		return
	}
	if len(verificationMap) >= verificationMapHardLimit {
		evictVerificationEntriesLocked(now)
	}
	verificationMap[memKey] = verificationValue{code: code, time: issued}
}

// no lock inside, so the caller must lock the verificationMap before calling!
func removeExpiredPairs() {
	removeExpiredPairsAt(time.Now())
}

func removeExpiredPairsAt(now time.Time) {
	verificationLastSweep = now
	for key, val := range verificationMap {
		if int(now.Sub(val.time).Seconds()) >= VerificationValidMinutes*60 {
			delete(verificationMap, key)
		}
	}
}

func evictVerificationEntriesLocked(now time.Time) {
	removeExpiredPairsAt(now)
	for len(verificationMap) >= verificationMapHardLimit {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, v := range verificationMap {
			if first || v.time.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.time
				first = false
			}
		}
		if first {
			break
		}
		delete(verificationMap, oldestKey)
	}
}

func init() {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	verificationMap = make(map[string]verificationValue)
}
