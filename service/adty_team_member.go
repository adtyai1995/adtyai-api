package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TransferAdtyTeamLeader is refused. Closing a team does not appoint a new leader.
func TransferAdtyTeamLeader(int, int64, int) error {
	return ErrAdtyTeamLeaderFixed
}

func DisableAdtyTeamMember(leaderId int, teamId int64, memberUserId int) error {
	if memberUserId <= 0 || memberUserId == leaderId {
		return ErrAdtyTeamLeaderFixed
	}
	var independentDisabled bool
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		var member model.AdtyTeamMember
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ? AND status = ?", team.Id, memberUserId, model.AdtyTeamMemberActive).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || member.Role == model.AdtyTeamRoleLeader {
			return ErrAdtyTeamForbidden
		}
		status := model.AdtyTeamMemberLeft
		if member.IndependentEmployee {
			status = model.AdtyTeamMemberDisabled
			independentDisabled = true
		}
		if err := tx.Model(&member).Update("status", status).Error; err != nil {
			return err
		}
		if member.IndependentEmployee {
			// R3-021: Lock user first and only stamp disabled_auth_version if the user was
			// enabled before this disable, preventing a team leader from bypassing an admin ban.
			var targetUser model.User
			if err := model.AdtyLockForUpdate(tx).Select("id", "status", "auth_version").First(&targetUser, memberUserId).Error; err != nil {
				return err
			}
			wasEnabled := targetUser.Status == common.UserStatusEnabled
			if err := disableIndependentTeamEmployeeUserTx(tx, memberUserId); err != nil {
				return err
			}
			if wasEnabled {
				if err := tx.Model(&member).Update("disabled_auth_version", tx.Model(&model.User{}).Select("auth_version").Where("id = ?", memberUserId)).Error; err != nil {
					return err
				}
			}
		}
		if err := disableAdtyTeamMemberKeysTx(tx, team.Id, memberUserId); err != nil {
			return err
		}
		event, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team_member", strconv.Itoa(memberUserId), "adty.team.member.disable",
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": model.AdtyTeamMemberActive},
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": status})
		return err
	})
	if err != nil {
		return err
	}
	if independentDisabled {
		revokeTeamEmployeeSessionsBestEffort([]int{memberUserId}, "team_employee_disabled")
	}
	_ = model.InvalidateUserTokensCache(memberUserId)
	deliverAdtyCommittedAudit(event)
	return nil
}

// EnableAdtyTeamMember re-enables a previously disabled/removed team employee
// account on the same team without reviving deleted accounts or revoked keys.
func EnableAdtyTeamMember(leaderId int, teamId int64, memberUserId int) error {
	if memberUserId <= 0 || memberUserId == leaderId {
		return ErrAdtyTeamInvalid
	}
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		var member model.AdtyTeamMember
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ?", team.Id, memberUserId).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || !member.IndependentEmployee || member.Role == model.AdtyTeamRoleLeader || (member.Status != model.AdtyTeamMemberDisabled && member.Status != model.AdtyTeamMemberActive) || member.DeletedAt != 0 {
			return ErrAdtyTeamForbidden
		}
		if member.Status == model.AdtyTeamMemberActive {
			return nil
		}
		var user model.User
		if err := model.AdtyLockForUpdate(tx).First(&user, memberUserId).Error; err != nil {
			return err
		}
		if user.DeletedAt.Valid || user.SiteId != team.SiteId || user.StaffSiteId != 0 || user.Role != common.RoleCommonUser {
			return ErrAdtyTeamForbidden
		}
		if user.Status != common.UserStatusDisabled || member.DisabledAuthVersion == 0 || user.AuthVersion != member.DisabledAuthVersion {
			return ErrAdtyTeamForbidden
		}
		if err := rejectTeamStaffOrOwnerIdentityTx(tx, user.Id); err != nil {
			return err
		}
		if err := rejectActiveTeamMembership(tx, user.Id, team.Id); err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled {
			if _, err := model.IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
				return err
			}
			if err := tx.Model(&model.User{}).Where("id = ?", user.Id).Update("status", common.UserStatusEnabled).Error; err != nil {
				return err
			}
		}
		beforeStatus := member.Status
		if err := tx.Model(&member).Updates(map[string]any{"status": model.AdtyTeamMemberActive, "disabled_auth_version": 0}).Error; err != nil {
			return err
		}
		event, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team_member", strconv.Itoa(memberUserId), "adty.team.member.enable",
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": beforeStatus},
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": model.AdtyTeamMemberActive})
		return err
	})
	if err != nil {
		return err
	}
	_ = model.PublishUserAuthCache(memberUserId)
	if event.EventId != "" {
		deliverAdtyCommittedAudit(event)
	}
	return nil
}

// DeleteAdtyTeamMember permanently deletes a team employee sub-account from the
// active team, revoking its keys and disabling its login identity while keeping
// historical membership and billing records.
func DeleteAdtyTeamMember(leaderId int, teamId int64, memberUserId int) error {
	if memberUserId <= 0 || memberUserId == leaderId {
		return ErrAdtyTeamLeaderFixed
	}
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		var member model.AdtyTeamMember
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ?", team.Id, memberUserId).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || !member.IndependentEmployee || member.Role == model.AdtyTeamRoleLeader || member.Status == model.AdtyTeamMemberDeleted || member.DeletedAt != 0 {
			return ErrAdtyTeamForbidden
		}
		beforeStatus := member.Status
		now := time.Now().Unix()
		if err := tx.Model(&member).Updates(map[string]any{
			"status":     model.AdtyTeamMemberDeleted,
			"deleted_at": now,
		}).Error; err != nil {
			return err
		}
		if err := disableIndependentTeamEmployeeUserTx(tx, memberUserId); err != nil {
			return err
		}
		if err := disableAdtyTeamMemberKeysTx(tx, team.Id, memberUserId); err != nil {
			return err
		}
		event, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team_member", strconv.Itoa(memberUserId), "adty.team.member.delete",
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": beforeStatus},
			map[string]any{"team_id": teamId, "user_id": memberUserId, "status": model.AdtyTeamMemberDeleted})
		return err
	})
	if err != nil {
		return err
	}
	revokeTeamEmployeeSessionsBestEffort([]int{memberUserId}, "team_employee_deleted")
	_ = model.InvalidateUserTokensCache(memberUserId)
	deliverAdtyCommittedAudit(event)
	return nil
}

// ResetAdtyTeamEmployeePassword lets an active team's leader set a new password
// for one of its non-deleted independent employee sub-accounts and revokes that
// employee's existing sessions immediately.
func ResetAdtyTeamEmployeePassword(leaderId int, teamId int64, memberUserId int, password string) error {
	if leaderId <= 0 || teamId <= 0 || memberUserId <= 0 || memberUserId == leaderId {
		return ErrAdtyTeamForbidden
	}
	if err := common.ValidateNewAccountPassword(password); err != nil {
		return err
	}
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return err
	}
	var event model.AuditLog
	var memberUsername, memberEmail string
	var memberSiteID int
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		var member model.AdtyTeamMember
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ?", team.Id, memberUserId).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || !member.IndependentEmployee || member.Role == model.AdtyTeamRoleLeader || (member.Status != model.AdtyTeamMemberActive && member.Status != model.AdtyTeamMemberDisabled) || member.DeletedAt != 0 {
			return ErrAdtyTeamForbidden
		}
		// R2-031: Allow resetting password for disabled (non-deleted) independent employees too.
		var user model.User
		if err := model.AdtyLockForUpdate(tx).First(&user, memberUserId).Error; err != nil {
			return err
		}
		if user.SiteId != team.SiteId || user.StaffSiteId != 0 || user.Role != common.RoleCommonUser {
			return ErrAdtyTeamForbidden
		}
		memberUsername, memberEmail, memberSiteID = user.Username, user.Email, user.SiteId
		// R3-021: Only advance disabled_auth_version if the current disabled state was
		// owned by the team leader (matching prior disabled_auth_version), never after an admin ban.
		keepTeamDisabledVersion := member.Status == model.AdtyTeamMemberDisabled &&
			member.DisabledAuthVersion > 0 &&
			user.AuthVersion == member.DisabledAuthVersion
		nextVersion, err := model.IncrementUserAuthVersionWithTx(tx, memberUserId)
		if err != nil {
			return err
		}
		if _, err := model.DeleteUserAccessTokensWithTx(tx, memberUserId); err != nil {
			return err
		}
		if err := tx.Model(&model.User{}).Where("id = ?", memberUserId).Updates(map[string]any{
			"password":                hash,
			"access_token":            nil,
			"access_token_created_at": nil,
		}).Error; err != nil {
			return err
		}
		if keepTeamDisabledVersion {
			if err := tx.Model(&member).Update("disabled_auth_version", nextVersion).Error; err != nil {
				return err
			}
		}
		event, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team_member", strconv.Itoa(memberUserId), "adty.team.member.password_reset",
			map[string]any{"team_id": teamId, "user_id": memberUserId},
			map[string]any{"team_id": teamId, "user_id": memberUserId, "sessions_revoked": true})
		return err
	})
	if err != nil {
		return err
	}
	revokeTeamEmployeeSessionsBestEffort([]int{memberUserId}, "team_employee_password_reset")
	common.ClearAccountLoginFailures(memberUserId, memberUsername, memberEmail, memberSiteID)
	deliverAdtyCommittedAudit(event)
	return nil
}

// CreateAdtyTeamEmployee creates a dedicated team employee sub-account owned by
// the team's leader, isolated from site staff and ordinary reusable accounts.
func CreateAdtyTeamEmployee(leaderId int, teamId int64, username, password, displayName string) (*AdtyTeamMemberView, error) {
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	if leaderId <= 0 || teamId <= 0 || username == "" || strings.Contains(username, "@") || len(username) > 20 || !model.ValidateUsernameNoControl(username) || utf8.RuneCountInString(displayName) > 20 {
		return nil, ErrAdtyTeamInvalid
	}
	if err := common.Validate.StructPartial(&model.User{Username: username}, "Username"); err != nil {
		return nil, ErrAdtyTeamInvalid
	}
	if err := common.ValidateNewAccountPassword(password); err != nil {
		return nil, err
	}
	var view *AdtyTeamMemberView
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R10-12: Follow strict canonical lock order AdtySite -> AdtyTeam -> User
		// so employee creation cannot race with subsite closure/deactivation.
		var preTeam model.AdtyTeam
		if err := tx.Select("id", "site_id").First(&preTeam, teamId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTeamForbidden
			}
			return err
		}
		if err := lockActiveSiteForTeamTx(tx, preTeam.SiteId); err != nil {
			return err
		}
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.SiteId != preTeam.SiteId {
			return model.ErrSiteRegistrationUnavailable
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		user, member, err := createIndependentTeamEmployeeTx(tx, team, username, password, displayName)
		if err != nil {
			return err
		}
		view = &AdtyTeamMemberView{
			UserId:              user.Id,
			Username:            user.Username,
			Role:                member.Role,
			Status:              member.Status,
			IndependentEmployee: true,
		}
		event, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team_member", strconv.Itoa(user.Id), "adty.team.member.create", nil,
			map[string]any{"team_id": teamId, "user_id": user.Id, "username": user.Username, "independent_employee": true})
		return err
	})
	if err != nil {
		return nil, err
	}
	deliverAdtyCommittedAudit(event)
	return view, nil
}

// RegisterAdtyTeamEmployee consumes a one-time team invite code to register a
// new independent team employee sub-account bound to that team and its site.
func RegisterAdtyTeamEmployee(code, username, password, displayName string, requestedSiteID int) (*AdtyTeamMemberView, error) {
	code = strings.TrimSpace(code)
	username = strings.TrimSpace(username)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	if len(code) < 16 || len(code) > 128 || username == "" || strings.Contains(username, "@") || len(username) > 20 || !model.ValidateUsernameNoControl(username) || utf8.RuneCountInString(displayName) > 20 {
		return nil, ErrAdtyTeamInvalid
	}
	if err := common.Validate.StructPartial(&model.User{Username: username}, "Username"); err != nil {
		return nil, ErrAdtyTeamInvalid
	}
	if err := common.ValidateNewAccountPassword(password); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(code))
	hash := hex.EncodeToString(sum[:])
	var view *AdtyTeamMemberView
	var invite model.AdtyTeamInvite
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, lockedInvite, err := lockAdtyTeamInviteTx(tx, hash)
		if err != nil {
			return err
		}
		invite = *lockedInvite
		now := time.Now().Unix()
		if requestedSiteID < 0 || requestedSiteID != team.SiteId {
			return ErrAdtyTeamForbidden
		}
		user, member, err := createIndependentTeamEmployeeTx(tx, team, username, password, displayName)
		if err != nil {
			return err
		}
		if err := tx.Model(&invite).Updates(map[string]any{"used_by": user.Id, "used_at": now}).Error; err != nil {
			return err
		}
		invite.UsedBy, invite.UsedAt = user.Id, now
		view = &AdtyTeamMemberView{
			UserId:              user.Id,
			Username:            user.Username,
			Role:                member.Role,
			Status:              member.Status,
			IndependentEmployee: true,
		}
		event, err = appendAdtyTeamAuditTx(tx, user.Id, team.SiteId, "team_invite", strconv.FormatInt(invite.Id, 10), "adty.team.invite.accept", nil,
			map[string]any{"invite_id": invite.Id, "team_id": invite.TeamId, "created_by": invite.CreatedBy, "used_by": user.Id, "independent_employee": true})
		return err
	})
	if err != nil {
		return nil, err
	}
	deliverAdtyCommittedAudit(event)
	return view, nil
}

func createIndependentTeamEmployeeTx(tx *gorm.DB, team *model.AdtyTeam, username, password, displayName string) (*model.User, *model.AdtyTeamMember, error) {
	hash, err := common.HashAccountPassword(password)
	if err != nil {
		return nil, nil, err
	}
	if err := model.EnsureUsernameAvailableWithTx(tx, username, 0); err != nil {
		if errors.Is(err, model.ErrUsernameAlreadyTaken) {
			return nil, nil, ErrAdtyTeamInvalid
		}
		return nil, nil, err
	}
	user := &model.User{
		Username:    username,
		Password:    hash,
		DisplayName: displayName,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "",
		AuthVersion: 1,
		SiteId:      team.SiteId,
		StaffSiteId: 0,
	}
	// Dedicated employees start with no personal gift, commission or wallet lots.
	if err := tx.Session(&gorm.Session{Logger: logger.Discard}).Create(user).Error; err != nil {
		if model.IsAdtyUniqueViolation(err) {
			return nil, nil, ErrAdtyTeamInvalid
		}
		return nil, nil, err
	}
	member := model.AdtyTeamMember{
		TeamId:              team.Id,
		UserId:              user.Id,
		Role:                model.AdtyTeamRoleMember,
		Status:              model.AdtyTeamMemberActive,
		IndependentEmployee: true,
	}
	if err := tx.Create(&member).Error; err != nil {
		return nil, nil, mapAdtyTeamMemberWriteError(err)
	}
	return user, &member, nil
}

func disableIndependentTeamEmployeeUserTx(tx *gorm.DB, userId int) error {
	if userId <= 0 {
		return nil
	}
	hasUserTable, err := adtyTeamTableReadyForStrict(tx, &model.User{})
	if err != nil {
		return err
	}
	if !hasUserTable {
		return nil
	}
	if _, err := model.IncrementUserAuthVersionWithTx(tx, userId); err != nil {
		return err
	}
	if _, err := model.DeleteUserAccessTokensWithTx(tx, userId); err != nil {
		return err
	}
	if err := tx.Model(&model.User{}).Where("id = ?", userId).Updates(map[string]any{
		"status":                  common.UserStatusDisabled,
		"access_token":            nil,
		"access_token_created_at": nil,
	}).Error; err != nil {
		return err
	}
	return nil
}

func revokeTeamEmployeeSessionsBestEffort(userIDs []int, reason string) {
	seen := make(map[int]struct{}, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		if err := model.PublishUserAuthCache(uid); err != nil {
			common.SysError(common.LogText("failed to publish team employee auth cache: user=%d err=%v", uid, err))
		}
		if _, err := model.RevokeAllUserSessions(uid, reason); err != nil {
			common.SysError(common.LogText("failed to revoke team employee sessions: user=%d err=%v", uid, err))
		}
		if err := model.InvalidateUserTokensCache(uid); err != nil {
			common.SysError(common.LogText("failed to invalidate team employee tokens cache: user=%d err=%v", uid, err))
		}
	}
}

func LeaveAdtyTeam(userId int, teamId int64) error {
	var closedByLeader bool
	var siteID int
	var disabledEmployeeIDs []int
	var keyOwnerIDs []int
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		siteID = team.SiteId
		if team.LeaderUserId == userId {
			closedByLeader = true
			disabledEmployeeIDs, keyOwnerIDs, err = closeAdtyTeamTx(tx, team)
			if err != nil {
				return err
			}
			auditEvent, err = appendAdtyTeamAuditTx(tx, userId, siteID, "team", strconv.FormatInt(teamId, 10), "adty.team.close",
				map[string]any{"team_id": teamId, "status": model.AdtyTeamStatusActive},
				map[string]any{"team_id": teamId, "status": model.AdtyTeamStatusClosed, "reason": "leader_leave", "result": model.AuditResultSuccess})
			return err
		}
		var member model.AdtyTeamMember
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ? AND status = ?", team.Id, userId, model.AdtyTeamMemberActive).Limit(1).Find(&member)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
		if err := tx.Model(&member).Updates(map[string]any{
			"status":                model.AdtyTeamMemberLeft,
			"disabled_auth_version": 0,
		}).Error; err != nil {
			return err
		}
		if member.IndependentEmployee {
			var targetUser model.User
			if err := model.AdtyLockForUpdate(tx).Select("id", "status", "auth_version").First(&targetUser, userId).Error; err != nil {
				return err
			}
			if err := disableIndependentTeamEmployeeUserTx(tx, userId); err != nil {
				return err
			}
			disabledEmployeeIDs = append(disabledEmployeeIDs, userId)
		}
		if err := disableAdtyTeamMemberKeysTx(tx, team.Id, userId); err != nil {
			return err
		}
		auditEvent, err = appendAdtyTeamAuditTx(tx, userId, siteID, "team_member", strconv.Itoa(userId), "adty.team.member.leave",
			map[string]any{"team_id": teamId, "user_id": userId, "status": model.AdtyTeamMemberActive},
			map[string]any{"team_id": teamId, "user_id": userId, "status": model.AdtyTeamMemberLeft, "result": model.AuditResultSuccess})
		return err
	})
	if err != nil {
		return err
	}
	if len(disabledEmployeeIDs) > 0 {
		reason := "team_employee_left"
		if closedByLeader {
			reason = "team_closed"
		}
		revokeTeamEmployeeSessionsBestEffort(disabledEmployeeIDs, reason)
	}
	_ = model.InvalidateUserTokensCache(userId)
	seen := map[int]struct{}{userId: {}}
	for _, uid := range keyOwnerIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		_ = model.InvalidateUserTokensCache(uid)
	}
	deliverAdtyCommittedAudit(auditEvent)
	return nil
}

func RevokeAdtyTeamKey(actorId int, teamId int64, tokenId int) error {
	var keyOwnerID int
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var team model.AdtyTeam
		if err := model.AdtyLockForUpdate(tx).First(&team, teamId).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtyTeamForbidden
			}
			return err
		}
		var key model.AdtyTeamKey
		lookup := model.AdtyLockForUpdate(tx).Where("team_id = ? AND token_id = ?", teamId, tokenId).Limit(1).Find(&key)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
		if actorId != key.UserId && actorId != team.LeaderUserId {
			return ErrAdtyTeamForbidden
		}
		keyOwnerID = key.UserId
		var token model.Token
		if err := model.AdtyLockForUpdate(tx).First(&token, key.TokenId).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Model(&model.Token{}).Where("id = ?", key.TokenId).Update("status", common.TokenStatusDisabled).Error; err != nil {
			return err
		}
		if err := tx.Model(&key).Update("status", model.AdtyTeamMemberLeft).Error; err != nil {
			return err
		}
		var err error
		auditEvent, err = appendAdtyTeamAuditTx(tx, actorId, team.SiteId, "team_key", strconv.Itoa(tokenId), "adty.team.key.revoke",
			map[string]any{"team_id": teamId, "token_id": tokenId, "status": model.AdtyTeamMemberActive},
			map[string]any{"team_id": teamId, "token_id": tokenId, "status": model.AdtyTeamMemberLeft, "result": model.AuditResultSuccess})
		return err
	})
	if err != nil {
		return err
	}
	if keyOwnerID > 0 {
		_ = model.InvalidateUserTokensCache(keyOwnerID)
	}
	deliverAdtyCommittedAudit(auditEvent)
	return nil
}

// BindAdtyTeamKey binds an enabled user token to the member's active team.
// It locks team and membership before token and binding row so concurrent
// member removal or team closure cannot leave a new active binding behind (ISS-R1-0052).
func BindAdtyTeamKey(userId, tokenId int, teamIds ...int64) error {
	if userId <= 0 || tokenId <= 0 {
		return ErrAdtyTeamInvalid
	}
	var targetTeamID int64
	if len(teamIds) > 0 {
		targetTeamID = teamIds[0]
	}
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var candidate model.AdtyTeamMember
		lookup := tx.Where("user_id = ? AND status = ?", userId, model.AdtyTeamMemberActive).Limit(1).Find(&candidate)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
		if targetTeamID > 0 && candidate.TeamId != targetTeamID {
			return ErrAdtyTeamForbidden
		}
		var team model.AdtyTeam
		if err := model.AdtyLockForUpdate(tx).First(&team, candidate.TeamId).Error; err != nil {
			return err
		}
		if team.Status != model.AdtyTeamStatusActive {
			return ErrAdtyTeamClosed
		}
		var membership model.AdtyTeamMember
		memLookup := model.AdtyLockForUpdate(tx).
			Where("id = ? AND team_id = ? AND user_id = ? AND status = ?", candidate.Id, team.Id, userId, model.AdtyTeamMemberActive).
			Limit(1).Find(&membership)
		if memLookup.Error != nil {
			return memLookup.Error
		}
		if memLookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
		user, err := lockAdtyTeamUser(tx, userId)
		if err != nil {
			return err
		}
		if user.SiteId != team.SiteId || user.StaffSiteId != 0 {
			return ErrAdtyTeamForbidden
		}
		var bound []model.AdtyTeamKey
		lookupKey := model.AdtyLockForUpdate(tx).Where("token_id = ?", tokenId).Limit(1).Find(&bound)
		if lookupKey.Error != nil {
			return lookupKey.Error
		}
		var token model.Token
		if err := model.AdtyLockForUpdate(tx).First(&token, tokenId).Error; err != nil {
			return err
		}
		if token.UserId != userId || token.Status != common.TokenStatusEnabled || token.OwnerSelfUseSiteId != 0 {
			return ErrAdtyTeamForbidden
		}
		if lookupKey.RowsAffected > 0 {
			return ErrAdtyTeamKeyBound
		}
		row := model.AdtyTeamKey{TokenId: tokenId, TeamId: team.Id, UserId: userId, Status: model.AdtyTeamMemberActive}
		if err := tx.Create(&row).Error; err != nil {
			// 同一个 Key 被并发绑定：另一事务刚插了行，这是可解释的业务拒绝，不是服务端故障。
			if model.IsAdtyUniqueViolation(err) {
				return ErrAdtyTeamKeyBound
			}
			return err
		}
		auditEvent, err = appendAdtyTeamAuditTx(tx, userId, team.SiteId, "team_key", strconv.Itoa(tokenId), "adty.team.key.bind", nil,
			map[string]any{"team_id": team.Id, "token_id": tokenId, "user_id": userId, "status": model.AdtyTeamMemberActive, "result": model.AuditResultSuccess})
		return err
	})
	if err != nil {
		return err
	}
	deliverAdtyCommittedAudit(auditEvent)
	return nil
}

// AdtyIsIndependentTeamEmployee reports whether userId is an independent team
// employee sub-account.
func AdtyIsIndependentTeamEmployee(userId int) (bool, error) {
	return adtyIsIndependentTeamEmployeeTx(model.DB, userId)
}

func adtyIsIndependentTeamEmployeeTx(db *gorm.DB, userId int) (bool, error) {
	if userId <= 0 || db == nil {
		return false, nil
	}
	ready, err := adtyTeamTableReadyForStrict(db, &model.AdtyTeamMember{})
	if err != nil {
		return false, err
	}
	if !ready {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtyTeamMember{}).
		Where("user_id = ? AND independent_employee = ?", userId, true).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// AdtyIndependentTeamEmployeeSet batch-loads which userIDs are independent team
// employee sub-accounts.
func AdtyIndependentTeamEmployeeSet(userIDs []int) (map[int]bool, error) {
	res := make(map[int]bool)
	if len(userIDs) == 0 || model.DB == nil {
		return res, nil
	}
	ready, err := adtyTeamTableReadyForStrict(model.DB, &model.AdtyTeamMember{})
	if err != nil {
		return nil, err
	}
	if !ready {
		return res, nil
	}
	var matched []int
	if err := model.DB.Model(&model.AdtyTeamMember{}).
		Distinct("user_id").
		Where("user_id IN ? AND independent_employee = ?", userIDs, true).
		Pluck("user_id", &matched).Error; err != nil {
		return nil, err
	}
	for _, uid := range matched {
		res[uid] = true
	}
	return res, nil
}

func disableAdtyTeamMemberKeysTx(tx *gorm.DB, teamId int64, userId int) error {
	var keys []model.AdtyTeamKey
	if err := model.AdtyLockForUpdate(tx).Where("team_id = ? AND user_id = ? AND status = ?", teamId, userId, model.AdtyTeamMemberActive).Order("id ASC").Find(&keys).Error; err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}
	ids := make([]int, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, key.TokenId)
	}
	sort.Ints(ids)
	var lockedTokens []model.Token
	if err := model.AdtyLockForUpdate(tx).Select("id").Where("id IN ?", ids).Order("id ASC").Find(&lockedTokens).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.Token{}).Where("id IN ?", ids).Update("status", common.TokenStatusDisabled).Error; err != nil {
		return err
	}
	return tx.Model(&model.AdtyTeamKey{}).Where("team_id = ? AND user_id = ?", teamId, userId).Update("status", model.AdtyTeamMemberLeft).Error
}

func disableAdtyTeamKeysTx(tx *gorm.DB, teamId int64) ([]int, error) {
	var keys []model.AdtyTeamKey
	if err := model.AdtyLockForUpdate(tx).Where("team_id = ? AND status = ?", teamId, model.AdtyTeamMemberActive).Order("id ASC").Find(&keys).Error; err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(keys))
	owners := make([]int, 0, len(keys))
	for _, key := range keys {
		ids = append(ids, key.TokenId)
		owners = append(owners, key.UserId)
	}
	sort.Ints(ids)
	var lockedTokens []model.Token
	if err := model.AdtyLockForUpdate(tx).Select("id").Where("id IN ?", ids).Order("id ASC").Find(&lockedTokens).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&model.Token{}).Where("id IN ?", ids).Update("status", common.TokenStatusDisabled).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&model.AdtyTeamKey{}).Where("team_id = ?", teamId).Update("status", model.AdtyTeamMemberLeft).Error; err != nil {
		return nil, err
	}
	return owners, nil
}
