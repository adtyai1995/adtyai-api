package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// auditIntentDeadLetterSentinel marks permanently unrecoverable intents (corrupt
	// payload/envelope) so they stop head-of-line blocking valid retries while
	// preserving the audit intent row for operator inspection.
	auditIntentDeadLetterSentinel = -1
	auditIntentMaxBackoffSeconds  = 300
	// auditIntentLeaseSeconds temporarily advances next_attempt_at inside a short
	// FOR UPDATE SKIP LOCKED claim transaction so concurrent workers do not double-
	// claim rows while delivery happens outside the primary DB transaction.
	auditIntentLeaseSeconds int64 = 60
)

// AuditIntent retains committed evidence independently of log-store availability
// and of cancellable/cleanable system-task execution history. Payload is frozen
// before the business transaction commits; delivery only changes receipt fields.
type AuditIntent struct {
	ID                int64  `gorm:"primaryKey"`
	EventID           string `gorm:"type:varchar(64);uniqueIndex"`
	Category          string `gorm:"type:varchar(32);index:idx_audit_intent_retention,priority:1"`
	Version           int
	Payload           string `gorm:"type:text"`
	CreatedAt         int64  `gorm:"type:bigint;index:idx_audit_intent_retention,priority:3"`
	Attempts          int
	NextAttemptAt     int64  `gorm:"type:bigint;index:idx_audit_intent_pending,priority:2"`
	DeliveredAt       int64  `gorm:"type:bigint;index:idx_audit_intent_pending,priority:1;index:idx_audit_intent_retention,priority:2"`
	LastErrorCategory string `gorm:"type:varchar(64)"`
}

// WritePreparedAuditLog stores an operator snapshot that already carries the
// financial adjustment reference. The stored intent must not repeat that ref.
func WritePreparedAuditLog(ctx context.Context, entry AuditLog) error {
	if !strings.Contains(entry.ApprovalRef, "financial_adjustment:") {
		return errors.New("prepared audit log requires financial_adjustment approval_ref")
	}
	return writeAuditLog(ctx, entry, true)
}

// AcknowledgeAuditIntent closes a stored intent without replaying its payload.
// It seals only after the operator log holds the financial adjustment reference
// and the intent payload does not.
func AcknowledgeAuditIntent(ctx context.Context, eventID string) error {
	if DB == nil || LOG_DB == nil || strings.TrimSpace(eventID) == "" {
		return errors.New("audit intent acknowledgement unavailable")
	}
	var intent AuditIntent
	if err := DB.WithContext(ctx).Where("event_id = ?", eventID).Take(&intent).Error; err != nil {
		return errors.New("audit intent acknowledgement unavailable")
	}
	if strings.Contains(intent.Payload, "financial_adjustment:") {
		return errors.New("audit intent acknowledgement unavailable")
	}
	var stored AuditLog
	if err := LOG_DB.WithContext(ctx).Table("audit_logs").Where("event_id = ?", eventID).Take(&stored).Error; err != nil {
		return errors.New("audit intent acknowledgement unavailable")
	}
	if !strings.Contains(stored.ApprovalRef, "financial_adjustment:") {
		return errors.New("audit intent acknowledgement unavailable")
	}
	if intent.DeliveredAt != 0 {
		return nil
	}
	result := DB.WithContext(ctx).Model(&AuditIntent{}).
		Where("event_id = ? AND delivered_at = ?", eventID, 0).
		Updates(map[string]any{
			"attempts":            gorm.Expr("attempts + ?", 1),
			"delivered_at":        common.GetTimestamp(),
			"next_attempt_at":     0,
			"last_error_category": "",
		})
	if result.Error != nil || result.RowsAffected != 1 {
		return errors.New("audit intent acknowledgement unavailable")
	}
	return nil
}

// AppendAuditIntentTx must share the mutation's primary-database transaction.
// It never calls LOG_DB or reads the live user's role/username on another pool.
func AppendAuditIntentTx(tx *gorm.DB, entry AuditLog) error {
	if tx == nil || entry.EventId == "" || entry.CreatedAt == 0 {
		return errors.New("audit intent requires a prepared event and transaction")
	}
	entry.Id = 0
	redactAuditLog(&entry)
	payload, err := common.Marshal(entry)
	if err != nil {
		return errors.New("audit intent encoding failed")
	}
	return tx.Create(&AuditIntent{
		EventID: entry.EventId, Category: strings.TrimSpace(entry.Category), Version: 1, Payload: string(payload), CreatedAt: entry.CreatedAt,
	}).Error
}

func HasPendingAuditIntents() bool {
	if DB == nil {
		return false
	}
	exists, err := adtyRowExists(DB.Model(&AuditIntent{}).Where("delivered_at = ? AND next_attempt_at <= ?", 0, common.GetTimestamp()))
	return err == nil && exists
}

// DeliverAuditIntent retries the persisted event identity using the unique
// event_id plus payload confirmation to tolerate lost insert/receipt ACKs.
func DeliverAuditIntent(ctx context.Context, eventID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var intent AuditIntent
	if err := DB.WithContext(ctx).Where("event_id = ?", eventID).Take(&intent).Error; err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	if intent.DeliveredAt != 0 {
		return nil
	}
	var entry AuditLog
	category := "payload_invalid"
	permanentErr := false
	err := common.UnmarshalJsonStr(intent.Payload, &entry)
	if err == nil && (intent.Version != 1 || entry.EventId != intent.EventID || entry.CreatedAt != intent.CreatedAt) {
		err = errors.New("invalid audit intent envelope")
	}
	if err != nil {
		permanentErr = true
	}
	if err == nil {
		category = "log_store_write_failed"
		err = writeAuditLog(ctx, entry, true)
	}
	// Use a detached bounded context for receipt/backoff writes so a deadline hit
	// during writeAuditLog cannot discard the delivery confirmation or backoff state (R1-P1-21).
	receiptCtx, receiptCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer receiptCancel()
	query := DB.WithContext(receiptCtx).Model(&AuditIntent{}).Where("event_id = ? AND delivered_at = ?", eventID, 0)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		// Never persist driver errors: they can contain SQL parameters or DSNs.
		updates := map[string]any{
			"attempts":            gorm.Expr("attempts + ?", 1),
			"last_error_category": category,
		}
		if permanentErr {
			// Permanently malformed payload: quarantine as dead-letter so it never
			// head-of-line blocks subsequent valid audit intents.
			updates["delivered_at"] = auditIntentDeadLetterSentinel
			updates["next_attempt_at"] = 0
		} else {
			backoff := min(int64(15)<<min(intent.Attempts, 5), auditIntentMaxBackoffSeconds)
			updates["next_attempt_at"] = common.GetTimestamp() + backoff
		}
		if updateErr := query.Updates(updates).Error; updateErr != nil {
			if errors.Is(updateErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				return context.Canceled
			}
			return errors.New("audit delivery retry receipt unavailable")
		}
		return errors.New("audit delivery " + category)
	}
	if err := query.Updates(map[string]any{
		"attempts": gorm.Expr("attempts + ?", 1), "delivered_at": common.GetTimestamp(),
		"next_attempt_at": 0, "last_error_category": "",
	}).Error; err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		return errors.New("audit delivery confirmation unavailable")
	}
	return nil
}

// DeliverPendingAuditIntents claims due rows inside a short transaction (using
// FOR UPDATE SKIP LOCKED on PostgreSQL) by advancing a temporary lease on
// next_attempt_at, commits immediately, and then delivers to LOG_DB outside
// the primary transaction. A cancelled or crashed worker leaves evidence intact
// for retry.
func DeliverPendingAuditIntents(ctx context.Context, limit int) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	now := common.GetTimestamp()
	batchLimit := min(max(limit, 1), 100)
	// Scale the lease with batch size so a slow log store cannot expire the lease
	// while earlier rows in the same claimed batch are still delivering (R1-P1-21).
	leaseSeconds := max(auditIntentLeaseSeconds, int64(batchLimit)*10+30)
	leaseUntil := now + leaseSeconds
	var intents []AuditIntent
	claimErr := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scanQuery := tx.Select("id, event_id").
			Where("delivered_at = ? AND next_attempt_at <= ?", 0, now).
			Order("next_attempt_at ASC, id ASC").
			Limit(batchLimit)
		if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
			scanQuery = scanQuery.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := scanQuery.Find(&intents).Error; err != nil {
			return err
		}
		if len(intents) == 0 {
			return nil
		}
		ids := make([]int64, len(intents))
		for i, intent := range intents {
			ids[i] = intent.ID
		}
		return tx.Model(&AuditIntent{}).
			Where("id IN ? AND delivered_at = ?", ids, 0).
			Update("next_attempt_at", leaseUntil).Error
	})
	if claimErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		if errors.Is(claimErr, context.Canceled) || errors.Is(claimErr, context.DeadlineExceeded) {
			return 0, claimErr
		}
		return 0, errors.New("audit intent scan unavailable")
	}
	releaseUnprocessedLease := func(startIdx int) {
		if startIdx >= len(intents) || DB == nil {
			return
		}
		remaining := make([]int64, 0, len(intents)-startIdx)
		for i := startIdx; i < len(intents); i++ {
			remaining = append(remaining, intents[i].ID)
		}
		releaseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = DB.WithContext(releaseCtx).Model(&AuditIntent{}).
			Where("id IN ? AND delivered_at = ? AND next_attempt_at = ?", remaining, 0, leaseUntil).
			Update("next_attempt_at", now).Error
	}
	delivered := 0
	var deliveryErr error
	for i, intent := range intents {
		if err := ctx.Err(); err != nil {
			releaseUnprocessedLease(i)
			return delivered, err
		}
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline && time.Until(deadline) < 2*time.Second {
			releaseUnprocessedLease(i)
			return delivered, deliveryErr
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := DeliverAuditIntent(attemptCtx, intent.EventID)
		cancel()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				releaseUnprocessedLease(i)
				return delivered, ctxErr
			}
			if errors.Is(err, context.Canceled) {
				releaseUnprocessedLease(i)
				return delivered, err
			}
			deliveryErr = err
			continue
		}
		delivered++
	}
	if err := ctx.Err(); err != nil {
		return delivered, err
	}
	return delivered, deliveryErr
}
