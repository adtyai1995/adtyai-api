package adty_setting

import (
	"math"
	"net/mail"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// ResellerSetting 是站长分站的设置（P11），键名 adty_reseller_setting.<json 标签>。
// 和钱有关的项没有内置值（约定 I）：nil 表示未设置，存成 "null"；没设之前不能打开 enabled。
// 密钥按约定 D 用 Token、Secret 结尾的键名，GET /api/option/ 会过滤掉。
// 这些键只能通过分站管理的设置接口改（controller/adty_site_admin.go），通用的 /api/option/ 拒绝写入，
// 否则绕过下面的校验就能在没设 d 的情况下打开分站。
// MinCloseNoticeDays is the shortest notice for a scheduled site close. A closing
// site keeps its customers informed for at least this long before the migration runs.
const MinCloseNoticeDays = 7

type ResellerSetting struct {
	MaxMarkup               *float64 `json:"-"` // Deprecated Go field; excluded from configuration and retail pricing.
	DomainAutomationEnabled bool     `json:"domain_automation_enabled"`
	AliyunDomain            string   `json:"aliyun_domain"`
	AliyunAccessKeyID       string   `json:"aliyun_access_key_id"`
	AliyunAccessKeySecret   string   `json:"aliyun_access_key_Secret"`
	DomainMainlandTarget    string   `json:"domain_mainland_target"`
	Enabled                 bool     `json:"enabled"`
	RootDomains             []string `json:"root_domains"`
	ReservedSubdomains      []string `json:"reserved_subdomains"`
	UnknownHostMode         string   `json:"unknown_host_mode"` // main | reject

	CostFactor             *float64           `json:"cost_factor"` // 全局供货倍率，正数乘数
	PendingCostFactor      *float64           `json:"pending_cost_factor"`
	PendingCostFactorAt    int64              `json:"pending_cost_factor_at"`
	MinCostFactor          *float64           `json:"min_cost_factor"` // 供货倍率下限
	PendingMinCostFactor   *float64           `json:"pending_min_cost_factor"`
	PendingMinCostFactorAt int64              `json:"pending_min_cost_factor_at"`
	CostFactorTiers        []ResellerCostTier `json:"cost_factor_tiers"`
	MaxSiteBonusExtra      *float64           `json:"max_site_bonus_extra"` // 已退役；只保留历史读取，不参与报价、开站或现行设置校验
	TrialGrantMaxUSD       *float64           `json:"trial_grant_max_usd"`
	TrialGrantDailyUSD     *float64           `json:"trial_grant_daily_usd"`

	MarkupIncreaseDelayHours int  `json:"markup_increase_delay_hours"`
	SettleHour               int  `json:"settle_hour"`
	FreezeDays               int  `json:"freeze_days"`
	CloseNoticeDays          int  `json:"close_notice_days"`
	SiteLoginOnly            bool `json:"site_login_only"`
	CustomDomainEnabled      bool `json:"custom_domain_enabled"`
	SenderDomainEnabled      bool `json:"sender_domain_enabled"`
	InviteCodeEnabled        bool `json:"invite_code_enabled"`
	SelfUseCheckEnabled      bool `json:"self_use_check_enabled"`
	MigrationCheckEnabled    bool `json:"migration_check_enabled"`
	FingerprintWindowDays    int  `json:"fingerprint_window_days"`
	CustomerLookupPerHour    int  `json:"customer_lookup_per_hour"`
	// 每个站的自定义域名：pending、active、failed 都算进数量；每小时按 created_at 计新建（11.8）。
	MaxCustomDomainsPerSite    int `json:"max_custom_domains_per_site"`
	CustomDomainCreatesPerHour int `json:"custom_domain_creates_per_hour"`

	// Visibility 是站长能看到的数据（11.7）的全局默认：customer_email 取 masked | full，其余取 on | off。
	Visibility map[string]string `json:"visibility"`

	// 自定义域名（11.8）。cloudflare_apiToken、turnstile_widget_secret 是密钥（键名后缀让 GET /api/option/ 过滤掉）。
	CloudflareApiToken    string                    `json:"cloudflare_apiToken"`
	CloudflareZoneId      string                    `json:"cloudflare_zone_id"`
	CloudflareAccountId   string                    `json:"cloudflare_account_id"`
	CnameTarget           string                    `json:"cname_target"`
	FallbackOrigin        string                    `json:"fallback_origin"` // 回源主机名
	TurnstileWidgets      []ResellerTurnstileWidget `json:"turnstile_widgets"`
	TurnstileWidgetSecret map[string]string         `json:"turnstile_widget_secret"` // widget id → secret

	// 大陆边缘加速节点（自建香港 Nginx + 进程内 ACME 证书 + Cloudflare DNS 故障切换）。
	EdgeMainlandEnabled   bool     `json:"edge_mainland_enabled"`
	EdgeACMEAliasSuffix   string   `json:"edge_acme_alias_suffix"`
	EdgeACMEEmail         string   `json:"edge_acme_email"`
	EdgeACMEStaging       bool     `json:"edge_acme_staging"`
	EdgeNodeIP            string   `json:"edge_node_ip"`
	EdgeNodeIPs           []string `json:"edge_node_ips"`
	EdgeFailoverToCF      bool     `json:"edge_failover_to_cf"`
	EdgeProbeEnabled      bool     `json:"edge_probe_enabled"`
	EdgeAutoFailover      bool     `json:"edge_auto_failover"`
	EdgeMainSiteEnabled   bool     `json:"edge_main_site_enabled"`
	EdgeMainSiteHost      string   `json:"edge_main_site_host"`
	EdgeMainSiteOriginSNI string   `json:"edge_main_site_origin_sni"`

	// 老站长推荐开新分站（R-49）：官方招商 TG、默认推荐佣金比例（默认 5%）与返佣冻结期（默认 7 天）。
	PartnerContactTelegram     string   `json:"partner_contact_telegram"`
	PartnerReferralDefaultRate *float64 `json:"partner_referral_default_rate"`
	PartnerReferralFreezeDays  int      `json:"partner_referral_freeze_days"`
}

// ResellerCostTier 是按站点上月客户消费额分档的 d。
type ResellerCostTier struct {
	MinMonthlyUSD float64 `json:"min_monthly_usd"`
	CostFactor    float64 `json:"cost_factor"`
}

// ResellerTurnstileWidget 是登记自定义域名用的 Turnstile widget；secret 单独存在 TurnstileWidgetSecret。
type ResellerTurnstileWidget struct {
	Id      string `json:"id"`
	SiteKey string `json:"site_key"`
}

// 分站设置的模块名和密钥键名。
const (
	ResellerSettingModule     = "adty_reseller_setting"
	ResellerKeyCloudflareTok  = "cloudflare_apiToken"
	ResellerKeyWidgetSecret   = "turnstile_widget_secret"
	ResellerUnknownHostMain   = "main"
	ResellerUnknownHostReject = "reject"
)

// ResellerVisibilityKeys 是 visibility 的键和初始值（11.7）。
var ResellerVisibilityKeys = map[string]string{
	"customer_email":   "masked",
	"customer_balance": "on",
	"customer_topups":  "on",
	"customer_usage":   "on",
	"request_logs":     "on",
	"customer_tokens":  "on",
}

var resellerSetting = DefaultResellerSetting()

// DefaultResellerSetting 是初始值：非金额规则有值，金额项都是 nil。
func DefaultResellerSetting() ResellerSetting {
	visibility := make(map[string]string, len(ResellerVisibilityKeys))
	for key, value := range ResellerVisibilityKeys {
		visibility[key] = value
	}
	return ResellerSetting{
		AliyunDomain:               "adtyai-fz.top",
		DomainMainlandTarget:       "cn.adtyaicf.top",
		RootDomains:                []string{"adtyai-fz.top"},
		ReservedSubdomains:         []string{"www", "api", "admin", "pay", "mail", "news", "links", "status", "docs", "app"},
		UnknownHostMode:            ResellerUnknownHostReject,
		CostFactorTiers:            []ResellerCostTier{},
		MarkupIncreaseDelayHours:   0,
		SettleHour:                 4,
		FreezeDays:                 7,
		CloseNoticeDays:            7,
		SiteLoginOnly:              true,
		SelfUseCheckEnabled:        true,
		MigrationCheckEnabled:      true,
		FingerprintWindowDays:      30,
		CustomerLookupPerHour:      20,
		MaxCustomDomainsPerSite:    2,
		CustomDomainCreatesPerHour: 3,
		Visibility:                 visibility,
		CnameTarget:                "edge.adtyaicf.top",
		FallbackOrigin:             "origin.adtyaicf.top",
		TurnstileWidgets:           []ResellerTurnstileWidget{},
		TurnstileWidgetSecret:      map[string]string{},
		EdgeACMEAliasSuffix:        "acme.adtyaicf.top",
		EdgeNodeIPs:                []string{},
		PartnerReferralDefaultRate: defaultPartnerReferralRatePtr(),
		PartnerReferralFreezeDays:  7,
	}
}

func defaultPartnerReferralRatePtr() *float64 {
	v := 5.0
	return &v
}

func init() {
	config.GlobalConfig.Register(ResellerSettingModule, &resellerSetting)
}

func cloneFloat64Ptr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	copied := *v
	return &copied
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// GetResellerSetting 返回当前分站设置的线程安全深拷贝快照。
func GetResellerSetting() *ResellerSetting {
	common.OptionMapRWMutex.RLock()
	snap := resellerSetting
	snap.MaxMarkup = cloneFloat64Ptr(resellerSetting.MaxMarkup)
	snap.CostFactor = cloneFloat64Ptr(resellerSetting.CostFactor)
	snap.PendingCostFactor = cloneFloat64Ptr(resellerSetting.PendingCostFactor)
	snap.MinCostFactor = cloneFloat64Ptr(resellerSetting.MinCostFactor)
	snap.PendingMinCostFactor = cloneFloat64Ptr(resellerSetting.PendingMinCostFactor)
	snap.MaxSiteBonusExtra = cloneFloat64Ptr(resellerSetting.MaxSiteBonusExtra)
	snap.TrialGrantMaxUSD = cloneFloat64Ptr(resellerSetting.TrialGrantMaxUSD)
	snap.TrialGrantDailyUSD = cloneFloat64Ptr(resellerSetting.TrialGrantDailyUSD)
	snap.PartnerReferralDefaultRate = cloneFloat64Ptr(resellerSetting.PartnerReferralDefaultRate)
	if resellerSetting.RootDomains != nil {
		snap.RootDomains = slices.Clone(resellerSetting.RootDomains)
	}
	if resellerSetting.ReservedSubdomains != nil {
		snap.ReservedSubdomains = slices.Clone(resellerSetting.ReservedSubdomains)
	}
	if resellerSetting.CostFactorTiers != nil {
		snap.CostFactorTiers = slices.Clone(resellerSetting.CostFactorTiers)
	}
	if resellerSetting.TurnstileWidgets != nil {
		snap.TurnstileWidgets = slices.Clone(resellerSetting.TurnstileWidgets)
	}
	if resellerSetting.EdgeNodeIPs != nil {
		snap.EdgeNodeIPs = slices.Clone(resellerSetting.EdgeNodeIPs)
	}
	snap.Visibility = cloneStringMap(resellerSetting.Visibility)
	snap.TurnstileWidgetSecret = cloneStringMap(resellerSetting.TurnstileWidgetSecret)
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

// ResellerMoneyConfigured 说明开分站要的金额参数是否都设了（档位可以为空）。
func (s *ResellerSetting) ResellerMoneyConfigured() bool {
	return s.CostFactor != nil && s.MinCostFactor != nil
}

// Ready 说明分站功能基础开关和根域名已就绪；供货折扣按已启用分站等级在业务层校验。
func (s *ResellerSetting) Ready() bool {
	if !s.Enabled || len(s.RootDomains) == 0 {
		return false
	}
	for _, domain := range s.RootDomains {
		if !validResellerDomain(normalizeResellerDomain(domain)) {
			return false
		}
	}
	return true
}

// CloudflareConfigured 说明**自定义域名**要的三项都填了。
//
// 这三项是 DNS 记录那一路的全部输入（token 用来调 API、zone 决定写哪个区、
// CNAME target 是记录值）。**它刻意不含 `CloudflareAccountId`**：
// account 只被 Turnstile 那一路用，而 Turnstile 是独立的可选项——
// 一个只用自定义域名、不开 Turnstile 的部署，填这三项就该能保存。
// 把它塞进这里，会让「三项齐全但不用 Turnstile」的保存被拒，
// 而且拒绝文案说的是「token、zone ID 和 CNAME target」——判据和文案当场不一致。
//
// account_id 的可选性单独由 `TurnstileConfigured()` 表达，见下。
func (s *ResellerSetting) CloudflareConfigured() bool {
	return strings.TrimSpace(s.CloudflareApiToken) != "" &&
		strings.TrimSpace(s.CloudflareZoneId) != "" &&
		validResellerDomain(normalizeResellerDomain(s.CnameTarget))
}

// TurnstileConfigured 说明 Turnstile 登记那一侧要的三项都填了。
//
// 与 `CloudflareConfigured` 分开，是因为它们服务两条不同的通路，缺了它们的
// 后果也不同：自定义域名缺项 → 域名加不上；Turnstile 缺项 → **没有任何报错**，
// `service/adty_turnstile_hosts.go` 的 `adtyTurnstileAssign` 走
// `if account == "" { return "", nil }`，无错、无日志、无标记，5 分钟一轮
// 永远走同一空分支，而管理页仍显示「已配置」。
//
// **所以这个函数存在的意义是让「静默」这件事有一个可判定的入口**：
// 谁能读它，谁就能把「没配全」变成一个可见的状态，而不是一个空分支。
func (s *ResellerSetting) TurnstileConfigured() bool {
	return strings.TrimSpace(s.CloudflareAccountId) != "" && len(s.TurnstileWidgets) > 0
}

var resellerDomainPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// ResellerLabelPattern 是一个 DNS 标签：小写字母、数字、连字符，1–63 位，不以连字符开头或结尾。
var ResellerLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// MaxAdtyEdgeNodeIPs caps the number of Hong Kong edge node IPs in round-robin DNS.
const MaxAdtyEdgeNodeIPs = 16

// NormalizeEdgeNodeIPs splits comma/newline-separated IP entries, trims whitespace,
// and deduplicates while preserving order.
func NormalizeEdgeNodeIPs(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		for _, part := range strings.FieldsFunc(entry, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
		}) {
			ip := strings.TrimSpace(part)
			if ip == "" {
				continue
			}
			if _, ok := seen[ip]; ok {
				continue
			}
			seen[ip] = struct{}{}
			out = append(out, ip)
		}
	}
	return out
}

// EffectiveEdgeNodeIPs returns the configured edge node IPv4 list, falling back to
// legacy single-node EdgeNodeIP when EdgeNodeIPs is empty.
func (s *ResellerSetting) EffectiveEdgeNodeIPs() []string {
	if s == nil {
		return nil
	}
	if list := NormalizeEdgeNodeIPs(s.EdgeNodeIPs); len(list) > 0 {
		return list
	}
	if ip := strings.TrimSpace(s.EdgeNodeIP); ip != "" {
		return []string{ip}
	}
	return nil
}

func normalizeResellerDomain(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), ".")
}

// IsReservedOrPlaceholderDomain reports whether raw uses a non-routable RFC 2606
// placeholder/loopback TLD (.invalid, .localhost, .example, .test) that must never
// be activated for live routing, DNS sync, or edge manifests.
func IsReservedOrPlaceholderDomain(raw string) bool {
	host := normalizeResellerDomain(raw)
	if host == "" {
		return false
	}
	if host == "invalid" || host == "localhost" || host == "example" || host == "test" {
		return true
	}
	return strings.HasSuffix(host, ".invalid") ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".example") ||
		strings.HasSuffix(host, ".test")
}

func validResellerDomain(host string) bool {
	return resellerDomainPattern.MatchString(host) && !IsReservedOrPlaceholderDomain(host)
}

// ValidPublicEdgeIPv4 accepts only globally routable public IPv4 addresses for
// edge DNS A records and origin health probes.
func ValidPublicEdgeIPv4(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, ":") {
		return false
	}
	ip, isIP, err := common.ParseSSRFIPLiteral(trimmed)
	if err != nil || !isIP || ip == nil {
		return false
	}
	return ip.To4() != nil && !common.IsPrivateIP(ip)
}

// validPositiveMultiplier accepts a supply-price multiplier. Values may be below or above 1.
func validPositiveMultiplier(value *float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value > 0
}

// ValidateResellerPatch validates the fields being saved and all of their
// dependencies. Passing nil checks the entire configuration.
// Note: the second boolean parameter (formerly resendConfigured for retired
// sender_domain_enabled) is kept temporarily for cross-package call compatibility.
func ValidateResellerPatch(s *ResellerSetting, _ bool, changed map[string]string) error {
	var normalizedChanged map[string]struct{}
	if changed != nil {
		normalizedChanged = make(map[string]struct{}, len(changed))
		for key := range changed {
			normalizedChanged[strings.ToLower(strings.TrimSpace(key))] = struct{}{}
		}
	}
	touches := func(keys ...string) bool {
		if normalizedChanged == nil {
			return true
		}
		for _, key := range keys {
			if _, ok := normalizedChanged[strings.ToLower(strings.TrimSpace(key))]; ok {
				return true
			}
		}
		return false
	}
	normalizedMainlandTarget := normalizeResellerDomain(s.DomainMainlandTarget)
	normalizedCnameTarget := normalizeResellerDomain(s.CnameTarget)
	normalizedFallbackOrigin := normalizeResellerDomain(s.FallbackOrigin)
	normalizedAliyunDomain := normalizeResellerDomain(s.AliyunDomain)
	normalizedEdgeACMEAliasSuffix := normalizeResellerDomain(s.EdgeACMEAliasSuffix)
	normalizedEdgeMainSiteHost := normalizeResellerDomain(s.EdgeMainSiteHost)
	normalizedEdgeMainSiteOriginSNI := normalizeResellerDomain(s.EdgeMainSiteOriginSNI)

	normalizedRootDomains := make([]string, 0, len(s.RootDomains))
	for _, domain := range s.RootDomains {
		normalizedRootDomains = append(normalizedRootDomains, normalizeResellerDomain(domain))
	}

	if touches("domain_mainland_target") && normalizedMainlandTarget != "" && !validResellerDomain(normalizedMainlandTarget) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "domain_mainland_target"})
	}
	if touches("cname_target") && normalizedCnameTarget != "" && !validResellerDomain(normalizedCnameTarget) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "cname_target"})
	}
	if touches("fallback_origin") && normalizedFallbackOrigin != "" && !validResellerDomain(normalizedFallbackOrigin) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "fallback_origin"})
	}
	if touches("domain_automation_enabled", "cloudflare_apiToken", "cloudflare_zone_id", "aliyun_domain", "root_domains", "aliyun_access_key_id", "aliyun_access_key_Secret", "domain_mainland_target", "cname_target", "fallback_origin") && s.DomainAutomationEnabled && (!s.CloudflareConfigured() || !validResellerDomain(normalizedAliyunDomain) || !slices.Contains(normalizedRootDomains, normalizedAliyunDomain) || strings.TrimSpace(s.AliyunAccessKeyID) == "" || strings.TrimSpace(s.AliyunAccessKeySecret) == "" || (normalizedMainlandTarget != "" && !validResellerDomain(normalizedMainlandTarget)) || !validResellerDomain(normalizedCnameTarget) || !validResellerDomain(normalizedFallbackOrigin)) {
		return common.NewMessage("Configure Cloudflare, AliDNS credentials, an allowed root domain and routing targets before enabling domain automation")
	}
	if touches("edge_acme_alias_suffix") && normalizedEdgeACMEAliasSuffix != "" && !validResellerDomain(normalizedEdgeACMEAliasSuffix) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_acme_alias_suffix"})
	}
	if touches("edge_acme_email") {
		acmeEmail := strings.TrimSpace(s.EdgeACMEEmail)
		if acmeEmail != "" {
			if len(acmeEmail) > 254 || strings.ContainsAny(acmeEmail, "\r\n\t ") {
				return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_acme_email"})
			}
			for _, r := range acmeEmail {
				if r < 0x21 || r == 0x7f {
					return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_acme_email"})
				}
			}
			addr, parseErr := mail.ParseAddress(acmeEmail)
			if parseErr != nil || addr == nil || addr.Address != acmeEmail {
				return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_acme_email"})
			}
			localPart, domainPart, hasAt := strings.Cut(addr.Address, "@")
			if !hasAt || localPart == "" || !validResellerDomain(strings.ToLower(domainPart)) {
				return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_acme_email"})
			}
		}
	}
	if touches("edge_node_ips") {
		ips := NormalizeEdgeNodeIPs(s.EdgeNodeIPs)
		if len(ips) > MaxAdtyEdgeNodeIPs {
			return common.NewMessage("At most {{max}} edge node IPs can be configured", map[string]any{"max": MaxAdtyEdgeNodeIPs})
		}
		for _, ip := range ips {
			if !ValidPublicEdgeIPv4(ip) {
				return common.NewMessage("Edge node IP {{ip}} must be a valid public IPv4 address", map[string]any{"ip": ip})
			}
		}
	}
	if touches("edge_node_ip") && strings.TrimSpace(s.EdgeNodeIP) != "" && !ValidPublicEdgeIPv4(s.EdgeNodeIP) {
		return common.NewMessage("Edge node IP must be a valid public IPv4 address")
	}
	if touches("edge_auto_failover", "edge_probe_enabled") && s.EdgeAutoFailover && !s.EdgeProbeEnabled {
		return common.NewMessage("Enable origin HTTPS health probe before turning on automatic node failover")
	}
	if touches("edge_mainland_enabled", "cloudflare_apiToken", "cloudflare_zone_id", "cname_target", "fallback_origin", "domain_mainland_target", "edge_acme_alias_suffix") && s.EdgeMainlandEnabled {
		if !s.CloudflareConfigured() || !validResellerDomain(normalizedCnameTarget) || !validResellerDomain(normalizedFallbackOrigin) || !validResellerDomain(normalizedMainlandTarget) || !validResellerDomain(normalizedEdgeACMEAliasSuffix) {
			return common.NewMessage("Configure Cloudflare, the mainland CNAME target, and the ACME verification alias suffix before enabling mainland acceleration")
		}
	}
	if touches("edge_main_site_host") && normalizedEdgeMainSiteHost != "" && !validResellerDomain(normalizedEdgeMainSiteHost) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_main_site_host"})
	}
	if touches("edge_main_site_origin_sni") && normalizedEdgeMainSiteOriginSNI != "" && !validResellerDomain(normalizedEdgeMainSiteOriginSNI) {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "edge_main_site_origin_sni"})
	}
	if touches("edge_main_site_enabled", "edge_main_site_host", "cname_target", "fallback_origin", "domain_mainland_target") && s.EdgeMainSiteEnabled {
		if !validResellerDomain(normalizedEdgeMainSiteHost) {
			return common.NewMessage("Configure a valid main site hostname before enabling main site edge acceleration")
		}
		if normalizedEdgeMainSiteHost == normalizedCnameTarget ||
			normalizedEdgeMainSiteHost == normalizedFallbackOrigin ||
			normalizedEdgeMainSiteHost == normalizedMainlandTarget {
			return common.NewMessage("Main site edge hostname cannot be the same as the CNAME target, fallback origin, or mainland target")
		}
	}
	for _, domain := range normalizedRootDomains {
		if touches("root_domains", "enabled") && !validResellerDomain(domain) {
			return common.NewMessage("Invalid root domain {{domain}}", map[string]any{"domain": domain})
		}
	}
	for _, label := range s.ReservedSubdomains {
		normalizedLabel := strings.ToLower(strings.TrimSpace(label))
		if touches("reserved_subdomains") && !ResellerLabelPattern.MatchString(normalizedLabel) {
			return common.NewMessage("Invalid subdomain {{subdomain}}", map[string]any{"subdomain": label})
		}
	}
	if touches("unknown_host_mode") && s.UnknownHostMode != ResellerUnknownHostMain && s.UnknownHostMode != ResellerUnknownHostReject {
		return common.NewMessage("Invalid parameters")
	}
	if touches("site_login_only") && !s.SiteLoginOnly {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "site_login_only"})
	}
	if touches("cost_factor", "min_cost_factor") && s.CostFactor != nil && !validPositiveMultiplier(s.CostFactor) {
		return common.NewMessage("The cost factor must be greater than 0")
	}
	if touches("min_cost_factor", "cost_factor") && s.MinCostFactor != nil && !validPositiveMultiplier(s.MinCostFactor) {
		return common.NewMessage("The cost factor must be greater than 0")
	}
	if touches("cost_factor", "pending_cost_factor") && s.PendingCostFactor != nil && !validPositiveMultiplier(s.PendingCostFactor) {
		return common.NewMessage("The cost factor must be greater than 0")
	}
	if touches("min_cost_factor", "pending_min_cost_factor") && s.PendingMinCostFactor != nil && !validPositiveMultiplier(s.PendingMinCostFactor) {
		return common.NewMessage("The cost factor must be greater than 0")
	}
	if touches("cost_factor", "min_cost_factor") && s.CostFactor != nil && s.MinCostFactor != nil && *s.CostFactor < *s.MinCostFactor {
		return common.NewMessage("The cost factor cannot be below the minimum cost factor")
	}
	for _, tier := range s.CostFactorTiers {
		factor := tier.CostFactor
		if touches("min_cost_factor", "cost_factor_tiers") && (math.IsNaN(tier.MinMonthlyUSD) || math.IsInf(tier.MinMonthlyUSD, 0) || tier.MinMonthlyUSD < 0 || !validPositiveMultiplier(&factor) || (s.MinCostFactor != nil && factor < *s.MinCostFactor)) {
			return common.NewMessage("Each tier needs a monthly amount of at least 0 and a cost factor not below the minimum")
		}
	}
	for _, value := range []*float64{s.TrialGrantMaxUSD, s.TrialGrantDailyUSD} {
		if touches("trial_grant_max_usd", "trial_grant_daily_usd") && value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0) {
			return common.NewMessage("Trial credit limits cannot be negative")
		}
	}
	for _, rule := range []struct {
		key        string
		value, min int
	}{
		{"markup_increase_delay_hours", s.MarkupIncreaseDelayHours, 0}, {"close_notice_days", s.CloseNoticeDays, MinCloseNoticeDays}, {"fingerprint_window_days", s.FingerprintWindowDays, 1},
		{"customer_lookup_per_hour", s.CustomerLookupPerHour, 0}, {"max_custom_domains_per_site", s.MaxCustomDomainsPerSite, 0}, {"custom_domain_creates_per_hour", s.CustomDomainCreatesPerHour, 0},
		{"settle_hour", s.SettleHour, 0}, {"freeze_days", s.FreezeDays, 0},
	} {
		if touches(rule.key) && (rule.value < rule.min || (rule.key == "settle_hour" && rule.value > 23)) {
			return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": rule.key})
		}
	}
	for key, value := range s.Visibility {
		if !touches("visibility") {
			break
		}
		def, ok := ResellerVisibilityKeys[key]
		if !ok {
			return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "visibility." + key})
		}
		allowed := value == "on" || value == "off"
		if def == "masked" {
			allowed = value == "masked" || value == "full"
		}
		if !allowed {
			return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "visibility." + key})
		}
	}
	for _, widget := range s.TurnstileWidgets {
		if touches("turnstile_widgets") && (strings.TrimSpace(widget.Id) == "" || strings.TrimSpace(widget.SiteKey) == "") {
			return common.NewMessage("Each Turnstile widget needs an ID and a site key")
		}
	}
	if touches("enabled", "root_domains") && s.Enabled && len(s.RootDomains) == 0 {
		return common.NewMessage("Add at least one root domain before turning reseller sites on")
	}
	if touches("custom_domain_enabled", "cloudflare_apiToken", "cloudflare_zone_id", "cname_target") && s.CustomDomainEnabled && !s.CloudflareConfigured() {
		return common.NewMessage("Fill in the Cloudflare API token, zone ID and CNAME target before turning custom domains on")
	}
	if touches("partner_referral_default_rate") && s.PartnerReferralDefaultRate != nil {
		v := *s.PartnerReferralDefaultRate
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 50 {
			return common.NewMessage("Partner referral default rate must be between 0% and 50%")
		}
	}
	if touches("partner_referral_freeze_days") && (s.PartnerReferralFreezeDays < 0 || s.PartnerReferralFreezeDays > 90) {
		return common.NewMessage("Partner referral freeze days must be between 0 and 90")
	}
	if touches("partner_contact_telegram") && len(strings.TrimSpace(s.PartnerContactTelegram)) > 200 {
		return common.NewMessage("Official partner Telegram contact is too long")
	}
	return nil
}
