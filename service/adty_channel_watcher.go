package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const adtyChannelWatcherRetryTaskType = "adty_channel_watcher_retry"

const (
	AdtyWatcherOutboxPending   = "pending"
	AdtyWatcherOutboxDelivered = "delivered"
	AdtyWatcherOutboxFailed    = "failed"
	AdtyWatcherOutboxRevoked   = "revoked"
	AdtyWatcherOutboxDead      = "dead"

	adtyWatcherOutboxMaxAttempts = 5
	adtyWatcherOutboxBatchLimit  = 50
)

// AdtyChannelWatcherNotice persists the authoritative in-site notification history
// for channel/model/group watcher events (A.18.1 / A.18.3 / ISS-R1-0179).
type AdtyChannelWatcherNotice = model.AdtyChannelWatcherNotice

// AdtyChannelWatcherOutbox persists the per-recipient durable delivery state and
// failure queue for channel/model watcher events, keyed idempotently by (event_id, user_id).
type AdtyChannelWatcherOutbox = model.AdtyChannelWatcherOutbox

func ensureAdtyChannelWatcherTables() error {
	if model.DB == nil {
		return nil
	}
	hasNotice, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return err
	}
	hasOutbox, err := model.AdtyTableExists(model.DB, &model.AdtyOutboxDelivery{})
	if err != nil {
		return err
	}
	if !hasNotice || !hasOutbox {
		return errors.New("adty channel watcher tables are not initialized")
	}
	return nil
}

func receivesChannelWatcherNotice(userID, role int, setting dto.UserSetting) bool {
	// 二开：没有渠道·查看的管理员不收渠道通知（任务 2.6）
	if !AdtyAdminRoleCan(userID, role, authz.ChannelRead) {
		return false
	}
	if setting.ChannelNotifyEnabled != nil {
		return *setting.ChannelNotifyEnabled
	}
	return role == common.RoleRootUser
}

func receivesUpstreamModelUpdateNotice(userID, role int, setting dto.UserSetting) bool {
	return setting.UpstreamModelUpdateNotifyEnabled && AdtyAdminRoleCan(userID, role, authz.ChannelRead)
}

func deriveWatcherEventID(notifyType string, render func(lang string) (string, string)) (string, error) {
	defSubj, defBody := "", ""
	if render != nil {
		defSubj, defBody = render("")
	}
	sum := sha256.Sum256([]byte(notifyType + "\x00" + defSubj + "\x00" + defBody))
	baseHash := hex.EncodeToString(sum[:12])
	if strings.HasPrefix(notifyType, "channel_status:") && model.DB != nil {
		hasOutbox, err := model.AdtyTableExists(model.DB, &model.AdtyOutboxDelivery{})
		if err != nil {
			return "", err
		}
		if hasOutbox {
			parts := strings.Split(notifyType, ":")
			if len(parts) >= 2 {
				prefix := "channel_status:" + parts[1] + ":"
				var latestRaw model.AdtyOutboxDelivery
				res := model.DB.Where("channel = ? AND notify_type LIKE ?", model.AdtyOutboxChannelWatcher, prefix+"%").Order("id DESC").Limit(1).Find(&latestRaw)
				if res.Error != nil {
					return "", res.Error
				}
				if res.RowsAffected > 0 {
					latest := latestRaw.ToAdtyChannelWatcherOutbox()
					if latest.NotifyType == notifyType && strings.HasPrefix(latest.EventId, "watcher:"+baseHash+":") {
						return latest.EventId, nil
					}
					var total int64
					if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND notify_type LIKE ?", model.AdtyOutboxChannelWatcher, prefix+"%").Count(&total).Error; err != nil {
						return "", err
					}
					return fmt.Sprintf("watcher:%s:%d", baseHash, total+1), nil
				}
			}
		}
	}
	return "watcher:" + baseHash + ":1", nil
}

// NotifyChannelWatchersWithEventID persists authoritative in-site watcher notices
// and durable outbox entries keyed by eventID, deduplicating repeated events.
func NotifyChannelWatchersWithEventID(eventID, notifyType string, render func(lang string) (subject string, content string)) int {
	return notifyAdminsWithEventID(eventID, notifyType, receivesChannelWatcherNotice, render)
}

// NotifyUpstreamModelUpdateWatchersWithEventID persists authoritative in-site
// upstream model update notices and durable outbox entries keyed by eventID.
func NotifyUpstreamModelUpdateWatchersWithEventID(eventID string, render func(lang string) (subject string, content string)) int {
	sentCount := notifyAdminsWithEventID(eventID, dto.NotifyTypeChannelUpdate, receivesUpstreamModelUpdateNotice, render)
	common.SysLog(common.LogText("upstream model update notifications sent: %d", sentCount))
	return sentCount
}

func notifyAdminsWithEventID(eventID, notifyType string, receives func(userID, role int, setting dto.UserSetting) bool, render func(lang string) (subject string, content string)) int {
	if model.DB == nil {
		return 0
	}
	if err := ensureAdtyChannelWatcherTables(); err != nil {
		common.SysError(common.LogText("ensure channel watcher tables failed: %s", err.Error()))
		return 0
	}
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		var err error
		eventID, err = deriveWatcherEventID(notifyType, render)
		if err != nil {
			common.SysError(common.LogText("derive watcher event id for %s failed: %s", notifyType, err.Error()))
			return 0
		}
	}
	var users []model.User
	if err := model.DB.
		Select("id", "email", "role", "status", "setting", "site_id").
		Where("status = ? AND role >= ?", common.UserStatusEnabled, common.RoleAdminUser).
		Find(&users).Error; err != nil {
		common.SysLog(common.LogText("failed to query administrators to notify: %s", err.Error()))
		return 0
	}

	now := time.Now().Unix()
	sentCount := 0
	for _, user := range users {
		userSetting := user.GetSetting()
		if !receives(user.Id, user.Role, userSetting) {
			continue
		}
		rawSubject, rawContent := "", ""
		if render != nil {
			rawSubject, rawContent = render(userSetting.Language)
		}
		var tmplValues []any
		if notifyType == dto.NotifyTypeChannelUpdate && rawContent != "" {
			tmplValues = []any{rawContent}
		}
		subject, content := ResolveAdtyNoticeTemplateForNotify(notifyType, userSetting.Language, rawSubject, rawContent, tmplValues)
		readSum := sha256.Sum256([]byte("watcher-notice:" + eventID + ":" + strconv.Itoa(user.Id)))
		readKey := hex.EncodeToString(readSum[:])

		notice := AdtyChannelWatcherNotice{
			EventId:    eventID,
			UserId:     user.Id,
			NotifyType: notifyType,
			Category:   "model_group_anomaly",
			Language:   userSetting.Language,
			Title:      truncateAdtyRunes(subject, 500),
			Content:    content,
			ReadKey:    readKey,
			CreatedAt:  now,
		}
		noticeRow := model.FromAdtyChannelWatcherNotice(notice)
		if err := model.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&noticeRow).Error; err != nil {
			common.SysLog(common.LogText("failed to persist watcher notice %s for user %d: %s", eventID, user.Id, err.Error()))
		} else if _, err := UpsertAdtySevereTodo(user.Id, user.SiteId, readKey, subject, content, notice.Category, 0); err != nil {
			common.SysLog(common.LogText("severe todo was not created for watcher notice %s: %s", readKey, err.Error()))
		}

		var rawOutbox model.AdtyOutboxDelivery
		var outbox AdtyChannelWatcherOutbox
		found := model.DB.Where("channel = ? AND watcher_event_id = ? AND user_id = ?", model.AdtyOutboxChannelWatcher, eventID, user.Id).Limit(1).Find(&rawOutbox)
		if found.Error != nil {
			continue
		}
		if found.RowsAffected > 0 {
			outbox = rawOutbox.ToAdtyChannelWatcherOutbox()
			// Idempotent: already delivered or revoked for this event_id and recipient.
			if outbox.Status == AdtyWatcherOutboxDelivered || outbox.Status == AdtyWatcherOutboxRevoked {
				continue
			}
		} else {
			// Store pre-template copy in outbox so deliverWatcherOutboxEntry applies
			// ResolveAdtyNoticeTemplateForNotify exactly once per delivery (R4-048).
			emailTitle, emailContent := "", ""
			if render != nil {
				emailTitle, emailContent = render("en")
			}
			outbox = AdtyChannelWatcherOutbox{
				EventId:      eventID,
				UserId:       user.Id,
				NotifyType:   notifyType,
				Category:     "model_group_anomaly",
				Language:     userSetting.Language,
				Title:        truncateAdtyRunes(rawSubject, 500),
				Content:      rawContent,
				EmailTitle:   emailTitle,
				EmailContent: emailContent,
				Status:       AdtyWatcherOutboxPending,
				CreatedAt:    now,
				UpdatedAt:    now,
			}
			rec := model.FromAdtyChannelWatcherOutbox(outbox)
			if err := model.DB.Create(&rec).Error; err != nil {
				continue
			}
			outbox.Id = rec.Id
		}

		if deliverWatcherOutboxEntry(&outbox, receives, false) {
			sentCount++
		}
	}
	return sentCount
}

func isPermanentWatcherDeliveryError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrInvalidNotificationEmail) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "request reject") ||
		strings.Contains(msg, "invalid email") ||
		strings.Contains(msg, "unsupported notify type")
}

func deliverWatcherOutboxEntry(outbox *AdtyChannelWatcherOutbox, receives func(userID, role int, setting dto.UserSetting) bool, forceClaim bool) bool {
	if outbox == nil || model.DB == nil {
		return false
	}
	now := time.Now().Unix()
	// R5-059: Atomically claim a short lease before calling NotifyUser so concurrent
	// inline delivery and the 60s background retry worker never double-deliver the same row.
	claimQuery := model.DB.Model(&model.AdtyOutboxDelivery{}).
		Where("id = ? AND channel = ? AND status IN ?", outbox.Id, model.AdtyOutboxChannelWatcher, []string{AdtyWatcherOutboxPending, AdtyWatcherOutboxFailed})
	if !forceClaim {
		claimQuery = claimQuery.Where("next_retry_at = 0 OR next_retry_at <= ?", now)
	}
	claim := claimQuery.Updates(map[string]any{
		"next_retry_at": now + 120,
		"updated_at":    now,
	})
	if claim.Error != nil || claim.RowsAffected == 0 {
		return false
	}
	var liveUser model.User
	if err := model.DB.Select("id", "email", "role", "status", "setting").Where("id = ?", outbox.UserId).Limit(1).Find(&liveUser).Error; err != nil {
		common.SysLog(common.LogText("failed to query recipient %d for watcher outbox %d: %s", outbox.UserId, outbox.Id, err.Error()))
		attempts := outbox.AttemptCount + 1
		nextStatus := AdtyWatcherOutboxFailed
		nextRetry := now + int64(60)<<min(attempts-1, 4)
		if attempts >= adtyWatcherOutboxMaxAttempts {
			nextStatus = AdtyWatcherOutboxDead
			nextRetry = 0
		}
		lastErr := truncateAdtyRunes("recipient lookup error: "+err.Error(), 1000)
		if updErr := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", outbox.Id, model.AdtyOutboxChannelWatcher).Updates(map[string]any{
			"status":        nextStatus,
			"attempts":      attempts,
			"last_error":    lastErr,
			"next_retry_at": nextRetry,
			"updated_at":    now,
		}).Error; updErr != nil {
			common.SysError(common.LogText("failed to update watcher outbox %d after lookup error: %s", outbox.Id, updErr.Error()))
		}
		outbox.Status = nextStatus
		outbox.AttemptCount = attempts
		outbox.LastError = lastErr
		return false
	}
	if liveUser.Id == 0 {
		_ = model.DB.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", outbox.Id, model.AdtyOutboxChannelWatcher).Updates(map[string]any{
			"status":        AdtyWatcherOutboxRevoked,
			"last_error":    "recipient not found",
			"next_retry_at": 0,
			"updated_at":    now,
		}).Error
		outbox.Status = AdtyWatcherOutboxRevoked
		return false
	}
	liveSetting := liveUser.GetSetting()
	if receives == nil {
		switch outbox.NotifyType {
		case dto.NotifyTypeChannelUpdate:
			receives = receivesUpstreamModelUpdateNotice
		case adtyNotifyTypeEpayMaintenance:
			receives = func(_ int, role int, _ dto.UserSetting) bool {
				return role == common.RoleRootUser
			}
		case adtyNotifyTypePartnerLead:
			receives = func(_ int, role int, _ dto.UserSetting) bool {
				return role == common.RoleRootUser
			}
		case adtyNotifyTypeEdgeCertExpiry:
			receives = func(_ int, role int, _ dto.UserSetting) bool {
				return role == common.RoleRootUser
			}
		default:
			receives = receivesChannelWatcherNotice
		}
	}
	if liveUser.Status != common.UserStatusEnabled || liveUser.Role < common.RoleAdminUser || !receives(liveUser.Id, liveUser.Role, liveSetting) {
		_ = model.DB.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", outbox.Id, model.AdtyOutboxChannelWatcher).Updates(map[string]any{
			"status":        AdtyWatcherOutboxRevoked,
			"last_error":    "recipient permission or notification switch revoked before delivery",
			"next_retry_at": 0,
			"updated_at":    now,
		}).Error
		outbox.Status = AdtyWatcherOutboxRevoked
		return false
	}

	lang := notifyDeliveryLanguage(liveSetting)
	baseTitle, baseContent := outbox.Title, outbox.Content
	if (liveSetting.NotifyType == "" || liveSetting.NotifyType == dto.NotifyTypeEmail) && outbox.EmailTitle != "" {
		baseTitle, baseContent = outbox.EmailTitle, outbox.EmailContent
	}
	var outboxValues []any
	if outbox.NotifyType == dto.NotifyTypeChannelUpdate && baseContent != "" {
		outboxValues = []any{baseContent}
	}
	subject, content := ResolveAdtyNoticeTemplateForNotify(outbox.NotifyType, lang, baseTitle, baseContent, outboxValues)
	attempts := outbox.AttemptCount + 1
	if err := NotifyUser(liveUser.Id, liveUser.Email, liveSetting, dto.NewNotify(outbox.NotifyType, subject, content, nil)); err != nil {
		common.SysLog(common.LogText("failed to send notice %s to user %d: %s", outbox.NotifyType, liveUser.Id, err.Error()))
		nextStatus := AdtyWatcherOutboxFailed
		nextRetry := now + int64(60)<<min(attempts-1, 4)
		if attempts >= adtyWatcherOutboxMaxAttempts || isPermanentWatcherDeliveryError(err) {
			nextStatus = AdtyWatcherOutboxDead
			nextRetry = 0
		}
		lastErr := truncateAdtyRunes(err.Error(), 1000)
		if updErr := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", outbox.Id, model.AdtyOutboxChannelWatcher).Updates(map[string]any{
			"status":        nextStatus,
			"attempts":      attempts,
			"last_error":    lastErr,
			"next_retry_at": nextRetry,
			"updated_at":    now,
		}).Error; updErr != nil {
			common.SysError(common.LogText("failed to update watcher outbox %d after delivery error: %s", outbox.Id, updErr.Error()))
		}
		outbox.Status = nextStatus
		outbox.AttemptCount = attempts
		outbox.LastError = lastErr
		return false
	}
	_ = model.DB.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", outbox.Id, model.AdtyOutboxChannelWatcher).Updates(map[string]any{
		"status":        AdtyWatcherOutboxDelivered,
		"attempts":      attempts,
		"last_error":    "",
		"next_retry_at": 0,
		"sent_at":       now,
		"updated_at":    now,
	}).Error
	outbox.Status = AdtyWatcherOutboxDelivered
	outbox.AttemptCount = attempts
	outbox.LastError = ""
	outbox.DeliveredAt = now
	return true
}

func retryChannelWatcherNoticesCtx(ctx context.Context, dueOnly bool, now int64) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if model.DB == nil {
		return 0, nil
	}
	hasOutbox, err := model.AdtyTableExists(model.DB.WithContext(ctx), &model.AdtyOutboxDelivery{})
	if err != nil {
		return 0, err
	}
	if !hasOutbox {
		return 0, nil
	}
	query := model.DB.WithContext(ctx).Where("channel = ? AND status IN ? AND attempts < ?", model.AdtyOutboxChannelWatcher, []string{AdtyWatcherOutboxPending, AdtyWatcherOutboxFailed}, adtyWatcherOutboxMaxAttempts)
	if dueOnly {
		query = query.Where("next_retry_at = 0 OR next_retry_at <= ?", now)
	}
	var rawRows []model.AdtyOutboxDelivery
	if err := query.Order("id ASC").Limit(adtyWatcherOutboxBatchLimit).Find(&rawRows).Error; err != nil {
		return 0, err
	}
	delivered := 0
	for i := range rawRows {
		if ctx.Err() != nil {
			break
		}
		entry := rawRows[i].ToAdtyChannelWatcherOutbox()
		if deliverWatcherOutboxEntry(&entry, nil, !dueOnly) {
			delivered++
		}
	}
	return delivered, nil
}

type adtyChannelWatcherRetryHandler struct{}

func (adtyChannelWatcherRetryHandler) Type() string { return adtyChannelWatcherRetryTaskType }
func (adtyChannelWatcherRetryHandler) Interval() time.Duration {
	return 60 * time.Second
}
func (adtyChannelWatcherRetryHandler) NewPayload() any { return nil }
func (adtyChannelWatcherRetryHandler) Enabled() bool {
	if model.DB == nil {
		return false
	}
	hasOutbox, err := model.AdtyTableExists(model.DB, &model.AdtyOutboxDelivery{})
	if err != nil {
		common.SysError(common.LogText("check channel watcher outbox table failed: %s", err.Error()))
		return false
	}
	if !hasOutbox {
		return false
	}
	now := time.Now().Unix()
	var count int64
	err = model.DB.Model(&model.AdtyOutboxDelivery{}).
		Where("channel = ? AND status IN ? AND (next_retry_at = 0 OR next_retry_at <= ?)", model.AdtyOutboxChannelWatcher, []string{AdtyWatcherOutboxPending, AdtyWatcherOutboxFailed}, now).
		Count(&count).Error
	if err != nil {
		common.SysError(common.LogText("count due channel watcher outbox entries failed: %s", err.Error()))
		return false
	}
	return count > 0
}

func (adtyChannelWatcherRetryHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	if task == nil {
		return
	}
	delivered := 0
	var runErr error
	if ctx == nil || ctx.Err() == nil {
		delivered, runErr = retryChannelWatcherNoticesCtx(ctx, true, time.Now().Unix())
	}
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		cancelled, checkErr := model.SystemTaskCancelRequested(task.TaskID)
		if checkErr != nil {
			common.SysLog(common.LogText("channel watcher retry task %s cancel check failed after context cancellation: %v", task.TaskID, checkErr))
			return
		}
		if !cancelled {
			// Context cancellation without cancel_requested indicates lease loss;
			// do not overwrite the task state.
			logSystemTaskLockError(context.Background(), task, model.ErrSystemTaskLockLost)
			return
		}
		if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusCancelled, map[string]int{"delivered": delivered}, "cancelled"); err != nil {
			logSystemTaskLockError(context.Background(), task, err)
		}
		return
	}
	if ctx != nil && ctx.Err() != nil {
		if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusFailed, map[string]int{"delivered": delivered}, ctx.Err().Error()); err != nil {
			logSystemTaskLockError(context.Background(), task, err)
		}
		return
	}
	if runErr != nil {
		if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusFailed, map[string]int{"delivered": delivered}, runErr.Error()); err != nil {
			logSystemTaskLockError(context.Background(), task, err)
		}
		return
	}
	if cancelled, checkErr := model.SystemTaskCancelRequested(task.TaskID); checkErr == nil && cancelled {
		if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusCancelled, map[string]int{"delivered": delivered}, "cancelled"); err != nil {
			logSystemTaskLockError(context.Background(), task, err)
		}
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, map[string]int{"delivered": delivered}, ""); err != nil {
		common.SysLog(common.LogText("channel watcher retry task result could not be persisted: %s", err.Error()))
	}
}

// channelStatusEventID identifies one committed channel status transition.
// status_time is read after UpdateChannelStatus returns, so a later transition
// with a new timestamp is a new event. Send failure does not roll that status back.
func channelStatusEventID(channelID, status int) string {
	statusTime := time.Now().Unix()
	if channelID > 0 && model.DB != nil {
		if channel, err := model.GetChannelById(channelID, false); err == nil && channel != nil {
			if ts, ok := channelOtherInfoUnix(channel.GetOtherInfo()["status_time"]); ok && ts > 0 {
				statusTime = ts
			}
		}
	}
	return fmt.Sprintf("channel_status:%d:%d:%d", channelID, status, statusTime)
}

func channelOtherInfoUnix(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		return int64(v), true
	case float32:
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case int32:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			f, ferr := v.Float64()
			if ferr != nil {
				return 0, false
			}
			return int64(f), true
		}
		return n, true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

// UpstreamModelUpdateEventID is stable for one scan that already passed the 24h window.
func UpstreamModelUpdateEventID(now int64, changedChannels, failedChannels int) string {
	if now <= 0 {
		now = time.Now().Unix()
	}
	return fmt.Sprintf("upstream_model_update:%d:%d:%d", now, changedChannels, failedChannels)
}

const adtyWatcherNoticeListLimit = 100

// adtyWatcherNoticeAccess returns live SQL watcher-notice visibility for userID on host site.
// Platform watcher notices are main-host only and require live Root (for epay maintenance)
// or enabled Admin + ChannelRead (for channel/model watcher notices) (R5-025).
func adtyWatcherNoticeAccess(userID int, site *model.AdtySite, tokenScopes ...[]string) (canChannel bool, canEpay bool) {
	return adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, site == nil, tokenScopes...)
}

func adtyWatcherNoticeAccessTx(db *gorm.DB, userID int, site *model.AdtySite, tokenScopes ...[]string) (canChannel bool, canEpay bool) {
	return adtyWatcherNoticeAccessWithHostTx(db, userID, site, site == nil, tokenScopes...)
}

func adtyWatcherNoticeAccessWithHostTx(db *gorm.DB, userID int, site *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) (canChannel bool, canEpay bool) {
	if db == nil {
		db = model.DB
	}
	if userID <= 0 || site != nil || !allowPlatformAdmin || db == nil {
		return false, false
	}
	var user model.User
	if err := db.Select("id", "role", "status").Where("id = ?", userID).Limit(1).Find(&user).Error; err != nil || user.Id == 0 {
		return false, false
	}
	if user.Status != common.UserStatusEnabled || user.Role < common.RoleAdminUser {
		return false, false
	}
	canEpay = user.Role == common.RoleRootUser
	canChannel = AdtyAdminRoleCan(user.Id, user.Role, authz.ChannelRead)
	if len(tokenScopes) > 0 {
		scopes := tokenScopes[0]
		canChannel = canChannel && AccessTokenScopeGranted(scopes, AccessTokenScopeOf(authz.ChannelRead))
		canEpay = canEpay && (AccessTokenScopeGranted(scopes, "option:read") || AccessTokenScopeGranted(scopes, AccessTokenScopeOf(authz.AdtyPaymentRead)))
	}
	return canChannel, canEpay
}

var adtyRootOnlyWatcherNotifyTypes = []string{adtyNotifyTypeEpayMaintenance, adtyNotifyTypePartnerLead, adtyNotifyTypeEdgeCertExpiry}

func adtyIsRootOnlyWatcherNotifyType(notifyType string) bool {
	return notifyType == adtyNotifyTypeEpayMaintenance || notifyType == adtyNotifyTypePartnerLead || notifyType == adtyNotifyTypeEdgeCertExpiry
}

func adtyWatcherNoticePermitted(notifyType string, canChannel, canEpay bool) bool {
	if adtyIsRootOnlyWatcherNotifyType(notifyType) {
		return canEpay
	}
	return canChannel
}

func adtyWatcherNoticeHideKeys(notice AdtyChannelWatcherNotice) []string {
	keys := make([]string, 0, 3)
	if rk := strings.TrimSpace(notice.ReadKey); rk != "" {
		keys = append(keys, rk, "watcher:"+rk)
	}
	if eid := strings.TrimSpace(notice.EventId); eid != "" {
		keys = append(keys, "watcher:"+eid)
	}
	return keys
}

func adtyWatcherNoticeNotHiddenSQL(db *gorm.DB) string {
	watcherReadKeyExpr := "'watcher:' || adty_notifications.read_key"
	watcherEventIDExpr := "'watcher:' || adty_notifications.watcher_event_id"
	return "NOT EXISTS (SELECT 1 FROM adty_user_inbox_states h WHERE h.user_id = ? AND h.scope = 'hide' AND h.site_id = 0 AND (h.item_key = adty_notifications.read_key OR h.item_key = " + watcherReadKeyExpr + " OR (adty_notifications.watcher_event_id <> '' AND h.item_key = " + watcherEventIDExpr + ")))"
}

func adtyWatcherNoticeInboxItems(userID int, site *model.AdtySite, tokenScopes ...[]string) ([]map[string]any, error) {
	return adtyWatcherNoticeInboxItemsWithHost(userID, site, site == nil, tokenScopes...)
}

func adtyWatcherNoticeInboxItemsWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) ([]map[string]any, error) {
	if userID <= 0 || site != nil || !allowPlatformAdmin || model.DB == nil {
		return nil, nil
	}
	hasNoticeTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, err
	}
	if !hasNoticeTable {
		return nil, nil
	}
	canChannel, canEpay := adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, allowPlatformAdmin, tokenScopes...)
	if !canChannel && !canEpay {
		return nil, nil
	}
	q := model.DB.Where("notice_kind = ? AND user_id = ?", model.AdtyNoticeKindWatcher, userID)
	if !canEpay {
		q = q.Where("notify_type NOT IN ?", adtyRootOnlyWatcherNotifyTypes)
	} else if !canChannel {
		q = q.Where("notify_type IN ?", adtyRootOnlyWatcherNotifyTypes)
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return nil, err
	}
	if hasStateTable {
		q = q.Where(adtyWatcherNoticeNotHiddenSQL(model.DB), userID)
	}
	var rawNotices []model.AdtyNotificationPublication
	if err := q.Order("id DESC").Limit(adtyWatcherNoticeListLimit).Find(&rawNotices).Error; err != nil {
		return nil, err
	}
	if len(rawNotices) == 0 {
		return nil, nil
	}
	items := make([]map[string]any, 0, len(rawNotices))
	for _, raw := range rawNotices {
		notice := raw.ToAdtyChannelWatcherNotice()
		if strings.TrimSpace(notice.ReadKey) == "" || !adtyWatcherNoticePermitted(notice.NotifyType, canChannel, canEpay) {
			continue
		}
		items = append(items, formatAdtyWatcherNoticeItem(notice))
	}
	return items, nil
}

func formatAdtyWatcherNoticeItem(notice AdtyChannelWatcherNotice) map[string]any {
	created := notice.CreatedAt
	if created <= 0 {
		created = time.Now().Unix()
	}
	return map[string]any{
		"id":               "watcher:" + notice.ReadKey,
		"read_key":         notice.ReadKey,
		"title":            notice.Title,
		"content":          notice.Content,
		"type":             "default",
		"publishDate":      time.Unix(created, 0).UTC().Format(time.RFC3339),
		"publisher_name":   "System",
		"publisher_id":     0,
		"issuer_site_id":   0,
		"audience":         "user",
		"target_site_id":   0,
		"target_site_name": fmt.Sprintf("user:%d", notice.UserId),
		"kind":             "system",
		"business":         notice.Category,
		"source":           "channel_watcher",
		"event_id":         notice.EventId,
		"notify_type":      notice.NotifyType,
	}
}

func adtyUnreadWatcherNoticeCount(userID int, site *model.AdtySite, tokenScopes ...[]string) (int64, error) {
	return adtyUnreadWatcherNoticeCountWithHost(userID, site, site == nil, tokenScopes...)
}

func adtyUnreadWatcherNoticeCountWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, tokenScopes ...[]string) (int64, error) {
	if userID <= 0 || site != nil || !allowPlatformAdmin || model.DB == nil {
		return 0, nil
	}
	hasNoticeTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return 0, err
	}
	if !hasNoticeTable {
		return 0, nil
	}
	canChannel, canEpay := adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, allowPlatformAdmin, tokenScopes...)
	if !canChannel && !canEpay {
		return 0, nil
	}
	q := model.DB.Model(&model.AdtyNotificationPublication{}).Where("notice_kind = ? AND user_id = ? AND read_key <> ''", model.AdtyNoticeKindWatcher, userID)
	if !canEpay {
		q = q.Where("notify_type NOT IN ?", adtyRootOnlyWatcherNotifyTypes)
	} else if !canChannel {
		q = q.Where("notify_type IN ?", adtyRootOnlyWatcherNotifyTypes)
	}
	hasStateTable, err := model.AdtyTableExists(model.DB, &model.AdtyUserInboxState{})
	if err != nil {
		return 0, err
	}
	if hasStateTable {
		q = q.Where(
			"NOT EXISTS (SELECT 1 FROM adty_user_inbox_states r WHERE r.user_id = ? AND r.scope = 'read' AND r.site_id = 0 AND r.item_key = adty_notifications.read_key)",
			userID,
		)
		q = q.Where(adtyWatcherNoticeNotHiddenSQL(model.DB), userID)
	}
	var unread int64
	if err := q.Count(&unread).Error; err != nil {
		return 0, err
	}
	return unread, nil
}

func adtyOwnedWatcherReadKeys(userID int, site *model.AdtySite, keys []string, tokenScopes ...[]string) (map[string]bool, error) {
	return adtyOwnedWatcherReadKeysWithHost(userID, site, site == nil, keys, tokenScopes...)
}

func adtyOwnedWatcherReadKeysWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, keys []string, tokenScopes ...[]string) (map[string]bool, error) {
	owned := map[string]bool{}
	if userID <= 0 || site != nil || !allowPlatformAdmin || len(keys) == 0 || model.DB == nil {
		return owned, nil
	}
	hasNoticeTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, err
	}
	if !hasNoticeTable {
		return owned, nil
	}
	canChannel, canEpay := adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, allowPlatformAdmin, tokenScopes...)
	if !canChannel && !canEpay {
		return owned, nil
	}
	q := model.DB.Model(&model.AdtyNotificationPublication{}).Where("notice_kind = ? AND user_id = ? AND read_key IN ?", model.AdtyNoticeKindWatcher, userID, keys)
	if !canEpay {
		q = q.Where("notify_type NOT IN ?", adtyRootOnlyWatcherNotifyTypes)
	} else if !canChannel {
		q = q.Where("notify_type IN ?", adtyRootOnlyWatcherNotifyTypes)
	}
	var found []string
	if err := q.Pluck("read_key", &found).Error; err != nil {
		return nil, err
	}
	for _, key := range found {
		owned[key] = true
	}
	return owned, nil
}

func adtyWatcherNoticeLookup(userID int, site *model.AdtySite, key string, tokenScopes ...[]string) (*AdtyChannelWatcherNotice, bool, error) {
	return adtyWatcherNoticeLookupWithHost(userID, site, site == nil, key, tokenScopes...)
}

func adtyWatcherNoticeLookupWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, key string, tokenScopes ...[]string) (*AdtyChannelWatcherNotice, bool, error) {
	key = strings.TrimSpace(key)
	if userID <= 0 || site != nil || !allowPlatformAdmin || key == "" || model.DB == nil {
		return nil, false, nil
	}
	hasNoticeTable, err := model.AdtyTableExists(model.DB, &model.AdtyNotificationPublication{})
	if err != nil {
		return nil, false, err
	}
	if !hasNoticeTable {
		return nil, false, nil
	}
	canChannel, canEpay := adtyWatcherNoticeAccessWithHostTx(model.DB, userID, site, allowPlatformAdmin, tokenScopes...)
	if !canChannel && !canEpay {
		return nil, false, nil
	}
	stripped := strings.TrimPrefix(key, "watcher:")
	var raw model.AdtyNotificationPublication
	res := model.DB.Where("notice_kind = ? AND user_id = ? AND (read_key = ? OR read_key = ? OR watcher_event_id = ? OR watcher_event_id = ?)", model.AdtyNoticeKindWatcher, userID, key, stripped, key, stripped).Order("id DESC").Limit(1).Find(&raw)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 || raw.Id == 0 {
		return nil, false, nil
	}
	notice := raw.ToAdtyChannelWatcherNotice()
	if !adtyWatcherNoticePermitted(notice.NotifyType, canChannel, canEpay) {
		return nil, false, nil
	}
	return &notice, true, nil
}

func adtyWatcherNoticeDetail(userID int, site *model.AdtySite, key string, tokenScopes ...[]string) (map[string]any, bool, error) {
	return adtyWatcherNoticeDetailWithHost(userID, site, site == nil, key, tokenScopes...)
}

func adtyWatcherNoticeDetailWithHost(userID int, site *model.AdtySite, allowPlatformAdmin bool, key string, tokenScopes ...[]string) (map[string]any, bool, error) {
	notice, ok, err := adtyWatcherNoticeLookupWithHost(userID, site, allowPlatformAdmin, key, tokenScopes...)
	if err != nil || !ok {
		return nil, false, err
	}
	for _, candidate := range adtyWatcherNoticeHideKeys(*notice) {
		hidden, err := adtyIsNotificationKeyHiddenWithErr(userID, candidate)
		if err != nil {
			return nil, false, err
		}
		if hidden {
			return nil, false, nil
		}
	}
	if _, err := UpsertAdtySevereTodo(userID, adtyTodoSiteID(userID, nil), notice.ReadKey, notice.Title, notice.Content, notice.Category, 0); err != nil {
		common.SysLog(common.LogText("severe todo was not created for watcher notice %s: %s", notice.ReadKey, err.Error()))
	}
	item := formatAdtyWatcherNoticeItem(*notice)
	RenderAdtyTodoInboxItems(userID, []map[string]any{item})
	return item, true, nil
}
