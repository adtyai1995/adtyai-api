package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/shopspring/decimal"
)

// ErrAdtyPaymentPending indicates the gateway reports the order is still waiting
// for payment (BEpusdt OrderStatusWaiting = 1) and must NOT be treated as
// confirmed terminal unpaid.
var ErrAdtyPaymentPending = errors.New("payment is still pending at gateway")

// ErrAdtyPaymentConfirming indicates the gateway observed an on-chain transfer
// that has not yet reached final confirmation (BEpusdt OrderStatusConfirming = 5).
var ErrAdtyPaymentConfirming = errors.New("payment is confirming on-chain")

// ErrAdtyBEpusdtGatewayMismatch indicates the currently configured BEpusdt gateway
// no longer matches the gateway that issued this order.
var ErrAdtyBEpusdtGatewayMismatch = errors.New("BEpusdt gateway has changed since order creation")

// AdtyBEpusdtGatewayMatchesCurrent reports whether ext belongs to the currently
// configured BEpusdt gateway. Orders with CheckoutGateway require a normalized
// scheme+host+path match; legacy orders without CheckoutGateway fall back to
// comparing PayURL host+path (accepting http:// or https:// so reverse proxies
// that omit X-Forwarded-Proto on payment_url do not break order recovery).
func AdtyBEpusdtGatewayMatchesCurrent(ext *model.PaymentOrder) bool {
	if ext == nil {
		return false
	}
	currentRaw := strings.TrimRight(strings.TrimSpace(setting.GetBEpusdtSetting().BaseURL), "/")
	currentURL, err := url.Parse(currentRaw)
	if err != nil || currentURL.Scheme == "" || currentURL.Host == "" || currentURL.User != nil || currentURL.RawQuery != "" || currentURL.Fragment != "" {
		return false
	}
	if storedRaw := strings.TrimRight(strings.TrimSpace(ext.CheckoutGateway), "/"); storedRaw != "" {
		storedURL, sErr := url.Parse(storedRaw)
		if sErr != nil || storedURL.Scheme == "" || storedURL.Host == "" || storedURL.User != nil || storedURL.RawQuery != "" || storedURL.Fragment != "" {
			return false
		}
		return strings.EqualFold(storedURL.Scheme, currentURL.Scheme) &&
			strings.EqualFold(storedURL.Host, currentURL.Host) &&
			strings.TrimRight(storedURL.Path, "/") == strings.TrimRight(currentURL.Path, "/")
	}
	if payRaw := strings.TrimSpace(ext.PayURL); payRaw != "" {
		checkoutURL, pErr := url.Parse(payRaw)
		if pErr != nil || (!strings.EqualFold(checkoutURL.Scheme, "https") && !strings.EqualFold(checkoutURL.Scheme, "http")) || checkoutURL.Host == "" || checkoutURL.User != nil {
			return false
		}
		if !strings.EqualFold(checkoutURL.Host, currentURL.Host) {
			return false
		}
		if curPath := strings.TrimRight(currentURL.Path, "/"); curPath != "" {
			return checkoutURL.Path == curPath || strings.HasPrefix(checkoutURL.Path, curPath+"/")
		}
		return true
	}
	return true
}

// adtyBEpusdtQueryableEndpoint resolves the configured HTTPS BEpusdt gateway
// origin for ext when ext can be reliably bound to the current gateway via
// CheckoutGateway or PayURL host. Unlike older code, it never rejects an order
// merely because BEpusdt rendered an http:// checkout payment_url behind a
// reverse proxy without X-Forwarded-Proto.
func adtyBEpusdtQueryableEndpoint(ext *model.PaymentOrder) (*url.URL, bool) {
	if ext == nil || strings.TrimSpace(ext.GatewayTradeId) == "" || strings.TrimSpace(ext.PayAddress) == "" {
		return nil, false
	}
	if strings.TrimSpace(ext.CheckoutGateway) == "" && strings.TrimSpace(ext.PayURL) == "" {
		return nil, false
	}
	endpoint, err := url.Parse(strings.TrimSpace(setting.GetBEpusdtSetting().BaseURL))
	if err != nil || endpoint == nil || !strings.EqualFold(endpoint.Scheme, "https") ||
		strings.TrimSpace(endpoint.Host) == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, false
	}
	if !AdtyBEpusdtGatewayMatchesCurrent(ext) {
		return nil, false
	}
	return endpoint, true
}

// ApplyBEpusdtCheckoutFields overlays in-memory BEpusdt checkout fields onto a
// copy of base so recovery can query the gateway even when DB writeback failed
// or matched zero rows due to a concurrent status transition.
func ApplyBEpusdtCheckoutFields(base *model.PaymentOrder, fields map[string]any) *model.PaymentOrder {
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

// adtyBEpusdtProvider 把 BEpusdt 登记进钱包的支付商（任务 4.2）。
type adtyBEpusdtProvider struct{}

func bepusdtTokenMatches(method, got, want string) bool {
	return model.AdtyBEpusdtAddressMatches(method, got, want)
}

func (adtyBEpusdtProvider) Name() string { return AdtyProviderBEpusdt }

// Methods 列出全部 USDT 链；没启用或没配置的标为不可用。
func (adtyBEpusdtProvider) Methods() []AdtyMethodInfo {
	configured := setting.BEpusdtConfigured()
	out := make([]AdtyMethodInfo, 0, len(AdtyUSDTMethods))
	for _, method := range AdtyUSDTMethods {
		if !setting.BEpusdtChainEnabled(method) {
			continue
		}
		out = append(out, AdtyMethodInfo{Id: method, Kind: "usdt", Currency: "USDT", Available: configured})
	}
	return out
}

func (adtyBEpusdtProvider) AvailableFor(method string, quote *AdtyQuote) bool {
	return setting.BEpusdtConfigured() && setting.BEpusdtChainEnabled(method) && quote != nil && quote.PayAmount.IsPositive()
}

// Cancel 调网关取消；还没拿到 trade_id 的订单不用取消。
func (adtyBEpusdtProvider) Cancel(ext *model.PaymentOrder) error {
	if ext == nil || strings.TrimSpace(ext.GatewayTradeId) == "" {
		return nil
	}
	if !AdtyBEpusdtGatewayMatchesCurrent(ext) {
		return ErrAdtyBEpusdtGatewayMismatch
	}
	return CancelBEpusdtOrderContext(adtyBackgroundContext(), ext.GatewayTradeId)
}

// VerifyBEpusdtCallbackMethod fills the network omitted by official signed callbacks.
func VerifyBEpusdtCallbackMethod(ctx context.Context, tradeNo string, facts *model.AdtyPaymentFacts) error {
	if facts.TxHash == "" || facts.GatewayTradeId == "" || facts.PayAddress == "" {
		return model.ErrPaymentMethodMismatch
	}
	ext, err := model.LookupPaymentOrderByTradeNo(tradeNo)
	if err != nil {
		return err
	}
	if ext.Provider != model.PaymentProviderAdtyBEpusdt {
		return model.ErrPaymentMethodMismatch
	}
	if facts.Method != "" {
		if facts.Method != ext.Method {
			return model.ErrPaymentMethodMismatch
		}
		return nil
	}
	if ext.Status == common.TopUpStatusSuccess {
		// Settlement compares stored amount, address, gateway ID and hash on replay.
		facts.Method = ext.Method
		return nil
	}
	if model.PaymentOrderIsExpired(ext, common.GetTimestamp()) ||
		ext.Status == common.TopUpStatusExpired ||
		ext.Status == model.TopUpStatusReplaced ||
		ext.Status == model.TopUpStatusRefunded {
		return model.ErrTopUpStatusInvalid
	}
	if ext.GatewayTradeId == "" || ext.PayAddress == "" {
		if ext.Status != common.TopUpStatusPending {
			return model.ErrTopUpStatusInvalid
		}
		return errors.New("bepusdt checkout details are not available yet")
	}
	verified, err := (adtyBEpusdtProvider{}).Query(ctx, ext)
	if err != nil {
		return err
	}
	if verified == nil || verified.GatewayTradeId != facts.GatewayTradeId ||
		!bepusdtTokenMatches(verified.Method, verified.PayAddress, facts.PayAddress) {
		return model.ErrPaymentMethodMismatch
	}
	if !verified.PaidAmount.Equal(facts.PaidAmount) || !verified.FiatAmount.Equal(facts.FiatAmount) {
		return model.ErrPaymentAmountMismatch
	}
	facts.Method = verified.Method
	return nil
}

// Query uses BEpusdt's public checkout Info contract. Its response has no
// signature: trust only the original HTTPS origin and bind every payment fact
// to the frozen local order. Disabling new checkouts does not disable recovery.
func (adtyBEpusdtProvider) Query(ctx context.Context, ext *model.PaymentOrder) (*model.AdtyPaymentFacts, error) {
	if ext == nil || ext.Provider != model.PaymentProviderAdtyBEpusdt || ext.TradeNo == "" ||
		ext.GatewayTradeId == "" || ext.PayAddress == "" ||
		!strings.HasPrefix(ext.Method, "usdt.") || ext.PayCurrency != "USDT" || !ext.PayAmount.IsPositive() {
		return nil, model.ErrPaymentMethodMismatch
	}
	endpoint, ok := adtyBEpusdtQueryableEndpoint(ext)
	if !ok {
		return nil, errors.New("original HTTPS BEpusdt gateway is unavailable")
	}
	data, err := fetchBEpusdtPayInfo(ctx, endpoint, ext.GatewayTradeId)
	if err != nil {
		return nil, err
	}
	if data.TradeID != ext.GatewayTradeId || data.OrderID != ext.TradeNo || data.TradeType != ext.Method || !bepusdtTokenMatches(ext.Method, data.Token, ext.PayAddress) || data.Fiat != "USD" {
		return nil, model.ErrPaymentMethodMismatch
	}
	switch *data.Status {
	case 5:
		return nil, ErrAdtyPaymentConfirming
	case 1:
		return nil, ErrAdtyPaymentPending
	case 2:
		// Paid — verify amounts and currency below.
	case 3, 4, 6:
		// Confirmed terminal unpaid: expired (3), canceled (4), or failed (6).
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected BEpusdt payment status %d", *data.Status)
	}
	fiat, fiatErr := decimalFromJSON(data.Money)
	amount, amountErr := decimalFromJSON(data.ActualAmount)
	ratio := ext.TopupGroupRatio
	if !ratio.IsPositive() {
		ratio = decimal.NewFromInt(1)
	}
	expectedFiat := ext.FaceUSD.Mul(ratio).Round(2)
	if fiatErr != nil || amountErr != nil || !fiat.IsPositive() || !amount.IsPositive() ||
		!fiat.Equal(expectedFiat) || amount.LessThan(ext.PayAmount) ||
		(expectedFiat.IsPositive() && amount.LessThan(expectedFiat)) {
		return nil, model.ErrPaymentAmountMismatch
	}
	return &model.AdtyPaymentFacts{
		Provider: ext.Provider, Method: ext.Method, PaidAmount: amount, FiatAmount: fiat,
		PaidCurrency: "USDT", PayAddress: data.Token, GatewayTradeId: data.TradeID,
		Source: model.AdtyPaymentSourceQuery,
	}, nil
}
