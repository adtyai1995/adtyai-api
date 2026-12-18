package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// TwoFA 用户2FA设置表
type TwoFA struct {
	Id             int                                  `json:"id" gorm:"primaryKey"`
	UserId         int                                  `json:"user_id" gorm:"unique;not null"`
	Secret         string                               `json:"-" gorm:"type:text;not null"` // TOTP密钥（静态加密存储，不返回给前端）
	IsEnabled      bool                                 `json:"is_enabled"`
	FailedAttempts int                                  `json:"failed_attempts" gorm:"default:0"`
	LockedUntil    *time.Time                           `json:"locked_until,omitempty"`
	LastUsedAt     *time.Time                           `json:"last_used_at,omitempty"`
	LastTOTPStep   int64                                `json:"-" gorm:"type:bigint;not null;default:0"` // 已接受的 TOTP 时间步，同一枚码不能再开会话
	BackupCodes    AdtyJSONSlice[twoFABackupCodeStored] `json:"-" gorm:"column:backup_codes"`
	CreatedAt      time.Time                            `json:"created_at"`
	UpdatedAt      time.Time                            `json:"updated_at"`
	DeletedAt      gorm.DeletedAt                       `json:"-" gorm:"index"`
}

// twoFABackupCodeStored persists backup code hashes and consumption metadata
// inside two_fas.backup_codes (JSONB on Postgres, text on SQLite).
type twoFABackupCodeStored struct {
	Id        int        `json:"id"`
	CodeHash  string     `json:"code_hash"`
	IsUsed    bool       `json:"is_used"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// TwoFABackupCode 备用码视图结构（已内联到 two_fas.backup_codes）
type TwoFABackupCode struct {
	Id        int            `json:"id"`
	UserId    int            `json:"user_id"`
	CodeHash  string         `json:"-"`
	IsUsed    bool           `json:"is_used"`
	UsedAt    *time.Time     `json:"used_at,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	DeletedAt gorm.DeletedAt `json:"-"`
}

var ErrTwoFACommittedCacheSync = errors.New("two-factor change committed but auth cache publication failed")
var ErrRootTwoFARequired = errors.New("Enable two-factor authentication before resetting another Root account's two-factor authentication.")

// ErrTwoFASecretNotSealed means a stored two-factor seed is not in the sealed
// format. A seed written outside the application would let whoever can edit the
// database choose the codes that open an account, so it is never used.
var ErrTwoFASecretNotSealed = errors.New("two-factor secret is not sealed")

func publishCommittedTwoFA(userID int) error {
	if err := PublishUserAuthCache(userID); err != nil {
		return fmt.Errorf("%w: %w", ErrTwoFACommittedCacheSync, err)
	}
	return nil
}

// GetTwoFAByUserId 根据用户ID获取2FA设置
func GetTwoFAByUserId(userId int) (*TwoFA, error) {
	if userId == 0 {
		return nil, errors.New("user ID is empty")
	}

	var twoFA TwoFA
	err := DB.Where("user_id = ?", userId).First(&twoFA).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil // 返回nil表示未设置2FA
		}
		return nil, err
	}

	return &twoFA, nil
}

// IsTwoFAEnabled 检查用户是否启用了2FA
func IsTwoFAEnabled(userId int) (bool, error) {
	twoFA, err := GetTwoFAByUserId(userId)
	if err != nil {
		return false, err
	}
	return twoFA != nil && twoFA.IsEnabled, nil
}

func (t *TwoFA) updateUsageState() error {
	if t.Id == 0 {
		return errors.New("2FA record ID is empty")
	}
	return DB.Model(&TwoFA{}).Where("id = ?", t.Id).Updates(map[string]any{
		"failed_attempts": t.FailedAttempts,
		"locked_until":    t.LockedUntil,
		"last_used_at":    t.LastUsedAt,
	}).Error
}

// ResetFailedAttempts 重置失败尝试次数
func (t *TwoFA) ResetFailedAttempts() error {
	t.FailedAttempts = 0
	t.LockedUntil = nil
	return t.updateUsageState()
}

type twoFALockedError struct{}

func (twoFALockedError) Error() string { return "Two-factor authentication is temporarily locked." }
func (twoFALockedError) Unwrap() error { return ErrPasswordVerificationLocked }

// ErrTwoFALocked indicates the account's 2FA verification is temporarily locked
// due to consecutive failed attempts (DEC-045 / 10.2 #7).
var ErrTwoFALocked error = twoFALockedError{}

// IncrementFailedAttempts increases consecutive failed 2FA attempts atomically
// under a row lock and applies a temporary lockout once MaxFailAttempts is reached.
func (t *TwoFA) IncrementFailedAttempts() error {
	if t.Id == 0 {
		return errors.New("2FA record ID is empty")
	}
	var current TwoFA
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id", "failed_attempts", "locked_until").First(&current, t.Id).Error; err != nil {
			return err
		}
		return current.incrementFailedAttemptsWithTx(tx, time.Now())
	})
	if err == nil {
		t.FailedAttempts = current.FailedAttempts
		t.LockedUntil = current.LockedUntil
	}
	return err
}

// The caller holds this factor's row lock, including during the comparison.
func (t *TwoFA) incrementFailedAttemptsWithTx(tx *gorm.DB, now time.Time) error {
	if t.LockedUntil != nil && now.Before(*t.LockedUntil) {
		return nil
	}
	nextFailedAttempts := t.FailedAttempts + 1
	var nextLockedUntil *time.Time
	if t.LockedUntil != nil {
		// The previous lockout expired; start a fresh attempt window.
		nextFailedAttempts = 1
	}
	if nextFailedAttempts >= common.MaxFailAttempts {
		lockUntil := now.Add(time.Duration(common.LockoutDuration) * time.Second)
		nextLockedUntil = &lockUntil
	}
	if err := tx.Model(&TwoFA{}).Where("id = ?", t.Id).Updates(map[string]any{
		"failed_attempts": nextFailedAttempts,
		"locked_until":    nextLockedUntil,
	}).Error; err != nil {
		return err
	}
	t.FailedAttempts = nextFailedAttempts
	t.LockedUntil = nextLockedUntil
	return nil
}

// IsLocked reports whether this 2FA factor is currently under temporary lockout.
func (t *TwoFA) IsLocked() bool {
	if t == nil || t.LockedUntil == nil {
		return false
	}
	return time.Now().Before(*t.LockedUntil)
}

func (t *TwoFA) refreshLockState() error {
	if t == nil || t.Id == 0 {
		return nil
	}
	var current TwoFA
	if err := DB.Select("id", "failed_attempts", "locked_until").First(&current, t.Id).Error; err != nil {
		return err
	}
	t.FailedAttempts = current.FailedAttempts
	t.LockedUntil = current.LockedUntil
	return nil
}

func twoFABackupCodeID(userId, seq int) int {
	return (userId << 8) | (seq & 0xff)
}

func replaceBackupCodesWithTx(tx *gorm.DB, userId int, codes []string) error {
	now := time.Now()
	stored := make(AdtyJSONSlice[twoFABackupCodeStored], 0, len(codes))
	for i, code := range codes {
		hashedCode, err := common.HashBackupCode(code)
		if err != nil {
			return err
		}
		stored = append(stored, twoFABackupCodeStored{
			Id:        twoFABackupCodeID(userId, i+1),
			CodeHash:  hashedCode,
			IsUsed:    false,
			CreatedAt: now,
		})
	}
	return tx.Model(&TwoFA{}).Where("user_id = ?", userId).Update("backup_codes", stored).Error
}

// ReplaceBackupCodesWithAuthVersion atomically replaces the factor's recovery
// credentials and advances the user's authentication version.
func ReplaceBackupCodesWithAuthVersion(userId int, codes []string) error {
	return replaceBackupCodesWithAuthVersion(userId, codes, nil)
}

func ReplaceBackupCodesForSession(identity AuthSessionIdentity, codes []string) error {
	return replaceBackupCodesWithAuthVersion(identity.UserID, codes, &identity)
}

func replaceBackupCodesWithAuthVersion(userId int, codes []string, identity *AuthSessionIdentity) error {
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if identity != nil {
			if err := ValidateAuthSessionWithTx(tx, *identity); err != nil {
				return err
			}
		} else if err := lockForUpdate(tx).Select("id").First(&User{}, userId).Error; err != nil {
			return err
		}
		var enabled TwoFA
		if err := lockForUpdate(tx).Where("user_id = ? AND is_enabled = ?", userId, true).First(&enabled).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTwoFANotEnabled
			}
			return err
		}
		if _, err := IncrementUserAuthVersionWithTx(tx, userId); err != nil {
			return err
		}
		if _, err := DeleteUserAccessTokensWithTx(tx, userId); err != nil {
			return err
		}
		return replaceBackupCodesWithTx(tx, userId, codes)
	}); err != nil {
		return err
	}
	return publishCommittedTwoFA(userId)
}

// ValidateBackupCode 验证并使用备用码。登录链路不要走这里：核销必须和会话提交在同一个事务里。
func ValidateBackupCode(userId int, code string) (bool, error) {
	if !common.ValidateBackupCode(code) {
		return false, errors.New("the verification code or backup code is incorrect")
	}
	var id int
	err := DB.Transaction(func(tx *gorm.DB) error {
		consumed, err := ConsumeUnusedBackupCodeWithTx(tx, userId, code)
		id = consumed
		return err
	})
	if err != nil {
		return false, err
	}
	return id > 0, nil
}

// MatchUnusedBackupCode 只判断备用码是否还能用，不核销。
func MatchUnusedBackupCode(userId int, code string) (bool, error) {
	if userId <= 0 || !common.ValidateBackupCode(code) {
		return false, nil
	}
	id, err := findUnusedBackupCodeID(DB, userId, code)
	return id > 0, err
}

// ConsumeUnusedBackupCodeWithTx 在调用方事务里核销一枚未使用的备用码。
// 返回核销项的 id；没有匹配或已经被别的事务核销时返回 0。
func ConsumeUnusedBackupCodeWithTx(tx *gorm.DB, userId int, code string) (int, error) {
	if tx == nil || userId <= 0 || !common.ValidateBackupCode(code) {
		return 0, nil
	}
	normalizedCode := common.NormalizeBackupCode(code)
	var rows []TwoFA
	if err := lockForUpdate(tx).Select("id", "user_id", "backup_codes", "locked_until").Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) > 0 && rows[0].LockedUntil != nil && time.Now().Before(*rows[0].LockedUntil) {
		return 0, ErrTwoFALocked
	}
	if len(rows) == 0 || len(rows[0].BackupCodes) == 0 {
		return 0, nil
	}
	codes := append(AdtyJSONSlice[twoFABackupCodeStored](nil), rows[0].BackupCodes...)
	for i := range codes {
		if codes[i].IsUsed {
			continue
		}
		if !common.ValidatePasswordAndHash(normalizedCode, codes[i].CodeHash) {
			continue
		}
		now := time.Now()
		codes[i].IsUsed = true
		codes[i].UsedAt = &now
		if codes[i].Id <= 0 {
			codes[i].Id = twoFABackupCodeID(userId, i+1)
		}
		result := tx.Model(&TwoFA{}).
			Where("id = ?", rows[0].Id).
			Update("backup_codes", codes)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected != 1 {
			return 0, nil
		}
		return codes[i].Id, nil
	}
	return 0, nil
}

// ReleaseConsumedBackupCodeWithTx 把已核销的备用码改回未使用。只在对应会话没有留下时调用。
func ReleaseConsumedBackupCodeWithTx(tx *gorm.DB, id int) error {
	if tx == nil || id <= 0 {
		return nil
	}
	userId := id >> 8
	if userId <= 0 {
		return nil
	}
	var rows []TwoFA
	if err := lockForUpdate(tx).Select("id", "user_id", "backup_codes").Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 || len(rows[0].BackupCodes) == 0 {
		return nil
	}
	codes := append(AdtyJSONSlice[twoFABackupCodeStored](nil), rows[0].BackupCodes...)
	changed := false
	for i := range codes {
		if codes[i].Id == id && codes[i].IsUsed {
			codes[i].IsUsed = false
			codes[i].UsedAt = nil
			changed = true
			break
		}
	}
	if !changed {
		return nil
	}
	return tx.Model(&TwoFA{}).Where("id = ?", rows[0].Id).Update("backup_codes", codes).Error
}

// ResetTwoFAUsageWithTx 在核销备用码的同一事务里清掉失败次数。
func ResetTwoFAUsageWithTx(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return ErrTwoFANotEnabled
	}
	now := time.Now()
	result := tx.Model(&TwoFA{}).Where("user_id = ? AND is_enabled = ?", userId, true).Updates(map[string]any{
		"failed_attempts": 0,
		"locked_until":    nil,
		"last_used_at":    now,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrTwoFANotEnabled
	}
	return nil
}

func findUnusedBackupCodeID(tx *gorm.DB, userId int, code string) (int, error) {
	normalizedCode := common.NormalizeBackupCode(code)
	var rows []TwoFA
	if err := tx.Select("id", "backup_codes").Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	for i, bc := range rows[0].BackupCodes {
		if bc.IsUsed {
			continue
		}
		if common.ValidatePasswordAndHash(normalizedCode, bc.CodeHash) {
			if bc.Id > 0 {
				return bc.Id, nil
			}
			return twoFABackupCodeID(userId, i+1), nil
		}
	}
	return 0, nil
}

// GetUnusedBackupCodeCount 获取未使用的备用码数量
func GetUnusedBackupCodeCount(userId int) (int, error) {
	var rows []TwoFA
	if err := DB.Select("id", "backup_codes").Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	count := 0
	for _, bc := range rows[0].BackupCodes {
		if !bc.IsUsed {
			count++
		}
	}
	return count, nil
}

// DisableTwoFAWithAuthVersion atomically removes the factor and invalidates
// every access token issued against the previous security configuration.
func DisableTwoFAWithAuthVersion(userId int) error {
	return disableTwoFAWithAuthVersion(userId, nil, common.RoleRootUser, false, nil, nil)
}

func DisableTwoFAWithAuthVersionForActor(userId int, actorRole int, denyAdminTarget bool, actorID ...int) error {
	return disableTwoFAWithAuthVersion(userId, nil, actorRole, denyAdminTarget, nil, nil, actorID...)
}

func DisableTwoFAWithAuthVersionForActorWithAudit(userId int, actorRole int, denyAdminTarget bool, auditEvent *AuditLog, actorID ...int) error {
	return disableTwoFAWithAuthVersion(userId, nil, actorRole, denyAdminTarget, auditEvent, nil, actorID...)
}

func DisableTwoFAWithAuthVersionForActorWithAuditAndHook(userId int, actorRole int, denyAdminTarget bool, auditEvent *AuditLog, onTx func(tx *gorm.DB, isSiteOwner bool) error, actorID ...int) error {
	return disableTwoFAWithAuthVersion(userId, nil, actorRole, denyAdminTarget, auditEvent, onTx, actorID...)
}

func DisableTwoFAForSession(identity AuthSessionIdentity) error {
	return disableTwoFAWithAuthVersion(identity.UserID, &identity, 0, false, nil, nil)
}

func disableTwoFAWithAuthVersion(userId int, identity *AuthSessionIdentity, actorRole int, denyAdminTarget bool, auditEvent *AuditLog, onTx func(tx *gorm.DB, isSiteOwner bool) error, actorIDs ...int) error {
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := PreLockScopedEmployeeRowsTx(tx, userId); err != nil {
			return err
		}
		var actorID int
		if len(actorIDs) > 0 {
			actorID = actorIDs[0]
		}
		if actorID > 0 {
			ids := []int{userId, actorID}
			slices.Sort(ids)
			ids = slices.Compact(ids)
			var users []User
			if err := lockForUpdate(tx).Select("id", "role", "status").Where("id IN ?", ids).Order("id ASC").Find(&users).Error; err != nil {
				return err
			}
			var actor, target User
			for _, user := range users {
				if user.Id == actorID {
					actor = user
				}
				if user.Id == userId {
					target = user
				}
			}
			if actor.Id == 0 || actor.Status != common.UserStatusEnabled || actor.Role != actorRole {
				return ErrUserQuotaPermission
			}
			if target.Role == common.RoleRootUser && actorID != userId {
				var factor TwoFA
				if err := tx.Where("user_id = ? AND is_enabled = ?", actorID, true).Limit(1).Find(&factor).Error; err != nil {
					return err
				}
				if factor.Id == 0 {
					return ErrRootTwoFARequired
				}
			}
		}
		var prevAuthVersion int64
		isSiteOwner := false
		if identity != nil {
			if err := ValidateAuthSessionWithTx(tx, *identity); err != nil {
				return err
			}
			var target User
			if err := lockForUpdate(tx).Select("id", "auth_version").First(&target, userId).Error; err != nil {
				return err
			}
			prevAuthVersion = target.AuthVersion
		} else {
			var target User
			if err := lockForUpdate(tx).Select("id", "role", "auth_version").First(&target, userId).Error; err != nil {
				return err
			}
			if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= target.Role {
				return ErrUserQuotaPermission
			}
			if denyAdminTarget && target.Role >= common.RoleAdminUser {
				return ErrAdminTargetSessionRequired
			}
			var ownerErr error
			isSiteOwner, ownerErr = AdtyIsAnySiteOwnerTx(tx, userId)
			if ownerErr != nil {
				return ownerErr
			}
			if isSiteOwner && actorRole > 0 && actorRole != common.RoleRootUser {
				return ErrSiteOwnerRootRequired
			}
			prevAuthVersion = target.AuthVersion
		}
		var twoFA TwoFA
		if err := lockForUpdate(tx).Where("user_id = ? AND is_enabled = ?", userId, true).First(&twoFA).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTwoFANotEnabled
			}
			return err
		}
		nextAuthVersion, err := IncrementUserAuthVersionWithTx(tx, userId)
		if err != nil {
			return err
		}
		if err := SyncStaffAndTeamDisabledAuthVersionTx(tx, userId, prevAuthVersion, nextAuthVersion); err != nil {
			return err
		}
		if _, err := DeleteUserAccessTokensWithTx(tx, userId); err != nil {
			return err
		}
		if err := tx.Unscoped().Delete(&twoFA).Error; err != nil {
			return err
		}
		if onTx != nil {
			if err := onTx(tx, isSiteOwner); err != nil {
				return err
			}
		}
		if auditEvent != nil {
			return AppendAuditIntentTx(tx, *auditEvent)
		}
		return nil
	}); err != nil {
		return err
	}
	return publishCommittedTwoFA(userId)
}

// ErrTOTPReplay 表示这枚验证码对应的时间步已经用过。
var ErrTOTPReplay = errors.New("this verification code was already used")

// ClaimTOTPStepWithTx 在调用方事务里记下已接受的时间步。时间步不比库里的新就返回 ErrTOTPReplay。
func ClaimTOTPStepWithTx(tx *gorm.DB, userId int, step int64) error {
	_, err := ClaimTOTPStepWithPrevTx(tx, userId, step)
	return err
}

// ClaimTOTPStepWithPrevTx locks the user's 2FA row, verifies step > last_totp_step,
// records step, and returns the previous last_totp_step so an abandoned login can
// restore the prior anti-replay watermark instead of resetting it to 0.
func ClaimTOTPStepWithPrevTx(tx *gorm.DB, userId int, step int64) (int64, error) {
	if tx == nil || userId <= 0 || step <= 0 {
		return 0, ErrTOTPReplay
	}
	var rows []TwoFA
	if err := lockForUpdate(tx).Select("id", "is_enabled", "last_totp_step", "locked_until").
		Where("user_id = ?", userId).Limit(1).Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 || !rows[0].IsEnabled {
		return 0, ErrTOTPReplay
	}
	if rows[0].LockedUntil != nil && time.Now().Before(*rows[0].LockedUntil) {
		return 0, ErrTwoFALocked
	}
	if rows[0].LastTOTPStep >= step {
		return 0, ErrTOTPReplay
	}
	prevStep := rows[0].LastTOTPStep
	now := time.Now()
	result := tx.Model(&TwoFA{}).
		Where("id = ? AND is_enabled = ? AND COALESCE(last_totp_step, 0) < ?", rows[0].Id, true, step).
		Updates(map[string]any{
			"last_totp_step":  step,
			"failed_attempts": 0,
			"locked_until":    nil,
			"last_used_at":    now,
		})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 {
		return 0, ErrTOTPReplay
	}
	return prevStep, nil
}

// ReleaseTOTPStepWithTx 在会话没有留下时，把这次记下的时间步清掉。
func ReleaseTOTPStepWithTx(tx *gorm.DB, userId int, step int64) error {
	return RestoreTOTPStepWithTx(tx, userId, step, 0)
}

// RestoreTOTPStepWithTx restores last_totp_step to prevStep only if it still
// matches the abandoned step, preserving anti-replay protection for prior codes.
func RestoreTOTPStepWithTx(tx *gorm.DB, userId int, step, prevStep int64) error {
	if tx == nil || userId <= 0 || step <= 0 {
		return nil
	}
	if prevStep < 0 || prevStep >= step {
		prevStep = 0
	}
	return tx.Exec(
		"UPDATE two_fas SET last_totp_step = ? WHERE user_id = ? AND last_totp_step = ?",
		prevStep, userId, step,
	).Error
}

func twoFASecretPurpose(userID int) string {
	return fmt.Sprintf("twofa:%d:secret", userID)
}

// SealTwoFASecret seals a user's TOTP seed for storage. The seal is bound to the
// user, so a sealed seed copied onto another account does not open there.
func SealTwoFASecret(userID int, secret string) (string, error) {
	return SealAdtyPurposeSecret(twoFASecretPurpose(userID), secret)
}

// OpenSecret decrypts a sealed TOTP seed without mutating the database on read.
func (t *TwoFA) OpenSecret(_ *gorm.DB) (string, error) {
	if t == nil || strings.TrimSpace(t.Secret) == "" {
		return "", errors.New("2FA secret is empty")
	}
	purpose := twoFASecretPurpose(t.UserId)
	if strings.HasPrefix(t.Secret, "adty:secret:") {
		return OpenAdtyPurposeSecret(purpose, t.Secret)
	}
	return "", ErrTwoFASecretNotSealed
}

// CheckTOTPStep serializes the real comparison with its failure accounting.
// A matched step remains unclaimed until the caller commits its session/proof.
func (t *TwoFA) CheckTOTPStep(code string) (int64, error) {
	return t.verifyTOTPStep(code, false)
}

// verifyTOTPStep uses only the factor lock; result transactions acquire their
// user/session locks separately and recheck the factor when claiming the step.
func (t *TwoFA) verifyTOTPStep(code string, claim bool) (int64, error) {
	if t == nil || t.Id <= 0 || t.UserId <= 0 {
		return 0, ErrTwoFANotEnabled
	}
	var current TwoFA
	var step int64
	var verificationErr error
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Select("id", "user_id", "secret", "is_enabled", "failed_attempts", "locked_until", "last_totp_step").
			Where("id = ? AND user_id = ?", t.Id, t.UserId).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTwoFANotEnabled
			}
			return err
		}
		if !current.IsEnabled {
			return ErrTwoFANotEnabled
		}
		now := time.Now()
		if current.LockedUntil != nil && now.Before(*current.LockedUntil) {
			verificationErr = ErrTwoFALocked
			return nil
		}
		plainSecret, err := current.OpenSecret(tx)
		if err != nil {
			return err
		}
		var matched bool
		step, matched = common.MatchTOTPStep(plainSecret, code, now)
		if !matched {
			step = 0
			if err := current.incrementFailedAttemptsWithTx(tx, now); err != nil {
				return err
			}
			if current.IsLocked() {
				verificationErr = ErrTwoFALocked
			}
			// Commit the failed comparison even when it creates the lockout.
			return nil
		}
		if claim {
			return ClaimTOTPStepWithTx(tx, current.UserId, step)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	t.FailedAttempts = current.FailedAttempts
	t.LockedUntil = current.LockedUntil
	if verificationErr != nil {
		return 0, verificationErr
	}
	return step, nil
}

// ValidateTOTPAndUpdateUsage 验证TOTP并更新使用记录。同一时间步只能成功一次。
func (t *TwoFA) ValidateTOTPAndUpdateUsage(code string) (bool, error) {
	step, err := t.verifyTOTPStep(code, true)
	if errors.Is(err, ErrTOTPReplay) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if step == 0 {
		return false, nil
	}
	now := time.Now()
	t.FailedAttempts = 0
	t.LockedUntil = nil
	t.LastUsedAt = &now
	t.LastTOTPStep = step
	return true, nil
}

// ValidateBackupCodeAndUpdateUsage 验证备用码并更新使用记录
func (t *TwoFA) ValidateBackupCodeAndUpdateUsage(code string) (bool, error) {
	if err := t.refreshLockState(); err != nil {
		return false, err
	}
	if t.IsLocked() {
		return false, ErrTwoFALocked
	}
	// 验证备用码
	valid, err := ValidateBackupCode(t.UserId, code)
	if err != nil {
		return false, err
	}

	if !valid {
		if err := t.IncrementFailedAttempts(); err != nil {
			return false, err
		}
		if t.IsLocked() {
			return false, ErrTwoFALocked
		}
		return false, nil
	}

	// 验证成功，重置失败次数并更新最后使用时间
	now := time.Now()
	t.FailedAttempts = 0
	t.LockedUntil = nil
	t.LastUsedAt = &now

	if err := t.updateUsageState(); err != nil {
		return false, err
	}

	return true, nil
}

// GetTwoFAStats 获取2FA统计信息（管理员使用，排除已软删除用户）
func GetTwoFAStats() (map[string]any, error) {
	var totalUsers, enabledUsers int64

	// 总用户数
	if err := DB.Model(&User{}).Count(&totalUsers).Error; err != nil {
		return nil, err
	}

	// 启用2FA的活跃用户数
	if err := DB.Model(&TwoFA{}).
		Joins("JOIN users ON users.id = two_fas.user_id AND users.deleted_at IS NULL").
		Where("two_fas.is_enabled = ?", true).
		Count(&enabledUsers).Error; err != nil {
		return nil, err
	}

	enabledRate := float64(0)
	if totalUsers > 0 {
		enabledRate = float64(enabledUsers) / float64(totalUsers) * 100
	}

	return map[string]any{
		"total_users":   totalUsers,
		"enabled_users": enabledUsers,
		"enabled_rate":  fmt.Sprintf("%.1f%%", enabledRate),
	}, nil
}
