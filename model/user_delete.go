package model

import (
	"context"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"strings"
	"time"
)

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

// Stable transaction setting keys used to coordinate AdtySite pre-locking across
// AdtyPreLockUserDeleteHook and forfeitUserAssetsOnDeleteTx without ever
// locking AdtySite after User / ReferralCommission. InstanceSet is unsuitable:
// it clones Statements and scopes keys to their changing pointer identities.
const (
	AdtyUserDeletePreLockedSitesKey = "adty_user_delete_prelocked_sites"
	AdtyUserDeleteExtraSitesKey     = "adty_user_delete_extra_sites"
)

// AdtyUserDeleteRetrySiteError signals that a concurrent transaction created
// a new site-scoped batch or commission for the deleting user after
// AdtyPreLockUserDeleteHook ran; the outer transaction retries with SiteIDs pre-locked.
type AdtyUserDeleteRetrySiteError struct {
	SiteIDs []int
}

func (e *AdtyUserDeleteRetrySiteError) Error() string {
	return "adty: retry user delete with additional pre-locked sites"
}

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

// DisableDeletedUserAffiliatesWithTx disables main-site and subsite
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

func (user *User) Delete() (int64, error) {
	return user.delete(nil)
}

func DeleteUserForSession(identity AuthSessionIdentity) (int64, error) {
	return DeleteUserForSessionWithOptions(identity, false)
}

func DeleteUserForSessionWithOptions(identity AuthSessionIdentity, waiveAssets bool) (int64, error) {
	user := User{Id: identity.UserID}
	return user.deleteWithOptions(&identity, identity.UserID, 0, false, "user_self_delete", waiveAssets)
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
		"telegram_id":  "",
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
	if user.Email != "" || user.DisplayName != "" || user.TelegramId != "" {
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
		AdtySiteStatusActive, AdtySiteStatusClosing, AdtySiteStatusDeleting,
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
			Where("site_id = 0 AND user_id = ?", userId).
			Updates(map[string]any{
				"status":              ReferralAffiliateStatusDisabled,
				"acquisition_enabled": false,
				"disabled_at":         now,
			}).Error; err != nil {
			return err
		}
		if err := tx.Model(&ReferralAffiliate{}).
			Where("site_id > 0 AND user_id = ?", userId).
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
			disabledRow := FromAdtySiteReferralAffiliate(AdtySiteReferralAffiliate{
				SiteId:            u.SiteId,
				UserId:            userId,
				Status:            AdtySiteAffiliateStatusDisabled,
				SettlementEnabled: false,
				WithdrawalEnabled: false,
				DisabledAt:        now,
				CreatedAt:         now,
			})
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

func (user *User) deleteWithOptions(identity *AuthSessionIdentity, actorID int, actorRole int, denyAdminTarget bool, reason string, waiveAssetsOpt ...bool) (int64, error) {
	waiveAssets := false
	if len(waiveAssetsOpt) > 0 {
		waiveAssets = waiveAssetsOpt[0]
	}
	if user.Id == 0 {
		return 0, common.NewMessage("ID is empty!")
	}
	var nextAuthVersion int64
	var revokedAccessTokens int64
	var postEffects AdtyUserDeletePostEffects
	extraSites := map[int]struct{}{}
	var txErr error
	for attempt := 0; attempt < 3; attempt++ {
		nextAuthVersion = 0
		revokedAccessTokens = 0
		postEffects = AdtyUserDeletePostEffects{}
		txErr = DB.Transaction(func(tx *gorm.DB) error {
			if len(extraSites) > 0 {
				tx.Statement.Settings.Store(AdtyUserDeleteExtraSitesKey, extraSites)
			}
			// R5-008: Pre-lock AdtySite -> AdtyTeam / AdtyTeamMember rows BEFORE ValidateAuthSessionWithTx
			// locks users(user.Id), preserving canonical adty_sites -> adty_teams -> adty_team_members -> users order.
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
			// Lock and disable ReferralAffiliate rows BEFORE forfeitUserAssetsOnDeleteTx locks
			// ReferralCommission / AdtyAccount, matching canonical Lock Order #8
			// (AdtySite -> User -> ReferralAffiliate -> ReferralCommission -> AdtyAccount).
			if err := disableDeletedUserAffiliatesTx(tx, user.Id); err != nil {
				return err
			}
			if identity != nil {
				if err := forfeitUserAssetsOnDeleteTx(tx, user.Id, waiveAssets); err != nil {
					return err
				}
			} else {
				// R2-P1-02: Admin deletion must also release subsite operating principal,
				// gift holds, and commission holds so deleting a customer with balance never
				// strands frozen owner funds or triggers permanent operating balance gaps.
				// Only Root may forfeit remaining assets; other administrators are refused.
				if err := forfeitUserAssetsForAdminDeleteTx(tx, user.Id, actorID, actorRole); err != nil {
					return err
				}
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
			if err := clearSoftDeletedUserAuthArtifactsTx(tx, user.Id); err != nil {
				return err
			}
			if err := releaseSoftDeletedIdentity(tx, user.Id); err != nil {
				return err
			}
			return tx.Delete(user).Error
		})
		var retryErr *AdtyUserDeleteRetrySiteError
		if errors.As(txErr, &retryErr) && len(retryErr.SiteIDs) > 0 {
			for _, sid := range retryErr.SiteIDs {
				if sid > 0 {
					extraSites[sid] = struct{}{}
				}
			}
			continue
		}
		break
	}
	if txErr != nil {
		return 0, txErr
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
	extraSites := map[int]struct{}{}
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		tokens = nil
		deletedAuthVersion = 0
		revokedAccessTokens = 0
		postEffects = AdtyUserDeletePostEffects{}
		err = DB.Transaction(func(tx *gorm.DB) error {
			if len(extraSites) > 0 {
				tx.Statement.Settings.Store(AdtyUserDeleteExtraSitesKey, extraSites)
			}
			// R6-007: Pre-lock AdtySite -> AdtyTeam / AdtyTeamMember / affected User rows in canonical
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
			if err := forfeitUserAssetsForAdminDeleteTx(tx, user.Id, actorID, actorRole); err != nil {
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
		var retryErr *AdtyUserDeleteRetrySiteError
		if errors.As(err, &retryErr) && len(retryErr.SiteIDs) > 0 {
			for _, sid := range retryErr.SiteIDs {
				if sid > 0 {
					extraSites[sid] = struct{}{}
				}
			}
			continue
		}
		break
	}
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

func clearSoftDeletedUserAuthArtifactsTx(tx *gorm.DB, userId int) error {
	for _, artifact := range []any{
		&TwoFA{},
		&AuthFlow{},
	} {
		hasTable, err := AdtyTableExists(tx, artifact)
		if err != nil {
			return err
		}
		if !hasTable {
			continue
		}
		if err := tx.Unscoped().Where("user_id = ?", userId).Delete(artifact).Error; err != nil {
			return err
		}
	}
	return nil
}

func deleteUserAuthenticationData(tx *gorm.DB, userId int) error {
	for _, extra := range []any{
		&AdtyUserInboxState{},
	} {
		hasTable, err := AdtyTableExists(tx, extra)
		if err != nil {
			return err
		}
		if !hasTable {
			continue
		}
		if err := tx.Unscoped().Where("user_id = ?", userId).Delete(extra).Error; err != nil {
			return err
		}
	}
	for _, authenticationData := range []any{
		&TwoFA{},
		&UserSession{},
		&AuthFlow{},
		&Token{},
	} {
		if err := tx.Unscoped().Where("user_id = ?", userId).Delete(authenticationData).Error; err != nil {
			return err
		}
	}
	return nil
}
