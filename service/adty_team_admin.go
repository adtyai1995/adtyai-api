package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyTeamListFilter narrows the team management list. SiteID nil means every
// site and is only accepted from Root; a site owner always passes its own site.
type AdtyTeamListFilter struct {
	SiteID *int
	Status string
	Query  string
}

// AdtyTeamAdminRow is one row of the Root or site-owner team list.
type AdtyTeamAdminRow struct {
	model.AdtyTeam
	SiteName       string `json:"site_name"`
	SourceSiteName string `json:"source_site_name,omitempty"`
	LeaderUsername string `json:"leader_username"`
	ActiveMembers  int64  `json:"active_members"`
	ActiveKeys     int64  `json:"active_keys"`
}

// AdtyTeamAdminDetail is the read-only team page for Root or the site owner.
// Members and keys stay managed by the team leader.
type AdtyTeamAdminDetail struct {
	AdtyTeamAdminRow
	Pricing *AdtyTeamPricingResult `json:"pricing"`
	Members []AdtyTeamMemberView   `json:"members"`
	Keys    []AdtyTeamKeyView      `json:"keys"`
}

func adtyTeamListQuery(filter AdtyTeamListFilter) *gorm.DB {
	q := model.DB.Model(&model.AdtyTeam{})
	if filter.SiteID != nil {
		q = q.Where("site_id = ?", *filter.SiteID)
	}
	switch filter.Status {
	case model.AdtyTeamStatusActive, model.AdtyTeamStatusClosed:
		q = q.Where("status = ?", filter.Status)
	}
	if search := strings.TrimSpace(filter.Query); search != "" {
		like := "%" + escapeAdtyLike(strings.ToLower(search)) + "%"
		leaders := model.DB.Model(&model.User{}).Select("id").Where("LOWER(username) LIKE ? ESCAPE '\\'", like)
		if id, err := strconv.ParseInt(strings.TrimPrefix(search, "#"), 10, 64); err == nil && id > 0 {
			q = q.Where("(id = ? OR leader_user_id = ? OR LOWER(name) LIKE ? ESCAPE '\\' OR leader_user_id IN (?))", id, id, like, leaders)
		} else {
			q = q.Where("(LOWER(name) LIKE ? ESCAPE '\\' OR leader_user_id IN (?))", like, leaders)
		}
	}
	return q
}

// ListAdtyTeamsForAdmin returns one page of teams with site, leader and
// active member and key counts.
func ListAdtyTeamsForAdmin(filter AdtyTeamListFilter, offset, limit int) ([]AdtyTeamAdminRow, int64, error) {
	q := adtyTeamListQuery(filter)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var teams []model.AdtyTeam
	if err := adtyTeamListQuery(filter).Order("id DESC").Offset(offset).Limit(limit).Find(&teams).Error; err != nil {
		return nil, 0, err
	}
	rows, err := adtyTeamAdminRows(model.DB, teams)
	return rows, total, err
}

func adtyTeamAdminRows(tx *gorm.DB, teams []model.AdtyTeam) ([]AdtyTeamAdminRow, error) {
	rows := make([]AdtyTeamAdminRow, 0, len(teams))
	if len(teams) == 0 {
		return rows, nil
	}
	teamIDs := make([]int64, 0, len(teams))
	siteIDs := make([]int, 0, len(teams)*2)
	leaderIDs := make([]int, 0, len(teams))
	for _, team := range teams {
		teamIDs = append(teamIDs, team.Id)
		siteIDs = append(siteIDs, team.SiteId, team.SourceSiteId)
		leaderIDs = append(leaderIDs, team.LeaderUserId)
	}
	siteNames, err := adtySiteNamesTx(tx, siteIDs)
	if err != nil {
		return nil, err
	}
	leaderNames := map[int]string{}
	var leaders []model.User
	if err := tx.Unscoped().Select("id", "username").Where("id IN ?", leaderIDs).Find(&leaders).Error; err != nil {
		return nil, err
	}
	for _, user := range leaders {
		leaderNames[user.Id] = user.Username
	}
	type countRow struct {
		TeamId int64
		Total  int64
	}
	members := map[int64]int64{}
	var memberCounts []countRow
	if err := tx.Model(&model.AdtyTeamMember{}).Select("team_id, COUNT(*) AS total").
		Where("team_id IN ? AND status = ?", teamIDs, model.AdtyTeamMemberActive).
		Group("team_id").Scan(&memberCounts).Error; err != nil {
		return nil, err
	}
	for _, row := range memberCounts {
		members[row.TeamId] = row.Total
	}
	keys := map[int64]int64{}
	var activeTokens []model.Token
	if err := tx.Unscoped().
		Select("id", "user_id", "team_id", "team_key_status", "status", "deleted_at", "expired_time", "remain_quota", "unlimited_quota", "quota_pending", "used_quota").
		Where("team_id IN ? AND team_key_status = ?", teamIDs, model.AdtyTeamMemberActive).
		Find(&activeTokens).Error; err != nil {
		return nil, err
	}
	for _, token := range activeTokens {
		if teamKeyStatus(token.ToAdtyTeamKey(), token) == model.AdtyTeamMemberActive {
			keys[token.TeamId]++
		}
	}
	for _, team := range teams {
		row := AdtyTeamAdminRow{
			AdtyTeam:       team,
			SiteName:       siteNames[team.SiteId],
			LeaderUsername: leaderNames[team.LeaderUserId],
			ActiveMembers:  members[team.Id],
			ActiveKeys:     keys[team.Id],
		}
		if team.SourceSiteId > 0 {
			row.SourceSiteName = siteNames[team.SourceSiteId]
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// loadAdtyTeamInScope reads a team. A non-nil siteScope limits the caller to
// teams currently on that site; any other team reads as not found.
func loadAdtyTeamInScope(teamID int64, siteScope *int) (*model.AdtyTeam, error) {
	return loadAdtyTeamInScopeTx(model.DB, teamID, siteScope)
}

func loadAdtyTeamInScopeTx(tx *gorm.DB, teamID int64, siteScope *int) (*model.AdtyTeam, error) {
	var team model.AdtyTeam
	q := tx.Where("id = ?", teamID)
	if siteScope != nil {
		q = q.Where("site_id = ?", *siteScope)
	}
	lookup := q.Limit(1).Find(&team)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, common.NewMessage("Team not found")
	}
	return &team, nil
}

// GetAdtyTeamAdminDetail returns a team with every member and key binding.
func GetAdtyTeamAdminDetail(teamID int64, siteScope *int) (*AdtyTeamAdminDetail, error) {
	var detail *AdtyTeamAdminDetail
	err := readPricingSnapshot(func(tx *gorm.DB) error {
		var err error
		detail, err = getAdtyTeamAdminDetailTx(tx, teamID, siteScope)
		return err
	})
	return detail, err
}

func getAdtyTeamAdminDetailTx(tx *gorm.DB, teamID int64, siteScope *int) (*AdtyTeamAdminDetail, error) {
	team, err := loadAdtyTeamInScopeTx(tx, teamID, siteScope)
	if err != nil {
		return nil, err
	}
	rows, err := adtyTeamAdminRows(tx, []model.AdtyTeam{*team})
	if err != nil {
		return nil, err
	}
	page := &AdtyTeamMine{TeamId: team.Id, Members: []AdtyTeamMemberView{}, Keys: []AdtyTeamKeyView{}}
	// The leader view lists every member and key of the team.
	if err := fillAdtyTeamPage(tx, page, model.AdtyTeamMember{UserId: team.LeaderUserId, Role: model.AdtyTeamRoleLeader}); err != nil {
		return nil, err
	}
	pricing, err := loadAdtyTeamPricingView(tx, team)
	if err != nil {
		return nil, err
	}
	return &AdtyTeamAdminDetail{AdtyTeamAdminRow: rows[0], Pricing: pricing, Members: page.Members, Keys: page.Keys}, nil
}

// ListAdtyTeamLedgerForAdmin returns one page of the team's shared-balance ledger, newest first.
func ListAdtyTeamLedgerForAdmin(teamID int64, siteScope *int, offset, limit int) ([]model.AdtyTeamLedger, int64, error) {
	if _, err := loadAdtyTeamInScope(teamID, siteScope); err != nil {
		return nil, 0, err
	}
	q := model.DB.Model(&model.AdtyBalanceLedger{}).Where("owner_type = ? AND owner_id = ?", model.AdtyBalanceOwnerTeam, teamID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rawRows []model.AdtyBalanceLedger
	if err := model.DB.Where("owner_type = ? AND owner_id = ?", model.AdtyBalanceOwnerTeam, teamID).Order("id DESC").Offset(offset).Limit(limit).Find(&rawRows).Error; err != nil {
		return nil, 0, err
	}
	rows := make([]model.AdtyTeamLedger, 0, len(rawRows))
	for _, r := range rawRows {
		rows = append(rows, r.ToAdtyTeamLedger())
	}
	return rows, total, nil
}

func SaveAdtyMainTeamAgreementPriceWithAudit(teamID int64, raw string, actorID int) (string, error) {
	value, err := common.ParseBoundedDecimalString(raw, 4, 4)
	if teamID <= 0 || err != nil {
		return "", ErrAdtyTeamInvalid
	}
	if actorID <= 0 {
		return "", ErrAdtyTeamForbidden
	}
	var team model.AdtyTeam
	if err := model.DB.Select("id", "pricing_version").Where("id = ?", teamID).First(&team).Error; err != nil {
		return "", err
	}
	result, err := SaveAdtyTeamPricing(AdtyTeamPricingInput{
		TeamID:          teamID,
		ActorID:         actorID,
		DefaultPayRatio: &value,
		ExpectedVersion: team.PricingVersion,
	})
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", nil
	}
	return result.AuditEventID, nil
}

// adtyTeamDefaultPayRatio is "no discount": the team pays the ordinary price.
var adtyTeamDefaultPayRatio = decimal.NewFromInt(1)

func adtyTeamDiscountOrDefault(raw string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return adtyTeamDefaultPayRatio, nil
	}
	value, err := common.ParseBoundedDecimalString(raw, 4, 4)
	if err != nil {
		return decimal.Zero, ErrAdtyTeamInvalid
	}
	return value, nil
}

func ValidateAdtyTeamCreate(siteID, leaderID int, name, rawDiscount, key string) error {
	if siteID < 0 || leaderID <= 0 {
		return ErrAdtyTeamInvalid
	}
	if err := validateAdtyTeamName(strings.TrimSpace(name)); err != nil {
		return err
	}
	if len(strings.TrimSpace(key)) > 64 {
		return ErrAdtyTeamIdempotencyKey
	}
	discount, err := adtyTeamDiscountOrDefault(rawDiscount)
	if err != nil {
		return err
	}
	return validateAdtyTeamDiscountForSite(siteID, discount)
}

type adtyManagedTeamCreateSpec struct {
	actorID   int
	siteID    int
	leaderID  int
	name      string
	discount  decimal.Decimal
	key       string
	verifyTx  func(tx *gorm.DB) error
	recheckTx func(tx *gorm.DB) error
}

func createAdtyManagedTeamWithAudit(spec adtyManagedTeamCreateSpec) (*AdtyTeamCreated, string, bool, error) {
	if len(spec.key) > 64 {
		return nil, "", false, ErrAdtyTeamIdempotencyKey
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s", spec.actorID, spec.key))))
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%s", spec.siteID, spec.leaderID, spec.discount.String(), strings.TrimSpace(spec.name)))))

	var created *AdtyTeamCreated
	var event *model.AuditLog
	replayed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R6-006: Preserve canonical AdtySite -> User (id ASC) lock order.
		if spec.verifyTx != nil {
			if err := spec.verifyTx(tx); err != nil {
				return err
			}
		}
		if spec.key != "" {
			lockUserIDs := []int{spec.actorID}
			if spec.leaderID > 0 && spec.leaderID != spec.actorID {
				lockUserIDs = append(lockUserIDs, spec.leaderID)
			}
			sort.Ints(lockUserIDs)
			var prelockedUsers []model.User
			if err := model.AdtyLockForUpdate(tx).Select("id", "role").Where("id IN ?", lockUserIDs).Order("id ASC").Find(&prelockedUsers).Error; err != nil {
				return err
			}
			if spec.recheckTx != nil {
				if err := spec.recheckTx(tx); err != nil {
					return err
				}
			}
			var existing model.AdtyTeam
			if err := tx.Where("create_key = ?", digest).Limit(1).Find(&existing).Error; err != nil {
				return err
			}
			if existing.Id > 0 {
				if existing.CreateFingerprint != fingerprint {
					return model.ErrAdtyIdempotencyConflict
				}
				var member model.AdtyTeamMember
				if err := tx.Where("team_id = ? AND user_id = ?", existing.Id, spec.leaderID).First(&member).Error; err != nil {
					return err
				}
				created = &AdtyTeamCreated{Team: existing, Member: member}
				replayed = true
				return nil
			}
		}
		var err error
		created, err = createAdtyTeamTx(tx, spec.leaderID, spec.siteID, spec.name, spec.discount)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAdtyTeamForbidden
		}
		if err != nil {
			return err
		}
		if spec.key != "" {
			if err := tx.Model(&created.Team).Updates(map[string]any{"create_key": digest, "create_fingerprint": fingerprint}).Error; err != nil {
				return err
			}
		}
		event, err = appendAdtyOfficialAuditTx(tx, spec.actorID, spec.siteID, "team", strconv.FormatInt(created.Team.Id, 10), "adty.team.create", "", "", nil, map[string]any{"team_id": created.Team.Id, "site_id": spec.siteID, "leader_user_id": spec.leaderID, "name": created.Team.Name, "discount": spec.discount.String()}, model.AuditResultSuccess)
		return err
	})
	if err != nil {
		return nil, "", false, err
	}
	eventID := ""
	if event != nil && event.EventId != "" {
		eventID = event.EventId
		deliverAdtyCommittedAudit(*event)
	}
	return created, eventID, replayed, nil
}

func CreateAdtySiteTeamByRootWithAudit(actorId, siteId, leaderId int, name, rawDiscount string, keys ...string) (*AdtyTeamCreated, string, bool, error) {
	if siteId < 0 {
		return nil, "", false, ErrAdtyTeamInvalid
	}
	var actor model.User
	if err := model.DB.Select("id", "role").First(&actor, actorId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", false, ErrAdtyTeamForbidden
		}
		return nil, "", false, err
	}
	if actor.Role != common.RoleRootUser {
		return nil, "", false, ErrAdtyTeamForbidden
	}
	discount, err := adtyTeamDiscountOrDefault(rawDiscount)
	if err != nil {
		return nil, "", false, err
	}
	key := ""
	if len(keys) > 0 {
		key = strings.TrimSpace(keys[0])
	}
	return createAdtyManagedTeamWithAudit(adtyManagedTeamCreateSpec{
		actorID:  actorId,
		siteID:   siteId,
		leaderID: leaderId,
		name:     name,
		discount: discount,
		key:      key,
		verifyTx: func(tx *gorm.DB) error {
			if siteId <= 0 {
				return nil
			}
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, siteId).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyTeamForbidden
				}
				return err
			}
			if site.Status != model.AdtySiteStatusActive {
				return ErrAdtyTeamForbidden
			}
			return nil
		},
		recheckTx: func(tx *gorm.DB) error {
			var liveActor model.User
			if err := tx.Select("id", "role").First(&liveActor, actorId).Error; err != nil {
				return err
			}
			if liveActor.Role != common.RoleRootUser {
				return ErrAdtyTeamForbidden
			}
			return nil
		},
	})
}

func CreateAdtyOwnerSiteTeamWithAudit(ownerId, siteId, leaderId int, name, rawDiscount string, keys ...string) (*AdtyTeamCreated, string, bool, error) {
	if ownerId <= 0 || siteId <= 0 {
		return nil, "", false, ErrAdtyTeamForbidden
	}
	if leaderId <= 0 {
		return nil, "", false, ErrAdtyTeamInvalid
	}
	discount, err := adtyTeamDiscountOrDefault(rawDiscount)
	if err != nil {
		return nil, "", false, err
	}
	if err := validateAdtyTeamDiscountForSite(siteId, discount); err != nil {
		return nil, "", false, err
	}
	key := ""
	if len(keys) > 0 {
		key = strings.TrimSpace(keys[0])
	}
	return createAdtyManagedTeamWithAudit(adtyManagedTeamCreateSpec{
		actorID:  ownerId,
		siteID:   siteId,
		leaderID: leaderId,
		name:     name,
		discount: discount,
		key:      key,
		verifyTx: func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).First(&site, siteId).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrAdtyTeamForbidden
				}
				return err
			}
			if site.OwnerUserId != ownerId {
				return ErrAdtyTeamForbidden
			}
			if site.Status == model.AdtySiteStatusClosing {
				return ErrAdtySiteClosing
			}
			if site.Status != model.AdtySiteStatusActive {
				return ErrAdtyTeamForbidden
			}
			return nil
		},
	})
}

func validateAdtyTeamName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return common.NewMessage("Team name must contain 1 to 64 characters")
	}
	return nil
}

func createAdtyTeamTx(tx *gorm.DB, leaderId, siteId int, name string, discount decimal.Decimal) (*AdtyTeamCreated, error) {
	name = strings.TrimSpace(name)
	if err := validateAdtyTeamName(name); err != nil {
		return nil, err
	}
	if leaderId <= 0 || siteId < 0 {
		return nil, ErrAdtyTeamInvalid
	}
	if err := validateAdtyTeamDiscountForSite(siteId, discount); err != nil {
		return nil, err
	}
	if siteId > 0 {
		var site model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&site, siteId).Error; err != nil {
			return nil, err
		}
		if site.Status != model.AdtySiteStatusActive {
			return nil, ErrAdtyTeamForbidden
		}
	}
	leader, err := lockAdtyTeamUser(tx, leaderId)
	if err != nil {
		return nil, err
	}
	if leader.SiteId != siteId || leader.StaffSiteId != 0 || leader.Role != common.RoleCommonUser {
		return nil, ErrAdtyTeamForbidden
	}
	if err := rejectTeamStaffOrOwnerIdentityTx(tx, leader.Id); err != nil {
		return nil, err
	}
	if err := rejectActiveTeamMembership(tx, leader.Id); err != nil {
		return nil, err
	}
	team := model.AdtyTeam{SiteId: siteId, LeaderUserId: leader.Id, Name: name, Discount: discount, Status: model.AdtyTeamStatusActive}
	if err := tx.Create(&team).Error; err != nil {
		return nil, err
	}
	member := model.AdtyTeamMember{TeamId: team.Id, UserId: leader.Id, Role: model.AdtyTeamRoleLeader, Status: model.AdtyTeamMemberActive}
	if err := tx.Create(&member).Error; err != nil {
		return nil, mapAdtyTeamMemberWriteError(err)
	}
	return &AdtyTeamCreated{Team: team, Member: member}, nil
}

func appendAdtyTeamAuditTx(tx *gorm.DB, actorID, siteID int, objectType, objectID, action string, before, after any) (model.AuditLog, error) {
	entry, err := appendAdtyOfficialAuditTx(tx, actorID, siteID, objectType, objectID, action, "", "", before, after, model.AuditResultSuccess)
	if err != nil || entry == nil {
		return model.AuditLog{}, err
	}
	return *entry, nil
}
