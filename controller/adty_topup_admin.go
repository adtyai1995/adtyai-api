package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// QueryAdtyTopUp may credit a verified payment, so its route requires the same
// explicit write permission as manual completion, plus a one-operation step-up
// proof. Provider errors may contain credential-bearing URLs and must not reach
// API responses or audit metadata.
func QueryAdtyTopUp(c *gin.Context) {
	tradeNo := c.Param("trade_no")
	if middleware.RequireSecurityProof(c, service.AdtyTopUpQueryOperation(tradeNo)) == nil {
		return
	}
	order, err := model.GetPaymentOrderByTradeNo(tradeNo)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if order == nil {
		writeAdtyFinanceError(c, model.ErrTopUpNotFound)
		return
	}
	if !model.IsAdtyPaymentProvider(order.Provider) {
		writeAdtyFinanceError(c, model.ErrPaymentMethodMismatch)
		return
	}
	if c.GetInt("role") != common.RoleRootUser && order.SiteId != 0 {
		writeAdtyFinanceError(c, model.ErrUserQuotaPermission)
		return
	}
	var targetUser model.User
	if err := model.DB.Select("id", "role").First(&targetUser, order.UserId).Error; err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if !canManageTargetRole(c.GetInt("role"), targetUser.Role) {
		writeAdtyFinanceError(c, model.ErrUserQuotaPermission)
		return
	}
	if isAccessTokenRequest(c) && targetUser.Role >= common.RoleAdminUser {
		writeAdtyFinanceError(c, model.ErrAdminTargetSessionRequired)
		return
	}
	if _, ok := service.AdtyPaymentProviderByName(order.Provider).(service.AdtyPaymentOrderQuerier); !ok {
		common.ApiErrorT(c, "This payment provider does not support order queries")
		return
	}
	switch order.Status {
	case common.TopUpStatusSuccess:
		// A repeated request observes the committed credit without querying or
		// applying another payment to an already completed order.
	case common.TopUpStatusPending, common.TopUpStatusExpired, common.TopUpStatusFailed, model.TopUpStatusCanceled:
		if err := model.UpdateAdtyTopupOrderFields(tradeNo, map[string]any{"last_query_at": common.GetTimestamp()}); err != nil {
			common.ApiError(c, err)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
		err := service.RecoverAdtyHostedPaymentForActor(ctx, order, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c))
		cancel()
		if errors.Is(err, model.ErrAdtyOwnerTopupReview) || errors.Is(err, model.ErrTopUpStatusInvalid) {
			common.ApiErrorT(c, "Payment verified and queued for review. No balance was credited.")
			return
		}
		if errors.Is(err, model.ErrUserQuotaPermission) || errors.Is(err, model.ErrAdminTargetSessionRequired) {
			writeAdtyFinanceError(c, err)
			return
		}
		if err != nil {
			common.ApiErrorT(c, "Payment query failed. Check the provider console or try again.")
			return
		}
	default:
		writeAdtyFinanceError(c, model.ErrTopUpStatusInvalid)
		return
	}
	if err := model.DB.Select("status").Where("id = ?", order.Id).First(order).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, order.UserId, "adty.topup.query", map[string]any{
		"trade_no": tradeNo, "provider": order.Provider, "status": order.Status,
	})
	common.ApiSuccess(c, gin.H{"status": order.Status})
}

type adtyPaymentOrphanReviewView struct {
	*model.PaymentOrphanReview
	OperatorUsername string `json:"operator_username,omitempty"`
}

type adtyPaymentOrphanEventView struct {
	*model.PaymentOrphanEvent
	ResolvedByUsername string                       `json:"resolved_by_username,omitempty"`
	Review             *adtyPaymentOrphanReviewView `json:"review,omitempty"`
}

// GetPaymentOrphans 分页列出对不上的支付回调（任务 3.5）。
func GetPaymentOrphans(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	events, total, err := model.ListPaymentOrphanEventsForRole(c.Query("status"), pageInfo, c.GetInt("role") < common.RoleRootUser)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(events)*2)
	for _, ev := range events {
		if ev == nil {
			continue
		}
		ids = append(ids, ev.ResolvedBy)
		if ev.Review != nil {
			ids = append(ids, ev.Review.OperatorID)
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	items := make([]adtyPaymentOrphanEventView, 0, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		view := adtyPaymentOrphanEventView{
			PaymentOrphanEvent: ev,
			ResolvedByUsername: names[ev.ResolvedBy],
		}
		if ev.Review != nil {
			view.Review = &adtyPaymentOrphanReviewView{
				PaymentOrphanReview: ev.Review,
				OperatorUsername:    names[ev.Review.OperatorID],
			}
		}
		items = append(items, view)
	}
	writeAdtyPageSuccess(c, pageInfo, items, total)
}

// adtyFactsFromOrphan 按支付商解析 orphan 里存的回调参数，字段映射和回调相同。
func adtyFactsFromOrphan(orphan *model.PaymentOrphanEvent, method string) (model.AdtyPaymentFacts, error) {
	payload := map[string]any{}
	if err := common.UnmarshalJsonStr(orphan.Payload, &payload); err != nil {
		return model.AdtyPaymentFacts{}, model.ErrPaymentOrphanPayloadInvalid
	}
	get := func(key string) string { return model.PaymentOrphanPayloadString(payload, key) }
	parse := func(key string) (decimal.Decimal, error) {
		value, err := common.ParseBoundedDecimalString(get(key), 12, 8)
		if err != nil {
			return decimal.Zero, model.ErrPaymentOrphanPayloadInvalid
		}
		return value, nil
	}
	facts := model.AdtyPaymentFacts{Provider: orphan.Provider, Method: method, Payload: orphan.Payload, Source: model.AdtyPaymentSourceCallback}
	switch orphan.Provider {
	case model.PaymentProviderAdtyBEpusdt:
		if tt := get("trade_type"); tt != "" {
			facts.Method = tt
		}
		paid, err := parse("actual_amount")
		if err != nil {
			return facts, err
		}
		fiat, err := parse("amount")
		if err != nil {
			return facts, err
		}
		facts.PaidAmount, facts.FiatAmount, facts.PaidCurrency = paid, fiat, "USDT"
		facts.PayAddress = get("token")
		facts.GatewayTradeId = get("trade_id")
		facts.TxHash = get("block_transaction_id")
	case model.PaymentProviderAdtyEpay:
		paid, err := parse("money")
		if err != nil {
			return facts, err
		}
		facts.PaidAmount, facts.PaidCurrency = paid, "CNY"
		facts.Method = get("type")
		facts.GatewayTradeId = get("trade_no")
		facts.TxHash = get("trade_no")
		paidAt := service.AdtyEpayPaidTime(get("endtime"))
		facts.PaidAt = paidAt
		facts.PaidTimeVerified = paidAt > 0
	default:
		return facts, model.ErrPaymentOrphanNotCredit
	}
	return facts, nil
}

// CreditPaymentOrphan 按 orphan 里的回调参数补入账：金额照常核对，和标记已处理在同一个事务里，
// 加赠和返佣钩子都会执行。金额不符的不能在这里补，走手动补单。
func CreditPaymentOrphan(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if !decodeOptionalJSONBody(c, &body) {
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyPaymentOrphanCreditOperation(id, body.Note)) == nil {
		return
	}
	var order *model.PaymentOrder
	var credited int
	var alreadyDone bool
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		orphan, siblings, orderLocked, err := model.LockPaymentOrphanAndSiblingsForCreditTx(tx, id)
		if err != nil {
			return err
		}
		actorID := c.GetInt("id")
		actorRole := c.GetInt("role")
		if actorRole != common.RoleRootUser && (orderLocked == nil || orderLocked.SiteId != 0) {
			return model.ErrUserQuotaPermission
		}
		if orderLocked != nil && orderLocked.UserId == actorID {
			return model.ErrUserQuotaPermission
		}
		canCredit, canErr := model.CanCreditPaymentOrphanEventTx(tx, orphan, orderLocked)
		if canErr != nil {
			return canErr
		}
		if !canCredit {
			return model.ErrPaymentOrphanNotCredit
		}
		if orderLocked == nil {
			return model.ErrTopUpNotFound
		}
		facts, err := adtyFactsFromOrphan(orphan, orderLocked.Method)
		if err != nil {
			return err
		}
		facts.OperatorId = c.GetInt("id")
		facts.ActorRole = c.GetInt("role")
		facts.DenyAdminTarget = isAccessTokenRequest(c)
		facts.AllowReplaced = true
		alreadyDone, credited, order, err = model.CompleteAdtyTopUpTx(tx, orphan.ReferenceID, facts)
		if err != nil {
			return err
		}
		if err := model.MarkPaymentOrphanCreditedTx(tx, orphan, c.GetInt("id"), body.Note); err != nil {
			return err
		}
		if len(siblings) > 0 {
			siblingIDs := make([]int64, 0, len(siblings))
			for _, sib := range siblings {
				if model.PaymentOrphanAutoClosesOnVerifiedCredit(sib) {
					siblingIDs = append(siblingIDs, sib.ID)
				}
			}
			if len(siblingIDs) == 0 {
				return nil
			}
			now := common.GetTimestamp()
			if err := tx.Model(&model.PaymentOrphanEvent{}).
				Where("id IN ? AND status = ?", siblingIDs, model.PaymentOrphanStatusPendingReview).
				Updates(map[string]any{
					"status":          model.PaymentOrphanStatusCredited,
					"resolution":      model.PaymentOrphanStatusCredited,
					"resolution_note": strings.TrimSpace(body.Note),
					"resolved_by":     c.GetInt("id"),
					"resolved_at":     now,
					"update_time":     now,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if !alreadyDone {
		model.FinishAdtyTopUpCredit(order, credited, adtyCallerIP(c))
	}
	recordManageAudit(c, "adty.payment_orphan.credit", map[string]any{"id": id, "note": strings.TrimSpace(body.Note)})
	common.ApiSuccess(c, nil)
}

// ResolvePaymentOrphan records verified external facts and an audited disposition.
func ResolvePaymentOrphan(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var body model.PaymentOrphanReviewRequest
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// A provider reversal reallocates already-settled money across the original
	// customer/referral sources. Only an enabled Root may authorize that path;
	// ordinary finance reviewers can still record a pending review below.
	body.Status = strings.TrimSpace(body.Status)
	if body.Status == model.PaymentOrphanStatusRefunded && c.GetInt("role") != common.RoleRootUser {
		writeAdtyFinanceError(c, model.ErrUserQuotaPermission)
		return
	}
	if err := service.ValidateOrphanResolution(id, c.GetInt("id"), body); err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if middleware.RequireSecurityProof(c, service.AdtyPaymentOrphanResolveOperation(
		id, body.Status, body.TradeNo, body.ExternalAmount, body.ExternalCurrency, body.Proof, body.Note, body.DismissalReason,
	)) == nil {
		return
	}
	var review *model.PaymentOrphanReview
	if body.Status == model.PaymentOrphanStatusRefunded {
		actor := model.AdtyRefundActor{OperatorID: c.GetInt("id"), Role: c.GetInt("role"), DenyAdminTarget: isAccessTokenRequest(c)}
		var audit *model.AuditLog
		review, audit, err = service.ReconcileAdtyPaymentOrphanForActor(id, body, actor, func(link *model.PaymentOrphanReview) model.AuditLog {
			return prepareManageAudit(c, actor.OperatorID, "adty.payment_orphan.resolve", map[string]any{
				"id": id, "review_id": link.ID, "status": link.Status, "adjustment_id": link.AdjustmentID,
			})
		})
		if err != nil {
			writeAdtyFinanceError(c, err)
			return
		}
		if audit == nil {
			markIdempotentReplayNoAudit(c)
		} else {
			deliverCommittedAudits(c, []model.AuditLog{*audit})
		}
	} else {
		review, err = model.ResolvePaymentOrphanReviewForActor(id, c.GetInt("id"), c.GetInt("role"), isAccessTokenRequest(c), body)
		if err != nil {
			writeAdtyFinanceError(c, err)
			return
		}
		recordManageAudit(c, "adty.payment_orphan.resolve", map[string]any{"id": id, "review_id": review.ID, "status": review.Status})
	}
	names := loadAdtyUserDisplayMap(review.OperatorID)
	common.ApiSuccess(c, adtyPaymentOrphanReviewView{
		PaymentOrphanReview: review,
		OperatorUsername:    names[review.OperatorID],
	})
}

// ManualCompleteAdtyTopUp 手动补单：管理员在支付商后台核实到账后操作，必须填凭证和备注。
// 跳过金额核对，按下单时的面额加赠入账，实付写管理员填的凭证。
func ManualCompleteAdtyTopUp(c *gin.Context) {
	var body struct {
		Proof string `json:"proof"`
		Note  string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	body.Proof = strings.TrimSpace(body.Proof)
	body.Note = strings.TrimSpace(body.Note)
	if body.Proof == "" || body.Note == "" {
		common.ApiErrorT(c, "Proof and note are required")
		return
	}
	tradeNo := c.Param("trade_no")
	if middleware.RequireSecurityProof(c, service.AdtyTopUpManualCompleteOperation(tradeNo, body.Proof, body.Note)) == nil {
		return
	}
	existing, lookupErr := model.GetPaymentOrderByTradeNo(tradeNo)
	if lookupErr != nil {
		common.ApiError(c, lookupErr)
		return
	}
	if existing == nil {
		writeAdtyFinanceError(c, model.ErrTopUpNotFound)
		return
	}
	facts := model.AdtyPaymentFacts{
		Provider:        existing.Provider,
		Method:          existing.Method,
		TxHash:          body.Proof,
		Source:          model.AdtyPaymentSourceManual,
		Payload:         common.GetJsonString(map[string]any{"proof": body.Proof, "note": body.Note, "operator": c.GetInt("id")}),
		OperatorId:      c.GetInt("id"),
		ActorRole:       c.GetInt("role"),
		DenyAdminTarget: isAccessTokenRequest(c),
		AllowReplaced:   true,
	}
	var order *model.PaymentOrder
	var credited int
	var alreadyDone bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		lockedOrphans, lockedOrder, lockErr := model.LockOrderPaymentOrphansForCreditTx(tx, tradeNo, existing.Provider, nil)
		if lockErr != nil {
			return lockErr
		}
		if c.GetInt("role") != common.RoleRootUser {
			if lockedOrder == nil {
				return model.ErrTopUpNotFound
			}
			if lockedOrder.SiteId != 0 {
				return model.ErrUserQuotaPermission
			}
			nowUnix := common.GetTimestamp()
			if lockedOrder.Status == common.TopUpStatusExpired || model.PaymentOrderIsExpired(lockedOrder, nowUnix) {
				return model.ErrUserQuotaPermission
			}
		}
		var err error
		alreadyDone, credited, order, err = model.CompleteAdtyTopUpTx(tx, tradeNo, facts)
		if err != nil {
			return err
		}
		if order != nil && len(lockedOrphans) > 0 && (order.SiteId == 0 || c.GetInt("role") == common.RoleRootUser) {
			orphanIDs := make([]int64, 0, len(lockedOrphans))
			for _, row := range lockedOrphans {
				canClose := model.PaymentOrphanAutoClosesOnVerifiedCredit(row)
				if !canClose && c.GetInt("role") == common.RoleRootUser &&
					strings.TrimSpace(row.Error) == model.ErrTopUpStatusInvalid.Error() &&
					row.EventType == "payment_callback" && row.ReferenceID == order.TradeNo && row.Provider == order.Provider {
					callback, parseErr := adtyFactsFromOrphan(&row, order.Method)
					if parseErr == nil && order.Provider == model.PaymentProviderAdtyEpay && callback.Method != order.Method && order.ChannelId > 0 {
						// The channel row is already locked before the order. Reuse its
						// unchanged mapping without acquiring another lock out of order.
						var channel model.AdtyEpayChannel
						if err := tx.Select("id", "methods", "merchant_id", "gateway_url", "config_version").Where("id = ?", order.ChannelId).Limit(1).Find(&channel).Error; err != nil {
							return err
						}
						if method := channel.MethodByTypeCode(callback.Method); method != nil && model.AdtyEpayOrderMatchesChannelIdentity(order, &channel) {
							callback.Method = method.Method
						}
					}
					canClose = parseErr == nil && model.AdtyPaymentFactsMatchCreditedOrder(order, callback)
				}
				if canClose {
					orphanIDs = append(orphanIDs, row.ID)
				}
			}
			if len(orphanIDs) == 0 {
				return nil
			}
			now := common.GetTimestamp()
			if err := tx.Model(&model.PaymentOrphanEvent{}).
				Where("id IN ? AND status = ?", orphanIDs, model.PaymentOrphanStatusPendingReview).
				Updates(map[string]any{
					"status":          model.PaymentOrphanStatusCredited,
					"resolution":      model.PaymentOrphanStatusCredited,
					"resolution_note": body.Note,
					"resolved_by":     c.GetInt("id"),
					"resolved_at":     now,
					"update_time":     now,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	if !alreadyDone {
		order.PaidAmount, order.PaidCurrency = order.PayAmount, order.PayCurrency
		model.FinishAdtyTopUpCredit(order, credited, adtyCallerIP(c))
	}
	recordManageAuditFor(c, existing.UserId, "adty.topup.manual_complete", map[string]any{
		"trade_no": tradeNo, "proof": body.Proof, "note": body.Note, "already_done": alreadyDone,
	})
	common.ApiSuccess(c, gin.H{"already_done": alreadyDone})
}

func writeAdtyFinanceError(c *gin.Context, err error) {
	var message *common.Message
	switch {
	case errors.Is(err, model.ErrAdminTargetSessionRequired):
		denyAdtyAdminAction(c)
	case errors.Is(err, model.ErrUserQuotaPermission):
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("No permission to perform this action"))
	case errors.As(err, &message):
		common.ApiError(c, err)
	case errors.Is(err, model.ErrTopUpNotFound), errors.Is(err, model.ErrPaymentOrphanNotFound):
		common.ApiErrorT(c, "Order not found")
	case errors.Is(err, model.ErrPaymentOrphanNotCredit):
		common.ApiErrorT(c, "This event cannot be credited automatically. Check the payment and complete the order manually")
	case errors.Is(err, model.ErrPaymentOrphanPayloadInvalid):
		common.ApiErrorT(c, "The callback data of this event is incomplete")
	case errors.Is(err, model.ErrPaymentAmountMismatch):
		common.ApiErrorT(c, "The paid amount does not match the order")
	case errors.Is(err, model.ErrPaymentMethodMismatch):
		common.ApiErrorT(c, "The payment provider does not match the order")
	case errors.Is(err, model.ErrTopUpStatusInvalid):
		common.ApiErrorT(c, "The order status does not allow this operation")
	case errors.Is(err, model.ErrAdtyExternalReversalInvalid):
		common.ApiErrorT(c, "Verify the original payment and record matching reversal evidence before reconciliation")
	case errors.Is(err, model.ErrAdtyIdempotencyConflict):
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("This request was already used for another operation"))
	default:
		common.ApiError(c, err)
	}
}

type adtyGiftFulfillmentAdminItem struct {
	model.AdtyGiftFulfillment
	Username   string `json:"username"`
	SiteClosed bool   `json:"site_closed"`
}

// GetAdtyGiftFulfillments lists site gift fulfillment records for Root review (R2-039).
func GetAdtyGiftFulfillments(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	siteID := 0
	if raw := strings.TrimSpace(c.Query("site_id")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		siteID = v
	}
	rows, total, err := service.ListAdtyGiftFulfillments(c.Query("status"), siteID, pageInfo)
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	ids := make([]int, 0, len(rows))
	siteIDSet := make(map[int]struct{}, len(rows))
	siteIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserId)
		if row.SiteId > 0 {
			if _, ok := siteIDSet[row.SiteId]; !ok {
				siteIDSet[row.SiteId] = struct{}{}
				siteIDs = append(siteIDs, row.SiteId)
			}
		}
	}
	closedSites := make(map[int]bool, len(siteIDs))
	if len(siteIDs) > 0 && model.DB != nil {
		if hasSite, tblErr := model.AdtyTableExists(model.DB, &model.AdtySite{}); tblErr == nil && hasSite {
			var closedIDs []int
			if qErr := model.DB.Model(&model.AdtySite{}).
				Where("id IN ? AND status = ?", siteIDs, model.AdtySiteStatusClosed).
				Pluck("id", &closedIDs).Error; qErr == nil {
				for _, sid := range closedIDs {
					closedSites[sid] = true
				}
			}
		}
	}
	names := loadAdtyUserDisplayMap(ids...)
	items := make([]adtyGiftFulfillmentAdminItem, len(rows))
	for i, row := range rows {
		items[i] = adtyGiftFulfillmentAdminItem{
			AdtyGiftFulfillment: row,
			Username:            names[row.UserId],
			SiteClosed:          closedSites[row.SiteId],
		}
	}
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      pageInfo.Page,
		"page_size": pageInfo.PageSize,
	})
}

// PostAdtyGiftFulfillmentReview resolves a pending_review gift fulfillment record (R2-039).
func PostAdtyGiftFulfillmentReview(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("You do not have permission to perform this action."))
		return
	}
	id, ok := parseAdtyPositiveInt64Param(c, "id")
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
		Note   string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	normalizedAction := strings.ToLower(strings.TrimSpace(body.Action))
	trimmedNote := strings.TrimSpace(body.Note)
	if normalizedAction != "approve" && normalizedAction != "reject" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if normalizedAction == "reject" && trimmedNote == "" {
		common.ApiErrorT(c, "Please enter a review reason")
		return
	}
	operation := service.AdtyGiftFulfillmentReviewOperation(id, normalizedAction, trimmedNote)
	if _, err := service.BindVerificationOperation(operation); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if middleware.RequireSecurityProof(c, operation) == nil {
		return
	}
	row, fulfilled, eventID, err := service.ReviewAdtyGiftFulfillmentWithAudit(id, normalizedAction, trimmedNote, c.GetInt("id"))
	if err != nil {
		writeAdtyFinanceError(c, err)
		return
	}
	recordAdtyPreparedEvent(c, eventID)
	common.ApiSuccess(c, gin.H{
		"item":      row,
		"fulfilled": fulfilled,
	})
}
