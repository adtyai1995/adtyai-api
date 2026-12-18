package service

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtyTodoStatusPending    = "pending"
	AdtyTodoStatusInProgress = "in_progress"
	AdtyTodoStatusCompleted  = "completed"
)

// AdtyTodoItem persists the authoritative state of a severe todo item for a user,
// keeping the full lifecycle and completion history instead of hiding the notice.
type AdtyTodoItem = model.AdtyTodoItem

// AdtyTodoStateHistory records every state transition on a severe todo item.
type AdtyTodoStateHistory = model.AdtyTodoStateHistory

func ensureAdtyTodoTables(db *gorm.DB) error {
	if db == nil {
		return common.NewMessage("Database is not initialized")
	}
	hasTodoTable, err := model.AdtyTableExists(db, &AdtyTodoItem{})
	if err != nil {
		return err
	}
	if !hasTodoTable {
		return errors.New("adty todo tables are not initialized")
	}
	return nil
}

func normalizeAdtyTodoKey(key string) string {
	key = strings.TrimSpace(key)
	key = strings.TrimPrefix(key, "todo:")
	return strings.TrimSpace(key)
}

func truncateAdtyRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func adtyTodoItemVisibleForUserOnSite(db *gorm.DB, userID int, site *model.AdtySite, item *AdtyTodoItem, pub *model.AdtyNotificationPublication, tokenScopes ...[]string) (bool, error) {
	return adtyTodoItemVisibleForUserOnSiteWithHost(db, userID, site, site == nil, item, pub, tokenScopes...)
}

func adtyTodoItemVisibleForUserOnSiteWithHost(db *gorm.DB, userID int, site *model.AdtySite, allowPlatformAdmin bool, item *AdtyTodoItem, pub *model.AdtyNotificationPublication, tokenScopes ...[]string) (bool, error) {
	if db == nil || userID <= 0 || item == nil || item.UserId != userID {
		return false, nil
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	hasPubTable, err := model.AdtyTableExists(db, &model.AdtyNotificationPublication{})
	if err != nil {
		return false, err
	}
	if pub == nil && hasPubTable {
		pub, err = lookupAdtyPublicationForTodoTx(db, item.Key, item.PublicationId)
		if err != nil {
			return false, err
		}
	}
	if item.PublicationId > 0 || pub != nil {
		if !hasPubTable {
			return false, nil
		}
		if pub == nil || pub.Status != "published" {
			return false, nil
		}
		isSevere, sevErr := adtyPublicationIsSevereStrict(db, pub)
		if sevErr != nil {
			return false, sevErr
		}
		if !isSevere {
			return false, nil
		}
		q, err := adtyVisibleNotificationPublicationsWithDB(db, userID, site)
		if err != nil {
			return false, err
		}
		var visibleCount int64
		if err := q.Where("id = ?", pub.Id).Count(&visibleCount).Error; err != nil {
			return false, err
		}
		if visibleCount > 0 {
			return true, nil
		}
		// Site owners managing their subsite from the main host can still see and
		// transition active site-targeted severe todos while they remain owner.
		if site == nil && pub.Audience == "site" && pub.TargetSiteId > 0 {
			hasSiteTable, err := model.AdtyTableExists(db, &model.AdtySite{})
			if err != nil {
				return false, err
			}
			if hasSiteTable {
				var ownedCount int64
				if err := db.Model(&model.AdtySite{}).
					Where("id = ? AND owner_user_id = ? AND status NOT IN ?", pub.TargetSiteId, userID, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
					Count(&ownedCount).Error; err != nil {
					return false, err
				}
				return ownedCount > 0, nil
			}
		}
		return false, nil
	}
	if item.Key != "" && hasPubTable {
		var notice model.AdtyNotificationPublication
		res := db.Select("id", "notify_type").Where("notice_kind = ? AND user_id = ? AND read_key = ?", model.AdtyNoticeKindWatcher, userID, item.Key).Limit(1).Find(&notice)
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected > 0 {
			canChannel, canEpay := adtyWatcherNoticeAccessWithHostTx(db, userID, site, allowPlatformAdmin, tokenScopes...)
			return adtyWatcherNoticePermitted(notice.NotifyType, canChannel, canEpay), nil
		}
	}
	if site != nil && item.SiteId > 0 && item.SiteId != site.Id {
		return false, nil
	}
	return true, nil
}

func lookupAdtyPublicationForTodoTx(tx *gorm.DB, key string, publicationID int) (*model.AdtyNotificationPublication, error) {
	if tx == nil {
		return nil, nil
	}
	hasPubTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, err
	}
	if !hasPubTable {
		return nil, nil
	}
	var pub model.AdtyNotificationPublication
	pubKinds := []string{"", model.AdtyNoticeKindPublication}
	if publicationID > 0 {
		res := tx.Where("notice_kind IN ? AND id = ?", pubKinds, publicationID).Limit(1).Find(&pub)
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected > 0 {
			return &pub, nil
		}
	}
	if rawID, ok := strings.CutPrefix(key, "publication:"); ok {
		if id, parseErr := strconv.Atoi(strings.TrimSpace(rawID)); parseErr == nil && id > 0 {
			res := tx.Where("notice_kind IN ? AND id = ?", pubKinds, id).Limit(1).Find(&pub)
			if res.Error != nil {
				return nil, res.Error
			}
			if res.RowsAffected > 0 {
				return &pub, nil
			}
		}
	}
	res := tx.Where("notice_kind IN ? AND read_key = ?", pubKinds, key).Order("id DESC").Limit(1).Find(&pub)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected > 0 {
		return &pub, nil
	}
	return nil, nil
}

var adtyTodoHTMLTagPattern = regexp.MustCompile(`(?i)</?(?:p|br|div|ul|ol|li|strong|b|em|i|u|a|h[1-6]|blockquote|span|code|pre)\b[^>]*>`)

func stripAdtyTodoNotReadySuffix(content string) string {
	return stripAdtyNotificationTranslationSuffix(content, "")
}

func formatAdtyTodoContentFromPublication(db *gorm.DB, pub *model.AdtyNotificationPublication) string {
	if pub == nil {
		return ""
	}
	content := normalizeAdtyNotificationSourceContentWithDB(db, pub.Id, pub.Content)
	if strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html") {
		content = AdtyNotificationHTMLToPlainText(content)
	}
	return stripAdtyTodoNotReadySuffix(content)
}

func sanitizeAdtyTodoStoredContent(content string) string {
	content = stripAdtyTodoNotReadySuffix(content)
	if adtyTodoHTMLTagPattern.MatchString(content) {
		content = AdtyNotificationHTMLToPlainText(content)
		content = stripAdtyTodoNotReadySuffix(content)
	}
	return strings.TrimSpace(content)
}

// UpsertAdtySevereTodo produces or updates a persistent severe todo item for userID.
func UpsertAdtySevereTodo(userID, siteID int, key, title, content, business string, publicationID int) (*AdtyTodoItem, error) {
	key = normalizeAdtyTodoKey(key)
	if userID <= 0 || key == "" {
		return nil, common.NewMessage("Invalid parameters")
	}
	if err := ensureAdtyTodoTables(model.DB); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	var out *AdtyTodoItem
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		// P0-10: Do NOT lock the users row (which contends with live billing/topup).
		// Concurrency is serialized by the unique (user_id, key) constraint and row locks on adty_todo_items.
		pub, err := lookupAdtyPublicationForTodoTx(tx, key, publicationID)
		if err != nil {
			return err
		}
		if pub == nil && publicationID > 0 {
			hasPubTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
			if err != nil {
				return err
			}
			if hasPubTable {
				return nil
			}
		}
		if pub != nil {
			isSevere, sevErr := adtyPublicationIsSevereStrict(tx, pub)
			if sevErr != nil {
				return sevErr
			}
			if !isSevere {
				return nil
			}
			if publicationID <= 0 {
				publicationID = pub.Id
			}
			if siteID == 0 && pub.TargetSiteId > 0 {
				siteID = pub.TargetSiteId
			}
			var targetSite *model.AdtySite
			if siteID > 0 {
				hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
				if err != nil {
					return err
				}
				if hasSiteTable {
					var siteRow model.AdtySite
					siteRes := tx.Where("id = ?", siteID).Limit(1).Find(&siteRow)
					if siteRes.Error != nil {
						return siteRes.Error
					}
					if siteRes.RowsAffected == 0 {
						return nil
					}
					targetSite = &siteRow
				}
			}
			visible, visErr := adtyTodoItemVisibleForUserOnSite(tx, userID, targetSite, &AdtyTodoItem{
				UserId:        userID,
				SiteId:        siteID,
				Key:           key,
				PublicationId: pub.Id,
			}, pub)
			if visErr != nil {
				if errors.Is(visErr, gorm.ErrRecordNotFound) {
					return nil
				}
				return visErr
			}
			if !visible {
				return nil
			}
			if liveKey := normalizeAdtyTodoKey(pub.ReadKey); liveKey != "" {
				key = liveKey
			}
			if strings.TrimSpace(pub.Title) != "" {
				title = pub.Title
			}
			if strings.TrimSpace(pub.Content) != "" {
				content = formatAdtyTodoContentFromPublication(tx, pub)
			}
			if strings.TrimSpace(pub.Business) != "" {
				business = pub.Business
			}
		} else {
			content = sanitizeAdtyTodoStoredContent(content)
		}
		var item AdtyTodoItem
		// R5-058: When publicationID > 0, update any existing todo for (user_id, publication_id)
		// in place (updating its key to the new ReadKey) so editing a published severe announcement
		// never spawns duplicate orphaned pending todos.
		var found *gorm.DB
		if publicationID > 0 {
			found = model.AdtyLockForUpdate(tx).Where("user_id = ? AND publication_id = ?", userID, publicationID).Order("id DESC").Limit(1).Find(&item)
			if found.Error != nil {
				return found.Error
			}
		}
		if found == nil || found.RowsAffected == 0 {
			found = model.AdtyLockForUpdate(tx).Where("user_id = ? AND "+adtyQuoteColumn(tx, "key")+" = ?", userID, key).Limit(1).Find(&item)
			if found.Error != nil {
				return found.Error
			}
		}
		if found.RowsAffected == 0 {
			item = AdtyTodoItem{
				UserId:        userID,
				SiteId:        siteID,
				Key:           key,
				PublicationId: publicationID,
				Title:         truncateAdtyRunes(title, 200),
				Content:       strings.TrimSpace(content),
				Business:      truncateAdtyRunes(business, 200),
				Severity:      "severe",
				Status:        AdtyTodoStatusPending,
				Revision:      1,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			item.StateHistory = model.AdtyJSONSlice[AdtyTodoStateHistory]{{
				Id:         1,
				UserId:     userID,
				Key:        key,
				FromStatus: "",
				ToStatus:   AdtyTodoStatusPending,
				ActorId:    userID,
				Note:       "created",
				CreatedAt:  now,
			}}
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "user_id"}, {Name: "key"}},
				DoNothing: true,
			}).Create(&item)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				if err := model.AdtyLockForUpdate(tx).Where("user_id = ? AND "+adtyQuoteColumn(tx, "key")+" = ?", userID, key).First(&item).Error; err != nil {
					return err
				}
				out = &item
				return nil
			}
			out = &item
			return nil
		}
		updates := map[string]any{"updated_at": now}
		if key != "" && item.Key != key {
			updates["key"] = key
			item.Key = key
		}
		if publicationID > 0 && item.PublicationId == 0 {
			updates["publication_id"] = publicationID
			item.PublicationId = publicationID
		}
		if trimmedTitle := truncateAdtyRunes(title, 200); trimmedTitle != "" {
			updates["title"] = trimmedTitle
			item.Title = trimmedTitle
		}
		if strings.TrimSpace(content) != "" {
			updates["content"] = strings.TrimSpace(content)
			item.Content = strings.TrimSpace(content)
		}
		if trimmedBusiness := truncateAdtyRunes(business, 200); trimmedBusiness != "" {
			updates["business"] = trimmedBusiness
			item.Business = trimmedBusiness
		}
		if err := tx.Model(&item).Updates(updates).Error; err != nil {
			return err
		}
		out = &item
		return nil
	})
	return out, err
}

// TransitionAdtyTodo advances one severe todo item through the state machine
// (pending -> in_progress -> completed), persisting the severe item state and
// preserving its full history without hiding the underlying notification.
func TransitionAdtyTodo(c *gin.Context, userID int, key, targetStatus, note string) (*AdtyTodoItem, error) {
	key = normalizeAdtyTodoKey(key)
	targetStatus = strings.TrimSpace(targetStatus)
	note = strings.TrimSpace(note)
	if userID <= 0 || key == "" || utf8.RuneCountInString(note) > 500 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if targetStatus != AdtyTodoStatusPending && targetStatus != AdtyTodoStatusInProgress && targetStatus != AdtyTodoStatusCompleted {
		return nil, common.NewMessage("Invalid parameters")
	}
	if err := ensureAdtyTodoTables(model.DB); err != nil {
		return nil, err
	}
	var reqSite *model.AdtySite
	var tokenScopes [][]string
	allowPlatformAdmin := true
	if c != nil {
		reqSite = AdtySiteForRequest(c)
		allowPlatformAdmin = AdtyPlatformAdminHostAllowed(c)
		if c.GetBool("use_access_token") {
			tokenScopes = [][]string{c.GetStringSlice("access_token_scopes")}
		}
	}
	now := time.Now().Unix()
	var result *AdtyTodoItem
	var prevStatus string
	var auditEntry *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var user model.User
		hasUser := tx.Select("id", "username", "role", "site_id").Where("id = ?", userID).Limit(1).Find(&user).RowsAffected > 0
		var item AdtyTodoItem
		found := model.AdtyLockForUpdate(tx).Where("user_id = ? AND "+adtyQuoteColumn(tx, "key")+" = ?", userID, key).Limit(1).Find(&item)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			// P0-10: Broadcast severe publications are no longer materialized on GET
			// inbox reads. Materialize atomically here ONLY when the key resolves to
			// a live published severe publication strictly visible to this user on
			// this site; unknown/invisible/non-severe keys still return 404 (R13-019).
			candPub, pubErr := lookupAdtyPublicationForTodoTx(tx, key, 0)
			if pubErr != nil {
				return pubErr
			}
			if candPub == nil || candPub.Status != "published" {
				return gorm.ErrRecordNotFound
			}
			isSevere, sevErr := adtyPublicationIsSevereStrict(tx, candPub)
			if sevErr != nil {
				return sevErr
			}
			if !isSevere {
				return gorm.ErrRecordNotFound
			}
			todoSiteID := user.SiteId
			if todoSiteID == 0 && candPub.TargetSiteId > 0 {
				todoSiteID = candPub.TargetSiteId
			}
			liveKey := normalizeAdtyTodoKey(candPub.ReadKey)
			if liveKey == "" {
				liveKey = key
			}
			probeItem := &AdtyTodoItem{
				UserId:        userID,
				SiteId:        todoSiteID,
				Key:           liveKey,
				PublicationId: candPub.Id,
			}
			visible, visErr := adtyTodoItemVisibleForUserOnSiteWithHost(tx, userID, reqSite, allowPlatformAdmin, probeItem, candPub, tokenScopes...)
			if visErr != nil {
				if errors.Is(visErr, gorm.ErrRecordNotFound) {
					return gorm.ErrRecordNotFound
				}
				return visErr
			}
			if !visible {
				return gorm.ErrRecordNotFound
			}
			existingByPub := model.AdtyLockForUpdate(tx).Where("user_id = ? AND publication_id = ?", userID, candPub.Id).Order("id DESC").Limit(1).Find(&item)
			if existingByPub.Error != nil {
				return existingByPub.Error
			}
			if existingByPub.RowsAffected == 0 {
				seed := AdtyTodoItem{
					UserId:        userID,
					SiteId:        todoSiteID,
					Key:           liveKey,
					PublicationId: candPub.Id,
					Title:         truncateAdtyRunes(candPub.Title, 200),
					Content:       strings.TrimSpace(formatAdtyTodoContentFromPublication(tx, candPub)),
					Business:      truncateAdtyRunes(candPub.Business, 200),
					Severity:      "severe",
					Status:        AdtyTodoStatusPending,
					Revision:      1,
					CreatedAt:     now,
					UpdatedAt:     now,
					StateHistory: model.AdtyJSONSlice[AdtyTodoStateHistory]{{
						Id:         1,
						UserId:     userID,
						Key:        liveKey,
						FromStatus: "",
						ToStatus:   AdtyTodoStatusPending,
						ActorId:    userID,
						Note:       "created",
						CreatedAt:  now,
					}},
				}
				ins := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "user_id"}, {Name: "key"}},
					DoNothing: true,
				}).Create(&seed)
				if ins.Error != nil {
					return ins.Error
				}
				if ins.RowsAffected > 0 {
					item = seed
				} else if err := model.AdtyLockForUpdate(tx).Where("user_id = ? AND "+adtyQuoteColumn(tx, "key")+" = ?", userID, liveKey).First(&item).Error; err != nil {
					return err
				}
			}
			key = item.Key
		}
		// R7-042: Resolve publication using item.PublicationId after loading item so
		// post-edit ReadKey rotations still link the publication and record AdtyNotificationRead.
		pub, err := lookupAdtyPublicationForTodoTx(tx, item.Key, item.PublicationId)
		if err != nil {
			return err
		}
		if pub != nil && item.PublicationId == 0 {
			item.PublicationId = pub.Id
		}
		// R6-004 / R13-004: Enforce live visibility (withdrawn/retargeted publication, revoked watcher RBAC, PAT scopes, host isolation).
		visible, err := adtyTodoItemVisibleForUserOnSiteWithHost(tx, userID, reqSite, allowPlatformAdmin, &item, pub, tokenScopes...)
		if err != nil {
			return err
		}
		if !visible {
			return gorm.ErrRecordNotFound
		}

		prevStatus = item.Status
		if prevStatus == AdtyTodoStatusCompleted && targetStatus != AdtyTodoStatusCompleted {
			return common.NewMessage("Completed todo item cannot transition backward")
		}
		if prevStatus == targetStatus {
			result = &item
			return nil
		}

		completedAt := item.CompletedAt
		if targetStatus == AdtyTodoStatusCompleted {
			completedAt = now
		}
		nextRev := item.Revision + 1
		history := append(model.AdtyJSONSlice[AdtyTodoStateHistory](nil), item.StateHistory...)
		history = append(history, AdtyTodoStateHistory{
			Id:         int64(len(history) + 1),
			TodoId:     item.Id,
			UserId:     userID,
			Key:        key,
			FromStatus: prevStatus,
			ToStatus:   targetStatus,
			ActorId:    userID,
			Note:       note,
			CreatedAt:  now,
		})
		updates := map[string]any{
			"status":          targetStatus,
			"revision":        nextRev,
			"updated_at":      now,
			"completed_at":    completedAt,
			"publication_id":  item.PublicationId,
			"resolution_note": note,
			"state_history":   history,
		}
		res := tx.Model(&AdtyTodoItem{}).Where("id = ? AND revision = ?", item.Id, item.Revision).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return common.NewMessage("Todo item was modified concurrently, please retry")
		}
		item.Status = targetStatus
		item.Revision = nextRev
		item.UpdatedAt = now
		item.CompletedAt = completedAt
		item.ResolutionNote = note
		item.StateHistory = history

		if targetStatus == AdtyTodoStatusCompleted {
			hasStateTable, err := model.AdtyTableExists(tx, &model.AdtyUserInboxState{})
			if err != nil {
				return err
			}
			if hasStateTable {
				// R1-055: Completing a personal todo must NEVER mutate global AdtyAnomalyDisposition rows;
				// anomaly dispositions are exclusively closed by authorized Root review handlers.
				if pub != nil && pub.ReadKey != "" {
					readSiteID := 0
					if pub.Audience == "site" && pub.TargetSiteId > 0 {
						readSiteID = pub.TargetSiteId
					} else if reqSite != nil && reqSite.Id > 0 {
						readSiteID = reqSite.Id
					}
					readRow := model.AdtyUserInboxState{
						UserId:  userID,
						Scope:   model.AdtyInboxScopeRead,
						SiteId:  readSiteID,
						ItemKey: pub.ReadKey,
						SeenAt:  now,
					}
					if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&readRow).Error; err != nil {
						return err
					}
				} else if pub == nil && item.Key != "" {
					hasWatcherTable, err := model.AdtyTableExists(tx, &model.AdtyNotificationPublication{})
					if err != nil {
						return err
					}
					if hasWatcherTable {
						var watcherCount int64
						if err := tx.Model(&model.AdtyNotificationPublication{}).Where("notice_kind = ? AND user_id = ? AND read_key = ?", model.AdtyNoticeKindWatcher, userID, item.Key).Count(&watcherCount).Error; err != nil {
							return err
						}
						if watcherCount > 0 {
							readRow := model.AdtyUserInboxState{
								UserId:  userID,
								Scope:   model.AdtyInboxScopeRead,
								SiteId:  0,
								ItemKey: item.Key,
								SeenAt:  now,
							}
							if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&readRow).Error; err != nil {
								return err
							}
						}
					}
				}
			}
		}
		action := "adty.todo.transition"
		if item.Status == AdtyTodoStatusCompleted {
			action = "adty.todo.complete"
		}
		auditSiteID := item.SiteId
		if auditSiteID == 0 {
			var actorPtr *model.User
			if hasUser {
				actorPtr = &user
			}
			auditSiteID = officialNotificationHideSiteID(c, actorPtr)
		}
		entry, auditErr := model.PrepareOfficialAuditLog(c, model.OfficialAuditWrite{
			UserId:     userID,
			Username:   user.Username,
			ActorRole:  user.Role,
			SiteID:     model.OfficialAuditSiteIDPointer(auditSiteID),
			ObjectType: "todo",
			ObjectID:   item.Key,
			Action:     action,
			Category:   model.AuditCategoryOperation,
			Content:    action,
			Before:     map[string]any{"key": item.Key, "status": prevStatus},
			After:      map[string]any{"key": item.Key, "status": item.Status, "completed_at": item.CompletedAt, "revision": item.Revision},
			Result:     model.AuditResultSuccess,
			Success:    true,
		})
		if auditErr != nil {
			return auditErr
		}
		if err := model.AppendAuditIntentTx(tx, entry); err != nil {
			return err
		}
		auditEntry = &entry
		result = &item
		return nil
	})
	if err != nil {
		return nil, err
	}
	if auditEntry != nil {
		deliverAdtyCommittedAudit(*auditEntry)
	}
	return result, nil
}

// CompleteAdtyTodoFromRequest transitions a severe todo item to completed with request context.
func CompleteAdtyTodoFromRequest(c *gin.Context, userID int, key string) (*AdtyTodoItem, error) {
	return TransitionAdtyTodo(c, userID, key, AdtyTodoStatusCompleted, "manual complete")
}

// MarkAdtyTodoInProgressFromRequest is the request-scoped in_progress entry.
func MarkAdtyTodoInProgressFromRequest(c *gin.Context, userID int, key, note string) (*AdtyTodoItem, error) {
	if strings.TrimSpace(note) == "" {
		note = "in progress"
	}
	return TransitionAdtyTodo(c, userID, key, AdtyTodoStatusInProgress, note)
}

func adtyPublicationIsSevereByFields(pub *model.AdtyNotificationPublication) bool {
	if pub == nil || pub.Status != "published" {
		return false
	}
	business := strings.TrimSpace(pub.Business)
	readKey := strings.TrimSpace(pub.ReadKey)
	return strings.HasSuffix(business, "_anomaly") || business == "severe_todo" || strings.HasPrefix(business, "severe:") || strings.HasPrefix(readKey, "severe:")
}

func adtyPublicationIsSevereWithRefs(pub *model.AdtyNotificationPublication, openAnomalyRefs map[string]bool) bool {
	if pub == nil || pub.Status != "published" {
		return false
	}
	if adtyPublicationIsSevereByFields(pub) {
		return true
	}
	if len(openAnomalyRefs) == 0 {
		return false
	}
	if readKey := strings.TrimSpace(pub.ReadKey); readKey != "" && openAnomalyRefs[readKey] {
		return true
	}
	if business := strings.TrimSpace(pub.Business); business != "" && openAnomalyRefs[business] {
		return true
	}
	return false
}

func adtyBatchOpenAnomalyRefsStrict(db *gorm.DB, pubs []*model.AdtyNotificationPublication) (map[string]bool, bool, error) {
	openRefs := map[string]bool{}
	if db == nil || len(pubs) == 0 {
		return openRefs, false, nil
	}
	refSet := make(map[string]struct{})
	for _, pub := range pubs {
		if pub == nil || pub.Status != "published" || adtyPublicationIsSevereByFields(pub) {
			continue
		}
		if rk := strings.TrimSpace(pub.ReadKey); rk != "" {
			refSet[rk] = struct{}{}
		}
		if biz := strings.TrimSpace(pub.Business); biz != "" {
			refSet[biz] = struct{}{}
		}
	}
	if len(refSet) == 0 {
		return openRefs, false, nil
	}
	hasDispTable, err := model.AdtyTableExists(db, &model.AdtyAnomalyDisposition{})
	if err != nil {
		return nil, false, err
	}
	if !hasDispTable {
		return openRefs, false, nil
	}
	refs := make([]string, 0, len(refSet))
	for ref := range refSet {
		refs = append(refs, ref)
	}
	var found []string
	if err := db.Model(&model.AdtyAnomalyDisposition{}).
		Where("ref IN ? AND status IN ?", refs, []string{"open", "reviewing"}).
		Distinct("ref").
		Pluck("ref", &found).Error; err != nil {
		return nil, false, err
	}
	for _, ref := range found {
		openRefs[ref] = true
	}
	return openRefs, true, nil
}

func adtyBatchOpenAnomalyRefs(db *gorm.DB, pubs []*model.AdtyNotificationPublication) (map[string]bool, bool) {
	openRefs, ok, err := adtyBatchOpenAnomalyRefsStrict(db, pubs)
	if err != nil {
		common.SysError(common.LogText("query open anomaly refs failed: %s", err.Error()))
		return map[string]bool{}, false
	}
	return openRefs, ok
}

func adtyPublicationIsSevereStrict(db *gorm.DB, pub *model.AdtyNotificationPublication) (bool, error) {
	if pub == nil || pub.Status != "published" {
		return false, nil
	}
	if adtyPublicationIsSevereByFields(pub) {
		return true, nil
	}
	if db == nil {
		return false, nil
	}
	hasDispTable, err := model.AdtyTableExists(db, &model.AdtyAnomalyDisposition{})
	if err != nil {
		return false, err
	}
	if !hasDispTable {
		return false, nil
	}
	readKey := strings.TrimSpace(pub.ReadKey)
	business := strings.TrimSpace(pub.Business)
	refs := make([]string, 0, 2)
	if readKey != "" {
		refs = append(refs, readKey)
	}
	if business != "" && business != readKey {
		refs = append(refs, business)
	}
	if len(refs) == 0 {
		return false, nil
	}
	var count int64
	if err := db.Model(&model.AdtyAnomalyDisposition{}).
		Where("ref IN ? AND status IN ?", refs, []string{"open", "reviewing"}).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func adtyPublicationIsSevere(db *gorm.DB, pub *model.AdtyNotificationPublication) bool {
	severe, err := adtyPublicationIsSevereStrict(db, pub)
	if err != nil {
		common.SysError(common.LogText("check publication severity failed: %s", err.Error()))
		return false
	}
	return severe
}

// produceAdtySevereTodosForPublished creates todos for a concrete published target.
// all_users and all_sites are not fanned out here; the reader path creates those.
func produceAdtySevereTodosForPublished(row *model.AdtyNotificationPublication) {
	if row == nil || model.DB == nil || !adtyPublicationIsSevere(model.DB, row) {
		return
	}
	if row.Id > 0 && !adtyNotificationRevisionIsCurrent(row.Id, row.Revision) {
		return
	}
	switch row.Audience {
	case "user":
		raw, ok := strings.CutPrefix(row.TargetSiteName, "user:")
		if !ok {
			return
		}
		userID, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || userID <= 0 {
			return
		}
		siteID := row.TargetSiteId
		if siteID == 0 {
			var user model.User
			if model.DB.Select("id", "site_id").Where("id = ?", userID).Limit(1).Find(&user).RowsAffected > 0 {
				siteID = user.SiteId
			}
		}
		if _, err := UpsertAdtySevereTodo(userID, siteID, row.ReadKey, row.Title, row.Content, row.Business, row.Id); err != nil {
			common.SysLog(common.LogText("severe todo was not created for published user notice %s: %s", row.ReadKey, err.Error()))
		}
	case "site":
		if row.TargetSiteId <= 0 {
			return
		}
		var site model.AdtySite
		if err := model.DB.Select("id", "owner_user_id").Where("id = ?", row.TargetSiteId).Limit(1).Find(&site).Error; err != nil || site.OwnerUserId <= 0 {
			return
		}
		if _, err := UpsertAdtySevereTodo(site.OwnerUserId, site.Id, row.ReadKey, row.Title, row.Content, row.Business, row.Id); err != nil {
			common.SysLog(common.LogText("severe todo was not created for published site notice %s: %s", row.ReadKey, err.Error()))
		}
	}
}

const (
	adtyTodoListDefaultLimit = 50
	adtyTodoListMaxLimit     = 100
)

// ListAdtyTodosForUserOnSite returns severe todo items for userID filtered against
// withdrawn/retargeted announcements (R5-058, R6-004) and revoked/subsite watcher permissions (R5-025),
// bounded by a hard page ceiling to avoid unbounded history loads and PostgreSQL parameter overflow.
func ListAdtyTodosForUserOnSite(userID int, site *model.AdtySite, includeCompleted bool, tokenScopes ...[]string) ([]AdtyTodoItem, error) {
	return ListAdtyTodosForUserOnSitePaged(userID, site, includeCompleted, adtyTodoListMaxLimit, 0, tokenScopes...)
}

type adtyVisibleTodoEntry struct {
	item      AdtyTodoItem
	pub       *model.AdtyNotificationPublication
	isWatcher bool
}

// filterVisibleAdtyTodoBatch filters one raw SQL batch of todo rows against
// withdrawn/retargeted publications, open anomaly refs, site scope, and watcher permissions.
func filterVisibleAdtyTodoBatch(userID int, site *model.AdtySite, allowPlatformAdmin bool, hasPubTable bool, items []AdtyTodoItem, tokenScopes ...[]string) ([]adtyVisibleTodoEntry, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	pubByID := make(map[int]model.AdtyNotificationPublication)
	pubByReadKey := make(map[string]model.AdtyNotificationPublication)
	if hasPubTable {
		pubIDSet := make(map[int]struct{})
		for i := range items {
			if items[i].PublicationId > 0 {
				pubIDSet[items[i].PublicationId] = struct{}{}
			}
			if rawID, ok := strings.CutPrefix(items[i].Key, "publication:"); ok {
				if id, err := strconv.Atoi(strings.TrimSpace(rawID)); err == nil && id > 0 {
					pubIDSet[id] = struct{}{}
				}
			}
		}
		if len(pubIDSet) > 0 {
			pubIDs := make([]int, 0, len(pubIDSet))
			for id := range pubIDSet {
				pubIDs = append(pubIDs, id)
			}
			var pubs []model.AdtyNotificationPublication
			if err := model.DB.Where("notice_kind IN ? AND id IN ?", []string{"", model.AdtyNoticeKindPublication}, pubIDs).Find(&pubs).Error; err != nil {
				return nil, err
			}
			for _, p := range pubs {
				pubByID[p.Id] = p
			}
		}
		readKeySet := make(map[string]struct{})
		for i := range items {
			resolvedByID := false
			if items[i].PublicationId > 0 {
				if _, ok := pubByID[items[i].PublicationId]; ok {
					resolvedByID = true
				}
			}
			if !resolvedByID {
				if rawID, ok := strings.CutPrefix(items[i].Key, "publication:"); ok {
					if id, err := strconv.Atoi(strings.TrimSpace(rawID)); err == nil && id > 0 {
						if _, ok := pubByID[id]; ok {
							resolvedByID = true
						}
					}
				}
			}
			if !resolvedByID && items[i].Key != "" {
				readKeySet[items[i].Key] = struct{}{}
			}
		}
		if len(readKeySet) > 0 {
			readKeys := make([]string, 0, len(readKeySet))
			for rk := range readKeySet {
				readKeys = append(readKeys, rk)
			}
			var keyPubs []model.AdtyNotificationPublication
			if err := model.DB.Where("notice_kind IN ? AND read_key IN ?", []string{"", model.AdtyNoticeKindPublication}, readKeys).Order("id DESC").Find(&keyPubs).Error; err != nil {
				return nil, err
			}
			for _, p := range keyPubs {
				if _, exists := pubByReadKey[p.ReadKey]; !exists {
					pubByReadKey[p.ReadKey] = p
				}
			}
		}
	}

	resolvedPubs := make([]*model.AdtyNotificationPublication, len(items))
	pubPtrsForSeverity := make([]*model.AdtyNotificationPublication, 0, len(items))
	nonPubKeySet := make(map[string]struct{})
	for i := range items {
		var pub *model.AdtyNotificationPublication
		if hasPubTable {
			if items[i].PublicationId > 0 {
				if p, ok := pubByID[items[i].PublicationId]; ok {
					cp := p
					pub = &cp
				}
			}
			if pub == nil {
				if rawID, ok := strings.CutPrefix(items[i].Key, "publication:"); ok {
					if id, err := strconv.Atoi(strings.TrimSpace(rawID)); err == nil && id > 0 {
						if p, ok := pubByID[id]; ok {
							cp := p
							pub = &cp
						}
					}
				}
			}
			if pub == nil && items[i].Key != "" {
				if p, ok := pubByReadKey[items[i].Key]; ok {
					cp := p
					pub = &cp
				}
			}
		}
		resolvedPubs[i] = pub
		if pub != nil {
			pubPtrsForSeverity = append(pubPtrsForSeverity, pub)
		} else if items[i].PublicationId == 0 && items[i].Key != "" {
			nonPubKeySet[items[i].Key] = struct{}{}
		}
	}

	openAnomalyRefs, _, err := adtyBatchOpenAnomalyRefsStrict(model.DB, pubPtrsForSeverity)
	if err != nil {
		return nil, err
	}
	severePubIDSet := make(map[int]struct{})
	for _, pub := range resolvedPubs {
		if pub != nil && pub.Id > 0 && pub.Status == "published" && adtyPublicationIsSevereWithRefs(pub, openAnomalyRefs) {
			severePubIDSet[pub.Id] = struct{}{}
		}
	}
	visiblePubSet := make(map[int]bool, len(severePubIDSet))
	if len(severePubIDSet) > 0 {
		severePubIDs := make([]int, 0, len(severePubIDSet))
		for id := range severePubIDSet {
			severePubIDs = append(severePubIDs, id)
		}
		pubQuery, err := adtyVisibleNotificationPublicationsWithDB(model.DB, userID, site)
		if err != nil {
			return nil, err
		}
		var visibleIDs []int
		if err := pubQuery.Where("id IN ?", severePubIDs).Pluck("id", &visibleIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range visibleIDs {
			visiblePubSet[id] = true
		}
	}
	ownedFallbackSites := make(map[int]bool)
	if site == nil && len(severePubIDSet) > 0 {
		hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
		if err != nil {
			return nil, err
		}
		if hasSiteTable {
			fallbackSiteSet := make(map[int]struct{})
			for _, pub := range resolvedPubs {
				if pub != nil && pub.Id > 0 && pub.Status == "published" && adtyPublicationIsSevereWithRefs(pub, openAnomalyRefs) &&
					!visiblePubSet[pub.Id] && pub.Audience == "site" && pub.TargetSiteId > 0 {
					fallbackSiteSet[pub.TargetSiteId] = struct{}{}
				}
			}
			if len(fallbackSiteSet) > 0 {
				fallbackSiteIDs := make([]int, 0, len(fallbackSiteSet))
				for sid := range fallbackSiteSet {
					fallbackSiteIDs = append(fallbackSiteIDs, sid)
				}
				var ownedIDs []int
				if err := model.DB.Model(&model.AdtySite{}).
					Where("id IN ? AND owner_user_id = ? AND status NOT IN ?", fallbackSiteIDs, userID, []string{model.AdtySiteStatusClosed, model.AdtySiteStatusDeleting}).
					Pluck("id", &ownedIDs).Error; err != nil {
					return nil, err
				}
				for _, sid := range ownedIDs {
					ownedFallbackSites[sid] = true
				}
			}
		}
	}

	watcherNotifyByKey := make(map[string]string)
	var canWatcherChannel, canWatcherEpay bool
	if len(nonPubKeySet) > 0 {
		hasWatcherTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
		if err != nil {
			return nil, err
		}
		if hasWatcherTable {
			nonPubKeys := make([]string, 0, len(nonPubKeySet))
			for k := range nonPubKeySet {
				nonPubKeys = append(nonPubKeys, k)
			}
			var notices []model.AdtyNotificationPublication
			if err := model.DB.Select("id", "read_key", "notify_type").
				Where("notice_kind = ? AND user_id = ? AND read_key IN ?", model.AdtyNoticeKindWatcher, userID, nonPubKeys).
				Find(&notices).Error; err != nil {
				return nil, err
			}
			for _, n := range notices {
				if _, exists := watcherNotifyByKey[n.ReadKey]; !exists {
					watcherNotifyByKey[n.ReadKey] = n.NotifyType
				}
			}
			if len(watcherNotifyByKey) > 0 {
				canWatcherChannel, canWatcherEpay = adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, allowPlatformAdmin, tokenScopes...)
			}
		}
	}

	visibleEntries := make([]adtyVisibleTodoEntry, 0, len(items))
	for i := range items {
		item := items[i]
		pub := resolvedPubs[i]
		visible := false
		watcherItem := false
		if item.UserId != userID {
			visible = false
		} else if item.PublicationId > 0 || pub != nil {
			if hasPubTable && pub != nil && pub.Status == "published" && adtyPublicationIsSevereWithRefs(pub, openAnomalyRefs) {
				if visiblePubSet[pub.Id] {
					visible = true
				} else if site == nil && pub.Audience == "site" && pub.TargetSiteId > 0 && ownedFallbackSites[pub.TargetSiteId] {
					visible = true
				}
			}
		} else if notifyType, isWatcher := watcherNotifyByKey[item.Key]; isWatcher {
			visible = adtyWatcherNoticePermitted(notifyType, canWatcherChannel, canWatcherEpay)
			watcherItem = visible
		} else if site != nil && item.SiteId > 0 && item.SiteId != site.Id {
			visible = false
		} else {
			visible = true
		}
		if !visible {
			continue
		}
		visibleEntries = append(visibleEntries, adtyVisibleTodoEntry{item: item, pub: pub, isWatcher: watcherItem})
	}
	return visibleEntries, nil
}

// ListAdtyTodosForUserOnSitePaged returns one bounded page of severe todo items for userID.
// B2-P1-09: Pushes site/publication status predicates into SQL and scans keyset batches
// until offset visible entries are skipped and limit visible entries are collected,
// eliminating short/empty pages caused by post-LIMIT memory filtering.
func ListAdtyTodosForUserOnSitePaged(userID int, site *model.AdtySite, includeCompleted bool, limit, offset int, tokenScopes ...[]string) ([]AdtyTodoItem, error) {
	return listAdtyTodosForUserOnSitePagedWithHost(userID, site, site == nil, includeCompleted, limit, offset, tokenScopes...)
}

func ListAdtyTodosForRequestPaged(c *gin.Context, userID int, includeCompleted bool, limit, offset int, tokenScopes ...[]string) ([]AdtyTodoItem, error) {
	return listAdtyTodosForUserOnSitePagedWithHost(userID, AdtySiteForRequest(c), AdtyPlatformAdminHostAllowed(c), includeCompleted, limit, offset, tokenScopes...)
}

func listAdtyTodosForUserOnSitePagedWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, includeCompleted bool, limit, offset int, tokenScopes ...[]string) ([]AdtyTodoItem, error) {
	if userID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	if site != nil {
		allowPlatformAdmin = false
	}
	if limit <= 0 {
		limit = adtyTodoListDefaultLimit
	}
	if limit > adtyTodoListMaxLimit {
		limit = adtyTodoListMaxLimit
	}
	if offset < 0 {
		offset = 0
	}
	if err := ensureAdtyTodoTables(model.DB); err != nil {
		return nil, err
	}
	hasPubTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, err
	}

	buildBaseQuery := func(cursorID int64) *gorm.DB {
		q := model.DB.Where("user_id = ?", userID)
		if !includeCompleted {
			q = q.Where("status <> ?", AdtyTodoStatusCompleted)
		}
		if site != nil {
			q = q.Where("(publication_id > 0 OR site_id = 0 OR site_id = ?)", site.Id)
		}
		if hasPubTable {
			q = q.Where("(publication_id = 0 OR EXISTS (SELECT 1 FROM adty_notifications p WHERE p.id = adty_todo_items.publication_id AND p.notice_kind IN ('', 'publication') AND p.status = 'published'))")
		} else {
			q = q.Where("publication_id = 0")
		}
		if cursorID > 0 {
			q = q.Where("id < ?", cursorID)
		}
		return q
	}

	batchSize := max(limit*2, adtyTodoListDefaultLimit)
	if batchSize > 200 {
		batchSize = 200
	}
	const maxScanBatches = 20
	var (
		cursorID       int64
		skippedVisible int
		visibleEntries = make([]adtyVisibleTodoEntry, 0, limit)
	)
	for batch := 0; batch < maxScanBatches && len(visibleEntries) < limit; batch++ {
		var rawBatch []AdtyTodoItem
		if err := buildBaseQuery(cursorID).Order("id DESC").Limit(batchSize).Find(&rawBatch).Error; err != nil {
			return nil, err
		}
		if len(rawBatch) == 0 {
			break
		}
		cursorID = rawBatch[len(rawBatch)-1].Id
		batchVisible, err := filterVisibleAdtyTodoBatch(userID, site, allowPlatformAdmin, hasPubTable, rawBatch, tokenScopes...)
		if err != nil {
			return nil, err
		}
		for _, entry := range batchVisible {
			if skippedVisible < offset {
				skippedVisible++
				continue
			}
			visibleEntries = append(visibleEntries, entry)
			if len(visibleEntries) >= limit {
				break
			}
		}
		if len(rawBatch) < batchSize {
			break
		}
	}
	if len(visibleEntries) == 0 {
		return []AdtyTodoItem{}, nil
	}
	pubIDSeen := make(map[int]struct{})
	translationKeys := make([]string, 0)
	for _, entry := range visibleEntries {
		if entry.pub != nil && entry.pub.Id > 0 {
			if _, seen := pubIDSeen[entry.pub.Id]; !seen {
				pubIDSeen[entry.pub.Id] = struct{}{}
				translationKeys = append(translationKeys,
					adtyNotificationTranslationKey(entry.pub.Id),
					adtyNotificationTitleTranslationKey(entry.pub.Id),
				)
			}
		}
	}
	headByKey := map[string]model.AdtyTranslationHead{}
	if len(translationKeys) > 0 && model.DB != nil {
		hasTransTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
		if err != nil {
			return nil, err
		}
		if hasTransTable {
			var heads []model.AdtyTranslationHead
			if err := model.DB.Where("object_key IN ?", translationKeys).Find(&heads).Error; err != nil {
				return nil, err
			}
			for _, head := range heads {
				headByKey[head.ObjectKey] = head
			}
		}
	}
	filtered := make([]AdtyTodoItem, 0, len(visibleEntries))
	for _, entry := range visibleEntries {
		item := entry.item
		pub := entry.pub
		if pub != nil {
			titleSrc := strings.TrimSpace(pub.Title)
			if titleSrc != "" {
				item.Title = truncateAdtyRunes(titleSrc, 200)
			}
			isHTML := strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html")
			bodyHead, hasBodyHead := headByKey[adtyNotificationTranslationKey(pub.Id)]
			bodySrc := ""
			if strings.TrimSpace(pub.Content) != "" {
				bodySrc = stripAdtyNotificationTranslationSuffix(pub.Content, bodyHead.English)
				content := bodySrc
				if isHTML {
					content = AdtyNotificationHTMLToPlainText(content)
				}
				item.Content = stripAdtyTodoNotReadySuffix(content)
			} else {
				item.Content = sanitizeAdtyTodoStoredContent(item.Content)
			}
			bodyMatched := hasBodyHead && adtyTranslationHeadMatchesSource(bodyHead, bodySrc)
			if bodyMatched && bodyHead.Status == model.AdtyTranslationReady && strings.TrimSpace(bodyHead.English) != "" {
				eng := strings.TrimSpace(bodyHead.English)
				if isHTML {
					eng = AdtyNotificationHTMLToPlainText(SanitizeAdtyNotificationHTML(eng))
				}
				eng = strings.TrimSpace(stripAdtyTodoNotReadySuffix(eng))
				if eng != "" && !isAdtyTranslationNotReadyText(eng) {
					item.ContentEn = eng
				}
			}
			titleHead, hasTitleHead := headByKey[adtyNotificationTitleTranslationKey(pub.Id)]
			titleMatched := hasTitleHead && adtyTranslationHeadMatchesSource(titleHead, titleSrc)
			if titleMatched && titleHead.Status == model.AdtyTranslationReady && strings.TrimSpace(titleHead.English) != "" {
				titleEn := strings.TrimSpace(stripAdtyTodoNotReadySuffix(titleHead.English))
				if titleEn != "" && !isAdtyTranslationNotReadyText(titleEn) {
					item.TitleEn = truncateAdtyRunes(titleEn, 200)
				}
			}
			bodyStaticBilingual := !hasBodyHead && (adtyBodyHasBilingualEnglish(bodySrc, isHTML) || (bodySrc == "" && adtyHasStandaloneEnglishParagraph(item.Content)))
			bodyNeedsEn := (adtyContainsChinese(bodySrc) || adtyContainsChinese(item.Content)) && strings.TrimSpace(item.ContentEn) == "" && !bodyStaticBilingual
			titleCheck := titleSrc
			if titleCheck == "" {
				titleCheck = strings.TrimSpace(item.Title)
			}
			titleStaticBilingual := !hasTitleHead && adtyTitleHasBilingualEnglish(titleCheck)
			titleNeedsEn := (adtyContainsChinese(titleSrc) || adtyContainsChinese(item.Title)) && strings.TrimSpace(item.TitleEn) == "" && !titleStaticBilingual
			if bodyNeedsEn || titleNeedsEn {
				var bodyHeadPtr, titleHeadPtr *model.AdtyTranslationHead
				if hasBodyHead {
					bodyHeadPtr = &bodyHead
				}
				if hasTitleHead {
					titleHeadPtr = &titleHead
				}
				item.TranslationStatus = adtyNotReadyTranslationStatus(bodyNeedsEn, bodyHeadPtr, bodyMatched, titleNeedsEn, titleHeadPtr, titleMatched, model.AdtyTranslationPending)
				item.TranslationNotice = AdtyTranslationNotReady
			}
			if strings.TrimSpace(pub.Business) != "" {
				item.Business = truncateAdtyRunes(pub.Business, 200)
			}
		} else {
			item.Content = sanitizeAdtyTodoStoredContent(item.Content)
			if entry.isWatcher {
				item.Source = "channel_watcher"
			} else if (adtyContainsChinese(item.Title) && strings.TrimSpace(item.TitleEn) == "" && !adtyTitleHasBilingualEnglish(item.Title)) ||
				(adtyContainsChinese(item.Content) && strings.TrimSpace(item.ContentEn) == "" && !adtyHasStandaloneEnglishParagraph(item.Content)) {
				item.TranslationStatus = model.AdtyTranslationPending
				item.TranslationNotice = AdtyTranslationNotReady
			}
		}
		filtered = append(filtered, item)
	}
	return filtered, nil
}

// RenderAdtyTodoInboxItems enriches inbox announcement items with persisted todo state
// so severe todo items remain in history with their live status and completion timestamp.
func RenderAdtyTodoInboxItems(userID int, announcements []map[string]any) []map[string]any {
	return renderAdtyTodoInboxItemsWithPreload(userID, announcements, nil, nil)
}

func renderAdtyTodoInboxItemsWithPreload(
	userID int,
	announcements []map[string]any,
	preloadedPubs map[int]model.AdtyNotificationPublication,
	preloadedOpenRefs map[string]bool,
) []map[string]any {
	if userID <= 0 || len(announcements) == 0 || model.DB == nil {
		return announcements
	}
	hasTodoTable, err := model.AdtyTableExists(model.DB, &AdtyTodoItem{})
	if err != nil {
		common.SysError(common.LogText("check todo table for inbox render: %s", err.Error()))
		return announcements
	}
	if !hasTodoTable {
		return announcements
	}
	readKeySet := make(map[string]struct{}, len(announcements))
	pagePubIDSet := make(map[int]struct{}, len(announcements))
	for _, item := range announcements {
		if rk, _ := item["read_key"].(string); strings.TrimSpace(rk) != "" {
			readKeySet[strings.TrimSpace(rk)] = struct{}{}
		}
		if idStr, _ := item["id"].(string); strings.HasPrefix(idStr, "publication:") {
			if pubID, err := strconv.Atoi(strings.TrimPrefix(idStr, "publication:")); err == nil && pubID > 0 {
				pagePubIDSet[pubID] = struct{}{}
			}
		}
	}
	if len(readKeySet) == 0 && len(pagePubIDSet) == 0 {
		return announcements
	}
	readKeys := make([]string, 0, len(readKeySet))
	for rk := range readKeySet {
		readKeys = append(readKeys, rk)
	}
	pagePubIDs := make([]int, 0, len(pagePubIDSet))
	for pid := range pagePubIDSet {
		pagePubIDs = append(pagePubIDs, pid)
	}
	var todos []AdtyTodoItem
	todoQ := model.DB.Where("user_id = ?", userID)
	switch {
	case len(readKeys) > 0 && len(pagePubIDs) > 0:
		todoQ = todoQ.Where(adtyQuoteColumn(model.DB, "key")+" IN ? OR publication_id IN ?", readKeys, pagePubIDs)
	case len(readKeys) > 0:
		todoQ = todoQ.Where(adtyQuoteColumn(model.DB, "key")+" IN ?", readKeys)
	default:
		todoQ = todoQ.Where("publication_id IN ?", pagePubIDs)
	}
	if err := todoQ.Limit(adtyTodoListMaxLimit * 2).Find(&todos).Error; err != nil {
		return announcements
	}
	hasPubTable := len(preloadedPubs) > 0
	if !hasPubTable && len(pagePubIDSet) > 0 {
		var pubErr error
		hasPubTable, pubErr = model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
		if pubErr != nil {
			common.SysError(common.LogText("check publication table for inbox render: %s", pubErr.Error()))
			return announcements
		}
	}
	severePubs := make(map[int]bool)
	if hasPubTable {
		pubIDSet := make(map[int]struct{}, len(pagePubIDSet)+len(todos))
		for id := range pagePubIDSet {
			pubIDSet[id] = struct{}{}
		}
		for _, td := range todos {
			if td.PublicationId > 0 {
				pubIDSet[td.PublicationId] = struct{}{}
			}
		}
		if len(pubIDSet) > 0 {
			pubsByID := make(map[int]model.AdtyNotificationPublication, len(pubIDSet))
			missingPubIDs := make([]int, 0)
			for id := range pubIDSet {
				if pub, ok := preloadedPubs[id]; ok {
					pubsByID[id] = pub
				} else {
					missingPubIDs = append(missingPubIDs, id)
				}
			}
			fetchedPubPtrs := make([]*model.AdtyNotificationPublication, 0, len(missingPubIDs))
			if len(missingPubIDs) > 0 {
				var pubs []model.AdtyNotificationPublication
				if err := model.DB.Where("id IN ?", missingPubIDs).Find(&pubs).Error; err == nil {
					for i := range pubs {
						pubsByID[pubs[i].Id] = pubs[i]
						cp := pubs[i]
						fetchedPubPtrs = append(fetchedPubPtrs, &cp)
					}
				}
			}
			openRefs := preloadedOpenRefs
			if openRefs == nil {
				allPubPtrs := make([]*model.AdtyNotificationPublication, 0, len(pubsByID))
				for _, pub := range pubsByID {
					cp := pub
					allPubPtrs = append(allPubPtrs, &cp)
				}
				openRefs, _ = adtyBatchOpenAnomalyRefs(model.DB, allPubPtrs)
			} else if len(fetchedPubPtrs) > 0 {
				extraRefs, _ := adtyBatchOpenAnomalyRefs(model.DB, fetchedPubPtrs)
				if len(extraRefs) > 0 {
					merged := make(map[string]bool, len(openRefs)+len(extraRefs))
					for k, v := range openRefs {
						merged[k] = v
					}
					for k, v := range extraRefs {
						merged[k] = v
					}
					openRefs = merged
				}
			}
			for id, pub := range pubsByID {
				cp := pub
				if cp.Status == "published" && adtyPublicationIsSevereWithRefs(&cp, openRefs) {
					severePubs[id] = true
				}
			}
		}
	}
	byKey := make(map[string]AdtyTodoItem, len(todos)*2)
	for _, td := range todos {
		if td.PublicationId > 0 && (!hasPubTable || !severePubs[td.PublicationId]) {
			continue
		}
		byKey[td.Key] = td
		if td.PublicationId > 0 {
			byKey[fmt.Sprintf("publication:%d", td.PublicationId)] = td
		}
	}
	for _, item := range announcements {
		idStr, _ := item["id"].(string)
		pubID := 0
		if strings.HasPrefix(idStr, "publication:") {
			parsedID, err := strconv.Atoi(strings.TrimPrefix(idStr, "publication:"))
			if err == nil && parsedID > 0 {
				pubID = parsedID
				if !hasPubTable || !severePubs[pubID] {
					continue
				}
			}
		}
		readKey, _ := item["read_key"].(string)
		if td, ok := byKey[readKey]; ok {
			item["todo_key"] = td.Key
			item["todo_status"] = td.Status
			item["todo_severity"] = td.Severity
			item["todo_completed_at"] = td.CompletedAt
			item["todo_revision"] = td.Revision
		} else if td, ok := byKey[idStr]; ok {
			item["todo_key"] = td.Key
			item["todo_status"] = td.Status
			item["todo_severity"] = td.Severity
			item["todo_completed_at"] = td.CompletedAt
			item["todo_revision"] = td.Revision
		} else if pubID > 0 && severePubs[pubID] && strings.TrimSpace(readKey) != "" {
			// Broadcast severe publication not yet materialized for this user:
			// expose virtual pending state on GET without issuing write transactions.
			item["todo_key"] = readKey
			item["todo_status"] = AdtyTodoStatusPending
			item["todo_severity"] = "severe"
			item["todo_completed_at"] = int64(0)
			item["todo_revision"] = int64(0)
		}
	}
	return announcements
}
