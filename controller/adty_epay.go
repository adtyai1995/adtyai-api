package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// 易支付多通道下单和回调（任务 5.2）。

var (
	adtyEpayMaxAttempts            = service.AdtyEpayMaxPickAttempts
	errAdtyEpayCrossChannelMismatch = errors.New("order belongs to another channel")
)

// adtyEpayTimeouts 返回单通道时限和总时限，委托给共享编排器以与团队下单保持一致。
func adtyEpayTimeouts() (perChannel, total time.Duration, err error) {
	return service.AdtyEpayCheckoutTimeouts()
}

type adtyEpayPayRequest struct {
	Business          string  `json:"business"`
	PaymentScene      string  `json:"payment_scene"`
	Amount            int64   `json:"amount"`
	Method            string  `json:"method"`
	PaymentMethod     string  `json:"payment_method"`
	Device            string  `json:"device"`
	ChannelId         int     `json:"channel_id"` // 客户在钱包选的通道；0 表示自动挑
	ExcludeChannelIds []int   `json:"exclude_channel_ids"`
	ExpectedBonusRate *string `json:"expected_bonus_rate,omitempty"`
}

// RequestAdtyEpayPay 易支付下单。客户选了通道（channel_id）就只用这个通道，失败直接提示客户换一个支付方式；
// 没选通道时自动挑，API 下单失败、超时或返回不对就换下一个通道。
func RequestAdtyEpayPay(c *gin.Context) {
	var req adtyEpayPayRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if req.Method == "" {
		req.Method = req.PaymentMethod
	}
	req.Method = strings.TrimSpace(req.Method)
	if !service.IsAdtyEpayMethod(req.Method) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	req.Device = service.AdtyNormalizeCheckoutDevice(req.Device)
	userID := c.GetInt("id")
	quote, err := service.AdtyQuoteForPayment(userID, service.AdtyRequestSiteID(c), c.GetString("group"), req.Business, req.Amount, req.Method)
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
	scene, err := service.AuthorizeAdtyPaymentScene(userID, req.PaymentScene, model.PaymentProviderAdtyEpay, req.Method, quote)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	allowedChannels, ok := service.AdtyEpayChannelAllowed(scene, req.ChannelId)
	if !ok {
		common.ApiError(c, service.ErrAdtyEpayChosenChannelUnavailable)
		return
	}
	// DEC-027 (R1-035): Never auto-switch payment channels on gateway failure.
	// On local daily-limit races during auto-pick (ChannelId == 0), try the next
	// eligible channel before any gateway call is made.
	maxAttempts := 1
	if req.ChannelId == 0 {
		maxAttempts = adtyEpayMaxAttempts
	}
	exclude := map[int]bool{}
	for _, id := range req.ExcludeChannelIds {
		exclude[id] = true
	}
	channelTimeout, totalTimeout, err := adtyEpayTimeouts()
	if err != nil {
		writeAdtyTopUpError(c, err)
		return
	}
	deadline := time.Now().Add(totalTimeout)

	unlockCheckout := lockAdtyUserCheckout(userID)
	defer unlockCheckout()

	reused, err := findReusablePendingOrCheckCap(c, adtyPendingReuseFilter{
		paymentScene:     scene.Key,
		provider:         model.PaymentProviderAdtyEpay,
		method:           req.Method,
		device:           req.Device,
		quote:            quote,
		requestedChannel: req.ChannelId,
		allowedChannels:  allowedChannels,
		excludedChannels: exclude,
	})
	if err != nil {
		writeAdtyTopUpError(c, err)
		return
	}
	if reused != nil {
		common.ApiSuccess(c, reused)
		return
	}
	attemptFailed := false
	var (
		topUp   *model.PaymentOrder
		channel *model.AdtyEpayChannel
		method  *model.AdtyEpayChannelMethod
	)
	for attempt := 0; attempt < maxAttempts && time.Now().Before(deadline); attempt++ {
		pickedChannel, pickedMethod, pickErr := service.PickAdtyEpayChannel(req.Method, quote.PayAmount, req.Device, exclude, time.Now().Unix(), allowedChannels)
		if pickErr != nil {
			break
		}
		exclude[pickedChannel.Id] = true
		createdOrder, createErr := createAdtyOrder(c, adtyOrderDraft{
			paymentScene: req.PaymentScene,
			prefix:       "EPY",
			provider:     model.PaymentProviderAdtyEpay,
			method:       req.Method,
			quote:        quote,
			expireAt:     service.AdtyEpayExpiry(time.Now().Unix()),
			channelID:    pickedChannel.Id,
			channel:      pickedChannel,
			methodLabel:  pickedMethod.DisplayName,
		})
		if errors.Is(createErr, model.ErrAdtyEpayDailyLimit) {
			attemptFailed = true
			if req.ChannelId > 0 {
				break
			}
			continue
		}
		if createErr != nil {
			writeAdtyTopUpError(c, createErr)
			return
		}
		topUp = createdOrder
		channel = pickedChannel
		method = pickedMethod
		break
	}
	unlockCheckout()

	if topUp == nil {
		if req.ChannelId > 0 || attemptFailed {
			common.ApiError(c, service.ErrAdtyEpayChosenChannelUnavailable)
			return
		}
		common.ApiErrorT(c, "This payment method is not available")
		return
	}

	timeout := min(channelTimeout, time.Until(deadline))
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	_, fields, err := service.DefaultAdtyCheckoutOrchestrator.ExecuteEpay(ctx, channel, method, service.AdtyEpayCheckoutInput{
		TradeNo:   topUp.TradeNo,
		Name:      service.AdtyOrderCheckoutName(topUp),
		ClientIP:  c.ClientIP(),
		Device:    req.Device,
		MoneyCNY:  quote.PayAmount,
		ReturnURL: service.AdtyPayResultURLForHost(topUp.TradeNo, quote.Business == model.AdtyBusinessOwnerMarginTopup && service.AdtyRequestSiteID(c) == 0), // 主站的支付结果页，按订单所属站点与发起域跳回（任务 11.3）
	})
	cancel()
	if err != nil {
		if !service.AdtyCheckoutIsUncertainError(err) {
			if failErr := model.FailPendingAdtyTopUp(topUp.TradeNo, model.PaymentProviderAdtyEpay); failErr != nil {
				common.SysError(common.LogText("epay fail pending order %s failed: %s", topUp.TradeNo, failErr.Error()))
			}
		} else {
			common.SysLog(common.LogText("epay uncertain checkout error keeping order pending trade_no=%s: %s", topUp.TradeNo, err.Error()))
		}
		common.ApiError(c, service.ErrAdtyEpayChosenChannelUnavailable)
		return
	}
	updated, err := model.UpdatePendingAdtyTopupOrderCheckout(topUp.TradeNo, fields)
	if err != nil {
		if failErr := model.FailPendingAdtyTopUp(topUp.TradeNo, model.PaymentProviderAdtyEpay); failErr != nil {
			common.SysError(common.LogText("epay fail pending order %s after writeback error failed: %s", topUp.TradeNo, failErr.Error()))
		}
		writeAdtyTopUpError(c, err)
		return
	}
	if !updated {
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

// adtyEpayCallbackParams 读回调参数：GET 读 query；POST 优先读 PostForm，若为空则安全回退读取 URL query（C-P1-05）。
// 任一参数名重复出现（HTTP Parameter Pollution）时直接拒绝返回 ok=false。
func adtyEpayCallbackParams(c *gin.Context) (map[string]string, bool) {
	params := map[string]string{}
	if c.Request.Method == http.MethodPost {
		if err := c.Request.ParseForm(); err == nil {
			for key, values := range c.Request.PostForm {
				if len(values) > 1 {
					return nil, false
				}
				if len(values) == 1 {
					params[key] = values[0]
				}
			}
		}
		if len(params) > 0 {
			return params, true
		}
	}
	for key, values := range c.Request.URL.Query() {
		if len(values) > 1 {
			return nil, false
		}
		if len(values) == 1 {
			params[key] = values[0]
		}
	}
	return params, true
}

// isAdtyEpayTestCallback identifies channel connectivity test orders strictly via
// the cryptographically signed out_trade_no prefix (ADTYTEST_). Unsigned query
// markers are never trusted.
func isAdtyEpayTestCallback(tradeNo string) bool {
	return strings.HasPrefix(strings.ToUpper(strings.TrimSpace(tradeNo)), "ADTYTEST_")
}

// AdtyEpayNotify 处理 /api/user/epay/notify/:channelId：用这个通道自己的密钥验签，核对 pid、订单的通道和方式，
// 再入账。永久性错误进人工审核后也回 success，否则网关会一直重发；临时错误回 fail。
func AdtyEpayNotify(c *gin.Context) {
	channelID, err := strconv.Atoi(c.Param("channelId"))
	if err != nil {
		adtyLogThrottledPaymentWebhookReject("epay:invalid_channel_id", common.LogText("epay notify rejected: invalid channel id"))
		c.String(http.StatusOK, "fail")
		return
	}
	channel, err := model.GetAdtyEpayChannel(channelID)
	if err != nil {
		adtyLogThrottledPaymentWebhookReject("epay:missing_channel", common.LogText("epay notify rejected channel=%d: channel missing or unavailable", channelID))
		c.String(http.StatusOK, "fail")
		return
	}
	params, ok := adtyEpayCallbackParams(c)
	if !ok {
		adtyLogThrottledPaymentWebhookReject(fmt.Sprintf("epay:%d:dup_key", channelID), common.LogText("epay notify rejected channel=%d: duplicate parameter key", channelID))
		c.String(http.StatusOK, "fail")
		return
	}
	if !service.EpayVerifyCallback(channel, params) {
		adtyLogThrottledPaymentWebhookReject(fmt.Sprintf("epay:%d:bad_sig", channelID), common.LogText("epay notify rejected channel=%d: bad signature or pid", channelID))
		c.String(http.StatusOK, "fail")
		return
	}
	tradeNo := params["out_trade_no"]
	// 通道测试单仅凭已受网关密码学签名保护的 ADTYTEST_ 单号前缀隔离返回，不查单、不落事件表、不污染生产孤儿告警。
	if isAdtyEpayTestCallback(tradeNo) {
		common.SysLog(common.LogText("epay test order callback channel=%d trade_no=%s status=%s", channelID, tradeNo, params["trade_status"]))
		c.String(http.StatusOK, "success")
		return
	}
	ext, err := model.GetPaymentOrderByTradeNo(tradeNo)
	if err != nil {
		c.String(http.StatusOK, "fail")
		return
	}
	if ext != nil && model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, channel) {
		eventType := "payment.unpaid"
		if params["trade_status"] == "TRADE_SUCCESS" {
			eventType = "payment.succeeded"
		}
		if err := model.RecordAdtyVerifiedCallback(tradeNo, model.PaymentProviderAdtyEpay, eventType); err != nil {
			c.String(http.StatusOK, "fail")
			return
		}
	}
	if params["trade_status"] != "TRADE_SUCCESS" {
		c.String(http.StatusOK, "success")
		return
	}
	payload := common.GetJsonString(params)
	err = completeAdtyEpayCallback(channel, tradeNo, params, payload, adtyCallerIP(c))
	if err == nil || errors.Is(err, model.ErrAdtyDuplicatePayment) {
		c.String(http.StatusOK, "success")
		return
	}
	if errors.Is(err, errAdtyEpayCrossChannelMismatch) {
		gatewayTradeNo := strings.TrimSpace(params["trade_no"])
		isolatedRef := fmt.Sprintf("channel:%d:%s", channel.Id, strings.TrimSpace(tradeNo))
		eventID := fmt.Sprintf("epay-cross-channel:%d:%s:%s", channel.Id, strings.TrimSpace(tradeNo), gatewayTradeNo)
		if len(eventID) > 128 {
			eventID = "epay-cross-channel:" + common.Sha1([]byte(eventID))
		}
		if reviewErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
			Provider:    model.PaymentProviderAdtyEpay,
			EventID:     eventID,
			EventType:   "cross_channel_callback",
			ReferenceID: isolatedRef,
			SessionID:   gatewayTradeNo,
			Reason:      "cross-channel callback mismatch isolated from target order",
			Error:       err.Error(),
			Payload:     payload,
		}); reviewErr != nil {
			common.SysError(common.LogText("record cross-channel epay callback failed channel=%d trade_no=%s: %s", channel.Id, tradeNo, reviewErr.Error()))
			c.String(http.StatusOK, "fail")
			return
		}
		common.SysLog(common.LogText("epay cross-channel callback isolated channel=%d trade_no=%s", channel.Id, tradeNo))
		c.String(http.StatusOK, "success")
		return
	}
	if bepusdtPermanentError(err) {
		gatewayTradeNo := strings.TrimSpace(params["trade_no"])
		eventID := fmt.Sprintf("epay-callback:%d:%s:%s", channel.Id, strings.TrimSpace(tradeNo), gatewayTradeNo)
		if len(eventID) > 128 {
			eventID = "epay-callback:" + common.Sha1([]byte(eventID))
		}
		if reviewErr := model.RecordPaymentOrphanEvent(&model.PaymentOrphanEvent{
			Provider:    model.PaymentProviderAdtyEpay,
			EventID:     eventID,
			EventType:   "payment_callback",
			ReferenceID: tradeNo,
			SessionID:   gatewayTradeNo,
			Reason:      "payment requires manual review after payment succeeded",
			Error:       err.Error(),
			Payload:     payload,
		}); reviewErr != nil {
			common.SysError(common.LogText("record payment review failed trade_no=%s: %s", tradeNo, reviewErr.Error()))
			c.String(http.StatusOK, "fail")
			return
		}
		common.SysLog(common.LogText("payment queued for review provider=%s trade_no=%s: %s", model.PaymentProviderAdtyEpay, tradeNo, err.Error()))
		c.String(http.StatusOK, "success")
		return
	}
	common.SysError(common.LogText("epay notify temporary failure trade_no=%s: %s", tradeNo, err.Error()))
	c.String(http.StatusOK, "fail")
}

func completeAdtyEpayCallback(channel *model.AdtyEpayChannel, tradeNo string, params map[string]string, payload, callerIP string) error {
	ext, err := model.GetPaymentOrderByTradeNo(tradeNo)
	if err != nil {
		return err
	}
	if ext == nil {
		return model.ErrTopUpNotFound
	}
	if ext.ChannelId != channel.Id {
		return errors.Join(model.ErrPaymentMethodMismatch, errAdtyEpayCrossChannelMismatch)
	}
	if !model.AdtyEpayOrderMatchesChannelMerchantGateway(ext, channel) {
		return errors.Join(model.ErrPaymentMethodMismatch, errors.New("channel merchant or gateway changed"))
	}
	method := channel.MethodByTypeCode(params["type"])
	if method == nil || method.Method != ext.Method {
		return errors.Join(model.ErrPaymentMethodMismatch, errors.New("payment type does not match the order"))
	}
	gatewayTradeNo := strings.TrimSpace(params["trade_no"])
	if gatewayTradeNo == "" {
		return errors.Join(model.ErrPaymentMethodMismatch, errors.New("missing gateway trade number"))
	}
	money, err := service.AdtyDecimalFromAny(params["money"])
	if err != nil {
		return model.ErrPaymentAmountMismatch
	}
	paidAt := service.AdtyEpayPaidTime(params["endtime"])
	_, err = model.CompleteAdtyTopUp(tradeNo, model.AdtyPaymentFacts{
		PaidAt: paidAt, PaidTimeVerified: paidAt > 0,
		Provider:       model.PaymentProviderAdtyEpay,
		Method:         ext.Method,
		PaidAmount:     money,
		PaidCurrency:   "CNY",
		GatewayTradeId: gatewayTradeNo,
		TxHash:         gatewayTradeNo,
		Payload:        payload,
		Source:         model.AdtyPaymentSourceCallback,
	}, callerIP)
	return err
}

// SetAdtyEpayTimeoutsForTest 缩短换通道的超时，结束时还原。只给其他包的测试用。
func SetAdtyEpayTimeoutsForTest(t interface{ Cleanup(func()) }, perChannel, total time.Duration) {
	service.SetAdtyEpayCheckoutTimeoutsForTest(t, perChannel, total)
}
