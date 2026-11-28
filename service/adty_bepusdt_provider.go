package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/shopspring/decimal"
)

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
	return CancelBEpusdtOrder(ext.GatewayTradeId)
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
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/v1/pay/info"
	endpoint.RawPath = ""
	injectedTestClient := isBEpusdtTestClientInjected(ctx)
	if err := validateBEpusdtOutboundURL(endpoint.String(), injectedTestClient); err != nil {
		return nil, errors.New("original HTTPS BEpusdt gateway is unavailable")
	}
	payload, err := common.Marshal(map[string]string{"trade_id": ext.GatewayTradeId})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("BEpusdt order query failed")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	baseClient := adtyVerifiedPaymentClientFromContext(ctx)
	if baseClient == nil && bepusdtHTTPClient != nil {
		baseClient = bepusdtHTTPClient()
	}
	// Relay's global TLS opt-out must not authenticate an unsigned payment
	// response. Enforce verified TLS >= 1.2 + chain check, no redirects, bounded timeout, and SSRF protection.
	client, cleanup, cErr := prepareBEpusdtHTTPClient(baseClient, true, true, 10*time.Second)
	if cErr != nil {
		return nil, errors.New("verified BEpusdt HTTPS transport is unavailable")
	}
	defer cleanup()
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("BEpusdt order query failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("BEpusdt order query failed")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, errors.New("BEpusdt order query returned an invalid response")
	}
	var result struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			TradeID      string            `json:"trade_id"`
			OrderID      string            `json:"order_id"`
			TradeType    string            `json:"trade_type"`
			Status       *int              `json:"status"`
			Money        common.RawMessage `json:"money"`
			ActualAmount common.RawMessage `json:"actual_amount"`
			Token        string            `json:"token"`
			Fiat         string            `json:"fiat"`
		} `json:"data"`
	}
	if common.Unmarshal(raw, &result) != nil || result.StatusCode != http.StatusOK || result.Data.Status == nil ||
		*result.Data.Status < 1 || *result.Data.Status > 6 {
		return nil, errors.New("BEpusdt order query returned an invalid response")
	}
	data := result.Data
	if data.TradeID != ext.GatewayTradeId || data.OrderID != ext.TradeNo || data.TradeType != ext.Method || !bepusdtTokenMatches(ext.Method, data.Token, ext.PayAddress) || data.Fiat != "USD" {
		return nil, model.ErrPaymentMethodMismatch
	}
	if *data.Status == 5 {
		return nil, ErrAdtyPaymentConfirming
	}
	if *data.Status != 2 {
		return nil, nil
	}
	fiat, fiatErr := decimalFromJSON(data.Money)
	amount, amountErr := decimalFromJSON(data.ActualAmount)
	ratio := ext.TopupGroupRatio
	if !ratio.IsPositive() {
		ratio = decimal.NewFromInt(1)
	}
	if fiatErr != nil || amountErr != nil || !fiat.IsPositive() || !amount.IsPositive() ||
		!fiat.Equal(ext.FaceUSD.Mul(ratio).Round(2)) || amount.LessThan(ext.PayAmount) {
		return nil, model.ErrPaymentAmountMismatch
	}
	return &model.AdtyPaymentFacts{
		Provider: ext.Provider, Method: ext.Method, PaidAmount: amount, FiatAmount: fiat,
		PaidCurrency: "USDT", PayAddress: data.Token, GatewayTradeId: data.TradeID,
		Source: model.AdtyPaymentSourceQuery,
	}, nil
}
