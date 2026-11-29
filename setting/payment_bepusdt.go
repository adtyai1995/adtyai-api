package setting

import (
	"flag"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	BEpusdtOptionKeyEnabled    = "adty_bepusdt.enabled"
	BEpusdtOptionKeyBaseURL    = "adty_bepusdt.base_url"
	BEpusdtOptionKeySecret     = "adty_bepusdt.secret"
	BEpusdtOptionKeyTradeTypes = "adty_bepusdt.trade_types"
)

// ValidBEpusdtTradeTypes lists the supported USDT trade_type values accepted by BEpusdt.
var ValidBEpusdtTradeTypes = []string{
	"usdt.trc20",
	"usdt.erc20",
	"usdt.bep20",
	"usdt.polygon",
	"usdt.xlayer",
}

// BEpusdtSetting 是 USDT 网关的配置（任务 4.1），键名 adty_bepusdt.<json 标签>。
// secret 以 secret 结尾，GET /api/option/ 会把它过滤掉。
type BEpusdtSetting struct {
	Enabled    bool     `json:"enabled"`
	BaseURL    string   `json:"base_url"`
	Secret     string   `json:"secret"`
	TradeTypes []string `json:"trade_types"` // usdt.trc20、usdt.erc20、usdt.bep20、usdt.polygon、usdt.xlayer
}

var bepusdtSetting = BEpusdtSetting{
	TradeTypes: []string{"usdt.trc20"},
}

func init() {
	config.GlobalConfig.Register("adty_bepusdt", &bepusdtSetting)
}

// GetBEpusdtSetting 返回当前的 BEpusdt 配置快照。
func GetBEpusdtSetting() *BEpusdtSetting {
	common.OptionMapRWMutex.RLock()
	snap := bepusdtSetting
	snap.TradeTypes = slices.Clone(bepusdtSetting.TradeTypes)
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

var bepusdtGatewaySSRF = &common.SSRFProtection{
	AllowPrivateIp:   false,
	DomainFilterMode: false,
	IpFilterMode:     false,
}

var allowPrivateBEpusdtURLForTest atomic.Bool

// SetBEpusdtAllowPrivateURLForTest toggles private/loopback BEpusdt gateway URL
// validation for tests that inject a local httptest server. Returns a restore
// function. Production code must never call this.
func SetBEpusdtAllowPrivateURLForTest(allow bool) func() {
	if flag.Lookup("test.v") == nil {
		panic("SetBEpusdtAllowPrivateURLForTest must only be called in tests")
	}
	prev := allowPrivateBEpusdtURLForTest.Swap(allow)
	return func() {
		allowPrivateBEpusdtURLForTest.Store(prev)
	}
}

// IsBEpusdtPrivateURLAllowedForTest reports whether test-only private/loopback
// BEpusdt gateway URLs are currently permitted.
func IsBEpusdtPrivateURLAllowedForTest() bool {
	return allowPrivateBEpusdtURLForTest.Load()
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

// ValidateBEpusdtBaseURLStatic trims and validates adty_bepusdt.base_url without
// performing network DNS lookups, making it safe for hot-path readiness checks.
// In production it requires https:// and rejects malformed URLs, credentials/query/fragment,
// localhost/metadata hostnames, and private/loopback/link-local IP literals.
// Only loopback targets may use http:// when SetBEpusdtAllowPrivateURLForTest(true) is active.
func ValidateBEpusdtBaseURLStatic(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil || strings.ContainsAny(trimmed, " \t\r\n") ||
		strings.TrimSpace(parsed.Hostname()) == "" ||
		parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" ||
		parsed.Fragment != "" || strings.Contains(trimmed, "#") {
		return "", common.NewMessage("BEpusdt gateway URL must be a valid https:// URL without credentials, query, or fragment")
	}
	allowPrivate := allowPrivateBEpusdtURLForTest.Load()
	switch strings.ToLower(parsed.Scheme) {
	case "https":
	case "http":
		if !allowPrivate || !isBEpusdtLoopbackHost(parsed.Hostname()) {
			return "", common.NewMessage("BEpusdt gateway URL must be a valid https:// URL without credentials, query, or fragment")
		}
	default:
		return "", common.NewMessage("BEpusdt gateway URL must be a valid https:// URL without credentials, query, or fragment")
	}
	if portStr := strings.TrimSpace(parsed.Port()); portStr != "" {
		parsedPort, pErr := strconv.Atoi(portStr)
		if pErr != nil || parsedPort < 1 || parsedPort > 65535 {
			return "", common.NewMessage("BEpusdt gateway URL must be a valid https:// URL without credentials, query, or fragment")
		}
	}
	if !allowPrivate {
		rawHost := strings.TrimSpace(parsed.Hostname())
		if ip, isIP, ipErr := common.ParseSSRFIPLiteral(rawHost); ipErr != nil {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		} else if isIP && common.IsPrivateIP(ip) {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		}
		host := strings.ToLower(strings.TrimRight(rawHost, "."))
		if host == "" ||
			host == "localhost" ||
			strings.HasSuffix(host, ".localhost") ||
			host == "metadata.google.internal" ||
			strings.HasSuffix(host, ".metadata.google.internal") ||
			host == "metadata.goog" ||
			host == "instance-data" {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		}
		if ip, isIP, ipErr := common.ParseSSRFIPLiteral(host); ipErr != nil {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		} else if isIP && common.IsPrivateIP(ip) {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		}
	}
	return trimmed, nil
}

// ValidateBEpusdtBaseURL trims and validates adty_bepusdt.base_url including
// full DNS-backed SSRF target validation. Empty values are allowed when BEpusdt
// is disabled.
func ValidateBEpusdtBaseURL(raw string) (string, error) {
	trimmed, err := ValidateBEpusdtBaseURLStatic(raw)
	if err != nil || trimmed == "" {
		return trimmed, err
	}
	if !allowPrivateBEpusdtURLForTest.Load() {
		if err := bepusdtGatewaySSRF.ValidateURL(trimmed); err != nil {
			return "", common.NewMessage("BEpusdt gateway URL cannot target a local, private, or metadata network address")
		}
	}
	return trimmed, nil
}

// ValidateBEpusdtTradeTypes validates adty_bepusdt.trade_types as a JSON string
// array containing only supported USDT trade types, and returns its canonical
// deduplicated JSON representation.
func ValidateBEpusdtTradeTypes(raw string) (string, error) {
	var parsed []string
	if err := common.UnmarshalJsonStr(strings.TrimSpace(raw), &parsed); err != nil || parsed == nil {
		return "", common.NewMessage("BEpusdt trade types must be a JSON array of supported USDT chains")
	}
	deduped := make([]string, 0, len(parsed))
	for _, entry := range parsed {
		if !slices.Contains(ValidBEpusdtTradeTypes, entry) {
			return "", common.NewMessage("Unsupported BEpusdt trade type: {{type}}", map[string]any{"type": entry})
		}
		if !slices.Contains(deduped, entry) {
			deduped = append(deduped, entry)
		}
	}
	encoded, err := common.Marshal(deduped)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// BEpusdtHasValidTradeType reports whether tradeTypes includes at least one supported USDT chain.
func BEpusdtHasValidTradeType(tradeTypes []string) bool {
	for _, entry := range tradeTypes {
		if slices.Contains(ValidBEpusdtTradeTypes, entry) {
			return true
		}
	}
	return false
}

// BEpusdtConfigured 说明网关地址和密钥都已填写并且启用。
func BEpusdtConfigured() bool {
	cfg := GetBEpusdtSetting()
	if !cfg.Enabled || strings.TrimSpace(cfg.Secret) == "" {
		return false
	}
	baseURL, err := ValidateBEpusdtBaseURLStatic(cfg.BaseURL)
	return err == nil && baseURL != ""
}

// BEpusdtChainEnabled 说明这条链已启用。
func BEpusdtChainEnabled(tradeType string) bool {
	return slices.Contains(GetBEpusdtSetting().TradeTypes, tradeType)
}
