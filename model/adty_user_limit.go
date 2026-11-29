package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// AdtyUserLimit 是单个用户的请求限制（任务 7.4）。-1 表示跟默认，0 表示不限。
// 内联存储在 users.limits_json 列中。
type AdtyUserLimit struct {
	UserId      int   `json:"user_id"`
	RPM         int   `json:"rpm"`
	TPM         int   `json:"tpm"`
	Concurrency int   `json:"concurrency"`
	UpdatedAt   int64 `json:"updated_at"`
}

// AdtyOnConsumeTokens 由 adtylimit 注册，RecordConsumeLog 一开头调用它累计 TPM。
// 放在 model 包里，避免 model 反过来依赖限流包。
var AdtyOnConsumeTokens func(userId int, tokens int, withoutToken bool)

// AdtyOnConsumeKeyTokens records per-key TPM usage inside RecordConsumeLog
// even when LogConsumeEnabled is disabled (R3-023).
var AdtyOnConsumeKeyTokens func(tokenID int, tokens int)

// GetAdtyUserLimit 取一个用户的限制；没有设过时返回全部为 -1 的一行。
func GetAdtyUserLimit(userId int) (AdtyUserLimit, error) {
	if DB == nil {
		return AdtyUserLimit{}, gorm.ErrInvalidDB
	}
	var u User
	res := DB.Select("id", "limits_json").Where("id = ?", userId).Limit(1).Find(&u)
	if res.Error != nil {
		return AdtyUserLimit{}, res.Error
	}
	if res.RowsAffected == 0 || u.Limits.Data == nil {
		return AdtyUserLimit{UserId: userId, RPM: -1, TPM: -1, Concurrency: -1}, nil
	}
	out := *u.Limits.Data
	out.UserId = userId
	return out, nil
}

// SaveAdtyUserLimit 写一个用户的限制（有就覆盖）。
func SaveAdtyUserLimit(limit AdtyUserLimit) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	if limit.UpdatedAt == 0 {
		limit.UpdatedAt = time.Now().Unix()
	}
	val := limit
	return DB.Session(&gorm.Session{}).Model(&User{}).Where("id = ?", limit.UserId).
		Update("limits_json", AdtyJSONObject[AdtyUserLimit]{Data: &val}).Error
}

// SaveAdtyUserLimitForActor locks the target user row and enforces role hierarchy
// and PAT admin-target guards atomically alongside saving AdtyUserLimit (R10-006).
func SaveAdtyUserLimitForActor(limit AdtyUserLimit, actorRole int, denyAdminTarget bool) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var target User
		if err := lockForUpdate(tx).Select("id", "role").First(&target, limit.UserId).Error; err != nil {
			return err
		}
		if actorRole != common.RoleRootUser && (actorRole < common.RoleAdminUser || actorRole <= target.Role) {
			return ErrUserQuotaPermission
		}
		if denyAdminTarget && target.Role >= common.RoleAdminUser {
			return ErrAdminTargetSessionRequired
		}
		if limit.UpdatedAt == 0 {
			limit.UpdatedAt = time.Now().Unix()
		}
		val := limit
		return tx.Model(&User{}).Where("id = ?", limit.UserId).
			Update("limits_json", AdtyJSONObject[AdtyUserLimit]{Data: &val}).Error
	})
}
