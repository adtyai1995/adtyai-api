package channel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	common2 "github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// ErrAmbiguousTaskSubmitTransport marks a sanitized doRequest failure whose raw
// transport error occurred after the request may have been transmitted upstream.
var ErrAmbiguousTaskSubmitTransport = errors.New("upstream error: do request failed")

var proxyCredURLPattern = regexp.MustCompile(`(?i)\b(socks5h?|https?)://([^/\s@]+)@`)

func relayErrorSecrets(info *common.RelayInfo) []string {
	if info == nil || info.ChannelMeta == nil || strings.TrimSpace(info.ApiKey) == "" {
		return nil
	}
	return []string{info.ApiKey}
}

func sanitizeErrorText(text string, secrets ...string) string {
	masked := proxyCredURLPattern.ReplaceAllString(text, `$1://***@`)
	if len(secrets) > 0 {
		masked = common2.SanitizeOutboundError(errors.New(masked), secrets...).Error()
	}
	return common2.MaskSensitiveInfo(masked)
}

func sanitizeDoRequestError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil {
		sanitized := *urlErr
		sanitized.URL = sanitizeErrorText(common.SanitizeURLForLog(sanitized.URL), secrets...)
		if sanitized.Err != nil {
			sanitized.Err = sanitizeDoRequestError(sanitized.Err, secrets...)
		}
		return &sanitized
	}
	msg := err.Error()
	outboundMsg := common2.SanitizeOutboundError(err, secrets...).Error()
	masked := sanitizeErrorText(outboundMsg, secrets...)
	if masked != msg {
		return errors.New(masked)
	}
	return err
}

func isRawAmbiguousTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && strings.EqualFold(opErr.Op, "dial") {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host") || strings.Contains(msg, "dial tcp") {
		return false
	}
	return strings.Contains(msg, "awaiting headers") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "timeout")
}

// ApplyUpstreamBodyMetadata restores metadata that net/http cannot infer from
// a ReplayableBody. Callers must pass the original body because NewRequest
// hides its dynamic type behind req.Body's io.ReadCloser wrapper.
func ApplyUpstreamBodyMetadata(req *http.Request, body io.Reader) {
	replayable, ok := body.(common2.ReplayableBody)
	if !ok {
		return
	}

	// BodyStorage structurally satisfies ReplayableBody, but it also exposes
	// io.Closer. If a caller passes the storage directly instead of using
	// NewReplayableBodyReader, hide Close before the transport takes ownership
	// of req.Body so the shared replay source remains available to GetBody.
	if _, rawStorage := body.(common2.BodyStorage); rawStorage {
		req.Body = io.NopCloser(body)
	}

	req.ContentLength = replayable.Size()
	if req.GetBody == nil {
		req.GetBody = replayable.NewReader
	}
}

func SetupApiRequestHeader(info *common.RelayInfo, c *gin.Context, req *http.Header) {
	if info.RelayMode == constant.RelayModeAudioTranscription || info.RelayMode == constant.RelayModeAudioTranslation {
		// multipart/form-data
	} else if info.RelayMode == constant.RelayModeRealtime {
		// websocket
	} else {
		req.Set("Content-Type", c.Request.Header.Get("Content-Type"))
		req.Set("Accept", c.Request.Header.Get("Accept"))
		if info.IsStream && c.Request.Header.Get("Accept") == "" {
			req.Set("Accept", "text/event-stream")
		}
	}
}

func IsHeaderPassthroughRuleKey(key string) bool {
	return common.IsHeaderPassthroughRuleKey(key)
}

func ResolveHeaderOverride(info *common.RelayInfo, c *gin.Context) (map[string]string, error) {
	return common.ResolveHeaderOverride(info, c)
}

// ApplyHeaderOverride applies channel overrides after the adaptor's headers.
// Without a client request, only static values and {api_key} are resolved.
func ApplyHeaderOverride(info *common.RelayInfo, c *gin.Context, req *http.Request) error {
	return common.ApplyHeaderOverride(info, c, req)
}

func DoApiRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("client request is missing")
	}
	if err := c.Request.Context().Err(); err != nil {
		return nil, types.NewError(err, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
	}
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	req, cancel, err := newAPIRequestForMode(c, info, fullRequestURL, requestBody)
	if err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		return nil, fmt.Errorf("new request failed: %w", sanitizeDoRequestError(err, relayErrorSecrets(info)...))
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	if cancel != nil {
		if resp != nil && resp.Body != nil {
			resp.Body = NewCancelReadCloser(resp.Body, cancel)
		} else {
			cancel()
		}
	}
	return resp, nil
}

// ContentTypeBody is an optional interface implemented by request bodies that
// carry their own Content-Type (for example, regenerated multipart/form-data
// payloads whose boundary differs from the incoming client request).
type ContentTypeBody interface {
	io.Reader
	ContentType() string
}

type formBody struct {
	data        []byte
	reader      *bytes.Reader
	contentType string
}

// NewFormBody wraps generated multipart/form-data bytes together with their
// Content-Type so DoFormRequest can set the upstream header without mutating
// c.Request.Header. It also implements common.ReplayableBody so
// ApplyUpstreamBodyMetadata preserves ContentLength and GetBody.
func NewFormBody(buf *bytes.Buffer, contentType string) ContentTypeBody {
	var data []byte
	if buf != nil {
		data = buf.Bytes()
	}
	return &formBody{
		data:        data,
		reader:      bytes.NewReader(data),
		contentType: contentType,
	}
}

func (b *formBody) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

func (b *formBody) ContentType() string {
	return b.contentType
}

func (b *formBody) Size() int64 {
	return int64(len(b.data))
}

func (b *formBody) NewReader() (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(b.data)), nil
}

func resolveFormBodyContentType(requestBody io.Reader) string {
	if ctb, ok := requestBody.(interface{ ContentType() string }); ok {
		if ct := strings.TrimSpace(ctb.ContentType()); ct != "" {
			return ct
		}
	}
	return ""
}

// ResolveUpstreamErrorStatus normalizes an HTTP status code for upstream
// error responses that may arrive with HTTP 200. It prefers the first 4xx/5xx
// status found in candidates, then falls back to resp.StatusCode if it is
// 4xx/5xx, and finally defaults to 502 Bad Gateway.
func ResolveUpstreamErrorStatus(resp *http.Response, candidates ...any) int {
	for _, candidate := range candidates {
		switch v := candidate.(type) {
		case int:
			if v >= http.StatusBadRequest && v <= 599 {
				return v
			}
		case int64:
			if v >= http.StatusBadRequest && v <= 599 {
				return int(v)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= http.StatusBadRequest && n <= 599 {
				return n
			}
		}
	}
	if resp != nil && resp.StatusCode >= http.StatusBadRequest && resp.StatusCode <= 599 {
		return resp.StatusCode
	}
	return http.StatusBadGateway
}

func DoFormRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("client request is missing")
	}
	if err := c.Request.Context().Err(); err != nil {
		return nil, types.NewError(err, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
	}
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	logger.LogDebug(c, "fullRequestURL: %s", common.SanitizeURLForLog(fullRequestURL))
	req, cancel, err := newAPIRequestForMode(c, info, fullRequestURL, requestBody)
	if err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		return nil, fmt.Errorf("new request failed: %w", sanitizeDoRequestError(err, relayErrorSecrets(info)...))
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	// set form data
	bodyContentType := resolveFormBodyContentType(requestBody)
	if bodyContentType != "" {
		req.Header.Set("Content-Type", bodyContentType)
	} else {
		req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	}
	headers := req.Header
	err = a.SetupRequestHeader(c, &headers, info)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// SetupApiRequestHeader copies c.Request.Header.Get("Content-Type") for
	// modes such as ImagesEdits; re-apply the generated multipart body's own
	// Content-Type before ApplyHeaderOverride so the boundary matches the body.
	if bodyContentType != "" {
		req.Header.Set("Content-Type", bodyContentType)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, err
	}
	resp, err := doRequest(c, req, info)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	if cancel != nil {
		if resp != nil && resp.Body != nil {
			resp.Body = NewCancelReadCloser(resp.Body, cancel)
		} else {
			cancel()
		}
	}
	return resp, nil
}

// DoWssRequest dials the adaptor's upstream over WebSocket for the realtime
// and Responses WebSocket relays. It honors the channel proxy, is bound to the
// request context, and reports a rejected handshake as a *types.NewAPIError
// carrying the upstream status code (types.NewError preserves it).
func DoWssRequest(a Adaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*websocket.Conn, error) {
	return DialWebSocket(c.Request.Context(), a, c, info)
}

// DialWebSocket permits a Responses turn to cancel its own handshake without
// cancelling the session or the request context needed for a refund.
func DialWebSocket(ctx context.Context, a Adaptor, c *gin.Context, info *common.RelayInfo) (*websocket.Conn, error) {
	fullRequestURL, err := a.GetRequestURL(info)
	if err != nil {
		return nil, fmt.Errorf("get request url failed: %w", err)
	}
	fullRequestURL = toWebSocketURL(fullRequestURL)
	if targetURL, parseErr := url.Parse(fullRequestURL); parseErr == nil {
		common2.SetContextKey(c, appconstant.ContextKeyUpstreamRequestOrigin, targetURL.Scheme+"://"+targetURL.Host)
	}
	targetHeader := http.Header{}
	err = a.SetupRequestHeader(c, &targetHeader, info)
	if err != nil {
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	// 在 SetupRequestHeader 之后应用 Header Override，确保用户设置优先级最高
	// 这样可以覆盖默认的 Authorization header 设置
	headerOverride, err := common.ResolveHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		if common.IsBlockedOverrideHeader(key) {
			continue
		}
		targetHeader.Set(key, value)
	}
	if targetHeader.Get("Content-Type") == "" {
		if clientCT := strings.TrimSpace(c.Request.Header.Get("Content-Type")); clientCT != "" {
			targetHeader.Set("Content-Type", clientCT)
		}
	}
	dialer := *websocket.DefaultDialer
	transport, transportErr := service.NewRelayTransportWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if transportErr != nil {
		return nil, sanitizeDoRequestError(transportErr, relayErrorSecrets(info)...)
	}
	dialer.Proxy = transport.Proxy
	if transport.DialContext != nil {
		dialer.NetDialContext = transport.DialContext
	}
	if transport.TLSClientConfig != nil {
		dialer.TLSClientConfig = transport.TLSClientConfig.Clone()
	}
	// Gorilla uses a deadline while reading the upgrade response. A client
	// leaving before that deadline must also interrupt the blocking read.
	var stopClose func() bool
	dialCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(got httptrace.GotConnInfo) {
		stopClose = context.AfterFunc(ctx, func() { _ = got.Conn.Close() })
	}})
	targetConn, resp, err := dialer.DialContext(dialCtx, fullRequestURL, targetHeader)
	if stopClose != nil {
		stopClose()
	}
	if ctx.Err() != nil && targetConn != nil {
		_ = targetConn.Close()
		err = ctx.Err()
	}
	if err != nil {
		if resp != nil && resp.Body != nil {
			defer resp.Body.Close()
		}
		sanitizedErr := sanitizeDoRequestError(err, relayErrorSecrets(info)...)
		if errors.Is(ctx.Err(), context.Canceled) {
			logger.LogWarn(c, common2.LogText("client request canceled during websocket dial to %s: %v", common.SanitizeURLForLog(fullRequestURL), sanitizedErr))
			return nil, types.NewError(sanitizedErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
		}
		logger.LogError(c, common2.LogText("websocket dial failed to %s: %v", common.SanitizeURLForLog(fullRequestURL), sanitizedErr))
		status := http.StatusInternalServerError
		var body []byte
		if resp != nil {
			status = resp.StatusCode
			if errors.Is(err, websocket.ErrBadHandshake) && resp.Body != nil {
				// Gorilla retains at most the first KiB of a rejected upgrade.
				body, _ = io.ReadAll(io.LimitReader(resp.Body, 1024))
			}
		}
		return nil, service.WebSocketHandshakeError(status, body)
	}
	return targetConn, nil
}

// toWebSocketURL maps an http(s) endpoint to ws(s). Realtime adaptors already
// return ws(s) URLs, which pass through unchanged.
func toWebSocketURL(raw string) string {
	switch {
	case strings.HasPrefix(raw, "https://"):
		return "wss://" + strings.TrimPrefix(raw, "https://")
	case strings.HasPrefix(raw, "http://"):
		return "ws://" + strings.TrimPrefix(raw, "http://")
	default:
		return raw
	}
}

func DoRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	return doRequest(c, req, info)
}

// keepUpstreamRedirectResponse stops net/http from following redirects while
// returning the upstream 3xx response to the relay without an extra error.
func keepUpstreamRedirectResponse(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func doRequest(c *gin.Context, req *http.Request, info *common.RelayInfo) (*http.Response, error) {
	return doRequestWithClient(c, req, info, nil)
}

func doRequestWithClient(c *gin.Context, req *http.Request, info *common.RelayInfo, client *http.Client) (*http.Response, error) {
	if client == nil {
		var err error
		client, err = service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
		if err != nil {
			return nil, fmt.Errorf("new proxy http client failed: %w", sanitizeDoRequestError(err, relayErrorSecrets(info)...))
		}
	}
	// Clients are cached and shared across channels, so override redirect
	// behavior on a shallow copy instead of mutating the cached client. This
	// still reuses its transport and connection pools, including HTTP/2's
	// transparent stream retries.
	relayClient := *client
	relayClient.CheckRedirect = keepUpstreamRedirectResponse
	if common2.DebugEnabled && req != nil && req.URL != nil {
		policy := service.NormalizeHTTPTransportPolicy(info.ChannelSetting)
		logger.LogDebug(c, "http transport select: host=%s protocol=%s shards=%d policy=%s",
			req.URL.Host,
			policy.Protocol,
			policy.Shards,
			policy.String())
	}

	if info.IsStream &&
		!info.DisablePing &&
		info.RelayMode != constant.RelayModeAudioSpeech &&
		info.RelayMode != constant.RelayModeAudioTranscription &&
		info.RelayMode != constant.RelayModeAudioTranslation &&
		info.RelayMode != constant.RelayModeModerations &&
		info.RelayMode != constant.RelayModeEdits &&
		info.RelayFormat != types.RelayFormatOpenAIImage &&
		info.RelayMode != constant.RelayModeImagesGenerations &&
		info.RelayMode != constant.RelayModeImagesEdits {
		helper.SetEventStreamHeaders(c)
		// 处理流式请求的 ping 保活
		generalSettings := operation_setting.GetGeneralSetting()
		if generalSettings.PingIntervalEnabled {
			pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
			stopPinger := helper.StartStreamKeepAlive(c, pingInterval)
			defer stopPinger()
		}
	}

	common2.SetContextKey(c, appconstant.ContextKeyUpstreamRequestOrigin, req.URL.Scheme+"://"+req.URL.Host)
	resp, err := relayClient.Do(req)
	if err != nil {
		safeErr := sanitizeDoRequestError(err, relayErrorSecrets(info)...)
		if helper.ClientRequestCanceled(c) && (req == nil || errors.Is(req.Context().Err(), context.Canceled)) {
			logger.LogWarn(c, common2.LogText("client request canceled: %s", safeErr.Error()))
			return nil, types.NewError(safeErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
		}
		logger.LogError(c, common2.LogText("do request failed: %s", safeErr.Error()))
		if isRawAmbiguousTransportError(err) {
			return nil, types.NewError(ErrAmbiguousTaskSubmitTransport, types.ErrorCodeDoRequestFailed)
		}
		return nil, types.NewError(safeErr, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
	}
	if resp == nil {
		return nil, errors.New("resp is nil")
	}
	if common2.DebugEnabled {
		policy := service.NormalizeHTTPTransportPolicy(info.ChannelSetting)
		logger.LogDebug(c, "http transport negotiated: host=%s protocol=%s shards=%d policy=%s negotiated=%s",
			req.URL.Host,
			policy.Protocol,
			policy.Shards,
			policy.String(),
			resp.Proto)
	}

	if upID := resp.Header.Get(common2.RequestIdKey); upID != "" {
		c.Set(common2.UpstreamRequestIdKey, upID)
	}

	if req != nil && req.Body != nil {
		_ = req.Body.Close()
	}
	if c != nil && c.Request != nil && c.Request.Body != nil {
		_ = c.Request.Body.Close()
	}
	return resp, nil
}

func DoTaskApiRequest(a TaskAdaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return DoTaskApiRequestWithClient(a, c, info, requestBody, nil)
}

func DoTaskApiRequestWithClient(a TaskAdaptor, c *gin.Context, info *common.RelayInfo, requestBody io.Reader, client *http.Client) (*http.Response, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("client request is missing")
	}
	// R5-016: Check cancellation BEFORE transmitting to upstream; once dispatched,
	// detach from client disconnect via context.WithoutCancel with a bounded timeout
	// so an early client disconnect cannot trigger a 100% auto-refund while upstream
	// creates a billable async job.
	if err := c.Request.Context().Err(); err != nil {
		return nil, err
	}
	fullRequestURL, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, err
	}
	submitTimeout := 120 * time.Second
	if common2.RelayTimeout > 0 {
		if configured := time.Duration(common2.RelayTimeout) * time.Second; configured > submitTimeout {
			submitTimeout = configured
		}
	}
	if appconstant.TaskPluginProtocolTimeoutSeconds > 0 {
		if pluginTimeout := time.Duration(appconstant.TaskPluginProtocolTimeoutSeconds) * time.Second; pluginTimeout > submitTimeout {
			submitTimeout = pluginTimeout
		}
	}
	if deadline, ok := c.Request.Context().Deadline(); ok {
		if remaining := time.Until(deadline); remaining > submitTimeout {
			submitTimeout = remaining
		}
	}
	submitCtx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), submitTimeout)
	req, err := http.NewRequestWithContext(submitCtx, c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("new request failed: %w", sanitizeDoRequestError(err, relayErrorSecrets(info)...))
	}
	ApplyUpstreamBodyMetadata(req, requestBody)
	// Do NOT wrap requestBody in a GetBody closure here: returning the same
	// (already consumed) reader would make any transport-level retry silently
	// replay an empty body. http.NewRequest already derives a correct,
	// snapshot-based GetBody for *bytes.Reader/Buffer/strings.Reader bodies
	// (which most task adaptors pass in); ApplyUpstreamBodyMetadata wires the
	// same contract for bodies that explicitly implement ReplayableBody.
	// Otherwise GetBody stays nil so the transport fails the retry instead of
	// sending a corrupted request.

	err = a.BuildRequestHeader(c, req, info)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("setup request header failed: %w", err)
	}
	if err = ApplyHeaderOverride(info, c, req); err != nil {
		cancel()
		return nil, err
	}
	resp, err := doRequestWithClient(c, req, info, client)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("do request failed: %w", err)
	}
	if resp != nil && resp.Body != nil {
		resp.Body = NewCancelReadCloser(resp.Body, cancel)
	} else {
		cancel()
	}
	return resp, nil
}

// shouldDetachUpstreamRequest reports whether a relay request should decouple
// its upstream HTTP context from client disconnect cancellation after dispatch.
// Non-streaming requests and billable image/TTS requests (which commonly
// synthesize synchronously or complete billable work before/without SSE) stay
// detached so mid-flight client aborts cannot trigger a 100% pre-consume refund
// (R-36 #5).
func shouldDetachUpstreamRequest(info *common.RelayInfo) bool {
	if info == nil || info.IsChannelTest {
		return false
	}
	if !info.IsStream {
		return true
	}
	switch info.RelayMode {
	case constant.RelayModeImagesGenerations, constant.RelayModeImagesEdits, constant.RelayModeAudioSpeech:
		return true
	default:
		return false
	}
}

// DetachedNonStreamContext keeps streaming chat/channel-test requests bound to
// the client disconnect context while detaching billable non-streaming and
// synchronous-prone image/TTS requests after dispatch (R-36 #5) so a
// mid-response client disconnect cannot abort upstream response reading and
// trigger a 100% pre-consume refund.
func DetachedNonStreamContext(c *gin.Context, info *common.RelayInfo, defaultTimeout time.Duration) (context.Context, context.CancelFunc, *types.NewAPIError) {
	var baseCtx context.Context
	if c != nil && c.Request != nil {
		baseCtx = c.Request.Context()
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	if !shouldDetachUpstreamRequest(info) {
		return baseCtx, func() {}, nil
	}
	if err := baseCtx.Err(); err != nil {
		return nil, nil, types.NewError(err, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
	}
	timeout := defaultTimeout
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	if common2.RelayTimeout > 0 {
		timeout = time.Duration(common2.RelayTimeout) * time.Second
	}
	if deadline, ok := baseCtx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > timeout {
			timeout = remaining
		}
	}
	if detacher, ok := info.Billing.(interface{ DetachReservationHeartbeat(time.Duration) }); ok {
		detacher.DetachReservationHeartbeat(timeout + 2*time.Minute)
	}
	upstreamCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), timeout)
	return upstreamCtx, cancel, nil
}

// newAPIRequestForMode keeps streaming chat and channel-test requests bound to
// the client disconnect context while detaching billable non-streaming and
// synchronous-prone image/TTS requests after dispatch (R-36 #5).
func newAPIRequestForMode(c *gin.Context, info *common.RelayInfo, fullRequestURL string, requestBody io.Reader) (*http.Request, context.CancelFunc, error) {
	if c == nil || c.Request == nil {
		return nil, nil, errors.New("client request is missing")
	}
	if !shouldDetachUpstreamRequest(info) {
		req, err := newClientAPIRequest(c, fullRequestURL, requestBody)
		return req, nil, err
	}
	upstreamCtx, cancel, apiErr := DetachedNonStreamContext(c, info, 300*time.Second)
	if apiErr != nil {
		return nil, nil, apiErr
	}
	req, err := http.NewRequestWithContext(upstreamCtx, c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return req, cancel, nil
}

func newClientAPIRequest(c *gin.Context, fullRequestURL string, requestBody io.Reader) (*http.Request, error) {
	if c == nil || c.Request == nil {
		return nil, errors.New("client request is missing")
	}
	ctx := c.Request.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	return http.NewRequestWithContext(ctx, c.Request.Method, fullRequestURL, requestBody)
}
