package service

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

type ssrfResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

type protectedFetchDialer struct {
	resolver      ssrfResolver
	dialContext   func(ctx context.Context, network, address string) (net.Conn, error)
	getProtection func() (*common.SSRFProtection, bool, error)
}

type ssrfProtectedRoundTripper struct {
	resolver           ssrfResolver
	dialContext        func(ctx context.Context, network, address string) (net.Conn, error)
	getProtection      func() (*common.SSRFProtection, bool, error)
	proxy              func(*http.Request) (*url.URL, error)
	forceVerifiedTLS   bool
	insecureSkipVerify bool

	mutex      sync.Mutex
	transports map[string]*http.Transport
}

func newAdtyVerifiedTLSConfig() *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: false,
		MinVersion:         tls.VersionTLS12,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.Version < tls.VersionTLS12 {
				return ErrAdtyUnverifiedPaymentTLS
			}
			if len(cs.PeerCertificates) == 0 || len(cs.VerifiedChains) == 0 {
				return ErrAdtyUnverifiedPaymentTLS
			}
			return nil
		},
	}
}

var (
	adtyVerifiedDirectTransportOnce sync.Once
	adtyVerifiedDirectTransport     *http.Transport
)

func getAdtyVerifiedDirectTransport() *http.Transport {
	adtyVerifiedDirectTransportOnce.Do(func() {
		dialer := &net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		adtyVerifiedDirectTransport = &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
			TLSClientConfig:       newAdtyVerifiedTLSConfig(),
		}
	})
	return adtyVerifiedDirectTransport
}

// NewVerifiedDirectNoRedirectHTTPClient builds an outbound HTTP client backed by
// an independent verified-TLS transport (never inheriting DefaultTransport's
// TLS_INSECURE_SKIP_VERIFY mutation) with redirects disabled and a finite timeout (R4-002).
func NewVerifiedDirectNoRedirectHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: getAdtyVerifiedDirectTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func newVerifiedNoRedirectProtectedFetchHTTPClient(timeout time.Duration) *http.Client {
	netDialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &ssrfProtectedRoundTripper{
			resolver:         net.DefaultResolver,
			dialContext:      netDialer.DialContext,
			getProtection:    currentFetchProtection,
			proxy:            http.ProxyFromEnvironment,
			forceVerifiedTLS: true,
			transports:       make(map[string]*http.Transport),
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func currentFetchProtection() (*common.SSRFProtection, bool, error) {
	fetchSetting := system_setting.GetFetchSetting()
	if !fetchSetting.EnableSSRFProtection {
		return nil, false, nil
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
		return nil, true, err
	}
	return protection, true, nil
}

func newProtectedFetchHTTPClient() *http.Client {
	return newProtectedFetchHTTPClientWithDialer(nil, nil, nil)
}

func newProtectedFetchHTTPClientWithDialer(resolver ssrfResolver, dialContext func(ctx context.Context, network, address string) (net.Conn, error), getProtection func() (*common.SSRFProtection, bool, error)) *http.Client {
	return newProtectedFetchHTTPClientWithProxy(resolver, dialContext, getProtection, http.ProxyFromEnvironment)
}

func newProtectedFetchHTTPClientWithProxy(resolver ssrfResolver, dialContext func(ctx context.Context, network, address string) (net.Conn, error), getProtection func() (*common.SSRFProtection, bool, error), proxy func(*http.Request) (*url.URL, error)) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if dialContext == nil {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		dialContext = netDialer.DialContext
	}
	if getProtection == nil {
		getProtection = currentFetchProtection
	}
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}

	client := &http.Client{
		Transport: &ssrfProtectedRoundTripper{
			resolver:      resolver,
			dialContext:   dialContext,
			getProtection: getProtection,
			proxy:         proxy,
			transports:    make(map[string]*http.Transport),
		},
		CheckRedirect: checkProtectedFetchRedirect,
	}
	if common.RelayTimeout != 0 {
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
	} else {
		client.Timeout = 60 * time.Second
	}
	return client
}

func (t *ssrfProtectedRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("invalid request")
	}
	getProtection := t.getProtection
	if getProtection == nil {
		getProtection = currentFetchProtection
	}
	protection, enabled, err := getProtection()
	if err != nil {
		return nil, err
	}
	if enabled {
		if err := protection.ValidateURLSyntax(req.URL.String()); err != nil {
			return nil, err
		}
	}

	proxyFn := t.proxy
	if proxyFn == nil {
		proxyFn = http.ProxyFromEnvironment
	}
	proxyURL, err := proxyFn(req)
	if err != nil {
		return nil, err
	}
	if proxyURL != nil {
		return t.roundTripViaPinnedProxy(req, proxyURL, protection, enabled)
	}
	return t.transportFor(nil).RoundTrip(req)
}

type closeIdleOnBodyClose struct {
	io.ReadCloser
	transport *http.Transport
	once      sync.Once
}

func (c *closeIdleOnBodyClose) Close() error {
	err := c.ReadCloser.Close()
	c.once.Do(func() {
		if c.transport != nil {
			c.transport.CloseIdleConnections()
		}
	})
	return err
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

type pinnedProxyTargetKey struct{}

type pinnedProxyTarget struct {
	pinnedAddr string
	serverName string
}

func dialHTTPSOverHTTPProxy(ctx context.Context, dialContext func(ctx context.Context, network, address string) (net.Conn, error), proxyURL *url.URL, proxyDialAddr, targetAddr, origHost string, baseTLS *tls.Config, forceVerifiedProxyTLS bool) (net.Conn, error) {
	isHTTPSProxy := strings.EqualFold(proxyURL.Scheme, "https")
	proxyAddr := strings.TrimSpace(proxyDialAddr)
	if proxyAddr == "" {
		proxyAddr = proxyURL.Host
		if proxyURL.Port() == "" {
			if isHTTPSProxy {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
			} else {
				proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
			}
		}
	}
	rawConn, err := dialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	proxyConn := rawConn
	if isHTTPSProxy {
		var proxyTLS *tls.Config
		if forceVerifiedProxyTLS {
			proxyTLS = newAdtyVerifiedTLSConfig()
			proxyTLS.ServerName = proxyURL.Hostname()
		} else if baseTLS != nil && baseTLS.VerifyConnection != nil {
			proxyTLS = baseTLS.Clone()
			proxyTLS.ServerName = proxyURL.Hostname()
		} else {
			proxyTLS = &tls.Config{
				MinVersion:         tls.VersionTLS12,
				ServerName:         proxyURL.Hostname(),
				InsecureSkipVerify: common.TLSInsecureSkipVerify || (baseTLS != nil && baseTLS.InsecureSkipVerify),
			}
		}
		proxyTLSConn := tls.Client(rawConn, proxyTLS)
		if err := proxyTLSConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		proxyConn = proxyTLSConn
	}
	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		auth := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		connectReq.Header.Set("Proxy-Authorization", "Basic "+auth)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = proxyConn.SetDeadline(deadline)
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = proxyConn.SetDeadline(time.Now())
	})
	if err := connectReq.Write(proxyConn); err != nil {
		stopCancel()
		_ = proxyConn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	br := bufio.NewReader(proxyConn)
	connectResp, err := http.ReadResponse(br, connectReq)
	if err != nil {
		stopCancel()
		_ = proxyConn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	_ = connectResp.Body.Close()
	if !stopCancel() {
		_ = proxyConn.Close()
		return nil, ctx.Err()
	}
	if connectResp.StatusCode != http.StatusOK {
		_ = proxyConn.Close()
		return nil, fmt.Errorf("proxy CONNECT failed with status %d", connectResp.StatusCode)
	}
	_ = proxyConn.SetDeadline(time.Time{})
	tunnelConn := &bufferedConn{Conn: proxyConn, r: br}
	var targetTLS *tls.Config
	if baseTLS != nil {
		targetTLS = baseTLS.Clone()
	} else {
		targetTLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	targetTLS.ServerName = origHost
	targetTLSConn := tls.Client(tunnelConn, targetTLS)
	if err := targetTLSConn.HandshakeContext(ctx); err != nil {
		_ = proxyConn.Close()
		return nil, err
	}
	return targetTLSConn, nil
}

func dialHTTPSOverHTTPSProxy(ctx context.Context, dialContext func(ctx context.Context, network, address string) (net.Conn, error), proxyURL *url.URL, targetAddr, origHost string, baseTLS *tls.Config) (net.Conn, error) {
	return dialHTTPSOverHTTPProxy(ctx, dialContext, proxyURL, "", targetAddr, origHost, baseTLS, false)
}

func (t *ssrfProtectedRoundTripper) baseTLSConfig() *tls.Config {
	if t.forceVerifiedTLS {
		return newAdtyVerifiedTLSConfig()
	}
	if t.insecureSkipVerify || common.TLSInsecureSkipVerify {
		return common.NewInsecureTLSConfig()
	}
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

func (t *ssrfProtectedRoundTripper) resolvePinnedTarget(ctx context.Context, protection *common.SSRFProtection, origHost, portText string) (string, error) {
	resolver := t.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	resolved, err := resolver.LookupIPAddr(ctx, origHost)
	if err != nil {
		return "", fmt.Errorf("DNS resolution failed for %s: %v", origHost, err)
	}
	var pinnedIP net.IP
	for _, ipAddr := range resolved {
		if ipAddr.IP == nil {
			continue
		}
		if err := protection.ValidateResolvedIP(origHost, ipAddr.IP); err != nil {
			return "", err
		}
		if pinnedIP == nil {
			pinnedIP = ipAddr.IP
		}
	}
	if pinnedIP == nil {
		return "", fmt.Errorf("DNS resolution for %s returned no usable IP addresses", origHost)
	}
	return net.JoinHostPort(pinnedIP.String(), portText), nil
}

// pinnedHTTPSTransportFor caches one pooled *http.Transport per environment
// proxy URL for HTTPS targets. Keeping the original hostname on req.URL allows
// net/http to pool and reuse TLS tunnels safely per origin without SNI mixing,
// while DialTLSContext issues CONNECT to the request-scoped pinned IP.
func (t *ssrfProtectedRoundTripper) pinnedHTTPSTransportFor(proxyURL *url.URL) *http.Transport {
	key := "pinned-https:" + proxyURL.String()
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.transports == nil {
		t.transports = make(map[string]*http.Transport)
	}
	if transport, ok := t.transports[key]; ok {
		return transport
	}
	dialContext := t.dialContext
	if dialContext == nil {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		dialContext = netDialer.DialContext
	}
	proxyCopy := *proxyURL
	baseTLS := t.baseTLSConfig()
	transport := &http.Transport{
		MaxIdleConns:          common.RelayMaxIdleConns,
		MaxIdleConnsPerHost:   common.RelayMaxIdleConnsPerHost,
		IdleConnTimeout:       time.Duration(common.RelayIdleConnTimeout) * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ForceAttemptHTTP2:     false,
		DialTLSContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			target, ok := ctx.Value(pinnedProxyTargetKey{}).(pinnedProxyTarget)
			if !ok || target.pinnedAddr == "" || target.serverName == "" {
				host, portText, splitErr := net.SplitHostPort(addr)
				if splitErr != nil {
					return nil, fmt.Errorf("invalid dial address %s: %w", addr, splitErr)
				}
				getProtection := t.getProtection
				if getProtection == nil {
					getProtection = currentFetchProtection
				}
				protection, enabled, pErr := getProtection()
				if pErr != nil {
					return nil, pErr
				}
				if !enabled {
					return dialHTTPSOverHTTPProxy(ctx, dialContext, &proxyCopy, "", addr, host, baseTLS, t.forceVerifiedTLS)
				}
				pinnedAddr, pinErr := t.resolvePinnedTarget(ctx, protection, host, portText)
				if pinErr != nil {
					return nil, pinErr
				}
				target = pinnedProxyTarget{pinnedAddr: pinnedAddr, serverName: host}
			}
			return dialHTTPSOverHTTPProxy(ctx, dialContext, &proxyCopy, "", target.pinnedAddr, target.serverName, baseTLS, t.forceVerifiedTLS)
		},
	}
	t.transports[key] = transport
	return transport
}

// roundTripViaPinnedProxy pins domain targets to a validated resolved IP before
// handing the request to an environment proxy, blocking DNS rebinding and
// proxy-side split-horizon internal DNS SSRF while preserving Host and TLS SNI (R10-022/R11-022).
func (t *ssrfProtectedRoundTripper) roundTripViaPinnedProxy(req *http.Request, proxyURL *url.URL, protection *common.SSRFProtection, enabled bool) (*http.Response, error) {
	if !enabled || !protection.NeedsDomainIPResolution() {
		return t.transportFor(proxyURL).RoundTrip(req)
	}

	origHost := req.URL.Hostname()
	if _, isIP, ipErr := common.ParseSSRFIPLiteral(origHost); ipErr != nil {
		return nil, ipErr
	} else if isIP {
		return t.transportFor(proxyURL).RoundTrip(req)
	}

	portText := req.URL.Port()
	if portText == "" {
		if strings.EqualFold(req.URL.Scheme, "https") {
			portText = "443"
		} else {
			portText = "80"
		}
	}
	pinnedAddr, err := t.resolvePinnedTarget(req.Context(), protection, origHost, portText)
	if err != nil {
		return nil, err
	}

	if !strings.EqualFold(req.URL.Scheme, "https") {
		pinnedReq := req.Clone(req.Context())
		if pinnedReq.Host == "" {
			pinnedReq.Host = req.URL.Host
		}
		pinnedURL := *req.URL
		pinnedURL.Host = pinnedAddr
		pinnedReq.URL = &pinnedURL
		resp, err := t.transportFor(proxyURL).RoundTrip(pinnedReq)
		if resp != nil {
			resp.Request = req
		}
		return resp, err
	}

	if strings.EqualFold(proxyURL.Scheme, "http") || strings.EqualFold(proxyURL.Scheme, "https") {
		pinnedCtx := context.WithValue(req.Context(), pinnedProxyTargetKey{}, pinnedProxyTarget{
			pinnedAddr: pinnedAddr,
			serverName: origHost,
		})
		pooledReq := req.Clone(pinnedCtx)
		resp, err := t.pinnedHTTPSTransportFor(proxyURL).RoundTrip(pooledReq)
		if resp != nil {
			resp.Request = req
		}
		return resp, err
	}

	pinnedReq := req.Clone(req.Context())
	if pinnedReq.Host == "" {
		pinnedReq.Host = req.URL.Host
	}
	pinnedURL := *req.URL
	pinnedURL.Host = pinnedAddr
	pinnedReq.URL = &pinnedURL

	ephemeral := t.newTransport(proxyURL)
	baseTLS := t.baseTLSConfig()
	baseTLS.ServerName = origHost
	ephemeral.TLSClientConfig = baseTLS
	resp, err := ephemeral.RoundTrip(pinnedReq)
	if err != nil {
		ephemeral.CloseIdleConnections()
		return nil, err
	}
	if resp != nil {
		resp.Request = req
	}
	if resp != nil && resp.Body != nil {
		resp.Body = &closeIdleOnBodyClose{ReadCloser: resp.Body, transport: ephemeral}
	} else {
		ephemeral.CloseIdleConnections()
	}
	return resp, nil
}

func (t *ssrfProtectedRoundTripper) CloseIdleConnections() {
	t.mutex.Lock()
	defer t.mutex.Unlock()

	for _, transport := range t.transports {
		transport.CloseIdleConnections()
	}
}

func (t *ssrfProtectedRoundTripper) transportFor(proxyURL *url.URL) *http.Transport {
	// 只按代理地址分组：代理来自环境变量，取值有限，map 有界；
	// 目标 origin 是用户可控输入，不能作为缓存 key。
	key := "direct"
	if proxyURL != nil {
		key = proxyURL.String()
	}
	t.mutex.Lock()
	defer t.mutex.Unlock()
	if t.transports == nil {
		t.transports = make(map[string]*http.Transport)
	}

	if transport, ok := t.transports[key]; ok {
		return transport
	}

	transport := t.newTransport(proxyURL)
	t.transports[key] = transport
	return transport
}

func (t *ssrfProtectedRoundTripper) newTransport(proxyURL *url.URL) *http.Transport {
	dialContext := t.dialContext
	if dialContext == nil {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		dialContext = netDialer.DialContext
	}
	resolver := t.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	getProtection := t.getProtection
	if getProtection == nil {
		getProtection = currentFetchProtection
	}
	proxyFunc := http.ProxyURL(proxyURL)
	if proxyURL == nil {
		protectedDialer := &protectedFetchDialer{
			resolver:      resolver,
			dialContext:   dialContext,
			getProtection: getProtection,
		}
		dialContext = protectedDialer.DialContext
		proxyFunc = nil
	}

	transport := &http.Transport{
		MaxIdleConns:          common.RelayMaxIdleConns,
		MaxIdleConnsPerHost:   common.RelayMaxIdleConnsPerHost,
		IdleConnTimeout:       time.Duration(common.RelayIdleConnTimeout) * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ForceAttemptHTTP2:     true,
		Proxy:                 proxyFunc,
		DialContext:           dialContext,
	}
	if t.forceVerifiedTLS {
		transport.TLSClientConfig = newAdtyVerifiedTLSConfig()
	} else if t.insecureSkipVerify || common.TLSInsecureSkipVerify {
		transport.TLSClientConfig = common.NewInsecureTLSConfig()
	}
	return transport
}

// CloneSSRFProtectedClientWithInsecureTLS clones an HTTP client with
// TLSInsecureSkipVerify enabled while preserving ssrfProtectedRoundTripper's
// dial-time IP validation and pinned environment-proxy protection (R13-017).
// The returned cleanup function must be called once the response body closes.
func CloneSSRFProtectedClientWithInsecureTLS(base *http.Client) (*http.Client, func(), error) {
	if base == nil {
		base = GetSSRFProtectedHTTPClient()
	}
	client := *base
	if rt, ok := base.Transport.(*ssrfProtectedRoundTripper); ok && rt != nil {
		clonedRT := &ssrfProtectedRoundTripper{
			resolver:           rt.resolver,
			dialContext:        rt.dialContext,
			getProtection:      rt.getProtection,
			proxy:              rt.proxy,
			insecureSkipVerify: true,
			transports:         make(map[string]*http.Transport),
		}
		client.Transport = clonedRT
		return &client, clonedRT.CloseIdleConnections, nil
	}
	if fetchSetting := system_setting.GetFetchSetting(); fetchSetting != nil && fetchSetting.EnableSSRFProtection {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		clonedRT := &ssrfProtectedRoundTripper{
			resolver:           net.DefaultResolver,
			dialContext:        netDialer.DialContext,
			getProtection:      currentFetchProtection,
			proxy:              http.ProxyFromEnvironment,
			insecureSkipVerify: true,
			transports:         make(map[string]*http.Transport),
		}
		client.Transport = clonedRT
		if client.CheckRedirect == nil {
			client.CheckRedirect = checkProtectedFetchRedirect
		}
		return &client, clonedRT.CloseIdleConnections, nil
	}
	if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
		clonedTr := tr.Clone()
		clonedTr.TLSClientConfig = common.NewInsecureTLSConfig()
		client.Transport = clonedTr
		return &client, clonedTr.CloseIdleConnections, nil
	}
	tr, err := NewRelayTransportWithProxySettings("", dto.ChannelSettings{TLSInsecureSkipVerify: true})
	if err != nil {
		return nil, nil, err
	}
	client.Transport = tr
	return &client, tr.CloseIdleConnections, nil
}

// NewPinnedRelayProxyTransport builds a single-use *http.Transport for an
// explicit channel proxy targeting an IP-pinned URL. For https:// proxies, it
// dials the outer TLS handshake with the proxy's hostname and tunnels the inner
// target TLS handshake with serverName via dialHTTPSOverHTTPSProxy (R13-031).
func NewPinnedRelayProxyTransport(proxyURL, pinnedTargetURL, serverName string, settings dto.ChannelSettings) (*http.Transport, error) {
	return newPinnedRelayProxyTransportWithOptions(proxyURL, "", pinnedTargetURL, serverName, settings, false)
}

func newPinnedRelayProxyTransportWithOptions(proxyURL, pinnedProxyAddr, pinnedTargetURL, serverName string, settings dto.ChannelSettings, forceVerifiedTLS bool) (*http.Transport, error) {
	effectiveSettings := settings
	if forceVerifiedTLS {
		effectiveSettings.TLSInsecureSkipVerify = false
	}
	var parsedProxy *url.URL
	effectiveProxyURL := strings.TrimSpace(proxyURL)
	if effectiveProxyURL != "" {
		parsed, _, err := common.ParseProxyURLRuntime(effectiveProxyURL)
		if err != nil {
			return nil, err
		}
		parsedProxy = parsed
		if pinnedProxyAddr != "" && !strings.EqualFold(parsed.Scheme, "https") {
			pinnedProxy := *parsed
			pinnedProxy.Host = pinnedProxyAddr
			effectiveProxyURL = pinnedProxy.String()
		}
	}
	transport, err := NewRelayTransportWithProxySettings(effectiveProxyURL, effectiveSettings)
	if err != nil {
		return nil, err
	}
	if forceVerifiedTLS {
		transport.TLSClientConfig = newAdtyVerifiedTLSConfig()
	}
	if pinnedProxyAddr != "" && parsedProxy != nil && strings.EqualFold(parsedProxy.Scheme, "https") {
		baseDial := transport.DialContext
		if baseDial == nil {
			netDialer := &net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}
			baseDial = netDialer.DialContext
		}
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return baseDial(ctx, network, pinnedProxyAddr)
		}
	}
	if serverName == "" {
		return transport, nil
	}
	var baseTLS *tls.Config
	if forceVerifiedTLS {
		baseTLS = newAdtyVerifiedTLSConfig()
	} else if transport.TLSClientConfig != nil {
		baseTLS = transport.TLSClientConfig.Clone()
	} else {
		baseTLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if parsedProxy != nil && strings.EqualFold(parsedProxy.Scheme, "https") {
		parsedTarget, err := url.Parse(pinnedTargetURL)
		if err != nil || parsedTarget.Host == "" {
			transport.CloseIdleConnections()
			return nil, fmt.Errorf("invalid pinned target URL")
		}
		targetAddr := parsedTarget.Host
		if parsedTarget.Port() == "" {
			targetAddr = net.JoinHostPort(parsedTarget.Hostname(), "443")
		}
		dialContext := transport.DialContext
		if dialContext == nil {
			netDialer := &net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}
			dialContext = netDialer.DialContext
		}
		transport.Proxy = nil
		transport.TLSClientConfig = nil
		transport.ForceAttemptHTTP2 = false
		transport.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialHTTPSOverHTTPProxy(ctx, dialContext, parsedProxy, pinnedProxyAddr, targetAddr, serverName, baseTLS, forceVerifiedTLS)
		}
		return transport, nil
	}
	baseTLS.ServerName = serverName
	transport.TLSClientConfig = baseTLS
	return transport, nil
}

func defaultPortForScheme(scheme string) int {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		return 443
	case "socks5", "socks5h":
		return 1080
	default:
		return 80
	}
}

func pinSSRFHostPort(ctx context.Context, resolver ssrfResolver, protection *common.SSRFProtection, host string, port int) (string, error) {
	if err := protection.ValidateNetworkTarget(host, port); err != nil {
		return "", err
	}
	portText := strconv.Itoa(port)
	if ip, isIP, err := common.ParseSSRFIPLiteral(host); err != nil {
		return "", err
	} else if isIP {
		return net.JoinHostPort(ip.String(), portText), nil
	}
	if !protection.NeedsDomainIPResolution() {
		return net.JoinHostPort(host, portText), nil
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	resolved, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return "", fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	var pinnedIP net.IP
	for _, ipAddr := range resolved {
		if ipAddr.IP == nil {
			continue
		}
		if err := protection.ValidateResolvedIP(host, ipAddr.IP); err != nil {
			return "", err
		}
		if pinnedIP == nil {
			pinnedIP = ipAddr.IP
		}
	}
	if pinnedIP == nil {
		return "", fmt.Errorf("DNS resolution for %s returned no usable IP addresses", host)
	}
	return net.JoinHostPort(pinnedIP.String(), portText), nil
}

const maxPinnedRelayProxyTransports = 64

type pinnedRelayProxyRoundTripper struct {
	proxyURL         string
	parsedProxy      *url.URL
	settings         dto.ChannelSettings
	pinProxy         bool
	forceVerifiedTLS bool
	resolver         ssrfResolver
	getProtection    func() (*common.SSRFProtection, bool, error)

	mutex      sync.Mutex
	transports map[string]*http.Transport
}

func (rt *pinnedRelayProxyRoundTripper) CloseIdleConnections() {
	rt.mutex.Lock()
	defer rt.mutex.Unlock()
	for _, tr := range rt.transports {
		tr.CloseIdleConnections()
	}
}

func (rt *pinnedRelayProxyRoundTripper) getOrCreateTransport(key string, create func() (*http.Transport, error)) (*http.Transport, bool, error) {
	rt.mutex.Lock()
	if rt.transports == nil {
		rt.transports = make(map[string]*http.Transport)
	}
	if tr, ok := rt.transports[key]; ok {
		rt.mutex.Unlock()
		return tr, true, nil
	}
	rt.mutex.Unlock()

	tr, err := create()
	if err != nil {
		return nil, false, err
	}

	rt.mutex.Lock()
	defer rt.mutex.Unlock()
	if existing, ok := rt.transports[key]; ok {
		tr.CloseIdleConnections()
		return existing, true, nil
	}
	if len(rt.transports) >= maxPinnedRelayProxyTransports {
		// Pool is full; treat as ephemeral so memory stays bounded.
		return tr, false, nil
	}
	rt.transports[key] = tr
	return tr, true, nil
}

func (rt *pinnedRelayProxyRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("invalid request")
	}
	getProtection := rt.getProtection
	if getProtection == nil {
		getProtection = currentFetchProtection
	}
	protection, enabled, err := getProtection()
	if err != nil {
		return nil, err
	}
	pinnedProxyAddr := ""
	if enabled && rt.pinProxy && rt.parsedProxy != nil {
		proxyPort := defaultPortForScheme(rt.parsedProxy.Scheme)
		if p := rt.parsedProxy.Port(); p != "" {
			parsedPort, convErr := strconv.Atoi(p)
			if convErr != nil {
				return nil, fmt.Errorf("invalid proxy port: %s", p)
			}
			proxyPort = parsedPort
		}
		pinnedProxyAddr, err = pinSSRFHostPort(req.Context(), rt.resolver, protection, rt.parsedProxy.Hostname(), proxyPort)
		if err != nil {
			return nil, err
		}
	}

	pinnedReq := req.Clone(req.Context())
	serverName := ""
	if enabled {
		if err := protection.ValidateURLSyntax(req.URL.String()); err != nil {
			return nil, err
		}
		origHost := req.URL.Hostname()
		targetPort := defaultPortForScheme(req.URL.Scheme)
		if p := req.URL.Port(); p != "" {
			parsedPort, convErr := strconv.Atoi(p)
			if convErr != nil {
				return nil, fmt.Errorf("invalid port: %s", p)
			}
			targetPort = parsedPort
		}
		pinnedTargetAddr, err := pinSSRFHostPort(req.Context(), rt.resolver, protection, origHost, targetPort)
		if err != nil {
			return nil, err
		}
		if _, isIP, _ := common.ParseSSRFIPLiteral(origHost); !isIP {
			if pinnedReq.Host == "" {
				pinnedReq.Host = req.URL.Host
			}
			pinnedURL := *req.URL
			pinnedURL.Host = pinnedTargetAddr
			pinnedReq.URL = &pinnedURL
			if strings.EqualFold(req.URL.Scheme, "https") {
				serverName = origHost
			}
		}
	}

	poolKey := pinnedProxyAddr + "|" + strings.ToLower(pinnedReq.URL.Scheme) + "|" + pinnedReq.URL.Host + "|" + serverName
	transport, pooled, err := rt.getOrCreateTransport(poolKey, func() (*http.Transport, error) {
		return newPinnedRelayProxyTransportWithOptions(
			rt.proxyURL,
			pinnedProxyAddr,
			pinnedReq.URL.String(),
			serverName,
			rt.settings,
			rt.forceVerifiedTLS,
		)
	})
	if err != nil {
		return nil, err
	}
	resp, err := transport.RoundTrip(pinnedReq)
	if err != nil {
		if !pooled {
			transport.CloseIdleConnections()
		}
		return nil, err
	}
	if resp != nil {
		resp.Request = req
	}
	if !pooled {
		if resp != nil && resp.Body != nil {
			resp.Body = &closeIdleOnBodyClose{ReadCloser: resp.Body, transport: transport}
		} else {
			transport.CloseIdleConnections()
		}
	}
	return resp, nil
}

func newPinnedSSRFProxyHTTPClient(proxyURL string, settings dto.ChannelSettings, pinProxy, forceVerifiedTLS bool) (*http.Client, error) {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return nil, fmt.Errorf("proxy URL is empty")
	}
	parsedProxy, _, err := common.ParseProxyURLRuntime(trimmed)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: &pinnedRelayProxyRoundTripper{
			proxyURL:         trimmed,
			parsedProxy:      parsedProxy,
			settings:         settings,
			pinProxy:         pinProxy,
			forceVerifiedTLS: forceVerifiedTLS,
			resolver:         net.DefaultResolver,
			getProtection:    currentFetchProtection,
		},
		CheckRedirect: checkProtectedFetchRedirect,
	}
	if common.RelayTimeout != 0 {
		client.Timeout = time.Duration(common.RelayTimeout) * time.Second
	} else {
		client.Timeout = 60 * time.Second
	}
	return client, nil
}

// NewSSRFProtectedProxyHTTPClient builds an HTTP client that routes requests
// through an explicit channel proxy while pinning target domains to
// SSRF-validated IPs on every hop, blocking DNS rebinding and proxy-side
// split-horizon SSRF.
func NewSSRFProtectedProxyHTTPClient(proxyURL string, settings dto.ChannelSettings) (*http.Client, error) {
	return newPinnedSSRFProxyHTTPClient(proxyURL, settings, false, false)
}

// NewSSRFProtectedPinnedProxyHTTPClient validates and IP-pins BOTH the explicit
// proxy endpoint and every target host under SSRFProtection before dialing.
// Used for caller-supplied preview/fetch_models proxy URLs so untrusted proxies
// cannot probe loopback, private VPC, or cloud metadata services.
func NewSSRFProtectedPinnedProxyHTTPClient(proxyURL string, settings dto.ChannelSettings) (*http.Client, error) {
	return newPinnedSSRFProxyHTTPClient(proxyURL, settings, true, false)
}

func (d *protectedFetchDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	protection, enabled, err := d.getProtection()
	if err != nil {
		return nil, err
	}
	if !enabled {
		return d.dialContext(ctx, network, addr)
	}

	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid dial address %s: %w", addr, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("invalid port: %s", portText)
	}
	if err := protection.ValidateNetworkTarget(host, port); err != nil {
		return nil, err
	}

	if ip, isIP, err := common.ParseSSRFIPLiteral(host); err != nil {
		return nil, err
	} else if isIP {
		return d.dialContext(ctx, network, net.JoinHostPort(ip.String(), portText))
	}
	if !protection.NeedsDomainIPResolution() {
		return d.dialContext(ctx, network, addr)
	}

	resolved, err := d.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}

	var candidateIPs []net.IP
	for _, ipAddr := range resolved {
		ip := ipAddr.IP
		if ip == nil || !networkAllowsIP(network, ip) {
			continue
		}
		if err := protection.ValidateResolvedIP(host, ip); err != nil {
			return nil, err
		}
		candidateIPs = append(candidateIPs, ip)
	}

	var lastDialErr error
	for _, ip := range candidateIPs {
		conn, err := d.dialContext(ctx, network, net.JoinHostPort(ip.String(), portText))
		if err == nil {
			return conn, nil
		}
		lastDialErr = err
	}

	if lastDialErr != nil {
		return nil, lastDialErr
	}
	return nil, fmt.Errorf("DNS resolution for %s returned no usable IP addresses", host)
}

func networkAllowsIP(network string, ip net.IP) bool {
	switch network {
	case "tcp4":
		return ip.To4() != nil
	case "tcp6":
		return ip.To4() == nil
	default:
		return true
	}
}
