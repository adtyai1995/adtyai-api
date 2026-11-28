package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strconv"
	"strings"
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
	Username             string  `json:"username" gorm:"unique" validate:"max=20,excludes=@"`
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
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", siteEmailLockKey(email, siteID)).Error; err != nil {
			return err
		}
	}
	return nil
}

func GetAllUsers(pageInfo *common.PageInfo, belowRole int, siteID *int, sortOptions ...UserSortOptions) (users []*User, total int64, err error) {
	err = DB.Transaction(func(tx *gorm.DB) error {
		query := limitVisibleRoles(tx.Unscoped().Model(&User{}), belowRole)
		if siteID != nil {
			query = query.Where("site_id = ?", *siteID)
		}
		if err := query.Count(&total).Error; err != nil {
			return err
		}
		order := resolveUserSortOptions(sortOptions)
		return order.Apply(query).Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit("password", "access_token").Find(&users).Error
	})
	if err != nil {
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

	err := DB.Transaction(func(tx *gorm.DB) error {
		query := limitVisibleRoles(tx.Unscoped().Model(&User{}), belowRole)
		if siteID != nil {
			query = query.Where("site_id = ?", *siteID)
		}

		escapedKeyword := adtyContainsLikePattern(keyword)
		likeOp := adtyLikeOperator()
		likeCondition := "username " + likeOp + " ? ESCAPE '!' OR email " + likeOp + " ? ESCAPE '!' OR display_name " + likeOp + " ? ESCAPE '!'"
		likeArgs := []any{escapedKeyword, escapedKeyword, escapedKeyword}

		if keywordInt, parseErr := strconv.Atoi(keyword); parseErr == nil {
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

		if err := query.Count(&total).Error; err != nil {
			return err
		}

		order := resolveUserSortOptions(sortOptions)
		return order.Apply(query.Omit("password", "access_token")).Limit(num).Offset(startIdx).Find(&users).Error
	})
	if err != nil {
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
