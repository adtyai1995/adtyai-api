package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 补查、连续未付、探活（任务 5.3）。都挂在充值维护任务上，只在主节点跑。

const adtyNotifyTypeEpayMaintenance = "adty_epay_maintenance"

// adtyNotifyRootAdminsWithEventID 通知超级管理员。走 notifyAdminsWithEventID，通知方式、语言、限频都按上游处理。
func adtyNotifyRootAdminsWithEventID(eventID string, render func(lang string) (string, string)) {
	notifyAdminsWithEventID(eventID, adtyNotifyTypeEpayMaintenance, func(_ int, role int, _ dto.UserSetting) bool {
		return role == common.RoleRootUser
	}, render)
}

func adtyNotifyRootAdmins(render func(lang string) (string, string)) {
	adtyNotifyRootAdminsWithEventID("", render)
}

// adtyEpayQuery 和 adtyEpayProbe 可以在测试里替换成假网关。
var (
	adtyEpayQuery = QueryAdtyEpayOrder
	adtyEpayProbe = ProbeAdtyEpayChannel
)

// ErrAdtyEpayQueryRequiresHTTPS indicates that an Epay channel cannot be queried safely
// (for example, an MD5 channel configured over plain http:// where query responses are unsigned).
var ErrAdtyEpayQueryRequiresHTTPS = errors.New("authenticated HTTPS Epay query is unavailable")

// ErrAdtyEpayOrderRefunded indicates that the gateway reported status="2" (refunded/reversed),
// which must not be silently swallowed as an ordinary unpaid order.
var ErrAdtyEpayOrderRefunded = errors.New("epay order was refunded or reversed at gateway")

// ErrAdtyEpayOrderMissingAtGateway means the gateway no longer knows an order for which it
// had already issued a trade_no. That is an unknown state, never a confirmed-unpaid one.
var ErrAdtyEpayOrderMissingAtGateway = errors.New("epay gateway no longer has an order it previously issued a trade_no for")

// ErrAdtyEpayOrderFrozen, ErrAdtyEpayOrderPreauth, and ErrAdtyEpayOrderStatusUnknown
// represent non-unpaid Epay gateway statuses (status="3" frozen, status="4" preauth,
// or any unrecognized non-"0" status) that must never be treated as confirmed unpaid.
var (
	ErrAdtyEpayOrderFrozen        = errors.New("epay order is frozen at gateway")
	ErrAdtyEpayOrderPreauth       = errors.New("epay order is pre-authorized at gateway")
	ErrAdtyEpayOrderStatusUnknown = errors.New("epay order returned unrecognized non-unpaid gateway status")
)

type epayOrderRefundedError struct {
	GatewayTradeNo string
}

func (e *epayOrderRefundedError) Error() string { return ErrAdtyEpayOrderRefunded.Error() }
func (e *epayOrderRefundedError) Unwrap() error { return ErrAdtyEpayOrderRefunded }

type epayOrderStatusError struct {
	Base           error
	RawStatus      string
	GatewayTradeNo string
}

func (e *epayOrderStatusError) Error() string {
	if e == nil || e.Base == nil {
		return ErrAdtyEpayOrderStatusUnknown.Error()
	}
	return e.Base.Error()
}

func (e *epayOrderStatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Base
}

func isAdtyEpayOrderNonUnpaidHoldError(err error) bool {
	return errors.Is(err, ErrAdtyEpayOrderFrozen) ||
		errors.Is(err, ErrAdtyEpayOrderPreauth) ||
		errors.Is(err, ErrAdtyEpayOrderStatusUnknown)
}

func epayNonUnpaidStatusError(rawStatus, gatewayTradeNo string) error {
	trimmed := strings.TrimSpace(rawStatus)
	var base error
	switch trimmed {
	case "3":
		base = ErrAdtyEpayOrderFrozen
	case "4":
		base = ErrAdtyEpayOrderPreauth
	default:
		base = ErrAdtyEpayOrderStatusUnknown
	}
	return &epayOrderStatusError{
		Base:           base,
		RawStatus:      trimmed,
		GatewayTradeNo: strings.TrimSpace(gatewayTradeNo),
	}
}

func recordEpayChannelUnverifiableOrphan(ext *model.PaymentOrder, reason string) {
	RecordAdtyGatewayUnverifiableOrphan(ext, reason)
}

// RecordAdtyGatewayUnverifiableOrphan queues a channel_deleted_unknown manual-review
// orphan when an in-flight Epay or BEpusdt order can no longer be verified remotely.
func RecordAdtyGatewayUnverifiableOrphan(ext *model.PaymentOrder, reason string) {
	if ext == nil || model.DB == nil {
		return
	}
	hasTable, err := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
	if err != nil || !hasTable {
		return
	}
	eventPrefix := "gateway-unavailable:"
	if ext.Provider == model.PaymentProviderAdtyEpay {
		eventPrefix = "epay-channel-unavailable:"
	}
	if recErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    ext.Provider,
		EventID:     eventPrefix + ext.TradeNo,
		EventType:   "channel_deleted_unknown",
		ReferenceID: ext.TradeNo,
		SessionID:   strings.TrimSpace(ext.GatewayTradeId),
		Reason:      reason,
		Error:       reason,
	}); recErr != nil {
		common.SysError(common.LogText("failed to record channel_deleted_unknown orphan trade_no=%s: %s", ext.TradeNo, recErr.Error()))
	}
}

func adtyEpayChannelQueryError(channel *model.AdtyEpayChannel) error {
	if channel == nil || channel.Status == model.AdtyEpayStatusRevoked || strings.TrimSpace(channel.MerchantId) == "" || !channel.HasCredentials() {
		return ErrAdtyEpayQueryRequiresHTTPS
	}
	endpoint, err := url.Parse(strings.TrimSpace(channel.GatewayURL))
	if err != nil || endpoint == nil || endpoint.Host == "" || endpoint.User != nil {
		return ErrAdtyEpayQueryRequiresHTTPS
	}
	if channel.IsRSA() {
		// RSA v2 query responses carry platform RSA signatures and timestamps, so http:// or https:// is verifiable.
		if endpoint.Scheme != "https" && endpoint.Scheme != "http" {
			return ErrAdtyEpayQueryRequiresHTTPS
		}
		return nil
	}
	if endpoint.Scheme != "https" {
		return ErrAdtyEpayQueryRequiresHTTPS
	}
	return nil
}

func adtyEpayChannelHTTPSQueryable(channel *model.AdtyEpayChannel) bool {
	return adtyEpayChannelQueryError(channel) == nil
}

const (
	adtyEpayPendingScanLimit        = 50
	adtyEpayTerminalScanLimit       = 20
	adtyEpayTerminalRecentBackoff   = 600  // 10 min for terminal orders < 1h old
	adtyEpayTerminalExtendedBackoff = 1800 // 30 min for older terminal orders
)

// runAdtyEpayFollowUpQueries 找下单超过 query_after_seconds 的易支付订单去查单。
// 未过期的 pending 订单独占优先通道每分钟补查；终态订单与超期团队订单按退避频率在次级批次补查，
// 并在 SQL 层排除已有非 dismissed 异常单与无有效网关的通道，避免队头饿死在途 pending 订单。
func runAdtyEpayFollowUpQueries(now int64) {
	runAdtyEpayFollowUpQueriesWithContext(adtyBackgroundContext(), now)
}

func runAdtyEpayFollowUpQueriesWithContext(parentCtx context.Context, now int64) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() != nil {
		return
	}
	after := int64(adty_setting.GetEpaySetting().QueryAfterSeconds)
	if after <= 0 {
		after = 120
	}
	grace := int64(adty_setting.GetEpaySetting().ExpiredQuerySeconds)
	if grace < 0 {
		grace = 0
	}
	canceledFailedWindow := max(grace, int64(3600))
	teamLookbackWindow := max(canceledFailedWindow, int64(7*24*60*60))
	hasOrphanTable, err := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
	if err != nil {
		common.SysError(common.LogText("epay follow-up check orphan table: %s", err.Error()))
		return
	}
	hasChannelTable, err := model.AdtyTableExists(model.DB, &model.AdtyEpayChannel{})
	if err != nil {
		common.SysError(common.LogText("epay follow-up check channel table: %s", err.Error()))
		return
	}
	applyCommonFilters := func(q *gorm.DB) *gorm.DB {
		if hasChannelTable {
			q = q.Joins(
				"JOIN adty_epay_channels c ON c.id = a.channel_id AND TRIM(c.gateway_url) <> '' AND c.status <> ? AND (c.config_version <= 0 OR a.channel_config_version = c.config_version) AND (COALESCE(a.team_id, 0) > 0 OR UPPER(TRIM(c.sign_type)) = ? OR LOWER(TRIM(c.gateway_url)) LIKE 'https://%')",
				model.AdtyEpayStatusRevoked, model.AdtyEpaySignTypeRSA,
			)
		}
		if hasOrphanTable {
			q = q.Where(
				"NOT EXISTS (SELECT 1 FROM adty_payment_orphan_events o WHERE o.reference_id = a.trade_no AND o.provider = a.provider AND o.status <> ? AND NOT (o.status = ? AND (o.event_type = 'team_payment_query' OR o.event_id LIKE 'team-query:%')))",
				model.PaymentOrphanStatusDismissed, model.PaymentOrphanStatusPendingReview,
			)
		}
		return q
	}

	var pendingExts []model.PaymentOrder
	pendingQ := model.DB.Table("payment_orders AS a").Select("a.*").
		Where("a.provider = ? AND a.channel_id > 0 AND a.created_at <= ? AND a.last_query_at <= ? AND a.status = ? AND (a.expire_at = 0 OR a.expire_at > ?)",
			model.PaymentProviderAdtyEpay, now-after, now-60, common.TopUpStatusPending, now)
	if err := applyCommonFilters(pendingQ).Order("a.last_query_at, a.id").Limit(adtyEpayPendingScanLimit).Scan(&pendingExts).Error; err != nil {
		common.SysError(common.LogText("epay follow-up pending query scan: %s", err.Error()))
		return
	}

	var terminalExts []model.PaymentOrder
	teamRetryClause := ""
	terminalArgs := []any{
		model.PaymentProviderAdtyEpay, now - after,
		common.TopUpStatusPending, now, now - grace,
		common.TopUpStatusExpired, now, now - grace,
		[]string{model.TopUpStatusCanceled, common.TopUpStatusFailed}, now - canceledFailedWindow,
		now - teamLookbackWindow, []string{common.TopUpStatusPending, common.TopUpStatusExpired}, now,
	}
	if hasOrphanTable {
		teamRetryClause = " OR EXISTS (SELECT 1 FROM adty_payment_orphan_events o WHERE o.reference_id = a.trade_no AND o.provider = a.provider AND o.status = ? AND (o.event_type = 'team_payment_query' OR o.event_id LIKE 'team-query:%'))"
		terminalArgs = append(terminalArgs, model.PaymentOrphanStatusPendingReview)
	}
	terminalArgs = append(terminalArgs,
		now,
		now-3600, now-adtyEpayTerminalRecentBackoff,
		now-adtyEpayTerminalExtendedBackoff,
	)
	terminalQ := model.DB.Table("payment_orders AS a").Select("a.*").
		Where(`a.provider = ? AND a.channel_id > 0 AND a.created_at <= ? AND (
			(a.status = ? AND a.expire_at > 0 AND a.expire_at <= ? AND a.expire_at > ?) OR
			(a.status = ? AND a.expire_at <= ? AND a.expire_at > ?) OR
			(a.status IN ? AND a.created_at >= ?) OR
			(a.team_id > 0 AND a.created_at >= ? AND a.status IN ? AND (a.expire_at = 0 OR (a.expire_at <= ? AND a.last_query_at < a.expire_at)`+teamRetryClause+`))
		) AND (
			a.last_query_at = 0 OR
			(a.team_id > 0 AND a.expire_at > 0 AND a.expire_at <= ? AND a.last_query_at < a.expire_at) OR
			(a.created_at >= ? AND a.last_query_at <= ?) OR
			a.last_query_at <= ?
		)`, terminalArgs...)
	if err := applyCommonFilters(terminalQ).Order("a.last_query_at, a.id").Limit(adtyEpayTerminalScanLimit).Scan(&terminalExts).Error; err != nil {
		common.SysError(common.LogText("epay follow-up terminal query scan: %s", err.Error()))
	}

	exts := make([]model.PaymentOrder, 0, len(pendingExts)+len(terminalExts))
	seen := make(map[string]struct{}, len(pendingExts)+len(terminalExts))
	for _, ext := range pendingExts {
		seen[ext.TradeNo] = struct{}{}
		exts = append(exts, ext)
	}
	for _, ext := range terminalExts {
		if _, dup := seen[ext.TradeNo]; dup {
			continue
		}
		exts = append(exts, ext)
	}
	for _, ext := range exts {
		if parentCtx.Err() != nil {
			break
		}
		if ext.ChannelId <= 0 {
			continue
		}
		// Atomically advance last_query_at up front so transient credit errors,
		// restricted fund writes, or orphan conflicts back off cleanly instead
		// of re-pinning the head of the scan queue on every tick (R13-P2-03).
		claimed := model.DB.WithContext(parentCtx).Model(&model.PaymentOrder{}).
			Where("id = ? AND last_query_at = ?", ext.Id, ext.LastQueryAt).
			Update("last_query_at", now)
		if claimed.Error != nil {
			common.SysError(common.LogText("epay follow-up claim failed trade_no=%s: %s", ext.TradeNo, claimed.Error.Error()))
			continue
		}
		if claimed.RowsAffected == 0 {
			continue
		}
		channel, chErr := model.GetAdtyEpayChannel(ext.ChannelId)
		if chErr != nil || channel == nil || strings.TrimSpace(channel.GatewayURL) == "" || !model.AdtyEpayOrderMatchesChannelMerchantGateway(&ext, channel) || (channel.ConfigVersion > 0 && ext.ChannelConfigVersion != channel.ConfigVersion) {
			continue
		}
		httpsQueryable := adtyEpayChannelHTTPSQueryable(channel)
		ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
		facts, err := (adtyEpayProvider{}).Query(ctx, &ext)
		cancel()
		legacy := ext.TeamId > 0 && ext.ExpireAt == 0
		deadline := ext.ExpireAt
		if legacy {
			deadline = AdtyEpayExpiry(ext.CreatedAt)
		}
		if errors.Is(err, errEpayOrderAbsent) {
			err = nil
		}
		finalTeamCheck := ext.TeamId > 0 && (legacy || now >= deadline)
		if err != nil && errors.Is(err, ErrAdtyEpayOrderRefunded) {
			if reviewErr := recordAdtyEpayRefundedOrphan(&ext, err); reviewErr != nil {
				continue
			}
		} else if err != nil && isAdtyEpayOrderNonUnpaidHoldError(err) {
			if reviewErr := recordAdtyEpayNonUnpaidStatusOrphan(&ext, err); reviewErr != nil {
				continue
			}
		} else if err != nil && errors.Is(err, ErrAdtyEpayOrderMissingAtGateway) {
			// 只对仍待付的订单排人工复核；已终态的订单不再制造复核噪音。
			if ext.Status == common.TopUpStatusPending {
				RecordAdtyGatewayUnverifiableOrphan(&ext, "Epay gateway no longer has an order it previously issued a trade_no for")
			}
		} else if err != nil && finalTeamCheck && httpsQueryable {
			if reviewErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
				Provider: ext.Provider, EventID: "team-query:" + ext.TradeNo, EventType: "team_payment_query",
				ReferenceID: ext.TradeNo, SessionID: ext.GatewayTradeId,
				Reason: "Team payment could not be verified", Error: err.Error(),
			}); reviewErr != nil {
				continue
			}
		}
		if err != nil || facts == nil {
			outcome := "unpaid"
			if err != nil {
				outcome = "failed"
				if errors.Is(err, ErrAdtyEpayQueryRequiresHTTPS) {
					common.SysLog(common.LogText("epay follow-up query unavailable trade_no=%s channel_id=%d: %s", ext.TradeNo, ext.ChannelId, err.Error()))
				}
				if errors.Is(err, ErrAdtyEpayOrderRefunded) || isAdtyEpayOrderNonUnpaidHoldError(err) {
					outcome = "rejected"
				} else if !finalTeamCheck && (errors.Is(err, model.ErrPaymentMethodMismatch) || errors.Is(err, model.ErrPaymentAmountMismatch)) {
					if reviewErr := adtyQueuePaymentReview(ext.TradeNo, strings.TrimSpace(ext.GatewayTradeId), err.Error(), ""); reviewErr != nil {
						continue
					}
					outcome = "rejected"
				}
			}
			if recordErr := model.RecordAdtyPaymentAttempt(ext.TradeNo, ext.Provider, model.AdtyPaymentSourceQuery, outcome, 0); recordErr != nil {
				common.SysError("payment attempt history could not be recorded")
				continue
			}
		} else {
			alreadyDone, credited, frozen, creditErr := completeAdtyRecoveredTopUpWithOrphans(&ext, *facts, "Recovered by epay order query")
			if creditErr != nil {
				common.SysLog(common.LogText("epay follow-up credit failed trade_no=%s: %s", ext.TradeNo, creditErr.Error()))
				if isPermanentAdtyTopUpCreditReject(creditErr) {
					encodedFacts, _ := common.Marshal(facts)
					if reviewErr := adtyQueuePaymentReview(ext.TradeNo, facts.GatewayTradeId, creditErr.Error(), string(encodedFacts)); reviewErr != nil {
						continue
					}
					if recordErr := model.RecordAdtyPaymentAttempt(ext.TradeNo, ext.Provider, model.AdtyPaymentSourceQuery, "rejected", 0); recordErr != nil {
						common.SysError("payment attempt history could not be recorded")
						continue
					}
				} else {
					continue
				}
			} else if !alreadyDone {
				model.FinishAdtyTopUpCredit(frozen, credited, "")
			}
		}
		if legacy {
			if err := model.UpdateAdtyTopupOrderFields(ext.TradeNo, map[string]any{"expire_at": deadline}); err != nil {
				common.SysError(common.LogText("epay follow-up checkpoint failed trade_no=%s: %s", ext.TradeNo, err.Error()))
			}
		}
	}
}

// recordAdtyEpayRefundedOrphan persists an Epay status=2 refunded query finding
// with the canonical "reversal:" prefix and "payment_reversal" event type so
// late-callback credit blocks, orphan credit protection, manual-refund external
// exposure X, and reconcile_orphan_id binding all engage properly (R5-P1-05).
func recordAdtyEpayRefundedOrphan(ext *model.PaymentOrder, err error) error {
	if ext == nil || model.DB == nil {
		return nil
	}
	hasTable, tblErr := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
	if tblErr != nil || !hasTable {
		return tblErr
	}
	sessionID := strings.TrimSpace(ext.GatewayTradeId)
	payload := ""
	var refundedErr *epayOrderRefundedError
	if errors.As(err, &refundedErr) && strings.TrimSpace(refundedErr.GatewayTradeNo) != "" {
		sessionID = strings.TrimSpace(refundedErr.GatewayTradeNo)
	}
	if encoded, mErr := common.Marshal(map[string]any{
		"gateway_trade_no": sessionID,
		"raw_status":       "2",
		"trade_no":         ext.TradeNo,
	}); mErr == nil {
		payload = string(encoded)
	}
	if reviewErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    ext.Provider,
		EventID:     "reversal:epay-query:" + ext.TradeNo,
		EventType:   "payment_reversal",
		ReferenceID: ext.TradeNo,
		SessionID:   sessionID,
		Reason:      "Epay gateway query reported order refunded (status=2)",
		Error:       err.Error(),
		Payload:     payload,
	}); reviewErr != nil {
		common.SysError(common.LogText("record epay refunded reversal failed trade_no=%s: %s", ext.TradeNo, reviewErr.Error()))
		return reviewErr
	}
	return nil
}

// recordAdtyEpayNonUnpaidStatusOrphan persists a manual-review orphan when Epay
// reports status="3" (frozen), status="4" (preauth), or any unrecognized non-"0"
// status so the order is never silently canceled, expired, counted toward unpaid_streak,
// or allowed to regenerate team checkout submit links (R8-P1-04).
func recordAdtyEpayNonUnpaidStatusOrphan(ext *model.PaymentOrder, err error) error {
	if ext == nil || model.DB == nil {
		return nil
	}
	hasTable, tblErr := model.AdtyTableExists(model.DB, &model.PaymentOrphanEvent{})
	if tblErr != nil || !hasTable {
		return tblErr
	}
	sessionID := strings.TrimSpace(ext.GatewayTradeId)
	rawStatus := ""
	var statusErr *epayOrderStatusError
	if errors.As(err, &statusErr) {
		if strings.TrimSpace(statusErr.GatewayTradeNo) != "" {
			sessionID = strings.TrimSpace(statusErr.GatewayTradeNo)
		}
		rawStatus = strings.TrimSpace(statusErr.RawStatus)
	}
	reason := "Epay gateway query reported non-unpaid hold status"
	switch rawStatus {
	case "3":
		reason = "Epay gateway query reported order frozen (status=3)"
	case "4":
		reason = "Epay gateway query reported order pre-authorized (status=4)"
	default:
		if rawStatus != "" {
			reason = fmt.Sprintf("Epay gateway query reported unrecognized non-unpaid status (status=%s)", rawStatus)
		}
	}
	payload := ""
	if encoded, mErr := common.Marshal(map[string]any{
		"gateway_trade_no": sessionID,
		"raw_status":       rawStatus,
		"trade_no":         ext.TradeNo,
	}); mErr == nil {
		payload = string(encoded)
	}
	if reviewErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    ext.Provider,
		EventID:     "epay-status:" + ext.TradeNo,
		EventType:   "payment_query",
		ReferenceID: ext.TradeNo,
		SessionID:   sessionID,
		Reason:      reason,
		Error:       err.Error(),
		Payload:     payload,
	}); reviewErr != nil {
		common.SysError(common.LogText("record epay non-unpaid status orphan failed trade_no=%s status=%s: %s", ext.TradeNo, rawStatus, reviewErr.Error()))
		return reviewErr
	}
	return nil
}

func adtyQueuePaymentReview(tradeNo, sessionID, cause, payload string) error {
	if err := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    model.PaymentProviderAdtyEpay,
		EventID:     "hosted-query:" + tradeNo,
		EventType:   "payment_query",
		ReferenceID: tradeNo,
		SessionID:   sessionID,
		Reason:      "payment requires manual review after payment succeeded",
		Error:       cause,
		Payload:     payload,
	}); err != nil {
		common.SysError(common.LogText("record payment review failed trade_no=%s: %s", tradeNo, err.Error()))
		return err
	}
	return nil
}

// The caller holds the channel and order locks. Notification runs only after commit.
func recordAdtyEpayUnpaidTx(tx *gorm.DB, order *model.PaymentOrder, channel *model.AdtyEpayChannel) (func(), error) {
	if order.UnpaidCounted || (order.Status != model.TopUpStatusCanceled && order.Status != common.TopUpStatusExpired) ||
		!model.AdtyEpayOrderMatchesChannelIdentity(order, channel) || channel.Status == model.AdtyEpayStatusRevoked {
		return nil, nil
	}
	hasOrphans, err := model.AdtyTableExists(tx, &model.PaymentOrphanEvent{})
	if err != nil {
		return nil, err
	}
	if hasOrphans {
		var count int64
		err := tx.Model(&model.PaymentOrphanEvent{}).Where("provider = ? AND reference_id = ? AND event_type IN ? AND event_id NOT LIKE ? AND status <> ?",
			order.Provider, order.TradeNo, []string{"payment_callback", "payment_query"}, "reversal:%", model.PaymentOrphanStatusDismissed).Count(&count).Error
		if err != nil || count > 0 {
			return nil, err
		}
	}
	moved, name, streak, err := model.IncrementAdtyEpayUnpaidTx(tx, channel, adty_setting.GetEpaySetting().UnpaidThreshold)
	if err != nil {
		return nil, err
	}
	if err := tx.Model(order).Update("unpaid_counted", true).Error; err != nil {
		return nil, err
	}
	order.UnpaidCounted = true
	if !moved {
		return nil, nil
	}
	return func() {
		model.RecordOperationAuditLog(0, common.RoleRootUser, "Payment channel "+name+" moved to maintenance after unpaid orders", "", "adty.epay_channel.maintenance",
			map[string]any{"id": channel.Id, "reason": model.AdtyEpayReasonUnpaid, "streak": streak}, nil, nil)
		eventID := fmt.Sprintf("epay_maintenance:%d:%d", channel.Id, time.Now().UnixNano())
		adtyNotifyRootAdminsWithEventID(eventID, func(lang string) (string, string) {
			args := map[string]any{"Name": name, "Count": streak}
			return i18n.Translate(lang, i18n.MsgAdtyEpayMaintenanceSubject, args), i18n.Translate(lang, i18n.MsgAdtyEpayMaintenanceBody, args)
		})
	}, nil
}

// runAdtyEpayProbes 探活（默认关）：失败标维护（原因 probe）；原因是 probe 的通道连续 3 次正常就恢复。
// 手动设的维护不自动恢复。
func runAdtyEpayProbes(now int64) {
	runAdtyEpayProbesWithContext(adtyBackgroundContext(), now)
}

func runAdtyEpayProbesWithContext(parentCtx context.Context, now int64) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() != nil {
		return
	}
	setting := adty_setting.GetEpaySetting()
	if !setting.ProbeEnabled {
		return
	}
	interval := int64(max(setting.ProbeIntervalMinutes, 1)) * 60
	channels, err := model.ListAdtyEpayChannels()
	if err != nil {
		return
	}
	for i := range channels {
		if parentCtx.Err() != nil {
			break
		}
		channel := &channels[i]
		if channel.ProbeMode == "off" || channel.ProbeMode == "" || !channel.HasCredentials() || now-channel.LastProbeAt < interval {
			continue
		}
		probeable := channel.Status == model.AdtyEpayStatusEnabled ||
			(channel.Status == model.AdtyEpayStatusMaintenance && channel.StatusReason == model.AdtyEpayReasonProbe)
		if !probeable {
			continue
		}
		ctx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
		err := adtyEpayProbe(ctx, channel)
		cancel()
		if err != nil {
			safeErr := common.SanitizeOutboundError(err, channel.MerchantKey, channel.MerchantPrivateKey)
			common.SysLog(common.LogText("epay probe failed channel_id=%d name=%s mode=%s: %s", channel.Id, channel.Name, channel.ProbeMode, safeErr.Error()))
			_, _, _ = model.ApplyAdtyEpayProbeResult(channel.Id, channel.ConfigVersion, now, false)
			continue
		}
		restored, okCount, applyErr := model.ApplyAdtyEpayProbeResult(channel.Id, channel.ConfigVersion, now, true)
		if applyErr == nil && restored {
			common.SysLog(common.LogText("epay probe restored channel_id=%d name=%s after %d consecutive successes", channel.Id, channel.Name, okCount))
		}
	}
}

// adtyEpayCanTake 说明有没有通道能接这种方式和这个金额（钱包页的可用性）。
func adtyEpayCanTake(method string, payCNY decimal.Decimal) bool {
	_, _, err := PickAdtyEpayChannel(method, payCNY, "pc", nil, time.Now().Unix())
	return err == nil
}

type adtyEpayProvider struct{}

func (adtyEpayProvider) Name() string { return AdtyProviderEpay }

func (adtyEpayProvider) Methods() []AdtyMethodInfo {
	channels, err := model.ListAdtyEpayChannels()
	available := map[string]bool{}
	if err == nil {
		for i := range channels {
			if channels[i].Status != model.AdtyEpayStatusEnabled || !channels[i].HasCredentials() {
				continue
			}
			for _, m := range channels[i].Methods {
				if m.Enabled {
					available[m.Method] = true
				}
			}
		}
	}
	out := make([]AdtyMethodInfo, 0, len(AdtyEpayMethods))
	for _, method := range AdtyEpayMethods {
		out = append(out, AdtyMethodInfo{Id: method, Kind: "epay", Currency: "CNY", Available: available[method]})
	}
	return out
}

func (adtyEpayProvider) AvailableFor(method string, quote *AdtyQuote) bool {
	return quote != nil && adtyEpayCanTake(method, quote.PayAmount)
}

// Cancel 取消易支付订单前，先通过远端查单确认网关确实未付款（ISS-R1-0010 / C-P2-09）。
// 网关返回已支付时返回 ErrAdtyPaymentDetected；网关失败、不可达，或 MD5 通道为明文 http:// 导致无法执行安全远端核验时，
// 显式记录日志并返回错误以中止本地取消，绝不静默跳过远端核验。
func (adtyEpayProvider) Cancel(ext *model.PaymentOrder) error {
	if ext == nil || ext.Provider != model.PaymentProviderAdtyEpay || ext.ChannelId <= 0 {
		return nil
	}
	channel, err := model.GetAdtyEpayChannel(ext.ChannelId)
	if err != nil {
		if errors.Is(err, model.ErrAdtyEpayChannelNotFound) {
			common.SysError(common.LogText("epay cancel blocked because channel was deleted trade_no=%s channel_id=%d", ext.TradeNo, ext.ChannelId))
			recordEpayChannelUnverifiableOrphan(ext, "Epay channel was deleted before cancel verification")
			return fmt.Errorf("epay cancel blocked without verified remote query: %w", err)
		}
		return err
	}
	if channel.Status == model.AdtyEpayStatusRevoked {
		common.SysError(common.LogText("epay cancel blocked because channel was revoked trade_no=%s channel_id=%d", ext.TradeNo, ext.ChannelId))
		recordEpayChannelUnverifiableOrphan(ext, "Epay channel credentials were revoked before cancel verification")
		return fmt.Errorf("epay cancel blocked because channel was revoked: %w", model.ErrAdtyEpayChannelRevoked)
	}
	if !model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, channel) {
		common.SysError(common.LogText("epay cancel blocked because channel merchant or gateway changed trade_no=%s channel_id=%d", ext.TradeNo, ext.ChannelId))
		recordEpayChannelUnverifiableOrphan(ext, "Epay channel merchant or gateway changed before cancel verification")
		return fmt.Errorf("epay cancel blocked because channel merchant or gateway changed: %w", model.ErrPaymentMethodMismatch)
	}
	if channel.ConfigVersion > 0 && ext.ChannelConfigVersion != channel.ConfigVersion {
		common.SysError(common.LogText("epay cancel blocked because channel config version changed trade_no=%s channel_id=%d order_ver=%d ch_ver=%d",
			ext.TradeNo, ext.ChannelId, ext.ChannelConfigVersion, channel.ConfigVersion))
		recordEpayChannelUnverifiableOrphan(ext, "Epay channel signing credentials or configuration changed before cancel verification")
		return fmt.Errorf("epay cancel blocked because channel configuration changed: %w", model.ErrPaymentMethodMismatch)
	}
	if queryErr := adtyEpayChannelQueryError(channel); queryErr != nil {
		common.SysError(common.LogText("epay cancel blocked without verified remote query trade_no=%s channel_id=%d gateway=%s sign_type=%s: %s",
			ext.TradeNo, ext.ChannelId, channel.GatewayURL, channel.EffectiveSignType(), queryErr.Error()))
		recordEpayChannelUnverifiableOrphan(ext, "Epay channel cannot be queried safely before cancel verification")
		return queryErr
	}
	ctx, cancel := context.WithTimeout(adtyBackgroundContext(), 8*time.Second)
	defer cancel()
	facts, err := (adtyEpayProvider{}).Query(ctx, ext)
	if err != nil {
		if errors.Is(err, ErrAdtyEpayOrderRefunded) {
			_ = recordAdtyEpayRefundedOrphan(ext, err)
		} else if isAdtyEpayOrderNonUnpaidHoldError(err) {
			_ = recordAdtyEpayNonUnpaidStatusOrphan(ext, err)
		} else if errors.Is(err, ErrAdtyEpayOrderMissingAtGateway) {
			recordEpayChannelUnverifiableOrphan(ext, "Epay gateway no longer has an order it previously issued a trade_no for")
		}
		common.SysLog(common.LogText("epay cancel query failed trade_no=%s channel_id=%d: %s", ext.TradeNo, ext.ChannelId, err.Error()))
		return err
	}
	if facts != nil {
		return ErrAdtyPaymentDetected
	}
	return nil
}

// ErrAdtyEpayChannelConfigChanged reports that an order's frozen Epay channel
// credentials/gateway/config version no longer matches the channel's current
// configuration, so remote query cannot verify this order against the current
// channel (distinct from model.ErrPaymentMethodMismatch returned on actual
// gateway fact conflicts so unpaid orders never generate false payment_query orphans).
var ErrAdtyEpayChannelConfigChanged = errors.New("epay channel configuration changed")

func (adtyEpayProvider) Query(ctx context.Context, ext *model.PaymentOrder) (*model.AdtyPaymentFacts, error) {
	if ext == nil || ext.Provider != model.PaymentProviderAdtyEpay {
		return nil, model.ErrPaymentMethodMismatch
	}
	channel, err := model.GetAdtyEpayChannel(ext.ChannelId)
	if err != nil {
		return nil, err
	}
	if channel.Status == model.AdtyEpayStatusRevoked {
		return nil, common.NewMessage("This payment channel's credentials have been revoked")
	}
	if !model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, channel) {
		return nil, fmt.Errorf("channel merchant or gateway changed: %w", ErrAdtyEpayChannelConfigChanged)
	}
	if channel.ConfigVersion > 0 && ext.ChannelConfigVersion != channel.ConfigVersion {
		return nil, fmt.Errorf("channel configuration changed: %w", ErrAdtyEpayChannelConfigChanged)
	}
	if queryErr := adtyEpayChannelQueryError(channel); queryErr != nil {
		return nil, queryErr
	}
	result, err := adtyEpayQuery(ctx, channel, ext.TradeNo)
	if err != nil {
		if errors.Is(err, errEpayOrderAbsent) {
			// 网关从未给过 trade_no 的订单（例如 submit 模式下用户还没跳转），网关查不到属于正常未付。
			// 网关已经签发过 trade_no 却查不到，是网关侧状态丢失/清理，属于未知态，不能当作确认未付。
			if strings.TrimSpace(ext.GatewayTradeId) != "" {
				return nil, ErrAdtyEpayOrderMissingAtGateway
			}
			return nil, nil
		}
		return nil, err
	}
	if result == nil || result.OutTradeNo != ext.TradeNo {
		return nil, model.ErrPaymentMethodMismatch
	}
	// Enforce merchant ID match whenever the gateway includes pid in query responses;
	// many real Epay v1/v2 query endpoints omit pid on the response payload.
	if merchantID := strings.TrimSpace(result.MerchantId); merchantID != "" && merchantID != strings.TrimSpace(channel.MerchantId) {
		return nil, model.ErrPaymentMethodMismatch
	}
	if result.Refunded || strings.TrimSpace(result.RawStatus) == "2" {
		return nil, &epayOrderRefundedError{GatewayTradeNo: strings.TrimSpace(result.GatewayTradeNo)}
	}
	if !result.Paid {
		if strings.TrimSpace(result.RawStatus) == "0" {
			return nil, nil
		}
		return nil, epayNonUnpaidStatusError(result.RawStatus, result.GatewayTradeNo)
	}
	method := channel.MethodByTypeCode(result.TypeCode)
	if method == nil || method.Method != ext.Method || strings.TrimSpace(result.GatewayTradeNo) == "" || ext.GatewayTradeId != "" && ext.GatewayTradeId != result.GatewayTradeNo {
		return nil, model.ErrPaymentMethodMismatch
	}
	return &model.AdtyPaymentFacts{
		Provider: ext.Provider, Method: ext.Method, PaidAmount: result.MoneyCNY, PaidCurrency: "CNY",
		PaidAt: result.PaidAt, PaidTimeVerified: result.PaidAt > 0, GatewayTradeId: result.GatewayTradeNo, TxHash: result.GatewayTradeNo, Source: model.AdtyPaymentSourceQuery,
	}, nil
}
