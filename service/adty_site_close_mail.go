package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func adtySiteCustomerUsers(siteId int) []model.User {
	var users []model.User
	if err := model.DB.Select("id", "email", "setting", "site_id").Where("site_id = ? AND staff_site_id = 0", siteId).Find(&users).Error; err != nil {
		common.SysError(common.LogText("load site %d customers for mail: %s", siteId, err.Error()))
		return nil
	}
	return users
}

const (
	// AdtySiteCloseMailSending marks a recipient row that is currently claimed
	// by an in-flight delivery attempt so concurrent workers cannot double-send.
	AdtySiteCloseMailSending = "sending"
	// adtySiteCloseMailMaxAutoAttempts caps automatic background retry attempts
	// per recipient; Root manual retries may continue past this cap.
	adtySiteCloseMailMaxAutoAttempts = 5
)

// AdtySiteCloseMailBatchView exposes the close-migration mail batch and its
// recipient inventory for Root inspection and manual retry (A.16.2).
type AdtySiteCloseMailBatchView struct {
	model.AdtySiteCloseMailBatch
	Subdomain        string                             `json:"subdomain"`
	PendingCount     int64                              `json:"pending_count"`
	SendingCount     int64                              `json:"sending_count"`
	Recipients       []model.AdtySiteCloseMailRecipient `json:"recipients,omitempty"`
	FailedRecipients []model.AdtySiteCloseMailRecipient `json:"failed_recipients,omitempty"`
}

var defaultAdtyDeliverSiteEmail = func(site *model.AdtySite, subject, receiver, content string) error {
	return sendSubsiteConfiguredEmail(site, subject, receiver, content)
}

// AdtyDeliverSiteEmail is the official synchronous delivery used when a
// close-migration batch must record success or failure (A.16.2). Tests may
// replace it. Mail failure must not block internal migration.
var AdtyDeliverSiteEmail = defaultAdtyDeliverSiteEmail

// AdtySiteCloseMailIdempotencyKey returns the deterministic Resend idempotency
// key for a close-migration recipient row.
func AdtySiteCloseMailIdempotencyKey(batchId int64, userId int) string {
	return fmt.Sprintf("site-close-mail:%d:%d", batchId, userId)
}

func ResolveAdtyCloseMailRecipientWithAudit(siteID, operatorID int, id int64, attempt int, decision, reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || (decision != "retry" && decision != "delivered") {
		return "", common.NewMessage("Invalid parameters")
	}
	var batchID int64
	var auditEvent *model.AuditLog
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var row model.AdtySiteCloseMailRecipient
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND site_id = ?", id, siteID).First(&row).Error; err != nil {
			return err
		}
		var batch model.AdtySiteCloseMailBatch
		if err := model.AdtyLockForUpdate(tx).First(&batch, row.BatchId).Error; err != nil {
			return err
		}
		if batch.RetryStatus == "superseded" || row.AttemptCount != attempt || (row.Status != "review" && row.Status != model.AdtySiteCloseMailFailed) {
			return common.NewMessage("Refresh and try again")
		}
		updates := map[string]any{"status": model.AdtySiteCloseMailSuccess, "last_error": ""}
		if decision == "retry" {
			updates["status"] = model.AdtySiteCloseMailPending
			updates["first_attempt_at"] = 0
			updates["retry_allowance"] = max(row.RetryAllowance, row.AttemptCount-adtySiteCloseMailMaxAutoAttempts+1)
		}
		if err := tx.Model(&row).Updates(updates).Error; err != nil {
			return err
		}
		batchID = row.BatchId
		var auditErr error
		auditEvent, auditErr = recordSiteAuditWithIntentTx(tx, siteID, "close_mail_"+decision, operatorID, map[string]any{"recipient_id": id, "status": row.Status, "attempt": attempt}, map[string]any{"status": updates["status"], "batch": batchID}, reason)
		return auditErr
	})
	if err != nil {
		return "", err
	}
	eventID := ""
	if auditEvent != nil {
		eventID = auditEvent.EventId
		deliverAdtyCommittedAudit(*auditEvent)
	}
	if err := refreshAdtySiteCloseMailBatchCounts(batchID, time.Now().Unix()); err != nil {
		return eventID, err
	}
	return eventID, nil
}

// RunAdtySiteCloseMailRetryOnce scans closing/closed sites that have incomplete
// close-migration mail batches (or closing sites that crashed before creating a
// batch) and retries pending/failed recipients up to the auto-retry cap.
func RunAdtySiteCloseMailRetryOnce(now time.Time) error {
	if model.DB == nil {
		return nil
	}
	siteIDs := make([]int, 0)
	var batches []model.AdtySiteCloseMailBatch
	if err := model.DB.Where("retry_status = ? OR (sent_at = 0 AND retry_status = ?)",
		model.AdtySiteCloseMailRetryRetryable, model.AdtySiteCloseMailRetryNone).
		Order("id").Find(&batches).Error; err != nil {
		return err
	}
	for _, b := range batches {
		if !slices.Contains(siteIDs, b.SiteId) {
			siteIDs = append(siteIDs, b.SiteId)
		}
	}
	var closingSites []model.AdtySite
	if err := model.DB.Where("status IN ?", []string{model.AdtySiteStatusClosing, model.AdtySiteStatusClosed}).
		Order("id").Find(&closingSites).Error; err != nil {
		return err
	}
	siteMap := make(map[int]model.AdtySite, len(closingSites))
	closingOnlyIDs := make([]int, 0, len(closingSites))
	for _, s := range closingSites {
		siteMap[s.Id] = s
		if s.Status == model.AdtySiteStatusClosing && !slices.Contains(siteIDs, s.Id) {
			closingOnlyIDs = append(closingOnlyIDs, s.Id)
		}
	}
	if len(closingOnlyIDs) > 0 {
		var existingBatchSiteIDs []int
		if err := model.DB.Model(&model.AdtySiteCloseMailBatch{}).
			Where("site_id IN ?", closingOnlyIDs).
			Distinct("site_id").
			Pluck("site_id", &existingBatchSiteIDs).Error; err == nil {
			hasBatchSet := make(map[int]struct{}, len(existingBatchSiteIDs))
			for _, id := range existingBatchSiteIDs {
				hasBatchSet[id] = struct{}{}
			}
			for _, id := range closingOnlyIDs {
				if _, ok := hasBatchSet[id]; !ok {
					siteIDs = append(siteIDs, id)
				}
			}
		}
	}
	for _, siteID := range siteIDs {
		site, ok := siteMap[siteID]
		if !ok {
			if err := model.DB.Where("id = ?", siteID).First(&site).Error; err != nil {
				continue
			}
		}
		if err := sendAdtySiteCloseMigrationMailWithOptions(&site, true, adtySiteCloseMailMaxAutoAttempts, false); err != nil {
			common.SysError(common.LogText("retry close migration mail for site %d failed: %s", site.Id, err.Error()))
		}
	}
	return nil
}

func sendAdtySiteCloseMigrationMailWithOptions(site *model.AdtySite, retryOnly bool, maxAttempts int, includeSending bool) error {
	if site == nil || model.DB == nil {
		return nil
	}
	now := time.Now().Unix()
	batch, err := loadOrCreateAdtySiteCloseMailBatch(site.Id, now)
	if err != nil {
		return err
	}
	if batch.ExecuteAt > 0 {
		copy := *site
		copy.CloseExecuteAt = batch.ExecuteAt
		site = &copy
	}
	if err := ensureAdtySiteCloseMailRecipients(batch, site.Id, now, retryOnly); err != nil {
		return err
	}
	statuses := []string{model.AdtySiteCloseMailPending, model.AdtySiteCloseMailFailed, AdtySiteCloseMailSending}
	var recipients []model.AdtySiteCloseMailRecipient
	if err := model.DB.Where("batch_id = ? AND status IN ?", batch.Id, statuses).
		Order("user_id").Find(&recipients).Error; err != nil {
		return err
	}
	for i := range recipients {
		candidate := &recipients[i]
		claimed, ok, err := claimAdtySiteCloseMailRecipient(candidate.Id, time.Now().Unix(), maxAttempts, includeSending)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		subject, body := renderAdtySiteCloseMigrationMail(site, claimed)
		messageID, deliverErr := deliverAdtySiteCloseMail(site, claimed, subject, body)
		finishedAt := time.Now().Unix()
		nextStatus := model.AdtySiteCloseMailSuccess
		lastError := ""
		if deliverErr != nil {
			nextStatus = model.AdtySiteCloseMailFailed
			if adtyCloseMailOutcomeUnknown(claimed.Provider, deliverErr) {
				nextStatus = "review"
			}
			common.OptionMapRWMutex.RLock()
			mailSecrets := []string{common.SMTPToken, common.OptionMap["ResendApiKey"]}
			if common.SMTPToken != "" {
				mailSecrets = append(mailSecrets, "\x00"+common.SMTPAccount+"\x00"+common.SMTPToken)
			}
			common.OptionMapRWMutex.RUnlock()
			lastError = truncateText(common.SanitizeOutboundError(deliverErr, mailSecrets...).Error(), 1000)
		}
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			update := tx.Model(&model.AdtySiteCloseMailRecipient{}).Where("id = ? AND status = ? AND attempt_count = ?", claimed.Id, AdtySiteCloseMailSending, claimed.AttemptCount).
				Updates(map[string]any{"status": nextStatus, "lease_until": 0, "last_error": lastError, "last_attempt_at": finishedAt, "updated_at": finishedAt})
			if update.Error != nil {
				return update.Error
			}
			return tx.Model(&model.AdtySiteCloseMailAttempt{}).Where("recipient_id = ? AND number = ?", claimed.Id, claimed.AttemptCount).Updates(map[string]any{"outcome": nextStatus, "finished_at": finishedAt, "provider_message_id": messageID}).Error
		}); err != nil {
			return err
		}
	}
	return refreshAdtySiteCloseMailBatchCounts(batch.Id, time.Now().Unix())
}

// Resend can accept a message before a connection or response-body failure.
func adtyCloseMailOutcomeUnknown(provider string, err error) bool {
	if provider != "resend" {
		return errors.Is(err, common.ErrSMTPDeliveryUnknown)
	}
	if errors.Is(err, ErrAdtyResendNotConfigured) {
		return false
	}
	var apiErr *AdtyResendError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= 500 || apiErr.StatusCode == http.StatusRequestTimeout
	}
	return true
}

func claimAdtySiteCloseMailRecipient(recipientId int64, attemptAt int64, maxAttempts int, includeSending bool) (*model.AdtySiteCloseMailRecipient, bool, error) {
	allowedStatuses := []string{model.AdtySiteCloseMailPending, model.AdtySiteCloseMailFailed, AdtySiteCloseMailSending}
	var claimed model.AdtySiteCloseMailRecipient
	var won bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var row model.AdtySiteCloseMailRecipient
		lookup := model.AdtyLockForUpdate(tx).Where("id = ?", recipientId).Limit(1).Find(&row)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || !slices.Contains(allowedStatuses, row.Status) {
			return nil
		}
		var batch model.AdtySiteCloseMailBatch
		if err := model.AdtyLockForUpdate(tx).First(&batch, row.BatchId).Error; err != nil {
			return err
		}
		if batch.RetryStatus == "superseded" {
			return nil
		}
		provider := "smtp"
		if adtyUsesDefaultDeliverSiteEmail() && adtyIsResendActive() && AdtyResend != nil {
			provider = "resend"
		}
		if row.Status == model.AdtySiteCloseMailFailed && row.Provider == "resend" {
			// Older versions classified lost acknowledgements as ordinary failures.
			var prior model.AdtySiteCloseMailAttempt
			if err := tx.Where("recipient_id = ? AND number = ?", row.Id, row.AttemptCount).Limit(1).Find(&prior).Error; err != nil {
				return err
			}
			if prior.Id == 0 || prior.Outcome != model.AdtySiteCloseMailFailed {
				return tx.Model(&row).Updates(map[string]any{"status": "review", "last_error": "Delivery outcome unknown. Reconcile with the mail provider.", "lease_until": 0}).Error
			}
		}
		if row.Status == AdtySiteCloseMailSending {
			if row.LeaseUntil > attemptAt || (row.LeaseUntil == 0 && row.LastAttemptAt > attemptAt-600) {
				return nil
			}
			if err := tx.Model(&model.AdtySiteCloseMailAttempt{}).Where("recipient_id = ? AND number = ? AND outcome = ?", row.Id, row.AttemptCount, AdtySiteCloseMailSending).Update("outcome", "review").Error; err != nil {
				return err
			}
			if row.Provider != "resend" || provider != "resend" || row.FirstAttemptAt <= 0 || attemptAt-row.FirstAttemptAt >= 86400 || (maxAttempts > 0 && row.AttemptCount >= maxAttempts+row.RetryAllowance) {
				return tx.Model(&row).Updates(map[string]any{"status": "review", "last_error": "Delivery outcome unknown. Reconcile with the mail provider.", "lease_until": 0}).Error
			}
		}
		if maxAttempts > 0 && row.AttemptCount >= maxAttempts+row.RetryAllowance {
			return nil
		}
		if row.FirstAttemptAt == 0 {
			row.FirstAttemptAt = attemptAt
		}
		nextAttempt := row.AttemptCount + 1
		res := tx.Model(&model.AdtySiteCloseMailRecipient{}).
			Where("id = ? AND status IN ? AND attempt_count = ?", row.Id, allowedStatuses, row.AttemptCount).
			Updates(map[string]any{
				"status": AdtySiteCloseMailSending, "lease_until": attemptAt + 600, "first_attempt_at": row.FirstAttemptAt, "provider": provider,
				"attempt_count":   nextAttempt,
				"last_attempt_at": attemptAt,
				"updated_at":      attemptAt,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if err := tx.Create(&model.AdtySiteCloseMailAttempt{RecipientID: row.Id, Number: nextAttempt, Provider: provider, StartedAt: attemptAt, Outcome: AdtySiteCloseMailSending}).Error; err != nil {
			return err
		}
		row.Provider = provider
		row.Status = AdtySiteCloseMailSending
		row.AttemptCount = nextAttempt
		row.LastAttemptAt = attemptAt
		row.UpdatedAt = attemptAt
		claimed = row
		won = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if !won {
		return nil, false, nil
	}
	return &claimed, true, nil
}

func adtyUsesDefaultDeliverSiteEmail() bool {
	if AdtyDeliverSiteEmail == nil {
		return false
	}
	return reflect.ValueOf(AdtyDeliverSiteEmail).Pointer() == reflect.ValueOf(defaultAdtyDeliverSiteEmail).Pointer()
}

func adtyIsResendActive() bool {
	common.OptionMapRWMutex.RLock()
	provider := common.OptionMap["EmailProvider"]
	common.OptionMapRWMutex.RUnlock()
	return provider == "resend"
}

func deliverAdtySiteCloseMail(site *model.AdtySite, recipient *model.AdtySiteCloseMailRecipient, subject, body string) (string, error) {
	if AdtyDeliverSiteEmail == nil {
		return "", errors.New("mail delivery function is nil")
	}
	if recipient.Provider == "resend" {
		return AdtyResend.SendEmail(context.Background(), AdtyResendEmail{
			From:           AdtySenderFor(site),
			To:             []string{recipient.Email},
			Subject:        subject,
			HTML:           body,
			IdempotencyKey: AdtySiteCloseMailIdempotencyKey(recipient.BatchId, recipient.UserId),
		})
	}
	if adtyUsesDefaultDeliverSiteEmail() {
		return "", common.SendSMTPEmailFrom(AdtySenderFor(site), subject, recipient.Email, body)
	}
	return "", AdtyDeliverSiteEmail(site, subject, recipient.Email, body)
}

func loadOrCreateAdtySiteCloseMailBatch(siteId int, now int64) (*model.AdtySiteCloseMailBatch, error) {
	var batch model.AdtySiteCloseMailBatch
	lookup := model.DB.Where("site_id = ?", siteId).Order("revision DESC").Limit(1).Find(&batch)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 1 {
		return &batch, nil
	}
	batch = model.AdtySiteCloseMailBatch{
		SiteId:      siteId,
		RetryStatus: model.AdtySiteCloseMailRetryNone,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := model.DB.Create(&batch).Error; err != nil {
		// A concurrent first send may have inserted the unique site row.
		if err := model.DB.Where("site_id = ?", siteId).Order("revision DESC").First(&batch).Error; err != nil {
			return nil, err
		}
	}
	return &batch, nil
}

func collectAdtySiteCloseMailEligibleUsers(tx *gorm.DB, siteId int) ([]model.User, error) {
	byID := make(map[int]model.User)
	order := make([]int, 0)
	addUsers := func(rows []model.User) {
		for _, u := range rows {
			if u.Id <= 0 || u.StaffSiteId != 0 {
				continue
			}
			if _, exists := byID[u.Id]; !exists {
				order = append(order, u.Id)
			}
			byID[u.Id] = u
		}
	}
	var directUsers []model.User
	if err := tx.Select("id", "username", "email", "site_id", "staff_site_id").
		Where("site_id = ? AND staff_site_id = 0", siteId).
		Order("id").Find(&directUsers).Error; err != nil {
		return nil, err
	}
	addUsers(directUsers)

	var inheritedUsers []model.User
	if err := tx.Select("id", "username", "email", "site_id", "staff_site_id").
		Where("site_id = 0 AND inherited_from_site_id = ? AND staff_site_id = 0", siteId).
		Order("id").Find(&inheritedUsers).Error; err != nil {
		return nil, err
	}
	addUsers(inheritedUsers)

	archivedIDs := make([]int, 0)
	hasSiteCustomerTable, err := model.AdtyTableExists(tx, &model.AdtySiteCustomer{})
	if err != nil {
		return nil, err
	}
	if hasSiteCustomerTable {
		var custIDs []int
		if err := tx.Model(&model.AdtySiteCustomer{}).Where("site_id = ?", siteId).Pluck("user_id", &custIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range custIDs {
			if id > 0 && !slices.Contains(archivedIDs, id) {
				archivedIDs = append(archivedIDs, id)
			}
		}
	}
	hasMigrationTable, err := model.AdtyTableExists(tx, &model.AdtyUserSiteMigration{})
	if err != nil {
		return nil, err
	}
	if hasMigrationTable {
		var migIDs []int
		if err := tx.Model(&model.AdtyUserSiteMigration{}).Where("source_site_id = ?", siteId).Pluck("user_id", &migIDs).Error; err != nil {
			return nil, err
		}
		for _, id := range migIDs {
			if id > 0 && !slices.Contains(archivedIDs, id) {
				archivedIDs = append(archivedIDs, id)
			}
		}
	}
	if len(archivedIDs) > 0 {
		var archivedUsers []model.User
		if err := tx.Select("id", "username", "email", "site_id", "staff_site_id").
			Where("id IN ? AND staff_site_id = 0", archivedIDs).
			Order("id").Find(&archivedUsers).Error; err != nil {
			return nil, err
		}
		addUsers(archivedUsers)
	}
	slices.Sort(order)
	out := make([]model.User, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

func ensureAdtySiteCloseMailRecipients(batch *model.AdtySiteCloseMailBatch, siteId int, now int64, _ bool) error {
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var lockedBatch model.AdtySiteCloseMailBatch
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", batch.Id).First(&lockedBatch).Error; err != nil {
			return err
		}
		users, err := collectAdtySiteCloseMailEligibleUsers(tx, siteId)
		if err != nil {
			return err
		}
		var existingUserIDs []int
		if err := tx.Model(&model.AdtySiteCloseMailRecipient{}).
			Where("batch_id = ?", batch.Id).
			Pluck("user_id", &existingUserIDs).Error; err != nil {
			return err
		}
		existingSet := make(map[int]bool, len(existingUserIDs))
		for _, id := range existingUserIDs {
			existingSet[id] = true
		}
		total := int64(len(existingUserIDs))
		for _, user := range users {
			email := strings.TrimSpace(user.Email)
			if email == "" || existingSet[user.Id] {
				continue
			}
			row := model.AdtySiteCloseMailRecipient{
				BatchId:   batch.Id,
				SiteId:    siteId,
				UserId:    user.Id,
				Username:  user.Username,
				Email:     email,
				Status:    model.AdtySiteCloseMailPending,
				CreatedAt: now,
				UpdatedAt: now,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "batch_id"}, {Name: "user_id"}},
				DoNothing: true,
			}).Create(&row).Error; err != nil {
				return err
			}
			existingSet[user.Id] = true
			total++
		}
		updates := map[string]any{
			"recipient_count": total,
			"updated_at":      now,
		}
		if total > 0 && lockedBatch.RetryStatus == model.AdtySiteCloseMailRetryNone {
			updates["retry_status"] = model.AdtySiteCloseMailRetryRetryable
		}
		if err := tx.Model(&model.AdtySiteCloseMailBatch{}).Where("id = ?", batch.Id).Updates(updates).Error; err != nil {
			return err
		}
		batch.RecipientCount = int(total)
		if status, ok := updates["retry_status"].(string); ok {
			batch.RetryStatus = status
		}
		return nil
	})
}

func refreshAdtySiteCloseMailBatchCounts(batchId int64, now int64) error {
	var total, success, failed, incomplete int64
	if err := model.DB.Model(&model.AdtySiteCloseMailRecipient{}).Where("batch_id = ?", batchId).Count(&total).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtySiteCloseMailRecipient{}).Where("batch_id = ? AND status = ?", batchId, model.AdtySiteCloseMailSuccess).Count(&success).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtySiteCloseMailRecipient{}).Where("batch_id = ? AND status = ?", batchId, model.AdtySiteCloseMailFailed).Count(&failed).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtySiteCloseMailRecipient{}).Where("batch_id = ? AND status <> ?", batchId, model.AdtySiteCloseMailSuccess).Count(&incomplete).Error; err != nil {
		return err
	}
	retryStatus := model.AdtySiteCloseMailRetryComplete
	if total == 0 {
		retryStatus = model.AdtySiteCloseMailRetryNone
	} else if failed > 0 || incomplete > 0 || success < total {
		retryStatus = model.AdtySiteCloseMailRetryRetryable
	}
	return model.DB.Model(&model.AdtySiteCloseMailBatch{}).Where("id = ? AND retry_status <> ?", batchId, "superseded").Updates(map[string]any{
		"recipient_count": total,
		"success_count":   success,
		"fail_count":      failed,
		"sent_at":         now,
		"retry_status":    retryStatus,
		"updated_at":      now,
	}).Error
}

func adtyCloseMigrationSupportContact(site *model.AdtySite) string {
	if contact := strings.TrimSpace(AdtyBrandFor(site).SupportContact); contact != "" {
		return contact
	}
	if contact := strings.TrimSpace(adty_setting.GetSiteSetting().SupportEmail); contact != "" {
		return contact
	}
	return ""
}

func renderAdtySiteCloseMigrationMail(site *model.AdtySite, recipient *model.AdtySiteCloseMailRecipient) (subject, body string) {
	support := adtyCloseMigrationSupportContact(site)
	if support == "" {
		support = "the main site support channel"
	}
	name := AdtyBrandFor(site).Name
	subject = name + " 即将关闭，请登录主站 / Site closure and main-site sign-in"
	intro := name + " is closing."
	if when := adtyMailWhen(site.CloseExecuteAt); when != "" {
		intro = name + " will close on " + when + "."
	}
	paragraphs := []string{
		"您的账号将迁入主站。请使用原用户名 " + recipient.Username + " 登录主站并完成验证。",
		"您的订单和余额仍归原账号。分站 API Key 将被撤销，请在主站重新创建。客服联系方式：" + support,
		"Your account will move to the main site only. It cannot be transferred to another site.",
		"Sign in on the main site with your unique username: " + recipient.Username + ". Use that username to select your account, then verify your password and complete any required verification.",
		"Your orders and balance stay with this account. They will not be merged with another account that uses the same email address.",
		"Your API keys from the closing site will be revoked at migration. Your historical records will be kept; create new API keys on the main site.",
	}
	if tpl, customized, err := GetAdtyNoticeTemplate("site_close_migration"); err == nil && customized && tpl != nil {
		vars := map[string]string{
			"site_name": name,
			"username":  recipient.Username,
			"support":   support,
		}
		zhTitle := strings.TrimSpace(applyAdtyNoticeVars(tpl.TitleZh, vars, name))
		enTitle := strings.TrimSpace(applyAdtyNoticeVars(tpl.TitleEn, vars, name))
		zhBody := strings.TrimSpace(applyAdtyNoticeVars(tpl.ContentZh, vars, name))
		enBody := strings.TrimSpace(applyAdtyNoticeVars(tpl.ContentEn, vars, name))
		if zhTitle != "" && enTitle != "" {
			subject = zhTitle + " / " + enTitle
		} else if zhTitle != "" {
			subject = zhTitle
		} else if enTitle != "" {
			subject = enTitle
		}
		customLead := make([]string, 0, 2)
		if zhBody != "" {
			customLead = append(customLead, zhBody)
		}
		if enBody != "" {
			customLead = append(customLead, enBody)
		}
		if len(customLead) > 0 {
			paragraphs = append(customLead, paragraphs...)
		}
	}
	return subject, AdtyRenderMail(site, AdtyMailMessage{
		Title: subject, Intro: "分站关闭时间 / Site closure: " + adtyMailWhen(site.CloseExecuteAt) + ". " + intro,
		Paragraphs:  paragraphs,
		ActionLabel: "登录主站 / Sign in on the main site", ActionURL: AdtySiteBaseURL(nil),
		Footnote: "For support, contact: " + support,
	})
}
