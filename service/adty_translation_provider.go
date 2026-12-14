package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"gorm.io/gorm"
)

// 系统翻译的出口实现（ISS-R4-0012 / ISS-R1-0143）。Root 在后台配好「平台已有模型」或
// 「独立翻译 API」后，这里按模式分别解析上游并发起请求；没配好或未启用就老实报错，
// 由调用方保留中文并标记英文未就绪。
// 约束：不把翻译请求发回本站中转，不用客户 Key，不扣客户、团队或站长余额。
const (
	adtyTranslationProtocolOpenAI    = "openai"
	adtyTranslationProtocolAnthropic = "anthropic"

	adtyTranslationDefaultTimeout  = 30 * time.Second
	adtyTranslationAnthropicVer    = "2023-06-01"
	adtyTranslationMaxBodyBytes    = 1 << 20
	adtyTranslationMaxOutputTokens = 4096
	adtyTranslationSystemPrompt    = "Translate the user's Simplified Chinese product text into English. " +
		"Keep every number, amount, currency code, order number, placeholder and URL exactly as written, " +
		"and keep the original negation. Reply with the English translation only."
)

var (
	errAdtyTranslationNoReply            = common.NewMessage("The translation service did not return English")
	ErrAdtyTranslationDisabled           = common.NewMessage("The translator is not enabled")
	ErrAdtyTranslationUnsupportedChannel = common.NewMessage("The selected model's channel protocol is not supported for system translation. Only standard OpenAI-compatible and Anthropic channels are supported")
)

var (
	adtyStrictSSRFClientOnce sync.Once
	adtyStrictSSRFClient     *http.Client
)

func adtyAlwaysOnSSRFProtection() (*common.SSRFProtection, bool, error) {
	protection, err := common.NewSSRFProtectionFromFetchSetting(
		false, // always deny private, loopback, link-local, unspecified, multicast, and CGNAT IPs
		false, // domain blacklist mode (empty list allows public hosts)
		false, // IP blacklist mode (empty list allows public IPs while private/loopback remain blocked)
		nil,
		nil,
		nil,
		true,
	)
	if err != nil {
		return nil, true, err
	}
	return protection, true, nil
}

// getAdtyStrictNoRedirectSSRFClient returns a pooled outbound HTTP client for
// translation and model probes that unconditionally enforces dial-time private/
// loopback IP blocking (anti-DNS-rebinding), verified TLS >= 1.2, and no redirects,
// regardless of the global EnableSSRFProtection toggle.
func getAdtyStrictNoRedirectSSRFClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = adtyTranslationDefaultTimeout
	}
	adtyStrictSSRFClientOnce.Do(func() {
		netDialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		adtyStrictSSRFClient = &http.Client{
			Timeout: adtyTranslationDefaultTimeout,
			Transport: &ssrfProtectedRoundTripper{
				resolver:         net.DefaultResolver,
				dialContext:      netDialer.DialContext,
				getProtection:    adtyAlwaysOnSSRFProtection,
				proxy:            http.ProxyFromEnvironment,
				forceVerifiedTLS: true,
				transports:       make(map[string]*http.Transport),
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	client := *adtyStrictSSRFClient
	client.Timeout = timeout
	return &client
}

// adtyTranslationHTTPClient 造一次翻译/探活用的客户端：无视全局 SSRF 开关始终强制拨号时
// 私网/回环拦截 + 强制校验 TLS + 禁重定向，防 DNS 重绑定绕过禁调本站红线。
func adtyTranslationHTTPClient(timeout time.Duration) *http.Client {
	return getAdtyStrictNoRedirectSSRFClient(timeout)
}

// adtyTranslateViaProvider 是生产用的 AdtyTranslateFunc 实现：每次调用读一次 Root 配置，
// 所以后台改完配置立刻生效，不用重启。
func adtyTranslateViaProvider(modelName, text string) (string, error) {
	return adtyTranslateViaProviderWithOptions(modelName, text, false)
}

func adtyTranslateViaProviderWithOptions(modelName, text string, allowDisabled bool) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ErrAdtyTranslationInvalid
	}
	cfg, err := loadAdtyTranslationConfig()
	if err != nil {
		return "", err
	}
	if !allowDisabled && !cfg.Enabled {
		return "", ErrAdtyTranslationDisabled
	}
	if strings.TrimSpace(modelName) == "" {
		modelName = cfg.ModelName
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return "", ErrAdtyTranslationInvalid
	}

	switch cfg.Mode {
	case model.AdtyTranslationModeOwn:
		protocol, err := adtyTranslationProtocolName(cfg.Protocol)
		if err != nil {
			return "", err
		}
		endpoint, err := adtyTranslationEndpoint(cfg.BaseURL, protocol)
		if err != nil {
			return "", err
		}
		token, err := model.OpenAdtyPurposeSecret("translation", cfg.TokenCipher)
		if err != nil {
			return "", err
		}
		if err := rejectAdtyCustomerToken(token); err != nil {
			return "", err
		}
		return adtyDispatchTranslationHTTP(protocol, endpoint, token, modelName, text, cfg.TimeoutSec)

	case model.AdtyTranslationModeSet:
		_, upstreamModel, protocol, endpoint, token, err := resolveAdtyPlatformChannel(modelName, "")
		if err != nil {
			return "", err
		}
		return adtyDispatchTranslationHTTP(protocol, endpoint, token, upstreamModel, text, cfg.TimeoutSec)

	default:
		return "", ErrAdtyTranslationInvalid
	}
}

func adtyDispatchTranslationHTTP(protocol, endpoint, token, modelName, text string, timeoutSec int) (string, error) {
	payload, err := adtyTranslationPayload(protocol, modelName, text)
	if err != nil {
		return "", err
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(adtyBackgroundContext(), adtyTranslationTimeout(timeoutSec))
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if protocol == adtyTranslationProtocolAnthropic {
		request.Header.Set("anthropic-version", adtyTranslationAnthropicVer)
		if token != "" {
			request.Header.Set("x-api-key", token)
		}
	} else if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := adtyTranslationHTTPClient(adtyTranslationTimeout(timeoutSec)).Do(request)
	if err != nil {
		return "", common.SanitizeOutboundError(err, token)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, adtyTranslationMaxBodyBytes))
	if err != nil {
		return "", common.NewMessage("Failed to read translator response")
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return "", common.NewMessage("Translator returned HTTP {{status}}", map[string]any{"status": response.StatusCode})
	}
	return adtyTranslationReply(protocol, raw)
}

// CheckAdtyTranslationProvider 在启动时确认「Root 打开了系统翻译」这条链真的能用。
// 没配或没启用时保持安静；启用但模式、渠道或协议地址不完整时返回原因，由 StartAdty 记一条告警。
func CheckAdtyTranslationProvider() error {
	cfg, err := loadAdtyTranslationConfig()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if !cfg.Enabled {
		return nil
	}
	switch cfg.Mode {
	case model.AdtyTranslationModeOwn:
		protocol, err := adtyTranslationProtocolName(cfg.Protocol)
		if err != nil {
			return err
		}
		_, err = adtyTranslationEndpoint(cfg.BaseURL, protocol)
		return err
	case model.AdtyTranslationModeSet:
		_, _, _, _, _, err := resolveAdtyPlatformChannel(cfg.ModelName, "")
		return err
	default:
		return ErrAdtyTranslationInvalid
	}
}

// resolveAdtyPlatformChannel 为「平台已有模型」模式解析已启用的上游渠道，不依赖独立 API 的 BaseURL。
func resolveAdtyPlatformChannel(modelName, requestHost string) (*model.Channel, string, string, string, string, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" || model.DB == nil {
		return nil, "", "", "", "", ErrAdtyTranslationInvalid
	}
	hasChannelTable, err := model.AdtyTableExists(model.DB, &model.Channel{})
	if err != nil {
		return nil, "", "", "", "", err
	}
	if !hasChannelTable {
		return nil, "", "", "", "", ErrAdtyTranslationInvalid
	}

	var selected *model.Channel
	sawUnsupported := false
	hasAbilityTable, err := model.AdtyTableExists(model.DB, &model.Ability{})
	if err != nil {
		return nil, "", "", "", "", err
	}
	if hasAbilityTable {
		var abilityChannels []model.Channel
		err := model.DB.Table("channels").
			Select("channels.*").
			Joins("JOIN abilities ON abilities.channel_id = channels.id").
			Where("abilities.enabled = ? AND abilities.model = ? AND channels.status = ? AND channels.channel_source IN ? AND channels.supply_cost_multiplier IS NOT NULL",
				true, modelName, common.ChannelStatusEnabled, []model.ChannelSource{model.ChannelSourceOfficialPool, model.ChannelSourceUpstreamRelay}).
			Order("CASE channels.channel_source WHEN 'official_pool' THEN 0 WHEN 'upstream_relay' THEN 1 ELSE 2 END ASC, channels.supply_cost_multiplier ASC, channels.id ASC").
			Find(&abilityChannels).Error
		if err != nil {
			return nil, "", "", "", "", err
		}
		for i := range abilityChannels {
			if _, protoErr := adtyChannelProtocol(abilityChannels[i].Type); protoErr != nil {
				sawUnsupported = true
				continue
			}
			chCopy := abilityChannels[i]
			selected = &chCopy
			break
		}
	}

	if selected == nil {
		var channels []model.Channel
		likePattern := "%" + escapeAdtyLike(modelName) + "%"
		if err := model.DB.Where("status = ? AND channel_source IN ? AND supply_cost_multiplier IS NOT NULL AND (models LIKE ? ESCAPE '\\' OR model_mapping LIKE ? ESCAPE '\\' OR models LIKE '%*%')",
			common.ChannelStatusEnabled, []model.ChannelSource{model.ChannelSourceOfficialPool, model.ChannelSourceUpstreamRelay}, likePattern, likePattern).
			Order("CASE channel_source WHEN 'official_pool' THEN 0 WHEN 'upstream_relay' THEN 1 ELSE 2 END ASC, supply_cost_multiplier ASC, id ASC").
			Find(&channels).Error; err != nil {
			return nil, "", "", "", "", err
		}
		for i := range channels {
			if _, ok := adtyChannelSupportsModel(&channels[i], modelName); ok {
				if _, protoErr := adtyChannelProtocol(channels[i].Type); protoErr != nil {
					sawUnsupported = true
					continue
				}
				selected = &channels[i]
				break
			}
		}
	}

	if selected == nil {
		if sawUnsupported {
			return nil, "", "", "", "", ErrAdtyTranslationUnsupportedChannel
		}
		return nil, "", "", "", "", ErrAdtyTranslationInvalid
	}

	upstreamModel, _ := adtyChannelSupportsModel(selected, modelName)
	if upstreamModel == "" {
		upstreamModel = modelName
	}

	protocol, err := adtyChannelProtocol(selected.Type)
	if err != nil {
		return nil, "", "", "", "", err
	}

	baseURL := strings.TrimSpace(selected.GetBaseURL())
	if baseURL == "" {
		baseURL = strings.TrimSpace(constant.GetChannelBaseURL(selected.Type))
	}
	if special, ok := constant.ChannelSpecialBases[baseURL]; ok {
		if protocol == adtyTranslationProtocolAnthropic && special.ClaudeBaseURL != "" {
			baseURL = strings.TrimRight(special.ClaudeBaseURL, "/")
		} else if special.OpenAIBaseURL != "" {
			baseURL = strings.TrimRight(special.OpenAIBaseURL, "/")
		}
	}
	if selected.Type == constant.ChannelTypeZhipu {
		baseURL = constant.ZhipuAPIRoot(baseURL)
	}
	if selected.Type == constant.ChannelTypeOpenRouter && strings.TrimSuffix(baseURL, "/") == "https://openrouter.ai/api" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	endpoint, err := adtyTranslationEndpoint(baseURL, protocol)
	if err != nil {
		return nil, "", "", "", "", err
	}

	key, _, keyErr := selected.GetNextEnabledKey()
	if keyErr != nil {
		return nil, "", "", "", "", ErrAdtyTranslationInvalid
	}
	key = strings.TrimSpace(key)
	if requestHost != "" {
		if err := rejectAdtyTranslationSelf(baseURL, requestHost, key); err != nil {
			return nil, "", "", "", "", err
		}
	} else if err := rejectAdtyCustomerToken(key); err != nil {
		return nil, "", "", "", "", err
	}

	return selected, upstreamModel, protocol, endpoint, key, nil
}

func adtyChannelSupportsModel(ch *model.Channel, modelName string) (string, bool) {
	if ch == nil || modelName == "" {
		return "", false
	}
	if rawMapping := strings.TrimSpace(ch.GetModelMapping()); rawMapping != "" {
		var mapping map[string]string
		if err := common.Unmarshal([]byte(rawMapping), &mapping); err == nil {
			if mapped, ok := mapping[modelName]; ok && strings.TrimSpace(mapped) != "" {
				return strings.TrimSpace(mapped), true
			}
		}
	}
	for _, item := range ch.GetModels() {
		item = strings.TrimSpace(item)
		if item == modelName || item == "*" {
			return modelName, true
		}
	}
	return "", false
}

func adtyChannelProtocol(channelType int) (string, error) {
	switch channelType {
	case constant.ChannelTypeAnthropic:
		return adtyTranslationProtocolAnthropic, nil
	case constant.ChannelTypeOpenAI,
		constant.ChannelTypeCustom,
		constant.ChannelTypeOpenRouter,
		constant.ChannelTypeMoonshot,
		constant.ChannelTypeZhipu,
		constant.ChannelTypeDeepSeek,
		constant.ChannelTypeXai,
		constant.ChannelTypeSub2API,
		constant.ChannelTypeNewAPI,
		constant.ChannelTypeVLLM,
		constant.ChannelTypeSGLang:
		return adtyTranslationProtocolOpenAI, nil
	default:
		return "", ErrAdtyTranslationUnsupportedChannel
	}
}

func adtyTranslationProtocolName(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "openai", "openai-compatible", "chat-completions":
		return adtyTranslationProtocolOpenAI, nil
	case "anthropic", "claude":
		return adtyTranslationProtocolAnthropic, nil
	}
	return "", ErrAdtyTranslationInvalid
}

// adtyTranslationEndpoint 把 Root 填的接口地址补成完整的调用地址。地址允许写成根地址、
// 带 /v1 的地址，或已经带上 /chat/completions 的完整地址。和保存时一样只收 https。
func adtyTranslationEndpoint(rawBaseURL, protocol string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return "", ErrAdtyTranslationInvalid
	}
	isSelf, err := adtyTranslationTargetIsSelf(parsed.Host)
	if err != nil {
		return "", err
	}
	if isSelf {
		return "", ErrAdtyTranslationSelf
	}
	if err := validateURLWithCurrentFetchSetting(parsed.String(), false); err != nil {
		return "", ErrAdtyTranslationSelf
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	if protocol == adtyTranslationProtocolAnthropic {
		if !strings.HasSuffix(path, "/messages") {
			if path == "" {
				path = "/v1/messages"
			} else {
				path += "/messages"
			}
		}
	} else if !strings.HasSuffix(path, "/chat/completions") {
		if path == "" {
			path = "/v1/chat/completions"
		} else {
			path += "/chat/completions"
		}
	}
	parsed.Path = path
	parsed.RawQuery = ""
	return parsed.String(), nil
}

// adtyTranslationTargetIsSelf 防止翻译请求回到本站：本站品牌域名、主站域名、API 域名、分站根域名/自定义域名与私网/环回地址都算自己。
func adtyTranslationTargetIsSelf(host string) (bool, error) {
	host = strings.Trim(AdtyNormalizeHost(host), "[]")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "0.0.0.0" {
		return true, nil
	}
	if ip := common.ParseIP(host); ip != nil {
		if common.IsPrivateIP(ip) || ip.IsPrivate() || ip.IsLoopback() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified() || ip.IsMulticast() ||
			common.IsIpInCIDRList(ip, []string{"100.64.0.0/10"}) {
			return true, nil
		}
	}
	if AdtyIsMainHost(host) {
		return true, nil
	}
	own := []string{}
	addOwn := func(domain string) {
		domain = strings.Trim(AdtyNormalizeHost(domain), "[]")
		if domain != "" && domain != "localhost" {
			own = append(own, domain)
		}
	}
	addOwn(hostOfURL(common.AdtyBrandURL))
	if main := adtyMainHost(); main != "" && main != "localhost" {
		addOwn(main)
		if common.ParseIP(main) == nil {
			addOwn(adtyRegistrableDomain(main))
		}
	}
	if apiHost := hostOfURL(adty_setting.GetSiteSetting().APIBaseURL); apiHost != "" && apiHost != "localhost" {
		addOwn(apiHost)
		if common.ParseIP(apiHost) == nil {
			addOwn(adtyRegistrableDomain(apiHost))
		}
	}
	reseller := resellerSetting()
	for _, domain := range reseller.RootDomains {
		addOwn(domain)
	}
	addOwn(reseller.CnameTarget)
	addOwn(reseller.FallbackOrigin)
	for _, domain := range own {
		if adtyHostUnder(host, domain) {
			return true, nil
		}
	}
	if model.DB != nil {
		hasSiteTable, err := model.AdtyTableExists(model.DB, &model.AdtySite{})
		if err != nil {
			return true, err
		}
		if hasSiteTable {
			if AdtyIsCustomDomainHost(host) || AdtyIsApiOnlyHost(host) || AdtySiteForHost(host) != nil {
				return true, nil
			}
			if sub, root, ok := strings.Cut(host, "."); ok && sub != "" && root != "" {
				var count int64
				if err := model.DB.Model(&model.AdtySite{}).
					Where("LOWER(subdomain) = ? AND LOWER(root_domain) = ?", sub, root).
					Count(&count).Error; err != nil {
					return true, err
				}
				if count > 0 {
					return true, nil
				}
			}
		}
		hasDomainTable, err := model.AdtyTableExists(model.DB, &model.AdtySiteDomain{})
		if err != nil {
			return true, err
		}
		if hasDomainTable {
			var count int64
			if err := model.DB.Model(&model.AdtySiteDomain{}).
				Where("LOWER(hostname) = ?", host).
				Count(&count).Error; err != nil {
				return true, err
			}
			if count > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

func adtyTranslationTimeout(seconds int) time.Duration {
	if seconds <= 0 || seconds > maxTimeoutSeconds {
		return adtyTranslationDefaultTimeout
	}
	return time.Duration(seconds) * time.Second
}

func adtyTranslationPayload(protocol, modelName, text string) (any, error) {
	if adtyTextHasOutboundSecret(text) {
		return nil, ErrAdtyTranslationInvalid
	}
	systemPrompt, err := buildAdtyTranslationSystemPrompt(text)
	if err != nil {
		return nil, err
	}
	if adtyTextHasOutboundSecret(systemPrompt) {
		return nil, ErrAdtyTranslationInvalid
	}
	switch protocol {
	case adtyTranslationProtocolAnthropic:
		return map[string]any{
			"model":      modelName,
			"max_tokens": adtyTranslationMaxOutputTokens,
			"system":     systemPrompt,
			"messages":   []map[string]string{{"role": "user", "content": text}},
		}, nil
	case adtyTranslationProtocolOpenAI:
		return map[string]any{
			"model":      modelName,
			"max_tokens": adtyTranslationMaxOutputTokens,
			"stream":     false,
			"messages": []map[string]string{
				{"role": "system", "content": systemPrompt},
				{"role": "user", "content": text},
			},
		}, nil
	}
	return nil, ErrAdtyTranslationInvalid
}

func adtyTranslationReply(protocol string, raw []byte) (string, error) {
	var english string
	if protocol == adtyTranslationProtocolAnthropic {
		var decoded struct {
			StopReason string `json:"stop_reason"`
			Content    []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := common.Unmarshal(raw, &decoded); err != nil {
			return "", errAdtyTranslationNoReply
		}
		if strings.EqualFold(strings.TrimSpace(decoded.StopReason), "max_tokens") {
			return "", common.NewMessage("Translation output was truncated")
		}
		for _, part := range decoded.Content {
			if part.Type == "text" {
				english = part.Text
				break
			}
		}
	} else {
		var decoded struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := common.Unmarshal(raw, &decoded); err != nil {
			return "", errAdtyTranslationNoReply
		}
		if len(decoded.Choices) > 0 {
			if strings.EqualFold(strings.TrimSpace(decoded.Choices[0].FinishReason), "length") {
				return "", common.NewMessage("Translation output was truncated")
			}
			english = decoded.Choices[0].Message.Content
		}
	}
	english = strings.TrimSpace(english)
	if english == "" {
		return "", errAdtyTranslationNoReply
	}
	return english, nil
}
