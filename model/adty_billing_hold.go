package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AdtyBillingHoldOpen     = "open"
	AdtyBillingHoldResolved = "resolved"

	BillingKindHold = "billing_hold"
)

// ErrAdtyBillingHoldTableMissing is returned when shortfall holds cannot be
// recorded or checked because the billing_operations table is absent.
var ErrAdtyBillingHoldTableMissing = errors.New("adty billing hold table is missing")

// ErrAdtyUserPaidPaused is retained for compatibility; per DEC-003,
// shortfall holds are recorded for finance review and do not pause new paid
// requests on personal, owner, or team payer domains.
var ErrAdtyUserPaidPaused = errors.New("new paid requests are paused while a billing shortfall hold is open")

// AdtyBillingHold is a projection of a shortfall hold stored inline on billing_operations.
type AdtyBillingHold struct {
	Id             int64  `json:"id"`
	UserId         int    `json:"user_id"`
	RequestId      string `json:"request_id"`
	ShortfallQuota int    `json:"shortfall_quota"`
	Status         string `json:"status"`
	CreatedAt      int64  `json:"created_at"`
}

// RecordAdtyBillingHold stores one shortfall. Replays of the same request do not add another hold.
func RecordAdtyBillingHold(userID int, requestID string, shortfall int) error {
	if userID <= 0 || shortfall <= 0 {
		return nil
	}
	if err := adtyRequireBillingHoldTable(); err != nil {
		return err
	}
	return RecordAdtyBillingHoldTx(DB, userID, requestID, shortfall)
}

// RecordAdtyBillingHoldTx records a shortfall hold inline on billing_operations
// inside the caller's transaction. Repeated shortfalls for the same request_id
// monotonically increase hold_shortfall (R2-016).
func RecordAdtyBillingHoldTx(tx *gorm.DB, userID int, requestID string, shortfall int) error {
	if userID <= 0 || shortfall <= 0 {
		return nil
	}
	if tx == nil {
		return ErrAdtyBillingHoldTableMissing
	}
	hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil {
		return err
	}
	if !hasOpTable {
		return ErrAdtyBillingHoldTableMissing
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = common.NewRequestId()
	}
	rootKey := "request:" + requestID
	holdKey := "hold:" + requestID
	var existing []BillingOperation
	if err := lockForUpdate(tx).
		Where("operation_key IN ?", []string{rootKey, requestID, holdKey}).
		Order("operation_key ASC").
		Find(&existing).Error; err != nil {
		return err
	}
	if len(existing) == 0 {
		row := BillingOperation{
			OperationKey:  holdKey,
			UserId:        userID,
			Kind:          BillingKindHold,
			State:         BillingSettled,
			Shortfall:     shortfall,
			HoldStatus:    AdtyBillingHoldOpen,
			HoldShortfall: shortfall,
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "operation_key"}}, DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).
			Where("operation_key IN ?", []string{rootKey, requestID, holdKey}).
			Order("operation_key ASC").
			Find(&existing).Error; err != nil {
			return err
		}
		if len(existing) == 0 {
			return nil
		}
	}
	target := pickCanonicalBillingHoldOp(existing, rootKey, requestID, holdKey)
	if shortfall > target.HoldShortfall || target.HoldStatus != AdtyBillingHoldOpen {
		nextShortfall := max(shortfall, target.HoldShortfall)
		return tx.Model(&BillingOperation{}).
			Where("operation_key = ?", target.OperationKey).
			Updates(map[string]any{
				"hold_shortfall": nextShortfall,
				"hold_status":    AdtyBillingHoldOpen,
			}).Error
	}
	return nil
}

func pickCanonicalBillingHoldOp(ops []BillingOperation, rootKey, reqID, holdKey string) BillingOperation {
	for _, key := range []string{rootKey, reqID, holdKey} {
		for _, op := range ops {
			if op.OperationKey == key {
				return op
			}
		}
	}
	return ops[0]
}

// UpsertAdtyBillingHoldForOperationTx is kept as an alias for SyncAdtyBillingHoldForOperationTx.
func UpsertAdtyBillingHoldForOperationTx(tx *gorm.DB, op *BillingOperation) error {
	return syncAdtyBillingHoldForOperationTx(tx, op, false)
}

// SyncAdtyBillingHoldForOperationTx computes the authoritative shortfall for a
// request's billing operations and atomically sets, adjusts, or resolves the
// inline hold_status/hold_shortfall columns on billing_operations (R2-016 / R3-006).
func SyncAdtyBillingHoldForOperationTx(tx *gorm.DB, op *BillingOperation) error {
	return syncAdtyBillingHoldForOperationTx(tx, op, false)
}

func syncAdtyBillingHoldForOperationTx(tx *gorm.DB, op *BillingOperation, fromBackfill bool) error {
	if tx == nil || op == nil || op.UserId <= 0 {
		return nil
	}
	hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil {
		return err
	}
	if !hasOpTable {
		return ErrAdtyBillingHoldTableMissing
	}
	reqID := billingHoldRequestIDFromOperationKey(op.OperationKey)
	if reqID == "" {
		reqID = op.OperationKey
	}
	if reqID == "" {
		return nil
	}
	rootKey := "request:" + reqID
	holdKey := "hold:" + reqID
	directPrefix := "direct:" + reqID + ":%"
	violationPrefix := "violation:" + reqID + ":%"

	// R9-P1-01: Acquire the unified ascending operation_key FOR UPDATE lock across
	// the entire request family FIRST, then derive rootFinalized and totalShortfall
	// from the locked rows so concurrent settlements and backfill sweeps never suffer
	// AB-BA deadlocks or stale unlocked-read overwrites.
	var family []BillingOperation
	if err := lockForUpdate(tx).
		Where("user_id = ? AND (operation_key IN ? OR operation_key LIKE ? OR operation_key LIKE ? OR earning_root_key IN ?)",
			op.UserId, []string{rootKey, reqID, holdKey, op.OperationKey}, directPrefix, violationPrefix, []string{reqID, rootKey}).
		Order("operation_key ASC").
		Find(&family).Error; err != nil {
		return err
	}
	if len(family) == 0 {
		return nil
	}
	rootFinalized := false
	for _, row := range family {
		if (row.OperationKey == rootKey || row.OperationKey == reqID) &&
			(row.State == BillingSettled || row.State == BillingRefunded) {
			rootFinalized = true
			break
		}
	}
	var sum int64
	for _, row := range family {
		if row.State != BillingSettled || row.Shortfall <= 0 || row.Kind == BillingKindHold {
			continue
		}
		if rootFinalized && strings.HasPrefix(row.OperationKey, "direct:") {
			continue
		}
		sum += int64(row.Shortfall)
	}
	totalShortfall := int(max(0, sum))
	target := pickCanonicalBillingHoldOp(family, rootKey, reqID, holdKey)
	if target.OperationKey == "" {
		target = *op
	}
	var existingStatus string
	var existingShortfall int
	for _, row := range family {
		if row.HoldStatus == AdtyBillingHoldOpen {
			existingStatus = AdtyBillingHoldOpen
			if row.HoldShortfall > existingShortfall {
				existingShortfall = row.HoldShortfall
			}
		} else if existingStatus == "" && row.HoldStatus == AdtyBillingHoldResolved {
			existingStatus = AdtyBillingHoldResolved
		}
	}

	clearOtherHolds := func(keepKey string) error {
		return tx.Model(&BillingOperation{}).
			Where("user_id = ? AND operation_key <> ? AND hold_status <> '' AND (operation_key IN ? OR operation_key LIKE ? OR operation_key LIKE ? OR earning_root_key IN ?)",
				op.UserId, keepKey, []string{rootKey, reqID, holdKey, op.OperationKey}, directPrefix, violationPrefix, []string{reqID, rootKey}).
			Updates(map[string]any{
				"hold_status":    "",
				"hold_shortfall": 0,
			}).Error
	}

	if totalShortfall <= 0 {
		if existingStatus == AdtyBillingHoldOpen {
			if err := clearOtherHolds(target.OperationKey); err != nil {
				return err
			}
			return tx.Model(&BillingOperation{}).
				Where("operation_key = ?", target.OperationKey).
				Updates(map[string]any{
					"hold_shortfall": 0,
					"hold_status":    AdtyBillingHoldResolved,
				}).Error
		}
		return nil
	}
	if fromBackfill && existingStatus == AdtyBillingHoldResolved {
		return nil
	}
	nextShortfall := totalShortfall
	if !rootFinalized && existingShortfall > nextShortfall {
		nextShortfall = existingShortfall
	}
	if err := clearOtherHolds(target.OperationKey); err != nil {
		return err
	}
	if target.HoldShortfall != nextShortfall || target.HoldStatus != AdtyBillingHoldOpen {
		return tx.Model(&BillingOperation{}).
			Where("operation_key = ?", target.OperationKey).
			Updates(map[string]any{
				"hold_shortfall": nextShortfall,
				"hold_status":    AdtyBillingHoldOpen,
			}).Error
	}
	return nil
}

func billingHoldRequestIDFromOperationKey(opKey string) string {
	opKey = strings.TrimSpace(opKey)
	if strings.HasPrefix(opKey, "request:") {
		return strings.TrimPrefix(opKey, "request:")
	}
	if strings.HasPrefix(opKey, "hold:") {
		return strings.TrimPrefix(opKey, "hold:")
	}
	if strings.HasPrefix(opKey, "direct:") {
		rest := strings.TrimPrefix(opKey, "direct:")
		if idx := strings.LastIndexByte(rest, ':'); idx > 0 {
			return rest[:idx]
		}
		return rest
	}
	if strings.HasPrefix(opKey, "violation:") {
		rest := strings.TrimPrefix(opKey, "violation:")
		if idx := strings.LastIndexByte(rest, ':'); idx > 0 {
			return rest[:idx]
		}
		return rest
	}
	return opKey
}

// CheckAdtyBillingHoldForPayerTx previously paused new paid requests when an
// open shortfall hold existed. Per DEC-003 (R1-024), shortfall holds are audit
// and finance-review records only and must never block new paid requests.
func CheckAdtyBillingHoldForPayerTx(tx *gorm.DB, userID int, payerKind string, payerTeamID int64) error {
	return nil
}

// HasOpenAdtyBillingHoldTx reports whether userID has an unresolved personal
// shortfall hold or unprojected settled operation shortfall (used for finance
// inspection/reporting, never to pause paid requests).
func HasOpenAdtyBillingHoldTx(tx *gorm.DB, userID int) (bool, error) {
	if tx == nil || userID <= 0 {
		return false, nil
	}
	hasOpTable, err := AdtyTableExists(tx, &BillingOperation{})
	if err != nil {
		return false, err
	}
	if !hasOpTable {
		return false, nil
	}
	q := tx.Model(&BillingOperation{}).
		Where("user_id = ? AND (payer_kind = '' OR payer_kind = ? OR payer_kind IS NULL)", userID, BillingPayerPersonal).
		Where("(hold_status = ? OR (state = ? AND shortfall > 0 AND hold_status <> ?))",
			AdtyBillingHoldOpen, BillingSettled, AdtyBillingHoldResolved)
	// Exclude direct:* chunks whose root request:<id> is already settled/refunded,
	// and exclude violation:* children whose canonical root request:<id> already
	// carries the family hold_status (open or resolved) (R9-P1-02).
	q = q.Where("NOT (billing_operations.operation_key LIKE 'direct:%' AND EXISTS ("+
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id "+
		"AND root.state IN (?, ?) AND root.operation_key LIKE 'request:%' "+
		"AND billing_operations.operation_key LIKE ('direct:' || SUBSTR(root.operation_key, 9) || ':%')))",
		BillingSettled, BillingRefunded)
	q = q.Where("NOT (billing_operations.operation_key LIKE 'violation:%' AND EXISTS ("+
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id "+
		"AND root.hold_status IN (?, ?) AND root.operation_key LIKE 'request:%' "+
		"AND (root.operation_key = billing_operations.earning_root_key OR billing_operations.operation_key LIKE ('violation:' || SUBSTR(root.operation_key, 9) || ':%'))))",
		AdtyBillingHoldOpen, AdtyBillingHoldResolved)
	return adtyRowExists(q)
}

// BackfillMissingAdtyBillingHolds repairs missing inline hold_status values for
// settled operations that recorded a positive shortfall.
func BackfillMissingAdtyBillingHolds(ctx context.Context, limit int) error {
	if DB == nil {
		return nil
	}
	hasOpTable, err := AdtyTableExists(DB.WithContext(ctx), &BillingOperation{})
	if err != nil {
		return err
	}
	if !hasOpTable {
		return nil
	}
	if limit <= 0 {
		limit = 100
	}
	var ops []BillingOperation
	// R9-P1-02: Exclude both direct:* and violation:* child rows whose canonical
	// root request:<id> already holds open/resolved hold_status (or settled/refunded
	// for direct:*) so resolved/synced violation:* rows never starve the LIMIT 100 queue.
	directRootMatchExpr := "billing_operations.operation_key LIKE 'direct:%' AND EXISTS (" +
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id " +
		"AND (root.state IN (?, ?) OR root.hold_status IN (?, ?)) AND root.operation_key LIKE 'request:%' " +
		"AND billing_operations.operation_key LIKE ('direct:' || SUBSTR(root.operation_key, 9) || ':%'))"
	violationRootMatchExpr := "billing_operations.operation_key LIKE 'violation:%' AND EXISTS (" +
		"SELECT 1 FROM billing_operations root WHERE root.user_id = billing_operations.user_id " +
		"AND root.hold_status IN (?, ?) AND root.operation_key LIKE 'request:%' " +
		"AND (root.operation_key = billing_operations.earning_root_key OR billing_operations.operation_key LIKE ('violation:' || SUBSTR(root.operation_key, 9) || ':%')))"
	if err := DB.WithContext(ctx).
		Where("state = ? AND shortfall > 0 AND hold_status = ''", BillingSettled).
		Where("NOT ("+directRootMatchExpr+")", BillingSettled, BillingRefunded, AdtyBillingHoldOpen, AdtyBillingHoldResolved).
		Where("NOT ("+violationRootMatchExpr+")", AdtyBillingHoldOpen, AdtyBillingHoldResolved).
		Order("updated_at, operation_key").
		Limit(limit).
		Find(&ops).Error; err != nil {
		return err
	}
	seen := map[string]struct{}{}
	for _, op := range ops {
		reqID := billingHoldRequestIDFromOperationKey(op.OperationKey)
		if reqID == "" {
			reqID = op.OperationKey
		}
		if _, dup := seen[reqID]; dup {
			continue
		}
		seen[reqID] = struct{}{}
		if err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return syncAdtyBillingHoldForOperationTx(tx, &op, true)
		}); err != nil {
			return err
		}
	}
	return nil
}

func adtyRequireBillingHoldTable() error {
	if DB == nil {
		return ErrAdtyBillingHoldTableMissing
	}
	hasOpTable, err := AdtyTableExists(DB, &BillingOperation{})
	if err != nil {
		return err
	}
	if !hasOpTable {
		return ErrAdtyBillingHoldTableMissing
	}
	return nil
}
