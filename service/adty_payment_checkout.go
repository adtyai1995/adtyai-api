package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
)

const (
	// AdtyReusablePendingMinRemaining requires at least 60 seconds remaining before reusing a pending checkout.
	AdtyReusablePendingMinRemaining = int64(60)
	// AdtyEpayMaxPickAttempts bounds local daily-limit fallback iterations when auto-picking Epay channels.
	AdtyEpayMaxPickAttempts = 5
)

var (
	// ErrAdtyBEpusdtOrderTerminal reports that an idempotently replayed BEpusdt
	// order is already in an unpaid terminal state (3=expired, 4=canceled, 6=failed)
	// and must never be presented as checkout_stage="ready" (R9-P1-03).
	ErrAdtyBEpusdtOrderTerminal = errors.New("payment order expired or closed at gateway; please create a new order")

	adtyEpayTimeoutOverrideMu      sync.RWMutex
	adtyEpayChannelTimeoutOverride time.Duration
	adtyEpayTotalDeadlineOverride  time.Duration
)

// SetAdtyEpayCheckoutTimeoutsForTest overrides per-channel and total Epay checkout
// timeouts for tests and restores them automatically on cleanup.
func SetAdtyEpayCheckoutTimeoutsForTest(t interface{ Cleanup(func()) }, perChannel, total time.Duration) {
	adtyEpayTimeoutOverrideMu.Lock()
	oldChannel, oldTotal := adtyEpayChannelTimeoutOverride, adtyEpayTotalDeadlineOverride
	adtyEpayChannelTimeoutOverride, adtyEpayTotalDeadlineOverride = perChannel, total
	adtyEpayTimeoutOverrideMu.Unlock()
	t.Cleanup(func() {
		adtyEpayTimeoutOverrideMu.Lock()
		adtyEpayChannelTimeoutOverride, adtyEpayTotalDeadlineOverride = oldChannel, oldTotal
		adtyEpayTimeoutOverrideMu.Unlock()
	})
}

// AdtyEpayCheckoutTimeouts returns authoritative per-channel and total checkout
// timeouts for both personal and team Epay flows (eliminating team timeout drift).
func AdtyEpayCheckoutTimeouts() (perChannel, total time.Duration, err error) {
	current, err := adty_setting.ReadAuthoritativeEpayTimeouts()
	if err != nil {
		return 0, 0, err
	}
	channelRaw := strings.TrimSpace(current[adty_setting.EpaySettingKeyChannelTimeout])
	if channelRaw == "" {
		channelRaw = strconv.Itoa(adty_setting.DefaultEpayChannelTimeoutSeconds)
	}
	channelSec, totalSec, err := adty_setting.ValidateEpayTimeoutWithCurrent(adty_setting.EpaySettingKeyChannelTimeout, channelRaw, current)
	if err != nil {
		return 0, 0, err
	}
	perChannel = time.Duration(channelSec) * time.Second
	total = time.Duration(totalSec) * time.Second
	adtyEpayTimeoutOverrideMu.RLock()
	if adtyEpayChannelTimeoutOverride > 0 {
		perChannel = adtyEpayChannelTimeoutOverride
	}
	if adtyEpayTotalDeadlineOverride > 0 {
		total = adtyEpayTotalDeadlineOverride
	}
	adtyEpayTimeoutOverrideMu.RUnlock()
	return perChannel, total, nil
}

// AdtyUSDTOrderTimeoutSeconds returns the clamped BEpusdt order lifetime in seconds [180, 3600].
func AdtyUSDTOrderTimeoutSeconds() int64 {
	minutes := adty_setting.GetTopupSetting().USDTOrderMinutes
	if minutes <= 0 {
		return bepusdtTimeoutSeconds
	}
	seconds := int64(minutes) * 60
	if seconds < 180 {
		seconds = 180
	}
	if seconds > 3600 {
		seconds = 3600
	}
	return seconds
}

// AdtyNormalizeCheckoutDevice normalizes client device hints to "mobile" or "pc".
func AdtyNormalizeCheckoutDevice(raw string) string {
	if strings.TrimSpace(raw) == "mobile" {
		return "mobile"
	}
	return "pc"
}

// AdtyEpayMethodAllowsAmount checks whether an Epay channel method is enabled and accepts amount.
func AdtyEpayMethodAllowsAmount(method *model.AdtyEpayChannelMethod, amount decimal.Decimal) bool {
	if method == nil || !method.Enabled {
		return false
	}
	if method.MinCNY.IsPositive() && amount.LessThan(method.MinCNY) {
		return false
	}
	if method.MaxCNY.IsPositive() && amount.GreaterThan(method.MaxCNY) {
		return false
	}
	return true
}

// AdtyOrderCheckoutReady reports whether an order already holds payable gateway checkout artifacts.
func AdtyOrderCheckoutReady(ext *model.PaymentOrder) bool {
	if ext == nil {
		return false
	}
	if ext.Provider == model.PaymentProviderAdtyBEpusdt {
		return strings.TrimSpace(ext.PayAddress) != "" && strings.TrimSpace(ext.GatewayTradeId) != ""
	}
	return strings.TrimSpace(ext.PayURL) != "" || strings.TrimSpace(ext.QRCode) != "" || strings.TrimSpace(ext.URLScheme) != ""
}

// AdtyPendingReuseSpec captures shared reuse criteria for both personal and team pending orders.
type AdtyPendingReuseSpec struct {
	UserID           int
	TeamID           int64
	SiteID           int
	Business         string
	PaymentScene     string
	Provider         string
	Method           string
	Quote            *AdtyQuote
	RequestedChannel int
	AllowedChannels  []int
	ExcludedChannels map[int]bool
	Now              int64
}

// AdtyPendingOrderMatchesReuse checks whether ext is eligible to be reused for spec.
// When channel is non-nil, it is used directly; otherwise Epay channel metadata is fetched on demand.
func AdtyPendingOrderMatchesReuse(ext *model.PaymentOrder, spec AdtyPendingReuseSpec, channel *model.AdtyEpayChannel) bool {
	if ext == nil || spec.Quote == nil {
		return false
	}
	if ext.UserId != spec.UserID || ext.TeamId != spec.TeamID || ext.SiteId != spec.SiteID ||
		ext.Provider != spec.Provider || ext.Method != spec.Method {
		return false
	}
	if spec.Business != "" && ext.Business != spec.Business {
		return false
	}
	if ext.PaymentScene != spec.PaymentScene && !(ext.PaymentScene == "" && spec.PaymentScene == model.AdtyBusinessWalletTopup) {
		return false
	}
	if !ext.FaceUSD.Equal(spec.Quote.FaceUSD) || !ext.BonusUSD.Equal(spec.Quote.BonusUSD) ||
		ext.CreditQuota != spec.Quote.CreditQuota || ext.PayCurrency != spec.Quote.PayCurrency {
		return false
	}
	if ext.PaymentDeadline() < spec.Now+AdtyReusablePendingMinRemaining {
		return false
	}
	if ext.IsConfirmingTransfer() {
		return false
	}
	if !AdtyOrderCheckoutReady(ext) {
		return false
	}
	switch spec.Provider {
	case model.PaymentProviderAdtyBEpusdt:
		return setting.BEpusdtConfigured() && setting.BEpusdtChainEnabled(spec.Method) && AdtyBEpusdtGatewayMatchesCurrent(ext)
	case model.PaymentProviderAdtyEpay:
		if !ext.PayAmount.Equal(spec.Quote.PayAmount) || ext.ChannelId <= 0 {
			return false
		}
		if spec.RequestedChannel > 0 && ext.ChannelId != spec.RequestedChannel {
			return false
		}
		if len(spec.AllowedChannels) > 0 && !slices.Contains(spec.AllowedChannels, ext.ChannelId) {
			return false
		}
		if spec.ExcludedChannels[ext.ChannelId] {
			return false
		}
		ch := channel
		if ch == nil {
			var err error
			ch, err = model.GetAdtyEpayChannel(ext.ChannelId)
			if err != nil {
				return false
			}
		}
		if ch == nil || ch.Status != model.AdtyEpayStatusEnabled || !ch.HasCredentials() ||
			!model.AdtyEpayOrderMatchesChannelIdentity(ext, ch) ||
			!AdtyEpayMethodAllowsAmount(ch.MethodFor(spec.Method), ext.PayAmount) {
			return false
		}
		return true
	default:
		return false
	}
}

// AdtyOrderCheckoutName returns the canonical gateway product name for personal and team orders.
func AdtyOrderCheckoutName(ext *model.PaymentOrder) string {
	if ext == nil {
		return "Top-up"
	}
	if ext.IsTeamTopup() {
		return "Team top-up " + ext.TradeNo
	}
	return "Top-up " + ext.TradeNo
}

// RefreshAdtyOrderRSASubmitURL re-signs and persists a stale RSA submit-mode PayURL
// for either personal or team orders, validating channel health and amount limits.
func RefreshAdtyOrderRSASubmitURL(ext *model.PaymentOrder, channel *model.AdtyEpayChannel, orderName, clientIP, device, returnURL string) error {
	if ext == nil || ext.Provider != model.PaymentProviderAdtyEpay || ext.ChannelId <= 0 {
		return nil
	}
	if strings.TrimSpace(orderName) == "" {
		orderName = AdtyOrderCheckoutName(ext)
	}
	ch := channel
	if ch == nil {
		var err error
		ch, err = model.GetAdtyEpayChannel(ext.ChannelId)
		if err != nil {
			if errors.Is(err, model.ErrAdtyEpayChannelNotFound) {
				return ErrAdtyEpayChosenChannelUnavailable
			}
			return err
		}
	}
	if ch == nil {
		return ErrAdtyEpayChosenChannelUnavailable
	}
	method := ch.MethodFor(ext.Method)
	if ch.Status != model.AdtyEpayStatusEnabled || !ch.HasCredentials() ||
		!model.AdtyEpayOrderMatchesChannelIdentity(ext, ch) ||
		!AdtyEpayMethodAllowsAmount(method, ext.PayAmount) {
		return ErrAdtyEpayChosenChannelUnavailable
	}
	if !ch.IsRSA() || strings.TrimSpace(ext.PayURL) == "" || (ch.OrderMode != model.AdtyEpayOrderModeSubmit && !AdtyEpayPayURLIsRSASubmit(ext.PayURL)) {
		return nil
	}
	callback := strings.TrimRight(GetCallbackAddress(), "/")
	newURL, refreshed, err := RefreshAdtyEpaySubmitURL(ch, method, AdtyEpayCreateRequest{
		TradeNo:   ext.TradeNo,
		Name:      orderName,
		ClientIP:  clientIP,
		Device:    AdtyNormalizeCheckoutDevice(device),
		MoneyCNY:  ext.PayAmount,
		NotifyURL: callback + "/api/user/epay/notify/" + strconv.Itoa(ch.Id),
		ReturnURL: returnURL,
	}, ext.PayURL)
	if err != nil {
		return ErrAdtyEpayChosenChannelUnavailable
	}
	if refreshed && newURL != "" {
		if err := model.UpdateAdtyTopupOrderFields(ext.TradeNo, map[string]any{"pay_url": newURL}); err != nil {
			return err
		}
		ext.PayURL = newURL
	}
	ext.PopulateSubmitForm()
	return nil
}

// AdtyCheckoutIsUncertainError reports whether a gateway checkout failure is
// indeterminate (timeout, network/EOF, 429/5xx) so replay-capable flows keep
// the local order pending+submitting instead of failing it prematurely.
func AdtyCheckoutIsUncertainError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errBEpusdtCreateInfoUnavailable) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	var bepErr BEpusdtGatewayError
	if errors.As(err, &bepErr) {
		return bepErr.StatusCode >= 500 || bepErr.StatusCode == 429
	}
	var rsaErr *epayRSAAPIError
	if errors.As(err, &rsaErr) {
		return false
	}
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	for _, needle := range []string{
		"timeout", "timed out", "deadline exceeded", "connection reset", "connection refused",
		"broken pipe", "eof", "temporary failure", "no such host", "i/o timeout",
		": http 5", "http 500", "http 502", "http 503", "http 504", "http 429",
		"bepusdt http 5", "bepusdt error 5", "bepusdt status 5", "bepusdt status 429",
		"epay api http 5", "epay http 5",
		"epay mapi request failed", "epay api request failed", "epay request failed", "epay query request failed",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// AdtyCheckoutOrchestrator unifies outbound BEpusdt and Epay checkout execution,
// timeout budgeting, response sanitization, and field projection for personal and team flows.
type AdtyCheckoutOrchestrator struct{}

// DefaultAdtyCheckoutOrchestrator is the shared stateless orchestrator instance.
var DefaultAdtyCheckoutOrchestrator = AdtyCheckoutOrchestrator{}

// AdtyBEpusdtCheckoutInput describes a BEpusdt gateway checkout call.
type AdtyBEpusdtCheckoutInput struct {
	TradeNo     string
	Method      string
	AmountUSD   decimal.Decimal
	Name        string
	RedirectURL string
	ExpireAt    int64
	CreatedAt   int64
	Replay      bool
	VerifyOrder bool
}

// AdtyBEpusdtCheckoutOutput holds normalized checkout fields ready for persistence.
type AdtyBEpusdtCheckoutOutput struct {
	Order  *BEpusdtOrder
	Money  float64
	Fields map[string]any
}

// ExecuteBEpusdt computes remaining timeout bounds, invokes BEpusdt with sanitized error handling,
// and returns normalized checkout fields for DB writeback.
func (AdtyCheckoutOrchestrator) ExecuteBEpusdt(ctx context.Context, input AdtyBEpusdtCheckoutInput) (*AdtyBEpusdtCheckoutOutput, error) {
	deadline := input.ExpireAt
	if deadline == 0 {
		base := input.CreatedAt
		if base <= 0 {
			base = time.Now().Unix()
		}
		deadline = base + AdtyUSDTOrderTimeoutSeconds()
	}
	remaining := deadline - time.Now().Unix()
	if !input.Replay && remaining < 180 && remaining > 0 {
		remaining = 180
	}
	if remaining < 180 {
		return nil, common.NewMessage("Order expired")
	}
	if remaining > 3600 {
		remaining = 3600
	}
	callback := strings.TrimRight(GetCallbackAddress(), "/")
	order, err := CreateBEpusdtOrderContext(ctx, BEpusdtCreateRequest{
		OrderID:     input.TradeNo,
		AmountUSD:   input.AmountUSD,
		TradeType:   input.Method,
		NotifyURL:   callback + "/api/user/bepusdt/notify",
		RedirectURL: input.RedirectURL,
		Name:        input.Name,
		Timeout:     int(remaining),
		VerifyOrder: input.VerifyOrder,
	})
	if err != nil {
		if errors.Is(err, errBEpusdtCreateInfoUnavailable) {
			return nil, fmt.Errorf("%w: %w", ErrAdtyPaymentGatewayUnavailable, errBEpusdtCreateInfoUnavailable)
		}
		secret := setting.GetBEpusdtSetting().Secret
		var bepErr BEpusdtGatewayError
		if errors.As(err, &bepErr) {
			sanitizedMsg := common.SanitizeOutboundError(errors.New(bepErr.Message), secret).Error()
			safeBepErr := BEpusdtGatewayError{StatusCode: bepErr.StatusCode, Message: sanitizedMsg}
			common.SysLog(common.LogText("bepusdt create order failed trade_no=%s: %s", input.TradeNo, safeBepErr.Error()))
			return nil, fmt.Errorf("%w: %w", ErrAdtyPaymentGatewayUnavailable, safeBepErr)
		}
		safeErr := common.SanitizeOutboundError(err, secret)
		common.SysLog(common.LogText("bepusdt create order failed trade_no=%s: %s", input.TradeNo, safeErr.Error()))
		return nil, fmt.Errorf("%w: %w", ErrAdtyPaymentGatewayUnavailable, safeErr)
	}
	effectiveExpire := order.ExpireAt
	if deadline > 0 && (effectiveExpire <= 0 || deadline < effectiveExpire) {
		effectiveExpire = deadline
	}
	money, _ := order.ActualAmount.Float64()
	gatewayBase := order.GatewayBase
	if order.Status == 2 || order.Status == 5 {
		detectedFields := map[string]any{}
		if strings.TrimSpace(order.Address) != "" {
			detectedFields["pay_address"] = order.Address
		}
		if order.ActualAmount.IsPositive() {
			detectedFields["pay_amount"] = order.ActualAmount
		}
		if strings.TrimSpace(order.PaymentURL) != "" {
			detectedFields["pay_url"] = order.PaymentURL
		}
		if effectiveExpire > 0 {
			detectedFields["expire_at"] = effectiveExpire
		}
		if strings.TrimSpace(order.TradeId) != "" {
			detectedFields["gateway_trade_id"] = order.TradeId
		}
		if gatewayBase != "" {
			detectedFields["checkout_gateway"] = gatewayBase
		}
		return &AdtyBEpusdtCheckoutOutput{
			Order:  order,
			Money:  money,
			Fields: detectedFields,
		}, fmt.Errorf("%w: bepusdt order already in status %d", ErrAdtyPaymentDetected, order.Status)
	}
	// R9-P1-03: Never promote an already expired/canceled/failed (3/4/6) or unrecognized
	// BEpusdt order to checkout_stage="ready" with a stale deposit address.
	if order.Status == 3 || order.Status == 4 || order.Status == 6 {
		return nil, fmt.Errorf("%w: bepusdt order is terminal status %d", ErrAdtyBEpusdtOrderTerminal, order.Status)
	}
	if order.Status != 0 && order.Status != 1 {
		return nil, fmt.Errorf("%w: unrecognized bepusdt order status %d", ErrAdtyPaymentGatewayUnavailable, order.Status)
	}
	fields := map[string]any{
		"pay_address":      order.Address,
		"pay_amount":       order.ActualAmount,
		"pay_url":          order.PaymentURL,
		"expire_at":        effectiveExpire,
		"gateway_trade_id": order.TradeId,
		"checkout_gateway": gatewayBase,
		"checkout_stage":   "ready",
	}
	return &AdtyBEpusdtCheckoutOutput{
		Order:  order,
		Money:  money,
		Fields: fields,
	}, nil
}

// AdtyEpayCheckoutInput describes an outbound Epay checkout call.
type AdtyEpayCheckoutInput struct {
	TradeNo                string
	Name                   string
	ClientIP               string
	Device                 string
	MoneyCNY               decimal.Decimal
	ReturnURL              string
	FallbackGatewayTradeNo string
}

// ExecuteEpay invokes CreateAdtyEpayOrder, persists discovered return types,
// sanitizes errors against channel secrets, and returns normalized checkout fields.
func (AdtyCheckoutOrchestrator) ExecuteEpay(ctx context.Context, channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, input AdtyEpayCheckoutInput) (*AdtyEpayCreateResult, map[string]any, error) {
	if channel == nil || method == nil {
		return nil, nil, ErrAdtyEpayChosenChannelUnavailable
	}
	callback := strings.TrimRight(GetCallbackAddress(), "/")
	result, err := CreateAdtyEpayOrder(ctx, channel, method, AdtyEpayCreateRequest{
		TradeNo:   input.TradeNo,
		Name:      input.Name,
		ClientIP:  input.ClientIP,
		Device:    AdtyNormalizeCheckoutDevice(input.Device),
		MoneyCNY:  input.MoneyCNY,
		NotifyURL: callback + "/api/user/epay/notify/" + strconv.Itoa(channel.Id),
		ReturnURL: input.ReturnURL,
	})
	if err != nil {
		var rsaErr *epayRSAAPIError
		if errors.As(err, &rsaErr) {
			sanitizedMsg := common.SanitizeOutboundError(errors.New(rsaErr.Msg), channel.MerchantKey, channel.MerchantPrivateKey).Error()
			safeRSAErr := &epayRSAAPIError{Code: rsaErr.Code, Msg: sanitizedMsg}
			common.SysLog(common.LogText("epay channel %d order failed trade_no=%s: %s", channel.Id, input.TradeNo, safeRSAErr.Error()))
			return nil, nil, fmt.Errorf("%w: %w", ErrAdtyEpayChosenChannelUnavailable, safeRSAErr)
		}
		safeErr := common.SanitizeOutboundError(err, channel.MerchantKey, channel.MerchantPrivateKey)
		common.SysLog(common.LogText("epay channel %d order failed trade_no=%s: %s", channel.Id, input.TradeNo, safeErr.Error()))
		return nil, nil, fmt.Errorf("%w: %w", ErrAdtyEpayChosenChannelUnavailable, safeErr)
	}
	if result.Mode != "submit" && result.Mode != method.ReturnType {
		_ = model.UpdateAdtyEpayMethodReturnType(channel.Id, method.Method, channel.ConfigVersion, result.Mode)
	}
	if result.GatewayTradeNo == "" {
		result.GatewayTradeNo = input.FallbackGatewayTradeNo
	}
	fields := map[string]any{
		"qr_code":          result.QRCode,
		"pay_url":          result.PayURL,
		"url_scheme":       result.URLScheme,
		"gateway_trade_id": result.GatewayTradeNo,
		"checkout_stage":   "ready",
	}
	return result, fields, nil
}
