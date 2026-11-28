package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"strings"
)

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
	return DB.Where(User{Id: user.Id}).First(user).Error
}

func (user *User) FillUserByTelegramId() error {
	if user.TelegramId == "" {
		return common.NewMessage("Telegram ID is empty!")
	}
	err := DB.Where("telegram_id = ? AND site_id = ?", user.TelegramId, user.SiteId).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return common.NewMessage("This Telegram account is not linked. Sign in using another method and link it first.")
	}
	if err != nil {
		return err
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
	return nil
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
