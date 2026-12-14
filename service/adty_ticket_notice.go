package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func saveAdtyTicketNoticeTx(tx *gorm.DB, row model.AdtyTicketNotice) error {
	row.EventKey = strings.TrimSpace(row.EventKey)
	if row.UserId <= 0 || row.TicketId <= 0 || row.EventKey == "" {
		return ErrAdtyTicketInvalid
	}
	sum := sha256.Sum256([]byte("ticket-notice:" + row.EventKey + ":" + strconv.Itoa(row.UserId)))
	row.ReadKey = hex.EncodeToString(sum[:])
	var existing model.AdtyNotificationPublication
	lookup := tx.Where("notice_kind = ? AND event_key = ?", model.AdtyNoticeKindTicket, row.EventKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected > 0 {
		return nil
	}
	rec := model.FromAdtyTicketNotice(row)
	return tx.Create(&rec).Error
}

func queueAdtyTicketTelegramNoticeTx(tx *gorm.DB, userId int, purpose, body, eventKey string, createdAt int64) error {
	if !adtyTelegramNetworkEnabled() {
		return nil
	}
	body = strings.TrimSpace(redactAdtySecrets(body))
	eventKey = strings.TrimSpace(eventKey)
	if userId <= 0 || eventKey == "" || body == "" || adtyTextHasSecret(body) {
		return ErrAdtyTelegramInvalid
	}
	body = adtyEnsureTelegramBilingualFallback(body)
	var existing model.AdtyOutboxDelivery
	lookup := tx.Where("channel = ? AND event_key = ?", model.AdtyOutboxChannelTelegram, eventKey).Limit(1).Find(&existing)
	if lookup.Error != nil {
		return lookup.Error
	}
	if lookup.RowsAffected > 0 {
		return nil
	}
	delivery := model.AdtyTelegramDelivery{
		EventKey: eventKey, UserId: userId, Purpose: purpose, Body: body, CreatedAt: createdAt, Status: model.AdtyTelegramDeliverySkip,
	}
	var binding model.AdtyTelegramBinding
	found := tx.Where("user_id = ? AND purpose = ? AND status = ?", userId, purpose, model.AdtyTelegramBindActive).Limit(1).Find(&binding)
	if found.Error != nil {
		return found.Error
	}
	if found.RowsAffected > 0 {
		bot, botFound, err := model.GetEnabledAdtyTelegramBot(tx, purpose)
		if err != nil {
			return err
		}
		if botFound && bot != nil && bot.IdentityHash == binding.BotIdentity {
			delivery.Status = model.AdtyTelegramDeliveryWait
			delivery.BindingId = binding.Id
			delivery.SiteId = binding.SiteId
		}
	}
	rec := model.FromAdtyTelegramDelivery(delivery)
	return tx.Create(&rec).Error
}

func activeTicketContact(tx *gorm.DB, ticket model.AdtyTicket, id int) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	actor, err := loadAdtyTicketActorTx(tx, id)
	if err == ErrAdtyTicketForbidden || err == gorm.ErrRecordNotFound {
		return false, nil
	}
	return err == nil && actor.TeamId == ticket.TeamId && actor.TeamId > 0 && actor.Staff == nil && actor.User.StaffSiteId == 0, err
}

// Both inbox and Telegram rows are recorded with the event, including the
// intended recipient. Retries never infer recipients from a later assignment.
func recordTicketNoticeTx(tx *gorm.DB, ticket model.AdtyTicket, eventID int64, actorID, userID int, purpose, action, key, title, body string) error {
	if userID <= 0 {
		return nil
	}
	if purpose == model.AdtyTelegramPurposeUser && ticket.TeamShared {
		contact := ticket.ContactId
		if contact <= 0 {
			contact = ticket.UserId
		}
		valid, err := activeTicketContact(tx, ticket, contact)
		if err != nil {
			return err
		}
		if !valid {
			var team model.AdtyTeam
			if err := tx.Select("leader_user_id").Where("id=? AND status=?", ticket.TeamId, model.AdtyTeamStatusActive).Limit(1).Find(&team).Error; err != nil {
				return err
			}
			contact = team.LeaderUserId
			valid, err = activeTicketContact(tx, ticket, contact)
			if err != nil || !valid {
				return err
			}
		}
		if contact != ticket.ContactId {
			if err := tx.Model(&ticket).UpdateColumn("contact_id", contact).Error; err != nil {
				return err
			}
		}
		userID = contact
		if action != "create" && userID == actorID {
			return nil
		}
	}
	key += ":to:" + strconv.Itoa(userID)
	createdAt := time.Now().Unix()
	telegramEnabled := adtyTelegramNetworkEnabled()
	if err := saveAdtyTicketNoticeTx(tx, model.AdtyTicketNotice{
		EventKey: key, TicketId: ticket.Id, EventId: eventID, SiteId: ticket.HandlingSite(),
		UserId: userID, ActorId: actorID, Purpose: purpose, Action: action, Title: title, Content: body, CreatedAt: createdAt, TelegramPending: telegramEnabled,
	}); err != nil {
		return err
	}
	if !telegramEnabled {
		return nil
	}
	// A Telegram lookup failure may be retried without rolling back the reply.
	// A savepoint keeps the outer PostgreSQL transaction usable on failure.
	if err := tx.Transaction(func(outbox *gorm.DB) error {
		return queueAdtyTicketTelegramNoticeTx(outbox, userID, purpose, body, key, createdAt)
	}); err != nil {
		return nil
	}
	return tx.Model(&model.AdtyNotificationPublication{}).Where("notice_kind = ? AND event_key = ?", model.AdtyNoticeKindTicket, key).Update("telegram_pending", false).Error
}

func notifyTicketHandlersTx(tx *gorm.DB, ticket model.AdtyTicket, eventID int64, actorID int, action, key, title, body string) error {
	handlers, err := adtyTicketHandlersTx(tx, ticket)
	if err != nil {
		return err
	}
	for _, id := range handlers {
		if id == actorID || id == ticket.UserId {
			continue
		}
		if err := recordTicketNoticeTx(tx, ticket, eventID, actorID, id, model.AdtyTelegramPurposeAdmin, action, key, title, body); err != nil {
			return err
		}
	}
	return nil
}

func emitAdtyTicketCreateNoticesTx(tx *gorm.DB, ticket model.AdtyTicket, eventID int64, actorID int) error {
	id := strconv.FormatInt(ticket.Id, 10)
	key := "ticket:" + id + ":create"
	title := "工单 #" + id + " 已创建 / Ticket #" + id + " created"
	if err := recordTicketNoticeTx(tx, ticket, eventID, actorID, ticket.UserId, model.AdtyTelegramPurposeUser, "create", key, title,
		"工单已创建，可在网站查看。\n\nYour ticket has been created. Open it on the website."); err != nil {
		return err
	}
	return notifyTicketHandlersTx(tx, ticket, eventID, actorID, "create", key, title, "新工单待处理。\n\nA new ticket is waiting for support.")
}

func emitAdtyTicketReplyNoticesTx(tx *gorm.DB, ticket model.AdtyTicket, message model.AdtyTicketMessage, eventID int64, actorID int) error {
	id := strconv.FormatInt(ticket.Id, 10)
	key := "ticket:" + id + ":msg:" + strconv.FormatInt(message.Id, 10)
	title := "工单 #" + id + " 新回复 / Ticket #" + id + " new reply"
	body := "工单收到新回复，可在网站查看。\n\nYour ticket has a new reply. Open it on the website."
	if message.AuthorRole == "customer" {
		return notifyTicketHandlersTx(tx, ticket, eventID, actorID, "reply", key, title, body)
	}
	if ticket.UserId == actorID && !ticket.TeamShared {
		return nil
	}
	return recordTicketNoticeTx(tx, ticket, eventID, actorID, ticket.UserId, model.AdtyTelegramPurposeUser, "reply", key, title, body)
}

func emitAdtyTicketStatusNoticesTx(tx *gorm.DB, ticket model.AdtyTicket, event model.AdtyTicketEvent, actorID int, nextStatus string, nextAssignee int) error {
	ticket.Status, ticket.AssigneeId = nextStatus, nextAssignee
	id := strconv.FormatInt(ticket.Id, 10)
	key := "ticket:" + id + ":event:" + strconv.FormatInt(event.Id, 10)
	title := "工单 #" + id + " 已更新 / Ticket #" + id + " updated"
	body := "工单处理进度已更新，可在网站查看。\n\nThe progress of your ticket has changed. Open it on the website."
	if ticket.UserId != actorID || ticket.TeamShared {
		if err := recordTicketNoticeTx(tx, ticket, event.Id, actorID, ticket.UserId, model.AdtyTelegramPurposeUser, event.Action, key, title, body); err != nil {
			return err
		}
	}
	return notifyTicketHandlersTx(tx, ticket, event.Id, actorID, event.Action, key, title, body)
}

// Retry only the indexed pending notices. Their recipient, purpose, content
// and timestamp were frozen in the original business transaction.
func SyncAdtyTicketEventNotices() (int, error) {
	if model.DB == nil || !adtyTelegramNetworkEnabled() {
		return 0, nil
	}
	var ids []int64
	if err := model.DB.Model(&model.AdtyNotificationPublication{}).Where("notice_kind = ? AND telegram_pending = ?", model.AdtyNoticeKindTicket, true).Order("id").Limit(100).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	recovered := 0
	var firstErr error
	for _, id := range ids {
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			var rawRow model.AdtyNotificationPublication
			found := model.AdtyLockForUpdate(tx).Where("id=? AND notice_kind=? AND telegram_pending=?", id, model.AdtyNoticeKindTicket, true).Limit(1).Find(&rawRow)
			if found.Error != nil || found.RowsAffected == 0 {
				return found.Error
			}
			row := rawRow.ToAdtyTicketNotice()
			if err := queueAdtyTicketTelegramNoticeTx(tx, row.UserId, row.Purpose, row.Content, row.EventKey, row.CreatedAt); err != nil {
				// R2-057: Permanent invalid-parameter errors must clear telegram_pending
				// so one malformed row never head-of-line blocks the entire batch.
				if errors.Is(err, ErrAdtyTelegramInvalid) {
					common.SysError(common.LogText("ticket notice %d skipped permanently: %s", row.Id, err.Error()))
					return tx.Model(&rawRow).Update("telegram_pending", false).Error
				}
				return err
			}
			if err := tx.Model(&rawRow).Update("telegram_pending", false).Error; err != nil {
				return err
			}
			recovered++
			return nil
		})
		if err != nil {
			common.SysError(common.LogText("sync ticket event notice %d failed (continuing batch): %s", id, err.Error()))
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return recovered, firstErr
}

// The site-close transaction freezes recipients while it moves the queue.
// Already-migrated cases keep any subsequent main-site assignment and status.
func transferSiteTicketsToMainTx(tx *gorm.DB, siteID int) error {
	var tickets []model.AdtyTicket
	pending := tx.Where("kind <> ? AND site_id=? AND (handling_site_id IS NULL OR handling_site_id=0)", model.AdtyTicketKindSiteReport, siteID).
		Where("COALESCE(type, '') <> ?", adtyTicketTypeComplaint).
		Where("NOT EXISTS (SELECT 1 FROM adty_ticket_messages e WHERE e.ticket_id=adty_tickets.id AND e.message_type='system_event' AND e.action='site_handoff')")
	if err := model.AdtyLockForUpdate(pending).Order("id").Find(&tickets).Error; err != nil {
		return err
	}
	for _, ticket := range tickets {
		prior := "site=" + strconv.Itoa(ticket.SiteId)
		if ticket.HandlingSiteId == nil {
			prior += " status=" + ticket.Status + " assignee=" + strconv.Itoa(ticket.AssigneeId)
			main := 0
			now := time.Now().Unix()
			ticket.HandlingSiteId, ticket.AssigneeId = &main, 0
			if ticket.Status != model.AdtyTicketClosed && ticket.Status != model.AdtyTicketResolved {
				ticket.Status = model.AdtyTicketPendingAssignment
			}
			ticket.UpdatedAt = now
			if err := tx.Model(&ticket).UpdateColumns(map[string]any{
				"handling_site_id": 0,
				"assignee_id":      0,
				"status":           ticket.Status,
				"updated_at":       now,
			}).Error; err != nil {
				return err
			}
		}
		event := model.AdtyTicketEvent{TicketId: ticket.Id, Action: "site_handoff", Detail: prior}
		if err := model.CreateAdtyTicketEventTx(tx, &event); err != nil {
			return err
		}
		id := strconv.FormatInt(ticket.Id, 10)
		if err := notifyTicketHandlersTx(tx, ticket, event.Id, 0, event.Action, "ticket:"+id+":site_handoff",
			"工单 #"+id+" 已移交 / Ticket #"+id+" transferred", "分站已关闭，工单由主站承接。\n\nThe site has closed. Main-site support now handles this ticket."); err != nil {
			return err
		}
	}
	return nil
}

func backfillClosedSiteTicketHandoffs() error {
	var sites []int
	if err := model.DB.Model(&model.AdtySite{}).Where("status=?", model.AdtySiteStatusClosed).Pluck("id", &sites).Error; err != nil {
		return err
	}
	for _, id := range sites {
		if err := model.DB.Transaction(func(tx *gorm.DB) error {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Select("id").First(&site, id).Error; err != nil {
				return err
			}
			return transferSiteTicketsToMainTx(tx, id)
		}); err != nil {
			return err
		}
	}
	return nil
}

func startAdtyTicketNoticeSyncTask() {
	repaired := false
	runAdtyTickerTaskWithOptions("ticket_notice_sync", 0, time.Minute, true, func(ctx context.Context) {
		if ctx.Err() != nil {
			return
		}
		if !repaired {
			if err := backfillClosedSiteTicketHandoffs(); err != nil {
				common.SysError(common.LogText("ticket handoff retry: %s", err.Error()))
			} else {
				repaired = true
			}
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := SyncAdtyTicketEventNotices(); err != nil && ctx.Err() == nil {
			common.SysError(common.LogText("ticket notice delivery retry: %s", err.Error()))
		}
	})
}

// DeliverAdtyCommittedAudits delivers a batch of committed official audit
// intents immediately after the enclosing database transaction commits.
func DeliverAdtyCommittedAudits(events []model.AuditLog) {
	for _, event := range events {
		if strings.TrimSpace(event.EventId) == "" {
			continue
		}
		deliverAdtyCommittedAudit(event)
	}
}

// An assigned case goes to its active handler. The site owner covers an unassigned
// local case, and authorized main-site handlers share the main-site duty queue.
func adtyTicketHandlersTx(tx *gorm.DB, ticket model.AdtyTicket) ([]int, error) {
	candidates, err := adtyTicketAssigneesTx(tx, ticket, true, 0)
	if err != nil {
		return nil, err
	}
	for _, c := range candidates {
		if c.Id == ticket.AssigneeId {
			return []int{c.Id}, nil
		}
	}
	if ticket.HandlingSite() > 0 {
		var site model.AdtySite
		if err := tx.Where("id = ?", ticket.HandlingSite()).Limit(1).Find(&site).Error; err != nil {
			return nil, err
		}
		for _, c := range candidates {
			if c.Id == site.OwnerUserId {
				return []int{c.Id}, nil
			}
		}
		return nil, nil
	}
	ids := make([]int, 0, len(candidates))
	for _, c := range candidates {
		ids = append(ids, c.Id)
	}
	return ids, nil
}
