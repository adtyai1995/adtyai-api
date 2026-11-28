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
	query := DB.WithContext(ctx).Model(&AuditIntent{}).Where("event_id = ? AND delivered_at = ?", eventID, 0)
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

// DeliverPendingAuditIntents performs a bounded pass; a cancelled or cleaned
// scheduler run cannot remove the evidence or prevent a later run from retrying.
func DeliverPendingAuditIntents(ctx context.Context, limit int) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var intents []AuditIntent
	scanQuery := DB.WithContext(ctx).Select("event_id").
		Where("delivered_at = ? AND next_attempt_at <= ?", 0, common.GetTimestamp()).
		Order("next_attempt_at ASC, id ASC").
		Limit(min(max(limit, 1), 100))
	if DB.Dialector != nil && DB.Dialector.Name() == "postgres" {
		scanQuery = scanQuery.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
	}
	if err := scanQuery.Find(&intents).Error; err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return 0, err
		}
		return 0, errors.New("audit intent scan unavailable")
	}
	delivered := 0
	var deliveryErr error
	for _, intent := range intents {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := DeliverAuditIntent(attemptCtx, intent.EventID)
		cancel()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return delivered, ctxErr
			}
			if errors.Is(err, context.Canceled) {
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
