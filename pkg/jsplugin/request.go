package jsplugin

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/net/http/httpguts"
)

// ValidateRequestURL prevents plugins from directing a channel credential to
// hosts other than the configured base URL or an administrator-approved host.
func ValidateRequestURL(requestURL, baseURL string, allowedHosts []string) error {
	if strings.Contains(requestURL, "#") {
		return fmt.Errorf("plugin request URL must not contain a fragment")
	}
	request, err := url.Parse(requestURL)
	if err != nil || request.Scheme == "" || request.Host == "" {
		return fmt.Errorf("plugin request URL must be absolute")
	}
	if !strings.EqualFold(request.Scheme, "http") && !strings.EqualFold(request.Scheme, "https") {
		return fmt.Errorf("plugin request URL must use http or https")
	}
	if request.Fragment != "" {
		return fmt.Errorf("plugin request URL must not contain a fragment")
	}
	if request.User != nil {
		return fmt.Errorf("plugin request URL must not contain userinfo")
	}
	if hasUnsafePluginRequestPath(request) {
		return fmt.Errorf("plugin request URL contains an unsafe path")
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Host == "" {
		return fmt.Errorf("channel base URL is invalid")
	}
	requestHost := canonicalHost(request)
	if requestHost == canonicalHost(base) {
		if strings.EqualFold(base.Scheme, "https") && !strings.EqualFold(request.Scheme, "https") {
			return fmt.Errorf("plugin request must use HTTPS when the channel base URL uses HTTPS")
		}
		if err := validateBasePathPrefix(request, base); err != nil {
			return err
		}
		return nil
	}
	if hostIsPrivateOrMetadata(request.Hostname()) {
		return fmt.Errorf("plugin request host %q is not allowed", request.Host)
	}
	for _, allowed := range allowedHosts {
		// Parse with the request scheme so "host:443" matches an https request
		// the same way an explicit default port on the request URL does.
		allowedURL, parseErr := url.Parse(request.Scheme + "://" + strings.TrimSpace(allowed))
		if parseErr == nil && requestHost == canonicalHost(allowedURL) {
			if strings.EqualFold(base.Scheme, "https") && !strings.EqualFold(request.Scheme, "https") {
				return fmt.Errorf("plugin request must use HTTPS when the channel base URL uses HTTPS")
			}
			return nil
		}
	}
	return fmt.Errorf("plugin request host %q is not allowed", request.Host)
}

func validateBasePathPrefix(request, base *url.URL) error {
	basePath := strings.TrimRight(base.Path, "/")
	if basePath == "" {
		return nil
	}
	reqPath := request.Path
	if reqPath != basePath && !strings.HasPrefix(reqPath, basePath+"/") {
		return fmt.Errorf("plugin request path %q escapes channel base URL path %q", reqPath, basePath)
	}
	baseEscaped := strings.TrimRight(base.EscapedPath(), "/")
	if baseEscaped != "" {
		reqEscaped := request.EscapedPath()
		if reqEscaped != baseEscaped && !strings.HasPrefix(reqEscaped, baseEscaped+"/") {
			return fmt.Errorf("plugin request path %q escapes channel base URL path %q", reqEscaped, baseEscaped)
		}
	}
	return nil
}

func hasUnsafePluginRequestPath(u *url.URL) bool {
	if u == nil {
		return true
	}
	for _, rawPath := range []string{u.Path, u.RawPath, u.EscapedPath()} {
		if rawPath == "" {
			continue
		}
		lowerRaw := strings.ToLower(rawPath)
		if strings.Contains(rawPath, "\\") || strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%25") {
			return true
		}
		for _, segment := range strings.Split(rawPath, "/") {
			if segment == ".." {
				return true
			}
			decoded, err := url.PathUnescape(segment)
			if err != nil {
				return true
			}
			if decoded == ".." || strings.Contains(decoded, "\\") || strings.Contains(decoded, "/") {
				return true
			}
		}
	}
	return false
}

// ValidateRequestHeaders rejects plugin-chosen headers that the host
// transport owns or that change how a request is framed or proxied, and
// bounds their number and size.
func ValidateRequestHeaders(headers map[string]string) error {
	if len(headers) > 64 {
		return fmt.Errorf("at most 64 request headers are allowed")
	}
	for name, value := range headers {
		name = strings.TrimSpace(name)
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("request header name %q is invalid", name)
		}
		if !httpguts.ValidHeaderFieldValue(value) || len(value) > 8192 {
			return fmt.Errorf("request header %q has an invalid or oversized value", name)
		}
		switch strings.ToLower(name) {
		case "host", "content-length", "accept-encoding", "connection", "proxy-connection", "keep-alive",
			"proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
			return fmt.Errorf("request header %q is not allowed", name)
		}
	}
	return nil
}

// RequestUsesChannelBase reports whether the URL is the operator-configured
// channel base. That host may be private; every other plugin host may not.
func RequestUsesChannelBase(requestURL, baseURL string) bool {
	request, err := url.Parse(requestURL)
	base, baseErr := url.Parse(baseURL)
	if err != nil || baseErr != nil || request.Host == "" || base.Host == "" {
		return false
	}
	return canonicalHost(request) == canonicalHost(base)
}

func hostIsPrivateOrMetadata(host string) bool {
	name := strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	if name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost") ||
		name == "metadata" || name == "metadata.google.internal" || strings.HasSuffix(name, ".metadata.google.internal") {
		return true
	}
	ip, isIP, err := common.ParseSSRFIPLiteral(name)
	if err != nil {
		// Reject non-standard IPv4 literals (octal/hex/integer/shorthand) and
		// IPv6 literals with zone identifiers.
		return true
	}
	if !isIP {
		return false
	}
	return common.IsPrivateIP(ip)
}

func canonicalHost(value *url.URL) string {
	host := strings.ToLower(value.Hostname())
	scheme := strings.ToLower(value.Scheme)
	port := value.Port()
	if port == "" || port == "80" && scheme == "http" || port == "443" && scheme == "https" {
		return host
	}
	return net.JoinHostPort(host, port)
}
