package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyOrderPaymentEvent records safe outcomes, never raw payloads, credentials,
// provider errors or manual proof. Credited/replayed amounts are order facts;
// failed attempts deliberately contain no unverified payment amount.
// Stored inline as JSONB array on payment_orders.payment_events.
type AdtyOrderPaymentEvent struct {
	Id           int64           `json:"id"`
	TradeNo      string          `json:"trade_no"`
	SiteId       int             `json:"site_id"`
	UserId       int             `json:"user_id"`
	Provider     string          `json:"provider"`
	Source       string          `json:"source"`
	Outcome      string          `json:"outcome"`
	EventType    string          `json:"event_type"`
	PaidAmount   decimal.Decimal `json:"paid_amount"`
	PaidCurrency string          `json:"paid_currency"`
	OperatorId   int             `json:"operator_id"`
	CreatedAt    int64           `json:"created_at"`
}

var ErrAdtyPaymentEventImmutable = errors.New("payment events are immutable")

// LatestAdtyOrderPaymentEvent returns the newest recorded payment event on an
// order matching source (or any source when source is empty).
func LatestAdtyOrderPaymentEvent(ext *PaymentOrder, source string) *AdtyOrderPaymentEvent {
	if ext == nil || len(ext.PaymentEvents) == 0 {
		return nil
	}
	for i := len(ext.PaymentEvents) - 1; i >= 0; i-- {
		ev := ext.PaymentEvents[i]
		if source != "" && ev.Source != source {
			continue
		}
		cp := ev
		return &cp
	}
	return nil
}

// LatestAdtyOrderPaymentOutcomeEvent returns the newest non-"received" payment
// outcome event matching source (or any source when source is empty), so
// subsequent verified callback receipt records ("received") cannot mask an
// earlier substantive outcome such as "confirming".
func LatestAdtyOrderPaymentOutcomeEvent(ext *PaymentOrder, source string) *AdtyOrderPaymentEvent {
	if ext == nil || len(ext.PaymentEvents) == 0 {
		return nil
	}
	for i := len(ext.PaymentEvents) - 1; i >= 0; i-- {
		ev := ext.PaymentEvents[i]
		if source != "" && ev.Source != source {
			continue
		}
		if ev.Outcome == "received" {
			continue
		}
		cp := ev
		return &cp
	}
	return nil
}

// AppendAdtyOrderPaymentEventRawTx appends a pre-built event onto an order's
// payment_events column inside tx (used internally and by test fixtures).
func AppendAdtyOrderPaymentEventRawTx(tx *gorm.DB, ext *PaymentOrder, event AdtyOrderPaymentEvent) error {
	if tx == nil || ext == nil {
		return nil
	}
	var current PaymentOrder
	q := tx.Select("id", "trade_no", "site_id", "user_id", "provider", "payment_events")
	var res *gorm.DB
	if ext.Id > 0 {
		res = q.Where("id = ?", ext.Id).Limit(1).Find(&current)
	} else {
		res = q.Where("trade_no = ? AND provider = ?", ext.TradeNo, ext.Provider).Limit(1).Find(&current)
	}
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return nil
	}
	events := append(AdtyJSONSlice[AdtyOrderPaymentEvent](nil), current.PaymentEvents...)
	var nextID int64 = 1
	for _, existing := range events {
		if existing.Id >= nextID {
			nextID = existing.Id + 1
		}
	}
	if event.Id <= 0 {
		event.Id = nextID
	}
	if event.TradeNo == "" {
		event.TradeNo = current.TradeNo
	}
	if event.SiteId == 0 {
		event.SiteId = current.SiteId
	}
	if event.UserId == 0 {
		event.UserId = current.UserId
	}
	if event.Provider == "" {
		event.Provider = current.Provider
	}
	if event.CreatedAt <= 0 {
		event.CreatedAt = common.GetTimestamp()
	}
	events = append(events, event)
	if err := tx.Model(&PaymentOrder{}).Where("id = ?", current.Id).Update("payment_events", events).Error; err != nil {
		return err
	}
	ext.PaymentEvents = events
	return nil
}

func appendAdtyPaymentEventTx(tx *gorm.DB, ext *PaymentOrder, source, outcome string, operatorID int) error {
	event := AdtyOrderPaymentEvent{
		TradeNo:    ext.TradeNo,
		SiteId:     ext.SiteId,
		UserId:     ext.UserId,
		Provider:   ext.Provider,
		Source:     source,
		Outcome:    outcome,
		OperatorId: operatorID,
		CreatedAt:  common.GetTimestamp(),
	}
	if outcome == "credited" || outcome == "replayed" {
		event.PaidAmount, event.PaidCurrency = ext.PaidAmount, ext.PaidCurrency
		if source == AdtyPaymentSourceManual {
			event.PaidAmount, event.PaidCurrency = ext.PayAmount, ext.PayCurrency
		}
	}
	return AppendAdtyOrderPaymentEventRawTx(tx, ext, event)
}

// RecordAdtyPaymentAttempt resolves ownership from SQL, rather than trusting a
// caller's stale site/user snapshot. It does not create orders or move money.
func RecordAdtyPaymentAttempt(tradeNo, provider, source, outcome string, operatorID int) error {
	switch outcome {
	case "failed", "unpaid", "pending", "rejected", "confirming":
	default:
		return errors.New("invalid payment attempt outcome")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var rows []PaymentOrder
		err := lockForUpdate(tx).
			Where("trade_no = ? AND provider = ?", tradeNo, provider).Limit(1).Find(&rows).Error
		if err != nil || len(rows) == 0 {
			return err
		}
		ext := &rows[0]
		// Avoid writing redundant immutable "unpaid" rows on every background poll;
		// manual operator queries, state transitions, and the first post-expiry
		// unpaid confirmation (required by confirmTopUpUnpaidBeforeExpireTx) are
		// always recorded.
		if operatorID == 0 && source == AdtyPaymentSourceQuery && outcome == "unpaid" {
			if latest := LatestAdtyOrderPaymentEvent(ext, source); latest != nil && latest.Outcome == "unpaid" {
				now := common.GetTimestamp()
				if ext.ExpireAt <= 0 || now < ext.ExpireAt || latest.CreatedAt >= ext.ExpireAt {
					return nil
				}
			}
		}
		// Deduplicate repeated automated "pending", "confirming", "failed", and "rejected"
		// attempts so repeated background polls/callbacks do not bloat the slice,
		// while preserving state transitions, manual operator queries, and fresh
		// "confirming" timestamps after any newer query/unpaid or other status event.
		if operatorID == 0 && (outcome == "pending" || outcome == "confirming" || outcome == "failed" || outcome == "rejected") {
			for i := len(ext.PaymentEvents) - 1; i >= 0; i-- {
				ev := ext.PaymentEvents[i]
				if ev.Source == source && ev.Outcome != "received" {
					if ev.Outcome == outcome {
						if outcome == "confirming" {
							newerOther := false
							for j := i + 1; j < len(ext.PaymentEvents); j++ {
								other := ext.PaymentEvents[j]
								if other.Outcome != "received" && (other.Source != source || other.Outcome != "confirming") {
									newerOther = true
									break
								}
							}
							if newerOther {
								break
							}
						}
						return nil
					}
					break
				}
			}
		}
		return appendAdtyPaymentEventTx(tx, ext, source, outcome, operatorID)
	})
}

// RecordAdtyVerifiedCallback is called only after signature verification. A
// receipt is not payment proof: it carries neither an amount nor a wallet change.
func RecordAdtyVerifiedCallback(tradeNo, provider, eventType string) error {
	if tradeNo == "" {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var rows []PaymentOrder
		err := lockForUpdate(tx).
			Where("trade_no = ? AND provider = ?", tradeNo, provider).Limit(1).Find(&rows).Error
		if err != nil || len(rows) == 0 {
			return err
		}
		ext := &rows[0]
		// Deduplicate repeated non-terminal callbacks (e.g. BEpusdt pushes status=1
		// "payment.pending" every minute and may push status=5 "payment.confirming"
		// multiple times) while preserving every state transition (C2-P2-02).
		switch eventType {
		case "payment.pending", "payment.confirming", "payment.unpaid":
			for i := len(ext.PaymentEvents) - 1; i >= 0; i-- {
				ev := ext.PaymentEvents[i]
				if ev.Source == AdtyPaymentSourceCallback && ev.Outcome == "received" {
					if ev.EventType == eventType {
						return nil
					}
					break
				}
			}
		}
		return AppendAdtyOrderPaymentEventRawTx(tx, ext, AdtyOrderPaymentEvent{
			TradeNo:   ext.TradeNo,
			SiteId:    ext.SiteId,
			UserId:    ext.UserId,
			Provider:  provider,
			Source:    AdtyPaymentSourceCallback,
			Outcome:   "received",
			EventType: eventType,
			CreatedAt: common.GetTimestamp(),
		})
	})
}

func recordAdtyRejectedPayment(tradeNo string, facts AdtyPaymentFacts) {
	if err := RecordAdtyPaymentAttempt(tradeNo, facts.Provider, facts.Source, "rejected", facts.OperatorId); err != nil {
		common.SysError("payment attempt history could not be recorded")
	}
}
