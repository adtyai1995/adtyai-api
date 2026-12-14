package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"gorm.io/gorm"
)

func SetAdtyTicketStatusWithKey(userId int, ticketId int64, status, priority string, assigneeId int, key string, closureID int64, workspace ...string) error {
	if assigneeId < 0 || len(workspace) > 1 {
		return ErrAdtyTicketInvalid
	}
	status = strings.TrimSpace(status)
	var err error
	requestedScope := ""
	if len(workspace) == 1 {
		requestedScope = workspace[0]
	}
	var statusAudit map[string]any
	var statusBefore map[string]any
	var statusAuditEntry *model.AuditLog
	var committedAudits []model.AuditLog
	errRetryAssigneeLock := errors.New("retry ticket assignee staff lock")
	reopenAssigneeHint := 0
	for attempt := 0; attempt < 2; attempt++ {
		statusAudit = nil
		statusBefore = nil
		statusAuditEntry = nil
		committedAudits = nil
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			// R12-036: On reopen without explicit assigneeId, pre-read ticket.AssigneeId
			// and lock its AdtySiteStaff membership before locking AdtyTicket so concurrent
			// MutateAdtyStaff (AdtySiteStaff -> AdtyTicket) cannot race a deactivated staff
			// member into an in_progress reopened ticket.
			preReadAssigneeID := reopenAssigneeHint
			if status == "reopen" && assigneeId == 0 && preReadAssigneeID == 0 {
				var preTicket model.AdtyTicket
				if err := tx.Select("assignee_id").Where("id = ?", ticketId).Limit(1).Find(&preTicket).Error; err != nil {
					return err
				}
				preReadAssigneeID = preTicket.AssigneeId
			}
			staffUserIDs := make([]int, 0, 3)
			if (requestedScope == "staff" || len(workspace) == 0) && userId > 0 {
				staffUserIDs = append(staffUserIDs, userId)
			}
			if assigneeId > 0 && (len(workspace) == 0 || requestedScope == "platform" || requestedScope == "platform_main" || requestedScope == "owner" || requestedScope == "staff") {
				staffUserIDs = append(staffUserIDs, assigneeId)
			}
			if preReadAssigneeID > 0 {
				staffUserIDs = append(staffUserIDs, preReadAssigneeID)
			}
			if len(staffUserIDs) > 0 {
				slices.Sort(staffUserIDs)
				staffUserIDs = slices.Compact(staffUserIDs)
				var memberships []model.AdtySiteStaff
				if err := model.AdtyLockForUpdate(tx).Select("id").Where("user_id IN ?", staffUserIDs).Order("id ASC").Find(&memberships).Error; err != nil {
					return err
				}
			}
			actor, err := loadAdtyTicketWorkspace(tx, userId, workspace...)
			if err != nil {
				return err
			}
			// R6-P2-06: Lock target assignee User rows after AdtySiteStaff and before AdtyTicket
			// (canonical order AdtySiteStaff -> User -> AdtyTicket) so concurrent disable/demote/revoke
			// of a platform admin or site owner cannot race into an assigned or reopened active ticket.
			assigneeLockUserIDs := make([]int, 0, 2)
			if assigneeId > 0 && actor.isHandling() {
				assigneeLockUserIDs = append(assigneeLockUserIDs, assigneeId)
			}
			if preReadAssigneeID > 0 {
				assigneeLockUserIDs = append(assigneeLockUserIDs, preReadAssigneeID)
			}
			if len(assigneeLockUserIDs) > 0 {
				slices.Sort(assigneeLockUserIDs)
				assigneeLockUserIDs = slices.Compact(assigneeLockUserIDs)
				var lockedUsers []model.User
				if err := model.AdtyLockForUpdate(tx).Select("id").Where("id IN ?", assigneeLockUserIDs).Order("id ASC").Find(&lockedUsers).Error; err != nil {
					return err
				}
			}
			var ticket model.AdtyTicket
			if err := scopedAdtyTickets(model.AdtyLockForUpdate(tx), actor).First(&ticket, ticketId).Error; err != nil {
				return err
			}
			if status == "reopen" && assigneeId == 0 && ticket.AssigneeId > 0 && (!slices.Contains(staffUserIDs, ticket.AssigneeId) || !slices.Contains(assigneeLockUserIDs, ticket.AssigneeId)) {
				reopenAssigneeHint = ticket.AssigneeId
				return errRetryAssigneeLock
			}
			var operationKey *string
			if status == "reopen" && key != "" {
				if !isAdtyTicketCustomerController(actor, ticket) && !actor.isHandling() {
					return ErrAdtyTicketForbidden
				}
				digest := sha256.Sum256([]byte(strconv.FormatInt(ticket.Id, 10) + ":" + strconv.Itoa(userId) + ":reopen:" + key))
				encoded := hex.EncodeToString(digest[:])
				operationKey = &encoded
				var existing model.AdtyTicketMessage
				found := tx.Where("message_type = ? AND operation_key = ?", model.AdtyTicketMsgTypeSystemEvent, encoded).Limit(1).Find(&existing)
				if found.Error != nil || found.RowsAffected > 0 {
					return found.Error
				}
				var last model.AdtyTicketMessage
				if err := tx.Where("ticket_id = ? AND message_type = ? AND action = 'status' AND detail IN ?", ticket.Id, model.AdtyTicketMsgTypeSystemEvent, []string{model.AdtyTicketClosed, model.AdtyTicketResolved}).Order("id DESC").Limit(1).Find(&last).Error; err != nil {
					return err
				}
				if last.Id != closureID || (ticket.Status != model.AdtyTicketClosed && ticket.Status != model.AdtyTicketResolved) {
					return ErrAdtyTicketInvalid
				}
			}
			releaseAudit, err := releaseInvalidTicketAssigneeTx(tx, &ticket, userId)
			if err != nil {
				return err
			}
			if releaseAudit != nil {
				committedAudits = append(committedAudits, *releaseAudit)
			}
			current := model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
			nextAssignee := ticket.AssigneeId
			if assigneeId > 0 {
				if !actor.isHandling() {
					return ErrAdtyTicketForbidden
				}
				eligible, err := adtyTicketAssigneesTx(tx, ticket, actor.Scope == "platform" || actor.Scope == "platform_main", assigneeId)
				if err != nil {
					return err
				}
				if len(eligible) == 0 {
					return ErrAdtyTicketInvalid
				}
				nextAssignee = assigneeId
			}
			nextPriority := ticket.Priority
			if priority != "" {
				if !actor.isHandling() {
					return ErrAdtyTicketForbidden
				}
				if current == model.AdtyTicketResolved || current == model.AdtyTicketClosed {
					return ErrAdtyTicketTerminalPriority
				}
				switch priority {
				case model.AdtyTicketPriorityNormal, model.AdtyTicketPriorityHigh, model.AdtyTicketPriorityUrgent:
					nextPriority = priority
				default:
					return ErrAdtyTicketInvalid
				}
			}
			action := "status"
			next, err := nextAdtyTicketStatus(tx, actor, ticket, current, status, nextAssignee)
			if err != nil {
				return err
			}
			if next == "reopen_idempotent" {
				return nil
			}
			if strings.HasPrefix(next, "reopen:") {
				action = "reopen"
				next = strings.TrimPrefix(next, "reopen:")
			}
			if nextPriority != ticket.Priority && (next == model.AdtyTicketResolved || next == model.AdtyTicketClosed) {
				return ErrAdtyTicketTerminalPriority
			}
			if next == model.AdtyTicketInProgress && nextAssignee <= 0 {
				return ErrAdtyTicketInvalid
			}
			if (next == model.AdtyTicketNew || next == model.AdtyTicketPendingAssignment) && nextAssignee > 0 {
				return ErrAdtyTicketInvalid
			}
			if next == current && nextAssignee == ticket.AssigneeId && nextPriority == ticket.Priority {
				return nil
			}
			updates := map[string]any{"status": next}
			if nextPriority != ticket.Priority {
				updates["priority"] = nextPriority
			}
			if nextAssignee != ticket.AssigneeId {
				updates["assignee_id"] = nextAssignee
			}
			statusBefore = map[string]any{
				"ticket_id": ticket.Id, "status": current, "priority": ticket.Priority, "assignee_id": ticket.AssigneeId,
				"site_id": ticket.SiteId, "user_id": ticket.UserId,
			}
			statusAudit = map[string]any{
				"ticket_id": ticket.Id, "status": next, "priority": nextPriority, "assignee_id": nextAssignee,
				"site_id": ticket.SiteId, "user_id": ticket.UserId, "event": action,
			}
			if err := tx.Model(&model.AdtyTicket{}).Where("id = ?", ticket.Id).Updates(updates).Error; err != nil {
				return err
			}
			if nextAssignee != ticket.AssigneeId {
				assignment := "assign"
				if ticket.AssigneeId > 0 {
					assignment = "transfer"
				}
				change := strconv.Itoa(ticket.AssigneeId) + " → " + strconv.Itoa(nextAssignee)
				if err := model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actor.User.Id, Action: assignment, Detail: change}); err != nil {
					return err
				}
			}
			eventAction := action
			eventDetail := next
			if action != "reopen" {
				if next == current && nextAssignee != ticket.AssigneeId {
					eventAction = "status"
					eventDetail = next
				} else if next == current && nextPriority != ticket.Priority {
					eventAction = "priority"
					eventDetail = nextPriority
				}
			}
			eventRow := model.AdtyTicketEvent{OperationKey: operationKey, ClosureEventId: closureID, TicketId: ticket.Id, ActorId: actor.User.Id, Action: eventAction, Detail: eventDetail}
			if err := model.CreateAdtyTicketEventTx(tx, &eventRow); err != nil {
				return err
			}
			if err := emitAdtyTicketStatusNoticesTx(tx, ticket, eventRow, actor.User.Id, next, nextAssignee); err != nil {
				return err
			}
			var auditErr error
			statusAuditEntry, auditErr = appendAdtyOfficialAuditTx(tx, userId, ticket.SiteId, "ticket", strconv.FormatInt(ticketId, 10), "adty.ticket.status", "", "",
				statusBefore, statusAudit, model.AuditResultSuccess)
			if auditErr != nil {
				return auditErr
			}
			if statusAuditEntry != nil {
				committedAudits = append(committedAudits, *statusAuditEntry)
			}
			return nil
		})
		if !errors.Is(err, errRetryAssigneeLock) {
			break
		}
	}
	if errors.Is(err, errRetryAssigneeLock) {
		return ErrAdtyTicketInvalid
	}
	if err == nil {
		if len(committedAudits) > 0 {
			DeliverAdtyCommittedAudits(committedAudits)
		}
		if statusAudit != nil && statusAuditEntry == nil {
			siteID := 0
			if value, ok := statusAudit["site_id"].(int); ok {
				siteID = value
			}
			writeAdtyOfficialAudit(userId, siteID, "ticket", strconv.FormatInt(ticketId, 10), "adty.ticket.status", "", "",
				statusBefore, statusAudit, model.AuditResultSuccess)
		}
	}
	return err
}

func nextAdtyTicketStatus(tx *gorm.DB, actor adtyTicketActor, ticket model.AdtyTicket, current, requested string, nextAssignee int) (string, error) {
	landing := reopenAdtyTicketLanding(nextAssignee)
	switch requested {
	case "resolve":
		if !isAdtyTicketCustomerController(actor, ticket) && !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		if current == model.AdtyTicketClosed {
			return "", ErrAdtyTicketInvalid
		}
		return model.AdtyTicketResolved, nil
	case "reopen":
		if !isAdtyTicketCustomerController(actor, ticket) && !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		if current == model.AdtyTicketResolved || current == model.AdtyTicketClosed {
			allowed, err := canReopenAdtySupportTicket(tx, ticket, time.Now())
			if err != nil {
				return "", err
			}
			if !allowed {
				return "", ErrAdtyTicketInvalid
			}
			return "reopen:" + landing, nil
		}
		if idempotentAdtyTicketReopen(tx, ticket, current, ticket.AssigneeId) {
			return "reopen_idempotent", nil
		}
		return "", ErrAdtyTicketInvalid
	case "close":
		if !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		return model.AdtyTicketClosed, nil
	case model.AdtyTicketWaitingUser, model.AdtyTicketWaitingInternal:
		if !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		if !canMoveAdtyTicketToWaiting(current) {
			return "", ErrAdtyTicketInvalid
		}
		return requested, nil
	case model.AdtyTicketInProgress:
		if !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		if !canAssignAdtyTicket(current) {
			return "", ErrAdtyTicketInvalid
		}
		return model.AdtyTicketInProgress, nil
	case model.AdtyTicketPendingAssignment:
		if !actor.isHandling() {
			return "", ErrAdtyTicketForbidden
		}
		if nextAssignee > 0 {
			return "", ErrAdtyTicketInvalid
		}
		if current != model.AdtyTicketNew && current != model.AdtyTicketPendingAssignment {
			return "", ErrAdtyTicketInvalid
		}
		return model.AdtyTicketPendingAssignment, nil
	case "":
		if nextAssignee != ticket.AssigneeId {
			if !canAssignAdtyTicket(current) {
				return "", ErrAdtyTicketInvalid
			}
			return model.AdtyTicketInProgress, nil
		}
		return current, nil
	default:
		return "", ErrAdtyTicketInvalid
	}
}

func canAssignAdtyTicket(current string) bool {
	switch current {
	case model.AdtyTicketNew, model.AdtyTicketPendingAssignment, model.AdtyTicketInProgress, model.AdtyTicketWaitingUser, model.AdtyTicketWaitingInternal:
		return true
	default:
		return false
	}
}

func canMoveAdtyTicketToWaiting(current string) bool {
	switch current {
	case model.AdtyTicketInProgress, model.AdtyTicketWaitingUser, model.AdtyTicketWaitingInternal:
		return true
	default:
		return false
	}
}

func reopenAdtyTicketLanding(assigneeId int) string {
	if assigneeId > 0 {
		return model.AdtyTicketInProgress
	}
	return model.AdtyTicketPendingAssignment
}

func idempotentAdtyTicketReopen(tx *gorm.DB, ticket model.AdtyTicket, current string, assigneeId int) bool {
	if current != reopenAdtyTicketLanding(assigneeId) {
		return false
	}
	var event model.AdtyTicketMessage
	lookup := tx.Where("ticket_id = ? AND message_type = ? AND action IN ?", ticket.Id, model.AdtyTicketMsgTypeSystemEvent, []string{"reopen", "status"}).Order("id DESC").Limit(1).Find(&event)
	return lookup.Error == nil && lookup.RowsAffected > 0 && event.Action == "reopen"
}

func releaseTicketAssigneeTx(tx *gorm.DB, ticket *model.AdtyTicket, actorID int) error {
	previous := ticket.AssigneeId
	now := time.Now().Unix()
	ticket.AssigneeId = 0
	if canAssignAdtyTicket(model.NormalizeAdtyTicketStatus(ticket.Status, previous)) {
		ticket.Status = model.AdtyTicketPendingAssignment
	}
	ticket.UpdatedAt = now
	if err := tx.Model(ticket).UpdateColumns(map[string]any{"assignee_id": 0, "status": ticket.Status, "updated_at": now}).Error; err != nil {
		return err
	}
	return model.CreateAdtyTicketEventTx(tx, &model.AdtyTicketEvent{TicketId: ticket.Id, ActorId: actorID, Action: "transfer", Detail: strconv.Itoa(previous) + " → 0"})
}

func releaseInvalidTicketAssigneeTx(tx *gorm.DB, ticket *model.AdtyTicket, actorID int) (*model.AuditLog, error) {
	if ticket == nil || ticket.AssigneeId == 0 {
		return nil, nil
	}
	eligible, err := adtyTicketAssigneesTx(tx, *ticket, true, ticket.AssigneeId)
	if err != nil || len(eligible) > 0 {
		return nil, err
	}
	previousStatus := model.NormalizeAdtyTicketStatus(ticket.Status, ticket.AssigneeId)
	previousAssignee := ticket.AssigneeId
	if err := releaseTicketAssigneeTx(tx, ticket, actorID); err != nil {
		return nil, err
	}
	beforeSnap := map[string]any{
		"ticket_id":   ticket.Id,
		"status":      previousStatus,
		"priority":    ticket.Priority,
		"assignee_id": previousAssignee,
		"site_id":     ticket.SiteId,
		"user_id":     ticket.UserId,
	}
	afterSnap := map[string]any{
		"ticket_id":   ticket.Id,
		"status":      ticket.Status,
		"priority":    ticket.Priority,
		"assignee_id": ticket.AssigneeId,
		"site_id":     ticket.SiteId,
		"user_id":     ticket.UserId,
		"event":       "transfer",
	}
	return appendAdtyOfficialAuditTx(tx, actorID, ticket.SiteId, "ticket", strconv.FormatInt(ticket.Id, 10), "adty.ticket.status", "invalid_assignee_released", "", beforeSnap, afterSnap, model.AuditResultSuccess)
}

func releaseStaffTicketsWithAuditsTx(tx *gorm.DB, staff *model.AdtySiteStaff, actorID int, reason string) ([]model.AuditLog, error) {
	if tx == nil || staff == nil || staff.UserId <= 0 {
		return nil, nil
	}
	hasTicketTable, err := model.AdtyTableExists(tx, &model.AdtyTicket{})
	if err != nil {
		return nil, err
	}
	if !hasTicketTable {
		return nil, nil
	}
	var tickets []model.AdtyTicket
	if err := model.AdtyLockForUpdate(tx).Where("assignee_id=? AND COALESCE(handling_site_id,site_id)=? AND status NOT IN ?", staff.UserId, staff.SiteId, []string{model.AdtyTicketClosed, model.AdtyTicketResolved}).Order("id").Find(&tickets).Error; err != nil {
		return nil, err
	}
	if len(tickets) == 0 {
		return nil, nil
	}
	reason = strings.TrimSpace(reason)
	audits := make([]model.AuditLog, 0, len(tickets))
	for i := range tickets {
		previousStatus := tickets[i].Status
		previousAssignee := tickets[i].AssigneeId
		if err := releaseTicketAssigneeTx(tx, &tickets[i], actorID); err != nil {
			return audits, err
		}
		beforeSnap := map[string]any{
			"ticket_id":   tickets[i].Id,
			"status":      previousStatus,
			"assignee_id": previousAssignee,
			"site_id":     tickets[i].SiteId,
		}
		afterSnap := map[string]any{
			"ticket_id":   tickets[i].Id,
			"status":      tickets[i].Status,
			"assignee_id": 0,
			"site_id":     tickets[i].SiteId,
			"event":       "transfer",
		}
		auditEntry, err := appendAdtyOfficialAuditTx(tx, actorID, tickets[i].SiteId, "ticket", strconv.FormatInt(tickets[i].Id, 10), "adty.ticket.status", reason, "", beforeSnap, afterSnap, model.AuditResultSuccess)
		if err != nil {
			return audits, err
		}
		if auditEntry != nil {
			audits = append(audits, *auditEntry)
		}
	}
	return audits, nil
}

// ReleaseAssigneeOpenTicketsWithAuditsTx releases all open (non-resolved,
// non-closed) tickets currently assigned to assigneeID and returns the
// recorded official audit logs so callers can deliver them immediately after
// the enclosing transaction commits.
func ReleaseAssigneeOpenTicketsWithAuditsTx(tx *gorm.DB, assigneeID int, actorID int, reason string) (int64, []model.AuditLog, error) {
	return releaseAssigneeOpenTicketsByScopeTx(tx, assigneeID, actorID, reason, false)
}

// ReleaseAssigneeSubsiteOpenTicketsWithAuditsTx releases open subsite-handled
// tickets assigned to assigneeID and returns the recorded official audit logs
// for immediate post-commit delivery.
func ReleaseAssigneeSubsiteOpenTicketsWithAuditsTx(tx *gorm.DB, assigneeID int, actorID int, reason string) (int64, []model.AuditLog, error) {
	return releaseAssigneeOpenTicketsByScopeTx(tx, assigneeID, actorID, reason, true)
}

// PreLockSiteOwnerStaffForDisableTx locks all AdtySiteStaff rows associated with
// targetUserID (either as staff or as site owner) in deterministic id ASC order
// before User / AdtyTicket locks are acquired, and returns the deduplicated
// staff user IDs owned by targetUserID (excluding targetUserID itself).
func PreLockSiteOwnerStaffForDisableTx(tx *gorm.DB, targetUserID int) ([]int, error) {
	if tx == nil || targetUserID <= 0 {
		return nil, nil
	}
	hasStaffTable, err := model.AdtyTableExists(tx, &model.AdtySiteStaff{})
	if err != nil {
		return nil, err
	}
	if !hasStaffTable {
		return nil, nil
	}
	var rows []model.AdtySiteStaff
	if err := model.AdtyLockForUpdate(tx).
		Select("id", "user_id", "owner_user_id").
		Where("user_id = ? OR owner_user_id = ?", targetUserID, targetUserID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	seen := make(map[int]struct{}, len(rows))
	staffUserIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.OwnerUserId != targetUserID || row.UserId <= 0 || row.UserId == targetUserID {
			continue
		}
		if _, exists := seen[row.UserId]; exists {
			continue
		}
		seen[row.UserId] = struct{}{}
		staffUserIDs = append(staffUserIDs, row.UserId)
	}
	return staffUserIDs, nil
}

// ReleaseAssigneesOpenTicketsWithAuditsTx locks all open tickets assigned to
// ownerUserID and staffUserIDs in a single id ASC pass, releases each ticket,
// and returns the recorded official audit logs for post-commit delivery.
func ReleaseAssigneesOpenTicketsWithAuditsTx(tx *gorm.DB, ownerUserID int, staffUserIDs []int, actorID int, ownerReason, staffReason string) ([]model.AuditLog, error) {
	if tx == nil {
		return nil, nil
	}
	seen := make(map[int]struct{}, len(staffUserIDs)+1)
	assigneeIDs := make([]int, 0, len(staffUserIDs)+1)
	if ownerUserID > 0 {
		seen[ownerUserID] = struct{}{}
		assigneeIDs = append(assigneeIDs, ownerUserID)
	}
	for _, id := range staffUserIDs {
		if id <= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		assigneeIDs = append(assigneeIDs, id)
	}
	if len(assigneeIDs) == 0 {
		return nil, nil
	}
	hasTicketTable, err := model.AdtyTableExists(tx, &model.AdtyTicket{})
	if err != nil {
		return nil, err
	}
	if !hasTicketTable {
		return nil, nil
	}
	slices.Sort(assigneeIDs)
	var tickets []model.AdtyTicket
	if err := model.AdtyLockForUpdate(tx).
		Where("assignee_id IN ? AND status NOT IN ?", assigneeIDs, []string{model.AdtyTicketClosed, model.AdtyTicketResolved}).
		Order("id ASC").
		Find(&tickets).Error; err != nil {
		return nil, err
	}
	if len(tickets) == 0 {
		return nil, nil
	}
	ownerReason = strings.TrimSpace(ownerReason)
	staffReason = strings.TrimSpace(staffReason)
	audits := make([]model.AuditLog, 0, len(tickets))
	for i := range tickets {
		previousStatus := tickets[i].Status
		previousAssignee := tickets[i].AssigneeId
		if err := releaseTicketAssigneeTx(tx, &tickets[i], actorID); err != nil {
			return audits, err
		}
		reason := staffReason
		if ownerUserID > 0 && previousAssignee == ownerUserID {
			reason = ownerReason
		}
		auditEntry, err := appendAdtyOfficialAuditTx(tx, actorID, tickets[i].SiteId, "ticket", strconv.FormatInt(tickets[i].Id, 10), "adty.ticket.status", reason, "",
			map[string]any{
				"ticket_id":   tickets[i].Id,
				"status":      previousStatus,
				"assignee_id": previousAssignee,
				"site_id":     tickets[i].SiteId,
			},
			map[string]any{
				"ticket_id":   tickets[i].Id,
				"status":      tickets[i].Status,
				"assignee_id": 0,
				"site_id":     tickets[i].SiteId,
				"event":       "transfer",
			},
			model.AuditResultSuccess)
		if err != nil {
			return audits, err
		}
		if auditEntry != nil {
			audits = append(audits, *auditEntry)
		}
	}
	return audits, nil
}

func releaseAssigneeOpenTicketsByScopeTx(tx *gorm.DB, assigneeID int, actorID int, reason string, subsiteOnly bool) (int64, []model.AuditLog, error) {
	if tx == nil || assigneeID <= 0 {
		return 0, nil, nil
	}
	hasTicketTable, err := model.AdtyTableExists(tx, &model.AdtyTicket{})
	if err != nil {
		return 0, nil, err
	}
	if !hasTicketTable {
		return 0, nil, nil
	}
	query := model.AdtyLockForUpdate(tx).
		Where("assignee_id = ? AND status NOT IN ?", assigneeID, []string{model.AdtyTicketClosed, model.AdtyTicketResolved})
	if subsiteOnly {
		query = query.Where("COALESCE(handling_site_id, site_id) > 0")
	}
	var tickets []model.AdtyTicket
	if err := query.Order("id ASC").Find(&tickets).Error; err != nil {
		return 0, nil, err
	}
	if len(tickets) == 0 {
		return 0, nil, nil
	}
	reason = strings.TrimSpace(reason)
	audits := make([]model.AuditLog, 0, len(tickets))
	for i := range tickets {
		previousStatus := tickets[i].Status
		previousAssignee := tickets[i].AssigneeId
		if err := releaseTicketAssigneeTx(tx, &tickets[i], actorID); err != nil {
			return int64(i), audits, err
		}
		auditEntry, err := appendAdtyOfficialAuditTx(tx, actorID, tickets[i].SiteId, "ticket", strconv.FormatInt(tickets[i].Id, 10), "adty.ticket.status", reason, "",
			map[string]any{
				"ticket_id":   tickets[i].Id,
				"status":      previousStatus,
				"assignee_id": previousAssignee,
				"site_id":     tickets[i].SiteId,
			},
			map[string]any{
				"ticket_id":   tickets[i].Id,
				"status":      tickets[i].Status,
				"assignee_id": 0,
				"site_id":     tickets[i].SiteId,
				"event":       "transfer",
			},
			model.AuditResultSuccess)
		if err != nil {
			return int64(i), audits, err
		}
		if auditEntry != nil {
			audits = append(audits, *auditEntry)
		}
	}
	return int64(len(tickets)), audits, nil
}

// Candidate names are restricted to the handling workspace. The mutation uses
// the same candidate query with an explicit ID, so grants are rechecked on transfer.
func adtyTicketAssigneesTx(tx *gorm.DB, ticket model.AdtyTicket, includePlatform bool, id int) ([]AdtyTicketAssignee, error) {
	userQuery := tx.Model(&model.User{}).Select("id, username, display_name, role, site_id, staff_site_id").Where("status = ?", common.UserStatusEnabled)
	if id > 0 {
		userQuery = userQuery.Where("id = ?", id)
	}
	var staff []model.AdtySiteStaff
	var ownerID int
	if ticket.HandlingSite() > 0 {
		var site model.AdtySite
		if err := tx.Where("id = ? AND status IN ?", ticket.HandlingSite(), []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Limit(1).Find(&site).Error; err != nil {
			return nil, err
		}
		if site.Id > 0 && site.OwnerUserId > 0 {
			var owner model.User
			ownerRes := tx.Select("id", "status", "staff_site_id").Where("id = ?", site.OwnerUserId).Limit(1).Find(&owner)
			if ownerRes.Error != nil {
				return nil, ownerRes.Error
			}
			if ownerRes.RowsAffected == 1 && owner.Status == common.UserStatusEnabled && owner.StaffSiteId == 0 {
				ownerID = site.OwnerUserId
				q := tx.Where("site_id = ? AND owner_user_id = ? AND status = ?", ticket.HandlingSite(), ownerID, "enabled")
				if id > 0 {
					q = q.Where("user_id = ?", id)
				}
				if err := q.Find(&staff).Error; err != nil {
					return nil, err
				}
			}
		}
	}
	localIDs := []int{ownerID}
	for _, member := range staff {
		if slices.Contains(AdtyStaffViewOf(member).Permissions, AdtyStaffTicketManage) {
			localIDs = append(localIDs, member.UserId)
		}
	}
	if includePlatform {
		userQuery = userQuery.Where("id IN ? OR (role >= ? AND site_id = 0 AND staff_site_id = 0)", localIDs, common.RoleAdminUser)
	} else {
		userQuery = userQuery.Where("id IN ?", localIDs)
	}
	var users []model.User
	if err := userQuery.Order("username ASC, id ASC").Find(&users).Error; err != nil {
		return nil, err
	}
	var platformCan func(int, int, authz.Permission) bool
	if includePlatform && slices.ContainsFunc(users, func(user model.User) bool { return user.Role == common.RoleAdminUser }) {
		hasPolicyTable, err := model.AdtyTableExists(tx, &model.AuthzPolicy{})
		if err != nil {
			return nil, err
		}
		if hasPolicyTable {
			platformCan, err = authz.PermissionCheckerForResourceInTx(tx, authz.ResourceAdtyTicket)
			if err != nil {
				return nil, err
			}
		}
	}
	result := []AdtyTicketAssignee{}
	for _, user := range users {
		local := ownerID > 0 && (user.Id == ownerID || (user.Role == common.RoleCommonUser && ticket.HandlingSite() > 0 && user.StaffSiteId == ticket.HandlingSite() && user.SiteId == ticket.HandlingSite()))
		platform := includePlatform && user.Role >= common.RoleRootUser
		if platformCan != nil && user.Role == common.RoleAdminUser {
			platform = platformCan(user.Id, user.Role, authz.AdtyTicketManageAll) || (ticket.HandlingSite() == 0 && platformCan(user.Id, user.Role, authz.AdtyTicketManage))
		}
		if !local && !platform {
			continue
		}
		result = append(result, AdtyTicketAssignee{Id: user.Id, Username: user.Username, DisplayName: user.DisplayName})
	}
	return result, nil
}

func loadAdtyTicketActor(userId int) (adtyTicketActor, error) {
	return loadAdtyTicketActorTx(model.DB, userId)
}

func loadAdtyTicketActorTx(tx *gorm.DB, userId int) (adtyTicketActor, error) {
	var actor adtyTicketActor
	if err := tx.First(&actor.User, userId).Error; err != nil {
		return actor, err
	}
	if actor.User.Status != common.UserStatusEnabled {
		return actor, ErrAdtyTicketForbidden
	}
	if actor.User.SiteId == 0 && actor.User.StaffSiteId == 0 && actor.User.Role >= common.RoleAdminUser {
		if actor.User.Role >= common.RoleRootUser {
			actor.PlatformAll, actor.PlatformMain = true, true
		} else {
			hasPolicyTable, err := model.AdtyTableExists(tx, &model.AuthzPolicy{})
			if err != nil {
				return actor, err
			}
			if hasPolicyTable {
				check, err := authz.PermissionCheckerForResourceInTx(tx, authz.ResourceAdtyTicket)
				if err != nil {
					return actor, err
				}
				actor.PlatformAll = check(userId, actor.User.Role, authz.AdtyTicketManageAll)
				actor.PlatformMain = actor.PlatformAll || check(userId, actor.User.Role, authz.AdtyTicketManage)
			}
		}
	}
	hasSiteTable, err := model.AdtyTableExists(tx, &model.AdtySite{})
	if err != nil {
		return actor, err
	}
	hasStaffTable, err := model.AdtyTableExists(tx, &model.AdtySiteStaff{})
	if err != nil {
		return actor, err
	}
	if hasStaffTable {
		var staff model.AdtySiteStaff
		lookup := tx.Where("user_id = ?", userId).Limit(1).Find(&staff)
		if lookup.Error != nil {
			return actor, lookup.Error
		}
		if lookup.RowsAffected > 0 {
			actor.Staff = &staff
			if hasSiteTable && staff.SiteId > 0 && actor.User.StaffSiteId == staff.SiteId && actor.User.SiteId == staff.SiteId && actor.User.Role == common.RoleCommonUser && staff.Status == "enabled" && slices.Contains(AdtyStaffViewOf(staff).Permissions, AdtyStaffTicketManage) {
				var staffSite model.AdtySite
				res := tx.Model(&model.AdtySite{}).Where("id = ? AND owner_user_id = ? AND status IN ?", staff.SiteId, staff.OwnerUserId, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Limit(1).Find(&staffSite)
				if res.Error != nil {
					return actor, res.Error
				}
				if res.RowsAffected == 1 {
					var owner model.User
					ownerRes := tx.Select("id", "status", "staff_site_id").Where("id = ?", staffSite.OwnerUserId).Limit(1).Find(&owner)
					if ownerRes.Error != nil {
						return actor, ownerRes.Error
					}
					actor.StaffTickets = ownerRes.RowsAffected == 1 && owner.Status == common.UserStatusEnabled && owner.StaffSiteId == 0
				}
			}
		}
	}
	if hasSiteTable {
		var site model.AdtySite
		owned := tx.Where("owner_user_id = ? AND status IN ?", userId, []string{model.AdtySiteStatusActive, model.AdtySiteStatusClosing}).Limit(1).Find(&site)
		if owned.Error != nil {
			return actor, owned.Error
		}
		if owned.RowsAffected > 0 {
			actor.OwnerSiteId = site.Id
			actor.OwnerTickets = true
		}
	}
	hasTeamMemberTable, err := model.AdtyTableExists(tx, &model.AdtyTeamMember{})
	if err != nil {
		return actor, err
	}
	hasTeamTable, err := model.AdtyTableExists(tx, &model.AdtyTeam{})
	if err != nil {
		return actor, err
	}
	if hasTeamMemberTable && hasTeamTable {
		var member model.AdtyTeamMember
		team := tx.Where("user_id = ? AND status = ?", userId, model.AdtyTeamMemberActive).Limit(1).Find(&member)
		if team.Error != nil {
			return actor, team.Error
		}
		if team.RowsAffected > 0 {
			var active int64
			if err := tx.Model(&model.AdtyTeam{}).Where("id = ? AND site_id = ? AND status = ?", member.TeamId, actor.User.SiteId, model.AdtyTeamStatusActive).Count(&active).Error; err != nil {
				return actor, err
			}
			if active == 1 {
				actor.TeamId = member.TeamId
				actor.TeamRole = member.Role
			}
		}
	}
	return actor, nil
}

// A PAT may only narrow the workspace available to its actual account.
func AdtyTicketTokenScope(workspace, method string, granted []string) string {
	switch workspace {
	case "platform", "platform_main":
		if AccessTokenScopeGranted(granted, AccessTokenScopeOf(authz.AdtyTicketManageAll)) {
			return workspace
		}
		if AccessTokenScopeGranted(granted, AccessTokenScopeOf(authz.AdtyTicketManage)) {
			return "platform_main"
		}
	case "owner":
		// R3-020: Site-owner ticket workspace requires site_owner_customer PAT scope, not personal wallet scope.
		scope := AccessTokenResourceSiteOwnerCustomer + ":write"
		if method == http.MethodGet {
			scope = AccessTokenResourceSiteOwnerCustomer + ":read"
		}
		if AccessTokenScopeGranted(granted, scope) {
			return workspace
		}
	case "staff":
		// Dedicated staff workspaces require a live browser session.
	default:
		return workspace
	}
	return "denied"
}

func loadAdtyTicketWorkspace(tx *gorm.DB, userId int, requested ...string) (adtyTicketActor, error) {
	if len(requested) > 1 {
		return adtyTicketActor{}, ErrAdtyTicketInvalid
	}
	workspace := ""
	if len(requested) == 1 {
		workspace = requested[0]
	}
	if (workspace == "staff" || len(requested) == 0) && tx != model.DB {
		// A staff grant update locks this row before replacing permissions.
		var membership model.AdtySiteStaff
		if err := model.AdtyLockForUpdate(tx).Select("id").Where("user_id = ?", userId).Order("id ASC").Limit(1).Find(&membership).Error; err != nil {
			return adtyTicketActor{}, err
		}
	}
	actor, err := loadAdtyTicketActorTx(tx, userId)
	if err != nil {
		return actor, err
	}
	// In-process callers predating workspaces use their authorized handling
	// scope. HTTP always supplies a scope, with an empty value meaning personal.
	if len(requested) == 0 {
		switch {
		case actor.PlatformMain:
			workspace = "platform"
		case actor.OwnerTickets:
			workspace = "owner"
		case actor.StaffTickets:
			workspace = "staff"
		case actor.TeamRole == model.AdtyTeamRoleLeader:
			workspace = "participant"
		}
	}
	actor.Scope = workspace
	permitted := false
	switch workspace {
	case "denied":
		return actor, ErrAdtyTicketForbidden
	case "", "personal":
		actor.Scope = "personal"
		permitted = actor.User.StaffSiteId == 0 && actor.Staff == nil
	case "participant":
		permitted = len(requested) == 0 && actor.Staff == nil && actor.TeamId > 0 && actor.TeamRole == model.AdtyTeamRoleLeader
	case "team":
		permitted = actor.Staff == nil && actor.TeamId > 0
	case "platform", "platform_main":
		permitted = actor.PlatformMain
	case "owner":
		permitted = actor.OwnerTickets
	case "staff":
		permitted = actor.StaffTickets
	default:
		return actor, ErrAdtyTicketInvalid
	}
	if !permitted {
		return actor, ErrAdtyTicketForbidden
	}
	return actor, nil
}

func (actor adtyTicketActor) isHandling() bool {
	return actor.Scope == "platform" || actor.Scope == "platform_main" || actor.Scope == "owner" || actor.Scope == "staff"
}

func (actor adtyTicketActor) canManage(ticket model.AdtyTicket) bool {
	return actor.PlatformAll || (actor.PlatformMain && ticket.HandlingSite() == 0) ||
		(actor.OwnerTickets && actor.OwnerSiteId == ticket.HandlingSite()) || (actor.StaffTickets && actor.Staff.SiteId == ticket.HandlingSite())
}

func (actor adtyTicketActor) canRead(ticket model.AdtyTicket) bool {
	if actor.Staff != nil || actor.User.StaffSiteId > 0 {
		return actor.canManage(ticket)
	}
	return actor.canReadOwnTicket(ticket) || actor.canManage(ticket) ||
		((actor.TeamRole == model.AdtyTeamRoleLeader || ticket.TeamShared) && actor.TeamId > 0 && actor.TeamId == ticket.TeamId)
}

func (actor adtyTicketActor) canReadOwnTicket(ticket model.AdtyTicket) bool {
	if actor.OwnerTickets && ticket.Type == adtyTicketTypeComplaint && ticket.HandlingSite() == 0 {
		return false
	}
	return ticket.UserId == actor.User.Id && (!ticket.TeamShared || (actor.TeamId > 0 && actor.TeamId == ticket.TeamId))
}
