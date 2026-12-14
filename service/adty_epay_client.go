package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/shopspring/decimal"
)

// 易支付的 API 下单、页面跳转、查单和探活（任务 5.2、5.3）。各家程序有差异，返回字段要容错。

// AdtyEpayCreateRequest 是一笔易支付下单。
type AdtyEpayCreateRequest struct {
	TradeNo, Name, ClientIP, Device string
	MoneyCNY                        decimal.Decimal
	NotifyURL, ReturnURL            string // ReturnURL 不带 query
	APIMethod                       string // 可选：RSA v2 /api/pay/create 指定 method（如 web/jump）；留空时默认 web 并在 html 时安全降级
}

// AdtyEpayCreateResult 是网关返回的支付信息。Mode 是 qrcode、payurl、urlscheme 或 submit。
type AdtyEpayCreateResult struct{ Mode, QRCode, PayURL, URLScheme, GatewayTradeNo string }

// AdtyEpayQueryResult 是查单结果。查单返回没有签名，只对 https 网关当真。
var errEpayOrderAbsent = fmt.Errorf("epay order was not found")

type AdtyEpayQueryResult struct {
	PaidAt         int64
	Paid           bool
	Refunded       bool
	RawStatus      string
	MoneyCNY       decimal.Decimal
	TypeCode       string
	GatewayTradeNo string
	OutTradeNo     string
	MerchantId     string
}

func epayRawString(raw common.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := common.Unmarshal(raw, &s); err == nil {
			return strings.TrimSpace(s)
		}
	}
	return strings.Trim(trimmed, `"`)
}

var (
	adtyEpayStrictSSRFClientOnce sync.Once
	adtyEpayStrictSSRFClient     *http.Client
)

func adtyEpayAllowedPorts() []string {
	if fetchSetting := system_setting.GetFetchSetting(); fetchSetting != nil && len(fetchSetting.AllowedPorts) > 0 {
		return fetchSetting.AllowedPorts
	}
	return []string{"80", "443", "8080", "8443"}
}

func adtyEpayAlwaysOnSSRFProtection() (*common.SSRFProtection, bool, error) {
	protection, err := common.NewSSRFProtectionFromFetchSetting(
		false, // always deny private, loopback, link-local, unspecified, multicast, and CGNAT IPs
		false, // domain blacklist mode (empty list allows public hosts)
		false, // IP blacklist mode (empty list allows public IPs while private/loopback remain blocked)
		nil,
		nil,
		adtyEpayAllowedPorts(),
		true, // always validate resolved IPs for domain targets (anti-DNS-rebinding)
	)
	if err != nil {
		return nil, true, err
	}
	return protection, true, nil
}

// getAdtyEpayStrictNoRedirectSSRFClient returns a pooled outbound HTTP client
// for Epay gateways that unconditionally enforces dial-time private/loopback IP
// blocking, shared port-allowlist policy, verified TLS >= 1.2, and no redirects,
// regardless of global FetchSetting.EnableSSRFProtection / AllowPrivateIp.
func getAdtyEpayStrictNoRedirectSSRFClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	adtyEpayStrictSSRFClientOnce.Do(func() {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		adtyEpayStrictSSRFClient = &http.Client{
			Timeout: 30 * time.Second,
			Transport: &ssrfProtectedRoundTripper{
				resolver:         net.DefaultResolver,
				dialContext:      netDialer.DialContext,
				getProtection:    adtyEpayAlwaysOnSSRFProtection,
				proxy:            http.ProxyFromEnvironment,
				forceVerifiedTLS: true,
				transports:       make(map[string]*http.Transport),
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	client := *adtyEpayStrictSSRFClient
	client.Timeout = timeout
	return &client
}

var adtyEpayHTTPClient = func() *http.Client {
	return getAdtyEpayStrictNoRedirectSSRFClient(30 * time.Second)
}

// ValidateEpayGatewayURL trims and validates an Epay channel gateway URL:
// requires http:// or https:// with a non-empty public host and allowed port,
// and rejects credentials (userinfo), query strings, fragments, whitespace/
// control chars, localhost, and private/loopback/link-local/metadata IP literals.
func ValidateEpayGatewayURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", common.NewMessage("The gateway address must be a valid public http:// or https:// URL without credentials, query, or fragment")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		strings.TrimSpace(parsed.Hostname()) == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", common.NewMessage("The gateway address must be a valid public http:// or https:// URL without credentials, query, or fragment")
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(parsed.Hostname()), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", common.NewMessage("The gateway address cannot target a local or private network address")
	}
	port := 443
	if parsed.Scheme == "http" {
		port = 80
	}
	if portStr := strings.TrimSpace(parsed.Port()); portStr != "" {
		parsedPort, pErr := strconv.Atoi(portStr)
		if pErr != nil || parsedPort < 1 || parsedPort > 65535 {
			return "", common.NewMessage("The gateway address must be a valid public http:// or https:// URL without credentials, query, or fragment")
		}
		port = parsedPort
	}
	protection, _, protErr := adtyEpayAlwaysOnSSRFProtection()
	if protErr != nil {
		return "", common.NewMessage("The gateway address must be a valid public http:// or https:// URL without credentials, query, or fragment")
	}
	if err := protection.ValidateNetworkTarget(host, port); err != nil {
		if strings.Contains(err.Error(), "port ") {
			return "", common.NewMessage("The gateway address must be a valid public http:// or https:// URL without credentials, query, or fragment")
		}
		return "", common.NewMessage("The gateway address cannot target a local or private network address")
	}
	return trimmed, nil
}

// ValidateEpayGatewayURLForSignType enforces https:// for MD5 channels (which
// transmit plaintext merchant keys in api.php query parameters and unsigned
// responses) while allowing public http:// or https:// for signed RSA v2 channels.
func ValidateEpayGatewayURLForSignType(raw, signType string) (string, error) {
	validated, err := ValidateEpayGatewayURL(raw)
	if err != nil {
		return "", err
	}
	if strings.ToUpper(strings.TrimSpace(signType)) != model.AdtyEpaySignTypeRSA &&
		!strings.HasPrefix(strings.ToLower(validated), "https://") {
		return "", common.NewMessage("MD5 Epay channels must use an https:// gateway address")
	}
	return validated, nil
}

func adtyEpayMD5RequiresHTTPS(channel *model.AdtyEpayChannel) error {
	if channel == nil || channel.IsRSA() {
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(channel.GatewayURL)), "https://") {
		return ErrAdtyEpayQueryRequiresHTTPS
	}
	return nil
}

func adtyEpayEndpoint(channel *model.AdtyEpayChannel, path string) string {
	base := strings.TrimRight(strings.TrimSpace(channel.GatewayURL), "/")
	for _, suffix := range []string{
		"/api/pay/submit", "/api/pay/create", "/api/pay/query", "/api/merchant/info",
		"/submit.php", "/mapi.php", "/api.php",
	} {
		base = strings.TrimSuffix(base, suffix)
	}
	return base + path
}

// adtyEpayOrderParams 是 mapi.php 和 submit.php 共用的参数，签名用原值。
func adtyEpayOrderParams(channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, req AdtyEpayCreateRequest) map[string]string {
	typeCode := method.TypeCode
	if typeCode == "" {
		typeCode = method.Method
	}
	params := map[string]string{
		"pid":          channel.MerchantId,
		"type":         typeCode,
		"out_trade_no": req.TradeNo,
		"notify_url":   req.NotifyURL,
		"name":         req.Name,
		"money":        req.MoneyCNY.StringFixed(2),
	}
	if strings.TrimSpace(req.ReturnURL) != "" {
		params["return_url"] = req.ReturnURL
	}
	return params
}

func buildAdtyEpaySubmitResult(channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, req AdtyEpayCreateRequest, gatewayTradeNo string) (*AdtyEpayCreateResult, error) {
	params := adtyEpayOrderParams(channel, method, req)
	if strings.TrimSpace(params["return_url"]) == "" {
		if callback := strings.TrimRight(strings.TrimSpace(GetCallbackAddress()), "/"); callback != "" {
			params["return_url"] = callback + "/wallet"
		}
	}
	if channel.IsRSA() && strings.TrimSpace(req.Device) != "" {
		params["device"] = req.Device
	}
	signed, err := EpaySignChannelParams(channel, params)
	if err != nil {
		return nil, err
	}
	values := url.Values{}
	for key, value := range signed {
		values.Set(key, value)
	}
	submitPath := "/submit.php"
	if channel.IsRSA() {
		submitPath = "/api/pay/submit"
	}
	result := &AdtyEpayCreateResult{
		Mode:           "submit",
		PayURL:         adtyEpayEndpoint(channel, submitPath) + "?" + values.Encode(),
		GatewayTradeNo: strings.TrimSpace(gatewayTradeNo),
	}
	if err := adtyRejectUnsafeEpayLink(result); err != nil {
		return nil, err
	}
	return result, nil
}

// CreateAdtyEpayOrder 下单。MD5 使用 mapi.php / submit.php；RSA 使用 /api/pay/create / /api/pay/submit。
func CreateAdtyEpayOrder(ctx context.Context, channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, req AdtyEpayCreateRequest) (*AdtyEpayCreateResult, error) {
	if channel == nil || channel.Status == model.AdtyEpayStatusRevoked || !channel.HasCredentials() {
		return nil, common.NewMessage("This payment channel's credentials have been revoked")
	}
	if err := adtyEpayMD5RequiresHTTPS(channel); err != nil {
		return nil, err
	}
	if channel.OrderMode == model.AdtyEpayOrderModeSubmit {
		return buildAdtyEpaySubmitResult(channel, method, req, "")
	}
	params := adtyEpayOrderParams(channel, method, req)
	if channel.IsRSA() {
		return createAdtyEpayOrderRSA(ctx, channel, method, params, req)
	}
	params["clientip"] = req.ClientIP
	params["device"] = req.Device
	signed, err := EpaySignChannelParams(channel, params)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	for key, value := range signed {
		form.Set(key, value)
	}
	statusCode, raw, err := adtyEpayPostForm(ctx, adtyEpayEndpoint(channel, "/mapi.php"), form, "epay mapi request failed")
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Code      common.RawMessage `json:"code"`
		Msg       string            `json:"msg"`
		PID       common.RawMessage `json:"pid"`
		TradeNo   common.RawMessage `json:"trade_no"`
		PayURL    string            `json:"payurl"`
		QRCode    string            `json:"qrcode"`
		URLScheme string            `json:"urlscheme"`
		HTML      string            `json:"html"`
	}
	if err := common.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("epay mapi returned non-JSON (http %d)", statusCode)
	}
	code := epayRawString(parsed.Code)
	if code != "1" {
		return nil, fmt.Errorf("epay mapi code %s: %s", code, parsed.Msg)
	}
	if respPID := epayRawString(parsed.PID); respPID != "" && respPID != strings.TrimSpace(channel.MerchantId) {
		return nil, fmt.Errorf("%w: epay mapi pid mismatch", model.ErrPaymentMethodMismatch)
	}
	result := &AdtyEpayCreateResult{GatewayTradeNo: epayRawString(parsed.TradeNo), QRCode: parsed.QRCode, PayURL: parsed.PayURL, URLScheme: parsed.URLScheme}
	switch {
	case parsed.QRCode != "":
		result.Mode = "qrcode"
	case parsed.PayURL != "":
		result.Mode = "payurl"
	case parsed.URLScheme != "":
		result.Mode = "urlscheme"
	case strings.TrimSpace(parsed.HTML) != "":
		// Form-based Epay v1 gateways return an HTML auto-submit snippet instead of a
		// direct link. Never emit untrusted external HTML; safely degrade to a locally
		// signed /submit.php checkout link without freezing the abandoned trade_no.
		return buildAdtyEpaySubmitResult(channel, method, req, "")
	default:
		return nil, fmt.Errorf("epay mapi returned no payment link")
	}
	if err := adtyRejectUnsafeEpayLink(result); err != nil {
		return nil, err
	}
	return result, nil
}

// AdtyEpayPayURLIsRSASubmit reports whether rawURL points to an Epay v2 RSA
// /api/pay/submit checkout link (either configured as submit mode or degraded
// from api mode when an upstream plugin returned pay_type="html").
func AdtyEpayPayURLIsRSASubmit(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed == nil {
		return false
	}
	return strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/api/pay/submit")
}

// RefreshAdtyEpaySubmitURL re-signs an RSA submit-mode PayURL (including api-mode
// orders degraded to /api/pay/submit) when its timestamp query parameter is
// missing, invalid, or >= 120 seconds old (well inside Epay's 300-second replay
// window). Non-RSA or non-submit links are returned unchanged.
func RefreshAdtyEpaySubmitURL(channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, req AdtyEpayCreateRequest, currentPayURL string) (payURL string, refreshed bool, err error) {
	if channel == nil || !channel.IsRSA() || (channel.OrderMode != model.AdtyEpayOrderModeSubmit && !AdtyEpayPayURLIsRSASubmit(currentPayURL)) {
		return currentPayURL, false, nil
	}
	if method == nil {
		return "", false, errors.New("epay channel method is required to refresh submit URL")
	}
	expectedParams := adtyEpayOrderParams(channel, method, req)
	if strings.TrimSpace(expectedParams["return_url"]) == "" {
		if callback := strings.TrimRight(strings.TrimSpace(GetCallbackAddress()), "/"); callback != "" {
			expectedParams["return_url"] = callback + "/wallet"
		}
	}
	if strings.TrimSpace(req.Device) != "" {
		expectedParams["device"] = req.Device
	}
	expectedEndpoint := adtyEpayEndpoint(channel, "/api/pay/submit")
	needsRefresh := true
	if parsed, parseErr := url.Parse(strings.TrimSpace(currentPayURL)); parseErr == nil && parsed != nil {
		q := parsed.Query()
		baseMatches := strings.TrimRight(parsed.Scheme+"://"+parsed.Host+parsed.Path, "/") == strings.TrimRight(expectedEndpoint, "/")
		paramsMatch := baseMatches
		for key, expectedVal := range expectedParams {
			if q.Get(key) != expectedVal {
				paramsMatch = false
				break
			}
		}
		if paramsMatch {
			if tsRaw := strings.TrimSpace(q.Get("timestamp")); tsRaw != "" {
				if ts, convErr := strconv.ParseInt(tsRaw, 10, 64); convErr == nil && ts > 0 {
					age := adtyEpayNow().Unix() - ts
					if age < 120 && age > -120 {
						needsRefresh = false
					}
				}
			}
		}
	}
	if !needsRefresh {
		return currentPayURL, false, nil
	}
	if channel.Status == model.AdtyEpayStatusRevoked || !channel.HasCredentials() {
		return "", false, common.NewMessage("This payment channel's credentials have been revoked")
	}
	res, err := buildAdtyEpaySubmitResult(channel, method, req, "")
	if err != nil {
		return "", false, err
	}
	return res.PayURL, true, nil
}

func isEpayDuplicateOrderMsg(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"订单号重复", "订单重复", "重复订单", "订单已存在", "订单号已存在",
		"商户订单号重复", "商户订单号已存在",
		"duplicate order", "duplicate out_trade_no", "order already exist", "already exists",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return strings.Contains(lower, "out_trade_no") && (strings.Contains(lower, "exist") || strings.Contains(lower, "duplicate"))
}

func createAdtyEpayOrderRSA(ctx context.Context, channel *model.AdtyEpayChannel, method *model.AdtyEpayChannelMethod, params map[string]string, req AdtyEpayCreateRequest) (*AdtyEpayCreateResult, error) {
	params["clientip"] = req.ClientIP
	params["device"] = req.Device
	methods := []string{"web", "jump"}
	if explicit := strings.TrimSpace(req.APIMethod); explicit != "" {
		methods = []string{explicit}
	}
	htmlDetected := false
	for idx, apiMethod := range methods {
		params["method"] = apiMethod
		signed, err := EpaySignChannelParams(channel, params)
		if err != nil {
			return nil, err
		}
		form := url.Values{}
		for key, value := range signed {
			form.Set(key, value)
		}
		statusCode, raw, err := adtyEpayPostForm(ctx, adtyEpayEndpoint(channel, "/api/pay/create"), form, "epay api request failed")
		if err != nil {
			return nil, err
		}
		fields, err := EpayVerifyRSAResponse(channel, raw)
		if err != nil {
			var apiErr *epayRSAAPIError
			if errors.As(err, &apiErr) {
				// Business errors may change local method configuration. Apply
				// the same signature/transport boundary as confirmed-unpaid facts.
				if verifyErr := verifyEpayRSAErrorResponse(channel, apiErr); verifyErr != nil {
					return nil, verifyErr
				}
				// C-P2-01 / C2-P1-01: 非幂等网关在第二次用同一 out_trade_no 调 jump 时可能报订单号重复，
				// 安全降级为本地签名的 /api/pay/submit 跳转链接；不要提前冻结初次 web 响应的 trade_no，
				// 避免 submit 重建新网关流水号后导致回调验单失败。
				if htmlDetected && idx > 0 && isEpayDuplicateOrderMsg(apiErr.Msg) {
					return buildAdtyEpaySubmitResult(channel, method, req, "")
				}
				return nil, apiErr
			}
			if statusCode != http.StatusOK {
				return nil, fmt.Errorf("epay api http %d", statusCode)
			}
			return nil, err
		}
		payType := strings.ToLower(strings.TrimSpace(fields["pay_type"]))
		// Official Rainbow Epay v2 returns pay_type="html" for form-based plugins under method="web".
		// Retry once with method="jump" for idempotent gateways; if that rejects duplicate out_trade_no
		// or still returns html, fall back to a locally signed /api/pay/submit URL without freezing
		// the intermediate html attempt's trade_no.
		if payType == "html" {
			htmlDetected = true
			if idx+1 < len(methods) {
				continue
			}
			if len(methods) > 1 {
				return buildAdtyEpaySubmitResult(channel, method, req, "")
			}
			return nil, fmt.Errorf("epay api returned unsupported pay_type html")
		}
		result := &AdtyEpayCreateResult{GatewayTradeNo: fields["trade_no"]}
		payInfo := strings.TrimSpace(fields["pay_info"])
		if payInfo != "" {
			switch payType {
			case "qrcode":
				result.Mode = "qrcode"
				result.QRCode = payInfo
			case "jump", "payurl", "url":
				result.Mode = "payurl"
				result.PayURL = payInfo
			case "urlscheme":
				result.Mode = "urlscheme"
				result.URLScheme = payInfo
			}
		}
		if result.Mode == "" {
			switch {
			case fields["qrcode"] != "":
				result.Mode = "qrcode"
				result.QRCode = fields["qrcode"]
			case fields["payurl"] != "":
				result.Mode = "payurl"
				result.PayURL = fields["payurl"]
			case fields["urlscheme"] != "":
				result.Mode = "urlscheme"
				result.URLScheme = fields["urlscheme"]
			case payType != "":
				return nil, fmt.Errorf("epay api returned unsupported pay_type %s", payType)
			default:
				return nil, fmt.Errorf("epay api returned no payment link")
			}
		}
		if err := adtyRejectUnsafeEpayLink(result); err != nil {
			return nil, err
		}
		return result, nil
	}
	return nil, fmt.Errorf("epay api returned unsupported pay_type html")
}

// adtyDangerousEpaySchemes 不能进二维码，也不能被浏览器打开。
var adtyDangerousEpaySchemes = map[string]bool{
	"javascript": true,
	"data":       true,
	"vbscript":   true,
	"file":       true,
	"blob":       true,
}

func adtyEpayScheme(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return "invalid"
	}
	return strings.ToLower(parsed.Scheme)
}

// adtyEpayOpenedLinkSafe 是会交给浏览器打开的链接：只允许 http(s) 和支付宝、微信的固定 scheme。
func adtyEpayOpenedLinkSafe(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.Contains(trimmed, "\\") || strings.HasPrefix(trimmed, "//") {
		return false
	}
	switch adtyEpayScheme(trimmed) {
	case "http", "https", "alipay", "alipays", "weixin":
		return true
	default:
		return false
	}
}

// adtyEpayQRSafe 是画进二维码的内容。没有 scheme 的原文可以画；危险 scheme 不行。
func adtyEpayQRSafe(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.Contains(trimmed, "\\") || strings.HasPrefix(trimmed, "//") {
		return false
	}
	scheme := adtyEpayScheme(trimmed)
	if scheme == "" {
		return !strings.Contains(trimmed, ":")
	}
	return scheme != "invalid" && !adtyDangerousEpaySchemes[scheme]
}

func adtyRejectUnsafeEpayLink(result *AdtyEpayCreateResult) error {
	if result == nil {
		return fmt.Errorf("epay returned an unsafe payment link")
	}
	safe := false
	switch result.Mode {
	case "qrcode":
		safe = adtyEpayQRSafe(result.QRCode)
	case "payurl", "submit":
		safe = adtyEpayOpenedLinkSafe(result.PayURL)
	case "urlscheme":
		safe = adtyEpayOpenedLinkSafe(result.URLScheme)
	}
	if !safe {
		return fmt.Errorf("epay returned an unsafe payment link")
	}
	// Validate every non-empty secondary link field as well so unsafe schemes are never persisted or returned.
	if strings.TrimSpace(result.QRCode) != "" && !adtyEpayQRSafe(result.QRCode) {
		return fmt.Errorf("epay returned an unsafe payment link")
	}
	if strings.TrimSpace(result.PayURL) != "" && !adtyEpayOpenedLinkSafe(result.PayURL) {
		return fmt.Errorf("epay returned an unsafe payment link")
	}
	if strings.TrimSpace(result.URLScheme) != "" && !adtyEpayOpenedLinkSafe(result.URLScheme) {
		return fmt.Errorf("epay returned an unsafe payment link")
	}
	return nil
}

// isEpayOrderAbsentMsg reports whether an Epay gateway error message means the
// queried order does not exist on the gateway (e.g. a submit-mode order before redirect).
func isEpayOrderAbsentMsg(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	for _, needle := range []string{
		"订单不存在", "订单号不存在", "无此订单", "未找到订单", "订单未找到",
		"未找到该订单", "找不到订单", "查无此单",
		"order not found", "order does not exist", "order doesn't exist", "not exist",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// QueryAdtyEpayOrder 按我们的订单号查单。MD5 走 api.php?act=order；RSA 走 POST /api/pay/query 并验签。
func QueryAdtyEpayOrder(ctx context.Context, channel *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
	if channel == nil || channel.Status == model.AdtyEpayStatusRevoked || !channel.HasCredentials() {
		return nil, common.NewMessage("This payment channel's credentials have been revoked")
	}
	if channel.IsRSA() {
		return queryAdtyEpayOrderRSA(ctx, channel, outTradeNo)
	}
	if err := adtyEpayMD5RequiresHTTPS(channel); err != nil {
		return nil, err
	}
	values := url.Values{}
	values.Set("act", "order")
	values.Set("pid", channel.MerchantId)
	values.Set("key", channel.MerchantKey)
	values.Set("out_trade_no", outTradeNo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, adtyEpayEndpoint(channel, "/api.php")+"?"+values.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("epay query request failed")
	}
	// Merchant credentials are in the query. Never forward them to a redirect,
	// including an HTTPS gateway redirecting its order lookup to plain HTTP.
	baseClient := adtyVerifiedPaymentClientFromContext(ctx)
	if baseClient == nil {
		baseClient = adtyEpayHTTPClient()
	}
	var client http.Client
	if baseClient != nil {
		client = *baseClient
	}
	if strings.EqualFold(req.URL.Scheme, "https") {
		verifiedTransport, cleanup, vErr := prepareAdtyVerifiedPaymentTransport(client.Transport)
		if vErr != nil {
			return nil, vErr
		}
		defer cleanup()
		client.Transport = verifiedTransport
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		// R2-026: Never return raw *url.Error containing ?key=<MerchantKey>.
		return nil, fmt.Errorf("epay query request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("epay query http %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Code       common.RawMessage `json:"code"`
		Msg        string            `json:"msg"`
		PaidAt     common.RawMessage `json:"endtime"`
		Status     common.RawMessage `json:"status"`
		Money      common.RawMessage `json:"money"`
		Type       string            `json:"type"`
		TradeNo    common.RawMessage `json:"trade_no"`
		OutTradeNo common.RawMessage `json:"out_trade_no"`
		MerchantId common.RawMessage `json:"pid"`
	}
	if err := common.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("epay query returned non-JSON")
	}
	if epayRawString(parsed.Code) != "1" {
		if isEpayOrderAbsentMsg(parsed.Msg) {
			return nil, errEpayOrderAbsent
		}
		return nil, fmt.Errorf("epay order query did not succeed")
	}
	status := epayRawString(parsed.Status)
	result := &AdtyEpayQueryResult{
		RawStatus:      status,
		TypeCode:       parsed.Type,
		GatewayTradeNo: epayRawString(parsed.TradeNo),
		OutTradeNo:     epayRawString(parsed.OutTradeNo),
		MerchantId:     epayRawString(parsed.MerchantId),
	}
	switch status {
	case "1":
		result.Paid = true
	case "2":
		result.Refunded = true
	case "0", "3", "4":
		// 0=unpaid, 3=frozen, 4=preauth: not creditable as paid.
	default:
		return nil, fmt.Errorf("epay returned unknown payment status")
	}
	result.PaidAt = AdtyEpayPaidTime(epayRawString(parsed.PaidAt))
	if money := epayRawString(parsed.Money); money != "" {
		if value, err := common.ParseBoundedDecimalString(money, 18, 8); err == nil {
			result.MoneyCNY = value
		}
	}
	return result, nil
}

// verifyEpayRSAErrorResponse authenticates an RSA v2 code!=0 business
// error before it can change local payment state. If a signature is
// present, sign_type, platform RSA signature, timestamp, and pid are strictly
// verified; unsigned error responses are only accepted over authenticated HTTPS
// (never over plain http:// where a MITM could forge confirmed-unpaid responses).
func verifyEpayRSAErrorResponse(channel *model.AdtyEpayChannel, apiErr *epayRSAAPIError) error {
	if channel == nil || apiErr == nil {
		return ErrInvalidEpaySignature
	}
	if respPID := strings.TrimSpace(apiErr.Fields["pid"]); respPID != "" && respPID != strings.TrimSpace(channel.MerchantId) {
		return fmt.Errorf("%w: epay response pid mismatch", model.ErrPaymentMethodMismatch)
	}
	if strings.TrimSpace(apiErr.Fields["sign"]) != "" {
		if st := strings.TrimSpace(apiErr.Fields["sign_type"]); st != "" && !strings.EqualFold(st, model.AdtyEpaySignTypeRSA) {
			return ErrInvalidEpaySignature
		}
		verified, verifyErr := verifyEpayRSA(apiErr.Fields, channel.PlatformPublicKey, true)
		if verifyErr != nil {
			return verifyErr
		}
		if !verified {
			return ErrInvalidEpaySignature
		}
		return nil
	}
	endpoint, err := url.Parse(strings.TrimSpace(channel.GatewayURL))
	if err != nil || endpoint == nil || !strings.EqualFold(endpoint.Scheme, "https") {
		return ErrInvalidEpaySignature
	}
	return nil
}

func queryAdtyEpayOrderRSA(ctx context.Context, channel *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
	signed, err := EpaySignChannelParams(channel, map[string]string{"out_trade_no": outTradeNo})
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	for key, value := range signed {
		form.Set(key, value)
	}
	statusCode, raw, err := adtyEpayPostForm(ctx, adtyEpayEndpoint(channel, "/api/pay/query"), form, "epay query request failed")
	if err != nil {
		return nil, err
	}
	if statusCode != http.StatusOK {
		return nil, fmt.Errorf("epay query http %d", statusCode)
	}
	fields, err := EpayVerifyRSAResponse(channel, raw)
	if err != nil {
		var apiErr *epayRSAAPIError
		if errors.As(err, &apiErr) {
			if isEpayOrderAbsentMsg(apiErr.Msg) {
				if authErr := verifyEpayRSAErrorResponse(channel, apiErr); authErr != nil {
					return nil, authErr
				}
				return nil, errEpayOrderAbsent
			}
			return nil, fmt.Errorf("epay order query did not succeed")
		}
		return nil, err
	}
	status := strings.TrimSpace(fields["status"])
	result := &AdtyEpayQueryResult{
		RawStatus:      status,
		TypeCode:       fields["type"],
		GatewayTradeNo: fields["trade_no"],
		OutTradeNo:     fields["out_trade_no"],
		MerchantId:     strings.TrimSpace(fields["pid"]),
	}
	switch status {
	case "1":
		result.Paid = true
	case "2":
		result.Refunded = true
	case "0", "3", "4":
		// 0=unpaid, 3=frozen, 4=preauth: not creditable as paid.
	default:
		return nil, fmt.Errorf("epay returned unknown payment status")
	}
	result.PaidAt = AdtyEpayPaidTime(strings.TrimSpace(fields["endtime"]))
	if money := strings.TrimSpace(fields["money"]); money != "" {
		if value, err := common.ParseBoundedDecimalString(money, 18, 8); err == nil {
			result.MoneyCNY = value
		}
	}
	return result, nil
}

// ProbeAdtyEpayChannel 探活：MD5 按 ProbeMode 调 api.php；RSA 调 /api/merchant/info 或 /api/pay/query。
// C-P1-03：必须严格校验协议成功码（v1 code==1、v2 code==0）以及 v2 平台公钥验签；
// 仅在 order 探活模式下允许明确的「订单不存在」响应，绝不把密钥错误/封禁/异常 code=-1 误判为健康。
func ProbeAdtyEpayChannel(ctx context.Context, channel *model.AdtyEpayChannel) error {
	if channel == nil || channel.Status == model.AdtyEpayStatusRevoked || !channel.HasCredentials() {
		return common.NewMessage("This payment channel's credentials have been revoked")
	}
	if channel.IsRSA() {
		isMerchantProbe := channel.ProbeMode == "query" || channel.ProbeMode == "balance"
		path := "/api/pay/query"
		probeParams := map[string]string{"out_trade_no": "PROBE" + fmt.Sprint(adtyEpayNow().Unix())}
		if isMerchantProbe {
			path = "/api/merchant/info"
			probeParams = map[string]string{}
		}
		signed, err := EpaySignChannelParams(channel, probeParams)
		if err != nil {
			return err
		}
		form := url.Values{}
		for key, value := range signed {
			form.Set(key, value)
		}
		statusCode, raw, err := adtyEpayPostForm(ctx, adtyEpayEndpoint(channel, path), form, "epay request failed")
		if err != nil {
			return err
		}
		if statusCode != http.StatusOK {
			return fmt.Errorf("epay http %d", statusCode)
		}
		fields, err := EpayVerifyRSAResponse(channel, raw)
		if err != nil {
			var apiErr *epayRSAAPIError
			if !isMerchantProbe && errors.As(err, &apiErr) && isEpayOrderAbsentMsg(apiErr.Msg) {
				if authErr := verifyEpayRSAErrorResponse(channel, apiErr); authErr != nil {
					return authErr
				}
				return nil
			}
			return err
		}
		if isMerchantProbe {
			if status := strings.TrimSpace(fields["status"]); status != "" && status != "1" {
				return fmt.Errorf("epay merchant status %s is not active", status)
			}
			if payStatus := strings.TrimSpace(fields["pay_status"]); payStatus != "" && payStatus != "1" {
				return fmt.Errorf("epay merchant pay_status %s is not active", payStatus)
			}
		}
		return nil
	}
	if err := adtyEpayMD5RequiresHTTPS(channel); err != nil {
		return err
	}
	values := url.Values{}
	values.Set("pid", channel.MerchantId)
	values.Set("key", channel.MerchantKey)
	isOrderProbe := false
	switch channel.ProbeMode {
	case "query":
		values.Set("act", "query")
	case "balance":
		values.Set("act", "balance")
	default:
		isOrderProbe = true
		values.Set("act", "order")
		values.Set("out_trade_no", "PROBE"+fmt.Sprint(adtyEpayNow().Unix()))
	}
	raw, err := adtyEpayGet(ctx, adtyEpayEndpoint(channel, "/api.php")+"?"+values.Encode())
	if err != nil {
		return err
	}
	var parsed struct {
		Code   common.RawMessage `json:"code"`
		Msg    string            `json:"msg"`
		PID    common.RawMessage `json:"pid"`
		Active common.RawMessage `json:"active"`
		Status common.RawMessage `json:"status"`
	}
	if err := common.Unmarshal(raw, &parsed); err != nil {
		return fmt.Errorf("epay probe returned non-JSON")
	}
	if respPID := epayRawString(parsed.PID); respPID != "" && respPID != strings.TrimSpace(channel.MerchantId) {
		return fmt.Errorf("%w: epay probe pid mismatch", model.ErrPaymentMethodMismatch)
	}
	code := epayRawString(parsed.Code)
	if code == "1" {
		if !isOrderProbe {
			if active := epayRawString(parsed.Active); active != "" && active != "1" {
				return fmt.Errorf("epay merchant active %s is not enabled", active)
			}
		}
		return nil
	}
	if isOrderProbe && isEpayOrderAbsentMsg(parsed.Msg) {
		return nil
	}
	return fmt.Errorf("epay probe failed code %s: %s", code, strings.TrimSpace(parsed.Msg))
}

func adtyEpayPostForm(ctx context.Context, target string, form url.Values, errMsg string) (int, []byte, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, errors.New(errMsg)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// R2-026: Disable redirects and enforce verified TLS on Epay POST requests.
	baseClient := adtyVerifiedPaymentClientFromContext(ctx)
	if baseClient == nil {
		baseClient = adtyEpayHTTPClient()
	}
	var client http.Client
	if baseClient != nil {
		client = *baseClient
	}
	if strings.EqualFold(httpReq.URL.Scheme, "https") {
		verifiedTransport, cleanup, vErr := prepareAdtyVerifiedPaymentTransport(client.Transport)
		if vErr != nil {
			return 0, nil, vErr
		}
		defer cleanup()
		client.Transport = verifiedTransport
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(httpReq)
	if err != nil {
		return 0, nil, errors.New(errMsg)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

func adtyEpayGet(ctx context.Context, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("epay request failed")
	}
	baseClient := adtyVerifiedPaymentClientFromContext(ctx)
	if baseClient == nil {
		baseClient = adtyEpayHTTPClient()
	}
	var client http.Client
	if baseClient != nil {
		client = http.Client{Timeout: baseClient.Timeout, Transport: baseClient.Transport}
	}
	if strings.EqualFold(req.URL.Scheme, "https") {
		verifiedTransport, cleanup, vErr := prepareAdtyVerifiedPaymentTransport(client.Transport)
		if vErr != nil {
			return nil, vErr
		}
		defer cleanup()
		client.Transport = verifiedTransport
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		// R2-026: Scrub *url.Error so ?key=<MerchantKey> never leaks in errors/logs.
		return nil, fmt.Errorf("epay request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("epay http %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func adtyEpayPaidTimeLocation() *time.Location {
	if model.DB != nil {
		if loc := model.AdtyBusinessLocation(model.DB); loc != nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

// AdtyEpayPaidTime parses an Epay endtime/paid_at value, allowing up to 60 seconds
// of forward clock skew relative to adtyEpayNow(). Supports Unix timestamps, RFC3339,
// and Rainbow Epay's native "2006-01-02 15:04:05" / "2006-01-02T15:04:05" formats
// evaluated in the configured business timezone (default Asia/Shanghai, C-P1-04).
func AdtyEpayPaidTime(value string) int64 {
	now := adtyEpayNow()
	maxAllowed := now.Add(60 * time.Second)
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0
	}
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil && n > 0 && n <= maxAllowed.Unix() {
		return n
	}
	if dt, err := time.Parse(time.RFC3339, trimmed); err == nil && dt.Unix() > 0 && !dt.After(maxAllowed) {
		return dt.Unix()
	}
	loc := adtyEpayPaidTimeLocation()
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if dt, err := time.ParseInLocation(layout, trimmed, loc); err == nil && dt.Unix() > 0 && !dt.After(maxAllowed) {
			return dt.Unix()
		}
	}
	return 0
}
