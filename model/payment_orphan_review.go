package model

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var paymentReversalAmountPattern = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,8})?$`)

const PaymentOrphanStatusReversalReconciled = "reversal_reconciled"

type PaymentOrphanReviewRequest struct {
	Status           string `json:"status"`
	TradeNo          string `json:"trade_no"`
	ExternalAmount   string `json:"external_amount"`
	ExternalCurrency string `json:"external_currency"`
	Proof            string `json:"proof"`
	Note             string `json:"note"`
	DismissalReason  string `json:"dismissal_reason"`
}

// PaymentOrphanReview is an append-only financial evidence snapshot. Amounts
// are cumulative for one payment, never increments to sum across notifications.
// A pending review records facts without authorizing a partial wallet clawback.
// Stored inline inside adty_payment_orphan_events.reviews.
type PaymentOrphanReview struct {
	ID               int64           `json:"id"`
	OrphanID         int64           `json:"orphan_id"`
	OperatorID       int             `json:"operator_id"`
	CreatedAt        int64           `json:"created_at"`
	Status           string          `json:"status"`
	Provider         string          `json:"provider"`
	EventID          string          `json:"event_id"`
	EventType        string          `json:"event_type"`
	SessionID        string          `json:"session_id"`
	PayloadHash      string          `json:"payload_hash"`
	TradeNo          string          `json:"trade_no"`
	ExternalAmount   decimal.Decimal `json:"external_amount"`
	ExternalCurrency string          `json:"external_currency"`
	Proof            string          `json:"proof"`
	Note             string          `json:"note"`
	DismissalReason  string          `json:"dismissal_reason"`
	RefundLedgerID   int64           `json:"refund_ledger_id"`
	AdjustmentID     int64           `json:"adjustment_id,omitempty"`
	DeductedQuota    int64           `json:"deducted_quota"`
	RefundQuota      int64           `json:"refund_quota"`
	RefundAmount     decimal.Decimal `json:"refund_amount"`
	PaidAmount       decimal.Decimal `json:"paid_amount"`
	PaidCurrency     string          `json:"paid_currency"`
	ExposureAmount   decimal.Decimal `json:"exposure_amount"`
	Request          string          `json:"-"`
}

// paymentOrphanReviewStored persists every field including Request (which is
// json:"-" on PaymentOrphanReview) inside adty_payment_orphan_events.reviews.
type paymentOrphanReviewStored struct {
	ID               int64           `json:"id"`
	OrphanID         int64           `json:"orphan_id"`
	OperatorID       int             `json:"operator_id"`
	CreatedAt        int64           `json:"created_at"`
	Status           string          `json:"status"`
	Provider         string          `json:"provider"`
	EventID          string          `json:"event_id"`
	EventType        string          `json:"event_type"`
	SessionID        string          `json:"session_id"`
	PayloadHash      string          `json:"payload_hash"`
	TradeNo          string          `json:"trade_no"`
	ExternalAmount   decimal.Decimal `json:"external_amount"`
	ExternalCurrency string          `json:"external_currency"`
	Proof            string          `json:"proof"`
	Note             string          `json:"note"`
	DismissalReason  string          `json:"dismissal_reason"`
	RefundLedgerID   int64           `json:"refund_ledger_id"`
	AdjustmentID     int64           `json:"adjustment_id,omitempty"`
	DeductedQuota    int64           `json:"deducted_quota"`
	RefundQuota      int64           `json:"refund_quota"`
	RefundAmount     decimal.Decimal `json:"refund_amount"`
	PaidAmount       decimal.Decimal `json:"paid_amount"`
	PaidCurrency     string          `json:"paid_currency"`
	ExposureAmount   decimal.Decimal `json:"exposure_amount"`
	Request          string          `json:"request"`
}

func (s paymentOrphanReviewStored) ToModel() PaymentOrphanReview {
	return PaymentOrphanReview{
		ID:               s.ID,
		OrphanID:         s.OrphanID,
		OperatorID:       s.OperatorID,
		CreatedAt:        s.CreatedAt,
		Status:           s.Status,
		Provider:         s.Provider,
		EventID:          s.EventID,
		EventType:        s.EventType,
		SessionID:        s.SessionID,
		PayloadHash:      s.PayloadHash,
		TradeNo:          s.TradeNo,
		ExternalAmount:   s.ExternalAmount,
		ExternalCurrency: s.ExternalCurrency,
		Proof:            s.Proof,
		Note:             s.Note,
		DismissalReason:  s.DismissalReason,
		RefundLedgerID:   s.RefundLedgerID,
		AdjustmentID:     s.AdjustmentID,
		DeductedQuota:    s.DeductedQuota,
		RefundQuota:      s.RefundQuota,
		RefundAmount:     s.RefundAmount,
		PaidAmount:       s.PaidAmount,
		PaidCurrency:     s.PaidCurrency,
		ExposureAmount:   s.ExposureAmount,
		Request:          s.Request,
	}
}

func toPaymentOrphanReviewStored(r PaymentOrphanReview) paymentOrphanReviewStored {
	return paymentOrphanReviewStored{
		ID:               r.ID,
		OrphanID:         r.OrphanID,
		OperatorID:       r.OperatorID,
		CreatedAt:        r.CreatedAt,
		Status:           r.Status,
		Provider:         r.Provider,
		EventID:          r.EventID,
		EventType:        r.EventType,
		SessionID:        r.SessionID,
		PayloadHash:      r.PayloadHash,
		TradeNo:          r.TradeNo,
		ExternalAmount:   r.ExternalAmount,
		ExternalCurrency: r.ExternalCurrency,
		Proof:            r.Proof,
		Note:             r.Note,
		DismissalReason:  r.DismissalReason,
		RefundLedgerID:   r.RefundLedgerID,
		AdjustmentID:     r.AdjustmentID,
		DeductedQuota:    r.DeductedQuota,
		RefundQuota:      r.RefundQuota,
		RefundAmount:     r.RefundAmount,
		PaidAmount:       r.PaidAmount,
		PaidCurrency:     r.PaidCurrency,
		ExposureAmount:   r.ExposureAmount,
		Request:          r.Request,
	}
}

// LockAdtyExternalReversalOrphanTx checks the already reviewed provider fact
// under the original payment and customer locks. Other pending facts remain
// separate until Root reconciles them.
func LockAdtyExternalReversalOrphanTx(tx *gorm.DB, order *PaymentOrder, input AdtyExternalReversalInput) (*PaymentOrphanEvent, error) {
	if input.OrphanID == 0 {
		return nil, nil
	}
	orphan, err := LockPaymentOrphanTx(tx, input.OrphanID)
	if err != nil {
		return nil, err
	}
	switch orphan.Status {
	case PaymentOrphanStatusPendingReview, PaymentOrphanStatusRefunded, PaymentOrphanStatusReversalReconciled:
	default:
		return nil, ErrAdtyIdempotencyConflict
	}
	if !strings.EqualFold(orphan.Provider, order.Provider) || orphan.ReferenceID != order.TradeNo ||
		orphan.EventID != input.ExternalEventID || strings.TrimSpace(order.GatewayTradeId) == "" ||
		strings.TrimSpace(orphan.SessionID) != strings.TrimSpace(order.GatewayTradeId) {
		return nil, ErrAdtyExternalReversalInvalid
	}
	review := orphan.Review
	payloadHash := sha256.Sum256([]byte(orphan.Payload))
	if review == nil || review.ID != orphan.ReviewID || review.OrphanID != orphan.ID || review.Status != orphan.Status ||
		review.Provider != orphan.Provider || review.EventID != orphan.EventID || review.EventType != orphan.EventType ||
		review.SessionID != orphan.SessionID || review.TradeNo != order.TradeNo || review.PayloadHash != hex.EncodeToString(payloadHash[:]) ||
		review.Proof != input.Proof || !review.ExternalAmount.IsPositive() || review.ExternalAmount.String() != input.CumulativeExternalAmount ||
		!strings.EqualFold(review.ExternalCurrency, input.ExternalCurrency) ||
		!review.PaidAmount.Equal(order.PaidAmount) || !strings.EqualFold(review.PaidCurrency, order.PaidCurrency) {
		return nil, ErrAdtyExternalReversalInvalid
	}
	if orphan.Status == PaymentOrphanStatusRefunded || order.RefundQuota > 0 {
		// Attach the validated historical baseline to the new link only. The
		// original evidence in Reviews stays immutable.
		if err := verifyPaymentOrphanRefundTx(tx, order, review); err != nil {
			return nil, err
		}
	}
	return orphan, nil
}

// LinkAdtyExternalReversalOrphanTx appends the reconciliation without rewriting
// the review that established the external facts. The caller owns the event lock.
func LinkAdtyExternalReversalOrphanTx(tx *gorm.DB, orphan *PaymentOrphanEvent, adjustment *AdtyFinancialAdjustment) error {
	if orphan == nil {
		return nil
	}
	expectedStatus := orphan.Status
	if (expectedStatus != PaymentOrphanStatusPendingReview && expectedStatus != PaymentOrphanStatusRefunded) ||
		orphan.Review == nil || orphan.Review.Status != expectedStatus || orphan.Review.ID != orphan.ReviewID {
		return ErrAdtyIdempotencyConflict
	}
	review := *orphan.Review
	now := common.GetTimestamp()
	review.ID = (orphan.ID << 12) | int64(len(orphan.Reviews)+1)
	review.Status = PaymentOrphanStatusReversalReconciled
	review.OperatorID, review.CreatedAt = adjustment.ExecutorId, now
	review.AdjustmentID, review.DeductedQuota = adjustment.Id, -adjustment.DeltaQuota
	review.Request, review.Note = "", adjustment.Reason
	reviews := append(orphan.Reviews, toPaymentOrphanReviewStored(review))
	result := tx.Model(&PaymentOrphanEvent{}).Where("id = ? AND status = ? AND review_id = ?",
		orphan.ID, expectedStatus, orphan.ReviewID).Updates(map[string]any{
		"status": review.Status, "resolved_by": review.OperatorID, "resolved_at": now,
		"resolution": review.Status, "resolution_note": review.Note, "review_id": review.ID,
		"reviews": reviews, "update_time": now,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAdtyIdempotencyConflict
	}
	orphan.Status, orphan.ReviewID, orphan.Review, orphan.Reviews = review.Status, review.ID, &review, reviews
	return nil
}

// ResolvePaymentOrphanReview never changes a wallet. A refunded disposition
// requires the historical wallet adjustment and its same-order ledger.
func ResolvePaymentOrphanReview(id int64, operatorID int, request PaymentOrphanReviewRequest) (*PaymentOrphanReview, error) {
	return ResolvePaymentOrphanReviewForActor(id, operatorID, 0, false, request)
}

func (request *PaymentOrphanReviewRequest) NormalizeReview(operatorID int) (decimal.Decimal, error) {
	request.Status = strings.TrimSpace(request.Status)
	request.TradeNo = strings.TrimSpace(request.TradeNo)
	request.ExternalCurrency = strings.ToUpper(strings.TrimSpace(request.ExternalCurrency))
	request.ExternalAmount = strings.TrimSpace(request.ExternalAmount)
	request.Proof, request.Note = strings.TrimSpace(request.Proof), strings.TrimSpace(request.Note)
	request.DismissalReason = strings.TrimSpace(request.DismissalReason)
	if operatorID <= 0 || request.TradeNo == "" || len(request.TradeNo) > 255 || request.Proof == "" || len(request.Proof) > 512 || request.Note == "" || len(request.Note) > 2000 {
		return decimal.Zero, common.NewMessage("Order number, proof and note are required")
	}
	amount := decimal.Zero
	if request.Status == PaymentOrphanStatusDismissed {
		if request.DismissalReason != "not_this_order" && request.DismissalReason != "reversal_canceled" {
			return decimal.Zero, common.NewMessage("Confirm why this event does not block payment")
		}
		request.ExternalAmount, request.ExternalCurrency = "0", ""
	} else {
		var err error
		if !paymentReversalAmountPattern.MatchString(request.ExternalAmount) {
			return decimal.Zero, common.NewMessage("Invalid external reversal amount or currency")
		}
		amount, err = decimal.NewFromString(request.ExternalAmount)
		if err != nil || amount.IsNegative() || amount.GreaterThan(decimal.New(1, 12).Sub(decimal.New(1, -8))) || !amount.Equal(amount.Truncate(8)) || len(request.ExternalCurrency) < 3 || len(request.ExternalCurrency) > 16 || request.DismissalReason != "" {
			return decimal.Zero, common.NewMessage("Invalid external reversal amount or currency")
		}
		for _, letter := range request.ExternalCurrency {
			if letter < 'A' || letter > 'Z' {
				return decimal.Zero, common.NewMessage("Invalid external reversal amount or currency")
			}
		}
		request.ExternalAmount = amount.String()
	}
	switch request.Status {
	case PaymentOrphanStatusPendingReview, PaymentOrphanStatusDismissed:
	case PaymentOrphanStatusRefunded, PaymentOrphanStatusNeverCredited:
		if !amount.IsPositive() {
			return decimal.Zero, common.NewMessage("A confirmed external reversal amount is required")
		}
	default:
		return decimal.Zero, ErrPaymentOrphanNotCredit
	}
	return amount, nil
}

func ResolvePaymentOrphanReviewForActor(id int64, operatorID, actorRole int, denyAdminTarget bool, request PaymentOrphanReviewRequest) (*PaymentOrphanReview, error) {
	amount, err := request.NormalizeReview(operatorID)
	if err != nil {
		return nil, err
	}
	canonical, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	var result *PaymentOrphanReview
	err = DB.Transaction(func(tx *gorm.DB) error {
		// The same lock order as callbacks, queries and refunds prevents a
		// never-credited conclusion racing a successful payment.
		orphan, order, err := LockPaymentOrphanOrderTx(tx, id)
		if err != nil {
			return err
		}
		if actorRole > 0 || denyAdminTarget {
			if order == nil {
				if actorRole > 0 && actorRole != common.RoleRootUser {
					return ErrUserQuotaPermission
				}
			} else {
				if actorRole > 0 && actorRole != common.RoleRootUser && order.SiteId != 0 {
					return ErrUserQuotaPermission
				}
				if order.TeamId > 0 {
					hasTeamTable, err := AdtyTableExists(tx, &AdtyTeam{})
					if err != nil {
						return err
					}
					if hasTeamTable {
						var team AdtyTeam
						if err := lockForUpdate(tx).Select("id").Where("id = ?", order.TeamId).Limit(1).Find(&team).Error; err != nil {
							return err
						}
					}
				}
				var target User
				targetRes := lockForUpdate(tx).Unscoped().Select("id", "role").Where("id = ?", order.UserId).Limit(1).Find(&target)
				if targetRes.Error != nil {
					return targetRes.Error
				}
				if targetRes.RowsAffected > 0 {
					if actorRole != common.RoleRootUser && operatorID == target.Id {
						return ErrUserQuotaPermission
					}
					if actorRole > 0 && actorRole != common.RoleRootUser && actorRole <= target.Role {
						return ErrUserQuotaPermission
					}
					if denyAdminTarget && target.Role >= common.RoleAdminUser {
						return ErrAdminTargetSessionRequired
					}
				}
			}
		}
		if request.TradeNo != orphan.ReferenceID {
			return common.NewMessage("The review must reference the original order")
		}
		if orphan.ReviewID > 0 {
			if previous := orphan.FindReview(orphan.ReviewID); previous != nil && previous.Request == string(canonical) {
				result = previous
				return nil
			}
		}
		if orphan.Status != PaymentOrphanStatusPendingReview {
			return ErrAdtyIdempotencyConflict
		}
		if order != nil && order.Provider != orphan.Provider {
			return ErrPaymentMethodMismatch
		}
		hasManualRefundTable, err := AdtyTableExists(tx, &AdtyManualRefund{})
		if err != nil {
			return err
		}
		if hasManualRefundTable {
			if request.Status == PaymentOrphanStatusDismissed || request.Status == PaymentOrphanStatusNeverCredited {
				var activeBound int64
				if err := tx.Model(&AdtyManualRefund{}).
					Where("reconcile_orphan_id = ? AND status NOT IN ?", id, []string{AdtyManualRefundStatusCompleted, AdtyManualRefundStatusTerminated}).
					Count(&activeBound).Error; err != nil {
					return err
				}
				if activeBound > 0 {
					return common.NewMessage("Terminate active manual refunds bound to this external reversal before resolving")
				}
			}
			if request.Status == PaymentOrphanStatusPendingReview && order != nil {
				var boundQuota int64
				if err := tx.Model(&AdtyManualRefund{}).
					Select("COALESCE(SUM(request_quota), 0)").
					Where("reconcile_orphan_id = ? AND status <> ?", id, AdtyManualRefundStatusTerminated).
					Scan(&boundQuota).Error; err != nil {
					return err
				}
				if boundQuota > 0 {
					if !amount.IsPositive() {
						return common.NewMessage("External reversal amount cannot be less than manual refunds already bound to it")
					}
					extQuota, err := adtyConvertExternalOffsetToQuota(order, amount, request.ExternalCurrency)
					if err != nil {
						return err
					}
					if extQuota < boundQuota {
						return common.NewMessage("External reversal amount cannot be less than manual refunds already bound to it")
					}
				}
			}
		}
		review := &PaymentOrphanReview{
			OrphanID: id, OperatorID: operatorID, Status: request.Status, TradeNo: request.TradeNo,
			ExternalAmount: amount, ExternalCurrency: request.ExternalCurrency, Proof: request.Proof, Note: request.Note,
			DismissalReason: request.DismissalReason, Request: string(canonical),
			Provider: orphan.Provider, EventID: orphan.EventID, EventType: orphan.EventType, SessionID: orphan.SessionID,
		}
		payloadHash := sha256.Sum256([]byte(orphan.Payload))
		review.PayloadHash = hex.EncodeToString(payloadHash[:])
		if order != nil {
			review.PaidAmount, review.PaidCurrency = order.PaidAmount, order.PaidCurrency
		}
		switch request.Status {
		case PaymentOrphanStatusRefunded:
			if order == nil || order.Status != TopUpStatusRefunded || !order.PaidAmount.IsPositive() || !strings.EqualFold(order.PaidCurrency, request.ExternalCurrency) || !amount.Equal(order.PaidAmount) {
				return common.NewMessage("A full external reversal and the original wallet refund are required")
			}
			if err := verifyPaymentOrphanRefundTx(tx, order, review); err != nil {
				return err
			}
		case PaymentOrphanStatusNeverCredited:
			if order == nil || order.CompleteTime != 0 || order.PaidSource != "" || order.PaidAmount.IsPositive() || order.Status == common.TopUpStatusSuccess || order.Status == TopUpStatusRefunded {
				return common.NewMessage("The original order must never have been credited")
			}
			switch order.Status {
			case common.TopUpStatusPending, common.TopUpStatusFailed, common.TopUpStatusExpired, TopUpStatusCanceled, TopUpStatusReplaced:
			default:
				return common.NewMessage("The original order must never have been credited")
			}
			var credits int64
			if err := tx.Model(&AdtyBalanceLedger{}).Where("ref_type = ? AND ref_id = ? AND type = ?", "topup", order.TradeNo, AdtyLedgerTypeTopUp).Count(&credits).Error; err != nil {
				return err
			}
			if credits != 0 {
				return common.NewMessage("The original order must never have been credited")
			}
			if !strings.EqualFold(order.PayCurrency, request.ExternalCurrency) {
				return common.NewMessage("The external reversal currency must match the original order")
			}
		}
		now := common.GetTimestamp()
		review.ID = (orphan.ID << 12) | int64(len(orphan.Reviews)+1)
		review.CreatedAt = now
		reviews := append(AdtyJSONSlice[paymentOrphanReviewStored](nil), orphan.Reviews...)
		reviews = append(reviews, toPaymentOrphanReviewStored(*review))
		resolvedAt := now
		if request.Status == PaymentOrphanStatusPendingReview {
			resolvedAt = 0
		}
		if err := tx.Model(&PaymentOrphanEvent{}).Where("id = ?", id).Updates(map[string]any{
			"status": request.Status, "resolved_by": operatorID, "resolved_at": resolvedAt,
			"resolution": request.Status, "resolution_note": request.Note, "review_id": review.ID,
			"reviews": reviews, "update_time": now,
		}).Error; err != nil {
			return err
		}
		result = review
		return nil
	})
	return result, err
}

// verifyPaymentOrphanRefundTx checks the historical refund against the same
// order and wallet. A completed manual refund can include a documented
// shortfall, so the wallet debit need not equal its full principal.
func verifyPaymentOrphanRefundTx(tx *gorm.DB, order *PaymentOrder, review *PaymentOrphanReview) error {
	invalid := common.NewMessage("The original wallet refund ledger is required")
	face := order.FaceQuota()
	if order.RefundQuota <= 0 || order.RefundQuota > face {
		return invalid
	}
	var completed []AdtyManualRefund
	hasManual, err := AdtyTableExists(tx, &AdtyManualRefund{})
	if err != nil {
		return err
	}
	if hasManual {
		if err := tx.Where("trade_no = ? AND status = ?", order.TradeNo, AdtyManualRefundStatusCompleted).Find(&completed).Error; err != nil {
			return err
		}
	}
	refIDs := []string{order.TradeNo}
	keys := make(map[string]bool)
	var completedAmount decimal.Decimal
	for _, row := range completed {
		refIDs = append(refIDs, row.RefundId)
		keys[row.ReclaimIdemKey], keys[row.CompleteIdemKey] = true, true
		completedAmount = completedAmount.Add(adtyManualRefundOrderCurrencyDelta(order, row))
	}
	refundUSD := decimal.NewFromInt(order.RefundQuota).Div(common.QuotaPerUnitDecimal())
	if !order.RefundAmount.Equal(adtyRefundAmount(order, order.RefundQuota, face)) && !order.RefundAmount.Equal(refundUSD) &&
		(len(completed) == 0 || !order.RefundAmount.Equal(completedAmount)) {
		return invalid
	}
	var ledgers []AdtyBalanceLedger
	query := tx.Order("id ASC")
	if order.TeamId > 0 {
		query = query.Where("owner_type = ? AND owner_id = ? AND type IN ? AND ref_id IN ?",
			AdtyBalanceOwnerTeam, order.TeamId, []string{"manual_refund", "refund_release"}, refIDs)
	} else {
		query = query.Where("owner_type = ? AND owner_id = ? AND user_id = ? AND type = ? AND ref_type = ? AND ref_id = ?",
			AdtyBalanceOwnerUser, order.UserId, order.UserId, AdtyLedgerTypeRefund, "topup", order.TradeNo)
	}
	if err := query.Find(&ledgers).Error; err != nil {
		return err
	}
	var deducted, ledgerID, fallbackID int64
	for _, ledger := range ledgers {
		if ledger.DeltaQuota < -int64(common.MaxWalletQuota) || ledger.DeltaQuota > int64(common.MaxWalletQuota) {
			return invalid
		}
		deducted -= ledger.DeltaQuota
		if deducted < 0 || deducted > order.CreditQuota {
			return invalid
		}
		if ledger.DeltaQuota > 0 || ledger.Type == "refund_release" {
			continue
		}
		if fallbackID == 0 {
			fallbackID = ledger.Id
		}
		if ledgerID == 0 && (order.TeamId > 0 && ledger.RefId != order.TradeNo ||
			ledger.IdempotencyKey != nil && *ledger.IdempotencyKey != "" && keys[*ledger.IdempotencyKey]) {
			ledgerID = ledger.Id
		}
	}
	if ledgerID == 0 {
		ledgerID = fallbackID
	}
	if ledgerID == 0 || len(completed) == 0 && deducted < order.RefundQuota {
		return invalid
	}
	if review.ID > 0 && review.Status != PaymentOrphanStatusPendingReview {
		if review.RefundLedgerID != ledgerID || review.RefundQuota != order.RefundQuota || !review.RefundAmount.Equal(order.RefundAmount) ||
			review.Status == PaymentOrphanStatusRefunded && review.DeductedQuota != deducted {
			return invalid
		}
		return nil
	}
	review.RefundLedgerID, review.DeductedQuota = ledgerID, deducted
	review.RefundQuota, review.RefundAmount = order.RefundQuota, order.RefundAmount
	review.ExposureAmount = decimal.Max(review.ExternalAmount.Sub(order.RefundAmount), decimal.Zero)
	return nil
}
