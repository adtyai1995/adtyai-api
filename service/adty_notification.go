package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AdtyNotificationInbox struct {
	Notice             string           `json:"notice"`
	NoticeKey          string           `json:"notice_key"`
	Announcements      []map[string]any `json:"announcements"`
	ReadKeys           []string         `json:"read_keys"`
	NextTicketBeforeId int64            `json:"next_ticket_before_id"`
	NextBeforeId       int              `json:"next_before_id"`
	UnreadPublications int64            `json:"unread_publications"`
}

func adtyTodoSiteID(userID int, site *model.AdtySite) int {
	if userID > 0 && model.DB != nil {
		var user model.User
		if model.DB.Select("id", "site_id").Where("id = ?", userID).Limit(1).Find(&user).RowsAffected > 0 {
			return user.SiteId
		}
	}
	if site != nil {
		return site.Id
	}
	return 0
}

func adtyNotificationVersion(source string) string {
	hash := sha256.Sum256([]byte(source))
	return hex.EncodeToString(hash[:])
}

// adtyCurrentNotificationInbox uses the same Host boundary as public Notice and
// status. Version keys bind reads to the actual content shown by this response.
func adtyCurrentNotificationInbox(site *model.AdtySite) (AdtyNotificationInbox, []string, error) {
	inbox := AdtyNotificationInbox{Announcements: []map[string]any{}, ReadKeys: []string{}}
	keys := []string{}
	if site != nil {
		inbox.Notice = strings.TrimSpace(AdtyBrandFor(site).Notice)
		if inbox.Notice != "" {
			inbox.NoticeKey = adtyNotificationVersion(fmt.Sprintf("site:%d:notice:%s", site.Id, inbox.Notice))
			keys = append(keys, inbox.NoticeKey)
		}
		return inbox, keys, nil
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	inbox.Notice = strings.TrimSpace(common.OptionMap["Notice"])
	if inbox.Notice != "" {
		inbox.NoticeKey = adtyNotificationVersion("notice:" + inbox.Notice)
		keys = append(keys, inbox.NoticeKey)
	}
	return inbox, keys, nil
}

func formatAdtyNotificationItemForViewer(row model.AdtyNotificationPublication, viewerSite *model.AdtySite, preloaded *adtyNotificationPreload) (map[string]any, error) {
	var bodyHead *model.AdtyTranslationHead
	var titleHead *model.AdtyTranslationHead
	if preloaded != nil {
		if row.Id > 0 && preloaded.HasTranslationTable {
			if head, ok := preloaded.TranslationHeads[adtyNotificationTranslationKey(row.Id)]; ok {
				h := head
				bodyHead = &h
			}
			if head, ok := preloaded.TranslationHeads[adtyNotificationTitleTranslationKey(row.Id)]; ok {
				h := head
				titleHead = &h
			}
		}
	} else if row.Id > 0 && model.DB != nil {
		hasTransTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
		if err != nil {
			return nil, err
		}
		if hasTransTable {
			var heads []model.AdtyTranslationHead
			keys := []string{adtyNotificationTranslationKey(row.Id), adtyNotificationTitleTranslationKey(row.Id)}
			if err := model.DB.Where("object_key IN ?", keys).Find(&heads).Error; err != nil {
				return nil, err
			}
			for i := range heads {
				switch heads[i].ObjectKey {
				case keys[0]:
					h := heads[i]
					bodyHead = &h
				case keys[1]:
					h := heads[i]
					titleHead = &h
				}
			}
		}
	}
	content := resolveAdtyNotificationDisplayContentWithHead(row, bodyHead)
	var targetTeamID int64
	var targetUserID int
	if row.Audience == "team" {
		if raw, ok := strings.CutPrefix(row.TargetSiteName, "team:"); ok {
			targetTeamID, _ = strconv.ParseInt(raw, 10, 64)
		}
	} else if row.Audience == "user" {
		if raw, ok := strings.CutPrefix(row.TargetSiteName, "user:"); ok {
			targetUserID, _ = strconv.Atoi(raw)
		}
	}
	var viewer *adtyNotificationViewerContext
	if preloaded != nil {
		viewer = preloaded.Viewer
	}
	var resolvedSite *model.AdtySite
	ownsViewerSite := false
	isManagementViewer := false
	if viewerSite != nil {
		resolvedSite = viewerSite
		if viewer != nil && viewer.ViewerSite != nil && viewer.ViewerSite.Id == viewerSite.Id {
			resolvedSite = viewer.ViewerSite
		}
		ownsViewerSite = viewer != nil && viewer.OwnsViewerSite
		isManagementViewer = ownsViewerSite || (viewer != nil && viewer.IsAdmin)
	} else {
		isManagementViewer = viewer != nil && (viewer.IsSiteOwner || viewer.IsAdmin)
	}

	var publisherLabel string
	if viewerSite != nil && !isManagementViewer {
		// On subsites, C-end viewers must never see the main-site system name when Root
		// publishes a targeted subsite or platform announcement.
		publisherLabel = strings.TrimSpace(AdtyBrandFor(resolvedSite).Name)
		if publisherLabel == "" {
			publisherLabel = "System"
		}
	} else if row.IssuerSiteId > 0 {
		if preloaded != nil {
			if issuerSite, ok := preloaded.IssuerSites[row.IssuerSiteId]; ok {
				publisherLabel = strings.TrimSpace(AdtyBrandFor(&issuerSite).Name)
			}
		} else if model.DB != nil {
			hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
			if err != nil {
				return nil, err
			}
			if hasSiteTable {
				var issuerSite model.AdtySite
				res := model.DB.Select("id", "subdomain", "root_domain", "brand").Where("id = ?", row.IssuerSiteId).Limit(1).Find(&issuerSite)
				if res.Error != nil {
					return nil, res.Error
				}
				if res.RowsAffected > 0 {
					publisherLabel = strings.TrimSpace(AdtyBrandFor(&issuerSite).Name)
				}
			}
		}
	} else {
		publisherLabel = strings.TrimSpace(common.GetSystemName())
	}
	contentFormat := strings.ToLower(strings.TrimSpace(row.ContentFormat))
	if contentFormat == "" {
		contentFormat = "markdown"
	}
	rawTargetAudiences := row.ParsedTargetAudiences()
	targetAudiences := []string{}
	targetSiteIDs := []int{}
	targetSiteID := row.TargetSiteId
	targetSiteName := row.TargetSiteName

	isLegacyDirect := len(rawTargetAudiences) == 0 && (row.Audience == "team" || row.Audience == "user")
	if isManagementViewer {
		if viewerSite != nil {
			if isLegacyDirect {
				if row.TargetSiteId != viewerSite.Id {
					targetSiteID = 0
					targetSiteName = ""
				}
			} else {
				targeted := viewerSite.Id > 0 && slices.Contains(row.EffectiveTargetSiteIDs(), viewerSite.Id)
				if targeted {
					targetSiteIDs = []int{viewerSite.Id}
					targetSiteID = viewerSite.Id
					targetSiteName = AdtySiteDisplayHost(resolvedSite)
				} else {
					targetSiteIDs = []int{}
					targetSiteID = 0
					targetSiteName = ""
				}
				for _, aud := range rawTargetAudiences {
					switch aud {
					case "site_users", "site_teams":
						if targeted {
							targetAudiences = append(targetAudiences, aud)
						}
					case "all_site_owners":
						if ownsViewerSite {
							targetAudiences = append(targetAudiences, aud)
						}
					}
				}
			}
		} else if !isLegacyDirect {
			// On main site, omit subsite target IDs/hostnames so main-site users and
			// unrelated site owners never receive other subsites' hostnames or IDs.
			targetSiteIDs = []int{}
			targetSiteID = 0
			targetSiteName = ""
			for _, aud := range rawTargetAudiences {
				switch aud {
				case "main_users":
					if viewer == nil || (viewer.UserSiteID == 0 && !viewer.IsStaff && !viewer.IsSiteOwner) {
						targetAudiences = append(targetAudiences, aud)
					}
				case "main_teams":
					if viewer == nil || (viewer.UserSiteID == 0 && !viewer.IsStaff && viewer.InMainTeam) {
						targetAudiences = append(targetAudiences, aud)
					}
				case "all_site_owners":
					if viewer == nil || viewer.IsSiteOwner {
						targetAudiences = append(targetAudiences, aud)
					}
				}
			}
		}
	}

	audience := row.Audience
	if !isManagementViewer && !isLegacyDirect {
		audience = "all_users"
	}

	item := map[string]any{
		"id":             fmt.Sprintf("publication:%d", row.Id),
		"read_key":       row.ReadKey,
		"title":          row.Title,
		"content":        content,
		"content_format": contentFormat,
		"type":           "default",
		"publishDate":    time.Unix(row.PublishedAt, 0).UTC().Format(time.RFC3339),
		"publisher_name": publisherLabel,
		"audience":       audience,
		"target_team_id": targetTeamID,
		"target_user_id": targetUserID,
		"kind":           row.Kind,
		"business":       row.Business,
	}
	if isManagementViewer {
		item["issuer_site_id"] = row.IssuerSiteId
		item["target_audiences"] = targetAudiences
		item["target_site_ids"] = targetSiteIDs
		item["target_site_id"] = targetSiteID
		item["target_site_name"] = targetSiteName
	}
	cleanBodySrc := stripAdtyNotificationTranslationSuffix(row.Content, "")
	bodySrc := cleanBodySrc
	bodyReady := false
	if bodyHead != nil {
		candidateSrc := stripAdtyNotificationTranslationSuffix(row.Content, bodyHead.English)
		if adtyTranslationHeadMatchesSource(*bodyHead, candidateSrc) {
			bodySrc = candidateSrc
			eng := strings.TrimSpace(bodyHead.English)
			if contentFormat == "html" {
				eng = SanitizeAdtyNotificationHTML(eng)
			}
			if isAdtyTranslationNotReadyText(eng) {
				eng = ""
			}
			status := strings.TrimSpace(bodyHead.Status)
			notice := strings.TrimSpace(bodyHead.Notice)
			if status == model.AdtyTranslationReady && eng != "" {
				bodyReady = true
			} else {
				if status == "" || status == model.AdtyTranslationReady {
					status = model.AdtyTranslationPending
				}
				if notice == "" {
					notice = AdtyTranslationNotReady
				}
			}
			if bodyReady {
				item["english"] = eng
				item["content_en"] = eng
			} else {
				item["english"] = ""
				item["content_en"] = ""
			}
			item["source"] = bodyHead.Source
			item["translation_status"] = status
			item["translation_notice"] = notice
			item["translation_version"] = bodyHead.Version
			item["object_key"] = bodyHead.ObjectKey
		}
	}
	bodyStaticBilingual := bodyHead == nil && adtyBodyHasBilingualEnglish(bodySrc, contentFormat == "html")
	if adtyContainsChinese(bodySrc) && !bodyReady && !bodyStaticBilingual {
		if curStatus, ok := item["translation_status"].(string); !ok || strings.TrimSpace(curStatus) == "" {
			fallbackStatus := model.AdtyTranslationPending
			if bodyHead != nil && strings.TrimSpace(bodyHead.SourceHash) == "" && strings.TrimSpace(bodyHead.Source) == "" {
				if s := strings.TrimSpace(bodyHead.Status); s != "" && s != model.AdtyTranslationReady {
					fallbackStatus = s
				}
			}
			item["translation_status"] = fallbackStatus
		}
		if curNotice, ok := item["translation_notice"].(string); !ok || strings.TrimSpace(curNotice) == "" {
			item["translation_notice"] = AdtyTranslationNotReady
		}
	}
	title := strings.TrimSpace(row.Title)
	titleMatched := titleHead != nil && adtyTranslationHeadMatchesSource(*titleHead, title)
	titleReady := false
	if titleMatched && titleHead.Status == model.AdtyTranslationReady && strings.TrimSpace(titleHead.English) != "" {
		engTitle := strings.TrimSpace(titleHead.English)
		if !isAdtyTranslationNotReadyText(engTitle) {
			item["title_en"] = engTitle
			titleReady = true
		}
	}
	titleStaticBilingual := titleHead == nil && adtyTitleHasBilingualEnglish(title)
	titleNeedsEn := adtyContainsChinese(title) && !titleStaticBilingual
	if titleNeedsEn && !titleReady {
		titleStatus := model.AdtyTranslationPending
		if titleHead != nil && (titleMatched || (strings.TrimSpace(titleHead.SourceHash) == "" && strings.TrimSpace(titleHead.Source) == "")) {
			if s := strings.TrimSpace(titleHead.Status); s != "" && s != model.AdtyTranslationReady {
				titleStatus = s
			}
		}
		item["title_translation_status"] = titleStatus
		curStatus, _ := item["translation_status"].(string)
		curStatus = strings.TrimSpace(curStatus)
		if curStatus == "" || curStatus == model.AdtyTranslationReady || (curStatus == model.AdtyTranslationPending && titleStatus == model.AdtyTranslationFailed) {
			item["translation_status"] = titleStatus
			item["translation_notice"] = AdtyTranslationNotReady
		}
	}
	return item, nil
}

// GetAdtyNotificationDetail resolves a single announcement or notice across the
// caller's full visible history (not just the first inbox page of 20 items),
// enforcing site/audience visibility and user hide state.
func GetAdtyNotificationDetail(userID int, site *model.AdtySite, key string, tokenScopes ...[]string) (map[string]any, bool, error) {
	return getAdtyNotificationDetailWithHost(userID, site, site == nil, key, tokenScopes...)
}

func GetAdtyNotificationDetailForRequest(c *gin.Context, userID int, key string, tokenScopes ...[]string) (map[string]any, bool, error) {
	return getAdtyNotificationDetailWithHost(userID, AdtySiteForRequest(c), AdtyPlatformAdminHostAllowed(c), key, tokenScopes...)
}

func getAdtyNotificationDetailWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, key string, tokenScopes ...[]string) (map[string]any, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, false, nil
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	inbox, _, err := adtyCurrentNotificationInbox(site)
	if err != nil {
		return nil, false, err
	}
	if inbox.Notice != "" && (key == inbox.NoticeKey || key == "notice") {
		hidden, err := adtyIsNotificationKeyHiddenWithErr(userID, inbox.NoticeKey)
		if err != nil {
			return nil, false, err
		}
		if hidden {
			return nil, false, nil
		}
		return map[string]any{
			"id":       inbox.NoticeKey,
			"read_key": inbox.NoticeKey,
			"title":    "Notice",
			"content":  inbox.Notice,
			"type":     "notice",
		}, true, nil
	}
	query, viewer, err := adtyVisibleNotificationPublicationsWithViewer(model.DB, userID, site)
	if err != nil {
		return nil, false, err
	}
	var row model.AdtyNotificationPublication
	if idStr, ok := strings.CutPrefix(key, "publication:"); ok {
		if pubID, parseErr := strconv.Atoi(strings.TrimSpace(idStr)); parseErr == nil && pubID > 0 {
			err = query.Where("id = ? OR read_key = ?", pubID, key).Order("id DESC").Limit(1).Find(&row).Error
		} else {
			err = query.Where("read_key = ?", key).Order("id DESC").Limit(1).Find(&row).Error
		}
	} else if pubID, parseErr := strconv.Atoi(key); parseErr == nil && pubID > 0 {
		err = query.Where("id = ? OR read_key = ?", pubID, key).Order("id DESC").Limit(1).Find(&row).Error
	} else {
		err = query.Where("read_key = ?", key).Order("id DESC").Limit(1).Find(&row).Error
	}
	if err != nil {
		return nil, false, err
	}
	if row.Id == 0 {
		ticketsReady, err := adtyTicketInboxTablesReady()
		if err != nil {
			return nil, false, err
		}
		if ticketsReady {
			ticketQuery, scope, err := adtyTicketInboxQueryWithHost(userID, site, http.MethodGet, allowPlatformAdmin, tokenScopes...)
			if err != nil {
				return nil, false, err
			}
			var rawNotice model.AdtyNotificationPublication
			if err := ticketQuery.Select(ticketInboxColumns).Where("read_key = ?", key).Limit(1).Find(&rawNotice).Error; err != nil {
				return nil, false, err
			}
			notice := rawNotice.ToAdtyTicketNotice()
			if notice.Id > 0 {
				hidden, err := adtyIsNotificationKeyHiddenWithErr(userID, notice.ReadKey)
				if err != nil {
					return nil, false, err
				}
				if !hidden {
					return formatTicketInboxNotice(notice, scope), true, nil
				}
			}
		}
		item, ok, err := adtyWatcherNoticeDetailWithHost(userID, site, allowPlatformAdmin, key, tokenScopes...)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return item, true, nil
		}
		return nil, false, nil
	}
	for _, hideKey := range []string{row.ReadKey, fmt.Sprintf("publication:%d", row.Id)} {
		hidden, err := adtyIsNotificationKeyHiddenWithErr(userID, hideKey)
		if err != nil {
			return nil, false, err
		}
		if hidden {
			return nil, false, nil
		}
	}
	preloaded, err := preloadAdtyNotificationBatch(model.DB, []model.AdtyNotificationPublication{row}, &viewer)
	if err != nil {
		return nil, false, err
	}
	item, err := formatAdtyNotificationItemForViewer(row, site, preloaded)
	if err != nil {
		return nil, false, err
	}
	renderAdtyTodoInboxItemsWithPreload(userID, []map[string]any{item}, map[int]model.AdtyNotificationPublication{row.Id: row}, preloaded.OpenAnomalyRefs)
	return item, true, nil
}

// resolveAdtyNotificationCanonicalKey resolves any supported notification key or alias
// ("notice", "publication:<id>", "<id>", "watcher:<read_key>", "watcher:<event_id>", read_key)
// to its canonical read_key while verifying audience/permission visibility, WITHOUT rejecting
// keys that are already hidden so HideAdtyNotificationForUserFromRequest stays idempotent (R5-060).
func resolveAdtyNotificationCanonicalKey(userID int, site *model.AdtySite, allowPlatformAdmin bool, key string, tokenScopes ...[]string) (string, bool, error) {
	key = strings.TrimSpace(key)
	if userID <= 0 || key == "" {
		return "", false, nil
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	inbox, _, err := adtyCurrentNotificationInbox(site)
	if err != nil {
		return "", false, err
	}
	if inbox.Notice != "" && (key == inbox.NoticeKey || key == "notice") {
		return inbox.NoticeKey, true, nil
	}
	query, err := adtyVisibleNotificationPublications(userID, site)
	if err != nil {
		return "", false, err
	}
	var row model.AdtyNotificationPublication
	if idStr, ok := strings.CutPrefix(key, "publication:"); ok {
		if pubID, parseErr := strconv.Atoi(strings.TrimSpace(idStr)); parseErr == nil && pubID > 0 {
			err = query.Where("id = ? OR read_key = ?", pubID, key).Order("id DESC").Limit(1).Find(&row).Error
		} else {
			err = query.Where("read_key = ?", key).Order("id DESC").Limit(1).Find(&row).Error
		}
	} else if pubID, parseErr := strconv.Atoi(key); parseErr == nil && pubID > 0 {
		err = query.Where("id = ? OR read_key = ?", pubID, key).Order("id DESC").Limit(1).Find(&row).Error
	} else {
		err = query.Where("read_key = ?", key).Order("id DESC").Limit(1).Find(&row).Error
	}
	if err != nil {
		return "", false, err
	}
	if row.Id > 0 {
		return row.ReadKey, true, nil
	}
	ticketsReady, err := adtyTicketInboxTablesReady()
	if err != nil {
		return "", false, err
	}
	if ticketsReady {
		ticketQuery, _, err := adtyTicketInboxQueryWithHost(userID, site, http.MethodPost, allowPlatformAdmin, tokenScopes...)
		if err != nil {
			return "", false, err
		}
		var rawNotice model.AdtyNotificationPublication
		if err := ticketQuery.Select("id", "read_key").Where("read_key = ?", key).Limit(1).Find(&rawNotice).Error; err != nil {
			return "", false, err
		}
		if rawNotice.Id > 0 {
			return rawNotice.ReadKey, true, nil
		}
	}
	notice, ok, err := adtyWatcherNoticeLookupWithHost(userID, site, allowPlatformAdmin, key, tokenScopes...)
	if err != nil {
		return "", false, err
	}
	if ok {
		return notice.ReadKey, true, nil
	}
	return "", false, nil
}

func adtyTicketInboxTablesReady() (bool, error) {
	if model.DB == nil {
		return false, nil
	}
	hasNoticeTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return false, err
	}
	if !hasNoticeTable {
		return false, nil
	}
	return model.AdtyTableExists(model.DB, &model.AdtyTicket{})
}

func adtyIsNotificationKeyHiddenWithErr(userID int, key string) (bool, error) {
	if userID <= 0 || key == "" || model.DB == nil {
		return false, nil
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return false, err
	}
	if !hasStateTable {
		return false, nil
	}
	var count int64
	if err := model.DB.Model(&model.AdtyUserInboxState{}).
		Where("user_id = ? AND scope = ? AND site_id = 0 AND item_key = ?", userID, model.AdtyInboxScopeHide, key).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyIsNotificationKeyHidden(userID int, key string) bool {
	hidden, err := adtyIsNotificationKeyHiddenWithErr(userID, key)
	if err != nil {
		common.SysError(common.LogText("check notification hide state for user %d failed: %s", userID, err.Error()))
		return false
	}
	return hidden
}

// CountAdtyNotificationUnread returns the total unread notification count
// (publications + ticket notices + watcher notices) without fetching or
// formatting inbox rows, resolving translations, or upserting todos.
func CountAdtyNotificationUnread(userID int, site *model.AdtySite, tokenScopes ...string) (int, error) {
	var scoped [][]string
	if len(tokenScopes) > 0 {
		scoped = [][]string{tokenScopes}
	}
	n, err := countAdtyNotificationUnreadWithScopes(userID, site, scoped...)
	return int(n), err
}

func countAdtyNotificationUnreadWithScopes(userID int, site *model.AdtySite, tokenScopes ...[]string) (int64, error) {
	return countAdtyNotificationUnreadWithHost(userID, site, site == nil, tokenScopes...)
}

func countAdtyNotificationUnreadWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) (int64, error) {
	if model.DB == nil {
		return 0, nil
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	query, err := adtyVisibleNotificationPublications(userID, site)
	if err != nil {
		return 0, err
	}
	siteID := 0
	if site != nil {
		siteID = site.Id
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return 0, err
	}
	if hasStateTable {
		query = query.Where(adtyPublicationNotHiddenSQL(model.DB), userID)
	}
	var unread int64
	pubUnreadQ := query
	if hasStateTable {
		pubUnreadQ = pubUnreadQ.Where(
			"NOT EXISTS (SELECT 1 FROM adty_user_inbox_states r WHERE r.user_id = ? AND r.scope = 'read' AND r.site_id = ? AND r.item_key = adty_notifications.read_key)",
			userID, siteID,
		)
	}
	if err := pubUnreadQ.Count(&unread).Error; err != nil {
		return 0, err
	}
	ticketsReady, err := adtyTicketInboxTablesReady()
	if err != nil {
		return 0, err
	}
	if ticketsReady {
		ticketQuery, _, err := adtyTicketInboxQueryWithHost(userID, site, http.MethodGet, allowPlatformAdmin, tokenScopes...)
		if err != nil {
			return 0, err
		}
		if hasStateTable {
			ticketQuery = ticketQuery.Where(adtyTicketNoticeNotHiddenSQL(model.DB), userID)
		}
		var unreadTickets int64
		ticketUnreadQ := ticketQuery
		if hasStateTable {
			ticketUnreadQ = ticketUnreadQ.Where(
				"NOT EXISTS (SELECT 1 FROM adty_user_inbox_states r WHERE r.user_id = ? AND r.scope = 'read' AND r.item_key = adty_notifications.read_key)",
				userID,
			)
		}
		if err := ticketUnreadQ.Count(&unreadTickets).Error; err != nil {
			return 0, err
		}
		unread += unreadTickets
	}
	watcherUnread, err := adtyUnreadWatcherNoticeCountWithHost(userID, site, allowPlatformAdmin, tokenScopes...)
	if err != nil {
		return 0, err
	}
	unread += watcherUnread
	return unread, nil
}

func GetAdtyNotificationInboxWithScopes(userID int, site *model.AdtySite, before int, ticketBefore int64, tokenScopes ...[]string) (AdtyNotificationInbox, error) {
	return getAdtyNotificationInboxWithHost(userID, site, site == nil, before, ticketBefore, tokenScopes...)
}

func GetAdtyNotificationInboxForRequest(c *gin.Context, userID int, before int, ticketBefore int64, tokenScopes ...[]string) (AdtyNotificationInbox, error) {
	return getAdtyNotificationInboxWithHost(userID, AdtySiteForRequest(c), AdtyPlatformAdminHostAllowed(c), before, ticketBefore, tokenScopes...)
}

func getAdtyNotificationInboxWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, before int, ticketBefore int64, tokenScopes ...[]string) (AdtyNotificationInbox, error) {
	if site != nil {
		allowPlatformAdmin = false
	}
	inbox, keys, err := adtyCurrentNotificationInbox(site)
	if err != nil {
		return inbox, err
	}
	query, viewer, err := adtyVisibleNotificationPublicationsWithViewer(model.DB, userID, site)
	if err != nil {
		return inbox, err
	}
	siteID := 0
	if site != nil {
		siteID = site.Id
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return inbox, err
	}
	if hasStateTable {
		// R2-052: Apply hide exclusion BEFORE Limit(21) so hidden items never cause short/empty pages.
		query = query.Where(adtyPublicationNotHiddenSQL(model.DB), userID)
	}
	unreadPubQuery := query.Session(&gorm.Session{})
	if hasStateTable {
		unreadPubQuery = unreadPubQuery.Where(
			"NOT EXISTS (SELECT 1 FROM adty_user_inbox_states r WHERE r.user_id = ? AND r.scope = 'read' AND r.site_id = ? AND r.item_key = adty_notifications.read_key)",
			userID, siteID,
		)
	}
	var unread int64
	if err := unreadPubQuery.Count(&unread).Error; err != nil {
		return inbox, err
	}
	inbox.UnreadPublications = unread
	firstPage := before == 0 && ticketBefore == 0
	if before != 0 {
		query = query.Where("id < ?", before)
		inbox = AdtyNotificationInbox{Announcements: []map[string]any{}, ReadKeys: []string{}, UnreadPublications: unread}
		keys = []string{}
	}
	var rows []model.AdtyNotificationPublication
	if err := query.Order("id DESC").Limit(21).Find(&rows).Error; err != nil {
		return inbox, err
	}
	if len(rows) > 20 {
		rows = rows[:20]
		inbox.NextBeforeId = rows[19].Id
	}
	preloaded, err := preloadAdtyNotificationBatch(model.DB, rows, &viewer)
	if err != nil {
		return inbox, err
	}
	preloadedPubs := make(map[int]model.AdtyNotificationPublication, len(rows))
	for i := range rows {
		row := rows[i]
		preloadedPubs[row.Id] = row
		key := row.ReadKey
		item, err := formatAdtyNotificationItemForViewer(row, site, preloaded)
		if err != nil {
			return inbox, err
		}
		inbox.Announcements = append(inbox.Announcements, item)
		keys = append(keys, key)
	}
	var visibleTicketKeys []string
	ticketReceipts := model.DB.Model(&model.AdtyUserInboxState{}).Where("user_id = ? AND scope = ?", userID, model.AdtyInboxScopeRead)
	ticketsReady, err := adtyTicketInboxTablesReady()
	if err != nil {
		return inbox, err
	}
	if ticketsReady {
		ticketQuery, handlerScope, err := adtyTicketInboxQueryWithHost(userID, site, http.MethodGet, allowPlatformAdmin, tokenScopes...)
		if err != nil {
			return inbox, err
		}
		var unreadTickets int64
		if hasStateTable {
			ticketQuery = ticketQuery.Where(adtyTicketNoticeNotHiddenSQL(model.DB), userID)
		}
		ticketUnreadQ := ticketQuery.Session(&gorm.Session{})
		if hasStateTable {
			ticketUnreadQ = ticketUnreadQ.Where(
				"NOT EXISTS (SELECT 1 FROM adty_user_inbox_states r WHERE r.user_id = ? AND r.scope = 'read' AND r.item_key = adty_notifications.read_key)",
				userID,
			)
		}
		if err := ticketUnreadQ.Count(&unreadTickets).Error; err != nil {
			return inbox, err
		}
		inbox.UnreadPublications += unreadTickets
		if ticketBefore >= 0 {
			if ticketBefore > 0 {
				ticketQuery = ticketQuery.Where("id < ?", ticketBefore)
			}
			var rawNotices []model.AdtyNotificationPublication
			if err := ticketQuery.Select(ticketInboxColumns).Order("id DESC").Limit(21).Find(&rawNotices).Error; err != nil {
				return inbox, err
			}
			if len(rawNotices) > 20 {
				rawNotices = rawNotices[:20]
				inbox.NextTicketBeforeId = int64(rawNotices[19].Id)
			}
			for _, raw := range rawNotices {
				n := raw.ToAdtyTicketNotice()
				visibleTicketKeys = append(visibleTicketKeys, n.ReadKey)
				inbox.Announcements = append(inbox.Announcements, formatTicketInboxNotice(n, handlerScope))
			}
		}
	}

	if firstPage {
		watcherItems, err := adtyWatcherNoticeInboxItemsWithHost(userID, site, allowPlatformAdmin, tokenScopes...)
		if err != nil {
			return inbox, err
		}
		for _, item := range watcherItems {
			inbox.Announcements = append(inbox.Announcements, item)
			if key, _ := item["read_key"].(string); key != "" {
				keys = append(keys, key)
			}
		}
	}
	watcherUnread, err := adtyUnreadWatcherNoticeCountWithHost(userID, site, allowPlatformAdmin, tokenScopes...)
	if err != nil {
		return inbox, err
	}
	inbox.UnreadPublications += watcherUnread
	if hasStateTable {
		inbox.ReadKeys, err = model.GetAdtyNotificationReadKeys(userID, siteID, keys)
		if err != nil {
			return inbox, err
		}
		if len(visibleTicketKeys) > 0 {
			var ticketRead []string
			if err := ticketReceipts.Where("item_key IN ?", visibleTicketKeys).Distinct().Pluck("item_key", &ticketRead).Error; err != nil {
				return inbox, err
			}
			inbox.ReadKeys = append(inbox.ReadKeys, ticketRead...)
		}
	}
	inbox.Announcements = renderAdtyTodoInboxItemsWithPreload(userID, inbox.Announcements, preloadedPubs, preloaded.OpenAnomalyRefs)
	return hideAdtyNotifications(userID, inbox)
}

func hideAdtyNotifications(userID int, inbox AdtyNotificationInbox) (AdtyNotificationInbox, error) {
	if userID <= 0 || model.DB == nil || (len(inbox.Announcements) == 0 && strings.TrimSpace(inbox.NoticeKey) == "") {
		return inbox, nil
	}
	keys := make([]string, 0, len(inbox.Announcements)*2+1)
	if noticeKey := strings.TrimSpace(inbox.NoticeKey); noticeKey != "" {
		keys = append(keys, noticeKey)
	}
	for _, item := range inbox.Announcements {
		if key, ok := item["read_key"].(string); ok && key != "" {
			keys = append(keys, key)
		}
		if idKey, ok := item["id"].(string); ok && idKey != "" {
			keys = append(keys, idKey)
		}
	}
	if len(keys) == 0 {
		return inbox, nil
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return inbox, err
	}
	if !hasStateTable {
		return inbox, nil
	}
	var hidden []string
	if err := model.DB.Model(&model.AdtyUserInboxState{}).
		Where("user_id = ? AND scope = ? AND site_id = 0 AND item_key IN ?", userID, model.AdtyInboxScopeHide, keys).
		Pluck("item_key", &hidden).Error; err != nil {
		return inbox, err
	}
	if len(hidden) == 0 {
		return inbox, nil
	}
	skip := map[string]bool{}
	for _, key := range hidden {
		skip[key] = true
	}
	if noticeKey := strings.TrimSpace(inbox.NoticeKey); noticeKey != "" && skip[noticeKey] {
		inbox.Notice = ""
		inbox.NoticeKey = ""
	}
	visible := inbox.Announcements[:0]
	for _, item := range inbox.Announcements {
		key, _ := item["read_key"].(string)
		idKey, _ := item["id"].(string)
		if !skip[key] && !skip[idKey] {
			visible = append(visible, item)
		}
	}
	inbox.Announcements = visible
	return inbox, nil
}

func MarkAdtyNotificationInboxRead(userID int, site *model.AdtySite, keys []string, tokenScopes ...[]string) error {
	return markAdtyNotificationInboxReadWithHost(userID, site, site == nil, keys, tokenScopes...)
}

func MarkAdtyNotificationInboxReadForRequest(c *gin.Context, userID int, keys []string, tokenScopes ...[]string) error {
	return markAdtyNotificationInboxReadWithHost(userID, AdtySiteForRequest(c), AdtyPlatformAdminHostAllowed(c), keys, tokenScopes...)
}

func markAdtyNotificationInboxReadWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, keys []string, tokenScopes ...[]string) error {
	if len(keys) == 0 || len(keys) > 41 {
		return common.NewMessage("Invalid parameters")
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	_, visible, err := adtyCurrentNotificationInbox(site)
	if err != nil {
		return err
	}
	allowed := make(map[string]bool, len(visible))
	for _, key := range visible {
		allowed[key] = true
	}
	query, err := adtyVisibleNotificationPublications(userID, site)
	if err != nil {
		return err
	}
	// Version keys select candidates; the visibility predicate must also hold,
	// including for publications on later pages.
	var publicationKeys []string
	if err := query.Where("read_key IN ?", keys).Pluck("read_key", &publicationKeys).Error; err != nil {
		return err
	}
	for _, key := range publicationKeys {
		allowed[key] = true
	}
	ticketsReady, err := adtyTicketInboxTablesReady()
	if err != nil {
		return err
	}
	if ticketsReady {
		ticketQuery, _, err := adtyTicketInboxQueryWithHost(userID, site, http.MethodPost, allowPlatformAdmin, tokenScopes...)
		if err != nil {
			return err
		}
		var ticketKeys []string
		if err := ticketQuery.Where("read_key IN ?", keys).Pluck("read_key", &ticketKeys).Error; err != nil {
			return err
		}
		for _, key := range ticketKeys {
			allowed[key] = true
		}
	}
	ownedWatcherKeys, err := adtyOwnedWatcherReadKeysWithHost(userID, site, allowPlatformAdmin, keys, tokenScopes...)
	if err != nil {
		return err
	}
	for key := range ownedWatcherKeys {
		allowed[key] = true
	}
	unique := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !allowed[key] {
			return common.NewMessage("Invalid parameters")
		}
		unique[key] = true
	}
	keys = make([]string, 0, len(unique))
	for key := range unique {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	siteID := 0
	if site != nil {
		siteID = site.Id
	}
	return model.MarkAdtyNotificationsRead(userID, siteID, keys, time.Now().Unix())
}

// HideAdtyNotificationForUserFromRequest is the request-scoped hide path so
// the official audit can use the site already resolved for this request.
func HideAdtyNotificationForUserFromRequest(c *gin.Context, userID int, key string) error {
	key = strings.TrimSpace(key)
	if userID <= 0 || key == "" {
		return common.NewMessage("Invalid parameters")
	}
	if adtyIsNotificationKeyHidden(userID, key) {
		return nil
	}
	var tokenScopes [][]string
	if c != nil {
		if c.GetBool("use_access_token") {
			tokenScopes = [][]string{c.GetStringSlice("access_token_scopes")}
		}
	}
	allowPlatformAdmin := c == nil || AdtyPlatformAdminHostAllowed(c)
	canonicalKey, found, err := resolveAdtyNotificationCanonicalKey(userID, AdtySiteForRequest(c), allowPlatformAdmin, key, tokenScopes...)
	if err != nil {
		return err
	}
	if !found || strings.TrimSpace(canonicalKey) == "" {
		return gorm.ErrRecordNotFound
	}
	canonicalKey = strings.TrimSpace(canonicalKey)
	if adtyIsNotificationKeyHidden(userID, canonicalKey) {
		return nil
	}
	return hideAdtyNotificationForUser(c, userID, canonicalKey)
}

func hideAdtyNotificationForUser(c *gin.Context, userID int, key string) error {
	key = strings.TrimSpace(key)
	if userID <= 0 || key == "" {
		return common.NewMessage("Invalid parameters")
	}
	var event model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		row := model.AdtyUserInboxState{UserId: userID, Scope: model.AdtyInboxScopeHide, SiteId: 0, ItemKey: key}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		var actor model.User
		if err := tx.First(&actor, userID).Error; err != nil {
			return err
		}
		var err error
		event, err = model.PrepareOfficialAuditLog(c, model.OfficialAuditWrite{
			UserId: userID, Username: actor.Username, ActorRole: actor.Role,
			SiteID:     model.OfficialAuditSiteIDPointer(officialNotificationHideSiteID(c, &actor)),
			ObjectType: "notification", ObjectID: key, Action: "adty.notification.hide",
			Content: "adty.notification.hide", Result: model.AuditResultSuccess, Success: true,
			Before: map[string]any{"hidden": false}, After: map[string]any{"hidden": true},
		})
		if err != nil {
			return err
		}
		return model.AppendAuditIntentTx(tx, event)
	})
	if err == nil && event.EventId != "" {
		deliverAdtyCommittedAudit(event)
	}
	return err
}

func officialNotificationHideSiteID(c *gin.Context, user *model.User) int {
	if site := AdtySiteForRequest(c); site != nil {
		return site.Id
	}
	if user != nil {
		return user.SiteId
	}
	return 0
}
