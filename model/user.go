package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/dto"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const UserNameMaxLength = 20

var userSortColumns = map[string]string{
	"id":            "id",
	"username":      "username",
	"quota":         "quota",
	"group":         "group",
	"created_at":    "created_at",
	"last_login_at": "last_login_at",
}

type UserSortOptions struct {
	SortBy    string
	SortOrder string
}

func NewUserSortOptions(sortBy string, sortOrder string) UserSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := userSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = "id"
		normalizedSortOrder = "desc"
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return UserSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
	}
}

func (options UserSortOptions) Apply(query *gorm.DB) *gorm.DB {
	columnName, ok := userSortColumns[options.SortBy]
	if !ok {
		columnName = "id"
	}
	column := clause.Column{Name: columnName}
	if columnName == "quota" {
		column = clause.Column{Name: "quota + quota_pending", Raw: true}
	}
	q := query.Order(clause.OrderByColumn{
		Column: column,
		Desc:   options.SortOrder != "asc",
	})
	if columnName != "id" {
		q = q.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return q
}

func resolveUserSortOptions(sortOptions []UserSortOptions) UserSortOptions {
	if len(sortOptions) == 0 {
		return NewUserSortOptions("", "")
	}
	return sortOptions[0]
}

// User if you add sensitive fields, don't forget to clean them in setupLogin function.
// Otherwise, the sensitive information will be saved on local storage in plain text!
type User struct {
	Id                   int     `json:"id"`
	Username             string  `json:"username" gorm:"unique;index" validate:"max=20,excludes=@"`
	Password             string  `json:"password" gorm:"not null;" validate:"min=8,max=128"`
	HasPassword          bool    `json:"-" gorm:"-:all"`
	OriginalPassword     string  `json:"original_password" gorm:"-:all"` // this field is only for Password change verification, don't save it to database!
	DisplayName          string  `json:"display_name" gorm:"index" validate:"max=20"`
	Role                 int     `json:"role" gorm:"type:int;default:1"`   // admin, common
	Status               int     `json:"status" gorm:"type:int;default:1"` // enabled, disabled
	Email                string  `json:"email" gorm:"index" validate:"max=50"`
	GitHubId             string  `json:"github_id" gorm:"column:github_id;index"`
	DiscordId            string  `json:"discord_id" gorm:"column:discord_id;index"`
	OidcId               string  `json:"oidc_id" gorm:"column:oidc_id;index"`
	WeChatId             string  `json:"wechat_id" gorm:"column:wechat_id;index"`
	TelegramId           string  `json:"telegram_id" gorm:"column:telegram_id;index"`
	VerificationCode     string  `json:"verification_code" gorm:"-:all"`                         // this field is only for Email verification, don't save it to database!
	AccessToken          *string `json:"-" gorm:"type:char(32);column:access_token;uniqueIndex"` // Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
	AccessTokenCreatedAt *int64  `json:"-" gorm:"type:bigint;column:access_token_created_at"`    // Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
	Quota                int     `json:"quota" gorm:"type:int;default:0"`
	QuotaPending         int     `json:"-" gorm:"type:bigint;not null;default:0;column:quota_pending"`
	UsedQuota            int     `json:"used_quota" gorm:"type:int;default:0;column:used_quota"` // used quota
	// CheckinQuota 是还在钱包里的签到赠送。花掉的钱先算本金，所以只有余额掉到它下面才减少。退款不能把它当成本金。
	CheckinQuota        int                        `json:"-" gorm:"type:int;default:0;column:checkin_quota"`
	RequestCount        int                        `json:"request_count" gorm:"type:int;default:0;"` // request number
	Group               string                     `json:"group" gorm:"type:varchar(64);default:''"`
	DeletedAt           gorm.DeletedAt             `gorm:"index"`
	LinuxDOId           string                     `json:"linux_do_id" gorm:"column:linux_do_id;index"`
	Setting             string                     `json:"setting" gorm:"type:text;column:setting"`
	Remark              string                     `json:"remark,omitempty" gorm:"type:varchar(255)" validate:"max=255"`
	StripeCustomer      string                     `json:"stripe_customer" gorm:"type:varchar(64);column:stripe_customer;index"`
	CreatedAt           int64                      `json:"created_at" gorm:"autoCreateTime;column:created_at"`
	LastLoginAt         int64                      `json:"last_login_at" gorm:"default:0;column:last_login_at"`
	AuthVersion         int64                      `json:"-" gorm:"type:bigint;not null;default:1;column:auth_version"`
	SiteId              int                        `json:"site_id" gorm:"index;default:0;column:site_id"`                                        // 所属分站（任务 11.1），0 是主站；只由分站服务写
	InheritedFromSiteId int                        `json:"inherited_from_site_id" gorm:"index;not null;default:0;column:inherited_from_site_id"` // 关站继承到主站时记下原分站；0 表示不是继承身份
	StaffSiteId         int                        `json:"staff_site_id" gorm:"index;not null;default:0"`                                        // Dedicated employee identity, written only by the staff service.
	AdminPermissions    map[string]map[string]bool `json:"admin_permissions,omitempty" gorm:"-:all"`
}

func (user *User) ToBaseUser() *UserBase {
	quota, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		common.SysError(common.LogText("invalid durable wallet balance: user=%d", user.Id))
		quota = 0
	}
	cache := &UserBase{
		Id:          user.Id,
		Group:       user.Group,
		Quota:       quota,
		Status:      user.Status,
		Role:        user.Role,
		Username:    user.Username,
		Setting:     user.Setting,
		Email:       user.Email,
		AuthVersion: user.AuthVersion,
		SiteId:      user.SiteId, // 二开：P11
		StaffSiteId: user.StaffSiteId,
		CacheSchema: userCacheSchemaVersion,
	}
	return cache
}

// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func (user *User) GetAccessToken() string {
	if user.AccessToken == nil {
		return ""
	}
	return *user.AccessToken
}

// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func (user *User) SetAccessToken(token string) {
	user.AccessToken = &token
}

// RevokeUserAccessToken returns the generation actually revoked under the row lock.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func RevokeUserAccessToken(id int) (string, error) {
	var tokenRef string
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id", "access_token").First(&user, id).Error; err != nil {
			return err
		}
		tokenRef = AccessTokenFingerprint(user.GetAccessToken())
		if tokenRef == "" {
			return nil
		}
		return tx.Model(&User{}).Where("id = ?", id).Updates(map[string]any{"access_token": nil, "access_token_created_at": nil}).Error
	})
	return tokenRef, err
}

func (user *User) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog(common.LogText("failed to unmarshal setting: %s", err.Error()))
		}
	}
	return setting
}

func (user *User) SetSetting(setting dto.UserSetting) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(common.LogText("failed to marshal setting: %s", err.Error()))
		return
	}
	user.Setting = string(settingBytes)
}

func UpdateUserSetting(userId int, setting dto.UserSetting) error {
	if userId == 0 {
		return common.NewMessage("ID is empty!")
	}
	if ws := strings.TrimSpace(setting.WebhookSecret); ws != "" && !strings.HasPrefix(ws, adtySecretPrefix) {
		sealed, err := SealAdtyPurposeSecret(fmt.Sprintf("user_notify:%d:webhook_secret", userId), ws)
		if err != nil {
			return err
		}
		setting.WebhookSecret = sealed
	}
	if gt := strings.TrimSpace(setting.GotifyToken); gt != "" && !strings.HasPrefix(gt, adtySecretPrefix) {
		sealed, err := SealAdtyPurposeSecret(fmt.Sprintf("user_notify:%d:gotify_token", userId), gt)
		if err != nil {
			return err
		}
		setting.GotifyToken = sealed
	}
	if bu := strings.TrimSpace(setting.BarkUrl); bu != "" && !strings.HasPrefix(bu, adtySecretPrefix) {
		sealed, err := SealAdtyPurposeSecret(fmt.Sprintf("user_notify:%d:bark_url", userId), bu)
		if err != nil {
			return err
		}
		setting.BarkUrl = sealed
	}
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		return err
	}
	settingValue := string(settingBytes)
	if err = DB.Model(&User{}).Where("id = ?", userId).Update("setting", settingValue).Error; err != nil {
		return err
	}
	return PublishUserAuthCache(userId)
}

// 根据用户角色生成默认的边栏配置（R7-35：与前端 SIDEBAR_MODULES_DEFAULT 对齐，移除退役的 chat/midjourney）
func generateDefaultSidebarConfigForRole(userRole int) string {
	defaultConfig := map[string]any{}

	// 控制台区域 - 所有用户都可以访问
	defaultConfig["console"] = map[string]any{
		"enabled": true,
		"detail":  true,
		"token":   true,
		"log":     true,
		"task":    true,
		"audit":   true,
	}

	// 个人中心区域 - 所有用户都可以访问
	defaultConfig["personal"] = map[string]any{
		"enabled":  true,
		"topup":    true,
		"personal": true,
		"security": true,
	}

	// 管理员区域 - 根据角色决定
	if userRole == common.RoleAdminUser {
		// 管理员可以访问管理员区域，但不能访问系统设置
		defaultConfig["admin"] = map[string]any{
			"enabled":        true,
			"channel":        true,
			"models":         true,
			"user":           true,
			"recharge_audit": true,
			"admin_referral": true,
			"setting":        false, // 管理员不能访问系统设置
		}
	} else if userRole == common.RoleRootUser {
		// 超级管理员可以访问所有功能
		defaultConfig["admin"] = map[string]any{
			"enabled":        true,
			"channel":        true,
			"models":         true,
			"user":           true,
			"recharge_audit": true,
			"admin_referral": true,
			"setting":        true,
		}
	}
	// 普通用户不包含admin区域

	// 转换为JSON字符串
	configBytes, err := common.Marshal(defaultConfig)
	if err != nil {
		common.SysLog(common.LogText("failed to generate the default sidebar config: %s", err.Error()))
		return ""
	}

	return string(configBytes)
}

// CheckUserExistOrDeleted check if user exist or deleted, if not exist, return false, nil, if deleted or exist, return true, nil
func CheckUserExistOrDeleted(username string, email string, siteID int) (bool, error) {
	var user User

	// Usernames stay platform-unique and case-insensitive, including
	// soft-deleted rows. Emails are unique per site, including leftover
	// addresses on soft-deleted rows.
	var err error
	email = NormalizeEmail(email)
	username = strings.TrimSpace(username)
	if email == "" {
		err = DB.Unscoped().First(&user, "LOWER(username) = ?", NormalizeUsername(username)).Error
	} else {
		err = DB.Unscoped().First(&user, "LOWER(username) = ? or (LOWER(email) = ? AND site_id = ?)", NormalizeUsername(username), email, siteID).Error
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// not exist, return false, nil
			return false, nil
		}
		// other error, return false, err
		return false, err
	}
	// exist, return true, nil
	return true, nil
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func emailQuery(tx *gorm.DB, email string, siteID int) *gorm.DB {
	if tx == nil {
		tx = DB
	}
	return tx.Unscoped().Model(&User{}).Where("LOWER(email) = ? AND site_id = ?", NormalizeEmail(email), siteID)
}

func CountUsersByEmail(email string, siteID int) (int64, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return 0, nil
	}
	var count int64
	err := emailQuery(DB, email, siteID).Count(&count).Error
	return count, err
}

func IsEmailAvailable(email string, siteID int, excludeUserID int) (bool, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return true, nil
	}
	query := emailQuery(DB, email, siteID)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count == 0, nil
}

func EnsureEmailAvailable(email string, siteID int, excludeUserID int) error {
	available, err := IsEmailAvailable(email, siteID, excludeUserID)
	if err != nil {
		return err
	}
	if !available {
		return ErrEmailAlreadyTaken
	}
	return nil
}

// withNormalizedEmailLock serializes concurrent writers that target the same
// normalized email on the same site inside tx, so a "check then write" sequence
// cannot be raced by two transactions. Cross-site writers of the same address
// are not blocked. It must be called inside an active transaction; the lock is
// scoped to that transaction and released on commit/rollback.
//
//   - PostgreSQL: transaction-level advisory lock keyed by the normalized email.
//   - MySQL (default REPEATABLE READ): a locking read that takes a next-key/gap
//     lock on the email index, blocking concurrent inserts of the same value.
//   - SQLite: no explicit lock; the single-writer model already serializes the
//     write, so a racing second write fails instead of duplicating.
//
// An empty email is allowed to repeat and needs no serialization.
func withNormalizedEmailLock(tx *gorm.DB, email string, siteID int, fn func(tx *gorm.DB) error) error {
	if err := lockNormalizedEmail(tx, email, siteID); err != nil {
		return err
	}
	return fn(tx)
}

func lockNormalizedEmail(tx *gorm.DB, email string, siteID int) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	switch {
	case common.UsingMainDatabase(common.DatabaseTypePostgreSQL):
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", siteEmailLockKey(email, siteID)).Error; err != nil {
			return err
		}
	case common.UsingMainDatabase(common.DatabaseTypeMySQL):
		var ids []int
		if err := lockForUpdate(tx).Unscoped().Model(&User{}).Select("id").Where("site_id = ? AND LOWER(email) = ?", siteID, email).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
	}
	return nil
}

func GetMaxUserId() int {
	var user User
	DB.Unscoped().Last(&user)
	return user.Id
}

func GetAllUsers(pageInfo *common.PageInfo, belowRole int, siteID *int, sortOptions ...UserSortOptions) (users []*User, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	query := limitVisibleRoles(tx.Unscoped().Model(&User{}), belowRole)
	if siteID != nil {
		query = query.Where("site_id = ?", *siteID)
	}
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated users within same transaction
	order := resolveUserSortOptions(sortOptions)
	err = order.Apply(query).Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit("password", "access_token").Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func limitVisibleRoles(tx *gorm.DB, belowRole int) *gorm.DB {
	if belowRole > 0 {
		return tx.Where("role < ?", belowRole)
	}
	return tx
}

// GetUserSiteIDs returns site IDs for the management site filter:
// main site (0) first, followed by all non-archived subsites (even with 0 users),
// plus any historical site_ids still referenced by visible users (including archived users).
func GetUserSiteIDs(belowRole int) ([]int, error) {
	result := []int{0}
	seen := map[int]bool{0: true}

	hasSiteTable, err := AdtyTableExists(DB, &AdtySite{})
	if err != nil {
		return nil, err
	}
	if hasSiteTable {
		var activeSiteIDs []int
		siteQuery := DB.Model(&AdtySite{})
		hasArchivedCol, err := AdtyColumnExists(DB, &AdtySite{}, "archived_hidden_at")
		if err != nil {
			return nil, err
		}
		if hasArchivedCol {
			siteQuery = siteQuery.Where("archived_hidden_at = 0")
		}
		if err := siteQuery.Order("id ASC").Pluck("id", &activeSiteIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range activeSiteIDs {
			if id > 0 && !seen[id] {
				seen[id] = true
				result = append(result, id)
			}
		}
	}

	var userSiteIDs []int
	if err := limitVisibleRoles(DB.Unscoped().Model(&User{}), belowRole).Distinct("site_id").Order("site_id ASC").Pluck("site_id", &userSiteIDs).Error; err != nil {
		return nil, err
	}
	for _, id := range userSiteIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result, nil
}

// GetOpenUserSiteIDs returns main site (0) plus currently open subsites
// (active/paused/closing, not archived/closed/deleting) for broadcast targeting.
func GetOpenUserSiteIDs(_ int) ([]int, error) {
	result := []int{0}
	hasSiteTable, err := AdtyTableExists(DB, &AdtySite{})
	if err != nil {
		return nil, err
	}
	if !hasSiteTable {
		return result, nil
	}
	var openSiteIDs []int
	siteQuery := DB.Model(&AdtySite{}).Where("status IN ?", []string{AdtySiteStatusActive, AdtySiteStatusPaused, AdtySiteStatusClosing})
	hasArchivedCol, err := AdtyColumnExists(DB, &AdtySite{}, "archived_hidden_at")
	if err != nil {
		return nil, err
	}
	if hasArchivedCol {
		siteQuery = siteQuery.Where("archived_hidden_at = 0")
	}
	if err := siteQuery.Order("id ASC").Pluck("id", &openSiteIDs).Error; err != nil {
		return nil, err
	}
	seen := map[int]bool{0: true}
	for _, id := range openSiteIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			result = append(result, id)
		}
	}
	return result, nil
}

func SearchUsers(keyword string, group string, role *int, status *int, startIdx int, num int, belowRole int, siteID *int, sortOptions ...UserSortOptions) ([]*User, int64, error) {
	var users []*User
	var total int64
	var err error

	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 构建基础查询
	query := limitVisibleRoles(tx.Unscoped().Model(&User{}), belowRole)
	if siteID != nil {
		query = query.Where("site_id = ?", *siteID)
	}

	// 构建搜索条件
	escapedKeyword := "%" + escapeAdtySQLLikeRaw(keyword) + "%"
	likeCondition := "username LIKE ? ESCAPE '!' OR email LIKE ? ESCAPE '!' OR display_name LIKE ? ESCAPE '!'"
	likeArgs := []any{escapedKeyword, escapedKeyword, escapedKeyword}

	// 尝试将关键字转换为整数ID
	keywordInt, err := strconv.Atoi(keyword)
	if err == nil {
		// 如果是数字，同时搜索ID和其他字段
		likeCondition = "id = ? OR " + likeCondition
		likeArgs = append([]any{keywordInt}, likeArgs...)
	}

	query = query.Where("("+likeCondition+")", likeArgs...)
	if group != "" {
		query = query.Where(commonGroupCol+" = ?", group)
	}
	if role != nil {
		query = query.Where("role = ?", *role)
	}
	if status != nil {
		if *status == -1 {
			query = query.Where("deleted_at IS NOT NULL")
		} else {
			query = query.Where("deleted_at IS NULL").Where("status = ?", *status)
		}
	}

	// 获取总数
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	order := resolveUserSortOptions(sortOptions)
	err = order.Apply(query.Omit("password", "access_token")).Limit(num).Offset(startIdx).Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

func GetUserById(id int, selectAll bool) (*User, error) {
	return getUserById(DB, id, selectAll)
}

// GetUserByIdIncludingDeleted finds a soft-deleted account so an administrator
// can hard-delete it and release the username, email, and provider subjects
// that the deleted row still holds.
func GetUserByIdIncludingDeleted(id int, selectAll bool) (*User, error) {
	return getUserById(DB.Unscoped(), id, selectAll)
}

func getUserById(query *gorm.DB, id int, selectAll bool) (*User, error) {
	if id == 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	user := User{Id: id}
	var err error
	if selectAll {
		err = query.First(&user, "id = ?", id).Error
	} else {
		err = query.Omit("password", "access_token").First(&user, "id = ?", id).Error
	}
	return &user, err
}

var ErrCannotPromoteScopedUser = common.NewMessage("Cannot promote a subsite customer, site staff, or team employee account to platform administrator.")
var ErrSiteRegistrationUnavailable = errors.New("site registration unavailable")

// GetSelfUserById reads dashboard profile data and password existence in one
// query. The password hash and management access token are never selected.
func GetSelfUserById(id int) (*User, error) {
	if id == 0 {
		return nil, common.NewMessage("ID is empty!")
	}
	var profile struct {
		User
		HasPassword bool `gorm:"column:has_password"`
	}
	err := DB.Model(&User{}).Select([]string{
		"id", "username", "display_name", "role", "status", "email",
		"github_id", "discord_id", "oidc_id", "wechat_id", "telegram_id",
		"group", "quota", "quota_pending", "used_quota", "request_count", "linux_do_id", "setting",
		"stripe_customer", "auth_version", "site_id", "inherited_from_site_id", "staff_site_id",
		"CASE WHEN password <> '' THEN 1 ELSE 0 END AS has_password",
	}).First(&profile, "id = ?", id).Error
	profile.User.HasPassword = profile.HasPassword
	return &profile.User, err
}

// DeleteUserById soft-deletes a user and returns how many scoped access tokens
// were deleted with it.
func DeleteUserById(id int) (int64, error) {
	if id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	user := User{Id: id}
	return user.Delete()
}

// ErrAdminTargetSessionRequired is returned when a Personal Access Token
// attempts to mutate an administrator/root account.
var ErrAdminTargetSessionRequired = errors.New("admin target mutation requires browser session")

// HardDeleteUserById permanently deletes a user and returns how many scoped
// access tokens were deleted with it.
func HardDeleteUserById(id int) (int64, error) {
	return HardDeleteUserByIdForActor(id, common.RoleRootUser, false)
}

func HardDeleteUserByIdForActor(id int, actorRole int, denyAdminTarget bool) (int64, error) {
	return HardDeleteUserByIdForActorWithID(id, 0, actorRole, denyAdminTarget)
}

func HardDeleteUserByIdForActorWithID(id int, actorID int, actorRole int, denyAdminTarget bool) (int64, error) {
	if id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	user := User{Id: id}
	return user.hardDelete(actorID, actorRole, denyAdminTarget, "admin_delete")
}

func ensureRegistrableSiteTx(tx *gorm.DB, siteID int) error {
	if siteID <= 0 {
		return nil
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return err
	}
	if !hasSiteTable {
		return nil
	}
	var site AdtySite
	if err := lockForUpdate(tx).Where("id = ?", siteID).First(&site).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrSiteRegistrationUnavailable
		}
		return err
	}
	if site.Status != AdtySiteStatusActive && site.Status != AdtySiteStatusPaused {
		return ErrSiteRegistrationUnavailable
	}
	return nil
}

func (user *User) prepareForInsert(tx *gorm.DB, hashPassword bool) error {
	user.Username = strings.TrimSpace(user.Username)
	user.Email = NormalizeEmail(user.Email)
	if user.Username == "" || !ValidateUsernameNoControl(user.Username) {
		return common.NewMessage("Invalid parameters")
	}
	if err := ensureEmailAvailableWithTx(tx, user.Email, user.SiteId, 0); err != nil {
		return err
	}
	if err := EnsureUsernameAvailableWithTx(tx, user.Username, 0); err != nil {
		return err
	}
	if !hashPassword || user.Password == "" {
		return nil
	}
	var err error
	user.Password, err = common.HashAccountPassword(user.Password)
	return err
}

// BindEmailToUser atomically checks email availability and assigns it to the
// user, serializing concurrent binds of the same email so two accounts cannot
// end up sharing one address. The email is normalized before check and store.
func BindEmailToUser(user *User, email string) error {
	email = NormalizeEmail(email)
	if err := DB.Transaction(func(tx *gorm.DB) error {
		siteID, err := siteIDForUser(tx, user.Id)
		if err != nil {
			return err
		}
		user.SiteId = siteID
		return withNormalizedEmailLock(tx, email, siteID, func(tx *gorm.DB) error {
			if err := ensureEmailAvailableWithTx(tx, email, siteID, user.Id); err != nil {
				return err
			}
			user.Email = email
			if err := user.UpdateWithTx(tx, false); err != nil {
				if isSiteEmailUniqueViolation(err) {
					return ErrEmailAlreadyTaken
				}
				return err
			}
			return nil
		})
	}); err != nil {
		return err
	}
	return updateUserCache(*user)
}

func ensureEmailAvailableWithTx(tx *gorm.DB, email string, siteID int, excludeUserID int) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	query := emailQuery(tx, email, siteID)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrEmailAlreadyTaken
	}
	return nil
}

func (user *User) Insert(_ int) error {
	user.Username = strings.TrimSpace(user.Username)
	user.Email = NormalizeEmail(user.Email)
	if user.Username == "" || !ValidateUsernameNoControl(user.Username) {
		return common.NewMessage("Invalid parameters")
	}
	// R8-04: Perform expensive bcrypt password hashing before opening the DB
	// transaction so row locks on adty_sites and email locks are held minimally.
	if user.Password != "" {
		hashed, err := common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
		user.Password = hashed
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := ensureRegistrableSiteTx(tx, user.SiteId); err != nil {
			return err
		}
		return withNormalizedEmailLock(tx, user.Email, user.SiteId, func(tx *gorm.DB) error {
			if err := user.prepareForInsert(tx, false); err != nil {
				return err
			}
			user.Quota = common.GetQuotaForNewUser()

			// 初始化用户设置，包括默认的边栏配置
			if user.Setting == "" {
				defaultSetting := dto.UserSetting{}
				// 这里暂时不设置SidebarModules，因为需要在用户创建后根据角色设置
				user.SetSetting(defaultSetting)
			}

			return createUserWithEmailConflict(tx, user)
		})
	}); err != nil {
		return err
	}

	user.finishInsert()
	return nil
}

func (user *User) finishInsert() {
	// 用户创建成功后，根据角色初始化边栏配置
	// 需要重新获取用户以确保有正确的ID和Role
	var createdUser User
	var err error
	if user.Id > 0 {
		err = DB.First(&createdUser, user.Id).Error
	} else {
		err = DB.Where("LOWER(username) = ?", NormalizeUsername(user.Username)).First(&createdUser).Error
	}
	if err == nil {
		// 生成基于角色的默认边栏配置
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			createdUser.Update(false)
			common.SysLog(common.LogText("initialized the sidebar config for new user %s (role: %d)", createdUser.Username, createdUser.Role))
		}
	}

	if quotaForNewUser := common.GetQuotaForNewUser(); quotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, common.NewMessage("New user sign-up bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(quotaForNewUser)}))
	}
}

func (user *User) FinishInsert(_ int) {
	user.finishInsert()
}

// InsertWithTx inserts a new user within an existing transaction.
// This is used for OAuth registration where user creation and binding need to be atomic.
// Post-creation tasks (sidebar config, logs) are handled after the transaction commits.
func (user *User) InsertWithTx(tx *gorm.DB, _ int) error {
	if err := ensureRegistrableSiteTx(tx, user.SiteId); err != nil {
		return err
	}
	return withNormalizedEmailLock(tx, user.Email, user.SiteId, func(tx *gorm.DB) error {
		if err := user.prepareForInsert(tx, true); err != nil {
			return err
		}
		user.Quota = common.GetQuotaForNewUser()

		// 初始化用户设置
		if user.Setting == "" {
			defaultSetting := dto.UserSetting{}
			user.SetSetting(defaultSetting)
		}

		return createUserWithEmailConflict(tx, user)
	})
}

// FinalizeOAuthUserCreation performs post-transaction tasks for OAuth user creation.
// This should be called after the transaction commits successfully.
func (user *User) FinalizeOAuthUserCreation(_ int) {
	// 用户创建成功后，根据角色初始化边栏配置
	var createdUser User
	if err := DB.Where("id = ?", user.Id).First(&createdUser).Error; err == nil {
		defaultSidebarConfig := generateDefaultSidebarConfigForRole(createdUser.Role)
		if defaultSidebarConfig != "" {
			currentSetting := createdUser.GetSetting()
			currentSetting.SidebarModules = defaultSidebarConfig
			createdUser.SetSetting(currentSetting)
			createdUser.Update(false)
			common.SysLog(common.LogText("initialized the sidebar config for new user %s (role: %d)", createdUser.Username, createdUser.Role))
		}
	}

	if quotaForNewUser := common.GetQuotaForNewUser(); quotaForNewUser > 0 {
		RecordLog(user.Id, LogTypeSystem, common.NewMessage("New user sign-up bonus {{quota}}", map[string]any{"quota": logger.FormatQuota(quotaForNewUser)}))
	}
}

func (user *User) Update(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.UpdateWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) UpdateWithTx(tx *gorm.DB, updatePassword bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}
	newUser := *user
	newUser.Username = strings.TrimSpace(newUser.Username)
	user.Username = newUser.Username
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	if newUser.Username != "" {
		if !ValidateUsernameNoControl(newUser.Username) {
			return common.NewMessage("Invalid parameters")
		}
		if err = EnsureUsernameAvailableWithTx(tx, newUser.Username, user.Id); err != nil {
			return err
		}
	}
	// Updates(struct) ignores zero values. Match that behavior when deciding
	// whether this request actually changes authentication-sensitive state;
	// partial self-profile updates intentionally leave role/status/group empty.
	authChanged := (updatePassword && current.Password != newUser.Password) ||
		(newUser.Role != 0 && current.Role != newUser.Role) ||
		(newUser.Status != 0 && current.Status != newUser.Status) ||
		(newUser.Group != "" && current.Group != newUser.Group)
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
	}
	if err = tx.Model(&current).Omit(
		"access_token",
		"quota",
		"quota_pending",
		"checkin_quota",
		"used_quota",
		"request_count",
		"auth_version",
		"site_id",
		"inherited_from_site_id",
	).Updates(newUser).Error; err != nil {
		if isUsernameUniqueViolation(err) {
			return ErrUsernameAlreadyTaken
		}
		return err
	}
	return tx.First(user, user.Id).Error
}

// ApplyManagedUserAccessTx persists only a role or status change for an
// administrator action. The user value already carries the requested role and
// status. Password, email, group, setting, and every other column stay as they
// are in the database, so a profile write that landed after the caller read
// the row is not restored from that old snapshot. changed is false when the
// locked row already has the requested role and status.
func ApplyManagedUserAccessTx(tx *gorm.DB, user *User) (bool, error) {
	return ApplyManagedUserAccessForActorTx(tx, user, common.RoleRootUser, false)
}

// ValidateUsernameNoControl reports whether username contains no ASCII or C1
// control characters (< 0x20 or 0x7f..0x9f) that could break CSV exports or logs (R4-30).
func ValidateUsernameNoControl(username string) bool {
	for _, r := range username {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return false
		}
	}
	return true
}

// PreLockScopedEmployeeRowsTx acquires row locks on any subsite staff and
// independent team employee rows for userID BEFORE locking users(userID),
// matching canonical AdtySiteStaff / AdtyTeamMember -> User lock order (R4-06).
func PreLockScopedEmployeeRowsTx(tx *gorm.DB, userID int) error {
	if tx == nil || userID <= 0 {
		return nil
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		var staffs []AdtySiteStaff
		if err := lockForUpdate(tx).Select("id").Where("user_id = ?", userID).Order("id ASC").Find(&staffs).Error; err != nil {
			return err
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasTeamMemberTable {
		var members []AdtyTeamMember
		if err := lockForUpdate(tx).Select("id").Where("user_id = ? AND independent_employee = ?", userID, true).Order("id ASC").Find(&members).Error; err != nil {
			return err
		}
	}
	return nil
}

// SyncStaffAndTeamDisabledAuthVersionTx advances disabled_auth_version on
// owner-disabled site staff or leader-disabled independent team employee rows
// whose previous version matched prevAuthVersion, so routine admin maintenance
// (password reset, group edit, 2FA/Passkey reset) never locks out re-enable (R4-06).
func SyncStaffAndTeamDisabledAuthVersionTx(tx *gorm.DB, userID int, prevAuthVersion, nextAuthVersion int64) error {
	if tx == nil || userID <= 0 || prevAuthVersion <= 0 || nextAuthVersion <= 0 || prevAuthVersion == nextAuthVersion {
		return nil
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		if err := tx.Model(&AdtySiteStaff{}).
			Where("user_id = ? AND status = ? AND disabled_auth_version = ?", userID, "disabled", prevAuthVersion).
			Update("disabled_auth_version", nextAuthVersion).Error; err != nil {
			return err
		}
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return err
	}
	if hasTeamMemberTable {
		if err := tx.Model(&AdtyTeamMember{}).
			Where("user_id = ? AND independent_employee = ? AND status = ? AND disabled_auth_version = ?",
				userID, true, AdtyTeamMemberDisabled, prevAuthVersion).
			Update("disabled_auth_version", nextAuthVersion).Error; err != nil {
			return err
		}
	}
	return nil
}

// DisableDeletedUserAffiliatesWithTx disables both main-site and subsite
// referral affiliate permissions when deleting an account.
func DisableDeletedUserAffiliatesWithTx(tx *gorm.DB, userId int) error {
	return disableDeletedUserAffiliatesTx(tx, userId)
}

// ReleaseSoftDeletedIdentityWithTx clears unique login identifiers and personal
// profile fields before soft-deleting a user row.
func ReleaseSoftDeletedIdentityWithTx(tx *gorm.DB, userId int) error {
	return releaseSoftDeletedIdentity(tx, userId)
}

// PublishCommittedUserAuthVersion records the durable auth_version tombstone
// after deleting a user account.
func PublishCommittedUserAuthVersion(userId int, authVersion int64) error {
	return publishCommittedUserAuthVersion(userId, authVersion)
}

func ApplyManagedUserAccessForActorTx(tx *gorm.DB, user *User, actorRole int, denyAdminTarget bool) (bool, error) {
	if tx == nil || user == nil || user.Id <= 0 {
		return false, fmt.Errorf("invalid managed user update")
	}
	// R4-06: Pre-lock scoped employee tables before locking users(id).
	if err := PreLockScopedEmployeeRowsTx(tx, user.Id); err != nil {
		return false, err
	}
	var current User
	if err := lockForUpdate(tx).Select("id", "role", "status", "site_id", "staff_site_id", "auth_version").Where("id = ?", user.Id).First(&current).Error; err != nil {
		return false, err
	}
	if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= current.Role {
		return false, ErrUserQuotaPermission
	}
	if current.Role == common.RoleRootUser && (user.Status == common.UserStatusDisabled || (user.Role != 0 && user.Role < common.RoleRootUser)) {
		return false, ErrUserQuotaPermission
	}
	if denyAdminTarget && current.Role >= common.RoleAdminUser {
		return false, ErrAdminTargetSessionRequired
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return false, err
	}
	hasStaffTable, err := AdtyTableExists(tx, &AdtySiteStaff{})
	if err != nil {
		return false, err
	}
	hasTeamMemberTable, err := AdtyTableExists(tx, &AdtyTeamMember{})
	if err != nil {
		return false, err
	}
	updates := map[string]any{}
	if user.Role != 0 && user.Role != current.Role {
		if user.Role >= common.RoleAdminUser && user.Role > current.Role {
			if current.SiteId > 0 || current.StaffSiteId > 0 {
				return false, ErrCannotPromoteScopedUser
			}
			if hasSiteTable {
				var ownerCount int64
				if err := tx.Model(&AdtySite{}).
					Where("owner_user_id = ? AND status <> ?", current.Id, AdtySiteStatusClosed).
					Count(&ownerCount).Error; err != nil {
					return false, err
				}
				if ownerCount > 0 {
					return false, ErrCannotPromoteScopedUser
				}
			}
			if hasTeamMemberTable {
				var empCount int64
				if err := tx.Model(&AdtyTeamMember{}).
					Where("user_id = ? AND independent_employee = ?", current.Id, true).
					Count(&empCount).Error; err != nil {
					return false, err
				}
				if empCount > 0 {
					return false, ErrCannotPromoteScopedUser
				}
			}
		}
		updates["role"] = user.Role
	}
	clearScopedDisableVersions := false
	rebindStaffDisableVersion := false
	rebindTeamDisableVersion := false
	if user.Status == common.UserStatusDisabled {
		if current.Status != common.UserStatusDisabled {
			updates["status"] = common.UserStatusDisabled
		}
		// R4-06: Even if already disabled by a site owner or team leader, a platform
		// disable must revoke owner/leader re-enable authority by clearing disabled_auth_version.
		if current.StaffSiteId > 0 && hasStaffTable {
			var stamped int64
			if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ? AND disabled_auth_version <> 0", current.Id).Count(&stamped).Error; err != nil {
				return false, err
			}
			if stamped > 0 {
				clearScopedDisableVersions = true
			}
		}
		if hasTeamMemberTable {
			var stamped int64
			if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ? AND disabled_auth_version <> 0", current.Id, true).Count(&stamped).Error; err != nil {
				return false, err
			}
			if stamped > 0 {
				clearScopedDisableVersions = true
			}
		}
	} else if user.Status != 0 && user.Status != current.Status {
		// R2-31 / R4-06: Prevent admin enable from resurrecting deleted staff or
		// bypassing owner-only disable; if platform-banned while owner-disabled
		// (or legacy disabled_auth_version == 0), lift only the platform ban by
		// rebinding disabled_auth_version so the site owner regains enable control.
		if user.Status == common.UserStatusEnabled && current.StaffSiteId > 0 {
			if hasSiteTable {
				var site AdtySite
				if err := tx.Select("id", "status").Where("id = ?", current.StaffSiteId).Limit(1).Find(&site).Error; err != nil {
					return false, err
				}
				if site.Id == 0 || (site.Status != AdtySiteStatusActive && site.Status != AdtySiteStatusPaused) {
					return false, common.NewMessage("Cannot enable a staff account of a closed site")
				}
			}
			if hasStaffTable {
				var staff AdtySiteStaff
				res := tx.Where("user_id = ?", current.Id).Limit(1).Find(&staff)
				if res.Error != nil {
					return false, res.Error
				}
				if res.RowsAffected == 0 || staff.Status == "deleted" {
					return false, common.NewMessage("Deleted site staff accounts cannot be re-enabled")
				}
				if staff.Status != "enabled" {
					if current.Status == common.UserStatusDisabled && (staff.DisabledAuthVersion == 0 || staff.DisabledAuthVersion != current.AuthVersion) {
						rebindStaffDisableVersion = true
					} else {
						return false, common.NewMessage("Disabled site staff accounts must be re-enabled by the site owner")
					}
				}
			}
		}
		// R3-022 / R4-06: Same dual-control lift for independent team employees.
		if user.Status == common.UserStatusEnabled && hasTeamMemberTable {
			var empMembers []AdtyTeamMember
			if err := tx.Where("user_id = ? AND independent_employee = ?", current.Id, true).Find(&empMembers).Error; err != nil {
				return false, err
			}
			hasTeamTable := false
			if len(empMembers) > 0 {
				var teamErr error
				hasTeamTable, teamErr = AdtyTableExists(tx, &AdtyTeam{})
				if teamErr != nil {
					return false, teamErr
				}
			}
			for _, m := range empMembers {
				if m.Status == AdtyTeamMemberDeleted || m.Status == AdtyTeamMemberLeft || m.DeletedAt != 0 {
					return false, common.NewMessage("Deleted or removed team employee accounts cannot be re-enabled")
				}
				if hasTeamTable && m.TeamId > 0 {
					var team AdtyTeam
					if err := tx.Select("id", "status").Where("id = ?", m.TeamId).Limit(1).Find(&team).Error; err != nil {
						return false, err
					}
					if team.Id == 0 || team.Status != AdtyTeamStatusActive {
						return false, common.NewMessage("Cannot enable an employee account of a closed team")
					}
				}
				if m.Status == AdtyTeamMemberDisabled {
					if current.Status == common.UserStatusDisabled && (m.DisabledAuthVersion == 0 || m.DisabledAuthVersion != current.AuthVersion) {
						rebindTeamDisableVersion = true
					} else {
						return false, common.NewMessage("Team-disabled employee accounts must be re-enabled by the team leader")
					}
				}
			}
		}
		if rebindStaffDisableVersion || rebindTeamDisableVersion {
			// Lift platform ban without activating an owner/leader-disabled employee.
			user.Status = current.Status
		} else {
			updates["status"] = user.Status
		}
	}
	if len(updates) == 0 && !clearScopedDisableVersions && !rebindStaffDisableVersion && !rebindTeamDisableVersion {
		return false, nil
	}
	next, err := IncrementUserAuthVersionWithTx(tx, user.Id)
	if err != nil {
		return false, err
	}
	if clearScopedDisableVersions || (user.Status == common.UserStatusDisabled && user.Status != current.Status) {
		if current.StaffSiteId > 0 && hasStaffTable {
			if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ?", current.Id).Update("disabled_auth_version", 0).Error; err != nil {
				return false, err
			}
		}
		if hasTeamMemberTable {
			if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ?", current.Id, true).Update("disabled_auth_version", 0).Error; err != nil {
				return false, err
			}
		}
	}
	if rebindStaffDisableVersion && hasStaffTable {
		if err := tx.Model(&AdtySiteStaff{}).Where("user_id = ? AND status = ?", current.Id, "disabled").Update("disabled_auth_version", next).Error; err != nil {
			return false, err
		}
	}
	if rebindTeamDisableVersion && hasTeamMemberTable {
		if err := tx.Model(&AdtyTeamMember{}).Where("user_id = ? AND independent_employee = ? AND status = ?", current.Id, true, AdtyTeamMemberDisabled).Update("disabled_auth_version", next).Error; err != nil {
			return false, err
		}
	}
	if (user.Status == common.UserStatusDisabled && (user.Status != current.Status || clearScopedDisableVersions)) ||
		(user.Role != 0 && user.Role < current.Role) {
		if _, err := DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
			return false, err
		}
		updates["access_token"] = nil
		updates["access_token_created_at"] = nil
	}
	if len(updates) > 0 {
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(updates).Error; err != nil {
			return false, err
		}
	}
	user.AuthVersion = next
	return true, nil
}

func (user *User) Edit(updatePassword bool) error {
	var previousAuthVersion int64
	if err := DB.Model(&User{}).Where("id = ?", user.Id).Select("auth_version").Find(&previousAuthVersion).Error; err != nil {
		return err
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return user.EditWithTx(tx, updatePassword)
	}); err != nil {
		return err
	}
	if err := updateUserCache(*user); err != nil {
		return err
	}
	if user.AuthVersion > previousAuthVersion {
		_, err := RevokeAllUserSessions(user.Id, "user_security_changed")
		return err
	}
	return nil
}

func (user *User) EditWithTx(tx *gorm.DB, updatePassword bool) error {
	return user.EditWithOptionsTx(tx, updatePassword, true)
}

func (user *User) EditWithOptionsTx(tx *gorm.DB, updatePassword bool, updateGroup bool) error {
	var err error
	if updatePassword {
		user.Password, err = common.HashAccountPassword(user.Password)
		if err != nil {
			return err
		}
	}

	newUser := *user
	newUser.Username = strings.TrimSpace(newUser.Username)
	user.Username = newUser.Username
	if newUser.Username == "" || !ValidateUsernameNoControl(newUser.Username) {
		return common.NewMessage("Invalid parameters")
	}
	updates := map[string]any{
		"username":     newUser.Username,
		"display_name": newUser.DisplayName,
		"remark":       newUser.Remark,
	}
	if updateGroup {
		updates["group"] = newUser.Group
	}
	if updatePassword {
		updates["password"] = newUser.Password
	}

	// R5-18 / R6-05: Only pre-lock adty_groups when the caller intends to update
	// group (preserving canonical adty_groups -> users lock order and allowing
	// non-group edits on users with legacy soft-deleted groups).
	var targetGroupDeleted bool
	if updateGroup && newUser.Group != "" {
		targetGroupDeleted, err = preLockAdtyGroupRowAllowDeletedTx(tx, newUser.Group)
		if err != nil {
			return err
		}
	}
	if err = PreLockScopedEmployeeRowsTx(tx, user.Id); err != nil {
		return err
	}
	current := User{}
	if err = lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	if err = EnsureUsernameAvailableWithTx(tx, newUser.Username, user.Id); err != nil {
		return err
	}
	if updateGroup && newUser.Group != current.Group && targetGroupDeleted {
		return ErrAdtyGroupNotFound
	}
	passwordChanged := updatePassword && current.Password != newUser.Password
	groupChanged := updateGroup && current.Group != newUser.Group
	authChanged := passwordChanged || groupChanged
	if authChanged {
		newUser.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if err = SyncStaffAndTeamDisabledAuthVersionTx(tx, user.Id, current.AuthVersion, newUser.AuthVersion); err != nil {
			return err
		}
	}
	if passwordChanged {
		if _, err = DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
			return err
		}
		updates["access_token"] = nil
		updates["access_token_created_at"] = nil
	}
	if err = tx.Model(&current).Updates(updates).Error; err != nil {
		if isUsernameUniqueViolation(err) {
			return ErrUsernameAlreadyTaken
		}
		return err
	}
	return tx.First(user, user.Id).Error
}

func (user *User) ClearBinding(bindingType string) error {
	return user.ClearBindingForActor(bindingType, common.RoleRootUser, false)
}

func (user *User) ClearBindingForActor(bindingType string, actorRole int, denyAdminTarget bool) error {
	if user.Id == 0 {
		return errors.New("user id is empty")
	}

	bindingColumnMap := map[string]string{
		"email":    "email",
		"telegram": "telegram_id",
	}

	column, ok := bindingColumnMap[bindingType]
	if !ok {
		return errors.New("invalid binding type")
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		var current User
		if err := lockForUpdate(tx).Select("id", "role").First(&current, user.Id).Error; err != nil {
			return err
		}
		if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= current.Role {
			return ErrUserQuotaPermission
		}
		if denyAdminTarget && current.Role >= common.RoleAdminUser {
			return ErrAdminTargetSessionRequired
		}
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Update(column, "").Error; err != nil {
			return err
		}
		if bindingType == ExternalIdentityProviderTelegram {
			return ReleaseExternalIdentityWithTx(tx, ExternalIdentityProviderTelegram, user.Id)
		}
		return nil
	}); err != nil {
		return err
	}

	if err := DB.Where("id = ?", user.Id).First(user).Error; err != nil {
		return err
	}

	return updateUserCache(*user)
}

func (user *User) Delete() (int64, error) {
	return user.delete(nil)
}

func DeleteUserForSession(identity AuthSessionIdentity) (int64, error) {
	user := User{Id: identity.UserID}
	return user.deleteWithOptions(&identity, identity.UserID, 0, false, "user_self_delete")
}

// deletedUserUsername frees the original username. The tombstone stays unique
// among soft-deleted rows, which the username unique index still covers.
func deletedUserUsername(tx *gorm.DB, userId int) (string, error) {
	base := fmt.Sprintf("del%d", userId)
	if len(base) > UserNameMaxLength {
		base = base[:UserNameMaxLength]
	}
	for n := 0; n < 100; n++ {
		candidate := base
		if n > 0 {
			suffix := fmt.Sprintf("x%d", n)
			if len(base)+len(suffix) > UserNameMaxLength {
				candidate = base[:UserNameMaxLength-len(suffix)] + suffix
			} else {
				candidate += suffix
			}
		}
		var count int64
		if err := tx.Unscoped().Model(&User{}).Where("LOWER(username) = ? AND id <> ?", NormalizeUsername(candidate), userId).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free username tombstone for user %d", userId)
}

// releaseSoftDeletedIdentity drops the login names, personal-profile fields,
// and provider subjects before a soft delete. Those columns are still unique,
// or looked up with Unscoped, so leaving them would block the same person
// from registering again. The row stays listable as cancelled.
func releaseSoftDeletedIdentity(tx *gorm.DB, userId int) error {
	_, err := applyCancelledAccountProfileClear(tx, userId, false)
	return err
}

func cancelledAccountProfileAssignments(username, setting string) map[string]any {
	return map[string]any{
		"username":     username,
		"display_name": "",
		"email":        "",
		"github_id":    "",
		"discord_id":   "",
		"oidc_id":      "",
		"wechat_id":    "",
		"telegram_id":  "",
		"linux_do_id":  "",
		"setting":      setting,
	}
}

func isCancelledUsernameTombstone(username string, userId int) bool {
	base := NormalizeUsername(fmt.Sprintf("del%d", userId))
	normalized := NormalizeUsername(username)
	if normalized == base {
		return true
	}
	return strings.HasPrefix(normalized, base+"x")
}

func sanitizeCancelledAccountSetting(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return raw
	}
	setting := dto.UserSetting{}
	if err := common.Unmarshal([]byte(raw), &setting); err != nil {
		return raw
	}
	setting.NotificationEmail = ""
	setting.WebhookUrl = ""
	setting.WebhookSecret = ""
	setting.BarkUrl = ""
	setting.GotifyUrl = ""
	setting.GotifyToken = ""
	encoded, err := common.Marshal(setting)
	if err != nil {
		return raw
	}
	return string(encoded)
}

func cancelledAccountProfileIsClear(user User) bool {
	if !isCancelledUsernameTombstone(user.Username, user.Id) {
		return false
	}
	if user.Email != "" || user.DisplayName != "" || user.GitHubId != "" || user.DiscordId != "" ||
		user.OidcId != "" || user.WeChatId != "" || user.TelegramId != "" || user.LinuxDOId != "" {
		return false
	}
	return user.Setting == sanitizeCancelledAccountSetting(user.Setting)
}

// applyCancelledAccountProfileClear idempotently clears population and personal
// profile fields. When unscoped is true it only touches already-cancelled rows.
func applyCancelledAccountProfileClear(tx *gorm.DB, userId int, unscoped bool) (bool, error) {
	if tx == nil || userId <= 0 {
		return false, common.NewMessage("ID is empty!")
	}
	read := tx
	if unscoped {
		read = tx.Unscoped()
	}
	var user User
	if err := read.Where("id = ?", userId).First(&user).Error; err != nil {
		return false, err
	}
	if unscoped && !user.DeletedAt.Valid {
		return false, nil
	}
	if cancelledAccountProfileIsClear(user) {
		return false, nil
	}
	if err := releaseAllExternalIdentitiesWithTx(tx, userId); err != nil {
		return false, err
	}
	username := user.Username
	if !isCancelledUsernameTombstone(username, userId) {
		next, err := deletedUserUsername(tx, userId)
		if err != nil {
			return false, err
		}
		username = next
	}
	updates := cancelledAccountProfileAssignments(username, sanitizeCancelledAccountSetting(user.Setting))
	write := tx.Model(&User{}).Where("id = ?", userId)
	if unscoped {
		write = tx.Unscoped().Model(&User{}).Where("id = ?", userId)
	}
	if err := write.Updates(updates).Error; err != nil {
		return false, err
	}
	return true, nil
}

// ClearCancelledAccountProfileLeftovers idempotently clears leftover PII on
// already-cancelled accounts whose cancellation is older than cutoff. It never
// hard-deletes the row and never touches active accounts.
func ClearCancelledAccountProfileLeftovers(ctx context.Context, cutoff int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	if DB == nil {
		return 0, errors.New("database unavailable")
	}
	if cutoff <= 0 {
		return 0, nil
	}
	cutoffTime := time.Unix(cutoff, 0)
	var cleared int64
	lastID := 0
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return cleared, err
			}
		}
		var users []User
		if err := DB.Unscoped().
			Where("deleted_at IS NOT NULL AND deleted_at < ? AND id > ?", cutoffTime, lastID).
			Order("id").
			Limit(limit).
			Find(&users).Error; err != nil {
			return cleared, err
		}
		if len(users) == 0 {
			return cleared, nil
		}
		for _, user := range users {
			lastID = user.Id
			var changed bool
			err := DB.Transaction(func(tx *gorm.DB) error {
				ok, err := applyCancelledAccountProfileClear(tx, user.Id, true)
				changed = ok
				return err
			})
			if err != nil {
				return cleared, err
			}
			if changed {
				cleared++
			}
		}
		if len(users) < limit {
			return cleared, nil
		}
	}
}

// ErrSiteOwnerCannotDelete means the account still owns a site that serves
// customers. Deleting it would keep settling earnings into an account that
// can no longer sign in.
var ErrSiteOwnerCannotDelete = errors.New("close the site before deleting this account")

func userOwnsOpenSite(tx *gorm.DB, userId int) (bool, error) {
	if tx == nil || userId <= 0 {
		return false, nil
	}
	hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var count int64
	err = tx.Model(&AdtySite{}).Where("owner_user_id = ? AND status IN ?", userId, []string{
		AdtySiteStatusActive, AdtySiteStatusPaused, AdtySiteStatusClosing, AdtySiteStatusDeleting,
	}).Count(&count).Error
	return count > 0, err
}

func disableDeletedUserAffiliatesTx(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	now := time.Now().Unix()
	hasRefAffTable, err := AdtyTableExists(tx, &ReferralAffiliate{})
	if err != nil {
		return err
	}
	if hasRefAffTable {
		if err := tx.Model(&ReferralAffiliate{}).
			Where("user_id = ?", userId).
			Updates(map[string]any{
				"status":              ReferralAffiliateStatusDisabled,
				"acquisition_enabled": false,
				"disabled_at":         now,
			}).Error; err != nil {
			return err
		}
	}
	hasSiteRefAffTable, err := AdtyTableExists(tx, &AdtySiteReferralAffiliate{})
	if err != nil {
		return err
	}
	if hasSiteRefAffTable {
		if err := tx.Model(&AdtySiteReferralAffiliate{}).
			Where("user_id = ?", userId).
			Updates(map[string]any{
				"status":             AdtySiteAffiliateStatusDisabled,
				"settlement_enabled": false,
				"withdrawal_enabled": false,
				"disabled_at":        now,
			}).Error; err != nil {
			return err
		}
		var u User
		if err := tx.Unscoped().Select("id", "site_id").Where("id = ?", userId).Limit(1).Find(&u).Error; err != nil {
			return err
		}
		if u.SiteId > 0 {
			disabledRow := AdtySiteReferralAffiliate{
				SiteId:            u.SiteId,
				UserId:            userId,
				Status:            AdtySiteAffiliateStatusDisabled,
				SettlementEnabled: false,
				WithdrawalEnabled: false,
				DisabledAt:        now,
				CreatedAt:         now,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{{Name: "site_id"}, {Name: "user_id"}},
				DoUpdates: clause.Assignments(map[string]any{
					"status":             AdtySiteAffiliateStatusDisabled,
					"settlement_enabled": false,
					"withdrawal_enabled": false,
					"disabled_at":        now,
				}),
			}).Create(&disabledRow).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// LookupLoginCandidateUserID resolves an unambiguous existing user ID for a login
// identifier (username or site-scoped email) purely to share canonical uid:<id>
// brute-force lockout counters across aliases without leaking existence (R2-007).
func LookupLoginCandidateUserID(identifier string, siteID int) (int, bool) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" || DB == nil {
		return 0, false
	}
	var ids []int
	if strings.Contains(identifier, "@") {
		if matched, err := GetUniqueUserOrSiteOwnerByEmail(identifier, siteID); err == nil && matched != nil && matched.Id > 0 {
			return matched.Id, true
		}
	}
	ids = nil
	if err := DB.Model(&User{}).Where("LOWER(username) = ?", NormalizeUsername(identifier)).Limit(2).Pluck("id", &ids).Error; err == nil && len(ids) == 1 {
		return ids[0], true
	}
	return 0, false
}

func (user *User) DeleteForActor(actorRole int, denyAdminTarget bool) (int64, error) {
	return user.DeleteForActorWithID(0, actorRole, denyAdminTarget)
}

func (user *User) DeleteForActorWithID(actorID int, actorRole int, denyAdminTarget bool) (int64, error) {
	return user.deleteWithOptions(nil, actorID, actorRole, denyAdminTarget, "admin_delete")
}

func (user *User) delete(identity *AuthSessionIdentity) (int64, error) {
	actorID := 0
	reason := "admin_delete"
	if identity != nil {
		actorID = identity.UserID
		reason = "user_self_delete"
	}
	return user.deleteWithOptions(identity, actorID, 0, false, reason)
}

func (user *User) deleteWithOptions(identity *AuthSessionIdentity, actorID int, actorRole int, denyAdminTarget bool, reason string) (int64, error) {
	if user.Id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	var nextAuthVersion int64
	var revokedAccessTokens int64
	var postEffects AdtyUserDeletePostEffects
	if err := DB.Transaction(func(tx *gorm.DB) error {
		// R5-008: Pre-lock AdtyTeam / AdtyTeamMember rows BEFORE ValidateAuthSessionWithTx
		// locks users(user.Id), preserving canonical adty_teams -> adty_team_members -> users order.
		if AdtyPreLockUserDeleteHook != nil {
			if err := AdtyPreLockUserDeleteHook(tx, user.Id); err != nil {
				return err
			}
		}
		if identity != nil {
			if err := ValidateAuthSessionWithTx(tx, *identity); err != nil {
				return err
			}
		}
		var lockedUser User
		if err := lockForUpdate(tx).Select("id", "role").First(&lockedUser, user.Id).Error; err != nil {
			return err
		}
		if lockedUser.Role == common.RoleRootUser {
			return ErrCannotDeleteRootUser
		}
		if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= lockedUser.Role {
			return ErrUserQuotaPermission
		}
		if denyAdminTarget && lockedUser.Role >= common.RoleAdminUser {
			return ErrAdminTargetSessionRequired
		}
		ownsSite, err := userOwnsOpenSite(tx, user.Id)
		if err != nil {
			return err
		}
		if ownsSite {
			return ErrSiteOwnerCannotDelete
		}
		if err := rejectUserDeletePreconditions(tx, user.Id); err != nil {
			return err
		}
		if AdtyBeforeUserDeleteHook != nil {
			effects, err := AdtyBeforeUserDeleteHook(tx, user.Id, actorID, reason)
			if err != nil {
				return err
			}
			postEffects.DisabledEmployeeIDs = append(postEffects.DisabledEmployeeIDs, effects.DisabledEmployeeIDs...)
			postEffects.KeyOwnerIDs = append(postEffects.KeyOwnerIDs, effects.KeyOwnerIDs...)
			postEffects.AuthzCleared = postEffects.AuthzCleared || effects.AuthzCleared
			postEffects.TicketAudits = append(postEffects.TicketAudits, effects.TicketAudits...)
		}
		if err := disableDeletedUserAffiliatesTx(tx, user.Id); err != nil {
			return err
		}
		nextAuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		revokedAccessTokens, err = DeleteUserAccessTokensWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if err := revokeLiveAPIKeysWithTx(tx, user.Id); err != nil {
			return err
		}
		if err := releaseSoftDeletedIdentity(tx, user.Id); err != nil {
			return err
		}
		return tx.Delete(user).Error
	}); err != nil {
		return 0, err
	}
	if err := publishCommittedUserAuthVersion(user.Id, nextAuthVersion); err != nil {
		common.SysError(common.LogText("failed to publish auth tombstone after deleting user %d: %v", user.Id, err))
	}
	if _, err := RevokeAllUserSessions(user.Id, "user_deleted"); err != nil {
		common.SysError(common.LogText("failed to revoke sessions after deleting user %d: %v", user.Id, err))
	}
	if err := InvalidateUserTokensCache(user.Id); err != nil {
		common.SysError(common.LogText("failed to invalidate token cache after deleting user %d: %v", user.Id, err))
	}
	if err := invalidateUserCache(user.Id); err != nil {
		common.SysError(common.LogText("failed to invalidate user cache after deleting user %d: %v", user.Id, err))
	}
	applyAdtyUserDeletePostEffects(user.Id, postEffects)
	return revokedAccessTokens, nil
}

func applyAdtyUserDeletePostEffects(deletedUserID int, effects AdtyUserDeletePostEffects) {
	revokedEmployees := make(map[int]struct{}, len(effects.DisabledEmployeeIDs))
	for _, empID := range effects.DisabledEmployeeIDs {
		if empID <= 0 || empID == deletedUserID {
			continue
		}
		if _, dup := revokedEmployees[empID]; dup {
			continue
		}
		revokedEmployees[empID] = struct{}{}
		_ = PublishUserAuthCache(empID)
		_, _ = RevokeAllUserSessions(empID, "team_closed")
		_ = InvalidateUserTokensCache(empID)
		_ = invalidateUserCache(empID)
	}
	invalidatedKeys := make(map[int]struct{}, len(effects.KeyOwnerIDs))
	for _, uid := range effects.KeyOwnerIDs {
		if uid <= 0 || uid == deletedUserID {
			continue
		}
		if _, alreadyRevoked := revokedEmployees[uid]; alreadyRevoked {
			continue
		}
		if _, dup := invalidatedKeys[uid]; dup {
			continue
		}
		invalidatedKeys[uid] = struct{}{}
		_ = InvalidateUserTokensCache(uid)
	}
	if AdtyAfterUserDeleteHook != nil {
		AdtyAfterUserDeleteHook(deletedUserID, effects)
	}
}

func (user *User) HardDelete() (int64, error) {
	return user.hardDelete(0, common.RoleRootUser, false, "admin_delete")
}

func (user *User) hardDelete(actorID int, actorRole int, denyAdminTarget bool, reason string) (int64, error) {
	if user.Id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	var tokens []Token
	var deletedAuthVersion int64
	var revokedAccessTokens int64
	var postEffects AdtyUserDeletePostEffects
	err := DB.Transaction(func(tx *gorm.DB) error {
		// R6-007: Pre-lock AdtyTeam / AdtyTeamMember / affected User rows in canonical
		// order before AdtyBeforeUserDeleteHook touches tokens or users.
		if AdtyPreLockUserDeleteHook != nil {
			if err := AdtyPreLockUserDeleteHook(tx, user.Id); err != nil {
				return err
			}
		}
		var lockedUser User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "role").First(&lockedUser, user.Id).Error; err != nil {
			return err
		}
		if lockedUser.Role == common.RoleRootUser {
			return ErrCannotDeleteRootUser
		}
		if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= lockedUser.Role {
			return ErrUserQuotaPermission
		}
		if denyAdminTarget && lockedUser.Role >= common.RoleAdminUser {
			return ErrAdminTargetSessionRequired
		}
		ownsSite, err := userOwnsOpenSite(tx, user.Id)
		if err != nil {
			return err
		}
		if ownsSite {
			return ErrSiteOwnerCannotDelete
		}
		if err := rejectUserDeletePreconditions(tx, user.Id); err != nil {
			return err
		}
		if AdtyBeforeUserDeleteHook != nil {
			effects, err := AdtyBeforeUserDeleteHook(tx, user.Id, actorID, reason)
			if err != nil {
				return err
			}
			postEffects.DisabledEmployeeIDs = append(postEffects.DisabledEmployeeIDs, effects.DisabledEmployeeIDs...)
			postEffects.KeyOwnerIDs = append(postEffects.KeyOwnerIDs, effects.KeyOwnerIDs...)
			postEffects.AuthzCleared = postEffects.AuthzCleared || effects.AuthzCleared
			postEffects.TicketAudits = append(postEffects.TicketAudits, effects.TicketAudits...)
		}
		if err := disableDeletedUserAffiliatesTx(tx, user.Id); err != nil {
			return err
		}
		deletedAuthVersion, err = IncrementUserAuthVersionWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		revokedAccessTokens, err = DeleteUserAccessTokensWithTx(tx, user.Id)
		if err != nil {
			return err
		}
		if common.RedisEnabled {
			if err := tx.Unscoped().Select("id", commonKeyCol).Where("user_id = ?", user.Id).Find(&tokens).Error; err != nil {
				return err
			}
		}
		if err := deleteUserAuthenticationData(tx, user.Id); err != nil {
			return err
		}
		return tx.Unscoped().Delete(user).Error
	})
	if err != nil {
		return 0, err
	}
	if err := publishCommittedUserAuthVersion(user.Id, deletedAuthVersion); err != nil {
		common.SysError(common.LogText("failed to publish auth tombstone after hard deleting user %d: %v", user.Id, err))
	}
	if err := invalidateTokensCache(tokens); err != nil {
		common.SysError(common.LogText("failed to invalidate token cache after hard deleting user %d: %v", user.Id, err))
	}
	if err := invalidateUserCache(user.Id); err != nil {
		common.SysError(common.LogText("failed to invalidate user cache after hard deleting user %d: %v", user.Id, err))
	}
	applyAdtyUserDeletePostEffects(user.Id, postEffects)
	return revokedAccessTokens, nil
}

func deleteUserAuthenticationData(tx *gorm.DB, userId int) error {
	if err := releaseAllExternalIdentitiesWithTx(tx, userId); err != nil {
		return err
	}
	for _, authenticationData := range []any{
		&TwoFABackupCode{},
		&TwoFA{},
		&UserSession{},
		&AuthFlow{},
		&PasskeyCredential{},
		&Token{},
	} {
		if err := tx.Unscoped().Where("user_id = ?", userId).Delete(authenticationData).Error; err != nil {
			return err
		}
	}
	return nil
}

// ValidateAndFill check password & user status
func (user *User) ValidateAndFill() (err error) {
	// When querying with struct, GORM will only query with non-zero fields,
	// that means if your field's value is 0, '', false or other zero values,
	// it won't be used to build query conditions
	password := user.Password
	username := strings.TrimSpace(user.Username)
	if username == "" || password == "" {
		return ErrUserEmptyCredentials
	}
	// Usernames are looked up case-insensitively. Email is stored lowercase,
	// and an address typed with different case uses the same normalized match
	// as registration.
	siteID := user.SiteId
	matched, err := findLiveUserByUsername(DB, username)
	if err == nil {
		*user = *matched
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		matched, emailErr := GetUniqueUserOrSiteOwnerByEmail(username, siteID)
		switch {
		case emailErr == nil:
			*user = *matched
		case errors.Is(emailErr, ErrEmailNotFound):
			return ErrInvalidCredentials
		case errors.Is(emailErr, ErrEmailAmbiguous):
			return ErrEmailAmbiguous
		default:
			return fmt.Errorf("%w: %v", ErrDatabase, emailErr)
		}
	} else {
		return fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	if user.Password == "" {
		return ErrInvalidCredentials
	}
	okay := common.ValidatePasswordAndHash(password, user.Password)
	if !okay || user.Status != common.UserStatusEnabled {
		return ErrInvalidCredentials
	}
	return nil
}

func (user *User) FillUserById() error {
	if user.Id == 0 {
		return common.NewMessage("ID is empty!")
	}
	DB.Where(User{Id: user.Id}).First(user)
	return nil
}

func (user *User) FillUserByEmail() error {
	if user.Email == "" {
		return common.NewMessage("Email is empty!")
	}
	matched, err := GetUniqueUserByEmail(user.Email, user.SiteId)
	if err != nil {
		return err
	}
	*user = *matched
	return nil
}

func (user *User) FillUserByTelegramId() error {
	if user.TelegramId == "" {
		return common.NewMessage("Telegram ID is empty!")
	}
	err := DB.Where("telegram_id = ? AND site_id = ?", user.TelegramId, user.SiteId).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return common.NewMessage("This Telegram account is not linked. Sign in using another method and link it first.")
	}
	return nil
}

func IsEmailAlreadyTaken(email string, siteID int) bool {
	count, err := CountUsersByEmail(email, siteID)
	return err == nil && count > 0
}

func GetUniqueUserByEmail(email string, siteID int) (*User, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return nil, ErrEmailNotFound
	}
	var users []User
	if err := DB.Where("LOWER(email) = ? AND site_id = ?", email, siteID).Limit(2).Find(&users).Error; err != nil {
		return nil, err
	}
	switch len(users) {
	case 0:
		return nil, ErrEmailNotFound
	case 1:
		return &users[0], nil
	default:
		return nil, ErrEmailAmbiguous
	}
}

var builtinOAuthSubjectColumns = []string{"github_id", "discord_id", "oidc_id", "linux_do_id", "wechat_id", "telegram_id"}

func builtinOAuthSubjectIndexName(column string) string {
	return "ux_users_" + column + "_site_subject"
}

func legacyBuiltinOAuthSubjectIndexName(column string) string {
	return "ux_users_" + column + "_subject"
}

func dropLegacyBuiltinOAuthSubjectIndex(db *gorm.DB, column string) error {
	legacyIndex := legacyBuiltinOAuthSubjectIndexName(column)
	if db.Migrator().HasIndex(&User{}, legacyIndex) {
		if err := db.Migrator().DropIndex(&User{}, legacyIndex); err != nil {
			return err
		}
	} else if db.Migrator().HasIndex("users", legacyIndex) {
		if err := db.Migrator().DropIndex("users", legacyIndex); err != nil {
			return err
		}
	}
	return dropMySQLGeneratedColumnIfExists(db, "users", "adty_"+legacyIndex+"_value")
}

// EnsureBuiltinOAuthSubjectIndexes adds conditional unique indexes for the built-in
// OAuth columns. Uniqueness is (site_id, subject) so the same external identity can
// exist on two sites. Empty values stay unrestricted. Existing same-site duplicates
// stop the migration instead of being kept. The previous subject-only unique indexes
// are dropped so they cannot block a legal cross-site binding.
func EnsureBuiltinOAuthSubjectIndexes(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("builtin oauth subject indexes: database is nil")
	}
	hasUserTable, err := AdtyTableExists(db, &User{})
	if err != nil {
		return err
	}
	if !hasUserTable {
		return nil
	}
	for _, column := range builtinOAuthSubjectColumns {
		var duplicates int64
		query := fmt.Sprintf(
			"SELECT COUNT(*) FROM (SELECT site_id, %[1]s FROM users WHERE %[1]s <> '' GROUP BY site_id, %[1]s HAVING COUNT(*) > 1) AS duplicated",
			column,
		)
		if err := db.Raw(query).Scan(&duplicates).Error; err != nil {
			return fmt.Errorf("count duplicate %s bindings: %w", column, err)
		}
		if duplicates > 0 {
			return fmt.Errorf("duplicate %s bindings must be resolved before the unique index", column)
		}
		if err := dropLegacyBuiltinOAuthSubjectIndex(db, column); err != nil {
			return fmt.Errorf("drop legacy builtin oauth subject index %s: %w", column, err)
		}
		if err := ensureConditionalUniqueIndexOn(db, "users", builtinOAuthSubjectIndexName(column), []string{"site_id"}, column, column+" <> ''"); err != nil {
			return fmt.Errorf("create builtin oauth subject index %s: %w", column, err)
		}
	}
	return nil
}

func isOAuthSubjectTaken(column, subject string, siteID int, unscoped bool) bool {
	if subject == "" {
		return false
	}
	query := DB
	if unscoped {
		query = query.Unscoped()
	}
	var count int64
	query.Model(&User{}).Where(column+" = ? AND site_id = ?", subject, siteID).Count(&count)
	return count > 0
}

func IsTelegramIdAlreadyTaken(telegramId string, siteID int) bool {
	return isOAuthSubjectTaken("telegram_id", telegramId, siteID, true)
}

type PasswordResetCommitState uint8

const (
	PasswordResetNotCommitted PasswordResetCommitState = iota
	PasswordResetCommitted
	PasswordResetCommitUnknown
)

// PasswordResetOutcome contains only trusted context for audit/notification.
// A failed COMMIT acknowledgement must not be treated as a confirmed rollback.
type PasswordResetOutcome struct {
	State    PasswordResetCommitState
	UserID   int
	Role     int
	Email    string
	Language string
}

func ResetUserPasswordByEmail(email string, password string, siteID int) error {
	_, err := ResetUserPasswordByEmailWithOutcome(email, password, siteID)
	return err
}

func ResetUserPasswordByIdentity(email, username, password string, siteID int) (PasswordResetOutcome, error) {
	outcome := PasswordResetOutcome{}
	if password == "" || (strings.TrimSpace(email) == "" && strings.TrimSpace(username) == "") {
		return outcome, common.NewMessage("Email or password is empty!")
	}
	user, err := ResolveUserForEmailChallenge(email, username, siteID)
	if err != nil {
		return outcome, err
	}
	return resetUserPasswordWithOutcome(user, password)
}

func ResetUserPasswordByEmailWithOutcome(email string, password string, siteID int) (PasswordResetOutcome, error) {
	return ResetUserPasswordByIdentity(email, "", password, siteID)
}

func resetUserPasswordWithOutcome(user *User, password string) (PasswordResetOutcome, error) {
	outcome := PasswordResetOutcome{}
	if user == nil || user.Id <= 0 || password == "" {
		return outcome, common.NewMessage("Email or password is empty!")
	}
	email, siteID := user.Email, user.SiteId
	outcome.UserID, outcome.Role = user.Id, user.Role
	outcome.Email, outcome.Language = user.Email, user.GetSetting().Language
	hashedPassword, err := common.HashAccountPassword(password)
	if err != nil {
		return outcome, err
	}
	var currentUsername string
	readyToCommit := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		var current User
		if err := lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEmailNotFound
			}
			return err
		}
		if NormalizeEmail(current.Email) != NormalizeEmail(email) || current.SiteId != siteID || current.Status != common.UserStatusEnabled {
			return ErrEmailNotFound
		}
		currentUsername = current.Username
		outcome.UserID, outcome.Role = current.Id, current.Role
		outcome.Email, outcome.Language = current.Email, current.GetSetting().Language
		if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
			return err
		}
		if _, err := DeleteUserAccessTokensWithTx(tx, user.Id); err != nil {
			return err
		}
		updated := tx.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]any{
			"password":                hashedPassword,
			"access_token":            nil,
			"access_token_created_at": nil,
		})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrEmailNotFound
		}
		readyToCommit = true
		return nil
	})
	if err != nil {
		if readyToCommit {
			outcome.State = PasswordResetCommitUnknown
		}
		return outcome, err
	}
	outcome.State = PasswordResetCommitted
	if cacheErr := PublishUserAuthCache(user.Id); cacheErr != nil {
		common.SysError(common.LogText("failed to publish auth cache after password reset for user %d: %v", user.Id, cacheErr))
	}
	if _, revokeErr := RevokeAllUserSessions(user.Id, "password_reset"); revokeErr != nil {
		common.SysError(common.LogText("failed to revoke sessions after password reset for user %d: %v", user.Id, revokeErr))
	}
	ClearAccountLoginFailures(user.Id, currentUsername, outcome.Email, siteID)
	return outcome, nil
}

func IsAdmin(userId int) bool {
	if userId == 0 {
		return false
	}
	var user User
	err := DB.Where("id = ?", userId).Select("role").Find(&user).Error
	if err != nil {
		common.SysLog(common.LogText("no such user %s", err.Error()))
		return false
	}
	return user.Role >= common.RoleAdminUser
}

// ValidateAccessToken resolves a legacy plaintext access token. After the
// transition deadline it rejects every value without querying the database.
//
// Deprecated: 旧版面板访问令牌，仅在升级后的过渡期内使用；删除 users.access_token 列时一并移除。
func ValidateAccessToken(token string) (*User, error) {
	if token == "" {
		return nil, nil
	}
	if LegacyAccessTokensRetired(common.GetTimestamp()) {
		return nil, ErrLegacyAccessTokenRetired
	}
	token = strings.Replace(token, "Bearer ", "", 1)
	user := &User{}
	err := DB.Where("access_token = ?", token).First(user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	return user, nil
}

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

func GetUserEmail(id int) (email string, err error) {
	err = DB.Model(&User{}).Where("id = ?", id).Select("email").Find(&email).Error
	return email, err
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

func DeltaUpdateUserQuota(id int, delta int) (err error) {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return IncreaseUserQuota(id, delta, false)
	} else {
		return DecreaseUserQuota(id, -delta, false)
	}
}

//func GetRootUserEmail() (email string) {
//	DB.Model(&User{}).Where("role = ?", common.RoleRootUser).Select("email").Find(&email)
//	return email
//}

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
