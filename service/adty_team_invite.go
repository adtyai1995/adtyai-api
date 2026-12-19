package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
)

// AdtyTeamInviteDefaultTTL is the existing controller default when the caller
// does not set a validity period. It is not a newly signed official number.
const AdtyTeamInviteDefaultTTL = 24 * time.Hour

// adtyTeamInviteMaxTTL is the existing CreateAdtyTeamInvite upper bound.
const adtyTeamInviteMaxTTL = 7 * 24 * time.Hour

// AdtyTeamInviteIssue is returned once when an invite is created. The plaintext
// code is not stored and is omitted from later list views.
type AdtyTeamInviteIssue struct {
	Id        int64  `json:"id"`
	Code      string `json:"code,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedBy int    `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
	Status    string `json:"status"`
}

// AdtyTeamInviteView is a secret-free list row for a team's invites.
type AdtyTeamInviteView struct {
	Id        int64  `json:"id"`
	TeamId    int64  `json:"team_id"`
	CreatedBy int    `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	UsedBy    int    `json:"used_by"`
	UsedAt    int64  `json:"used_at"`
	RevokedBy int    `json:"revoked_by"`
	RevokedAt int64  `json:"revoked_at"`
	Status    string `json:"status"`
}

func CloseAdtyTeam(leaderId int, teamId int64) error {
	var disabledEmployeeIDs []int
	var keyOwnerIDs []int
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if team.LeaderUserId != leaderId {
			return ErrAdtyTeamForbidden
		}
		disabledEmployeeIDs, keyOwnerIDs, err = closeAdtyTeamTx(tx, team)
		if err != nil {
			return err
		}
		auditEvent, err = appendAdtyTeamAuditTx(tx, leaderId, team.SiteId, "team", strconv.FormatInt(teamId, 10), "adty.team.close",
			map[string]any{"team_id": teamId, "status": model.AdtyTeamStatusActive},
			map[string]any{"team_id": teamId, "status": model.AdtyTeamStatusClosed, "result": model.AuditResultSuccess})
		return err
	})
	if err != nil {
		return err
	}
	if len(disabledEmployeeIDs) > 0 {
		revokeTeamEmployeeSessionsBestEffort(disabledEmployeeIDs, "team_closed")
	}
	// R2-010: Invalidate cached API tokens for ALL disabled team key owners (including leaderId).
	invalidateSeen := map[int]struct{}{leaderId: {}}
	_ = model.InvalidateUserTokensCache(leaderId)
	for _, uid := range keyOwnerIDs {
		if uid <= 0 {
			continue
		}
		if _, dup := invalidateSeen[uid]; dup {
			continue
		}
		invalidateSeen[uid] = struct{}{}
		_ = model.InvalidateUserTokensCache(uid)
	}
	deliverAdtyCommittedAudit(auditEvent)
	return nil
}

func closeAdtyTeamTx(tx *gorm.DB, team *model.AdtyTeam) ([]int, []int, error) {
	liveStatuses := []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled}
	var members []model.AdtyTeamMember
	if err := model.AdtyLockForUpdate(tx).Where("team_id = ? AND status IN ?", team.Id, liveStatuses).Order("id ASC").Find(&members).Error; err != nil {
		return nil, nil, err
	}
	// R5-008 / R5-16: Sort independent employee user IDs ascending (both active and disabled)
	// before locking/updating users rows so team closure cleanly settles disabled employees too.
	employeeIDs := make([]int, 0, len(members))
	for _, member := range members {
		if member.IndependentEmployee && member.Role != model.AdtyTeamRoleLeader && member.UserId > 0 {
			employeeIDs = append(employeeIDs, member.UserId)
		}
	}
	sort.Ints(employeeIDs)
	disabledEmployeeIDs := make([]int, 0, len(employeeIDs))
	for _, empID := range employeeIDs {
		if err := disableIndependentTeamEmployeeUserTx(tx, empID); err != nil {
			return nil, nil, err
		}
		disabledEmployeeIDs = append(disabledEmployeeIDs, empID)
	}
	if err := tx.Model(&model.AdtyTeamMember{}).Where("team_id = ? AND status IN ?", team.Id, liveStatuses).
		Updates(map[string]any{
			"status":                model.AdtyTeamMemberLeft,
			"disabled_auth_version": 0,
		}).Error; err != nil {
		return nil, nil, err
	}
	keyOwnerIDs, err := disableAdtyTeamKeysTx(tx, team.Id)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Model(team).Updates(map[string]any{"status": model.AdtyTeamStatusClosed, "closed_at": time.Now().Unix()}).Error; err != nil {
		return nil, nil, err
	}
	return disabledEmployeeIDs, keyOwnerIDs, nil
}

func lockAdtyTeamUser(tx *gorm.DB, id int) (*model.User, error) {
	var user model.User
	if err := model.AdtyLockForUpdate(tx).First(&user, id).Error; err != nil {
		return nil, err
	}
	if user.Status != common.UserStatusEnabled {
		return nil, ErrAdtyTeamForbidden
	}
	return &user, nil
}

func rejectTeamStaffIdentityTx(tx *gorm.DB, userId int) error {
	if userId <= 0 {
		return ErrAdtyTeamForbidden
	}
	hasStaffTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtySiteStaff{})
	if err != nil {
		return err
	}
	if hasStaffTable {
		var staffCount int64
		if err := tx.Model(&model.AdtySiteStaff{}).Where("user_id = ? AND status <> ?", userId, "deleted").Count(&staffCount).Error; err != nil {
			return err
		}
		if staffCount > 0 {
			return ErrAdtyTeamForbidden
		}
	}
	return nil
}

func rejectTeamStaffOrOwnerIdentityTx(tx *gorm.DB, userId int) error {
	if err := rejectTeamStaffIdentityTx(tx, userId); err != nil {
		return err
	}
	hasSiteTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtySite{})
	if err != nil {
		return err
	}
	if hasSiteTable {
		var owned int64
		if err := tx.Model(&model.AdtySite{}).Where("owner_user_id = ?", userId).Count(&owned).Error; err != nil {
			return err
		}
		if owned > 0 {
			return ErrAdtyTeamForbidden
		}
	}
	return nil
}

func rejectActiveTeamMembership(tx *gorm.DB, userId int, allowedTeamIds ...int64) error {
	var count int64
	if err := tx.Model(&model.AdtyTeamMember{}).Where("user_id = ? AND status = ?", userId, model.AdtyTeamMemberActive).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrAdtyTeamBusy
	}
	var allowed int64
	if len(allowedTeamIds) > 0 {
		allowed = allowedTeamIds[0]
	}
	var boundEmployee int64
	query := tx.Model(&model.AdtyTeamMember{}).Where("user_id = ? AND (independent_employee = ? OR status = ? OR deleted_at > 0)", userId, true, model.AdtyTeamMemberDeleted)
	if allowed > 0 {
		query = query.Where("team_id <> ?", allowed)
	}
	if err := query.Count(&boundEmployee).Error; err != nil {
		return err
	}
	if boundEmployee > 0 {
		return ErrAdtyTeamBusy
	}
	return nil
}

func mapAdtyTeamMemberWriteError(err error) error {
	if model.IsActiveTeamMembershipUniqueViolation(err) {
		return ErrAdtyTeamBusy
	}
	return err
}

func lockActiveTeam(tx *gorm.DB, teamId int64) (*model.AdtyTeam, error) {
	var team model.AdtyTeam
	if err := model.AdtyLockForUpdate(tx).First(&team, teamId).Error; err != nil {
		return nil, err
	}
	if team.Status != model.AdtyTeamStatusActive {
		return nil, ErrAdtyTeamClosed
	}
	return &team, nil
}

func canManageAdtyTeamInvites(team *model.AdtyTeam, actorId int) bool {
	return team != nil && team.LeaderUserId == actorId
}

func CreateAdtyTeamInvite(actorId int, teamId int64, ttl time.Duration) (*AdtyTeamInviteIssue, error) {
	if ttl <= 0 || ttl > adtyTeamInviteMaxTTL {
		return nil, ErrAdtyTeamInvalid
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	code := hex.EncodeToString(raw)
	sum := sha256.Sum256([]byte(code))
	hash := hex.EncodeToString(sum[:])
	var invite model.AdtyTeamInvite
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if !canManageAdtyTeamInvites(team, actorId) {
			return ErrAdtyTeamForbidden
		}
		now := time.Now().Unix()
		var activeInviteCount int64
		if err := tx.Model(&model.AdtyTeamInvite{}).
			Where("team_id = ? AND kind <> ? AND used_at = 0 AND revoked_at = 0 AND expires_at >= ?", team.Id, model.AdtyTeamInviteKindRegistration, now).
			Count(&activeInviteCount).Error; err != nil {
			return err
		}
		if activeInviteCount >= 50 {
			return common.NewMessage("Too many active team invites; please revoke unused invites first")
		}
		invite = model.AdtyTeamInvite{
			Kind: model.AdtyTeamInviteKindDirect, TeamId: team.Id, SiteId: team.SiteId, Purpose: model.AdtyTeamEmployeeInvitePurpose, CodeHash: hash, CreatedBy: actorId, ExpiresAt: now + int64(ttl.Seconds()),
		}
		if err := tx.Create(&invite).Error; err != nil {
			return err
		}
		auditEvent, err = appendAdtyTeamAuditTx(tx, actorId, team.SiteId, "team_invite", strconv.FormatInt(invite.Id, 10), "adty.team.invite.create", nil, map[string]any{
			"invite_id": invite.Id, "team_id": invite.TeamId, "created_by": actorId,
			"expires_at": invite.ExpiresAt, "result": model.AuditResultSuccess,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	deliverAdtyCommittedAudit(auditEvent)
	issued := &AdtyTeamInviteIssue{
		Id: invite.Id, Code: code, ExpiresAt: invite.ExpiresAt,
		CreatedBy: invite.CreatedBy, CreatedAt: invite.CreatedAt,
		Status: model.AdtyTeamInviteStatusOutstanding,
	}
	return issued, nil
}

func lockActiveSiteForTeamTx(tx *gorm.DB, siteID int) (*model.AdtySite, error) {
	if siteID <= 0 {
		return nil, nil
	}
	hasSiteTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtySite{})
	if err != nil {
		return nil, err
	}
	if !hasSiteTable {
		return nil, nil
	}
	var site model.AdtySite
	if err := model.AdtyLockForUpdate(tx).First(&site, siteID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrSiteRegistrationUnavailable
		}
		return nil, err
	}
	if site.Status != model.AdtySiteStatusActive {
		return nil, model.ErrSiteRegistrationUnavailable
	}
	return &site, nil
}

// Read the immutable team identity first, then lock site -> team -> invite in canonical DAG order.
func lockAdtyTeamInviteTx(tx *gorm.DB, hash string) (*model.AdtyTeam, *model.AdtyTeamInvite, *model.AdtySite, error) {
	var candidate model.AdtyTeamInvite
	if err := tx.Where("code_hash = ? AND kind <> ?", hash, model.AdtyTeamInviteKindRegistration).Limit(1).Find(&candidate).Error; err != nil {
		return nil, nil, nil, err
	}
	if candidate.Id == 0 {
		return nil, nil, nil, ErrAdtyTeamInvalid
	}
	lockedSite, err := lockActiveSiteForTeamTx(tx, candidate.SiteId)
	if err != nil {
		return nil, nil, nil, err
	}
	team, err := lockActiveTeam(tx, candidate.TeamId)
	if err != nil {
		return nil, nil, nil, err
	}
	if team.SiteId != candidate.SiteId {
		if candidate.SiteId == 0 && team.SiteId > 0 {
			return nil, nil, nil, model.ErrSiteRegistrationUnavailable
		}
		return nil, nil, nil, ErrAdtyTeamInvalid
	}
	var invite model.AdtyTeamInvite
	if err := model.AdtyLockForUpdate(tx).Where("id = ? AND team_id = ? AND code_hash = ? AND kind <> ?", candidate.Id, team.Id, hash, model.AdtyTeamInviteKindRegistration).Limit(1).Find(&invite).Error; err != nil {
		return nil, nil, nil, err
	}
	if invite.Id == 0 || invite.SiteId != team.SiteId || invite.Purpose != model.AdtyTeamEmployeeInvitePurpose || model.AdtyTeamInviteStatus(invite, time.Now().Unix()) != model.AdtyTeamInviteStatusOutstanding {
		return nil, nil, nil, ErrAdtyTeamInvalid
	}
	return team, &invite, lockedSite, nil
}

func ListAdtyTeamInvites(actorId int, teamId int64) ([]AdtyTeamInviteView, error) {
	var team model.AdtyTeam
	if err := model.DB.First(&team, teamId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdtyTeamForbidden
		}
		return nil, err
	}
	if !canManageAdtyTeamInvites(&team, actorId) {
		return nil, ErrAdtyTeamForbidden
	}
	var rows []model.AdtyTeamInvite
	if err := model.DB.Where("team_id = ? AND kind <> ?", team.Id, model.AdtyTeamInviteKindRegistration).Order("id DESC").Limit(200).Find(&rows).Error; err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	out := make([]AdtyTeamInviteView, 0, len(rows))
	for _, row := range rows {
		out = append(out, adtyTeamInviteView(row, now))
	}
	return out, nil
}

func RevokeAdtyTeamInvite(actorId int, teamId, inviteId int64) (*AdtyTeamInviteView, error) {
	if inviteId <= 0 {
		return nil, ErrAdtyTeamInvalid
	}
	var view AdtyTeamInviteView
	var auditEvent model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		team, err := lockActiveTeam(tx, teamId)
		if err != nil {
			return err
		}
		if !canManageAdtyTeamInvites(team, actorId) {
			return ErrAdtyTeamForbidden
		}
		var invite model.AdtyTeamInvite
		lookup := model.AdtyLockForUpdate(tx).Where("id = ? AND team_id = ? AND kind <> ?", inviteId, team.Id, model.AdtyTeamInviteKindRegistration).Limit(1).Find(&invite)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			return ErrAdtyTeamForbidden
		}
		if invite.UsedAt != 0 || invite.RevokedAt != 0 {
			return ErrAdtyTeamInvalid
		}
		now := time.Now().Unix()
		if err := tx.Model(&invite).Updates(map[string]any{"revoked_by": actorId, "revoked_at": now}).Error; err != nil {
			return err
		}
		invite.RevokedBy, invite.RevokedAt = actorId, now
		view = adtyTeamInviteView(invite, now)
		auditEvent, err = appendAdtyTeamAuditTx(tx, actorId, team.SiteId, "team_invite", strconv.FormatInt(view.Id, 10), "adty.team.invite.revoke", map[string]any{
			"invite_id": view.Id, "team_id": teamId, "status": model.AdtyTeamInviteStatusOutstanding,
		}, map[string]any{
			"invite_id": view.Id, "team_id": teamId, "created_by": invite.CreatedBy,
			"revoked_by": actorId, "revoked_at": view.RevokedAt, "result": model.AuditResultSuccess,
			"status": model.AdtyTeamInviteStatusRevoked,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	deliverAdtyCommittedAudit(auditEvent)
	return &view, nil
}

func adtyTeamInviteView(invite model.AdtyTeamInvite, now int64) AdtyTeamInviteView {
	return AdtyTeamInviteView{
		Id: invite.Id, TeamId: invite.TeamId, CreatedBy: invite.CreatedBy, CreatedAt: invite.CreatedAt,
		ExpiresAt: invite.ExpiresAt, UsedBy: invite.UsedBy, UsedAt: invite.UsedAt,
		RevokedBy: invite.RevokedBy, RevokedAt: invite.RevokedAt,
		Status: model.AdtyTeamInviteStatus(invite, now),
	}
}

// InheritAdtyTeamsOnCloseTx 把关闭分站上仍活跃的团队迁入主站。
// team_id、负责人和成员关系保持不变；当前 site_id 改为主站 0，并在 source_site_id 仍为空时记下原分站。
// 已记录的 source_site_id 不会被重试改成 0 或另一个猜测值。已在主站且来源为空的历史团队不会被本函数回填；
// 来源已独立记录的历史团队由 model.BackfillAdtyTeamSourceSiteID 在迁移时补写。
// 关站迁入不会关闭团队；原团队 API Key 仍按迁移安全规则停用。
func inheritAdtyTeamsBeforeUsersOnCloseTx(tx *gorm.DB, siteId int) ([]int64, error) {
	if siteId == 0 {
		return nil, nil
	}
	hasTeamTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeam{})
	if err != nil {
		return nil, err
	}
	if !hasTeamTable {
		return nil, nil
	}
	var teams []model.AdtyTeam
	if err := model.AdtyLockForUpdate(tx).Where("site_id = ? AND status = ?", siteId, model.AdtyTeamStatusActive).Order("id ASC").Find(&teams).Error; err != nil {
		return nil, err
	}
	teamIDs := make([]int64, 0, len(teams))
	now := time.Now().Unix()
	hasNoticeTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, err
	}
	hasTeamPriceRules, err := model.AdtyTableExists(tx, &model.AdtyTeamPriceRule{})
	if err != nil {
		return nil, err
	}
	for _, team := range teams {
		if err := tx.Model(&model.AdtyTeamInvite{}).Where("team_id = ? AND kind <> ? AND used_at = 0 AND revoked_at = 0", team.Id, model.AdtyTeamInviteKindRegistration).Update("revoked_at", now).Error; err != nil {
			return nil, err
		}
		// R10-04: Subsite team discount is a multiplier on subsite supply price (>= 1.0x),
		// whereas main-site team discount multiplies main-site group price directly.
		// Reset to main-site default pay ratio (1.0x) on migration so migrated teams
		// are not overcharged by 1/d after moving to main-site pricing.
		updates := map[string]any{
			"site_id":         0,
			"discount":        adtyTeamDefaultPayRatio,
			"pricing_version": team.PricingVersion + 1,
		}
		sourceSiteID := team.SourceSiteId
		// 只在来源尚未记录、且迁移前 site_id 就是正在关闭的分站时写入；已在主站（0）的不猜测来源。
		if team.SourceSiteId == 0 && team.SiteId == siteId {
			updates["source_site_id"] = team.SiteId
			sourceSiteID = team.SiteId
		}
		if err := tx.Model(&model.AdtyTeam{}).Where("id = ?", team.Id).Updates(updates).Error; err != nil {
			return nil, err
		}
		var oldRules []model.AdtyTeamPriceRule
		if hasTeamPriceRules {
			if err := model.AdtyLockForUpdate(tx).Where("team_id = ?", team.Id).Order("id").Find(&oldRules).Error; err != nil {
				return nil, err
			}
			if err := tx.Where("team_id = ?", team.Id).Delete(&model.AdtyTeamPriceRule{}).Error; err != nil {
				return nil, err
			}
		}
		if hasNoticeTable && team.LeaderUserId > 0 {
			// NEW-P2-09: Inform migrated team leader that pricing is now reset to main-site 1.0x standard rate.
			notice := model.AdtyNotificationPublication{
				IssuerSiteId:   0,
				PublisherId:    0,
				PublisherName:  "system",
				Title:          "团队已迁入主站并恢复标准定价（1.0x） / Team migrated to main site at standard 1.0x pricing",
				Content:        "原分站已关闭，您的团队（" + team.Name + "）已自动迁入主站，团队计费倍率已重置为主站标准倍率 1.0x，原分站团队 API Key 已撤销，请登录主站重新创建团队 Key。\n\nThe previous site has closed. Your team (" + team.Name + ") has been migrated to the main site with its billing multiplier reset to the main-site standard 1.0x rate. Previous team API keys have been revoked; please create new keys on the main site.",
				Kind:           "system",
				Audience:       "user",
				TargetSiteId:   0,
				TargetSiteName: "user:" + strconv.Itoa(team.LeaderUserId),
				Business:       "team_site_close_pricing_reset",
				Status:         "published",
				Revision:       1,
				PublishedAt:    now,
				UpdatedAt:      now,
				UpdatedBy:      0,
				ReadKey:        adtyNotificationVersion("team-close-pricing:" + strconv.FormatInt(team.Id, 10) + ":" + strconv.Itoa(sourceSiteID)),
			}
			if err := tx.Create(&notice).Error; err != nil {
				return nil, err
			}
		}
		zeroSite := 0
		entry, err := model.PrepareOfficialAuditLog(nil, model.OfficialAuditWrite{
			UserId: 0, Username: "system", ActorRole: common.RoleRootUser, SiteID: &zeroSite,
			ObjectType: "team", ObjectID: strconv.FormatInt(team.Id, 10), Action: "adty.team.site_close.inherit",
			Content: "adty.team.site_close.inherit", Category: model.AuditCategoryOperation,
			Before: map[string]any{"site_id": team.SiteId, "discount": team.Discount.String(), "pricing_version": team.PricingVersion, "group_rules": oldRules},
			After:  map[string]any{"site_id": 0, "source_site_id": sourceSiteID, "discount": adtyTeamDefaultPayRatio.String(), "pricing_version": team.PricingVersion + 1, "group_rules": []model.AdtyTeamPriceRule{}},
			Result: model.AuditResultSuccess, Success: true,
		})
		if err != nil {
			return nil, err
		}
		if err := model.AppendAuditIntentTx(tx, entry); err != nil {
			return nil, err
		}
		teamIDs = append(teamIDs, team.Id)
	}
	return teamIDs, nil
}

func disableAdtyTeamsKeysOnCloseTx(tx *gorm.DB, teamIDs []int64) ([]model.Token, error) {
	var disabled []model.Token
	for _, teamID := range teamIDs {
		tokens, err := disableAdtyTeamKeysReturningTokensTx(tx, teamID)
		if err != nil {
			return nil, err
		}
		disabled = append(disabled, tokens...)
	}
	return disabled, nil
}

func preLockAdtyTeamForUserDelete(tx *gorm.DB, userId int) error {
	if tx == nil || userId <= 0 {
		return nil
	}
	hasTeamTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeam{})
	if err != nil {
		return err
	}
	hasMemberTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeamMember{})
	if err != nil {
		return err
	}
	teamIDSet := make(map[int64]struct{})
	if hasTeamTable {
		var ledIDs []int64
		if err := tx.Model(&model.AdtyTeam{}).
			Where("leader_user_id = ? AND status = ?", userId, model.AdtyTeamStatusActive).
			Pluck("id", &ledIDs).Error; err != nil {
			return err
		}
		for _, id := range ledIDs {
			teamIDSet[id] = struct{}{}
		}
	}
	if hasMemberTable {
		var memberTeamIDs []int64
		if err := tx.Model(&model.AdtyTeamMember{}).
			Where("user_id = ? AND status IN ?", userId, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled}).
			Pluck("team_id", &memberTeamIDs).Error; err != nil {
			return err
		}
		for _, id := range memberTeamIDs {
			if id > 0 {
				teamIDSet[id] = struct{}{}
			}
		}
	}
	leaderTeamIDs := make([]int64, 0, len(teamIDSet))
	if hasTeamTable && len(teamIDSet) > 0 {
		allTeamIDs := make([]int64, 0, len(teamIDSet))
		for id := range teamIDSet {
			allTeamIDs = append(allTeamIDs, id)
		}
		slices.Sort(allTeamIDs)
		var lockedTeams []model.AdtyTeam
		if err := model.AdtyLockForUpdate(tx).Where("id IN ?", allTeamIDs).Order("id ASC").Find(&lockedTeams).Error; err != nil {
			return err
		}
		for _, team := range lockedTeams {
			if team.LeaderUserId == userId && team.Status == model.AdtyTeamStatusActive {
				leaderTeamIDs = append(leaderTeamIDs, team.Id)
			}
		}
	}
	userIDSet := map[int]struct{}{userId: {}}
	if hasMemberTable {
		var memberRows []model.AdtyTeamMember
		memberQuery := model.AdtyLockForUpdate(tx).Where("user_id = ? AND status IN ?", userId, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled})
		if len(leaderTeamIDs) > 0 {
			memberQuery = model.AdtyLockForUpdate(tx).Where(
				"(team_id IN ? AND status IN ?) OR (user_id = ? AND status IN ?)",
				leaderTeamIDs, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled},
				userId, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled},
			)
		}
		if err := memberQuery.Order("id ASC").Find(&memberRows).Error; err != nil {
			return err
		}
		leaderSet := make(map[int64]struct{}, len(leaderTeamIDs))
		for _, id := range leaderTeamIDs {
			leaderSet[id] = struct{}{}
		}
		for _, m := range memberRows {
			if _, ok := leaderSet[m.TeamId]; ok && m.IndependentEmployee && m.UserId > 0 {
				userIDSet[m.UserId] = struct{}{}
			}
		}
	}
	// R6-007: Lock all affected User rows in ascending ID order BEFORE any token locks
	// or ValidateAuthSessionWithTx / IncrementUserAuthVersionWithTx calls.
	userIDs := make([]int, 0, len(userIDSet))
	for uid := range userIDSet {
		userIDs = append(userIDs, uid)
	}
	sort.Ints(userIDs)
	var lockedUsers []model.User
	if err := model.AdtyLockForUpdate(tx).Select("id").Where("id IN ?", userIDs).Order("id ASC").Find(&lockedUsers).Error; err != nil {
		return err
	}
	// R9-031: Re-check non-locking after locking User(userId) to ensure no concurrent
	// team creation or membership join appeared while waiting on the User lock;
	// otherwise closeAdtyTeamForDeletedLeader would acquire team/member locks after User.
	if hasTeamTable {
		var postLedIDs []int64
		if err := tx.Model(&model.AdtyTeam{}).
			Where("leader_user_id = ? AND status = ?", userId, model.AdtyTeamStatusActive).
			Pluck("id", &postLedIDs).Error; err != nil {
			return err
		}
		for _, id := range postLedIDs {
			if _, ok := teamIDSet[id]; !ok {
				return common.NewMessage("Team state changed concurrently, please retry")
			}
		}
	}
	if hasMemberTable {
		var postMemberTeamIDs []int64
		if err := tx.Model(&model.AdtyTeamMember{}).
			Where("user_id = ? AND status IN ?", userId, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled}).
			Pluck("team_id", &postMemberTeamIDs).Error; err != nil {
			return err
		}
		for _, id := range postMemberTeamIDs {
			if id > 0 {
				if _, ok := teamIDSet[id]; !ok {
					return common.NewMessage("Team state changed concurrently, please retry")
				}
			}
		}
	}
	// R7-011: Pre-lock all affected tokens (team-bound + personal) in canonical
	// ascending ID order so HardDelete/Delete never deadlocks with BatchDeleteTokens.
	tokenIDSet := make(map[int]struct{})
	var userTokenIDs []int
	tokQuery := tx.Unscoped().Model(&model.Token{}).Where("user_id = ?", userId)
	if len(leaderTeamIDs) > 0 {
		tokQuery = tx.Unscoped().Model(&model.Token{}).Where("team_id IN ? OR user_id = ?", leaderTeamIDs, userId)
	}
	if err := tokQuery.Pluck("id", &userTokenIDs).Error; err != nil {
		return err
	}
	for _, tid := range userTokenIDs {
		if tid > 0 {
			tokenIDSet[tid] = struct{}{}
		}
	}
	if len(tokenIDSet) == 0 {
		return nil
	}
	tokenIDs := make([]int, 0, len(tokenIDSet))
	for tid := range tokenIDSet {
		tokenIDs = append(tokenIDs, tid)
	}
	sort.Ints(tokenIDs)
	var lockedTokens []model.Token
	return model.AdtyLockForUpdate(tx.Unscoped()).Select("id").Where("id IN ?", tokenIDs).Order("id ASC").Find(&lockedTokens).Error
}

func closeAdtyTeamForDeletedLeader(tx *gorm.DB, userId, actorId int, reason string) (model.AdtyUserDeletePostEffects, error) {
	var effects model.AdtyUserDeletePostEffects
	hasTeamTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeam{})
	if err != nil {
		return effects, err
	}
	if hasTeamTable {
		var team model.AdtyTeam
		lookup := model.AdtyLockForUpdate(tx).Where("leader_user_id = ? AND status = ?", userId, model.AdtyTeamStatusActive).Limit(1).Find(&team)
		if lookup.Error != nil {
			return effects, lookup.Error
		}
		if lookup.RowsAffected > 0 {
			disabledIDs, keyOwnerIDs, err := closeAdtyTeamTx(tx, &team)
			if err != nil {
				return effects, err
			}
			// R5-15: Keep independent employee full session revocation separate from
			// ordinary team members whose sessions must remain active (only their
			// team API key caches need invalidation). Session revocation + Redis
			// tombstones are executed post-commit via RevokeAllUserSessions.
			effects.DisabledEmployeeIDs = append(effects.DisabledEmployeeIDs, disabledIDs...)
			effects.KeyOwnerIDs = append(effects.KeyOwnerIDs, keyOwnerIDs...)
		}
		// R3-053: Also deactivate non-leader team memberships and disable team keys
		// owned by the deleted user so no ghost active rows remain.
		hasMemberTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTeamMember{})
		if err != nil {
			return effects, err
		}
		if hasMemberTable {
			var members []model.AdtyTeamMember
			if err := model.AdtyLockForUpdate(tx).
				Where("user_id = ? AND status IN ?", userId, []string{model.AdtyTeamMemberActive, model.AdtyTeamMemberDisabled}).
				Find(&members).Error; err != nil {
				return effects, err
			}
			now := time.Now().Unix()
			for i := range members {
				nextStatus := model.AdtyTeamMemberLeft
				updates := map[string]any{
					"status":                nextStatus,
					"disabled_auth_version": 0,
				}
				if members[i].IndependentEmployee {
					updates["status"] = model.AdtyTeamMemberDeleted
					updates["deleted_at"] = now
				}
				if err := tx.Model(&members[i]).Updates(updates).Error; err != nil {
					return effects, err
				}
				if err := disableAdtyTeamMemberKeysTx(tx, members[i].TeamId, userId); err != nil {
					return effects, err
				}
				effects.KeyOwnerIDs = append(effects.KeyOwnerIDs, userId)
			}
		}
	}
	// R2-P2-17: Clear per-user authorization policies and release any open
	// assigned tickets across all user-deletion entry points (ManageUser/DeleteUser/DeleteSelf).
	hasPolicyTable, err := model.AdtyTableExists(tx, &model.AuthzPolicy{})
	if err != nil {
		return effects, err
	}
	if hasPolicyTable {
		if err := authz.ClearUserAuthorizationInTx(tx, userId); err != nil {
			return effects, err
		}
		effects.AuthzCleared = true
	}
	hasTicketTable, err := adtyTeamTableReadyForStrict(tx, &model.AdtyTicket{})
	if err != nil {
		return effects, err
	}
	if hasTicketTable {
		releaseReason := strings.TrimSpace(reason)
		if releaseReason == "" {
			releaseReason = "admin_delete"
		}
		_, ticketAudits, err := ReleaseAssigneeOpenTicketsWithAuditsTx(tx, userId, actorId, releaseReason)
		if err != nil {
			return effects, err
		}
		effects.TicketAudits = append(effects.TicketAudits, ticketAudits...)
	}
	return effects, nil
}

func applyAdtyUserDeleteServicePostEffects(_ int, effects model.AdtyUserDeletePostEffects) {
	if len(effects.TicketAudits) > 0 {
		DeliverAdtyCommittedAudits(effects.TicketAudits)
	}
	if effects.AuthzCleared {
		_ = authz.AfterPolicyMutated()
	}
}
