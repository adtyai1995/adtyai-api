package model

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const userAuthVersionTTLSeconds = 30 * 24 * 3600

// User auth cache fencing uses three Redis keys per user: the cached user
// hash, a short-lived pending fence published before a restrictive database
// transaction, and a monotonic committed version floor published after
// commit. Cache writes below either floor are rejected, readers below the
// effective floor fall back to the database, and the pending fence outlives
// every user-hash TTL so a rolled-back transaction heals without allowing a
// stale snapshot to re-authorize the user.

var ErrUserAuthCachePending = errors.New("user authentication state update is pending")

var ErrUserAuthVersionConflict = errors.New("user authentication version update conflicted")

// Fence and version keys use the user cache key as their hash tag so the
// cache fill script and the floor MGET stay in one slot on sharded Redis.
func getUserAuthFenceKey(userId int) string {
	return fmt.Sprintf("auth:user:fence:{%s}", getUserCacheKey(userId))
}

func getUserAuthVersionKey(userId int) string {
	return fmt.Sprintf("auth:user:version:{%s}", getUserCacheKey(userId))
}

// A pending fence only covers the interval between publishing the next
// version and the surrounding database transaction reaching a decision. Its
// TTL must outlive every user hash that could have been populated before the
// fence, while still allowing an automatically rolled-back transaction to
// recover without an operator repairing Redis.
func userAuthFenceTTLSeconds() int {
	cacheTTL := userCacheTTLSeconds()
	extra := max(cacheTTL, 60)
	return cacheTTL + extra
}

func writeUserCache(user *UserBase, includeQuota bool) error {
	if user == nil || user.Id <= 0 || !common.RedisEnabled {
		return nil
	}
	if common.RDB == nil {
		return errors.New("redis is not ready")
	}
	user.CacheSchema = userCacheSchemaVersion
	if user.AuthVersion <= 0 {
		return fmt.Errorf("invalid user auth version")
	}
	includeQuotaArg := "0"
	if includeQuota {
		includeQuotaArg = "1"
	}
	ttl := userCacheTTLSeconds()
	user.CacheExpiresAt = time.Now().Add(time.Duration(ttl) * time.Second).UnixMilli()
	mac, err := user.cacheMAC()
	if err != nil {
		return err
	}
	const script = `
local incoming = tonumber(ARGV[1])
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
local committed = tonumber(redis.call('GET', KEYS[3]) or '0')
local current = tonumber(redis.call('HGET', KEYS[1], 'AuthVersion') or '0')
if pending > incoming or committed > incoming or current > incoming then
  return 0
end
if committed < incoming then
  redis.call('SET', KEYS[3], ARGV[1], 'EX', ARGV[17])
elseif committed > 0 then
  redis.call('EXPIRE', KEYS[3], ARGV[17])
end
if pending > 0 and pending <= incoming then
  redis.call('DEL', KEYS[2])
end
if ARGV[10] == '0' and redis.call('EXISTS', KEYS[1]) == 0 then
  return 1
end
redis.call('HSET', KEYS[1],
  'Id', ARGV[2], 'Group', ARGV[3], 'Email', ARGV[4],
  'Status', ARGV[5], 'Role', ARGV[6], 'Username', ARGV[7],
  'Setting', ARGV[8], 'AuthVersion', ARGV[1], 'CacheSchema', ARGV[9],
  'SiteId', ARGV[13], 'StaffSiteId', ARGV[14],
  'CacheExpiresAt', ARGV[15], 'CacheMAC', ARGV[16],
  'MustChangePassword', ARGV[18], 'TwoFARebindRequired', ARGV[19])
if ARGV[10] == '1' and not string.match(redis.call('HGET', KEYS[1], 'Quota') or '', '^-?%d+$') then
  redis.call('HSET', KEYS[1], 'Quota', ARGV[11])
end
redis.call('EXPIRE', KEYS[1], ARGV[12])
return 1`
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	mustChangeArg := "0"
	if user.MustChangePassword {
		mustChangeArg = "1"
	}
	rebindTwoFAArg := "0"
	if user.TwoFARebindRequired {
		rebindTwoFAArg = "1"
	}
	result, err := common.RDB.Eval(ctx, script,
		[]string{getUserCacheKey(user.Id), getUserAuthFenceKey(user.Id), getUserAuthVersionKey(user.Id)},
		user.AuthVersion, user.Id, user.Group, user.Email, user.Status, user.Role,
		user.Username, user.Setting, user.CacheSchema, includeQuotaArg, user.Quota, ttl,
		user.SiteId, user.StaffSiteId, user.CacheExpiresAt, mac, userAuthVersionTTLSeconds,
		mustChangeArg, rebindTwoFAArg,
	).Int()
	if err != nil {
		return err
	}
	if result == 0 {
		return ErrUserAuthCachePending
	}
	return nil
}

func parseUserAuthVersionFloor(values []any) (int64, error) {
	var floor int64
	for _, value := range values {
		if value == nil {
			continue
		}
		parsed, err := strconv.ParseInt(fmt.Sprint(value), 10, 64)
		if err != nil {
			return 0, err
		}
		if parsed > floor {
			floor = parsed
		}
	}
	return floor, nil
}

func getUserAuthVersionFloor(userId int) (int64, error) {
	if !common.RedisEnabled {
		return 0, nil
	}
	if common.RDB == nil {
		return 0, errors.New("redis is not ready")
	}
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	values, err := common.RDB.MGet(ctx, getUserAuthFenceKey(userId), getUserAuthVersionKey(userId)).Result()
	if err != nil {
		return 0, err
	}
	return parseUserAuthVersionFloor(values)
}

// SetUserAuthVersionFence publishes a fail-closed version before a restrictive
// database update. Pending fences expire only after every pre-existing user
// hash must have expired; a committed update is promoted separately to a
// monotonic version floor with a long TTL.
func SetUserAuthVersionFence(userId int, authVersion int64) error {
	if !common.RedisEnabled {
		return nil
	}
	if common.RDB == nil {
		return errors.New("redis is not ready")
	}
	if userId <= 0 || authVersion <= 0 {
		return fmt.Errorf("invalid user auth fence")
	}
	const script = `
local current = tonumber(redis.call('GET', KEYS[1]) or '0')
local incoming = tonumber(ARGV[1])
if current < incoming then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
elseif current == incoming then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
elseif redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
return 1`
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	return common.RDB.Eval(ctx, script, []string{getUserAuthFenceKey(userId)}, authVersion, userAuthFenceTTLSeconds()).Err()
}

// publishCommittedUserAuthVersion records the durable lower bound used to
// reject an arbitrarily delayed cache fill after a committed security change.
// It also removes this transaction's now-obsolete pending fence.
func publishCommittedUserAuthVersion(userId int, authVersion int64) error {
	if !common.RedisEnabled {
		return nil
	}
	if common.RDB == nil {
		return errors.New("redis is not ready")
	}
	if userId <= 0 || authVersion <= 0 {
		return fmt.Errorf("invalid committed user auth version")
	}
	const script = `
local incoming = tonumber(ARGV[1])
local committed = tonumber(redis.call('GET', KEYS[1]) or '0')
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
if committed < incoming then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
elseif committed > 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
if pending > 0 and pending <= incoming then
  redis.call('DEL', KEYS[2])
end
return 1`
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	return common.RDB.Eval(ctx, script,
		[]string{getUserAuthVersionKey(userId), getUserAuthFenceKey(userId)}, authVersion, userAuthVersionTTLSeconds,
	).Err()
}

// IncrementUserAuthVersionWithTx locks the user and persists the incremented
// auth_version inside the caller's database transaction. Redis cache invalidation
// and committed version advancement happen strictly AFTER the transaction commits
// (via PublishUserAuthCache / publishCommittedUserAuthVersion) so a rolled-back
// transaction never poisons Redis with a stale pending fence (S03-P1-04).
// Unscoped is intentional so hard deletion of an already soft-deleted user works.
func IncrementUserAuthVersionWithTx(tx *gorm.DB, userId int) (int64, error) {
	if tx == nil || userId <= 0 {
		return 0, fmt.Errorf("invalid user auth version update")
	}
	for range 3 {
		var user User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "auth_version").Where("id = ?", userId).First(&user).Error; err != nil {
			return 0, err
		}
		current := max(user.AuthVersion, 1)
		next := current + 1
		result := tx.Unscoped().Model(&User{}).
			Where("id = ? AND auth_version = ?", userId, user.AuthVersion).
			Update("auth_version", next)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected == 1 {
			return next, nil
		}
	}
	return 0, ErrUserAuthVersionConflict
}

// IncrementUsersAuthVersionBatchWithTx atomically advances auth_version for a
// batch of already-locked user IDs in a single UPDATE without touching Redis
// before commit (S03-P1-04 / S03-P2-02). Callers must invalidate/publish Redis
// caches after the transaction commits.
func IncrementUsersAuthVersionBatchWithTx(tx *gorm.DB, userIDs []int) error {
	if tx == nil || len(userIDs) == 0 {
		return nil
	}
	return tx.Unscoped().Model(&User{}).
		Where("id IN ?", userIDs).
		UpdateColumn("auth_version", gorm.Expr("CASE WHEN COALESCE(auth_version, 0) < 1 THEN 2 ELSE auth_version + 1 END")).Error
}

// BumpUserAuthVersion is the transaction-owning variant used by password,
// role, status and security-factor changes outside another transaction.
func BumpUserAuthVersion(userId int) (int64, error) {
	var next int64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		next, err = IncrementUserAuthVersionWithTx(tx, userId)
		return err
	}); err != nil {
		return 0, err
	}
	if err := PublishUserAuthCache(userId); err != nil {
		return next, err
	}
	return next, nil
}

// PublishUserAuthCache refreshes the current database state after a successful
// auth-sensitive transaction without overwriting a live cached quota field.
// Group and profile updates keep the same authentication version, so a delayed
// refresh re-reads after publishing and repairs any newer metadata it replaced.
func PublishUserAuthCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return fmt.Errorf("invalid user id")
	}
	authoritative, err := GetUserById(userId, false)
	if err != nil {
		return err
	}
	for range 3 {
		if err := updateUserCache(*authoritative); err != nil {
			return err
		}
		verified, err := GetUserById(userId, false)
		if err != nil {
			return err
		}
		previousBase, verifiedBase := authoritative.ToBaseUser(), verified.ToBaseUser()
		previousBase.Quota, verifiedBase.Quota = 0, 0
		if *previousBase == *verifiedBase {
			return nil
		}
		authoritative = verified
	}
	if err := updateUserCache(*authoritative); err != nil {
		return err
	}
	return fmt.Errorf("user metadata changed repeatedly during cache refresh")
}

// InitializeUserAuthVersions must run after AutoMigrate when upgrading an
// existing database. It is idempotent and portable across all supported DBs.
func InitializeUserAuthVersions() error {
	return DB.Model(&User{}).Where("auth_version IS NULL OR auth_version < ?", 1).Update("auth_version", 1).Error
}
