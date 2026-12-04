package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/shopspring/decimal"
)

// 从旧项目移植并改写（任务 4.1）：按 USD 下单，token 是收款地址，expiration_time 是剩余秒数，
// 签名照 BEpusdt 的 EpusdtSign：参数按键名排序、跳过 signature 和空值、值用 %v 拼接、末尾接密钥取 md5。

const bepusdtTimeoutSeconds = 900

var errBEpusdtCreateInfoUnavailable = errors.New("bepusdt checkout verification unavailable")

// BEpusdtCreateRequest 是下单参数。
type BEpusdtCreateRequest struct {
	VerifyOrder bool
	OrderID     string
	AmountUSD   decimal.Decimal
	TradeType   string
	NotifyURL   string
	RedirectURL string
	Name        string
	Timeout     int // 秒，官方允许范围 180..3600
}

// BEpusdtOrder 是网关返回的订单。
type BEpusdtOrder struct {
	TradeId      string
	Address      string
	ActualAmount decimal.Decimal
	ExpireAt     int64 // 收到响应的时间 + expiration_time
	PaymentURL   string
	GatewayBase  string
	Status       int // 1=待支付 2=已支付 3=已过期 4=已取消 5=链上确认中 6=确认失败（幂等复用时返回）
}

// BEpusdtGatewayError 是网关返回的业务错误（status_code 不是 200）。
type BEpusdtGatewayError struct {
	StatusCode int
	Message    string
}

func (err BEpusdtGatewayError) Error() string {
	return fmt.Sprintf("bepusdt status %d: %s", err.StatusCode, err.Message)
}

var (
	errBEpusdtNotConfigured = errors.New("bepusdt is not configured")
	errBEpusdtChainDisabled = errors.New("bepusdt chain is not enabled")
	errBEpusdtUnsafeTarget  = errors.New("bepusdt gateway URL must be a public https:// endpoint")
	// bepusdtHTTPClient 默认使用带超时、禁重定向与 SSRF 校验的客户端，单元测试可显式替换。
	bepusdtHTTPClient = defaultBEpusdtHTTPClient
)

func bepusdtNow() time.Time { return time.Now() }

func defaultBEpusdtHTTPClient() *http.Client {
	return getAdtyEpayStrictNoRedirectSSRFClient(15 * time.Second)
}

func isBEpusdtTestClientInjected(ctx context.Context) bool {
	if adtyVerifiedPaymentClientFromContext(ctx) != nil {
		return true
	}
	if bepusdtHTTPClient == nil {
		return false
	}
	return reflect.ValueOf(bepusdtHTTPClient).Pointer() != reflect.ValueOf(defaultBEpusdtHTTPClient).Pointer()
}

func isBEpusdtLoopbackHost(rawHost string) bool {
	host := strings.ToLower(strings.TrimRight(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, isIP, err := common.ParseSSRFIPLiteral(host)
	return err == nil && isIP && ip.IsLoopback()
}

func normalizeBEpusdtPaymentURL(rawPaymentURL, baseURL string) string {
	trimmedPay := strings.TrimSpace(rawPaymentURL)
	if trimmedPay == "" {
		return ""
	}
	payURL, err := url.Parse(trimmedPay)
	if err != nil || payURL == nil || !strings.EqualFold(payURL.Scheme, "http") || payURL.User != nil {
		return trimmedPay
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base == nil || !strings.EqualFold(base.Scheme, "https") || base.Host == "" {
		return trimmedPay
	}
	if !strings.EqualFold(payURL.Hostname(), base.Hostname()) {
		return trimmedPay
	}
	payPort := payURL.Port()
	basePort := base.Port()
	payDefault := payPort == "" || payPort == "80"
	baseDefault := basePort == "" || basePort == "443"
	if payDefault && baseDefault {
		payURL.Scheme = "https"
		host := base.Hostname()
		if strings.Contains(host, ":") {
			payURL.Host = "[" + host + "]"
		} else {
			payURL.Host = host
		}
		return payURL.String()
	}
	if !payDefault && payPort == basePort {
		payURL.Scheme = "https"
		payURL.Host = base.Host
		return payURL.String()
	}
	return trimmedPay
}

func validateBEpusdtOutboundURL(rawURL string, allowInjectedTestTarget bool) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil || strings.TrimSpace(parsed.Host) == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errBEpusdtUnsafeTarget
	}
	if allowInjectedTestTarget {
		if strings.EqualFold(parsed.Scheme, "https") {
			return nil
		}
		if strings.EqualFold(parsed.Scheme, "http") && isBEpusdtLoopbackHost(parsed.Hostname()) {
			return nil
		}
		return errBEpusdtUnsafeTarget
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return errBEpusdtUnsafeTarget
	}
	// Always enforce strict SSRF validation (deny private, loopback, link-local,
	// and cloud metadata addresses) before dialing in production.
	if err := common.ValidateURLWithFetchSetting(parsed.String(), true, false, false, false, nil, nil, nil, true); err != nil {
		return fmt.Errorf("%w: %v", errBEpusdtUnsafeTarget, err)
	}
	return nil
}

func prepareBEpusdtHTTPClient(baseClient *http.Client, requireVerifiedTLS, resetServerName bool, maxTimeout time.Duration) (http.Client, func(), error) {
	if baseClient == nil {
		baseClient = defaultBEpusdtHTTPClient()
	}
	client := *baseClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if maxTimeout <= 0 {
		maxTimeout = 15 * time.Second
	}
	if client.Timeout <= 0 || client.Timeout > maxTimeout {
		client.Timeout = maxTimeout
	}
	cleanup := func() {}
	baseTransport := client.Transport
	if baseTransport == nil {
		baseTransport = defaultBEpusdtHTTPClient().Transport
		client.Transport = baseTransport
	}
	if rt, ok := baseTransport.(*ssrfProtectedRoundTripper); ok && rt != nil {
		if requireVerifiedTLS && (!rt.forceVerifiedTLS || rt.insecureSkipVerify) {
			return http.Client{}, cleanup, ErrAdtyUnverifiedPaymentTLS
		}
		return client, cleanup, nil
	}
	if requireVerifiedTLS {
		tr, ok := baseTransport.(*http.Transport)
		if !ok || tr == nil || (resetServerName && (tr.DialTLS != nil || tr.DialTLSContext != nil)) {
			return http.Client{}, cleanup, ErrAdtyUnverifiedPaymentTLS
		}
		verifiedTransport, err := cloneAdtyVerifiedPaymentTransport(tr)
		if err != nil {
			return http.Client{}, cleanup, err
		}
		if resetServerName {
			verifiedTransport.TLSClientConfig.ServerName = ""
		}
		client.Transport = verifiedTransport
		cleanup = verifiedTransport.CloseIdleConnections
	}
	return client, cleanup, nil
}

// BEpusdtSign 计算签名。values 里的数字要是 float64（JSON 解码出来的样子），和网关的 %v 一致。
func BEpusdtSign(values map[string]any, secret string) string {
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if key == "signature" || value == nil {
			continue
		}
		if text, ok := value.(string); ok && text == "" {
			continue
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var b strings.Builder
	for i, key := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		fmt.Fprintf(&b, "%s=%v", key, values[key])
	}
	b.WriteString(secret)
	sum := md5.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// VerifyBEpusdtSignature 用当前密钥验签，常量时间比较。
func VerifyBEpusdtSignature(values map[string]any) bool {
	secret := strings.TrimSpace(setting.GetBEpusdtSetting().Secret)
	got, _ := values["signature"].(string)
	if secret == "" || got == "" {
		return false
	}
	want := BEpusdtSign(values, secret)
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(want)) == 1
}

// bepusdtSignedBody 把请求体做一次 JSON 往返，按解出来的 map 签名，再把签名放回去。
func bepusdtSignedBody(body map[string]any, secret string) ([]byte, error) {
	raw, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	values := map[string]any{}
	if err := common.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	body["signature"] = BEpusdtSign(values, secret)
	return common.Marshal(body)
}

type bepusdtResponse struct {
	StatusCode int               `json:"status_code"`
	Message    string            `json:"message"`
	Data       common.RawMessage `json:"data"`
}

func bepusdtPostWithConfig(ctx context.Context, path string, body map[string]any, requireEnabled bool, cfg *setting.BEpusdtSetting) (common.RawMessage, error) {
	if requireEnabled && !cfg.Enabled {
		return nil, errBEpusdtNotConfigured
	}
	baseURL, err := setting.ValidateBEpusdtBaseURL(cfg.BaseURL)
	secret := strings.TrimSpace(cfg.Secret)
	if err != nil || baseURL == "" || secret == "" {
		return nil, errBEpusdtNotConfigured
	}
	payload, err := bepusdtSignedBody(body, secret)
	if err != nil {
		return nil, err
	}
	targetURL := strings.TrimRight(baseURL, "/") + path
	injectedTestClient := isBEpusdtTestClientInjected(ctx)
	allowPrivateForTest := setting.IsBEpusdtPrivateURLAllowedForTest()
	if err := validateBEpusdtOutboundURL(targetURL, injectedTestClient || allowPrivateForTest); err != nil {
		return nil, common.SanitizeOutboundError(err, secret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, common.SanitizeOutboundError(err, secret)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	// R3-001: Never follow redirects, bound timeouts, and enforce verified TLS + SSRF protection.
	var baseClient *http.Client
	if !injectedTestClient && allowPrivateForTest {
		baseClient = &http.Client{Timeout: 15 * time.Second, Transport: http.DefaultTransport}
	} else if bepusdtHTTPClient != nil {
		baseClient = bepusdtHTTPClient()
	}
	client, cleanup, cErr := prepareBEpusdtHTTPClient(baseClient, strings.EqualFold(req.URL.Scheme, "https"), false, 15*time.Second)
	if cErr != nil {
		return nil, cErr
	}
	defer cleanup()
	resp, err := client.Do(req)
	if err != nil {
		return nil, common.SanitizeOutboundError(err, secret)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, common.SanitizeOutboundError(err, secret)
	}
	var parsed bepusdtResponse
	if err := common.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("bepusdt %s: http %d, not json", path, resp.StatusCode)
	}
	if parsed.StatusCode != http.StatusOK {
		return nil, BEpusdtGatewayError{StatusCode: parsed.StatusCode, Message: parsed.Message}
	}
	return parsed.Data, nil
}

// CreateBEpusdtOrder 下单：fiat=USD、rate="1"（字符串），amount 和 timeout 是数字。
func CreateBEpusdtOrder(req BEpusdtCreateRequest) (*BEpusdtOrder, error) {
	return CreateBEpusdtOrderContext(context.Background(), req)
}

// CreateBEpusdtOrderContext 使用调用方 ctx 下单；ctx 为空或未设超时时默认 15 秒超时。
func CreateBEpusdtOrderContext(ctx context.Context, req BEpusdtCreateRequest) (*BEpusdtOrder, error) {
	if !setting.BEpusdtChainEnabled(req.TradeType) {
		return nil, errBEpusdtChainDisabled
	}
	timeout := req.Timeout
	if timeout < 180 {
		timeout = bepusdtTimeoutSeconds
	} else if timeout > 3600 {
		timeout = 3600
	}
	amount, _ := req.AmountUSD.Float64()
	body := map[string]any{
		"order_id":     req.OrderID,
		"amount":       amount,
		"fiat":         "USD",
		"trade_type":   req.TradeType,
		"timeout":      timeout,
		"rate":         "1",
		"notify_url":   req.NotifyURL,
		"redirect_url": req.RedirectURL,
	}
	if req.Name != "" {
		body["name"] = req.Name
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	cfg := setting.GetBEpusdtSetting()
	data, err := bepusdtPostWithConfig(ctx, "/api/v1/order/create-transaction", body, true, cfg)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		OrderID        string            `json:"order_id"`
		TradeType      string            `json:"trade_type"`
		Fiat           string            `json:"fiat"`
		Money          common.RawMessage `json:"amount"`
		TradeId        string            `json:"trade_id"`
		ActualAmount   common.RawMessage `json:"actual_amount"`
		Token          string            `json:"token"`
		ExpirationTime common.RawMessage `json:"expiration_time"`
		PaymentURL     string            `json:"payment_url"`
		Status         int               `json:"status"`
	}
	if err := common.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	if req.VerifyOrder {
		money, err := decimalFromJSON(parsed.Money)
		if err != nil || !money.Equal(req.AmountUSD) || parsed.OrderID != req.OrderID ||
			(parsed.TradeType != "" && parsed.TradeType != req.TradeType) ||
			(parsed.Fiat != "" && parsed.Fiat != "USD") {
			return nil, fmt.Errorf("bepusdt returned a different order")
		}
	}
	actual, err := decimalFromJSON(parsed.ActualAmount)
	if err != nil || !actual.IsPositive() || parsed.Token == "" || parsed.TradeId == "" {
		return nil, fmt.Errorf("bepusdt returned an incomplete order")
	}
	if actual.LessThan(req.AmountUSD) || actual.GreaterThan(req.AmountUSD.Add(decimal.NewFromInt(10))) {
		return nil, fmt.Errorf("bepusdt returned out-of-range actual_amount %s for order amount %s USD", actual.String(), req.AmountUSD.String())
	}
	if req.VerifyOrder && (parsed.TradeType == "" || parsed.Fiat == "") {
		endpoint, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
		if err != nil {
			return nil, err
		}
		info, err := fetchBEpusdtPayInfo(ctx, endpoint, parsed.TradeId)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errBEpusdtCreateInfoUnavailable, err)
		}
		fiat, fiatErr := decimalFromJSON(info.Money)
		paid, paidErr := decimalFromJSON(info.ActualAmount)
		if info.OrderID != req.OrderID || info.TradeID != parsed.TradeId ||
			info.TradeType != req.TradeType || info.Fiat != "USD" ||
			!bepusdtTokenMatches(req.TradeType, info.Token, parsed.Token) ||
			fiatErr != nil || !fiat.Equal(req.AmountUSD) || paidErr != nil || !paid.Equal(actual) {
			return nil, fmt.Errorf("%w: conflicting checkout details", errBEpusdtCreateInfoUnavailable)
		}
		parsed.Status = *info.Status
	}
	expires := parseBEpusdtExpirationSeconds(parsed.ExpirationTime)
	expireAt := int64(0)
	if parsed.Status == 0 || parsed.Status == 1 {
		if expires <= 0 {
			expires = int64(timeout)
		}
		expireAt = bepusdtNow().Unix() + expires
	}
	return &BEpusdtOrder{
		TradeId:      parsed.TradeId,
		Address:      parsed.Token,
		ActualAmount: actual,
		ExpireAt:     expireAt,
		PaymentURL:   normalizeBEpusdtPaymentURL(parsed.PaymentURL, cfg.BaseURL),
		GatewayBase:  strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		Status:       parsed.Status,
	}, nil
}

// parseBEpusdtExpirationSeconds tolerates uint64 underflow values returned by
// upstream BEpusdt when an idempotently replayed order has already expired
// (e.g. uint64(negativeDuration) > math.MaxInt64), treating out-of-range values
// as 0 instead of failing JSON decoding (C2-P1-04).
func parseBEpusdtExpirationSeconds(raw common.RawMessage) int64 {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" || text == "null" {
		return 0
	}
	const maxReasonableSeconds = 86400 * 365
	if v, err := strconv.ParseInt(text, 10, 64); err == nil {
		if v <= 0 || v > maxReasonableSeconds {
			return 0
		}
		return v
	}
	if u, err := strconv.ParseUint(text, 10, 64); err == nil {
		if u == 0 || u > maxReasonableSeconds {
			return 0
		}
		return int64(u)
	}
	return 0
}

// CancelBEpusdtOrder 取消等待支付的订单。
// 停用新单（cfg.Enabled=false）不应阻断历史待支付订单的取消，仍要求有效网关地址与密钥。
// 仅当网关成功取消，或网关回「已取消/已过期/不存在/已关闭/状态不允许取消」后经 HTTPS /api/v1/pay/info
// 再次核实为终态未付（3/4/6）时返回 nil；检测到已支付或链上确认中（2/5）时返回 ErrAdtyPaymentDetected；
// 其余网络超时、HTTP 非 HTTPS 查单、查单失败、状态仍为 1 或未知网关错误原样返回，禁止本地误取消并释放分站保障预留（A.8 / R2-019）。
// 外呼都在调用方事务/行锁之外完成。
func CancelBEpusdtOrder(tradeId string) error {
	return CancelBEpusdtOrderContext(adtyBackgroundContext(), tradeId)
}

func CancelBEpusdtOrderContext(parentCtx context.Context, tradeId string) error {
	if strings.TrimSpace(tradeId) == "" {
		return nil
	}
	if parentCtx == nil {
		parentCtx = adtyBackgroundContext()
	}
	ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
	defer cancel()
	_, err := bepusdtPostWithConfig(ctx, "/api/v1/order/cancel-transaction", map[string]any{"trade_id": tradeId}, false, setting.GetBEpusdtSetting())
	if err == nil {
		return nil
	}
	if bepusdtPaymentDetected(err) {
		return fmt.Errorf("%w: %s", ErrAdtyPaymentDetected, err.Error())
	}
	// 网关回「订单不存在/已关闭/已过期」与「状态不允许取消」一样只是一面之词（官方取消接口里
	// 查不到订单就回「订单不存在」），必须再经 pay/info 核到终态未付才算数。
	if bepusdtStatusDisallowsCancel(err) || bepusdtAlreadyCanceled(err) {
		queryCtx, queryCancel := context.WithTimeout(parentCtx, 8*time.Second)
		status, ok := queryBEpusdtOrderStatus(queryCtx, tradeId)
		queryCancel()
		if ok {
			switch status {
			case 2, 5:
				return fmt.Errorf("%w: %s", ErrAdtyPaymentDetected, err.Error())
			case 3, 4, 6:
				return nil
			}
		}
		return err
	}
	return err
}

func bepusdtStatusDisallowsCancel(err error) bool {
	var gateway BEpusdtGatewayError
	if !errors.As(err, &gateway) {
		return false
	}
	msg := strings.TrimSpace(gateway.Message)
	lower := strings.ToLower(msg)
	return strings.Contains(msg, "状态不允许取消") || strings.Contains(lower, "status does not allow")
}

type bepusdtPayInfoData struct {
	TradeID      string            `json:"trade_id"`
	OrderID      string            `json:"order_id"`
	TradeType    string            `json:"trade_type"`
	Status       *int              `json:"status"`
	Money        common.RawMessage `json:"money"`
	ActualAmount common.RawMessage `json:"actual_amount"`
	Token        string            `json:"token"`
	Fiat         string            `json:"fiat"`
}

// fetchBEpusdtPayInfo queries BEpusdt's public /api/v1/pay/info over verified
// HTTPS only (plain HTTP gateways cannot authenticate unsigned status responses).
func fetchBEpusdtPayInfo(ctx context.Context, baseEndpoint *url.URL, tradeID string) (*bepusdtPayInfoData, error) {
	if baseEndpoint == nil || !strings.EqualFold(baseEndpoint.Scheme, "https") ||
		strings.TrimSpace(baseEndpoint.Host) == "" || baseEndpoint.User != nil ||
		baseEndpoint.RawQuery != "" || baseEndpoint.Fragment != "" {
		return nil, errors.New("original HTTPS BEpusdt gateway is unavailable")
	}
	endpoint := *baseEndpoint
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/v1/pay/info"
	endpoint.RawPath = ""
	injectedTestClient := isBEpusdtTestClientInjected(ctx)
	if err := validateBEpusdtOutboundURL(endpoint.String(), injectedTestClient); err != nil {
		return nil, errors.New("original HTTPS BEpusdt gateway is unavailable")
	}
	payload, err := common.Marshal(map[string]string{"trade_id": tradeID})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("BEpusdt order query failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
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
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("BEpusdt order query failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("BEpusdt order query failed")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, errors.New("BEpusdt order query returned an invalid response")
	}
	var parsed struct {
		StatusCode int                `json:"status_code"`
		Data       bepusdtPayInfoData `json:"data"`
	}
	if common.Unmarshal(raw, &parsed) != nil || parsed.StatusCode != http.StatusOK ||
		parsed.Data.Status == nil || *parsed.Data.Status < 1 || *parsed.Data.Status > 6 {
		return nil, errors.New("BEpusdt order query returned an invalid response")
	}
	return &parsed.Data, nil
}

// queryBEpusdtOrderStatus queries BEpusdt's public /api/v1/pay/info over verified
// HTTPS only (plain HTTP gateways cannot authenticate unsigned status responses).
func queryBEpusdtOrderStatus(ctx context.Context, tradeId string) (int, bool) {
	cfg := setting.GetBEpusdtSetting()
	endpoint, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil {
		return 0, false
	}
	data, err := fetchBEpusdtPayInfo(ctx, endpoint, tradeId)
	if err != nil || data.TradeID != tradeId {
		return 0, false
	}
	return *data.Status, true
}

func bepusdtAlreadyCanceled(err error) bool {
	var gateway BEpusdtGatewayError
	if !errors.As(err, &gateway) {
		return false
	}
	msg := strings.TrimSpace(gateway.Message)
	lower := strings.ToLower(msg)
	// R3-012: Reject negation/failure phrases first so "cannot cancel" or "cancel failed"
	// is never misclassified as an already-canceled terminal order.
	for _, neg := range []string{"cannot", "can't", "unable", "fail", "error", "denied", "refuse", "invalid", "无法", "不能", "失败", "错误"} {
		if strings.Contains(lower, neg) || strings.Contains(msg, neg) {
			return false
		}
	}
	for _, phrase := range []string{"already cancel", "canceled", "cancelled", "expired", "not found", "not exist", "closed"} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return strings.Contains(msg, "已取消") || strings.Contains(msg, "已过期") || strings.Contains(msg, "不存在") || strings.Contains(msg, "已关闭")
}

// bepusdtPaymentDetected 只认网关原文里的肯定到账说法，排除 unpaid / not paid / 未转账 等否定表达。
func bepusdtPaymentDetected(err error) bool {
	var gateway BEpusdtGatewayError
	if !errors.As(err, &gateway) {
		return false
	}
	msg := strings.TrimSpace(gateway.Message)
	lower := strings.ToLower(msg)
	if bepusdtContainsAffirmativeWord(lower, "paid") || bepusdtContainsAffirmativeWord(lower, "transfer") {
		return true
	}
	if strings.Contains(msg, "已支付") || strings.Contains(msg, "支付成功") {
		return true
	}
	if strings.Contains(msg, "转账") && !strings.Contains(msg, "未转账") && !strings.Contains(msg, "没有转账") && !strings.Contains(msg, "无转账") {
		return true
	}
	return false
}

func bepusdtContainsAffirmativeWord(lower, word string) bool {
	search := lower
	offset := 0
	for {
		idx := strings.Index(search, word)
		if idx < 0 {
			return false
		}
		absIdx := offset + idx
		// Reject word embedded inside a negative prefix like "unpaid".
		prevIsLetter := absIdx > 0 && lower[absIdx-1] >= 'a' && lower[absIdx-1] <= 'z'
		if !prevIsLetter {
			prefix := strings.TrimRight(lower[:absIdx], " \t\r\n-:;,")
			negated := false
			for _, neg := range []string{"not", "not yet", "never", "no", "non", "without"} {
				if prefix == neg || (strings.HasSuffix(prefix, neg) && len(prefix) > len(neg) && !(prefix[len(prefix)-len(neg)-1] >= 'a' && prefix[len(prefix)-len(neg)-1] <= 'z')) {
					negated = true
					break
				}
			}
			if !negated {
				return true
			}
		}
		step := idx + len(word)
		offset += step
		search = search[step:]
	}
}

// decimalFromJSON 接受 JSON 字符串或数字（有界十进制防大指数 DoS，R7-03）。
func decimalFromJSON(raw common.RawMessage) (decimal.Decimal, error) {
	text := strings.TrimSpace(string(raw))
	text = strings.Trim(text, `"`)
	return common.ParseBoundedDecimalString(text, 18, 8)
}

// AdtyDecimalFromAny 把回调里的值（float64 或字符串）转成 decimal。float64 按最短表示转换。
func AdtyDecimalFromAny(value any) (decimal.Decimal, error) {
	switch typed := value.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return decimal.Zero, fmt.Errorf("not a finite number")
		}
		return common.ParseBoundedDecimalString(strconv.FormatFloat(typed, 'f', -1, 64), 18, 8)
	case string:
		return common.ParseBoundedDecimalString(typed, 18, 8)
	case common.Number:
		return common.ParseBoundedDecimalString(typed.String(), 18, 8)
	}
	return decimal.Zero, fmt.Errorf("not a number: %v", value)
}
