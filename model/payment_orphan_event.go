package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 从旧项目移植并精简（任务 3.2）：只保留非 Stripe 的人工审核。补单入账改调 CompleteAdtyTopUpTx。

const (
	PaymentOrphanStatusPendingReview = "pending_review"
	PaymentOrphanStatusCredited      = "credited"
	PaymentOrphanStatusRefunded      = "refunded"
	PaymentOrphanStatusDismissed     = "dismissed"
	PaymentOrphanStatusNeverCredited = "never_credited"
)

var (
	ErrPaymentOrphanNotFound       = errors.New("payment orphan event not found")
	ErrPaymentOrphanNotCredit      = errors.New("payment orphan event cannot be credited")
	ErrPaymentOrphanPayloadInvalid = errors.New("payment orphan event payload is invalid")
)

// PaymentOrphanEvent 是对不上订单、或入账失败的支付回调，等管理员处理。
type PaymentOrphanEvent struct {
	ID             int64                                    `json:"id"`
	Provider       string                                   `json:"provider" gorm:"type:varchar(32);not null;index:idx_adty_orphan_provider_reference,priority:1"`
	EventID        string                                   `json:"event_id" gorm:"type:varchar(128);not null;uniqueIndex"`
	EventType      string                                   `json:"event_type" gorm:"type:varchar(128);not null;index"`
	ReferenceID    string                                   `json:"reference_id" gorm:"type:varchar(255);index:idx_adty_orphan_provider_reference,priority:2"`
	SessionID      string                                   `json:"session_id" gorm:"type:varchar(128);index"`
	Status         string                                   `json:"status" gorm:"type:varchar(32);not null;index"`
	Reason         string                                   `json:"reason" gorm:"type:varchar(512)"`
	Error          string                                   `json:"error" gorm:"type:text"`
	Payload        string                                   `json:"-" gorm:"type:text"`
	CreateTime     int64                                    `json:"create_time" gorm:"index"`
	UpdateTime     int64                                    `json:"update_time"`
	ResolvedBy     int                                      `json:"resolved_by" gorm:"index"`
	ResolvedAt     int64                                    `json:"resolved_at" gorm:"index"`
	Resolution     string                                   `json:"resolution" gorm:"type:varchar(32)"`
	ResolutionNote string                                   `json:"resolution_note" gorm:"type:text"`
	ReviewID       int64                                    `json:"review_id"`
	Reviews        AdtyJSONSlice[paymentOrphanReviewStored] `json:"-" gorm:"column:reviews"`
	Review         *PaymentOrphanReview                     `json:"review,omitempty" gorm:"-"`
	CanCredit      bool                                     `json:"can_credit" gorm:"-"`
}

func (event *PaymentOrphanEvent) FindReview(reviewID int64) *PaymentOrphanReview {
	if event == nil || len(event.Reviews) == 0 {
		return nil
	}
	if reviewID > 0 {
		for i := len(event.Reviews) - 1; i >= 0; i-- {
			if event.Reviews[i].ID == reviewID {
				r := event.Reviews[i].ToModel()
				return &r
			}
		}
	}
	r := event.Reviews[len(event.Reviews)-1].ToModel()
	return &r
}

func (event *PaymentOrphanEvent) ReviewHistory() []PaymentOrphanReview {
	if event == nil || len(event.Reviews) == 0 {
		return nil
	}
	out := make([]PaymentOrphanReview, 0, len(event.Reviews))
	for _, s := range event.Reviews {
		out = append(out, s.ToModel())
	}
	return out
}

func (event *PaymentOrphanEvent) AfterFind(_ *gorm.DB) error {
	if event != nil && event.ReviewID > 0 && event.Review == nil {
		event.Review = event.FindReview(event.ReviewID)
	}
	return nil
}

func (PaymentOrphanEvent) TableName() string {
	return "adty_payment_orphan_events"
}

// RecordPaymentOrphanEvent 记一条待审核事件；同一事件重复上报只更新内容。
func RecordPaymentOrphanEvent(event *PaymentOrphanEvent) error {
	if event == nil {
		return nil
	}
	event.Provider = strings.TrimSpace(event.Provider)
	event.EventType = strings.TrimSpace(event.EventType)
	event.ReferenceID = strings.TrimSpace(event.ReferenceID)
	event.SessionID = strings.TrimSpace(event.SessionID)
	event.Status = strings.TrimSpace(event.Status)
	if event.Status == "" {
		event.Status = PaymentOrphanStatusPendingReview
	}
	event.EventID = paymentOrphanEventID(event)
	now := common.GetTimestamp()
	if event.CreateTime <= 0 {
		event.CreateTime = now
	}
	event.UpdateTime = now
	return DB.Transaction(func(tx *gorm.DB) error {
		var observed []PaymentOrphanEvent
		if err := tx.Where("event_id = ?", event.EventID).Limit(1).Find(&observed).Error; err != nil {
			return err
		}
		reference := event.ReferenceID
		if len(observed) > 0 && observed[0].ReferenceID != "" {
			reference = observed[0].ReferenceID
		}
		if reference != "" {
			var orders []PaymentOrder
			if err := lockForUpdate(tx).Where("trade_no = ?", reference).Limit(1).Find(&orders).Error; err != nil {
				return err
			}
		}
		// DO NOTHING keeps concurrent first deliveries out of PostgreSQL's
		// aborted-transaction path. Re-read under the event lock before updates.
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_id"}}, DoNothing: true}).Create(event).Error; err != nil {
			return err
		}
		var stored PaymentOrphanEvent
		if err := lockForUpdate(tx).Where("event_id = ?", event.EventID).First(&stored).Error; err != nil {
			return err
		}
		if stored.Provider != event.Provider || stored.EventType != event.EventType || (stored.ReferenceID != "" && event.ReferenceID != "" && stored.ReferenceID != event.ReferenceID) || (stored.SessionID != "" && event.SessionID != "" && stored.SessionID != event.SessionID) {
			return ErrAdtyIdempotencyConflict
		}
		fields := map[string]any{"update_time": now}
		if stored.ReviewID == 0 && stored.Status == PaymentOrphanStatusPendingReview {
			fields["reason"], fields["error"] = event.Reason, event.Error
			// A later query failure has no new payment evidence.
			if event.Payload != "" {
				fields["payload"] = event.Payload
			}
			if stored.ReferenceID == "" && event.ReferenceID != "" {
				fields["reference_id"] = event.ReferenceID
			}
			if stored.SessionID == "" && event.SessionID != "" {
				fields["session_id"] = event.SessionID
			}
		} else if (stored.ReferenceID == "" && event.ReferenceID != "") || (stored.SessionID == "" && event.SessionID != "") {
			return ErrAdtyIdempotencyConflict
		}
		event.ID = stored.ID
		return tx.Model(&PaymentOrphanEvent{}).Where("id = ?", stored.ID).Updates(fields).Error
	})
}

func ListPaymentOrphanEventsForRole(status string, pageInfo *common.PageInfo, mainSiteOnly bool) (events []*PaymentOrphanEvent, total int64, err error) {
	query := DB.Model(&PaymentOrphanEvent{})
	if mainSiteOnly {
		query = query.Where("EXISTS (SELECT 1 FROM payment_orders a WHERE a.trade_no = adty_payment_orphan_events.reference_id AND a.site_id = 0)")
	}
	status = strings.TrimSpace(status)
	if status != "" && status != "all" {
		query = query.Where("status = ?", status)
	}
	if err = query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&events).Error
	if err != nil {
		return nil, 0, err
	}
	for _, event := range events {
		if event.ReviewID > 0 && event.Review == nil {
			event.Review = event.FindReview(event.ReviewID)
		}
	}
	// S03-P2-02: Batch-preload PaymentOrder by ReferenceID so
	// CanCredit evaluation avoids per-row queries.
	refSet := make(map[string]struct{}, len(events))
	refs := make([]string, 0, len(events))
	for _, event := range events {
		if ref := strings.TrimSpace(event.ReferenceID); ref != "" {
			if _, ok := refSet[ref]; !ok {
				refSet[ref] = struct{}{}
				refs = append(refs, ref)
			}
		}
	}
	orderByRef := make(map[string]*PaymentOrder, len(refs))
	if len(refs) > 0 {
		var orders []PaymentOrder
		if err := DB.Select("trade_no", "provider", "status", "created_at", "expire_at").Where("trade_no IN ?", refs).Find(&orders).Error; err != nil {
			return nil, 0, err
		}
		for i := range orders {
			orderByRef[orders[i].TradeNo] = &orders[i]
		}
	}
	for _, event := range events {
		ref := strings.TrimSpace(event.ReferenceID)
		if ref == "" {
			event.CanCredit = false
			continue
		}
		order := orderByRef[ref]
		if order == nil {
			event.CanCredit = false
			continue
		}
		ok, checkErr := CanCreditPaymentOrphanEventTx(nil, event, order)
		event.CanCredit = checkErr == nil && ok
	}
	return events, total, err
}

// CanCreditPaymentOrphanEventTx evaluates direct-credit eligibility strictly on
// the caller's transaction/locked snapshot and propagates database errors.
func CanCreditPaymentOrphanEventTx(tx *gorm.DB, orphan *PaymentOrphanEvent, orderLocked *PaymentOrder) (bool, error) {
	if orphan == nil || orphan.Status != PaymentOrphanStatusPendingReview || strings.TrimSpace(orphan.ReferenceID) == "" {
		return false, nil
	}
	eventType := strings.ToLower(strings.TrimSpace(orphan.EventType))
	if eventType != "payment_callback" || strings.TrimSpace(orphan.Payload) == "" {
		return false, nil
	}
	// Hosted events have provider-specific nested signed facts. Their recovery
	// uses provider redelivery or the explicit audited manual-completion form.
	// Only these two adapters support direct payload replay here.
	if orphan.Provider != PaymentProviderAdtyBEpusdt && orphan.Provider != PaymentProviderAdtyEpay {
		return false, nil
	}
	errorText := strings.ToLower(orphan.Error)
	if strings.Contains(errorText, ErrPaymentMethodMismatch.Error()) ||
		strings.Contains(errorText, ErrPaymentAmountMismatch.Error()) ||
		strings.Contains(errorText, ErrTopUpStatusInvalid.Error()) {
		return false, nil
	}
	var order PaymentOrder
	if orderLocked != nil {
		order = *orderLocked
	} else {
		if tx == nil {
			return false, nil
		}
		var orders []PaymentOrder
		if err := tx.Select("provider", "status", "created_at", "expire_at").Where("trade_no = ?", orphan.ReferenceID).Limit(1).Find(&orders).Error; err != nil {
			return false, err
		}
		if len(orders) == 0 {
			return false, nil
		}
		order = orders[0]
	}
	if !strings.EqualFold(order.Provider, orphan.Provider) {
		return false, nil
	}
	switch order.Status {
	case common.TopUpStatusPending, common.TopUpStatusFailed, TopUpStatusCanceled, TopUpStatusReplaced:
	default:
		return false, nil
	}
	if PaymentOrderIsExpired(&order, common.GetTimestamp()) {
		return false, nil
	}
	return true, nil
}

// PaymentOrphanAutoClosesOnVerifiedCredit reports whether a later verified
// credit of the same order may mark this review row as already booked.
// Amount, method, and status mismatches stay pending so finance can still see
// the payment that did not match. A channel_deleted_unknown row closes with a
// verified credit of the same order. Cross-channel callbacks stay pending.
func PaymentOrphanAutoClosesOnVerifiedCredit(row PaymentOrphanEvent) bool {
	switch strings.ToLower(strings.TrimSpace(row.EventType)) {
	case "payment_callback", "payment_query", "team_payment_query", "channel_deleted_unknown":
	default:
		return false
	}
	errText := strings.ToLower(row.Error)
	for _, needle := range []error{ErrPaymentAmountMismatch, ErrPaymentMethodMismatch, ErrTopUpStatusInvalid} {
		msg := strings.ToLower(needle.Error())
		if msg != "" && strings.Contains(errText, msg) {
			return false
		}
	}
	return true
}

// LockPaymentOrphanTx 在事务里锁住一条事件。
func LockPaymentOrphanTx(tx *gorm.DB, id int64) (*PaymentOrphanEvent, error) {
	var rows []PaymentOrphanEvent
	if err := lockForUpdate(tx).Where("id = ?", id).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrPaymentOrphanNotFound
	}
	return &rows[0], nil
}

// LockPaymentOrphanOrderTx keeps every operator path in the canonical payment lock order:
// AdtySite (when site_id > 0) -> PaymentOrder -> AdtyTeam -> User -> PaymentOrphanEvent.
// An event with no local order can still be reviewed.
func LockPaymentOrphanOrderTx(tx *gorm.DB, id int64) (*PaymentOrphanEvent, *PaymentOrder, error) {
	var observed PaymentOrphanEvent
	if err := tx.First(&observed, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil, ErrPaymentOrphanNotFound
		}
		return nil, nil, err
	}
	if strings.TrimSpace(observed.ReferenceID) != "" {
		var observedOrder struct {
			SiteId    int
			Business  string
			Provider  string
			ChannelId int
		}
		if err := tx.Model(&PaymentOrder{}).Select("site_id", "business", "provider", "channel_id").Where("trade_no = ?", observed.ReferenceID).Limit(1).Scan(&observedOrder).Error; err != nil {
			return nil, nil, err
		}
		if observedOrder.SiteId > 0 && observedOrder.Business == AdtyBusinessOwnerMarginTopup {
			if _, tierErr := LockReadyAdtySiteTiersForShareTx(tx); tierErr != nil {
				return nil, nil, tierErr
			}
		}
		if observedOrder.SiteId > 0 {
			var site AdtySite
			if err := lockForUpdate(tx).Where("id = ?", observedOrder.SiteId).Limit(1).Find(&site).Error; err != nil {
				return nil, nil, err
			}
		}
		// Lock AdtyEpayChannel BEFORE PaymentOrder / AdtyTeam / User to match canonical
		// Lock Order #1 (AdtySite -> AdtyEpayChannel -> PaymentOrder -> AdtyTeam -> User).
		if observedOrder.Provider == PaymentProviderAdtyEpay && observedOrder.ChannelId > 0 {
			if hasCh, chErr := AdtyTableExists(tx, &AdtyEpayChannel{}); chErr != nil {
				return nil, nil, chErr
			} else if hasCh {
				var ch AdtyEpayChannel
				if err := lockForUpdate(tx).Select("id").Where("id = ?", observedOrder.ChannelId).Limit(1).Find(&ch).Error; err != nil {
					return nil, nil, err
				}
			}
		}
	}
	order, err := lockPaymentOrderTx(tx, observed.ReferenceID)
	if err != nil && err != ErrTopUpNotFound {
		return nil, nil, err
	}
	// P1-01: Acquire AdtyTeam -> User BEFORE PaymentOrphanEvent to enforce the
	// global lock order AdtySite -> PaymentOrder -> AdtyTeam -> User -> PaymentOrphanEvent.
	if order != nil {
		if order.TeamId > 0 {
			if hasTeam, tblErr := AdtyTableExists(tx, &AdtyTeam{}); tblErr != nil {
				return nil, nil, tblErr
			} else if hasTeam {
				var team AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", order.TeamId).Limit(1).Find(&team).Error; err != nil {
					return nil, nil, err
				}
			}
		}
		if order.UserId > 0 {
			var u User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", order.UserId).Limit(1).Find(&u).Error; err != nil {
				return nil, nil, err
			}
		}
	}
	orphan, err := LockPaymentOrphanTx(tx, id)
	if err != nil {
		return nil, nil, err
	}
	if orphan.ReferenceID != observed.ReferenceID || orphan.Provider != observed.Provider {
		return nil, nil, ErrAdtyIdempotencyConflict
	}
	return orphan, order, nil
}

// LockPaymentOrphanAndSiblingsForCreditTx locks the target orphan and any sibling
// pending-review payment-verification orphans for the same order in ONE id ASC query
// after locking [AdtySiteTier FOR SHARE] -> AdtySite -> AdtyEpayChannel -> PaymentOrder
// -> AdtyTeam -> User.
func LockPaymentOrphanAndSiblingsForCreditTx(tx *gorm.DB, id int64) (*PaymentOrphanEvent, []PaymentOrphanEvent, *PaymentOrder, error) {
	var observed PaymentOrphanEvent
	if err := tx.First(&observed, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil, nil, ErrPaymentOrphanNotFound
		}
		return nil, nil, nil, err
	}
	if strings.TrimSpace(observed.ReferenceID) != "" {
		var observedOrder struct {
			SiteId    int
			Business  string
			Provider  string
			ChannelId int
		}
		if err := tx.Model(&PaymentOrder{}).Select("site_id", "business", "provider", "channel_id").Where("trade_no = ?", observed.ReferenceID).Limit(1).Scan(&observedOrder).Error; err != nil {
			return nil, nil, nil, err
		}
		if observedOrder.SiteId > 0 && observedOrder.Business == AdtyBusinessOwnerMarginTopup {
			if _, tierErr := LockReadyAdtySiteTiersForShareTx(tx); tierErr != nil {
				return nil, nil, nil, tierErr
			}
		}
		if observedOrder.SiteId > 0 {
			var site AdtySite
			if err := lockForUpdate(tx).Where("id = ?", observedOrder.SiteId).Limit(1).Find(&site).Error; err != nil {
				return nil, nil, nil, err
			}
		}
		if observedOrder.Provider == PaymentProviderAdtyEpay && observedOrder.ChannelId > 0 {
			if hasCh, chErr := AdtyTableExists(tx, &AdtyEpayChannel{}); chErr != nil {
				return nil, nil, nil, chErr
			} else if hasCh {
				var ch AdtyEpayChannel
				if err := lockForUpdate(tx).Select("id").Where("id = ?", observedOrder.ChannelId).Limit(1).Find(&ch).Error; err != nil {
					return nil, nil, nil, err
				}
			}
		}
	}
	order, err := lockPaymentOrderTx(tx, observed.ReferenceID)
	if err != nil && err != ErrTopUpNotFound {
		return nil, nil, nil, err
	}
	if order != nil {
		if order.TeamId > 0 {
			if hasTeam, tblErr := AdtyTableExists(tx, &AdtyTeam{}); tblErr != nil {
				return nil, nil, nil, tblErr
			} else if hasTeam {
				var team AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", order.TeamId).Limit(1).Find(&team).Error; err != nil {
					return nil, nil, nil, err
				}
			}
		}
		if order.UserId > 0 {
			var u User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", order.UserId).Limit(1).Find(&u).Error; err != nil {
				return nil, nil, nil, err
			}
		}
	}
	var rows []PaymentOrphanEvent
	q := lockForUpdate(tx)
	if strings.TrimSpace(observed.ReferenceID) != "" {
		q = q.Where(
			"id = ? OR (reference_id = ? AND provider = ? AND status = ? AND event_type IN ? AND event_id NOT LIKE ? AND review_id = 0)",
			id,
			observed.ReferenceID,
			observed.Provider,
			PaymentOrphanStatusPendingReview,
			[]string{"payment_callback", "payment_query", "team_payment_query", "channel_deleted_unknown"},
			"reversal:%",
		)
	} else {
		q = q.Where("id = ?", id)
	}
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, nil, nil, err
	}
	var target *PaymentOrphanEvent
	siblings := make([]PaymentOrphanEvent, 0, len(rows))
	for i := range rows {
		if rows[i].ID == id {
			cp := rows[i]
			target = &cp
		} else {
			siblings = append(siblings, rows[i])
		}
	}
	if target == nil {
		return nil, nil, nil, ErrPaymentOrphanNotFound
	}
	if target.ReferenceID != observed.ReferenceID || target.Provider != observed.Provider {
		return nil, nil, nil, ErrAdtyIdempotencyConflict
	}
	return target, siblings, order, nil
}

// LockOrderPaymentOrphansForCreditTx locks the order and its pending
// payment-verification orphan rows in canonical order:
// [AdtySiteTier FOR SHARE] -> AdtySite (when site_id > 0) -> PaymentOrder -> AdtyTeam -> User -> PaymentOrphanEvent (id ASC).
func LockOrderPaymentOrphansForCreditTx(tx *gorm.DB, tradeNo, provider string, eventIDs []string) ([]PaymentOrphanEvent, *PaymentOrder, error) {
	if strings.TrimSpace(tradeNo) == "" {
		return nil, nil, nil
	}
	var peekSite struct {
		SiteId    int
		Business  string
		Provider  string
		ChannelId int
	}
	if err := tx.Model(&PaymentOrder{}).Select("site_id", "business", "provider", "channel_id").Where("trade_no = ?", tradeNo).Limit(1).Scan(&peekSite).Error; err != nil {
		return nil, nil, err
	}
	if peekSite.SiteId > 0 && peekSite.Business == AdtyBusinessOwnerMarginTopup {
		if _, tierErr := LockReadyAdtySiteTiersForShareTx(tx); tierErr != nil {
			return nil, nil, tierErr
		}
	}
	if peekSite.SiteId > 0 {
		var site AdtySite
		if err := lockForUpdate(tx).Where("id = ?", peekSite.SiteId).Limit(1).Find(&site).Error; err != nil {
			return nil, nil, err
		}
	}
	// Lock AdtyEpayChannel BEFORE PaymentOrder / AdtyTeam / User to match canonical
	// Lock Order #1 (AdtySite -> AdtyEpayChannel -> PaymentOrder -> AdtyTeam -> User).
	if peekSite.Provider == PaymentProviderAdtyEpay && peekSite.ChannelId > 0 {
		if hasCh, chErr := AdtyTableExists(tx, &AdtyEpayChannel{}); chErr != nil {
			return nil, nil, chErr
		} else if hasCh {
			var ch AdtyEpayChannel
			if err := lockForUpdate(tx).Select("id").Where("id = ?", peekSite.ChannelId).Limit(1).Find(&ch).Error; err != nil {
				return nil, nil, err
			}
		}
	}
	order, err := lockPaymentOrderTx(tx, tradeNo)
	if err != nil {
		if err == ErrTopUpNotFound {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if order != nil {
		if order.TeamId > 0 {
			if hasTeam, tblErr := AdtyTableExists(tx, &AdtyTeam{}); tblErr != nil {
				return nil, order, tblErr
			} else if hasTeam {
				var team AdtyTeam
				if err := lockForUpdate(tx).Select("id").Where("id = ?", order.TeamId).Limit(1).Find(&team).Error; err != nil {
					return nil, order, err
				}
			}
		}
		if order.UserId > 0 {
			var u User
			if err := lockForUpdate(tx).Select("id").Where("id = ?", order.UserId).Limit(1).Find(&u).Error; err != nil {
				return nil, order, err
			}
		}
	}
	hasOrphanTable, err := AdtyTableExists(tx, &PaymentOrphanEvent{})
	if err != nil {
		return nil, order, err
	}
	if !hasOrphanTable {
		return nil, order, nil
	}
	if strings.TrimSpace(provider) == "" && order != nil {
		provider = order.Provider
	}
	q := lockForUpdate(tx).Where(
		"reference_id = ? AND provider = ? AND status = ? AND event_type IN ? AND event_id NOT LIKE ? AND review_id = 0",
		tradeNo,
		provider,
		PaymentOrphanStatusPendingReview,
		[]string{"payment_callback", "payment_query", "team_payment_query", "channel_deleted_unknown"},
		"reversal:%",
	)
	if len(eventIDs) > 0 {
		q = q.Where("event_id IN ?", eventIDs)
	}
	var rows []PaymentOrphanEvent
	if err := q.Order("id ASC").Find(&rows).Error; err != nil {
		return nil, order, err
	}
	return rows, order, nil
}

// MarkPaymentOrphanCreditedTx 在补入账的同一个事务里把事件标成已入账。
func MarkPaymentOrphanCreditedTx(tx *gorm.DB, orphan *PaymentOrphanEvent, resolvedBy int, note string) error {
	now := common.GetTimestamp()
	return tx.Model(&PaymentOrphanEvent{}).Where("id = ?", orphan.ID).Updates(map[string]any{
		"status":          PaymentOrphanStatusCredited,
		"resolved_by":     resolvedBy,
		"resolved_at":     now,
		"resolution":      PaymentOrphanStatusCredited,
		"resolution_note": strings.TrimSpace(note),
		"update_time":     now,
	}).Error
}

// PaymentOrphanPayloadString 从回调参数里取一个值，数字按十进制原样转成字符串。
func PaymentOrphanPayloadString(payload map[string]any, key string) string {
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprint(typed))
	}
}

func paymentOrphanEventID(event *PaymentOrphanEvent) string {
	if eventID := strings.TrimSpace(event.EventID); eventID != "" {
		return eventID
	}
	source := strings.Join([]string{
		strings.TrimSpace(event.Provider),
		strings.TrimSpace(event.EventType),
		strings.TrimSpace(event.ReferenceID),
		strings.TrimSpace(event.SessionID),
		strings.TrimSpace(event.Payload),
	}, "|")
	return "payment_orphan_" + common.Sha1([]byte(source))
}
