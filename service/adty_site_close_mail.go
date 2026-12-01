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

func defaultAdtyDeliverSiteEmail(site *model.AdtySite, subject, receiver, content string) error {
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
		var rawRow model.AdtyOutboxDelivery
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ? AND site_id = ?", id, model.AdtyOutboxChannelSiteCloseRecipient, siteID).First(&rawRow).Error; err != nil {
			return err
		}
		row := rawRow.ToAdtySiteCloseMailRecipient()
		var rawBatch model.AdtyOutboxDelivery
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", row.BatchId, model.AdtyOutboxChannelSiteCloseBatch).First(&rawBatch).Error; err != nil {
			return err
		}
		batch := rawBatch.ToAdtySiteCloseMailBatch()
		if batch.RetryStatus == "superseded" || row.AttemptCount != attempt || (row.Status != "review" && row.Status != model.AdtySiteCloseMailFailed) {
			return common.NewMessage("Refresh and try again")
		}
		nextMeta := rawRow.CloneMeta()
		updates := map[string]any{"status": model.AdtySiteCloseMailSuccess, "last_error": ""}
		if decision == "retry" {
			updates["status"] = model.AdtySiteCloseMailPending
			nextMeta.Data.FirstAttemptAt = 0
			nextMeta.Data.RetryAllowance = max(row.RetryAllowance, row.AttemptCount-adtySiteCloseMailMaxAutoAttempts+1)
			updates["meta"] = nextMeta
		}
		if err := tx.Model(&rawRow).Updates(updates).Error; err != nil {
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
	var rawBatches []model.AdtyOutboxDelivery
	if err := model.DB.Where("channel = ? AND (status = ? OR (sent_at = 0 AND status = ?))",
		model.AdtyOutboxChannelSiteCloseBatch, model.AdtySiteCloseMailRetryRetryable, model.AdtySiteCloseMailRetryNone).
		Order("id").Find(&rawBatches).Error; err != nil {
		return err
	}
	for _, b := range rawBatches {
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
		if err := model.DB.Model(&model.AdtyOutboxDelivery{}).
			Where("channel = ? AND site_id IN ?", model.AdtyOutboxChannelSiteCloseBatch, closingOnlyIDs).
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
	var rawRecipients []model.AdtyOutboxDelivery
	if err := model.DB.Where("channel = ? AND batch_id = ? AND status IN ?", model.AdtyOutboxChannelSiteCloseRecipient, batch.Id, statuses).
		Order("user_id").Find(&rawRecipients).Error; err != nil {
		return err
	}
	for i := range rawRecipients {
		candidate := rawRecipients[i].ToAdtySiteCloseMailRecipient()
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
			var curRaw model.AdtyOutboxDelivery
			if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", claimed.Id, model.AdtyOutboxChannelSiteCloseRecipient).First(&curRaw).Error; err != nil {
				return err
			}
			nextMeta := curRaw.CloneMeta()
			attempts := append([]model.AdtySiteCloseMailAttempt(nil), nextMeta.Data.CloseAttempts...)
			for i := range attempts {
				if attempts[i].Number == claimed.AttemptCount {
					attempts[i].Outcome = nextStatus
					attempts[i].FinishedAt = finishedAt
					attempts[i].ProviderMessageID = messageID
				}
			}
			nextMeta.Data.LeaseUntil = 0
			nextMeta.Data.LastAttemptAt = finishedAt
			nextMeta.Data.CloseAttempts = attempts
			update := tx.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ? AND status = ? AND attempts = ?", claimed.Id, model.AdtyOutboxChannelSiteCloseRecipient, AdtySiteCloseMailSending, claimed.AttemptCount).
				Updates(map[string]any{"status": nextStatus, "last_error": lastError, "updated_at": finishedAt, "meta": nextMeta})
			return update.Error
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
		var rawRow model.AdtyOutboxDelivery
		lookup := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", recipientId, model.AdtyOutboxChannelSiteCloseRecipient).Limit(1).Find(&rawRow)
		if lookup.Error != nil {
			return lookup.Error
		}
		row := rawRow.ToAdtySiteCloseMailRecipient()
		if lookup.RowsAffected == 0 || !slices.Contains(allowedStatuses, row.Status) {
			return nil
		}
		var rawBatch model.AdtyOutboxDelivery
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", row.BatchId, model.AdtyOutboxChannelSiteCloseBatch).First(&rawBatch).Error; err != nil {
			return err
		}
		batch := rawBatch.ToAdtySiteCloseMailBatch()
		if batch.RetryStatus == "superseded" {
			return nil
		}
		provider := "smtp"
		if adtyUsesDefaultDeliverSiteEmail() && adtyIsResendActive() && AdtyResend != nil {
			provider = "resend"
		}
		nextMeta := rawRow.CloneMeta()
		if row.Status == model.AdtySiteCloseMailFailed && row.Provider == "resend" {
			// Older versions classified lost acknowledgements as ordinary failures.
			var prior *model.AdtySiteCloseMailAttempt
			for i := range row.Attempts {
				if row.Attempts[i].Number == row.AttemptCount {
					prior = &row.Attempts[i]
					break
				}
			}
			if prior == nil || prior.Outcome != model.AdtySiteCloseMailFailed {
				nextMeta.Data.LeaseUntil = 0
				return tx.Model(&rawRow).Updates(map[string]any{"status": "review", "last_error": "Delivery outcome unknown. Reconcile with the mail provider.", "meta": nextMeta}).Error
			}
		}
		attempts := append([]model.AdtySiteCloseMailAttempt(nil), row.Attempts...)
		if row.Status == AdtySiteCloseMailSending {
			if row.LeaseUntil > attemptAt || (row.LeaseUntil == 0 && row.LastAttemptAt > attemptAt-600) {
				return nil
			}
			for i := range attempts {
				if attempts[i].Number == row.AttemptCount && attempts[i].Outcome == AdtySiteCloseMailSending {
					attempts[i].Outcome = "review"
				}
			}
			if row.Provider != "resend" || provider != "resend" || row.FirstAttemptAt <= 0 || attemptAt-row.FirstAttemptAt >= 86400 || (maxAttempts > 0 && row.AttemptCount >= maxAttempts+row.RetryAllowance) {
				nextMeta.Data.LeaseUntil = 0
				nextMeta.Data.CloseAttempts = attempts
				return tx.Model(&rawRow).Updates(map[string]any{"status": "review", "last_error": "Delivery outcome unknown. Reconcile with the mail provider.", "meta": nextMeta}).Error
			}
		}
		if maxAttempts > 0 && row.AttemptCount >= maxAttempts+row.RetryAllowance {
			return nil
		}
		if row.FirstAttemptAt == 0 {
			row.FirstAttemptAt = attemptAt
		}
		nextAttempt := row.AttemptCount + 1
		attempts = append(attempts, model.AdtySiteCloseMailAttempt{Id: int64(len(attempts) + 1), RecipientID: row.Id, Number: nextAttempt, Provider: provider, StartedAt: attemptAt, Outcome: AdtySiteCloseMailSending})
		nextMeta.Data.LeaseUntil = attemptAt + 600
		nextMeta.Data.FirstAttemptAt = row.FirstAttemptAt
		nextMeta.Data.Provider = provider
		nextMeta.Data.LastAttemptAt = attemptAt
		nextMeta.Data.CloseAttempts = attempts
		res := tx.Model(&model.AdtyOutboxDelivery{}).
			Where("id = ? AND channel = ? AND status IN ? AND attempts = ?", row.Id, model.AdtyOutboxChannelSiteCloseRecipient, allowedStatuses, row.AttemptCount).
			Updates(map[string]any{
				"status":     AdtySiteCloseMailSending,
				"attempts":   nextAttempt,
				"updated_at": attemptAt,
				"meta":       nextMeta,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		row.Provider = provider
		row.Status = AdtySiteCloseMailSending
		row.AttemptCount = nextAttempt
		row.LastAttemptAt = attemptAt
		row.UpdatedAt = attemptAt
		row.Attempts = model.AdtyJSONSlice[model.AdtySiteCloseMailAttempt](attempts)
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
	var rawBatch model.AdtyOutboxDelivery
	lookup := model.DB.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, siteId).Order("revision DESC").Limit(1).Find(&rawBatch)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 1 {
		b := rawBatch.ToAdtySiteCloseMailBatch()
		return &b, nil
	}
	batch := model.AdtySiteCloseMailBatch{
		SiteId:      siteId,
		Revision:    1,
		RetryStatus: model.AdtySiteCloseMailRetryNone,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	rawBatch = model.FromAdtySiteCloseMailBatch(batch)
	if err := model.DB.Create(&rawBatch).Error; err != nil {
		// A concurrent first send may have inserted the unique site row.
		if err := model.DB.Where("channel = ? AND site_id = ?", model.AdtyOutboxChannelSiteCloseBatch, siteId).Order("revision DESC").First(&rawBatch).Error; err != nil {
			return nil, err
		}
	}
	b := rawBatch.ToAdtySiteCloseMailBatch()
	return &b, nil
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
		var lockedRaw model.AdtyOutboxDelivery
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", batch.Id, model.AdtyOutboxChannelSiteCloseBatch).First(&lockedRaw).Error; err != nil {
			return err
		}
		lockedBatch := lockedRaw.ToAdtySiteCloseMailBatch()
		users, err := collectAdtySiteCloseMailEligibleUsers(tx, siteId)
		if err != nil {
			return err
		}
		var existingUserIDs []int
		if err := tx.Model(&model.AdtyOutboxDelivery{}).
			Where("channel = ? AND batch_id = ?", model.AdtyOutboxChannelSiteCloseRecipient, batch.Id).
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
			row := model.FromAdtySiteCloseMailRecipient(model.AdtySiteCloseMailRecipient{
				BatchId:   batch.Id,
				SiteId:    siteId,
				UserId:    user.Id,
				Username:  user.Username,
				Email:     email,
				Status:    model.AdtySiteCloseMailPending,
				CreatedAt: now,
				UpdatedAt: now,
			})
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
			existingSet[user.Id] = true
			total++
		}
		nextMeta := lockedRaw.CloneMeta()
		nextMeta.Data.RecipientCount = int(total)
		updates := map[string]any{
			"meta":       nextMeta,
			"updated_at": now,
		}
		if total > 0 && lockedBatch.RetryStatus == model.AdtySiteCloseMailRetryNone {
			updates["status"] = model.AdtySiteCloseMailRetryRetryable
		}
		if err := tx.Model(&model.AdtyOutboxDelivery{}).Where("id = ? AND channel = ?", batch.Id, model.AdtyOutboxChannelSiteCloseBatch).Updates(updates).Error; err != nil {
			return err
		}
		batch.RecipientCount = int(total)
		if status, ok := updates["status"].(string); ok {
			batch.RetryStatus = status
		}
		return nil
	})
}

func refreshAdtySiteCloseMailBatchCounts(batchId int64, now int64) error {
	var total, success, failed, incomplete int64
	if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND batch_id = ?", model.AdtyOutboxChannelSiteCloseRecipient, batchId).Count(&total).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND batch_id = ? AND status = ?", model.AdtyOutboxChannelSiteCloseRecipient, batchId, model.AdtySiteCloseMailSuccess).Count(&success).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND batch_id = ? AND status = ?", model.AdtyOutboxChannelSiteCloseRecipient, batchId, model.AdtySiteCloseMailFailed).Count(&failed).Error; err != nil {
		return err
	}
	if err := model.DB.Model(&model.AdtyOutboxDelivery{}).Where("channel = ? AND batch_id = ? AND status <> ?", model.AdtyOutboxChannelSiteCloseRecipient, batchId, model.AdtySiteCloseMailSuccess).Count(&incomplete).Error; err != nil {
		return err
	}
	retryStatus := model.AdtySiteCloseMailRetryComplete
	if total == 0 {
		retryStatus = model.AdtySiteCloseMailRetryNone
	} else if failed > 0 || incomplete > 0 || success < total {
		retryStatus = model.AdtySiteCloseMailRetryRetryable
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		var cur model.AdtyOutboxDelivery
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND channel = ?", batchId, model.AdtyOutboxChannelSiteCloseBatch).First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if cur.Status == "superseded" {
			return nil
		}
		nextMeta := cur.CloneMeta()
		nextMeta.Data.RecipientCount = int(total)
		nextMeta.Data.SuccessCount = int(success)
		nextMeta.Data.FailCount = int(failed)
		return tx.Model(&cur).Updates(map[string]any{
			"meta":       nextMeta,
			"sent_at":    now,
			"status":     retryStatus,
			"updated_at": now,
		}).Error
	})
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
	isClosed := site != nil && site.Status == model.AdtySiteStatusClosed
	var subjectText, intro, introPrefix string
	var paragraphs []string
	if isClosed {
		subjectText = name + " 已关闭，请登录主站 / Site closed — sign in on the main site"
		intro = name + " has closed."
		if when := adtyMailWhen(site.ClosedAt); when != "" {
			intro = name + " closed on " + when + "."
			introPrefix = "分站关闭时间 / Site closed: " + when + ". "
		} else if when := adtyMailWhen(site.CloseExecuteAt); when != "" {
			intro = name + " closed on " + when + "."
			introPrefix = "分站关闭时间 / Site closed: " + when + ". "
		}
		paragraphs = []string{
			"您的账号已迁入主站。请使用原用户名 " + recipient.Username + " 登录主站并完成验证。",
			"您的订单和余额仍归原账号。原分站 API Key 已撤销，请在主站重新创建。客服联系方式：" + support,
			"Your account has been moved to the main site only. It cannot be transferred to another site.",
			"Sign in on the main site with your unique username: " + recipient.Username + ". Use that username to select your account, then verify your password and complete any required verification.",
			"Your orders and balance remain with this account. They have not been merged with another account that uses the same email address.",
			"Your API keys from the closed site have been revoked upon migration. Your historical records are kept; please create new API keys on the main site.",
		}
	} else {
		subjectText = name + " 即将关闭，请登录主站 / Site closure and main-site sign-in"
		intro = name + " is closing."
		if when := adtyMailWhen(site.CloseExecuteAt); when != "" {
			intro = name + " will close on " + when + "."
		}
		introPrefix = "分站关闭时间 / Site closure: " + adtyMailWhen(site.CloseExecuteAt) + ". "
		paragraphs = []string{
			"您的账号将迁入主站。请使用原用户名 " + recipient.Username + " 登录主站并完成验证。",
			"您的订单和余额仍归原账号。分站 API Key 将被撤销，请在主站重新创建。客服联系方式：" + support,
			"Your account will move to the main site only. It cannot be transferred to another site.",
			"Sign in on the main site with your unique username: " + recipient.Username + ". Use that username to select your account, then verify your password and complete any required verification.",
			"Your orders and balance stay with this account. They will not be merged with another account that uses the same email address.",
			"Your API keys from the closing site will be revoked at migration. Your historical records will be kept; create new API keys on the main site.",
		}
	}
	// R2-P2-17: Append dedicated bilingual team-leader migration details when the
	// recipient leads an active/migrated team originally on this site.
	if model.DB != nil && site != nil && recipient != nil && recipient.UserId > 0 {
		if hasTeams, tErr := model.AdtyTableExists(model.DB, &model.AdtyTeam{}); tErr == nil && hasTeams {
			var teamCount int64
			if cErr := model.DB.Model(&model.AdtyTeam{}).
				Where("leader_user_id = ? AND status = ? AND (site_id = ? OR source_site_id = ?)",
					recipient.UserId, model.AdtyTeamStatusActive, site.Id, site.Id).
				Count(&teamCount).Error; cErr == nil && teamCount > 0 {
				if isClosed {
					paragraphs = append(paragraphs,
						"【团队负责人提醒】您负责的团队及团队共享余额已一并迁入主站；团队倍率已重置为 1.0x，原分站团队 API Key 已自动撤销，请登录主站重新生成团队 API Key。",
						"[Team Leader Notice] Your team and its shared balance have been migrated to the main site. The team multiplier has been reset to 1.0x and previous subsite team API keys have been revoked; please issue new team API keys on the main site.",
					)
				} else {
					paragraphs = append(paragraphs,
						"【团队负责人提醒】关站执行时，您负责的团队及团队共享余额将一并迁入主站；届时团队倍率将重置为 1.0x，原分站团队 API Key 将被自动撤销，请提前做好切换准备并在关站后于主站重新生成团队 API Key。",
						"[Team Leader Notice] Upon site closure, your team and its shared balance will migrate to the main site. The team multiplier will be reset to 1.0x and subsite team API keys will be revoked; please plan ahead and issue new team API keys on the main site after migration.",
					)
				}
			}
		}
	}
	subject = subjectText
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
		Title: subject, Intro: introPrefix + intro,
		Paragraphs:  paragraphs,
		ActionLabel: "登录主站 / Sign in on the main site", ActionURL: AdtySiteBaseURL(nil),
		Footnote: "For support, contact: " + support,
	})
}
