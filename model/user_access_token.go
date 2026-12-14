package model

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	AccessTokenPrefix                    = "nap_"
	AccessTokenSessionPrefix             = "pat:"
	AccessTokenSessionVersion            = 1
	AccessTokenScopeVersion              = 2
	AccessTokenRefDisplayLen             = 12
	userAccessTokenCleanupBatchSize      = 500
	userAccessTokenTouchIntervalSecs     = 60
	PrivilegedAccessTokenMaxLifetimeSecs = 90 * 24 * 60 * 60
)

var (
	ErrAccessTokenNotFound     = errors.New("access token not found")
	ErrAccessTokenLimit        = errors.New("access token limit reached")
	ErrAccessTokenExpired      = errors.New("access token has expired")
	ErrAccessTokenExpiryPolicy = errors.New("Privileged access tokens must expire within 90 days.")
)

// UserAccessToken is a scoped dashboard personal access token. Only the
// SHA-256 fingerprint of the plaintext is stored in TokenHash (never serialized
// in JSON). TokenRef carries a truncated non-secret prefix for display and
// audit log filtering without exposing the full authentication lookup key.
type UserAccessToken struct {
	Id           int    `json:"id"`
	UserId       int    `json:"-" gorm:"index"`
	Name         string `json:"name" gorm:"type:varchar(64)"`
	TokenHash    string `json:"-" gorm:"type:varchar(64);uniqueIndex"`
	TokenRef     string `json:"token_ref" gorm:"-"`
	TokenHint    string `json:"token_hint" gorm:"type:varchar(8)"`
	Scopes       string `json:"-" gorm:"type:varchar(2048)"`
	ScopeVersion int    `json:"-" gorm:"not null;default:0"`
	ExpiresAt    int64  `json:"expires_at" gorm:"type:bigint;index"`
	LastUsedAt   int64  `json:"last_used_at" gorm:"type:bigint"`
	LastUsedIp   string `json:"last_used_ip" gorm:"type:varchar(64)"`
	CreatedAt    int64  `json:"created_at" gorm:"type:bigint"`
}

func (UserAccessToken) TableName() string {
	return "user_access_tokens"
}

// AccessTokenRefPrefix returns a truncated prefix of a stored token hash for
// safe UI display and audit filtering without exposing the full lookup digest.
func AccessTokenRefPrefix(hash string) string {
	hash = strings.TrimSpace(hash)
	if len(hash) <= AccessTokenRefDisplayLen {
		return hash
	}
	return hash[:AccessTokenRefDisplayLen]
}

func (token *UserAccessToken) populateTokenRef() {
	if token == nil {
		return
	}
	token.TokenRef = AccessTokenRefPrefix(token.TokenHash)
}

func (token *UserAccessToken) AfterFind(_ *gorm.DB) error {
	token.populateTokenRef()
	return nil
}

func (token *UserAccessToken) AfterCreate(_ *gorm.DB) error {
	token.populateTokenRef()
	return nil
}

// GetScopes returns the stored scope list; a malformed value grants nothing.
func (token *UserAccessToken) GetScopes() []string {
	if token == nil || token.Scopes == "" || token.ScopeVersion != 0 && token.ScopeVersion != AccessTokenScopeVersion {
		return nil
	}
	var scopes []string
	if err := common.UnmarshalJsonStr(token.Scopes, &scopes); err != nil {
		common.SysError(common.LogText("invalid access token scopes: %s", err.Error()))
		return nil
	}
	return scopes
}

func (token *UserAccessToken) SetScopes(scopes []string) error {
	data, err := common.Marshal(scopes)
	if err != nil {
		return err
	}
	token.Scopes = string(data)
	token.ScopeVersion = AccessTokenScopeVersion
	return nil
}

// Expired reports whether the token has an absolute expiry at or before now.
func (token *UserAccessToken) Expired(now int64) bool {
	return token.ExpiresAt > 0 && token.ExpiresAt <= now
}

// Archived owners retain financial/security capabilities, so the bound applies
// to every dedicated owner identity, including after its site closes.
func PrivilegedAccessTokenOwner(tx *gorm.DB, userID, role int) (bool, error) {
	if role >= common.RoleAdminUser {
		return true, nil
	}
	var count int64
	err := tx.Model(&AdtySite{}).Where("owner_user_id = ?", userID).Count(&count).Error
	return count > 0, err
}

// Existing long-lived tokens keep their original issuance time; a privilege
// change cannot restart their maximum lifetime.
func (token *UserAccessToken) ExpiredForPrivilege(now int64, privileged bool) bool {
	expiry := token.EffectiveExpiresAt(privileged)
	return expiry > 0 && expiry <= now
}

func (token *UserAccessToken) EffectiveExpiresAt(privileged bool) int64 {
	if !privileged {
		return token.ExpiresAt
	}
	if token.CreatedAt <= 0 || token.CreatedAt > math.MaxInt64-PrivilegedAccessTokenMaxLifetimeSecs {
		return 1
	}
	limit := token.CreatedAt + PrivilegedAccessTokenMaxLifetimeSecs
	if token.ExpiresAt <= 0 || token.ExpiresAt > limit {
		return limit
	}
	return token.ExpiresAt
}

func accessTokenDisplayPrivilege(userID int) (bool, error) {
	var owner User
	if err := DB.Select("id", "role").First(&owner, userID).Error; err != nil {
		return false, err
	}
	return PrivilegedAccessTokenOwner(DB, userID, owner.Role)
}

func FindUserAccessTokenByHash(hash string) (*UserAccessToken, error) {
	if hash == "" {
		return nil, nil
	}
	var token UserAccessToken
	err := DB.Where("token_hash = ?", hash).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &token, nil
}

func GetUserAccessToken(userID, id int) (*UserAccessToken, error) {
	var token UserAccessToken
	err := DB.Where("id = ? AND user_id = ?", id, userID).First(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrAccessTokenNotFound
	}
	if err != nil {
		return nil, err
	}
	privileged, err := accessTokenDisplayPrivilege(userID)
	if err != nil {
		return nil, err
	}
	token.ExpiresAt = token.EffectiveExpiresAt(privileged)
	return &token, nil
}

func ListUserAccessTokens(userID int) ([]UserAccessToken, error) {
	tokens := make([]UserAccessToken, 0)
	err := DB.Where("user_id = ?", userID).Order("created_at DESC").Order("id DESC").Find(&tokens).Error
	if err != nil || len(tokens) == 0 {
		return tokens, err
	}
	privileged, err := accessTokenDisplayPrivilege(userID)
	if err != nil {
		return nil, err
	}
	for i := range tokens {
		tokens[i].ExpiresAt = tokens[i].EffectiveExpiresAt(privileged)
	}
	return tokens, nil
}

// CreateUserAccessToken inserts a token while holding the owner's users row, so
// concurrent creates cannot exceed limit. Expired rows awaiting cleanup count.
func CreateUserAccessToken(identity AuthSessionIdentity, token *UserAccessToken, limit int) error {
	return createUserAccessToken(identity, token, limit, nil)
}

// CreateUserAccessTokenWithAudit persists the prepared security event in the
// credential transaction, independently of log-store delivery availability.
func CreateUserAccessTokenWithAudit(identity AuthSessionIdentity, token *UserAccessToken, limit int, event AuditLog) error {
	if event.UserId != identity.UserID || event.Action != "access_token.generate" || event.EventId == "" || event.Other.Op == nil || event.Other.Op.Params == nil {
		return ErrOfficialAuditIncomplete
	}
	return createUserAccessToken(identity, token, limit, &event)
}

func createUserAccessToken(identity AuthSessionIdentity, token *UserAccessToken, limit int, event *AuditLog) error {
	userID := identity.UserID
	if userID <= 0 || token == nil || token.TokenHash == "" {
		return ErrAccessTokenNotFound
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if _, isPAT := ParseAccessTokenSessionID(identity.SessionID); isPAT {
			return ErrUserSessionInactive
		}
		if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
			return err
		}
		var owner User
		if err := tx.Select("id", "role").First(&owner, userID).Error; err != nil {
			return err
		}
		privileged, err := PrivilegedAccessTokenOwner(tx, userID, owner.Role)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if privileged && (token.ExpiresAt <= now || token.ExpiresAt-now > PrivilegedAccessTokenMaxLifetimeSecs) {
			return ErrAccessTokenExpiryPolicy
		}
		var count int64
		if err := tx.Model(&UserAccessToken{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count >= int64(limit) {
			return ErrAccessTokenLimit
		}
		token.Id = 0
		token.UserId = userID
		token.ScopeVersion = AccessTokenScopeVersion
		token.CreatedAt = now
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		if event != nil {
			event.Other.Op.Params["token_id"] = token.Id
			return AppendAuditIntentTx(tx, *event)
		}
		return nil
	})
}

// UpdateUserAccessToken renames one token owned by userID and, when scopes is
// not nil, replaces its grant.
func UpdateUserAccessToken(userID, id int, name string, scopes []string) (*UserAccessToken, error) {
	updates := map[string]any{"name": name}
	if scopes != nil {
		var grant UserAccessToken
		if err := grant.SetScopes(scopes); err != nil {
			return nil, err
		}
		updates["scopes"] = grant.Scopes
		updates["scope_version"] = grant.ScopeVersion
	}
	result := DB.Model(&UserAccessToken{}).Where("id = ? AND user_id = ?", id, userID).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	token, err := GetUserAccessToken(userID, id)
	if err != nil {
		return nil, err
	}
	return token, nil
}

// DeleteUserAccessToken hard-deletes one token owned by userID and returns the
// deleted row for auditing.
func DeleteUserAccessToken(userID, id int) (*UserAccessToken, error) {
	var token UserAccessToken
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", id, userID).First(&token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAccessTokenNotFound
			}
			return err
		}
		return tx.Where("id = ? AND user_id = ?", id, userID).Delete(&UserAccessToken{}).Error
	})
	if err != nil {
		return nil, err
	}
	return &token, nil
}

func DeleteUserAccessTokensWithTx(tx *gorm.DB, userID int) (int64, error) {
	result := tx.Where("user_id = ?", userID).Delete(&UserAccessToken{})
	return result.RowsAffected, result.Error
}

// TouchUserAccessToken records the last use at most once per interval per token.
func TouchUserAccessToken(id int, ip string, now int64) error {
	if len(ip) > 64 {
		ip = ip[:64]
	}
	return DB.Model(&UserAccessToken{}).
		Where("id = ? AND last_used_at < ?", id, now-userAccessTokenTouchIntervalSecs).
		Updates(map[string]any{"last_used_at": now, "last_used_ip": ip}).Error
}

// DeleteExpiredUserAccessTokens removes tokens that expired before the cutoff.
// Tokens that never expire are kept.
func DeleteExpiredUserAccessTokens(before int64) error {
	for {
		var ids []int
		if err := DB.Model(&UserAccessToken{}).
			Where("expires_at > 0 AND expires_at < ?", before).
			Order("id").Limit(userAccessTokenCleanupBatchSize).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := DB.Where("id IN ?", ids).Delete(&UserAccessToken{}).Error; err != nil {
			return err
		}
		if len(ids) < userAccessTokenCleanupBatchSize {
			return nil
		}
	}
}

// AccessTokenHint is the last four characters of a token, shown so users can
// tell their tokens apart. PostgreSQL pads legacy CHAR(32) values with spaces.
func AccessTokenHint(token string) string {
	token = strings.TrimRight(token, " ")
	if len(token) <= 4 {
		return ""
	}
	return token[len(token)-4:]
}

// AccessTokenSessionID is the step-up session identifier bound to a token.
// Browser session IDs are UUIDs and can never carry this prefix.
func AccessTokenSessionID(id int) string {
	return AccessTokenSessionPrefix + strconv.Itoa(id)
}

func ParseAccessTokenSessionID(sid string) (int, bool) {
	raw, ok := strings.CutPrefix(sid, AccessTokenSessionPrefix)
	if !ok {
		return 0, false
	}
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 || strconv.Itoa(id) != raw {
		return 0, false
	}
	return id, true
}

// ValidateAccessTokenIdentity checks a token-bound step-up identity without
// taking locks, for use before issuing a verification proof.
func ValidateAccessTokenIdentity(identity AuthSessionIdentity) error {
	tokenID, ok := ParseAccessTokenSessionID(identity.SessionID)
	if !ok {
		return ErrUserSessionInactive
	}
	return checkAccessTokenIdentity(DB, tokenID, identity, false)
}

func validateAccessTokenIdentityWithTx(tx *gorm.DB, tokenID int, identity AuthSessionIdentity) error {
	return checkAccessTokenIdentity(tx, tokenID, identity, true)
}

// checkAccessTokenIdentity locks users before user_access_tokens, matching
// CreateUserAccessToken, and reports every mismatch as an inactive session.
func checkAccessTokenIdentity(tx *gorm.DB, tokenID int, identity AuthSessionIdentity, lock bool) error {
	if identity.UserID <= 0 || identity.UserAuthVersion <= 0 || identity.SessionVersion != AccessTokenSessionVersion {
		return ErrUserSessionInactive
	}
	query := tx
	if lock {
		query = lockForUpdate(tx)
	}
	var user User
	if err := query.Select("id", "role", "status", "auth_version").First(&user, identity.UserID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserSessionInactive
		}
		return err
	}
	if user.Status != common.UserStatusEnabled || user.AuthVersion != identity.UserAuthVersion {
		return ErrUserSessionInactive
	}
	query = tx
	if lock {
		query = lockForUpdate(tx)
	}
	var token UserAccessToken
	if err := query.Where("id = ? AND user_id = ?", tokenID, identity.UserID).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrUserSessionInactive
		}
		return err
	}
	privileged, err := PrivilegedAccessTokenOwner(tx, user.Id, user.Role)
	if err != nil {
		return err
	}
	if token.ExpiredForPrivilege(time.Now().Unix(), privileged) {
		return ErrUserSessionInactive
	}
	return nil
}
