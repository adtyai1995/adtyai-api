package service

import (
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func adtyUserActiveTeamTargets(userID, siteID int) ([]string, error) {
	return adtyUserActiveTeamTargetsWithDB(model.DB, userID, siteID)
}

func adtyUserActiveTeamTargetsWithDB(db *gorm.DB, userID, siteID int) ([]string, error) {
	if db == nil {
		db = model.DB
	}
	if userID <= 0 || db == nil {
		return nil, nil
	}
	hasTeamTable, err := model.AdtyTableExists(db, &model.AdtyTeam{})
	if err != nil {
		return nil, err
	}
	hasMemberTable, err := model.AdtyTableExists(db, &model.AdtyTeamMember{})
	if err != nil {
		return nil, err
	}
	if !hasTeamTable || !hasMemberTable {
		return nil, nil
	}
	var memberTeamIDs []int64
	if err := db.Model(&model.AdtyTeamMember{}).
		Where("user_id = ? AND status = ?", userID, model.AdtyTeamMemberActive).
		Pluck("team_id", &memberTeamIDs).Error; err != nil {
		return nil, err
	}
	if len(memberTeamIDs) == 0 {
		return nil, nil
	}
	var activeTeamIDs []int64
	if err := db.Model(&model.AdtyTeam{}).
		Where("id IN ? AND site_id = ? AND status = ?", memberTeamIDs, siteID, model.AdtyTeamStatusActive).
		Pluck("id", &activeTeamIDs).Error; err != nil {
		return nil, err
	}
	if len(activeTeamIDs) == 0 {
		return nil, nil
	}
	targets := make([]string, 0, len(activeTeamIDs))
	for _, tid := range activeTeamIDs {
		targets = append(targets, fmt.Sprintf("team:%d", tid))
	}
	return targets, nil
}

func adtyUserIsStaffWithDB(db *gorm.DB, user *model.User) (bool, error) {
	if user == nil || user.Id <= 0 {
		return false, nil
	}
	if user.StaffSiteId > 0 {
		return true, nil
	}
	if db == nil {
		db = model.DB
	}
	if db == nil {
		return false, nil
	}
	hasStaffTable, err := model.AdtyTableExists(db, &model.AdtySiteStaff{})
	if err != nil {
		return false, err
	}
	if !hasStaffTable {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtySiteStaff{}).Where("user_id = ?", user.Id).Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyUserOwnsOpenSiteWithDB(db *gorm.DB, userID int) (bool, error) {
	if db == nil {
		db = model.DB
	}
	if db == nil || userID <= 0 {
		return false, nil
	}
	hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtySite{}).
		Where("owner_user_id = ? AND status IN ?", userID, adtyOpenSiteStatuses).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyUserOwnedOpenSiteIDsWithDB(db *gorm.DB, userID int) ([]int, error) {
	if db == nil {
		db = model.DB
	}
	if db == nil || userID <= 0 {
		return nil, nil
	}
	hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
	if err != nil {
		return nil, err
	}
	if !hasSiteTable {
		return nil, nil
	}
	var ids []int
	if err := db.Model(&model.AdtySite{}).
		Where("id > 0 AND owner_user_id = ? AND status IN ?", userID, adtyOpenSiteStatuses).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func adtyUserOwnsSpecificOpenSiteWithDB(db *gorm.DB, userID, siteID int) (bool, error) {
	if db == nil {
		db = model.DB
	}
	if db == nil || userID <= 0 || siteID <= 0 {
		return false, nil
	}
	hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
	if err != nil {
		return false, err
	}
	if !hasSiteTable {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtySite{}).
		Where("id = ? AND owner_user_id = ? AND status IN ?", siteID, userID, adtyOpenSiteStatuses).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyUserInActiveTeamOnSiteWithDB(db *gorm.DB, userID, siteID int) (bool, error) {
	if db == nil {
		db = model.DB
	}
	if db == nil || userID <= 0 {
		return false, nil
	}
	hasTeamTable, err := model.AdtyTableExists(db, &model.AdtyTeam{})
	if err != nil {
		return false, err
	}
	if !hasTeamTable {
		return false, nil
	}
	targets, err := adtyUserActiveTeamTargetsWithDB(db, userID, siteID)
	if err != nil {
		return false, err
	}
	if len(targets) > 0 {
		return true, nil
	}
	var leaderCount int64
	if err := db.Model(&model.AdtyTeam{}).
		Where("site_id = ? AND leader_user_id = ? AND status = ?", siteID, userID, model.AdtyTeamStatusActive).
		Count(&leaderCount).Error; err != nil {
		return false, err
	}
	return leaderCount > 0, nil
}

func adtyUserCanReadPublicationWithErr(user *model.User, pub *model.AdtyNotificationPublication) (bool, error) {
	if user == nil || pub == nil || user.Id <= 0 || user.Status != common.UserStatusEnabled || pub.Status != "published" {
		return false, nil
	}
	if audiences := pub.ParsedTargetAudiences(); len(audiences) > 0 {
		isStaff, err := adtyUserIsStaffWithDB(model.DB, user)
		if err != nil {
			return false, err
		}
		isSiteOwner, err := adtyUserOwnsOpenSiteWithDB(model.DB, user.Id)
		if err != nil {
			return false, err
		}
		var firstErr error
		for _, aud := range audiences {
			switch aud {
			case "main_users":
				if user.SiteId == 0 && !isSiteOwner && !isStaff {
					return true, nil
				}
			case "all_site_owners":
				if isSiteOwner {
					return true, nil
				}
			case "site_users":
				if !isStaff && user.SiteId > 0 && slices.Contains(pub.EffectiveTargetSiteIDs(), user.SiteId) {
					return true, nil
				}
			case "main_teams":
				if !isStaff && user.SiteId == 0 {
					inTeam, err := adtyUserInActiveTeamOnSiteWithDB(model.DB, user.Id, 0)
					if err != nil {
						if firstErr == nil {
							firstErr = err
						}
						continue
					}
					if inTeam {
						return true, nil
					}
				}
			case "site_teams":
				if !isStaff && user.SiteId > 0 && slices.Contains(pub.EffectiveTargetSiteIDs(), user.SiteId) {
					inTeam, err := adtyUserInActiveTeamOnSiteWithDB(model.DB, user.Id, user.SiteId)
					if err != nil {
						if firstErr == nil {
							firstErr = err
						}
						continue
					}
					if inTeam {
						return true, nil
					}
				}
			}
		}
		if firstErr != nil {
			return false, firstErr
		}
		return false, nil
	}
	switch pub.Audience {
	case "all_sites", "all_users", "all":
		return true, nil
	case "site":
		return user.SiteId == pub.TargetSiteId && pub.TargetSiteId > 0, nil
	case "user":
		if user.StaffSiteId != 0 || pub.TargetSiteName != fmt.Sprintf("user:%d", user.Id) {
			return false, nil
		}
		if pub.IssuerSiteId > 0 && pub.TargetSiteId != pub.IssuerSiteId {
			return false, nil
		}
		isStaff, err := adtyUserIsStaffWithDB(model.DB, user)
		if err != nil {
			return false, err
		}
		if isStaff {
			return false, nil
		}
		if user.SiteId == pub.TargetSiteId {
			return true, nil
		}
		if pub.IssuerSiteId == 0 && pub.TargetSiteId > 0 && user.SiteId == 0 {
			owned, err := adtyUserOwnsSpecificOpenSiteWithDB(model.DB, user.Id, pub.TargetSiteId)
			if err != nil {
				return false, err
			}
			return owned, nil
		}
		return false, nil
	case "team":
		if user.StaffSiteId != 0 || user.SiteId != pub.TargetSiteId {
			return false, nil
		}
		targets, err := adtyUserActiveTeamTargets(user.Id, pub.TargetSiteId)
		if err != nil {
			return false, err
		}
		return slices.Contains(targets, pub.TargetSiteName), nil
	default:
		return false, nil
	}
}

type adtyNotificationViewerContext struct {
	UserID         int
	UserSiteID     int
	IsAdmin        bool
	IsStaff        bool
	IsSiteOwner    bool
	InMainTeam     bool
	ViewerSite     *model.AdtySite
	OwnsViewerSite bool
}

type adtyNotificationPreload struct {
	HasTranslationTable bool
	TranslationHeads    map[string]model.AdtyTranslationHead
	HasSiteTable        bool
	IssuerSites         map[int]model.AdtySite
	HasDispositionTable bool
	OpenAnomalyRefs     map[string]bool
	Viewer              *adtyNotificationViewerContext
}

func adtyQuoteColumn(db *gorm.DB, name string) string {
	if db != nil && db.Dialector != nil {
		var sb strings.Builder
		db.Dialector.QuoteTo(&sb, name)
		return sb.String()
	}
	if db != nil && db.Statement != nil {
		return db.Statement.Quote(name)
	}
	return name
}

func adtyPublicationNotHiddenSQL(db *gorm.DB) string {
	pubIDExpr := "'publication:' || CAST(adty_notifications.id AS TEXT)"
	return "NOT EXISTS (SELECT 1 FROM adty_user_inbox_states h WHERE h.user_id = ? AND h.scope = 'hide' AND h.site_id = 0 AND (h.item_key = adty_notifications.read_key OR h.item_key = " + pubIDExpr + "))"
}

func adtyTicketNoticeNotHiddenSQL(db *gorm.DB) string {
	return "NOT EXISTS (SELECT 1 FROM adty_user_inbox_states h WHERE h.user_id = ? AND h.scope = 'hide' AND h.site_id = 0 AND h.item_key = adty_notifications.read_key)"
}

func preloadAdtyNotificationBatch(db *gorm.DB, rows []model.AdtyNotificationPublication, viewer *adtyNotificationViewerContext) (*adtyNotificationPreload, error) {
	preloaded := &adtyNotificationPreload{
		TranslationHeads: map[string]model.AdtyTranslationHead{},
		IssuerSites:      map[int]model.AdtySite{},
		OpenAnomalyRefs:  map[string]bool{},
		Viewer:           viewer,
	}
	if db == nil || len(rows) == 0 {
		return preloaded, nil
	}
	transKeys := make([]string, 0, len(rows)*2)
	transSeen := make(map[int]struct{}, len(rows))
	issuerSiteIDs := make([]int, 0)
	issuerSeen := make(map[int]struct{})
	pubPtrs := make([]*model.AdtyNotificationPublication, 0, len(rows))
	for i := range rows {
		pubPtrs = append(pubPtrs, &rows[i])
		if rows[i].Id > 0 {
			if _, ok := transSeen[rows[i].Id]; !ok {
				transSeen[rows[i].Id] = struct{}{}
				transKeys = append(transKeys,
					adtyNotificationTranslationKey(rows[i].Id),
					adtyNotificationTitleTranslationKey(rows[i].Id),
				)
			}
		}
		if rows[i].IssuerSiteId > 0 {
			if _, ok := issuerSeen[rows[i].IssuerSiteId]; !ok {
				issuerSeen[rows[i].IssuerSiteId] = struct{}{}
				issuerSiteIDs = append(issuerSiteIDs, rows[i].IssuerSiteId)
			}
		}
	}
	if len(transKeys) > 0 {
		hasTransTable, err := model.AdtyTableExists(db, &model.AdtyTranslationHead{})
		if err != nil {
			return nil, err
		}
		if hasTransTable {
			preloaded.HasTranslationTable = true
			var heads []model.AdtyTranslationHead
			if err := db.Where("object_key IN ?", transKeys).Find(&heads).Error; err != nil {
				return nil, err
			}
			for _, head := range heads {
				preloaded.TranslationHeads[head.ObjectKey] = head
			}
		}
	}
	if len(issuerSiteIDs) > 0 {
		hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
		if err != nil {
			return nil, err
		}
		if hasSiteTable {
			preloaded.HasSiteTable = true
			var sites []model.AdtySite
			if err := db.Select("id", "subdomain", "root_domain", "brand").Where("id IN ?", issuerSiteIDs).Find(&sites).Error; err != nil {
				return nil, err
			}
			for _, site := range sites {
				preloaded.IssuerSites[site.Id] = site
			}
		}
	}
	openRefs, hasDisp := adtyBatchOpenAnomalyRefs(db, pubPtrs)
	preloaded.HasDispositionTable = hasDisp
	if openRefs != nil {
		preloaded.OpenAnomalyRefs = openRefs
	}
	return preloaded, nil
}

// A matching Host alone does not entitle an unrelated account to site content.
// Account membership is read from SQL rather than client parameters or caches.
func adtyVisibleNotificationPublications(userID int, site *model.AdtySite) (*gorm.DB, error) {
	return adtyVisibleNotificationPublicationsWithDB(model.DB, userID, site)
}

func adtyVisibleNotificationPublicationsWithDB(db *gorm.DB, userID int, site *model.AdtySite) (*gorm.DB, error) {
	query, _, err := adtyVisibleNotificationPublicationsWithViewer(db, userID, site)
	return query, err
}

func adtyVisibleNotificationPublicationsWithViewer(db *gorm.DB, userID int, site *model.AdtySite) (*gorm.DB, adtyNotificationViewerContext, error) {
	var viewer adtyNotificationViewerContext
	if db == nil {
		db = model.DB
	}
	var user model.User
	if err := db.First(&user, userID).Error; err != nil {
		return nil, viewer, err
	}
	query := db.Model(&model.AdtyNotificationPublication{}).Where("notice_kind IN ? AND status = ?", []string{"", model.AdtyNoticeKindPublication}, "published")
	userTarget := fmt.Sprintf("user:%d", userID)
	// 可见性规则（A.18.2 / R-32 #12）：
	// 旧记录（target_audiences 为空）：
	//   all_users / all_sites / all -> 全平台可见
	//   site + target_site_id       -> 目标分站成员与站长可见
	//   team / user                 -> 同站对应活跃团队成员或本人可见
	// 新记录（target_audiences 非空，多选并集）：
	//   main_users                  -> 仅主站 site_id=0 且非站长且非员工用户可见，绝不出现在分站
	//   all_site_owners             -> 仅活跃/暂停/关站中分站的站长可见
	//   site_users + target_site_ids-> 仅所选分站（或分站自发）的非员工用户（含团队成员/负责人）可见
	//   main_teams                  -> 仅主站 site_id=0 活跃团队成员与负责人可见
	//   site_teams                  -> 仅该分站活跃团队成员与负责人可见
	platformAudiences := []string{"all_users", "all_sites", "all"}

	isStaff, err := adtyUserIsStaffWithDB(db, &user)
	if err != nil {
		return nil, viewer, err
	}
	var ownedOpenSiteIDs []int
	if user.SiteId == 0 && user.StaffSiteId == 0 {
		ownedOpenSiteIDs, err = adtyUserOwnedOpenSiteIDsWithDB(db, userID)
		if err != nil {
			return nil, viewer, err
		}
	}
	isSiteOwner := len(ownedOpenSiteIDs) > 0
	if !isSiteOwner && (user.SiteId != 0 || user.StaffSiteId != 0) {
		isSiteOwner, err = adtyUserOwnsOpenSiteWithDB(db, userID)
		if err != nil {
			return nil, viewer, err
		}
	}
	viewer = adtyNotificationViewerContext{
		UserID:      user.Id,
		UserSiteID:  user.SiteId,
		IsAdmin:     user.Role >= common.RoleAdminUser,
		IsStaff:     isStaff,
		IsSiteOwner: isSiteOwner,
	}

	clauses := make([]string, 0, 8)
	args := make([]any, 0, 16)
	addClause := func(sql string, clauseArgs ...any) {
		clauses = append(clauses, "("+sql+")")
		args = append(args, clauseArgs...)
	}

	addClause("COALESCE(target_audiences, '') IN ('', '[]') AND audience IN ?", platformAudiences)

	if site == nil {
		if user.SiteId == 0 && !isStaff {
			addClause("audience = ? AND target_site_id = 0 AND target_site_name = ?", "user", userTarget)
			if user.StaffSiteId == 0 && len(ownedOpenSiteIDs) > 0 {
				addClause("COALESCE(target_audiences, '') IN ('', '[]') AND audience = ? AND issuer_site_id = 0 AND target_site_id IN ? AND target_site_name = ?", "user", ownedOpenSiteIDs, userTarget)
			}
			teamTargets, err := adtyUserActiveTeamTargetsWithDB(db, userID, 0)
			if err != nil {
				return nil, viewer, err
			}
			if len(teamTargets) > 0 {
				addClause("audience = ? AND target_site_id = 0 AND target_site_name IN ?", "team", teamTargets)
			}
			if !isSiteOwner {
				addClause("target_audiences LIKE ?", `%"main_users"%`)
			}
			inMainTeam := len(teamTargets) > 0
			if !inMainTeam {
				inMainTeam, err = adtyUserInActiveTeamOnSiteWithDB(db, userID, 0)
				if err != nil {
					return nil, viewer, err
				}
			}
			viewer.InMainTeam = inMainTeam
			if inMainTeam {
				addClause("target_audiences LIKE ?", `%"main_teams"%`)
			}
		}
		if isSiteOwner {
			addClause("target_audiences LIKE ?", `%"all_site_owners"%`)
		}
		return query.Where(strings.Join(clauses, " OR "), args...), viewer, nil
	}

	var current model.AdtySite
	if err := db.First(&current, site.Id).Error; err != nil {
		return nil, viewer, err
	}
	viewer.ViewerSite = &current
	viewer.OwnsViewerSite = isSiteOwner && current.OwnerUserId == userID
	if user.SiteId != site.Id && current.OwnerUserId != userID {
		// 只是访问了这个域名、并不属于这个站：平台级公告照常，站内定向内容不给。
		return query.Where(strings.Join(clauses, " OR "), args...), viewer, nil
	}

	addClause("COALESCE(target_audiences, '') IN ('', '[]') AND audience = ? AND target_site_id = ?", "site", site.Id)
	if isSiteOwner && current.OwnerUserId == userID {
		addClause("target_audiences LIKE ?", `%"all_site_owners"%`)
	}

	if user.SiteId == site.Id && !isStaff {
		addClause("audience = ? AND target_site_id = ? AND target_site_name = ?", "user", site.Id, userTarget)
		teamTargets, err := adtyUserActiveTeamTargetsWithDB(db, userID, site.Id)
		if err != nil {
			return nil, viewer, err
		}
		if len(teamTargets) > 0 {
			addClause("audience = ? AND target_site_id = ? AND target_site_name IN ?", "team", site.Id, teamTargets)
		}
		siteMatchSQL, siteMatchArgs := model.AdtyNotificationTargetSiteMatchSQL(site.Id, true)
		siteArgs := make([]any, 0, 1+len(siteMatchArgs))
		siteArgs = append(siteArgs, `%"site_users"%`)
		siteArgs = append(siteArgs, siteMatchArgs...)
		addClause("target_audiences LIKE ? AND ("+siteMatchSQL+")", siteArgs...)

		inSiteTeam := len(teamTargets) > 0
		if !inSiteTeam {
			inSiteTeam, err = adtyUserInActiveTeamOnSiteWithDB(db, userID, site.Id)
			if err != nil {
				return nil, viewer, err
			}
		}
		if inSiteTeam {
			teamSiteSQL, teamSiteArgs := model.AdtyNotificationTargetSiteMatchSQL(site.Id, true)
			teamArgs := make([]any, 0, 1+len(teamSiteArgs))
			teamArgs = append(teamArgs, `%"site_teams"%`)
			teamArgs = append(teamArgs, teamSiteArgs...)
			addClause("target_audiences LIKE ? AND ("+teamSiteSQL+")", teamArgs...)
		}
	} else if !isStaff && user.SiteId == 0 && user.StaffSiteId == 0 && current.OwnerUserId == userID && slices.Contains(ownedOpenSiteIDs, site.Id) {
		addClause("COALESCE(target_audiences, '') IN ('', '[]') AND audience = ? AND issuer_site_id = 0 AND target_site_id = ? AND target_site_name = ?", "user", site.Id, userTarget)
	}

	return query.Where(strings.Join(clauses, " OR "), args...), viewer, nil
}

type resolvedAdtyNotificationTargets struct {
	Audience            string
	TargetAudiences     string
	TargetSiteIDs       string
	TargetSiteId        int
	TargetSiteName      string
	UsesTargetAudiences bool
}

func resolveAdtyNotificationTargets(issuer *model.AdtySite, issuerID int, input AdtyNotificationInput, existing *model.AdtyNotificationPublication) (resolvedAdtyNotificationTargets, error) {
	resolved, err := resolveAdtyNotificationTargetsCore(issuer, issuerID, input, existing)
	if err != nil {
		return resolvedAdtyNotificationTargets{}, err
	}
	// GAP-P1-16: Once an announcement is published, its audience is permanently locked.
	if existing != nil && existing.Status == "published" {
		if !adtyNotificationAudienceEqual(existing, resolved) {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Cannot change audience of a published announcement")
		}
	}
	return resolved, nil
}

func adtyNotificationAudienceEqual(existing *model.AdtyNotificationPublication, resolved resolvedAdtyNotificationTargets) bool {
	if existing == nil {
		return false
	}
	if strings.TrimSpace(existing.Audience) != strings.TrimSpace(resolved.Audience) {
		return false
	}
	if existing.TargetSiteId != resolved.TargetSiteId {
		return false
	}
	if (existing.Audience == "user" || existing.Audience == "team") &&
		strings.TrimSpace(existing.TargetSiteName) != strings.TrimSpace(resolved.TargetSiteName) {
		return false
	}
	existAuds := append([]string(nil), existing.ParsedTargetAudiences()...)
	slices.Sort(existAuds)
	var resAuds []string
	if strings.TrimSpace(resolved.TargetAudiences) != "" {
		_ = common.UnmarshalJsonStr(resolved.TargetAudiences, &resAuds)
	}
	slices.Sort(resAuds)
	if !slices.Equal(existAuds, resAuds) {
		return false
	}
	existSites := append([]int(nil), existing.ParsedTargetSiteIDs()...)
	slices.Sort(existSites)
	var resSites []int
	if strings.TrimSpace(resolved.TargetSiteIDs) != "" {
		_ = common.UnmarshalJsonStr(resolved.TargetSiteIDs, &resSites)
	}
	slices.Sort(resSites)
	return slices.Equal(existSites, resSites)
}

func resolveAdtyNotificationTargetsCore(issuer *model.AdtySite, issuerID int, input AdtyNotificationInput, existing *model.AdtyNotificationPublication) (resolvedAdtyNotificationTargets, error) {
	rawAudience := strings.TrimSpace(input.Audience)
	if existing != nil && existing.Status == "published" &&
		rawAudience == "" && len(input.TargetAudiences) == 0 &&
		input.TargetSiteId == 0 && len(input.TargetSiteIDs) == 0 &&
		input.TargetTeamId == 0 && input.TargetUserId == 0 {
		return resolvedAdtyNotificationTargets{
			Audience:            existing.Audience,
			TargetAudiences:     existing.TargetAudiences,
			TargetSiteIDs:       existing.TargetSiteIDs,
			TargetSiteId:        existing.TargetSiteId,
			TargetSiteName:      existing.TargetSiteName,
			UsesTargetAudiences: len(existing.ParsedTargetAudiences()) > 0,
		}, nil
	}
	if existing != nil && (existing.Audience == "user" || existing.Audience == "team") && len(existing.ParsedTargetAudiences()) == 0 {
		hasTargetAudiences := false
		for _, item := range input.TargetAudiences {
			if strings.TrimSpace(item) != "" {
				hasTargetAudiences = true
				break
			}
		}
		if hasTargetAudiences || len(input.TargetSiteIDs) > 0 {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Targeted user or team notifications cannot be broadened to group broadcasts")
		}
		if len(input.TargetAudiences) > 0 {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		if rawAudience != "" && rawAudience != existing.Audience {
			switch rawAudience {
			case "all", "all_users", "all_sites", "site", "multi",
				"main_users", "main_teams", "site_users", "site_teams",
				"subsite_users", "all_site_owners":
				return resolvedAdtyNotificationTargets{}, common.NewMessage("Targeted user or team notifications cannot be broadened to group broadcasts")
			case "team":
				if existing.Audience == "user" {
					return resolvedAdtyNotificationTargets{}, common.NewMessage("Targeted user or team notifications cannot be broadened to group broadcasts")
				}
				return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
			default:
				return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
			}
		}
		return resolvedAdtyNotificationTargets{
			Audience:            existing.Audience,
			TargetAudiences:     existing.TargetAudiences,
			TargetSiteIDs:       existing.TargetSiteIDs,
			TargetSiteId:        existing.TargetSiteId,
			TargetSiteName:      existing.TargetSiteName,
			UsesTargetAudiences: false,
		}, nil
	}
	useMulti := len(input.TargetAudiences) > 0 || slices.Contains(adtyNewTargetAudiences, rawAudience)
	if !useMulti {
		if !slices.Contains([]string{"all_users", "all_sites", "site", "team", "user"}, rawAudience) {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		input.Audience = rawAudience
		targetSiteID, targetSiteName, err := resolveAdtyNotificationTarget(issuer, issuerID, input)
		if err != nil {
			return resolvedAdtyNotificationTargets{}, err
		}
		return resolvedAdtyNotificationTargets{
			Audience:       rawAudience,
			TargetSiteId:   targetSiteID,
			TargetSiteName: targetSiteName,
		}, nil
	}

	rawList := input.TargetAudiences
	if len(rawList) == 0 && rawAudience != "" {
		rawList = []string{rawAudience}
	}
	allowed := adtyRootTargetAudiences
	if issuer != nil {
		allowed = adtySubsiteTargetAudiences
	}
	audiences := make([]string, 0, len(rawList))
	for _, item := range rawList {
		aud := strings.TrimSpace(item)
		if !slices.Contains(allowed, aud) {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		if !slices.Contains(audiences, aud) {
			audiences = append(audiences, aud)
		}
	}
	if len(audiences) == 0 || input.TargetTeamId != 0 || input.TargetUserId != 0 {
		return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
	}
	slices.Sort(audiences)
	audiencesJSON, err := common.Marshal(audiences)
	if err != nil {
		return resolvedAdtyNotificationTargets{}, err
	}

	summaryAudience := "multi"
	if len(audiences) == 1 {
		summaryAudience = audiences[0]
	}

	if issuer != nil {
		if input.TargetSiteId != 0 && input.TargetSiteId != issuerID {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		for _, sid := range input.TargetSiteIDs {
			if sid != issuerID {
				return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
			}
		}
		siteIDsJSON, err := common.Marshal([]int{issuerID})
		if err != nil {
			return resolvedAdtyNotificationTargets{}, err
		}
		return resolvedAdtyNotificationTargets{
			Audience:            summaryAudience,
			TargetAudiences:     string(audiencesJSON),
			TargetSiteIDs:       string(siteIDsJSON),
			TargetSiteId:        issuerID,
			TargetSiteName:      AdtySiteDisplayHost(issuer),
			UsesTargetAudiences: true,
		}, nil
	}

	// Main-site Root (issuer == nil)
	hasSiteUsers := slices.Contains(audiences, "site_users")
	if !hasSiteUsers {
		if len(input.TargetSiteIDs) > 0 || input.TargetSiteId != 0 {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		return resolvedAdtyNotificationTargets{
			Audience:            summaryAudience,
			TargetAudiences:     string(audiencesJSON),
			TargetSiteIDs:       "[]",
			UsesTargetAudiences: true,
		}, nil
	}

	rawSiteIDs := input.TargetSiteIDs
	if len(rawSiteIDs) == 0 && input.TargetSiteId > 0 {
		rawSiteIDs = []int{input.TargetSiteId}
	}
	siteIDs := make([]int, 0, len(rawSiteIDs))
	for _, sid := range rawSiteIDs {
		if sid <= 0 {
			return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
		}
		if !slices.Contains(siteIDs, sid) {
			siteIDs = append(siteIDs, sid)
		}
	}
	if len(siteIDs) == 0 {
		return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
	}
	slices.Sort(siteIDs)

	var sites []model.AdtySite
	if err := model.DB.Where("id IN ? AND status IN ? AND archived_hidden_at = 0", siteIDs, adtyOpenSiteStatuses).Order("id ASC").Find(&sites).Error; err != nil {
		return resolvedAdtyNotificationTargets{}, err
	}
	if len(sites) != len(siteIDs) {
		return resolvedAdtyNotificationTargets{}, common.NewMessage("Invalid parameters")
	}
	hosts := make([]string, 0, len(sites))
	for i := range sites {
		hosts = append(hosts, AdtySiteDisplayHost(&sites[i]))
	}
	siteIDsJSON, err := common.Marshal(siteIDs)
	if err != nil {
		return resolvedAdtyNotificationTargets{}, err
	}
	targetSiteID := 0
	if len(siteIDs) == 1 {
		targetSiteID = siteIDs[0]
	}
	return resolvedAdtyNotificationTargets{
		Audience:            summaryAudience,
		TargetAudiences:     string(audiencesJSON),
		TargetSiteIDs:       string(siteIDsJSON),
		TargetSiteId:        targetSiteID,
		TargetSiteName:      truncateAdtyRunes(strings.Join(hosts, ", "), 255),
		UsesTargetAudiences: true,
	}, nil
}

func resolveAdtyNotificationTarget(issuer *model.AdtySite, issuerID int, input AdtyNotificationInput) (int, string, error) {
	switch input.Audience {
	case "all_users", "all_sites":
		if issuer != nil || input.TargetSiteId != 0 || input.TargetTeamId != 0 || input.TargetUserId != 0 {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		return 0, "", nil
	case "site":
		if input.TargetSiteId <= 0 || input.TargetTeamId != 0 || input.TargetUserId != 0 {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		if issuer != nil && input.TargetSiteId != issuerID {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		var target model.AdtySite
		if err := model.DB.Where("id = ? AND status = ?", input.TargetSiteId, model.AdtySiteStatusActive).First(&target).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return 0, "", common.NewMessage("Invalid parameters")
			}
			return 0, "", err
		}
		return input.TargetSiteId, AdtySiteDisplayHost(&target), nil
	case "team":
		if input.TargetTeamId <= 0 || input.TargetUserId != 0 || input.TargetSiteId < 0 {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		hasTeamTable, err := model.AdtyTableExists(model.DB, &model.AdtyTeam{})
		if err != nil {
			return 0, "", err
		}
		if !hasTeamTable {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		var team model.AdtyTeam
		if err := model.DB.Where("id = ? AND status = ?", input.TargetTeamId, model.AdtyTeamStatusActive).First(&team).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return 0, "", common.NewMessage("Invalid parameters")
			}
			return 0, "", err
		}
		if issuer != nil {
			if team.SiteId != issuerID || (input.TargetSiteId != 0 && input.TargetSiteId != issuerID) {
				return 0, "", common.NewMessage("Invalid parameters")
			}
		} else {
			if input.TargetSiteId > 0 && team.SiteId != input.TargetSiteId {
				return 0, "", common.NewMessage("Invalid parameters")
			}
			if team.SiteId > 0 {
				var targetSite model.AdtySite
				if err := model.DB.Where("id = ? AND status = ?", team.SiteId, model.AdtySiteStatusActive).First(&targetSite).Error; err != nil {
					if err == gorm.ErrRecordNotFound {
						return 0, "", common.NewMessage("Invalid parameters")
					}
					return 0, "", err
				}
			}
		}
		return team.SiteId, fmt.Sprintf("team:%d", team.Id), nil
	case "user":
		if input.TargetUserId <= 0 || input.TargetTeamId != 0 || input.TargetSiteId < 0 {
			return 0, "", common.NewMessage("Invalid parameters")
		}
		var targetUser model.User
		if err := model.DB.Select("id", "username", "site_id", "staff_site_id", "status").
			Where("id = ? AND status = ? AND staff_site_id = 0", input.TargetUserId, common.UserStatusEnabled).
			First(&targetUser).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return 0, "", common.NewMessage("Invalid parameters")
			}
			return 0, "", err
		}
		hasStaffTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteStaff{})
		if err != nil {
			return 0, "", err
		}
		if hasStaffTable {
			var staffCount int64
			if err := model.DB.Model(&model.AdtySiteStaff{}).Where("user_id = ?", targetUser.Id).Count(&staffCount).Error; err != nil {
				return 0, "", err
			}
			if staffCount > 0 {
				return 0, "", common.NewMessage("Invalid parameters")
			}
		}
		if issuer != nil {
			if targetUser.SiteId != issuerID || (input.TargetSiteId != 0 && input.TargetSiteId != issuerID) {
				return 0, "", common.NewMessage("Invalid parameters")
			}
		} else {
			if input.TargetSiteId > 0 && targetUser.SiteId != input.TargetSiteId {
				return 0, "", common.NewMessage("Invalid parameters")
			}
			if targetUser.SiteId > 0 {
				var targetSite model.AdtySite
				if err := model.DB.Where("id = ? AND status = ?", targetUser.SiteId, model.AdtySiteStatusActive).First(&targetSite).Error; err != nil {
					if err == gorm.ErrRecordNotFound {
						return 0, "", common.NewMessage("Invalid parameters")
					}
					return 0, "", err
				}
			}
		}
		return targetUser.SiteId, fmt.Sprintf("user:%d", targetUser.Id), nil
	default:
		return 0, "", common.NewMessage("Invalid parameters")
	}
}
