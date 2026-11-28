package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"golang.org/x/net/http/httpguts"
)

var errTaskMediaRequestRejected = errors.New("task media request rejected")

var taskMediaResponseHeaderTimeout = 60 * time.Second
var taskMediaDataURLMaxEncodedBytes = 64 << 20
var taskMediaJSONMaxBytes int64 = 128 << 20

type taskMediaProxyError struct {
	status  int
	code    string
	message string
	err     error
}

func (e *taskMediaProxyError) Error() string {
	if e.err == nil {
		return e.message
	}
	return e.message + ": " + e.err.Error()
}

func (e *taskMediaProxyError) Unwrap() error {
	return e.err
}

// videoProxyError returns a standardized OpenAI-style error response.
func videoProxyError(c *gin.Context, status int, errType, message string) {
	c.Header("Cache-Control", "private, no-store")
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
		},
	})
}

func VideoProxy(c *gin.Context) {
	taskID := c.Param("task_id")
	if taskID == "" {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error", "task_id is required")
		return
	}

	task, exists, err := getTaskForArtifactRequest(c, taskID)
	if err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Failed to query task %s: %s", taskID, err.Error()))
		videoProxyError(c, http.StatusInternalServerError, "server_error", "Failed to query task")
		return
	}
	if !exists || task == nil {
		videoProxyError(c, http.StatusNotFound, "invalid_request_error", "Task not found")
		return
	}
	if task.Status != model.TaskStatusSuccess {
		videoProxyError(c, http.StatusBadRequest, "invalid_request_error",
			fmt.Sprintf("Task is not completed yet, current status: %s", task.Status))
		return
	}

	var descriptor *relaychannel.TaskContentRequest
	if taskHasPluginExecution(task) {
		artifacts, projectionErr := projectTaskArtifacts(task)
		if projectionErr == nil {
			for _, artifact := range artifacts {
				if artifact.Type != "video" {
					continue
				}
				adaptor, adaptorErr := initTaskArtifactAdaptor(task)
				if adaptorErr == nil {
					if provider, ok := adaptor.(relaychannel.TaskContentRequestProvider); ok {
						descriptor, adaptorErr = provider.BuildContentRequest(c.Request.Context(), task, artifact.Key, relaychannel.TaskArtifactClientRequest{
							Method:  c.Request.Method,
							Headers: taskArtifactClientHeaders(c.Request.Header),
						})
					}
				}
				if adaptorErr != nil {
					logger.LogWarn(c.Request.Context(), common.LogText("Failed to resolve plugin video content for task %s: %v", taskID, adaptorErr))
					descriptor = nil
				}
				break
			}
		} else {
			logger.LogWarn(c.Request.Context(), common.LogText("Failed to project plugin video for task %s", taskID))
		}
	}
	if descriptor == nil {
		resultURL := task.GetResultURL()
		if isTaskMediaFallbackLoop(resultURL, task.TaskID) {
			writeTaskMediaProxyError(c, &taskMediaProxyError{
				status: http.StatusGone, code: "artifact_gone",
				message: "Artifact content is no longer available",
			})
			return
		}
		descriptor = &relaychannel.TaskContentRequest{
			URL:            resultURL,
			Method:         c.Request.Method,
			Credentialless: true,
		}
	}
	if err := proxyTaskMedia(c, task, descriptor); err != nil {
		writeTaskMediaProxyError(c, err)
	}
}

func proxyTaskMedia(c *gin.Context, task *model.Task, descriptor *relaychannel.TaskContentRequest) error {
	if descriptor == nil {
		return &taskMediaProxyError{
			status: http.StatusInternalServerError, code: "artifact_plugin_error",
			message: "Artifact content plugin returned no request",
		}
	}
	rawURL := strings.TrimSpace(descriptor.URL)
	if rawURL == "" {
		return &taskMediaProxyError{
			status: http.StatusGone, code: "artifact_gone",
			message: "Artifact content is no longer available",
		}
	}
	if strings.HasPrefix(rawURL, "data:") {
		if len(rawURL) > taskMediaDataURLMaxEncodedBytes {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_request_rejected",
				message: "Artifact request was rejected", err: errTaskMediaRequestRejected,
			}
		}
		if err := writeVideoDataURL(c, rawURL); err != nil {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_upstream_error",
				message: "Failed to decode artifact content", err: err,
			}
		}
		return nil
	}
	if len(rawURL) > 64<<10 {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Artifact request was rejected", err: errTaskMediaRequestRejected,
		}
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil || parsedURL == nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") ||
		parsedURL.Host == "" || parsedURL.User != nil || parsedURL.Fragment != "" {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Artifact request was rejected", err: errTaskMediaRequestRejected,
		}
	}
	if isTaskMediaFallbackLoop(rawURL, task.TaskID) || isSelfTaskMediaURL(c, parsedURL) {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Artifact proxy loop was rejected", err: errTaskMediaRequestRejected,
		}
	}

	isJSONContent := strings.EqualFold(strings.TrimSpace(descriptor.ResponseType), "json")
	if isJSONContent && strings.TrimSpace(descriptor.ContentPath) == "" {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_plugin_error",
			message: "Artifact content plugin returned no content path",
		}
	}

	method := strings.ToUpper(strings.TrimSpace(descriptor.Method))
	if method == "" {
		if isJSONContent && c.Request.Method == http.MethodHead {
			method = http.MethodGet
		} else {
			method = c.Request.Method
		}
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Artifact request method was rejected", err: errTaskMediaRequestRejected,
		}
	}
	if len(descriptor.Body) > 1<<20 {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Artifact request body was rejected", err: errTaskMediaRequestRejected,
		}
	}
	if descriptor.Credentialless &&
		(method != http.MethodGet && method != http.MethodHead ||
			descriptor.Body != nil || len(descriptor.Headers) != 0) {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_request_rejected",
			message: "Credentialless artifact request was rejected", err: errTaskMediaRequestRejected,
		}
	}

	channel, err := model.CacheGetChannel(task.ChannelId)
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusServiceUnavailable, code: "artifact_plugin_unavailable",
			message: "Artifact channel is unavailable", err: err,
		}
	}
	setting := channel.GetSetting()
	proxy := strings.TrimSpace(setting.Proxy)
	var trustedOrigin *url.URL
	if taskHasPluginExecution(task) && !descriptor.Credentialless {
		baseURL := channel.GetBaseURL()
		if baseURL == "" {
			baseURL = constant.GetChannelBaseURL(channel.Type)
		}
		channelURL, parseErr := url.Parse(baseURL)
		if parseErr == nil && channelURL.User == nil && channelURL.Fragment == "" && sameTaskMediaOrigin(channelURL, parsedURL) {
			// A validated plugin request to the operator-configured channel uses
			// the same private upstream transport as submission and polling.
			trustedOrigin = channelURL
		}
	}
	if trustedOrigin == nil {
		if err := validateTaskMediaURL(rawURL, proxy); err != nil {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_request_rejected",
				message: "Artifact request was rejected", err: err,
			}
		}
	}

	var clientHeaders map[string]string
	if !isJSONContent {
		clientHeaders = taskArtifactClientHeaders(c.Request.Header)
	}
	var resp *http.Response
	if trustedOrigin == nil && proxy != "" {
		resp, err = doTaskMediaProxiedRequest(
			c,
			method,
			parsedURL.String(),
			descriptor.Body,
			descriptor.Headers,
			clientHeaders,
			descriptor.Credentialless,
			proxy,
			setting,
			taskMediaResponseHeaderTimeout,
		)
	} else {
		var client *http.Client
		if trustedOrigin != nil {
			client, err = service.GetHttpClientWithProxySettings(proxy, setting)
			if err != nil {
				return &taskMediaProxyError{
					status: http.StatusBadGateway, code: "artifact_upstream_error",
					message: "Failed to initialize artifact client", err: service.SanitizeOutboundError(err),
				}
			}
		} else {
			client = service.GetSSRFProtectedHTTPClient()
			if client == nil {
				return &taskMediaProxyError{
					status: http.StatusInternalServerError, code: "artifact_internal_error",
					message: "Artifact HTTP client is unavailable",
				}
			}
		}
		req, reqErr := http.NewRequestWithContext(c.Request.Context(), method, parsedURL.String(), bytes.NewReader(descriptor.Body))
		if reqErr != nil {
			return &taskMediaProxyError{
				status: http.StatusInternalServerError, code: "artifact_internal_error",
				message: "Failed to create artifact request", err: reqErr,
			}
		}
		if hdrErr := applyTaskMediaRequestHeaders(req.Header, descriptor.Headers); hdrErr != nil {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_request_rejected",
				message: "Artifact request headers were rejected", err: hdrErr,
			}
		}
		for name, value := range clientHeaders {
			req.Header.Set(name, value)
		}
		client = taskMediaRedirectClient(client, proxy, c, clientHeaders, descriptor.Credentialless, trustedOrigin)
		clientWithoutBodyTimeout := *client
		clientWithoutBodyTimeout.Timeout = 0
		resp, err = doTaskMediaRequest(&clientWithoutBodyTimeout, req, taskMediaResponseHeaderTimeout)
	}
	if err != nil {
		var proxyErr *taskMediaProxyError
		if errors.As(err, &proxyErr) {
			return proxyErr
		}
		if errors.Is(err, errTaskMediaRequestRejected) {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_request_rejected",
				message: "Artifact redirect was rejected", err: err,
			}
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout() {
			return &taskMediaProxyError{
				status: http.StatusGatewayTimeout, code: "artifact_upstream_timeout",
				message: "Artifact upstream request timed out", err: err,
			}
		}
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to fetch artifact content", err: err,
		}
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
		if isJSONContent {
			if resp.StatusCode != http.StatusOK {
				return &taskMediaProxyError{
					status: http.StatusBadGateway, code: "artifact_upstream_error",
					message: fmt.Sprintf("Artifact upstream returned status %d", resp.StatusCode),
				}
			}
			return writeJSONExtractedTaskMedia(c, resp.Body, descriptor.ContentPath, descriptor.MimeType)
		}
		copyTaskMediaResponseHeaders(c.Writer.Header(), resp.Header)
		setTaskMediaResponseSecurityHeaders(c.Writer.Header())
		c.Status(resp.StatusCode)
		c.Writer.WriteHeaderNow()
		if c.Request.Method == http.MethodHead || resp.StatusCode == http.StatusNotModified {
			return nil
		}
		if _, err := io.Copy(c.Writer, resp.Body); err != nil {
			logger.LogError(c.Request.Context(), common.LogText("Failed to stream task media: %v", err))
		}
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_auth_failed",
			message: "Artifact upstream authentication failed",
		}
	case http.StatusNotFound, http.StatusGone:
		return &taskMediaProxyError{
			status: http.StatusGone, code: "artifact_gone",
			message: "Artifact content is no longer available",
		}
	case http.StatusTooManyRequests:
		if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" &&
			len(retryAfter) <= 256 && !strings.ContainsAny(retryAfter, "\r\n") {
			c.Header("Retry-After", retryAfter)
		}
		return &taskMediaProxyError{
			status: http.StatusServiceUnavailable, code: "artifact_upstream_busy",
			message: "Artifact upstream is busy",
		}
	default:
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: fmt.Sprintf("Artifact upstream returned status %d", resp.StatusCode),
		}
	}
}

type taskMediaHTTPResult struct {
	response *http.Response
	err      error
}

type taskMediaCancelBody struct {
	io.ReadCloser
	cancel         context.CancelFunc
	closeTransport func()
	once           sync.Once
}

func (b *taskMediaCancelBody) Close() error {
	b.once.Do(func() {
		if b.cancel != nil {
			b.cancel()
		}
		if b.closeTransport != nil {
			b.closeTransport()
		}
	})
	return b.ReadCloser.Close()
}

func doTaskMediaRequest(client *http.Client, request *http.Request, responseHeaderTimeout time.Duration) (*http.Response, error) {
	if client == nil {
		return nil, &taskMediaProxyError{
			status: http.StatusInternalServerError, code: "artifact_internal_error",
			message: "Artifact HTTP client is unavailable",
		}
	}
	requestContext, cancel := context.WithCancel(request.Context())
	request = request.Clone(requestContext)
	resultChannel := make(chan taskMediaHTTPResult, 1)
	go func() {
		response, err := client.Do(request)
		resultChannel <- taskMediaHTTPResult{response: response, err: err}
	}()

	timer := time.NewTimer(responseHeaderTimeout)
	defer timer.Stop()
	cleanupResult := func() {
		go func() {
			result := <-resultChannel
			if result.response != nil && result.response.Body != nil {
				_ = result.response.Body.Close()
			}
		}()
	}

	select {
	case result := <-resultChannel:
		if result.err != nil {
			cancel()
			if result.response != nil && result.response.Body != nil {
				_ = result.response.Body.Close()
			}
			return nil, result.err
		}
		if result.response == nil || result.response.Body == nil {
			cancel()
			return nil, errors.New("artifact upstream returned no response body")
		}
		result.response.Body = &taskMediaCancelBody{
			ReadCloser: result.response.Body,
			cancel:     cancel,
		}
		return result.response, nil
	case <-timer.C:
		cancel()
		cleanupResult()
		return nil, context.DeadlineExceeded
	case <-request.Context().Done():
		cancel()
		cleanupResult()
		return nil, request.Context().Err()
	}
}

func applyTaskMediaRequestHeaders(destination http.Header, headers map[string]string) error {
	if jsplugin.ValidateRequestHeaders(headers) != nil {
		return errTaskMediaRequestRejected
	}
	for name, value := range headers {
		destination.Set(strings.TrimSpace(name), value)
	}
	return nil
}

func taskMediaRedirectClient(base *http.Client, proxy string, c *gin.Context, clientHeaders map[string]string, credentialless bool, trustedOrigin *url.URL) *http.Client {
	cloned := *base
	cloned.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("%w: too many redirects", errTaskMediaRequestRejected)
		}
		if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") ||
			req.URL.Host == "" || req.URL.User != nil || req.URL.Fragment != "" {
			return fmt.Errorf("%w: invalid redirect URL", errTaskMediaRequestRejected)
		}
		for _, prev := range via {
			if prev != nil && prev.URL != nil && strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("%w: https to non-https redirect blocked", errTaskMediaRequestRejected)
			}
		}
		if trustedOrigin != nil {
			if !sameTaskMediaOrigin(trustedOrigin, req.URL) {
				return fmt.Errorf("%w: redirect outside channel origin", errTaskMediaRequestRejected)
			}
		} else if err := validateTaskMediaURL(req.URL.String(), proxy); err != nil {
			return fmt.Errorf("%w: %v", errTaskMediaRequestRejected, err)
		}
		if isSelfTaskMediaURL(c, req.URL) {
			return fmt.Errorf("%w: proxy loop", errTaskMediaRequestRejected)
		}
		if len(via) > 0 && !sameTaskMediaOrigin(via[len(via)-1].URL, req.URL) {
			if !credentialless {
				return fmt.Errorf("%w: credentialed cross-origin redirect", errTaskMediaRequestRejected)
			}
			for name := range req.Header {
				req.Header.Del(name)
			}
			req.Body = http.NoBody
			req.GetBody = nil
			req.ContentLength = 0
		}
		for name, value := range clientHeaders {
			req.Header.Set(name, value)
		}
		return nil
	}
	return &cloned
}

var lookupTaskMediaIPs = func(host string) ([]net.IP, error) {
	return net.LookupIP(host)
}

func pinTaskMediaURL(raw string) (pinnedURL, serverName, requestHost string, err error) {
	fetchSetting := system_setting.GetFetchSetting()
	if fetchSetting == nil || !fetchSetting.EnableSSRFProtection {
		return raw, "", "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", "", "", err
	}
	host := parsed.Hostname()
	if host == "" {
		return "", "", "", fmt.Errorf("invalid host")
	}
	if err := common.ValidateURLWithFetchSetting(
		raw,
		true,
		fetchSetting.AllowPrivateIp,
		fetchSetting.DomainFilterMode,
		fetchSetting.IpFilterMode,
		fetchSetting.DomainList,
		fetchSetting.IpList,
		fetchSetting.AllowedPorts,
		fetchSetting.ApplyIPFilterForDomain,
	); err != nil {
		return "", "", "", err
	}
	if net.ParseIP(host) != nil {
		return raw, "", "", nil
	}
	ips, err := lookupTaskMediaIPs(host)
	if err != nil {
		return "", "", "", fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	if len(ips) == 0 {
		return "", "", "", fmt.Errorf("DNS resolution failed for %s", host)
	}
	protection, err := common.NewSSRFProtectionFromFetchSetting(
		fetchSetting.AllowPrivateIp,
		fetchSetting.DomainFilterMode,
		fetchSetting.IpFilterMode,
		fetchSetting.DomainList,
		fetchSetting.IpList,
		fetchSetting.AllowedPorts,
		fetchSetting.ApplyIPFilterForDomain,
	)
	if err != nil {
		return "", "", "", err
	}
	for _, ip := range ips {
		if err := protection.ValidateResolvedIP(host, ip); err != nil {
			return "", "", "", err
		}
	}
	origHost := parsed.Host
	port := parsed.Port()
	if port == "" {
		if strings.EqualFold(parsed.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	parsed.Host = net.JoinHostPort(ips[0].String(), port)
	if strings.EqualFold(parsed.Scheme, "https") {
		serverName = host
	}
	return parsed.String(), serverName, origHost, nil
}

func doTaskMediaProxiedRequest(
	c *gin.Context,
	method string,
	initialURL string,
	body []byte,
	descriptorHeaders map[string]string,
	clientHeaders map[string]string,
	credentialless bool,
	proxy string,
	channelSetting dto.ChannelSettings,
	responseHeaderTimeout time.Duration,
) (*http.Response, error) {
	currentMethod := method
	currentLogicalURL := initialURL
	currentBody := body
	currentHeaders := make(map[string]string, len(descriptorHeaders))
	for k, v := range descriptorHeaders {
		currentHeaders[k] = v
	}
	seenHTTPS := false

	for hop := 0; hop <= 10; hop++ {
		currentParsed, err := url.Parse(currentLogicalURL)
		if err != nil || (currentParsed.Scheme != "http" && currentParsed.Scheme != "https") ||
			currentParsed.Host == "" || currentParsed.User != nil || currentParsed.Fragment != "" {
			return nil, fmt.Errorf("%w: invalid URL", errTaskMediaRequestRejected)
		}
		if strings.EqualFold(currentParsed.Scheme, "https") {
			seenHTTPS = true
		} else if seenHTTPS {
			return nil, fmt.Errorf("%w: https to non-https redirect blocked", errTaskMediaRequestRejected)
		}
		if isSelfTaskMediaURL(c, currentParsed) {
			return nil, fmt.Errorf("%w: proxy loop", errTaskMediaRequestRejected)
		}
		pinnedURL, serverName, requestHost, err := pinTaskMediaURL(currentLogicalURL)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errTaskMediaRequestRejected, err)
		}
		transport, err := service.NewPinnedRelayProxyTransport(proxy, pinnedURL, serverName, channelSetting)
		if err != nil {
			return nil, service.SanitizeOutboundError(err)
		}
		oneOff := &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		var reqBody io.Reader
		if len(currentBody) > 0 {
			reqBody = bytes.NewReader(currentBody)
		}
		req, err := http.NewRequestWithContext(c.Request.Context(), currentMethod, pinnedURL, reqBody)
		if err != nil {
			transport.CloseIdleConnections()
			return nil, service.SanitizeOutboundError(err)
		}
		if requestHost != "" {
			req.Host = requestHost
		}
		if err := applyTaskMediaRequestHeaders(req.Header, currentHeaders); err != nil {
			transport.CloseIdleConnections()
			return nil, err
		}
		for name, value := range clientHeaders {
			req.Header.Set(name, value)
		}
		resp, err := doTaskMediaRequest(oneOff, req, responseHeaderTimeout)
		if err != nil {
			transport.CloseIdleConnections()
			return nil, service.SanitizeOutboundError(err)
		}
		if resp.StatusCode == http.StatusMovedPermanently ||
			resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusSeeOther ||
			resp.StatusCode == http.StatusTemporaryRedirect ||
			resp.StatusCode == http.StatusPermanentRedirect {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			transport.CloseIdleConnections()
			if loc == "" || hop >= 10 {
				return nil, fmt.Errorf("%w: too many redirects", errTaskMediaRequestRejected)
			}
			refParsed, parseErr := url.Parse(loc)
			if parseErr != nil {
				return nil, fmt.Errorf("%w: invalid redirect URL", errTaskMediaRequestRejected)
			}
			nextParsed := currentParsed.ResolveReference(refParsed)
			if (nextParsed.Scheme != "http" && nextParsed.Scheme != "https") ||
				nextParsed.Host == "" || nextParsed.User != nil || nextParsed.Fragment != "" {
				return nil, fmt.Errorf("%w: invalid redirect URL", errTaskMediaRequestRejected)
			}
			if seenHTTPS && !strings.EqualFold(nextParsed.Scheme, "https") {
				return nil, fmt.Errorf("%w: https to non-https redirect blocked", errTaskMediaRequestRejected)
			}
			if !sameTaskMediaOrigin(currentParsed, nextParsed) {
				if !credentialless {
					return nil, fmt.Errorf("%w: credentialed cross-origin redirect", errTaskMediaRequestRejected)
				}
				currentHeaders = nil
				currentBody = nil
			}
			if (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusSeeOther) &&
				currentMethod == http.MethodPost {
				currentMethod = http.MethodGet
				currentBody = nil
			}
			currentLogicalURL = nextParsed.String()
			continue
		}
		if cancelBody, ok := resp.Body.(*taskMediaCancelBody); ok {
			cancelBody.closeTransport = transport.CloseIdleConnections
		} else if resp.Body != nil {
			resp.Body = &taskMediaCancelBody{
				ReadCloser:     resp.Body,
				closeTransport: transport.CloseIdleConnections,
			}
		}
		return resp, nil
	}
	return nil, fmt.Errorf("%w: too many redirects", errTaskMediaRequestRejected)
}

func validateTaskMediaURL(rawURL, proxy string) error {
	if proxy == "" {
		return service.ValidateSSRFProtectedFetchURL(rawURL)
	}
	fetchSetting := system_setting.GetFetchSetting()
	return common.ValidateURLWithFetchSetting(
		rawURL,
		fetchSetting.EnableSSRFProtection,
		fetchSetting.AllowPrivateIp,
		fetchSetting.DomainFilterMode,
		fetchSetting.IpFilterMode,
		fetchSetting.DomainList,
		fetchSetting.IpList,
		fetchSetting.AllowedPorts,
		fetchSetting.ApplyIPFilterForDomain,
	)
}

func sameTaskMediaOrigin(left, right *url.URL) bool {
	if left == nil || right == nil {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(normalizeTaskMediaHost(left.Scheme, left.Host), normalizeTaskMediaHost(right.Scheme, right.Host))
}

func normalizeTaskMediaHost(scheme, host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	hostname, port, err := net.SplitHostPort(host)
	if err != nil {
		return strings.TrimSuffix(host, ".")
	}
	if (strings.EqualFold(scheme, "http") && port == "80") || (strings.EqualFold(scheme, "https") && port == "443") {
		// Keep an IPv6 literal bracketed, as it is when the port is omitted.
		host = strings.TrimSuffix(host, ":"+port)
		return strings.TrimSuffix(host, ".")
	}
	return net.JoinHostPort(strings.TrimSuffix(hostname, "."), port)
}

func isSelfTaskMediaURL(c *gin.Context, target *url.URL) bool {
	if c == nil || target == nil || !isTaskMediaProxyPath(target.Path) {
		return false
	}
	targetHost := normalizeTaskMediaHost(target.Scheme, target.Host)
	if targetHost == "" {
		return true
	}
	scheme := strings.TrimSpace(strings.Split(c.Request.Header.Get("X-Forwarded-Proto"), ",")[0])
	if scheme == "" {
		scheme = "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
	}
	hosts := []string{c.Request.Host}
	if forwardedHost := strings.TrimSpace(strings.Split(c.Request.Header.Get("X-Forwarded-Host"), ",")[0]); forwardedHost != "" {
		hosts = append(hosts, forwardedHost)
	}
	for _, host := range hosts {
		if strings.EqualFold(targetHost, normalizeTaskMediaHost(scheme, host)) {
			return true
		}
	}
	return false
}

func isTaskMediaProxyPath(path string) bool {
	if strings.HasPrefix(path, "/v1/videos/") && strings.HasSuffix(path, "/content") {
		return true
	}
	return strings.HasPrefix(path, "/v1/tasks/") &&
		strings.Contains(path, "/artifacts/") &&
		strings.HasSuffix(path, "/content")
}

func isTaskMediaFallbackLoop(rawURL, taskID string) bool {
	parsedURL, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsedURL == nil {
		return false
	}
	path, err := url.PathUnescape(parsedURL.EscapedPath())
	if err != nil {
		path = parsedURL.Path
	}
	if path == "/v1/videos/"+taskID+"/content" {
		return true
	}
	artifactPrefix := "/v1/tasks/" + taskID + "/artifacts/"
	return strings.HasPrefix(path, artifactPrefix) && strings.HasSuffix(path, "/content")
}

func copyTaskMediaResponseHeaders(destination, source http.Header) {
	for _, name := range []string{
		"Content-Type",
		"Content-Length",
		"Content-Range",
		"Accept-Ranges",
		"ETag",
		"Last-Modified",
		"Content-Disposition",
	} {
		for _, value := range source.Values(name) {
			destination.Add(name, value)
		}
	}
}

func setTaskMediaResponseSecurityHeaders(header http.Header) {
	header.Set("Cache-Control", "private, no-store")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
}

func writeTaskMediaProxyError(c *gin.Context, err error) {
	if c.Writer.Written() {
		logger.LogError(c.Request.Context(), err.Error())
		return
	}
	var proxyErr *taskMediaProxyError
	if !errors.As(err, &proxyErr) {
		proxyErr = &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to fetch artifact content", err: err,
		}
	}
	c.Header("Cache-Control", "private, no-store")
	writeTaskArtifactError(c, proxyErr.status, proxyErr.code, proxyErr.message)
}

func writeVideoDataURL(c *gin.Context, dataURL string) error {
	if len(dataURL) > taskMediaDataURLMaxEncodedBytes {
		return errTaskMediaRequestRejected
	}
	parts := strings.SplitN(dataURL, ",", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid data url")
	}

	header := parts[0]
	payload := parts[1]
	if !strings.HasPrefix(header, "data:") || !strings.Contains(header, ";base64") {
		return fmt.Errorf("unsupported data url")
	}

	mimeType := strings.TrimPrefix(header, "data:")
	mimeType = strings.TrimSuffix(mimeType, ";base64")
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "video/mp4"
	}
	if len(mimeType) > 255 || !httpguts.ValidHeaderFieldValue(mimeType) {
		return fmt.Errorf("invalid data url media type")
	}
	mimeType = sanitizeTaskMediaMimeType(mimeType)

	var encoding *base64.Encoding
	var contentLength int64
	for _, candidate := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		decodedLength, err := io.Copy(io.Discard, base64.NewDecoder(candidate, strings.NewReader(payload)))
		if err == nil {
			encoding = candidate
			contentLength = decodedLength
			break
		}
	}
	if encoding == nil {
		return fmt.Errorf("invalid base64 data")
	}

	c.Writer.Header().Set("Content-Type", mimeType)
	c.Writer.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
	setTaskMediaResponseSecurityHeaders(c.Writer.Header())
	c.Writer.WriteHeader(http.StatusOK)
	if c.Request.Method == http.MethodHead {
		return nil
	}
	_, err := io.Copy(c.Writer, base64.NewDecoder(encoding, strings.NewReader(payload)))
	return err
}

type taskMediaJSONPathSegment struct {
	field   string
	index   int
	isIndex bool
}

func parseTaskMediaJSONPath(path string) ([]taskMediaJSONPathSegment, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("empty content path")
	}
	var segments []taskMediaJSONPathSegment
	i := 0
	for i < len(path) {
		switch path[i] {
		case '.':
			if i == 0 || i == len(path)-1 || path[i-1] == '.' {
				return nil, fmt.Errorf("invalid content path")
			}
			i++
		case '[':
			end := strings.IndexByte(path[i+1:], ']')
			if end <= 0 {
				return nil, fmt.Errorf("invalid array index in content path")
			}
			idxStr := path[i+1 : i+1+end]
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 {
				return nil, fmt.Errorf("invalid array index in content path")
			}
			segments = append(segments, taskMediaJSONPathSegment{index: idx, isIndex: true})
			i += end + 2
		default:
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' && path[i] != ']' {
				i++
			}
			if i == start {
				return nil, fmt.Errorf("invalid content path")
			}
			segments = append(segments, taskMediaJSONPathSegment{field: path[start:i]})
		}
		if len(segments) > 64 {
			return nil, fmt.Errorf("content path too deep")
		}
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("empty content path")
	}
	return segments, nil
}

func escapeGJSONLiteralKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '\\', '.', '*', '?', '#', '@', '|', '[', ']', '{', '}', '(', ')', ':', ',', '!', '~':
			b.WriteByte('\\')
		}
		b.WriteByte(key[i])
	}
	return b.String()
}

func extractTaskMediaJSONString(rawJSON []byte, path string) (string, error) {
	if !gjson.ValidBytes(rawJSON) {
		return "", fmt.Errorf("invalid json response")
	}
	segments, err := parseTaskMediaJSONPath(path)
	if err != nil {
		return "", err
	}
	cur := gjson.ParseBytes(rawJSON)
	for _, seg := range segments {
		if seg.isIndex {
			if !cur.IsArray() {
				return "", fmt.Errorf("expected json array at path")
			}
			cur = cur.Get(strconv.Itoa(seg.index))
		} else if cur.IsArray() {
			idx, convErr := strconv.Atoi(seg.field)
			if convErr != nil || idx < 0 {
				return "", fmt.Errorf("expected json object at path")
			}
			cur = cur.Get(strconv.Itoa(idx))
		} else if cur.IsObject() {
			cur = cur.Get(escapeGJSONLiteralKey(seg.field))
		} else {
			return "", fmt.Errorf("path segment not found")
		}
		if !cur.Exists() {
			return "", fmt.Errorf("path not found")
		}
	}
	if cur.Type != gjson.String {
		return "", fmt.Errorf("target value is not a string")
	}
	return cur.String(), nil
}

func sanitizeTaskMediaMimeType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 255 {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(trimmed)
	if err != nil {
		return "application/octet-stream"
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if len(mediaType) > 255 || !httpguts.ValidHeaderFieldValue(mediaType) {
		return "application/octet-stream"
	}
	if strings.HasPrefix(mediaType, "video/") ||
		strings.HasPrefix(mediaType, "audio/") ||
		(strings.HasPrefix(mediaType, "image/") && mediaType != "image/svg+xml") {
		return mediaType
	}
	return "application/octet-stream"
}

func writeJSONExtractedTaskMedia(c *gin.Context, body io.Reader, contentPath, rawMimeType string) error {
	rawJSON, err := io.ReadAll(io.LimitReader(body, taskMediaJSONMaxBytes+1))
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to read artifact content", err: err,
		}
	}
	if int64(len(rawJSON)) > taskMediaJSONMaxBytes {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Artifact content exceeds size limit",
		}
	}
	extracted, err := extractTaskMediaJSONString(rawJSON, contentPath)
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to extract artifact content", err: err,
		}
	}
	payload := strings.TrimSpace(extracted)
	mimeCandidate := rawMimeType
	if strings.HasPrefix(payload, "data:") {
		parts := strings.SplitN(payload, ",", 2)
		if len(parts) != 2 || !strings.Contains(parts[0], ";base64") {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_upstream_error",
				message: "Failed to decode artifact content",
			}
		}
		if strings.TrimSpace(mimeCandidate) == "" {
			header := strings.TrimPrefix(parts[0], "data:")
			if idx := strings.Index(header, ";"); idx >= 0 {
				mimeCandidate = header[:idx]
			} else {
				mimeCandidate = header
			}
		}
		payload = strings.TrimSpace(parts[1])
	}
	if payload == "" {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content",
		}
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(payload)
	if decodeErr != nil {
		decoded, decodeErr = base64.RawStdEncoding.DecodeString(payload)
	}
	if decodeErr != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content", err: decodeErr,
		}
	}
	contentType := sanitizeTaskMediaMimeType(mimeCandidate)
	c.Writer.Header().Set("Content-Type", contentType)
	c.Writer.Header().Set("Content-Length", strconv.Itoa(len(decoded)))
	setTaskMediaResponseSecurityHeaders(c.Writer.Header())
	c.Status(http.StatusOK)
	c.Writer.WriteHeaderNow()
	if c.Request.Method == http.MethodHead {
		return nil
	}
	if _, err := c.Writer.Write(decoded); err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Failed to write task media: %v", err))
	}
	return nil
}
