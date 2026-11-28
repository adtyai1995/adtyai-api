package model

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

// GetUserQuota returns the raw row for fromDB callers and the durable logical
// balance otherwise. Redis metadata is never an authority for wallet amounts.
func GetUserQuota(id int, fromDB bool) (quota int, err error) {
	if !fromDB {
		var user User
		if err := DB.Select("quota", "quota_pending").First(&user, id).Error; err != nil {
			return 0, err
		}
		return userWalletBalance(user.Quota, user.QuotaPending)
	}
	err = DB.Model(&User{}).Where("id = ?", id).Select("quota").Find(&quota).Error
	if err != nil {
		return 0, err
	}

	return quota, nil
}

func GetUserUsedQuota(id int) (quota int, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("used_quota").Find(&quota).Error
	return quota, err
}

// GetUserGroup gets group from Redis first, falls back to DB if needed
func GetUserGroup(id int, fromDB bool) (group string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := RefreshUserGroupCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user group cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		group, err := getUserGroupCache(id)
		if err == nil {
			return group, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select(commonGroupCol).Find(&group).Error
	if err != nil {
		return "", err
	}

	return group, nil
}

// GetUserSetting gets setting from Redis first, falls back to DB if needed
func GetUserSetting(id int, fromDB bool) (settingMap dto.UserSetting, err error) {
	var setting string
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := PublishUserAuthCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user setting cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		setting, err := getUserSettingCache(id)
		if err == nil {
			return setting, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	// can be nil setting
	var safeSetting sql.NullString
	err = DB.Model(&User{}).Where("id = ?", id).Select("setting").Find(&safeSetting).Error
	if err != nil {
		return settingMap, err
	}
	if safeSetting.Valid {
		setting = safeSetting.String
	} else {
		setting = ""
	}
	userBase := &UserBase{
		Setting: setting,
	}
	return userBase.GetSetting(), nil
}

func IncreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if err := common.ValidateWalletQuota(quota); err != nil {
		return err
	}
	if !db && common.BatchUpdateEnabled {
		return persistUserQuotaDelta(id, quota)
	}
	if err := increaseUserQuota(id, quota); err != nil {
		return err
	}
	if err := invalidateUserCache(id); err != nil {
		common.SysError(common.LogText("failed to invalidate user cache after increasing quota: user=%d error=%s", id, err.Error()))
		recordWalletCacheReview(id, int64(quota), "increase user quota", err)
	}
	return nil
}

func increaseUserQuota(id int, quota int) (err error) {
	return DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).First(&user, id).Error; err != nil {
			return err
		}
		return applyUserQuotaDeltaTx(tx, &user, quota, false)
	})
}

func DecreaseUserQuota(id int, quota int, db bool) (err error) {
	if quota < 0 {
		return errors.New("quota cannot be negative")
	}
	if !db && common.BatchUpdateEnabled {
		return persistUserQuotaDelta(id, -quota)
	}
	if err := decreaseUserQuota(id, quota); err != nil {
		return err
	}
	if err := invalidateUserCache(id); err != nil {
		common.SysLog(common.LogText("failed to decrease user quota: %s", err.Error()))
	}
	return nil
}

func decreaseUserQuota(id int, quota int) (err error) {
	return DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).First(&user, id).Error; err != nil {
			return err
		}
		return applyUserQuotaDeltaTx(tx, &user, -quota, false)
	})
}

// clampCheckinQuotaDB 把签到赠送收到不超过当前余额。余额先扣本金，扣进赠送后签到额度跟着降。
func clampCheckinQuotaDB(db *gorm.DB, userID int) error {
	if db == nil || userID <= 0 {
		return nil
	}
	return db.Model(&User{}).Where("id = ?", userID).Update("checkin_quota", gorm.Expr(`CASE
		WHEN checkin_quota < 0 OR quota + quota_pending < 0 THEN 0
		WHEN checkin_quota > quota + quota_pending THEN quota + quota_pending
		ELSE checkin_quota END`)).Error
}

func UpdateUserLastLoginAt(id int) {
	if err := DB.Model(&User{}).Where("id = ?", id).Update("last_login_at", common.GetTimestamp()).Error; err != nil {
		common.SysLog(common.LogText("failed to update user last_login_at: %s", err.Error()))
	}
}

func UpdateUserUsedQuotaAndRequestCount(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		addNewRecord(BatchUpdateTypeRequestCount, id, 1)
		return
	}
	updateUserUsedQuotaAndRequestCount(id, quota, 1)
}

// UpdateUserUsedQuota adjusts accumulated usage without changing request count.
func UpdateUserUsedQuota(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeUsedQuota, id, quota)
		return
	}
	if err := DB.Model(&User{}).Where("id = ?", id).Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error; err != nil {
		common.SysLog(common.LogText("failed to update user used quota: %s", err.Error()))
	}
}

func updateUserUsedQuotaAndRequestCount(id int, quota int, count int) {
	err := DB.Model(&User{}).Where("id = ?", id).Updates(
		map[string]any{
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"request_count": gorm.Expr("request_count + ?", count),
		},
	).Error
	if err != nil {
		common.SysLog(common.LogText("failed to update user used quota and request count: %s", err.Error()))
		return
	}

	//// 更新缓存
	//if err := invalidateUserCache(id); err != nil {
	//	common.SysError("failed to invalidate user cache: " + err.Error())
	//}
}

func updateUserQuotaUsedQuotaAndRequestCount(id int, usedQuota int, requestCount int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx.Unscoped()).First(&user, id).Error; err != nil {
			return err
		}
		quota, err := userWalletBalance(user.Quota, user.QuotaPending)
		if err != nil {
			return err
		}
		if user.QuotaPending == 0 && usedQuota == 0 && requestCount == 0 {
			return nil
		}
		return tx.Unscoped().Model(&User{}).Where("id = ?", id).Updates(map[string]any{
			"quota": quota, "quota_pending": 0,
			"checkin_quota": max(0, min(user.CheckinQuota, quota)),
			"used_quota":    gorm.Expr("used_quota + ?", usedQuota),
			"request_count": gorm.Expr("request_count + ?", requestCount),
		}).Error
	})
}

// GetUsernameById gets username from Redis first, falls back to DB if needed
func GetUsernameById(id int, fromDB bool) (username string, err error) {
	defer func() {
		// Update Redis cache asynchronously on successful DB read
		if shouldUpdateRedis(fromDB, err) {
			gopool.Go(func() {
				if err := PublishUserAuthCache(id); err != nil {
					common.SysLog(common.LogText("failed to update user name cache: %s", err.Error()))
				}
			})
		}
	}()
	if !fromDB && common.RedisEnabled {
		username, err := getUserNameCache(id)
		if err == nil {
			return username, nil
		}
		// Don't return error - fall through to DB
	}
	fromDB = true
	err = DB.Model(&User{}).Where("id = ?", id).Select("username").Find(&username).Error
	if err != nil {
		return "", err
	}

	return username, nil
}

func RootUserExists() bool {
	var user User
	err := DB.Where("role = ?", common.RoleRootUser).First(&user).Error
	if err != nil {
		return false
	}
	return true
}

// EnsureOneRootUserIndex 让未删除的根账号最多一个。普通唯一索引拦不住多条空 deleted_at。
func EnsureOneRootUserIndex(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	hasUserTable, err := AdtyTableExists(db, &User{})
	if err != nil {
		return err
	}
	if !hasUserTable {
		return nil
	}
	var roots int64
	if err := db.Model(&User{}).Where("role = ?", common.RoleRootUser).Count(&roots).Error; err != nil {
		return err
	}
	if roots > 1 {
		// 不变量已经破了：索引建不起来，但不能安静地跳过——这道索引唯一的职责就是
		// 拦住第二条未删除的根账号，最需要它的库恰恰是这一种（ISS-R4-0126）。
		// 不返回错误：model/main.go 会把它变成启动失败，而这里该做的是留痕、继续启动。
		var ids []int
		if err := db.Model(&User{}).Where("role = ? AND deleted_at IS NULL", common.RoleRootUser).
			Order("id").Pluck("id", &ids).Error; err != nil {
			common.SysError(common.LogText("multiple live root users found; ux_users_one_live_root not created (listing ids failed: %s)", err.Error()))
			return nil
		}
		common.SysError(common.LogText("multiple live root users found (%v); ux_users_one_live_root not created", ids))
		return nil
	}
	// SQLite 不允许部分索引的 WHERE 里出现参数，角色值是常量。
	return ensureConditionalUniqueIndex(db, "users", "ux_users_one_live_root", "role",
		fmt.Sprintf("role = %d AND deleted_at IS NULL", common.RoleRootUser))
}

// rootUserCreateSavepoint 只包住建根账号这一条 INSERT，失败时用它回滚掉冲突
// 在 PostgreSQL 里留下的中止状态，好让后面那条 count 还能执行。
const rootUserCreateSavepoint = "adty_create_root_user"

// CreateRootUserIfAbsent 在初始化锁里创建根账号。并发初始化只会留下一个。
//
// 唯一冲突只能吞一种：并发初始化里另一个赢家已经抢到了根账号。别的冲突（用户名
// 或邮箱被非 root 账号占用）必须上报——controller/setup.go 只在 err == nil 时把
// 实例标记成已初始化，吞掉这类冲突就是「实例已初始化，但没有管理员」，setup 入口
// 从此关闭，只能手工改库。所以这里不看约束名（约束名会随重建/别名变化），冲突后
// 再数一次根账号：数到了才算并发赢家，没数到就报错。
func CreateRootUserIfAbsent(user *User) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('adty-setup-root'))").Error; err != nil {
				return err
			}
		}
		var count int64
		if err := tx.Model(&User{}).Where("role = ?", common.RoleRootUser).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		if err := tx.SavePoint(rootUserCreateSavepoint).Error; err != nil {
			return err
		}
		createErr := tx.Create(user).Error
		if createErr == nil {
			return nil
		}
		if !isAdtyUniqueViolation(createErr) {
			return createErr
		}
		if err := tx.RollbackTo(rootUserCreateSavepoint).Error; err != nil {
			return createErr
		}
		var roots int64
		if err := tx.Model(&User{}).Where("role = ?", common.RoleRootUser).Count(&roots).Error; err != nil {
			return err
		}
		if roots == 0 {
			return fmt.Errorf("create root user: username or email already taken: %w", createErr)
		}
		return nil
	})
}
