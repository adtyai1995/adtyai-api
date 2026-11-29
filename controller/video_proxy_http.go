package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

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
	err := b.ReadCloser.Close()
	b.once.Do(func() {
		if b.cancel != nil {
			b.cancel()
		}
		if b.closeTransport != nil {
			b.closeTransport()
		}
	})
	return err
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

func lookupTaskMediaIPs(host string) ([]net.IP, error) {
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
