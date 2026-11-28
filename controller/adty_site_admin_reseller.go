package controller

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// adtyResellerSettingsView 是后台读到的分站设置：密钥清空，只返回「已配置」；另给出各开关依赖的项是否齐全，
// 后台在没配好的项旁边显示「未配置」。
type adtyResellerSettingsView struct {
	AliyunIDConfigured         bool                                   `json:"aliyun_id_configured"`
	AliyunSecretConfigured     bool                                   `json:"aliyun_secret_configured"`
	DomainAutomationEnabled    bool                                   `json:"domain_automation_enabled"`
	AliyunDomain               string                                 `json:"aliyun_domain"`
	AliyunAccessKeyID          string                                 `json:"aliyun_access_key_id"`
	AliyunAccessKeySecret      string                                 `json:"aliyun_access_key_Secret"`
	DomainMainlandTarget       string                                 `json:"domain_mainland_target"`
	Enabled                    bool                                   `json:"enabled"`
	RootDomains                []string                               `json:"root_domains"`
	ReservedSubdomains         []string                               `json:"reserved_subdomains"`
	UnknownHostMode            string                                 `json:"unknown_host_mode"`
	MarkupIncreaseDelayHours   int                                    `json:"markup_increase_delay_hours"`
	SettleHour                 int                                    `json:"settle_hour"`
	FreezeDays                 int                                    `json:"freeze_days"`
	CloseNoticeDays            int                                    `json:"close_notice_days"`
	SiteLoginOnly              bool                                   `json:"site_login_only"`
	CustomDomainEnabled        bool                                   `json:"custom_domain_enabled"`
	SenderDomainEnabled        bool                                   `json:"sender_domain_enabled"`
	SelfUseCheckEnabled        bool                                   `json:"self_use_check_enabled"`
	MigrationCheckEnabled      bool                                   `json:"migration_check_enabled"`
	FingerprintWindowDays      int                                    `json:"fingerprint_window_days"`
	CustomerLookupPerHour      int                                    `json:"customer_lookup_per_hour"`
	MaxCustomDomainsPerSite    int                                    `json:"max_custom_domains_per_site"`
	CustomDomainCreatesPerHour int                                    `json:"custom_domain_creates_per_hour"`
	Visibility                 map[string]string                      `json:"visibility"`
	CloudflareApiToken         string                                 `json:"cloudflare_apiToken"`
	CloudflareZoneId           string                                 `json:"cloudflare_zone_id"`
	CloudflareAccountId        string                                 `json:"cloudflare_account_id"`
	CnameTarget                string                                 `json:"cname_target"`
	FallbackOrigin             string                                 `json:"fallback_origin"`
	EdgeMainlandEnabled        bool                                   `json:"edge_mainland_enabled"`
	EdgeACMEAliasSuffix        string                                 `json:"edge_acme_alias_suffix"`
	EdgeACMEStaging            bool                                   `json:"edge_acme_staging"`
	EdgeNodeIP                 string                                 `json:"edge_node_ip"`
	EdgeNodeIPs                []string                               `json:"edge_node_ips"`
	EdgeFailoverToCF           bool                                   `json:"edge_failover_to_cf"`
	EdgeProbeEnabled           bool                                   `json:"edge_probe_enabled"`
	EdgeAutoFailover           bool                                   `json:"edge_auto_failover"`
	EdgeMainSiteEnabled        bool                                   `json:"edge_main_site_enabled"`
	EdgeMainSiteHost           string                                 `json:"edge_main_site_host"`
	EdgeMainSiteOriginSNI      string                                 `json:"edge_main_site_origin_sni"`
	PartnerContactTelegram     string                                 `json:"partner_contact_telegram"`
	PartnerReferralDefaultRate *float64                               `json:"partner_referral_default_rate"`
	TurnstileWidgets           []adty_setting.ResellerTurnstileWidget `json:"turnstile_widgets"`
	TurnstileWidgetSecret      map[string]string                      `json:"turnstile_widget_secret"`
	CloudflareTokenConfigured  bool                                   `json:"cloudflare_token_configured"`
	WidgetSecretConfigured     map[string]bool                        `json:"turnstile_secret_configured"`
	CloudflareConfigured       bool                                   `json:"cloudflare_configured"`
	// TurnstileConfigured 单独报，**不要并进 CloudflareConfigured**：
	// 一个是「域名加不上」，一个是「人机验证登记静默跳过」，缺它们的后果不同。
	TurnstileConfigured bool `json:"turnstile_configured"`
	// SettingsWarnings 是「保存成功了、但有一处配置不会生效」的可见提示。
	// 空数组表示没有。**它不是拒绝理由**——每一项都说明「功能降级到什么程度」。
	FieldVersions            map[string]string `json:"field_versions"`
	SettingsWarnings         []string          `json:"settings_warnings"`
	ResendConfigured         bool              `json:"resend_configured"`
	MoneyConfigured          bool              `json:"money_configured"`
	TierConfigured           bool              `json:"tier_configured"`
	SiteCustomerTermsVersion int               `json:"site_customer_terms_version"`
}

// adtyResellerSettingsWarnings 列出「保存是成功的，但这几项不会生效」的地方。
//
// **它不拒绝保存**：拒绝会让「先填一半、回头再补」变成不可能，而这几项的失败
// 后果都是「功能降级」而非「算错钱」。
//
// 第一条是最需要人看见的：`CustomDomainEnabled && !TurnstileConfigured()` 时，
// 自定义域名能用，但人机验证**从未登记**——`service/adty_turnstile_hosts.go` 的
// `adtyTurnstileAssign` 在 `account == ""` 或没有 widget 时直接 `return "", nil`，
// 无错、无日志、无标记，5 分钟一轮永远走同一空分支。
func adtyResellerSettingsWarnings(cfg *adty_setting.ResellerSetting) []string {
	warnings := []string{}
	if cfg.CustomDomainEnabled && !cfg.TurnstileConfigured() {
		warnings = append(warnings,
			"Custom domains are on but Turnstile is not configured (account id or widgets missing): new domains will not be registered for human verification.")
	}
	for _, widget := range cfg.TurnstileWidgets {
		if strings.TrimSpace(widget.Id) != "" && (strings.TrimSpace(widget.SiteKey) == "" || strings.TrimSpace(cfg.TurnstileWidgetSecret[widget.Id]) == "") {
			warnings = append(warnings,
				"Some Turnstile widgets are missing a site key or secret: affected sites will fall back until every widget secret is saved.")
			break
		}
	}
	if cfg.EdgeMainlandEnabled && strings.TrimSpace(os.Getenv("ADTY_EDGE_TOKEN")) == "" {
		warnings = append(warnings,
			"Mainland edge acceleration is enabled, but ADTY_EDGE_TOKEN is not set in the server environment: edge nodes cannot fetch certificates or routing manifests.")
	}
	return warnings
}

func adtyResendConfigured() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return strings.TrimSpace(common.OptionMap["ResendApiKey"]) != ""
}

// adtyClearedSecretWarnings 把「装载时解不开、已被清空」的密钥摆到设置页上。
//
// 密钥被清空时只留一行 SysError，而运营看到的现象是「分站注册/签发全挂了」，
// 根因却是另一条密钥解不开（ISS-R4-0122）。摆到设置页旁边，才知道要重填哪一条。
func adtyClearedSecretWarnings() []string {
	cleared := model.ClearedAdtyOptionSecrets()
	if len(cleared) == 0 {
		return nil
	}
	warnings := make([]string, 0, len(cleared))
	resellerPrefix := adty_setting.ResellerSettingModule + "."
	for _, key := range cleared {
		if !strings.HasPrefix(key, resellerPrefix) {
			continue
		}
		// R2-060: Map raw DB option keys to structured warning codes so raw DB
		// keys never leak into admin UI banners.
		warnings = append(warnings, "cleared_secret:"+adtyFriendlySecretCode(key))
	}
	return warnings
}

func adtyFriendlySecretCode(key string) string {
	switch key {
	case adty_setting.ResellerSettingModule + "." + adty_setting.ResellerKeyCloudflareTok:
		return "cloudflare_api_token"
	case adty_setting.ResellerSettingModule + "." + adty_setting.ResellerKeyWidgetSecret:
		return "turnstile_widget_secrets"
	case adty_setting.ResellerSettingModule + ".aliyun_access_key_id":
		return "aliyun_access_key_id"
	case adty_setting.ResellerSettingModule + ".aliyun_access_key_Secret":
		return "aliyun_access_key_secret"
	default:
		return "credential"
	}
}

func resellerSettingsSnapshot(db *gorm.DB) (adty_setting.ResellerSetting, map[string]string, error) {
	var cfg adty_setting.ResellerSetting
	defaults, err := config.ConfigToMap(adty_setting.GetResellerSetting())
	if err != nil {
		return cfg, nil, err
	}
	values, versions, err := model.ResellerOptionSnapshot(db)
	if err != nil {
		return cfg, nil, err
	}
	for key, value := range values {
		if _, known := defaults[key]; known {
			// A malformed legacy option must not prevent unrelated settings or its own replacement.
			if err := config.ValidateConfigValue(&cfg, key, value); err == nil {
				defaults[key] = value
			}
		}
	}
	defaults["unknown_host_mode"] = adty_setting.ResellerUnknownHostReject
	defaults["sender_domain_enabled"] = "false"
	err = config.UpdateConfigFromMap(&cfg, defaults)
	return cfg, versions, err
}

// GetAdtyResellerSettings 读分站设置（分站·设置）。
func GetAdtyResellerSettings(c *gin.Context) {
	cfg, versions, err := resellerSettingsSnapshot(model.DB)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hasTier, err := service.HasReadyAdtySiteTier(model.DB)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	warnings := append(adtyResellerSettingsWarnings(&cfg), adtyClearedSecretWarnings()...)
	edgeIPs := cfg.EffectiveEdgeNodeIPs()
	if edgeIPs == nil {
		edgeIPs = []string{}
	}
	edgeFirstIP := ""
	if len(edgeIPs) > 0 {
		edgeFirstIP = edgeIPs[0]
	}
	view := adtyResellerSettingsView{
		FieldVersions:              versions,
		AliyunIDConfigured:         cfg.AliyunAccessKeyID != "",
		AliyunSecretConfigured:     cfg.AliyunAccessKeySecret != "",
		DomainAutomationEnabled:    cfg.DomainAutomationEnabled,
		AliyunDomain:               cfg.AliyunDomain,
		DomainMainlandTarget:       cfg.DomainMainlandTarget,
		Enabled:                    cfg.Enabled,
		RootDomains:                cfg.RootDomains,
		ReservedSubdomains:         cfg.ReservedSubdomains,
		UnknownHostMode:            cfg.UnknownHostMode,
		MarkupIncreaseDelayHours:   cfg.MarkupIncreaseDelayHours,
		SettleHour:                 cfg.SettleHour,
		FreezeDays:                 cfg.FreezeDays,
		CloseNoticeDays:            cfg.CloseNoticeDays,
		SiteLoginOnly:              true,
		CustomDomainEnabled:        cfg.CustomDomainEnabled,
		SenderDomainEnabled:        false,
		SelfUseCheckEnabled:        cfg.SelfUseCheckEnabled,
		MigrationCheckEnabled:      cfg.MigrationCheckEnabled,
		FingerprintWindowDays:      cfg.FingerprintWindowDays,
		CustomerLookupPerHour:      cfg.CustomerLookupPerHour,
		MaxCustomDomainsPerSite:    cfg.MaxCustomDomainsPerSite,
		CustomDomainCreatesPerHour: cfg.CustomDomainCreatesPerHour,
		Visibility:                 cfg.Visibility,
		CloudflareZoneId:           cfg.CloudflareZoneId,
		CloudflareAccountId:        cfg.CloudflareAccountId,
		CnameTarget:                cfg.CnameTarget,
		FallbackOrigin:             cfg.FallbackOrigin,
		EdgeMainlandEnabled:        cfg.EdgeMainlandEnabled,
		EdgeACMEAliasSuffix:        cfg.EdgeACMEAliasSuffix,
		EdgeACMEStaging:            cfg.EdgeACMEStaging,
		EdgeNodeIP:                 edgeFirstIP,
		EdgeNodeIPs:                edgeIPs,
		EdgeFailoverToCF:           cfg.EdgeFailoverToCF,
		EdgeProbeEnabled:           cfg.EdgeProbeEnabled,
		EdgeAutoFailover:           cfg.EdgeAutoFailover,
		EdgeMainSiteEnabled:        cfg.EdgeMainSiteEnabled,
		EdgeMainSiteHost:           cfg.EdgeMainSiteHost,
		EdgeMainSiteOriginSNI:      cfg.EdgeMainSiteOriginSNI,
		PartnerContactTelegram:     cfg.PartnerContactTelegram,
		PartnerReferralDefaultRate: cfg.PartnerReferralDefaultRate,
		TurnstileWidgets:           cfg.TurnstileWidgets,
		CloudflareTokenConfigured:  strings.TrimSpace(cfg.CloudflareApiToken) != "",
		WidgetSecretConfigured:     map[string]bool{},
		CloudflareConfigured:       cfg.CloudflareConfigured(),
		TurnstileConfigured:        cfg.TurnstileConfigured(),
		SettingsWarnings:           warnings,
		ResendConfigured:           adtyResendConfigured(),
		MoneyConfigured:            hasTier,
		TierConfigured:             hasTier,
		SiteCustomerTermsVersion:   0,
	}
	for _, widget := range cfg.TurnstileWidgets {
		view.WidgetSecretConfigured[widget.Id] = strings.TrimSpace(cfg.TurnstileWidgetSecret[widget.Id]) != ""
	}
	common.ApiSuccess(c, view)
}

// UpdateAdtyResellerSettings 保存分站设置（分站·设置）。请求体是要改的键（json 标签 → JSON 值），
// 金额项给 null 表示改回未设置。合并到当前值上整体校验，通过后一次写进 options，保存后立即生效。
// 密钥项给空串表示不改；要清空密钥时在 clear_secrets 里列出键名。
func UpdateAdtyResellerSettings(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		denyAdtyAdminAction(c)
		return
	}
	var body map[string]common.RawMessage
	if err := common.DecodeJson(c.Request.Body, &body); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if value, ok := body["unknown_host_mode"]; ok {
		var legacy string
		if common.Unmarshal(value, &legacy) != nil || (legacy != "main" && legacy != "reject") {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		body["unknown_host_mode"] = common.RawMessage(`"reject"`)
	}
	for _, key := range []string{"trial_grant_max_usd", "trial_grant_daily_usd"} {
		if _, present := body[key]; present {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Trial credit budgets have been retired"))
			return
		}
	}
	for _, key := range []string{"cost_factor", "min_cost_factor", "cost_factor_tiers", "invite_code_enabled", "sender_domain_enabled"} {
		if _, present := body[key]; present {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("This legacy reseller setting has been retired"))
			return
		}
	}
	if _, present := body["max_site_bonus_extra"]; present {
		common.ApiError(c, service.ErrAdtyAmountTierRetired)
		return
	}
	if c.GetInt("role") < common.RoleRootUser {
		for _, key := range []string{adty_setting.ResellerKeyCloudflareTok, adty_setting.ResellerKeyWidgetSecret, "turnstile_widgets", "aliyun_access_key_id", "aliyun_access_key_Secret", "domain_automation_enabled", "aliyun_domain", "domain_mainland_target", "cloudflare_zone_id", "cloudflare_account_id", "cname_target", "fallback_origin", "edge_mainland_enabled", "edge_acme_alias_suffix", "edge_acme_staging", "edge_node_ip", "edge_node_ips", "edge_failover_to_cf", "edge_probe_enabled", "edge_auto_failover", "edge_main_site_enabled", "edge_main_site_host", "edge_main_site_origin_sni", "partner_contact_telegram", "partner_referral_default_rate", "clear_secrets"} {
			if _, present := body[key]; present {
				denyAdtyAdminAction(c)
				return
			}
		}
	}
	if _, present := body["edge_failover_to_cf"]; present {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Use the dedicated failover endpoint to switch Cloudflare failover"))
		return
	}
	var clearSecrets []string
	if raw, ok := body["clear_secrets"]; ok {
		if err := common.Unmarshal(raw, &clearSecrets); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		delete(body, "clear_secrets")
	}
	var expected map[string]string
	if raw, ok := body["expected_versions"]; ok {
		if err := common.Unmarshal(raw, &expected); err != nil || expected == nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		delete(body, "expected_versions")
	}
	var next adty_setting.ResellerSetting
	values := map[string]string{}
	options := map[string]string{}
	// Serialize commit and publication on this node. The database lock also
	// serializes a patch with writers on other nodes before resolving dependencies.
	model.ResellerWriteMu.Lock()
	defer model.ResellerWriteMu.Unlock()
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := model.LockResellerOptionsTx(tx); err != nil {
			return err
		}
		current, observed, err := resellerSettingsSnapshot(tx)
		if err != nil {
			return err
		}
		known, err := config.ConfigToMap(&current)
		if err != nil {
			return err
		}

		for key, raw := range body {
			if _, ok := known[key]; !ok || strings.HasPrefix(key, "pending_") {
				return common.NewMessage("Invalid parameters")
			}
			text := strings.TrimSpace(string(raw))
			var asString string
			if strings.HasPrefix(text, `"`) && common.Unmarshal(raw, &asString) == nil {
				text = asString
			}
			if (key == adty_setting.ResellerKeyCloudflareTok || key == adty_setting.ResellerKeyWidgetSecret || key == "aliyun_access_key_id" || key == "aliyun_access_key_Secret") && (text == "" || text == "null") {
				continue
			}
			if key == adty_setting.ResellerKeyWidgetSecret {
				// 只合并给出的 widget，其余 secret 保留。
				merged := map[string]string{}
				for id, secret := range current.TurnstileWidgetSecret {
					merged[id] = secret
				}
				incoming := map[string]string{}
				if err := common.UnmarshalJsonStr(text, &incoming); err != nil {
					return common.NewMessage("Invalid parameters")
				}
				for id, secret := range incoming {
					if strings.TrimSpace(secret) != "" {
						merged[id] = strings.TrimSpace(secret)
					}
				}
				encoded, _ := common.Marshal(merged)
				text = string(encoded)
			}
			values[key] = text
		}
		for _, key := range clearSecrets {
			switch key {
			case adty_setting.ResellerKeyCloudflareTok, "aliyun_access_key_id", "aliyun_access_key_Secret":
				values[key] = ""
			case adty_setting.ResellerKeyWidgetSecret:
				values[key] = "{}"
			default:
				return common.NewMessage("Invalid parameters")
			}
		}
		for key := range values {
			if expected != nil && expected[key] != observed[key] {
				return common.NewMessage("Setting changed since editing began: {{key}}", map[string]any{"key": key})
			}
		}
		// Decode the complete candidate into fresh storage. Pointer-valued money
		// fields must not alias the live configuration before persistence succeeds.
		merged := map[string]string{}
		for key, value := range known {
			merged[key] = value
		}
		for key, value := range values {
			merged[key] = value
		}
		if err := config.UpdateConfigFromMap(&next, merged); err != nil {
			return err
		}
		// Verify the effective value after decoding and normalization.
		parsed, _ := config.ConfigToMap(&next)
		for key, value := range values {
			if !adtyConfigValueEqual(parsed[key], value) {
				return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": key})
			}
		}
		for i := range next.RootDomains {
			next.RootDomains[i] = strings.ToLower(strings.TrimSpace(next.RootDomains[i]))
		}
		for i := range next.ReservedSubdomains {
			next.ReservedSubdomains[i] = strings.ToLower(strings.TrimSpace(next.ReservedSubdomains[i]))
		}
		next.AliyunDomain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.AliyunDomain)), ".")
		next.DomainMainlandTarget = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.DomainMainlandTarget)), ".")
		next.CnameTarget = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.CnameTarget)), ".")
		next.FallbackOrigin = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.FallbackOrigin)), ".")
		next.EdgeACMEAliasSuffix = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.EdgeACMEAliasSuffix)), ".")
		next.EdgeMainSiteHost = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.EdgeMainSiteHost)), ".")
		next.EdgeMainSiteOriginSNI = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(next.EdgeMainSiteOriginSNI)), ".")
		next.PartnerContactTelegram = strings.TrimSpace(next.PartnerContactTelegram)
		_, touchedEdgeIPsInTx := values["edge_node_ips"]
		_, touchedEdgeIPInTx := values["edge_node_ip"]
		if touchedEdgeIPsInTx {
			next.EdgeNodeIPs = adty_setting.NormalizeEdgeNodeIPs(next.EdgeNodeIPs)
			if len(next.EdgeNodeIPs) > 0 {
				next.EdgeNodeIP = next.EdgeNodeIPs[0]
			} else {
				next.EdgeNodeIP = ""
			}
			values["edge_node_ip"] = next.EdgeNodeIP
		} else if touchedEdgeIPInTx {
			next.EdgeNodeIP = strings.TrimSpace(next.EdgeNodeIP)
			if next.EdgeNodeIP != "" {
				next.EdgeNodeIPs = []string{next.EdgeNodeIP}
			} else {
				next.EdgeNodeIPs = []string{}
			}
			encIPs, _ := common.Marshal(next.EdgeNodeIPs)
			values["edge_node_ips"] = string(encIPs)
		}
		if err := adty_setting.ValidateResellerPatch(&next, adtyResendConfigured(), values); err != nil {
			return err
		}
		if next.EdgeMainSiteEnabled && next.EdgeMainSiteHost != "" {
			isAPIOnly, apiErr := service.AdtyIsApiOnlyHostTx(tx, next.EdgeMainSiteHost)
			if apiErr != nil {
				return apiErr
			}
			if service.AdtyIsMainAPIHost(next.EdgeMainSiteHost) || isAPIOnly {
				return common.NewMessage("Main site edge hostname cannot be an API domain")
			}
		}
		if next.Enabled {
			hasTier, err := service.HasReadyAdtySiteTier(tx)
			if err != nil {
				return err
			}
			if !hasTier {
				return common.NewMessage("Configure at least one enabled site level with a supply discount before turning reseller sites on")
			}
		}
		if len(values) > 0 {
			normalized, _ := config.ConfigToMap(&next)

			for key := range values {
				options[adty_setting.ResellerSettingModule+"."+key] = normalized[key]
			}
			return model.SaveOptionsTx(tx, options)
		}
		return nil
	})
	if err == nil {
		err = model.ApplyOptionValues(options)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	service.InvalidateAdtySiteCache()
	_, touchedEdgeIP := values["edge_node_ip"]
	_, touchedEdgeIPs := values["edge_node_ips"]
	_, touchedEdgeAutoFailover := values["edge_auto_failover"]
	_, touchedMainlandTarget := values["domain_mainland_target"]
	if (touchedEdgeIP || touchedEdgeIPs || (touchedEdgeAutoFailover && !next.EdgeAutoFailover) || touchedMainlandTarget) &&
		len(next.EffectiveEdgeNodeIPs()) > 0 && next.DomainMainlandTarget != "" && next.CloudflareConfigured() {
		syncCtx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		_, _ = service.SyncAdtyEdgeMainlandDNS(syncCtx)
		cancel()
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	recordManageAudit(c, "adty.site.settings", map[string]any{"keys": strings.Join(keys, ",")})
	GetAdtyResellerSettings(c)
}

// adtyConfigValueEqual 比较请求里的值和解析后再导出的值（JSON 的空白、数字写法可能不同）。
func adtyConfigValueEqual(parsed, requested string) bool {
	if parsed == requested {
		return true
	}
	var a, b any
	if common.UnmarshalJsonStr(parsed, &a) != nil || common.UnmarshalJsonStr(requested, &b) != nil {
		return false
	}
	left, _ := common.Marshal(a)
	right, _ := common.Marshal(b)
	return string(left) == string(right)
}

// GetAdtyResellerUsage 是 Resend 发件域名和 Turnstile widget 的名额用量（分站·查看）：GET /api/adty/admin/reseller/usage。
func GetAdtyResellerUsage(c *gin.Context) {
	usage, err := service.GetAdtyResellerUsage()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, usage)
}
