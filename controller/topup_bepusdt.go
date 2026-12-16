package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// 从旧项目改写（任务 4.2）：按 USD 下单，站内支付窗显示地址和数量，回调以 POST JSON 为准。

type bepusdtPayRequest struct {
	Business          string  `json:"business"`
	PaymentScene      string  `json:"payment_scene"`
	Amount            int64   `json:"amount"`
	Chain             string  `json:"chain"`
	ExpectedBonusRate *string `json:"expected_bonus_rate,omitempty"`
}

// RequestBEpusdtPay 下单：报价、建单、调网关，把地址、数量、到期时间写回订单返回给前端。
func RequestBEpusdtPay(c *gin.Context) {
	var req bepusdtPayRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	req.Chain = strings.TrimSpace(req.Chain)
	if !setting.BEpusdtConfigured() || !setting.BEpusdtChainEnabled(req.Chain) || !service.IsAdtyUSDTMethod(req.Chain) {
		common.ApiErrorT(c, "This payment method is not available")
		return
	}
	userID := c.GetInt("id")
	quote, err := service.AdtyCheckoutQuote(userID, service.AdtyRequestSiteID(c), c.GetString("group"), req.Business, req.Amount, req.Chain)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.VerifyAdtyExpectedBonusRate(quote, req.ExpectedBonusRate); err != nil {
		common.ApiError(c, err)
		return
	}
	if quote.Business != model.AdtyBusinessOwnerMarginTopup {
		if err := model.ValidateTopUpQuotaCapacity(userID, int(quote.CreditQuota)); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	scene, err := service.AuthorizeAdtyPaymentScene(userID, req.PaymentScene, model.PaymentProviderAdtyBEpusdt, req.Chain, quote)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	unlockCheckout := lockAdtyUserCheckout(userID)
	defer unlockCheckout()

	reused, err := findReusablePendingOrCheckCap(c, adtyPendingReuseFilter{
		paymentScene: scene.Key,
		provider:     model.PaymentProviderAdtyBEpusdt,
		method:       req.Chain,
		quote:        quote,
	})
	if err != nil {
		writeAdtyTopUpError(c, err)
		return
	}
	if reused != nil {
		common.ApiSuccess(c, reused)
		return
	}
	timeoutSeconds := service.AdtyUSDTOrderTimeoutSeconds()
	expireAt := time.Now().Unix() + timeoutSeconds
	topUp, err := createAdtyOrder(c, adtyOrderDraft{
		paymentScene: req.PaymentScene,
		prefix:       "EPU",
		provider:     model.PaymentProviderAdtyBEpusdt,
		method:       req.Chain,
		quote:        quote,
		expireAt:     expireAt,
	})
	if err != nil {
		writeAdtyTopUpError(c, err)
		return
	}
	unlockCheckout()

	orderName := common.GetSystemName()
	if reqSite := service.AdtySiteForRequest(c); reqSite != nil {
		orderName = strings.TrimSpace(service.AdtyBrandFor(reqSite).Name)
		if orderName == "" {
			orderName = "Top-up " + topUp.TradeNo
		}
	} else if topUp.SiteId > 0 && quote.Business != model.AdtyBusinessOwnerMarginTopup {
		orderName = ""
		if site := service.AdtySiteById(topUp.SiteId); site != nil {
			orderName = strings.TrimSpace(service.AdtyBrandFor(site).Name)
		}
		if orderName == "" {
			orderName = "Top-up " + topUp.TradeNo
		}
	}

	out, err := service.DefaultAdtyCheckoutOrchestrator.ExecuteBEpusdt(c.Request.Context(), service.AdtyBEpusdtCheckoutInput{
		TradeNo:     topUp.TradeNo,
		Method:      req.Chain,
		AmountUSD:   quote.PayAmount,
		Name:        orderName,
		RedirectURL: service.AdtyPayResultURLForHost(topUp.TradeNo, quote.Business == model.AdtyBusinessOwnerMarginTopup && service.AdtyRequestSiteID(c) == 0),
		ExpireAt:    topUp.ExpireAt,
		CreatedAt:   topUp.CreatedAt,
		Replay:      false,
		VerifyOrder: true,
	})
	if err != nil {
		if errors.Is(err, service.ErrAdtyPaymentDetected) {
			recoveryOrder := topUp
			if out != nil && len(out.Fields) > 0 {
				if _, updErr := model.UpdatePendingAdtyTopupOrderCheckout(topUp.TradeNo, out.Fields); updErr != nil {
					common.SysError(common.LogText("bepusdt persist detected payment identity failed trade_no=%s: %s", topUp.TradeNo, updErr.Error()))
				} else if reloaded, loadErr := model.GetPaymentOrderByTradeNo(topUp.TradeNo); loadErr == nil && reloaded != nil {
					recoveryOrder = reloaded
				}
			}
			if recErr := service.RecoverAdtyHostedPayment(c.Request.Context(), recoveryOrder); recErr != nil {
				common.SysError(common.LogText("bepusdt immediate recovery failed trade_no=%s: %s", topUp.TradeNo, recErr.Error()))
			}
			if view, viewErr := model.GetUserPaymentOrder(topUp.TradeNo, topUp.UserId); viewErr == nil {
				sanitizePendingAdtyTopUpView(c, view, false)
				common.ApiSuccess(c, view)
				return
			}
			common.ApiErrorT(c, "A transfer has been detected. Please wait")
			return
		}
		if !service.AdtyCheckoutIsUncertainError(err) {
			if failErr := model.FailPendingAdtyTopUp(topUp.TradeNo, model.PaymentProviderAdtyBEpusdt); failErr != nil {
				common.SysError(common.LogText("bepusdt fail pending order %s failed: %s", topUp.TradeNo, failErr.Error()))
			}
		} else {
			common.SysLog(common.LogText("bepusdt uncertain checkout error keeping order pending trade_no=%s: %s", topUp.TradeNo, err.Error()))
		}
		common.ApiErrorT(c, "The payment gateway is unavailable. Please try again later")
		return
	}
	updated, err := model.UpdatePendingAdtyTopupOrderCheckout(topUp.TradeNo, out.Fields)
	if err != nil {
		cancelledRemote := false
		var cancelErr error
		if out != nil && out.Order != nil && out.Order.TradeId != "" {
			cancelCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
			cancelErr = service.CancelBEpusdtOrderContext(cancelCtx, out.Order.TradeId)
			cancelCleanup()
			if cancelErr != nil {
				common.SysError(common.LogText("bepusdt cancel order after writeback error trade_no=%s gateway_id=%s failed: %s", topUp.TradeNo, out.Order.TradeId, cancelErr.Error()))
			} else {
				cancelledRemote = true
			}
		}
		if errors.Is(cancelErr, service.ErrAdtyPaymentDetected) {
			if recoverBEpusdtDetectedAfterWriteback(c, topUp, out, true) {
				return
			}
			common.ApiErrorT(c, "A transfer has been detected. Please wait")
			return
		}
		if cancelledRemote {
			if failErr := model.FailPendingAdtyTopUp(topUp.TradeNo, model.PaymentProviderAdtyBEpusdt); failErr != nil {
				common.SysError(common.LogText("bepusdt fail pending order %s after writeback error failed: %s", topUp.TradeNo, failErr.Error()))
			}
		} else {
			recordBEpusdtWritebackUncertainOrphan(topUp, out, err, cancelErr)
			common.SysLog(common.LogText("bepusdt keeping pending order %s after writeback error without confirmed remote cancel", topUp.TradeNo))
		}
		writeAdtyTopUpError(c, err)
		return
	}
	if !updated {
		var cancelErr error
		if out != nil && out.Order != nil && out.Order.TradeId != "" {
			cancelCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
			cancelErr = service.CancelBEpusdtOrderContext(cancelCtx, out.Order.TradeId)
			cancelCleanup()
			if cancelErr != nil {
				common.SysError(common.LogText("bepusdt cancel stale order trade_no=%s gateway_id=%s failed: %s", topUp.TradeNo, out.Order.TradeId, cancelErr.Error()))
			}
		}
		if errors.Is(cancelErr, service.ErrAdtyPaymentDetected) {
			if recoverBEpusdtDetectedAfterWriteback(c, topUp, out, false) {
				return
			}
			common.ApiErrorT(c, "A transfer has been detected. Please wait")
			return
		}
		if cancelErr != nil {
			latest, loadErr := model.GetPaymentOrderByTradeNo(topUp.TradeNo)
			if loadErr != nil || latest == nil || latest.Status != common.TopUpStatusSuccess {
				recordBEpusdtWritebackUncertainOrphan(topUp, out, errors.New("order status changed before checkout writeback"), cancelErr)
			}
		}
		common.ApiErrorT(c, "Order status changed before checkout finished. Please try again")
		return
	}
	view, err := model.GetUserPaymentOrder(topUp.TradeNo, topUp.UserId)
	if err != nil {
		writeAdtyTopUpError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

// bepusdtPermanentError 是不会因为重试而好转的错误：进人工审核并回 ok，免得网关一直重发。
func bepusdtPermanentError(err error) bool {
	return errors.Is(err, model.ErrAdtyOwnerTopupReview) || errors.Is(err, model.ErrPaymentAmountMismatch) ||
		errors.Is(err, model.ErrTopUpNotFound) ||
		errors.Is(err, model.ErrPaymentMethodMismatch) ||
		errors.Is(err, model.ErrTopUpStatusInvalid) ||
		errors.Is(err, model.ErrPaymentOrphanNotCredit) ||
		errors.Is(err, model.ErrTopUpQuotaLimitExceeded) ||
		errors.Is(err, model.ErrInvalidTopUpQuota) ||
		errors.Is(err, model.ErrAdtyEpayChannelRevoked) ||
		errors.Is(err, service.ErrAdtyTeamInvalid) ||
		errors.Is(err, gorm.ErrRecordNotFound)
}

// BEpusdtTopUpNotify 处理 BEpusdt 的回调：验签、只认 status=2、入账。只看 HTTP 200 和 ok。
func BEpusdtTopUpNotify(c *gin.Context) {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 64<<10))
	if err != nil {
		adtyLogThrottledPaymentWebhookReject("bepusdt:bad_body", common.LogText("bepusdt notify rejected: body read failed"))
		c.String(http.StatusBadRequest, "fail")
		return
	}
	values := map[string]any{}
	if err := common.Unmarshal(raw, &values); err != nil || !service.VerifyBEpusdtSignature(values) {
		adtyLogThrottledPaymentWebhookReject("bepusdt:bad_sig", common.LogText("bepusdt notify rejected: bad signature or body"))
		c.String(http.StatusBadRequest, "fail")
		return
	}
	tradeNo := model.PaymentOrphanPayloadString(values, "order_id")
	status := model.PaymentOrphanPayloadString(values, "status")
	eventType := "payment.other"
	switch status {
	case "1":
		eventType = "payment.pending"
	case "2":
		eventType = "payment.succeeded"
	case "3":
		eventType = "payment.expired"
	case "4":
		eventType = "payment.canceled"
	case "5":
		eventType = "payment.confirming"
	case "6":
		eventType = "payment.failed"
	}
	if err := model.RecordAdtyVerifiedCallback(tradeNo, model.PaymentProviderAdtyBEpusdt, eventType); err != nil {
		c.String(http.StatusInternalServerError, "fail")
		return
	}
	if status == "5" {
		if err := model.RecordAdtyPaymentAttempt(tradeNo, model.PaymentProviderAdtyBEpusdt, model.AdtyPaymentSourceCallback, "confirming", 0); err != nil {
			c.String(http.StatusInternalServerError, "fail")
			return
		}
		c.String(http.StatusOK, "ok")
		return
	}
	if status != "2" {
		// 1=等待支付(每分钟推送)、3=超时、4=取消、6=确认失败，均不入账，回复 ok 避免重复推送。
		c.String(http.StatusOK, "ok")
		return
	}
	paid, errPaid := service.AdtyDecimalFromAny(values["actual_amount"])
	fiat, errFiat := service.AdtyDecimalFromAny(values["amount"])
	facts := model.AdtyPaymentFacts{
		Provider:       model.PaymentProviderAdtyBEpusdt,
		Method:         model.PaymentOrphanPayloadString(values, "trade_type"),
		PaidAmount:     paid,
		FiatAmount:     fiat,
		PaidCurrency:   "USDT",
		PayAddress:     model.PaymentOrphanPayloadString(values, "token"),
		GatewayTradeId: model.PaymentOrphanPayloadString(values, "trade_id"),
		TxHash:         model.PaymentOrphanPayloadString(values, "block_transaction_id"),
		Payload:        string(raw),
		Source:         model.AdtyPaymentSourceCallback,
	}
	if errPaid != nil || errFiat != nil {
		err = model.ErrPaymentAmountMismatch
	} else if err = service.VerifyBEpusdtCallbackMethod(c.Request.Context(), tradeNo, &facts); err == nil {
		_, err = model.CompleteAdtyTopUp(tradeNo, facts, adtyCallerIP(c))
	}
	if err == nil || errors.Is(err, model.ErrAdtyDuplicatePayment) {
		c.String(http.StatusOK, "ok")
		return
	}
	if bepusdtPermanentError(err) {
		if reviewErr := recordAdtyPaymentReview(model.PaymentProviderAdtyBEpusdt, tradeNo, facts.GatewayTradeId, string(raw), err); reviewErr != nil {
			c.String(http.StatusInternalServerError, "fail")
			return
		}
		c.String(http.StatusOK, "ok")
		return
	}
	common.SysError(common.LogText("bepusdt notify temporary failure trade_no=%s: %s", tradeNo, err.Error()))
	c.String(http.StatusInternalServerError, "fail")
}

// applyBEpusdtCheckoutFields overlays in-memory BEpusdt checkout fields onto a
// copy of base so recovery can query the gateway even when DB writeback failed.
func applyBEpusdtCheckoutFields(base *model.PaymentOrder, fields map[string]any) *model.PaymentOrder {
	if base == nil {
		return nil
	}
	cp := *base
	if len(fields) == 0 {
		return &cp
	}
	if v, ok := fields["gateway_trade_id"].(string); ok && strings.TrimSpace(v) != "" {
		cp.GatewayTradeId = strings.TrimSpace(v)
	}
	if v, ok := fields["pay_address"].(string); ok && strings.TrimSpace(v) != "" {
		cp.PayAddress = strings.TrimSpace(v)
	}
	if v, ok := fields["pay_url"].(string); ok && strings.TrimSpace(v) != "" {
		cp.PayURL = strings.TrimSpace(v)
	}
	if v, ok := fields["checkout_gateway"].(string); ok && strings.TrimSpace(v) != "" {
		cp.CheckoutGateway = strings.TrimSpace(v)
	}
	switch v := fields["pay_amount"].(type) {
	case decimal.Decimal:
		if v.IsPositive() {
			cp.PayAmount = v
		}
	case string:
		if parsed, err := decimal.NewFromString(strings.TrimSpace(v)); err == nil && parsed.IsPositive() {
			cp.PayAmount = parsed
		}
	}
	switch v := fields["expire_at"].(type) {
	case int64:
		if v > 0 {
			cp.ExpireAt = v
		}
	case int:
		if v > 0 {
			cp.ExpireAt = int64(v)
		}
	}
	return &cp
}

func recoverBEpusdtDetectedAfterWriteback(c *gin.Context, topUp *model.PaymentOrder, out *service.AdtyBEpusdtCheckoutOutput, retryWriteback bool) bool {
	if topUp == nil {
		return false
	}
	var fields map[string]any
	if out != nil {
		fields = out.Fields
	}
	recoveryOrder := applyBEpusdtCheckoutFields(topUp, fields)
	if retryWriteback && len(fields) > 0 {
		if _, updErr := model.UpdatePendingAdtyTopupOrderCheckout(topUp.TradeNo, fields); updErr != nil {
			common.SysError(common.LogText("bepusdt retry persist detected payment identity failed trade_no=%s: %s", topUp.TradeNo, updErr.Error()))
		} else if reloaded, loadErr := model.GetPaymentOrderByTradeNo(topUp.TradeNo); loadErr == nil && reloaded != nil {
			recoveryOrder = applyBEpusdtCheckoutFields(reloaded, fields)
		}
	} else if reloaded, loadErr := model.GetPaymentOrderByTradeNo(topUp.TradeNo); loadErr == nil && reloaded != nil {
		recoveryOrder = applyBEpusdtCheckoutFields(reloaded, fields)
	}
	recCtx, recCancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 10*time.Second)
	recErr := service.RecoverAdtyHostedPayment(recCtx, recoveryOrder)
	recCancel()
	if recErr != nil {
		common.SysError(common.LogText("bepusdt immediate recovery after cancel payment_detected failed trade_no=%s: %s", topUp.TradeNo, recErr.Error()))
	}
	if view, viewErr := model.GetUserPaymentOrder(topUp.TradeNo, topUp.UserId); viewErr == nil {
		sanitizePendingAdtyTopUpView(c, view, false)
		common.ApiSuccess(c, view)
		return true
	}
	return false
}

func recordBEpusdtWritebackUncertainOrphan(topUp *model.PaymentOrder, out *service.AdtyBEpusdtCheckoutOutput, writeErr, cancelErr error) {
	if topUp == nil || out == nil || out.Order == nil || strings.TrimSpace(out.Order.TradeId) == "" {
		return
	}
	payloadMap := map[string]any{
		"trade_no":         topUp.TradeNo,
		"gateway_trade_id": strings.TrimSpace(out.Order.TradeId),
		"pay_address":      strings.TrimSpace(out.Order.Address),
		"pay_amount":       out.Order.ActualAmount.String(),
		"checkout_gateway": strings.TrimSpace(out.Order.GatewayBase),
	}
	if writeErr != nil {
		payloadMap["writeback_error"] = writeErr.Error()
	}
	if cancelErr != nil {
		payloadMap["cancel_error"] = cancelErr.Error()
	}
	payloadBytes, _ := common.Marshal(payloadMap)
	errText := "checkout writeback failed without confirmed remote cancel"
	if cancelErr != nil {
		errText = errText + ": " + cancelErr.Error()
	} else if writeErr != nil {
		errText = errText + ": " + writeErr.Error()
	}
	if recErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    model.PaymentProviderAdtyBEpusdt,
		EventID:     "bepusdt-writeback-uncertain:" + topUp.TradeNo,
		EventType:   "channel_deleted_unknown",
		ReferenceID: topUp.TradeNo,
		SessionID:   strings.TrimSpace(out.Order.TradeId),
		Reason:      "BEpusdt checkout writeback failed and remote cancel could not be confirmed",
		Error:       errText,
		Payload:     string(payloadBytes),
	}); recErr != nil {
		common.SysError(common.LogText("bepusdt record writeback uncertain orphan failed trade_no=%s: %s", topUp.TradeNo, recErr.Error()))
	}
}

// recordAdtyPaymentReview 把入账失败的回调记进人工审核（充值对账页处理）。
func recordAdtyPaymentReview(provider, tradeNo, sessionID, payload string, cause error) error {
	if err := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
		Provider:    provider,
		EventType:   "payment_callback",
		ReferenceID: tradeNo,
		SessionID:   sessionID,
		Reason:      "payment requires manual review after payment succeeded",
		Error:       cause.Error(),
		Payload:     payload,
	}); err != nil {
		common.SysError(common.LogText("record payment review failed trade_no=%s: %s", tradeNo, err.Error()))
		return err
	}
	common.SysLog(common.LogText("payment queued for review provider=%s trade_no=%s: %s", provider, tradeNo, cause.Error()))
	return nil
}
