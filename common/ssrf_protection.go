package common

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const ssrfDNSLookupTimeout = 5 * time.Second

// SSRFProtection SSRF防护配置
type SSRFProtection struct {
	AllowPrivateIp         bool
	DomainFilterMode       bool     // true: 白名单, false: 黑名单
	DomainList             []string // domain format, e.g. example.com, *.example.com
	IpFilterMode           bool     // true: 白名单, false: 黑名单
	IpList                 []string // CIDR or single IP
	AllowedPorts           []int    // 允许的端口列表（兼容直接结构体初始化）
	AllowedPortRanges      [][2]int // 允许的端口区间 [start, end]
	ApplyIPFilterForDomain bool     // 对域名启用IP过滤
}

// NewDefaultSSRFProtection returns a fresh, immutable-default SSRFProtection
// instance (private IPs denied, empty allowlists) so callers cannot mutate a
// shared global pointer.
func NewDefaultSSRFProtection() *SSRFProtection {
	return &SSRFProtection{
		AllowPrivateIp:   false,
		DomainFilterMode: true,
		DomainList:       []string{},
		IpFilterMode:     true,
		IpList:           []string{},
		AllowedPorts:     []int{},
	}
}

// ValidateURLSyntax validates URL scheme, host, port, and policy rules without
// performing DNS resolution (suitable for config-time validation when runtime
// connections enforce SafeDialContext).
func (p *SSRFProtection) ValidateURLSyntax(urlStr string) error {
	u, err := url.Parse(urlStr)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr != nil && urlErr.Err != nil {
			return fmt.Errorf("invalid URL format: %v", urlErr.Err)
		}
		return fmt.Errorf("invalid URL format")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported protocol: %s (only http/https allowed)", u.Scheme)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		host = u.Hostname()
		if u.Scheme == "https" {
			portStr = "443"
		} else {
			portStr = "80"
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid port: %s", portStr)
	}
	return p.ValidateNetworkTarget(host, port)
}

// SafeDialContext resolves host at dial time and pins the connection to the
// validated IP address, eliminating DNS-rebinding TOCTOU windows.
func (p *SSRFProtection) SafeDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial target %q: %w", addr, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			return nil, fmt.Errorf("invalid port: %s", portStr)
		}
		if err := p.ValidateNetworkTarget(host, port); err != nil {
			return nil, err
		}
		if ip, isIP, err := ParseSSRFIPLiteral(host); err != nil {
			return nil, err
		} else if isIP {
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), portStr))
		}
		resolveCtx, cancel := context.WithTimeout(ctx, ssrfDNSLookupTimeout)
		ipAddrs, err := net.DefaultResolver.LookupIPAddr(resolveCtx, host)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("DNS resolution failed for %s: %w", host, err)
		}
		if len(ipAddrs) == 0 {
			return nil, fmt.Errorf("DNS resolution failed for %s: no addresses returned", host)
		}
		var firstDialErr error
		for _, ipAddr := range ipAddrs {
			if p.NeedsDomainIPResolution() {
				if err := p.ValidateResolvedIP(host, ipAddr.IP); err != nil {
					return nil, err
				}
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), portStr))
			if dialErr == nil {
				return conn, nil
			}
			if firstDialErr == nil {
				firstDialErr = dialErr
			}
		}
		if firstDialErr != nil {
			return nil, firstDialErr
		}
		return nil, fmt.Errorf("failed to dial %s", host)
	}
}

// NewSSRFProtectionFromFetchSetting builds an SSRFProtection from persisted fetch_setting values.
func NewSSRFProtectionFromFetchSetting(allowPrivateIp bool, domainFilterMode bool, ipFilterMode bool, domainList, ipList, allowedPorts []string, applyIPFilterForDomain bool) (*SSRFProtection, error) {
	allowedPortRanges, err := parsePortRanges(allowedPorts)
	if err != nil {
		return nil, fmt.Errorf("request reject - invalid port configuration: %v", err)
	}

	return &SSRFProtection{
		AllowPrivateIp:         allowPrivateIp,
		DomainFilterMode:       domainFilterMode,
		DomainList:             domainList,
		IpFilterMode:           ipFilterMode,
		IpList:                 ipList,
		AllowedPortRanges:      allowedPortRanges,
		ApplyIPFilterForDomain: applyIPFilterForDomain,
	}, nil
}

// privateIPv4Prefixes IPv4 私有/保留/特殊用途网段
// 参考 IANA IPv4 Special-Purpose Address Registry
// https://www.iana.org/assignments/iana-ipv4-special-registry/
var privateIPv4Prefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // "This network" / 未指定
	netip.MustParsePrefix("10.0.0.0/8"),         // 私有 (RFC 1918)
	netip.MustParsePrefix("100.64.0.0/10"),      // 运营商级 NAT / CGNAT (RFC 6598)
	netip.MustParsePrefix("127.0.0.0/8"),        // 回环
	netip.MustParsePrefix("169.254.0.0/16"),     // 链路本地 / 云元数据
	netip.MustParsePrefix("172.16.0.0/12"),      // 私有 (RFC 1918)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF 协议分配
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),     // 私有 (RFC 1918)
	netip.MustParsePrefix("198.18.0.0/15"),      // 基准测试 (RFC 2544)
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),        // 组播
	netip.MustParsePrefix("240.0.0.0/4"),        // 保留
	netip.MustParsePrefix("255.255.255.255/32"), // 受限广播
}

// privateIPv6Prefixes IPv6 私有/保留/特殊用途网段
// 参考 IANA IPv6 Special-Purpose Address Registry
// https://www.iana.org/assignments/iana-ipv6-special-registry/
// 注：IPv4-mapped IPv6 (::ffff:0:0/96) 在 isPrivateIP 中通过 addr.Unmap() 统一按 IPv4 规则表判定。
var privateIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("::/128"),          // 未指定地址
	netip.MustParsePrefix("::1/128"),         // 回环
	netip.MustParsePrefix("::/96"),           // 已弃用 IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated (SIIT, RFC 2765)
	netip.MustParsePrefix("64:ff9b::/96"),    // IPv4/IPv6 translation (NAT64, RFC 6052)
	netip.MustParsePrefix("64:ff9b:1::/48"),  // Local-Use IPv4/IPv6 translation (RFC 8215)
	netip.MustParsePrefix("100::/64"),        // Discard-Only (RFC 6666)
	netip.MustParsePrefix("2001::/23"),       // IETF Protocol Assignments / Teredo
	netip.MustParsePrefix("2001:db8::/32"),   // 文档
	netip.MustParsePrefix("2002::/16"),       // 6to4 (可内嵌私有/元数据 IPv4)
	netip.MustParsePrefix("fc00::/7"),        // Unique Local Address (ULA)
	netip.MustParsePrefix("fe80::/10"),       // 链路本地
	netip.MustParsePrefix("fec0::/10"),       // 已弃用 site-local
	netip.MustParsePrefix("ff00::/8"),        // 组播
}

// isPrivateIP 检查IP是否为私有/保留/特殊用途地址
func isPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	// 统一解包 IPv4-mapped IPv6 (::ffff:a.b.c.d) 为 IPv4，确保公网 IPv4 映射地址与私有 IPv4 映射地址均按 IPv4 规则表判定
	addr = addr.Unmap()
	if addr.IsUnspecified() ||
		addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsPrivate() {
		return true
	}
	if addr.Is4() {
		for _, prefix := range privateIPv4Prefixes {
			if prefix.Contains(addr) {
				return true
			}
		}
		return false
	}
	for _, prefix := range privateIPv6Prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// parsePortRanges 解析端口范围配置为 [start, end] 区间切片，避免展开大范围端口的 O(N) 分配。
// 支持格式: "80", "443", "8000-9000"
func parsePortRanges(portConfigs []string) ([][2]int, error) {
	var ranges [][2]int

	for _, config := range portConfigs {
		config = strings.TrimSpace(config)
		if config == "" {
			continue
		}

		if startStr, endStr, hasDash := strings.Cut(config, "-"); hasDash {
			if strings.Contains(endStr, "-") {
				return nil, fmt.Errorf("invalid port range format: %s", config)
			}

			startPort, err := strconv.Atoi(strings.TrimSpace(startStr))
			if err != nil {
				return nil, fmt.Errorf("invalid start port in range %s: %v", config, err)
			}

			endPort, err := strconv.Atoi(strings.TrimSpace(endStr))
			if err != nil {
				return nil, fmt.Errorf("invalid end port in range %s: %v", config, err)
			}

			if startPort > endPort {
				return nil, fmt.Errorf("invalid port range %s: start port cannot be greater than end port", config)
			}

			if startPort < 1 || startPort > 65535 || endPort < 1 || endPort > 65535 {
				return nil, fmt.Errorf("port range %s contains invalid port numbers (must be 1-65535)", config)
			}

			ranges = append(ranges, [2]int{startPort, endPort})
		} else {
			// 处理单个端口 "80"
			port, err := strconv.Atoi(config)
			if err != nil {
				return nil, fmt.Errorf("invalid port number: %s", config)
			}

			if port < 1 || port > 65535 {
				return nil, fmt.Errorf("invalid port number %d (must be 1-65535)", port)
			}

			ranges = append(ranges, [2]int{port, port})
		}
	}

	return ranges, nil
}

// isAllowedPort 检查端口是否被允许
func (p *SSRFProtection) isAllowedPort(port int) bool {
	if len(p.AllowedPorts) == 0 && len(p.AllowedPortRanges) == 0 {
		return true // 如果没有配置端口限制，则允许所有端口
	}
	for _, r := range p.AllowedPortRanges {
		if port >= r[0] && port <= r[1] {
			return true
		}
	}
	return slices.Contains(p.AllowedPorts, port)
}

func normalizeSSRFDomain(domain string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(domain)), ".")
}

// isDomainWhitelisted 检查域名是否在白名单中
func isDomainListed(domain string, list []string) bool {
	if len(list) == 0 {
		return false
	}

	domain = normalizeSSRFDomain(domain)
	if domain == "" {
		return false
	}
	for _, item := range list {
		item = normalizeSSRFDomain(item)
		if item == "" {
			continue
		}
		// 精确匹配
		if domain == item {
			return true
		}
		// 通配符匹配 (*.example.com)
		if after, ok := strings.CutPrefix(item, "*."); ok {
			suffix := after
			if suffix != "" && (strings.HasSuffix(domain, "."+suffix) || domain == suffix) {
				return true
			}
		}
	}
	return false
}

func (p *SSRFProtection) isDomainAllowed(domain string) bool {
	listed := isDomainListed(domain, p.DomainList)
	if p.DomainFilterMode { // 白名单
		return listed
	}
	// 黑名单
	return !listed
}

// isIPWhitelisted 检查IP是否在白名单中

func isIPListed(ip net.IP, list []string) bool {
	if len(list) == 0 {
		return false
	}

	return IsIpInCIDRList(ip, list)
}

// IsIPAccessAllowed 检查IP是否允许访问
func (p *SSRFProtection) IsIPAccessAllowed(ip net.IP) bool {
	// 私有IP限制
	if isPrivateIP(ip) && !p.AllowPrivateIp {
		return false
	}

	listed := isIPListed(ip, p.IpList)
	if p.IpFilterMode { // 白名单
		return listed
	}
	// 黑名单
	return !listed
}

func (p *SSRFProtection) ipAccessError(host string, ip net.IP) error {
	if host != "" {
		if isPrivateIP(ip) && !p.AllowPrivateIp {
			return fmt.Errorf("private IP address not allowed: %s resolves to %s", host, ip.String())
		}
		if p.IpFilterMode {
			return fmt.Errorf("ip not in whitelist: %s resolves to %s", host, ip.String())
		}
		return fmt.Errorf("ip in blacklist: %s resolves to %s", host, ip.String())
	}

	if isPrivateIP(ip) && !p.AllowPrivateIp {
		return fmt.Errorf("private IP address not allowed: %s", ip.String())
	}
	if p.IpFilterMode {
		return fmt.Errorf("ip not in whitelist: %s", ip.String())
	}
	return fmt.Errorf("ip in blacklist: %s", ip.String())
}

func isNonStandardIPv4Part(part string) bool {
	if part == "" {
		return false
	}
	if strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X") {
		if len(part) <= 2 {
			return false
		}
		for i := 2; i < len(part); i++ {
			c := part[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(part); i++ {
		if part[i] < '0' || part[i] > '9' {
			return false
		}
	}
	return true
}

func isNonStandardIPv4Literal(host string) bool {
	cand := strings.TrimRight(host, ".")
	if cand == "" || strings.Contains(cand, ":") {
		return false
	}
	parts := strings.Split(cand, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if !isNonStandardIPv4Part(part) {
			return false
		}
	}
	return true
}

// ParseSSRFIPLiteral parses an IP literal (rejecting IPv6 zone IDs such as
// "::1%lo" and non-standard BSD/WHATWG IPv4 literals such as octal "0177.0.0.1",
// hex "0x7f000001", integer "2130706433", or shorthand "127.1" which bypass
// net.ParseIP and would otherwise be treated as domains).
func ParseSSRFIPLiteral(host string) (net.IP, bool, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, false, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return nil, true, fmt.Errorf("IPv6 zone identifier is not allowed: %s", host)
		}
		return net.IP(addr.Unmap().AsSlice()), true, nil
	}
	if strings.Contains(host, "%") {
		if idx := strings.IndexByte(host, '%'); idx > 0 {
			if _, err := netip.ParseAddr(host[:idx]); err == nil {
				return nil, true, fmt.Errorf("IPv6 zone identifier is not allowed: %s", host)
			}
		}
	}
	if isNonStandardIPv4Literal(host) {
		return nil, true, fmt.Errorf("non-standard IPv4 literal is not allowed: %s", host)
	}
	return nil, false, nil
}

// ValidateNetworkTarget validates the host and port before dialing.
func (p *SSRFProtection) ValidateNetworkTarget(host string, port int) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("invalid host")
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port: %d", port)
	}
	if !p.isAllowedPort(port) {
		return fmt.Errorf("port %d is not allowed", port)
	}

	if ip, isIP, err := ParseSSRFIPLiteral(host); err != nil {
		return err
	} else if isIP {
		if !p.IsIPAccessAllowed(ip) {
			return p.ipAccessError("", ip)
		}
		return nil
	}

	normalizedHost := normalizeSSRFDomain(host)
	if normalizedHost == "" {
		return fmt.Errorf("invalid host")
	}
	if !p.isDomainAllowed(normalizedHost) {
		if p.DomainFilterMode {
			return fmt.Errorf("domain not in whitelist: %s", host)
		}
		return fmt.Errorf("domain in blacklist: %s", host)
	}
	return nil
}

// NeedsDomainIPResolution reports whether a domain target must be DNS-resolved
// and its resolved IPs checked (always true when private IPs are blocked, or
// when custom IP allow/deny lists apply to domains).
func (p *SSRFProtection) NeedsDomainIPResolution() bool {
	return !p.AllowPrivateIp || p.ApplyIPFilterForDomain
}

// ValidateResolvedIP validates a domain's resolved IP immediately before dialing it.
func (p *SSRFProtection) ValidateResolvedIP(host string, ip net.IP) error {
	if isPrivateIP(ip) && !p.AllowPrivateIp {
		return p.ipAccessError(host, ip)
	}
	if p.ApplyIPFilterForDomain && !p.IsIPAccessAllowed(ip) {
		return p.ipAccessError(host, ip)
	}
	return nil
}

// ValidateURL 验证URL是否安全
func (p *SSRFProtection) ValidateURL(urlStr string) error {
	// 解析URL
	u, err := url.Parse(urlStr)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && urlErr != nil && urlErr.Err != nil {
			return fmt.Errorf("invalid URL format: %v", urlErr.Err)
		}
		return fmt.Errorf("invalid URL format")
	}

	// 只允许HTTP/HTTPS协议
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported protocol: %s (only http/https allowed)", u.Scheme)
	}

	// 解析主机和端口
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		// 没有端口，使用默认端口
		host = u.Hostname()
		if u.Scheme == "https" {
			portStr = "443"
		} else {
			portStr = "80"
		}
	}

	// 验证端口
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid port: %s", portStr)
	}

	if err := p.ValidateNetworkTarget(host, port); err != nil {
		return err
	}

	if _, isIP, err := ParseSSRFIPLiteral(host); err != nil {
		return err
	} else if isIP || !p.NeedsDomainIPResolution() {
		return nil
	}

	// 解析域名对应IP并检查（带 5 秒超时，避免无超时阻塞）
	ctx, cancel := context.WithTimeout(context.Background(), ssrfDNSLookupTimeout)
	defer cancel()
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("DNS resolution failed for %s: %v", host, err)
	}
	if len(ipAddrs) == 0 {
		return fmt.Errorf("DNS resolution failed for %s: no addresses returned", host)
	}
	for _, ipAddr := range ipAddrs {
		if err := p.ValidateResolvedIP(host, ipAddr.IP); err != nil {
			return err
		}
	}
	return nil
}

// ValidateURLWithFetchSetting 使用FetchSetting配置验证URL
func ValidateURLWithFetchSetting(urlStr string, enableSSRFProtection, allowPrivateIp bool, domainFilterMode bool, ipFilterMode bool, domainList, ipList, allowedPorts []string, applyIPFilterForDomain bool) error {
	// 如果SSRF防护被禁用，直接返回成功
	if !enableSSRFProtection {
		return nil
	}

	protection, err := NewSSRFProtectionFromFetchSetting(allowPrivateIp, domainFilterMode, ipFilterMode, domainList, ipList, allowedPorts, applyIPFilterForDomain)
	if err != nil {
		return err
	}
	return protection.ValidateURL(urlStr)
}
