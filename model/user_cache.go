package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"

	"github.com/gin-gonic/gin"
)

const userCacheSchemaVersion = 6 // v6 adds MustChangePassword and TwoFARebindRequired.

type UserBase struct {
	Id                  int    `json:"id"`
	Group               string `json:"group"`
	Email               string `json:"email"`
	Quota               int    `json:"quota"`
	Status              int    `json:"status"`
	Role                int    `json:"role"`
	Username            string `json:"username"`
	Setting             string `json:"setting"`
	SiteId              int    `json:"site_id"` // 二开：所属分站（P11）
	StaffSiteId         int    `json:"staff_site_id"`
	MustChangePassword  bool   `json:"must_change_password"`
	TwoFARebindRequired bool   `json:"twofa_rebind_required"`
	AuthVersion         int64  `json:"-"`
	CacheSchema         int    `json:"-"`
	CacheExpiresAt      int64  `json:"-"`
	CacheMAC            string `json:"-"`
}

func (user UserBase) cacheMAC() (string, error) {
	user.Quota = 0
	// AuthVersion and CacheSchema are json:"-" and must be signed explicitly.
	// SiteId / StaffSiteId are already on UserBase and therefore in the payload.
	return authCacheMAC(getUserCacheKey(user.Id), struct {
		User           UserBase
		AuthVersion    int64
		CacheSchema    int
		CacheExpiresAt int64
	}{user, user.AuthVersion, user.CacheSchema, user.CacheExpiresAt})
}

func (user *UserBase) WriteContext(c *gin.Context) {
	common.SetContextKey(c, constant.ContextKeyUserSiteId, user.SiteId)
	common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(c, constant.ContextKeyUserQuota, user.Quota)
	common.SetContextKey(c, constant.ContextKeyUserStatus, user.Status)
	common.SetContextKey(c, constant.ContextKeyUserEmail, user.Email)
	common.SetContextKey(c, constant.ContextKeyUserName, user.Username)
	common.SetContextKey(c, constant.ContextKeyUserSetting, user.GetSetting())
}

func (user *UserBase) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal setting: %s", err.Error()))
		}
	}
	return setting
}

// getUserCacheKey returns the key for user cache
func getUserCacheKey(userId int) string {
	return fmt.Sprintf("user:%d", userId)
}

func userCacheTTLSeconds() int {
	ttl := common.RedisKeyCacheSeconds()
	if ttl <= 0 {
		return 60
	}
	return ttl
}

// InvalidateUserCache drops the cached user so the next read loads the database row.
func InvalidateUserCache(userId int) error {
	return invalidateUserCache(userId)
}

// invalidateUserCache clears user cache
func invalidateUserCache(userId int) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RedisDel(getUserCacheKey(userId))
}

func populateUserCache(user User) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return writeUserCache(user.ToBaseUser(), true)
}

// updateUserCache refreshes user metadata. Wallet readers replace the quota
// projection from the shared durable balance before using it.
func updateUserCache(user User) error {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return writeUserCache(user.ToBaseUser(), false)
}

func loadUserBaseFromDB(userId int) (*UserBase, error) {
	// Redis misses and read failures both fall back to the shared database. A
	// version fence newer than the database is the one exception: allowing that
	// snapshot would re-authorize a user while a restrictive update is pending.
	user, err := GetUserById(userId, false)
	if err != nil {
		return nil, err
	}
	if common.RedisEnabled && common.RDB != nil {
		floor, floorErr := getUserAuthVersionFloor(userId)
		if floorErr == nil && floor > user.AuthVersion {
			return nil, ErrUserAuthCachePending
		}
		if err := populateUserCache(*user); err != nil {
			if errors.Is(err, ErrUserAuthCachePending) {
				return nil, err
			}
			common.SysLog(common.LogText("failed to synchronously populate user cache: %s", err.Error()))
		}
	}
	return user.ToBaseUser(), nil
}

// getUserMetadataCache loads cached user metadata (group, username, setting,
// site membership, role/status) without querying PostgreSQL for live quota.
func getUserMetadataCache(userId int) (*UserBase, error) {
	userCache, err := cacheGetUserBase(userId)
	if err == nil {
		return userCache, nil
	}
	return loadUserBaseFromDB(userId)
}

// GetUserMetadataCache exposes metadata-only cached user lookup for callers
// that do not need a live database quota read.
func GetUserMetadataCache(userId int) (*UserBase, error) {
	return getUserMetadataCache(userId)
}

// GetUserCache gets complete user cache from hash and refreshes live quota from DB.
func GetUserCache(userId int) (*UserBase, error) {
	// Try getting from Redis first
	userCache, err := cacheGetUserBase(userId)
	if err == nil {
		userCache.Quota, err = GetUserQuota(userId, false)
		if err != nil {
			return nil, err
		}
		return userCache, nil
	}
	return loadUserBaseFromDB(userId)
}

func cacheGetUserBase(userId int) (*UserBase, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, fmt.Errorf("redis is not enabled")
	}
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	pipe := common.RDB.Pipeline()
	hashCmd := pipe.HGetAll(ctx, getUserCacheKey(userId))
	floorCmd := pipe.MGet(ctx, getUserAuthFenceKey(userId), getUserAuthVersionKey(userId))
	_, _ = pipe.Exec(ctx)

	rawHash, err := hashCmd.Result()
	if err != nil {
		return nil, err
	}
	var userCache UserBase
	if err := common.RedisDecodeHashMap(rawHash, &userCache); err != nil {
		return nil, err
	}
	if userCache.Id != userId || userCache.CacheSchema != userCacheSchemaVersion || userCache.AuthVersion <= 0 {
		return nil, fmt.Errorf("user cache schema is stale")
	}
	mac, err := userCache.cacheMAC()
	if err != nil || !validAuthCacheMAC(mac, userCache.CacheMAC, userCache.CacheExpiresAt) {
		return nil, fmt.Errorf("user cache integrity check failed")
	}
	floorValues, err := floorCmd.Result()
	if err != nil {
		return nil, err
	}
	floor, err := parseUserAuthVersionFloor(floorValues)
	if err != nil {
		return nil, err
	}
	if floor > userCache.AuthVersion {
		return nil, ErrUserAuthCachePending
	}
	return &userCache, nil
}

// syncCreditUserQuotaCache invalidates the metadata projection after a credit
// commits. Wallet admission always reads the database, including pending deltas.
func syncCreditUserQuotaCache(userId int, quota int, operation string) {
	if quota <= 0 {
		return
	}
	if err := invalidateUserCache(userId); err != nil {
		common.SysLog(common.LogText("failed to sync %s credit to user quota cache: %s", operation, err.Error()))
	}
}

// Helper functions to get individual fields if needed
func getUserGroupCache(userId int) (string, error) {
	cache, err := getUserMetadataCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Group, nil
}

func getUserNameCache(userId int) (string, error) {
	cache, err := getUserMetadataCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Username, nil
}

func getUserSettingCache(userId int) (dto.UserSetting, error) {
	cache, err := getUserMetadataCache(userId)
	if err != nil {
		return dto.UserSetting{}, err
	}
	return cache.GetSetting(), nil
}

// RefreshUserGroupCache republishes current user metadata, including group,
// after a group change. A full snapshot is required so the cache MAC can be
// recomputed over SiteId, StaffSiteId, and schema 5.
func RefreshUserGroupCache(userId int) error {
	return PublishUserAuthCache(userId)
}

// GetUserLanguage returns the user's language preference from metadata cache
// without querying PostgreSQL for live quota.
func GetUserLanguage(userId int) string {
	userCache, err := getUserMetadataCache(userId)
	if err != nil {
		return ""
	}
	return userCache.GetSetting().Language
}
