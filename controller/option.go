package controller

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var optionUpdateCrossKeyMu sync.Mutex

func init() {
	adty_setting.SetAuthoritativeEpayTimeoutReader(readAuthoritativeEpayTimeouts)
}

func readAuthoritativeEpayTimeouts() (map[string]string, error) {
	if model.DB == nil {
		return nil, common.NewMessage("Operation failed")
	}
	hasOptionTable, err := model.AdtyTableExists(model.DB, &model.Option{})
	if err != nil {
		return nil, err
	}
	if !hasOptionTable {
		return nil, common.NewMessage("Operation failed")
	}
	var rows []model.Option
	if err := model.DB.Where(map[string]any{"key": []string{
		adty_setting.EpaySettingKeyChannelTimeout,
		adty_setting.EpaySettingKeyTotalTimeout,
	}}).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.Key] = r.Value
	}
	return out, nil
}

func isSensitiveOptionKey(k string) bool {
	trimmed := strings.TrimSpace(k)
	// TurnstileSiteKey is a public client key served unauthenticated by /api/status.
	if trimmed == "TurnstileSiteKey" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, "aliyun_access_key_id") {
		return true
	}
	return lower == "key" || lower == "authorization" || strings.HasSuffix(trimmed, "Token") ||
		strings.HasSuffix(trimmed, "Secret") ||
		strings.HasSuffix(trimmed, "Key") ||
		strings.HasSuffix(trimmed, "Password") ||
		strings.HasSuffix(lower, "token") ||
		strings.HasSuffix(lower, "secret") ||
		strings.HasSuffix(lower, "api_key") ||
		strings.HasSuffix(lower, "apikey") ||
		strings.HasSuffix(lower, "private_key") ||
		strings.HasSuffix(lower, "client_secret") ||
		strings.HasSuffix(lower, "password") ||
		strings.HasSuffix(lower, "passwd")
}

func formatOptionAuditValue(key, raw string) any {
	if !isSensitiveOptionKey(key) {
		var value any
		if common.Unmarshal([]byte(raw), &value) == nil {
			return redactOptionAuditJSON(value)
		}
		return raw
	}
	configured := strings.TrimSpace(raw) != ""
	masked := "unset"
	status := "empty"
	if configured {
		masked = "***"
		status = "configured"
	}
	return map[string]any{
		"configured": configured,
		"redacted":   true,
		"status":     status,
		"masked":     masked,
	}
}

func redactOptionAuditJSON(value any) any {
	switch object := value.(type) {
	case map[string]any:
		for key, field := range object {
			if isSensitiveOptionKey(key) {
				object[key] = map[string]any{"redacted": true, "configured": field != nil && fmt.Sprint(field) != ""}
			} else {
				object[key] = redactOptionAuditJSON(field)
			}
		}
	case []any:
		for index, field := range object {
			object[index] = redactOptionAuditJSON(field)
		}
	}
	return value
}

func buildOptionAuditParams(key, beforeRaw, afterRaw string) map[string]any {
	beforeVal := formatOptionAuditValue(key, beforeRaw)
	afterVal := formatOptionAuditValue(key, afterRaw)
	if isSensitiveOptionKey(key) {
		return map[string]any{
			"key":        key,
			"sensitive":  true,
			"configured": strings.TrimSpace(afterRaw) != "",
			"changed":    beforeRaw != afterRaw,
			"before":     beforeVal,
			"after":      afterVal,
		}
	}
	return map[string]any{
		"key":    key,
		"before": beforeVal,
		"after":  afterVal,
	}
}

func readOptionFallbackFromMap(key string) string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	if common.OptionMap == nil {
		return ""
	}
	return common.OptionMap[key]
}

func readCurrentOptionRow(db *gorm.DB, key string) (string, bool) {
	if db != nil {
		if hasOptionTable, tblErr := model.AdtyTableExists(db, &model.Option{}); tblErr == nil && hasOptionTable {
			var row model.Option
			lookup := db.Where(&model.Option{Key: key}).Limit(1).Find(&row)
			if lookup.Error == nil && lookup.RowsAffected > 0 {
				return row.Value, true
			}
		}
	}
	return "", false
}

func isBEpusdtCurrentlyEnabled() bool {
	if raw, ok := readCurrentOptionRow(model.DB, setting.BEpusdtOptionKeyEnabled); ok {
		return strings.EqualFold(strings.TrimSpace(raw), "true")
	}
	return setting.GetBEpusdtSetting().Enabled
}

func effectiveBEpusdtConfigForValidation() (baseURL string, hasSecret bool, tradeTypes []string) {
	cfg := setting.GetBEpusdtSetting()
	baseURL = cfg.BaseURL
	if raw, ok := readCurrentOptionRow(model.DB, setting.BEpusdtOptionKeyBaseURL); ok {
		baseURL = raw
	} else if strings.TrimSpace(baseURL) == "" {
		baseURL = readOptionFallbackFromMap(setting.BEpusdtOptionKeyBaseURL)
	}
	if raw, ok := readCurrentOptionRow(model.DB, setting.BEpusdtOptionKeySecret); ok {
		hasSecret = strings.TrimSpace(raw) != ""
	} else {
		hasSecret = strings.TrimSpace(cfg.Secret) != "" || strings.TrimSpace(readOptionFallbackFromMap(setting.BEpusdtOptionKeySecret)) != ""
	}
	tradeTypes = cfg.TradeTypes
	if raw, ok := readCurrentOptionRow(model.DB, setting.BEpusdtOptionKeyTradeTypes); ok {
		var parsed []string
		if err := common.UnmarshalJsonStr(raw, &parsed); err == nil {
			tradeTypes = parsed
		} else {
			tradeTypes = nil
		}
	}
	return baseURL, hasSecret, tradeTypes
}

func isRetiredOptionKey(k string) bool {
	switch k {
	case "ModelRatio",
		"ModelPrice",
		"CacheRatio",
		"CreateCacheRatio",
		"CompletionRatio",
		"ImageRatio",
		"AudioRatio",
		"AudioCompletionRatio",
		"payment_setting.amount_discount",
		"adty_topup_setting.bonus_rates",
		"adty_legal_setting.refund_policy",
		"adty_site_setting.refund_policy_enabled",
		"adty_topup_setting.site_method_auth",
		"adty_reseller_setting.max_site_bonus_extra",
		"adty_reseller_setting.invite_code_enabled",
		"adty_reseller_setting.sender_domain_enabled",
		"TopupGroupRatio",
		"GroupGroupRatio",
		"group_ratio_setting.group_group_ratio",
		"GroupModelAllow",
		"group_ratio_setting.group_special_usable_group",
		"AutoGroups",
		"MaxTokenAutoGroups",
		"DefaultUseAutoGroup",
		"ModelRequestRateLimitEnabled",
		"ModelRequestRateLimitCount",
		"ModelRequestRateLimitDurationMinutes",
		"ModelRequestRateLimitSuccessCount",
		"ModelRequestRateLimitGroup",
		"console_setting.uptime_kuma_base_url",
		"console_setting.api_info",
		"console_setting.api_info_enabled",
		"Chats":
		return true
	}
	return strings.HasPrefix(k, "perf_metrics_setting.") ||
		strings.HasPrefix(k, "adty_limit_setting.") ||
		strings.HasPrefix(k, "passkey.") ||
		strings.HasPrefix(k, "adty_legal_setting.site_agreement") ||
		strings.HasPrefix(k, "adty_legal_setting.site_customer_terms") ||
		strings.HasPrefix(k, "adty_reseller_setting.cost_factor") ||
		strings.HasPrefix(k, "adty_reseller_setting.pending_cost_factor") ||
		strings.HasPrefix(k, "adty_reseller_setting.min_cost_factor") ||
		strings.HasPrefix(k, "adty_reseller_setting.pending_min_cost_factor") ||
		strings.HasPrefix(k, "adty_reseller_setting.trial_grant_")
}

// The version identifies the exact document read by the editor, including
// changes made by group creation/deletion outside the option endpoint.
func groupRatioVersion(raw string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
}

func currentGroupRatioDocument() string {
	if raw, ok := readCurrentOptionRow(model.DB, "GroupRatio"); ok {
		return raw
	}
	return ratio_setting.GroupRatio2JSONString()
}

var errSiteChatConflict = common.NewMessage("Live chat settings changed. Review the latest settings and try again.")

func siteChatVersion(fields map[string]string) string {
	// The JSON object has only strings, with deterministic key ordering.
	raw, _ := common.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func GetOptions(c *gin.Context) {
	var options []*model.Option
	ratio := currentGroupRatioDocument()
	chat, err := model.ReadSiteChatOptions()
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}
	for field, value := range chat {
		options = append(options, &model.Option{Key: "adty_site_setting." + field, Value: value})
	}
	options = append(options, &model.Option{Key: "SiteChatVersion", Value: siteChatVersion(chat)})
	common.OptionMapRWMutex.RLock()
	for k, v := range common.OptionMap {
		if k == "GroupRatio" || k == "GroupRatioVersion" || k == "SiteChatVersion" || k == model.SiteChatOptionKey {
			continue
		}
		if field, ok := strings.CutPrefix(k, "adty_site_setting."); ok {
			if _, isChat := chat[field]; isChat {
				continue
			}
		}
		if strings.HasPrefix(k, "model_deployment.") || k == "theme.frontend" || k == "billing_setting.billing_mode" || k == "billing_setting.billing_expr" || k == "ResendKeyConfigured" || k == "TurnstileSecretConfigured" || k == "BEpusdtSecretConfigured" || isRetiredOptionKey(k) || model.IsInternalSystemOptionKey(k) {
			continue
		}
		value := common.Interface2String(v)
		if isSensitiveOptionKey(k) {
			continue
		}
		options = append(options, &model.Option{
			Key:   k,
			Value: value,
		})
	}
	options = append(options, &model.Option{
		Key: "ResendKeyConfigured", Value: strconv.FormatBool(strings.TrimSpace(common.OptionMap["ResendApiKey"]) != ""),
	}, &model.Option{
		Key: "TurnstileSecretConfigured", Value: strconv.FormatBool(strings.TrimSpace(common.OptionMap["TurnstileSecretKey"]) != ""),
	}, &model.Option{
		Key: "BEpusdtSecretConfigured", Value: strconv.FormatBool(strings.TrimSpace(common.OptionMap[setting.BEpusdtOptionKeySecret]) != ""),
	})
	common.OptionMapRWMutex.RUnlock()
	options = append(options, &model.Option{Key: "GroupRatio", Value: ratio},
		&model.Option{Key: "GroupRatioVersion", Value: groupRatioVersion(ratio)})
	// Display the same effective expressions used by pricing and settlement,
	// including built-in defaults absent from persisted administrator options.
	for key, values := range map[string]map[string]string{
		"billing_setting.billing_mode": billing_setting.GetBillingModeCopy(),
		"billing_setting.billing_expr": billing_setting.GetBillingExprCopy(),
	} {
		encoded, err := common.Marshal(values)
		if err != nil {
			common.SysError(common.LogText("failed to marshal billing option %s: %s", key, err.Error()))
			common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Failed to serialize system options"))
			return
		}
		options = append(options, &model.Option{Key: key, Value: string(encoded)})
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    options,
	})
}

type OptionUpdateRequest struct {
	Key             string `json:"key"`
	Value           any    `json:"value"`
	ExpectedVersion string `json:"expected_version"`
}

func UpdateOption(c *gin.Context) {
	var option OptionUpdateRequest
	err := common.DecodeJson(c.Request.Body, &option)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	_, stringValue := option.Value.(string)
	if option.Value == nil || (option.Key == model.SiteChatOptionKey && !stringValue) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	switch v := option.Value.(type) {
	case bool:
		option.Value = common.Interface2String(v)
	case float64:
		option.Value = common.Interface2String(v)
	case int:
		option.Value = common.Interface2String(v)
	default:
		option.Value = fmt.Sprintf("%v", v)
	}
	switch option.Key {
	// Deleted with invite rewards, redemption codes and subscriptions
	// (docs/adty/deleted-features.md); nothing reads them any more.
	case "QuotaForInviter", "QuotaForInvitee", "TopUpLink", "WaffoSubscriptionReturnUrl",
		// Telegram 只是通知通道（约定 I）；OAuth 登录链已退役，开关和客户端凭据
		// 都不再接受写入，历史明文凭据由 model.InitOptionMap 清理。
		"TelegramOAuthEnabled", "telegram.client_id", "telegram.client_secret",
		// group_ratio_setting.group_ratio / group_group_ratio are internal aliases of
		// GroupRatio / GroupGroupRatio and must not bypass ADTY group option guards (R10-010).
		"group_ratio_setting.group_ratio", "group_ratio_setting.group_group_ratio",
		// Dedicated validated endpoints own business timezone and task plugin registry options.
		"adty.business_timezone",
		setting.TaskPluginMarketplaceSourcesKey,
		setting.TaskPluginDisabledFactoryKeysKey:
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	case "PasswordLoginEnabled":
		if strings.TrimSpace(option.Value.(string)) != "true" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Password login cannot be disabled because no alternative sign-in method is configured"))
			return
		}
	case "adty_topup_setting.bonus_rates", "payment_setting.amount_discount":
		common.ApiError(c, service.ErrAdtyAmountTierRetired)
		return
	case adty_setting.TopupSettingKeyMethodBonus,
		adty_setting.TopupSettingKeySiteMethodBonus,
		adty_setting.TopupSettingKeySiteBonusMarginFill:
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Bonus method settings can only be updated via the dedicated bonus methods API"))
		return
	case adty_setting.EpaySettingKeyChannelTimeout, adty_setting.EpaySettingKeyTotalTimeout:
		// Cross-key validation runs below after locking both SQL rows.
	default:
		if isRetiredOptionKey(option.Key) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		// Model pricing and request policy options are owned by dedicated session-only
		// Root 2FA Step-Up endpoints (PATCH /api/option/model_pricing, POST /api/option/rest_model_ratio,
		// PATCH /api/option/request_policy) and must never be bypassed via generic PUT /api/option/ (R5-P0-02).
		if model.IsModelPricingOption(option.Key) || model.IsRequestPolicyOption(option.Key) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		if strings.HasPrefix(option.Key, "adty_legal_setting.site_agreement") ||
			strings.HasPrefix(option.Key, "adty_legal_setting.site_customer_terms") {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
		if strings.HasPrefix(option.Key, "model_deployment.") {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		// 二开：分站设置只能走分站管理的设置接口，那里会校验金额参数和依赖项（P11）
		if strings.HasPrefix(option.Key, adty_setting.ResellerSettingModule+".") {
			common.ApiErrorT(c, "Reseller settings can only be changed on the reseller settings page")
			return
		}
		if strings.HasPrefix(option.Key, adty_setting.ReferralKeyPrefix) {
			common.ApiErrorT(c, "Referral settings can only be changed on the referral settings page")
			return
		}
		if strings.HasPrefix(option.Key, "adty_marketing_setting.") ||
			strings.HasPrefix(option.Key, "adty_site_referral.") ||
			strings.HasPrefix(option.Key, "adty_site_invite_withdraw.") ||
			strings.HasPrefix(option.Key, "adty_site_withdraw.") {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return
		}
	}
	const maxOptionValueBytes = 2 << 20 // 2 MiB upper bound against option bloat
	if !model.IsAllowedWritableOptionKey(option.Key) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if service.IsSecurityBoundaryOptionKey(option.Key) {
		if middleware.RequireSecurityProof(c, service.OptionSecurityUpdateOperation(option.Key)) == nil {
			return
		}
	}
	if len(option.Value.(string)) > maxOptionValueBytes {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Option value exceeds maximum allowed size"))
		return
	}
	if option.Key == "TurnstileSiteKey" || option.Key == "SMTPPort" {
		option.Value = strings.TrimSpace(option.Value.(string))
	}
	if option.Key == "TaskPublicAddress" && option.Value.(string) != "" {
		if err := service.ValidateTaskPublicAddressURL(option.Value.(string)); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	// 二开：分组类配置里的 ID 必须在分组表里，GroupRatio 不能漏掉还在的分组（任务 2.2）
	if err := service.ValidateAdtyGroupOption(option.Key, option.Value.(string)); err != nil {
		// A group created or deleted during editing also invalidates the draft.
		// Successful writes still compare versions under the SQL row lock.
		if option.Key == "GroupRatio" && option.ExpectedVersion != groupRatioVersion(currentGroupRatioDocument()) {
			common.ApiErrorStatus(c, http.StatusConflict, service.ErrAdtySitePricingConflict)
			return
		}
		common.ApiError(c, err)
		return
	}
	switch option.Key {
	case "EmailDomainRestrictionEnabled", "EmailDomainWhitelist",
		"TurnstileCheckEnabled", "TurnstileSiteKey", "TurnstileSecretKey":
		// Cross-key validation runs below under optionUpdateCrossKeyMu.
	case "theme.frontend":
		if option.Value != "default" {
			common.ApiErrorT(c, "The Classic frontend has been removed. The theme can only be set to default")
			return
		}
	case "GroupRatio":
		if option.ExpectedVersion == "" {
			common.ApiErrorStatus(c, http.StatusConflict, service.ErrAdtySitePricingConflict)
			return
		}
		err = ratio_setting.CheckGroupRatio(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "gemini.safety_settings":
		err = model_setting.ValidateGeminiSafetySettings(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "claude.default_max_tokens":
		err = model_setting.ValidateClaudeDefaultMaxTokens(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case operation_setting.ToolPriceOptionKey:
		err = operation_setting.ValidateToolPricesJSON(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticDisableStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "AutomaticRetryStatusCodes":
		_, err = operation_setting.ParseHTTPStatusCodeRanges(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "billing_setting.billing_expr":
		expressions := make(map[string]string)
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil {
			common.ApiErrorT(c, "Billing expressions must be a JSON object mapping models to expressions: {{error}}", map[string]any{"error": err.Error()})
			return
		}
		models := make([]string, 0, len(expressions))
		for modelName := range expressions {
			models = append(models, modelName)
		}
		sort.Strings(models)
		storedVariants := billing_setting.GetPluginBillingExprCopy()
		for _, modelName := range models {
			variants := make(map[string]any)
			for key, expression := range storedVariants {
				if plugin, name, ok := billing_setting.SplitPluginBillingExprKey(key); ok && name == modelName {
					variants[plugin] = expression
				}
			}
			err = model.ValidateModelPricing(modelName, model.PricingValues{
				"billing_setting.billing_expr":          expressions[modelName],
				billing_setting.PluginBillingExprOption: variants,
			})
			if err != nil {
				common.ApiErrorT(c, "Invalid billing expression for model {{model}}: {{error}}", map[string]any{"model": modelName, "error": err.Error()})
				return
			}
		}
	case billing_setting.PluginBillingExprOption:
		var expressions map[string]string
		if err = common.UnmarshalJsonStr(option.Value.(string), &expressions); err != nil || expressions == nil {
			common.ApiErrorT(c, "Plugin billing expressions must be a JSON object")
			return
		}
		for key, expression := range expressions {
			plugin, name, valid := billing_setting.SplitPluginBillingExprKey(key)
			if !valid {
				common.ApiErrorT(c, "Invalid plugin billing expression key: {{key}}", map[string]any{"key": key})
				return
			}
			if err = model.ValidateModelPricing(name, model.PricingValues{
				billing_setting.PluginBillingExprOption: map[string]any{plugin: expression},
			}); err != nil {
				common.ApiError(c, err)
				return
			}
		}
	case "console_setting.announcements":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "Announcements")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.faq":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "FAQ")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "adty_site_setting.wallet_notice":
		trimmed := strings.TrimSpace(option.Value.(string))
		if utf8.RuneCountInString(trimmed) > 2000 {
			common.ApiError(c, common.NewMessage("Wallet notice must be at most 2000 characters"))
			return
		}
		option.Value = trimmed
	case "adty_site_setting.voucher_purchase_url":
		rawURL := strings.TrimSpace(option.Value.(string))
		if rawURL != "" {
			parsed, parseErr := url.Parse(rawURL)
			if parseErr != nil || strings.ContainsAny(rawURL, " \t\r\n") ||
				(parsed.Scheme != "http" && parsed.Scheme != "https") ||
				strings.TrimSpace(parsed.Host) == "" || len(rawURL) > 500 {
				common.ApiError(c, common.NewMessage("Voucher purchase link must be a valid http:// or https:// URL"))
				return
			}
		}
		option.Value = rawURL
	case "Logo":
		rawLogo := strings.TrimSpace(option.Value.(string))
		if rawLogo != "" {
			if len(rawLogo) > 500 || strings.ContainsAny(rawLogo, " \t\r\n\x00") {
				common.ApiError(c, common.NewMessage("Logo URL must be a valid http://, https://, or root-relative / path"))
				return
			}
			if strings.HasPrefix(rawLogo, "/") {
				if strings.HasPrefix(rawLogo, "//") || strings.Contains(rawLogo, "\\") {
					common.ApiError(c, common.NewMessage("Logo URL must be a valid http://, https://, or root-relative / path"))
					return
				}
			} else {
				parsed, parseErr := url.Parse(rawLogo)
				if parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || strings.TrimSpace(parsed.Host) == "" {
					common.ApiError(c, common.NewMessage("Logo URL must be a valid http://, https://, or root-relative / path"))
					return
				}
			}
		}
		option.Value = rawLogo
	case "BEpusdtSecretConfigured":
		common.ApiErrorT(c, "BEpusdt secret configuration status is read-only")
		return
	case adty_setting.TopupSettingKeyUSDTOrderMinutes:
		normalized, valErr := adty_setting.ValidateUSDTOrderMinutes(option.Value.(string))
		if valErr != nil {
			common.ApiError(c, valErr)
			return
		}
		option.Value = normalized
	case adty_setting.TopupSettingKeyEpayOrderMinutes:
		normalized, valErr := adty_setting.ValidateEpayOrderMinutes(option.Value.(string))
		if valErr != nil {
			common.ApiError(c, valErr)
			return
		}
		option.Value = normalized
	case adty_setting.TopupSettingKeyMaxBonusPendingOrders:
		normalized, valErr := adty_setting.ValidateMaxBonusPendingOrders(option.Value.(string))
		if valErr != nil {
			common.ApiError(c, valErr)
			return
		}
		option.Value = normalized
	case setting.BEpusdtOptionKeyBaseURL:
		normalized, valErr := setting.ValidateBEpusdtBaseURL(option.Value.(string))
		if valErr != nil {
			common.ApiError(c, valErr)
			return
		}
		option.Value = normalized
	case setting.BEpusdtOptionKeyTradeTypes:
		normalized, valErr := setting.ValidateBEpusdtTradeTypes(option.Value.(string))
		if valErr != nil {
			common.ApiError(c, valErr)
			return
		}
		option.Value = normalized
	case setting.BEpusdtOptionKeySecret:
		option.Value = strings.TrimSpace(option.Value.(string))
	case "HomePageContent":
		if valErr := service.ValidateAdtyHomePageContent(option.Value.(string)); valErr != nil {
			common.ApiError(c, valErr)
			return
		}
	case "console_setting.uptime_kuma_groups":
		err = console_setting.ValidateConsoleSettings(option.Value.(string), "UptimeKumaGroups")
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.model_probe_interval_minutes":
		err = console_setting.ValidateModelProbeIntervalMinutes(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.image_probe_interval_minutes":
		err = console_setting.ValidateImageProbeIntervalMinutes(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	case "console_setting.model_probe_timeout_seconds":
		err = console_setting.ValidateModelProbeTimeoutSeconds(option.Value.(string))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	valueStr := option.Value.(string)
	if err := adty_setting.ValidateEpaySettingOption(option.Key, valueStr); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	if err := performance_setting.ValidatePerformanceSettingOption(option.Key, valueStr); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	var auditEvent model.AuditLog
	var chatVersion string
	if option.Key == model.SiteChatOptionKey || option.Key == "adty_site_setting.tawk_property_id" || option.Key == "adty_site_setting.tawk_widget_id" {
		auditEvent, chatVersion, err = updateSiteChatOption(c, option.Key, valueStr, option.ExpectedVersion)
	} else if adty_setting.IsEpayTimeoutKey(option.Key) {
		var channelSec, totalSec int
		var values map[string]string
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			defaultCh := adty_setting.DefaultEpayChannelTimeoutSeconds
			defaultTot := adty_setting.DefaultEpayTotalTimeoutSeconds
			for _, seed := range []model.Option{
				{Key: adty_setting.EpaySettingKeyChannelTimeout, Value: strconv.Itoa(defaultCh)},
				{Key: adty_setting.EpaySettingKeyTotalTimeout, Value: strconv.Itoa(defaultTot)},
			} {
				if seedErr := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).Create(&seed).Error; seedErr != nil {
					return seedErr
				}
			}
			lockedChannel, lockErr := model.LockOptionValueTx(tx, adty_setting.EpaySettingKeyChannelTimeout)
			if lockErr != nil {
				return lockErr
			}
			lockedTotal, lockErr := model.LockOptionValueTx(tx, adty_setting.EpaySettingKeyTotalTimeout)
			if lockErr != nil {
				return lockErr
			}
			currentLocked := map[string]string{
				adty_setting.EpaySettingKeyChannelTimeout: lockedChannel,
				adty_setting.EpaySettingKeyTotalTimeout:   lockedTotal,
			}
			var valErr error
			channelSec, totalSec, valErr = adty_setting.ValidateEpayTimeoutWithCurrent(option.Key, valueStr, currentLocked)
			if valErr != nil {
				return valErr
			}
			beforeRaw := currentLocked[option.Key]
			auditBefore := formatOptionAuditValue(option.Key, beforeRaw)
			auditAfter := formatOptionAuditValue(option.Key, valueStr)
			auditParams := buildOptionAuditParams(option.Key, beforeRaw, valueStr)
			auditEvent = prepareManageAuditChange(c, c.GetInt("id"), "option.update", auditParams, auditBefore, auditAfter, "", "")
			values = map[string]string{
				adty_setting.EpaySettingKeyChannelTimeout: strconv.Itoa(channelSec),
				adty_setting.EpaySettingKeyTotalTimeout:   strconv.Itoa(totalSec),
			}
			if saveErr := model.SaveOptionsTx(tx, values); saveErr != nil {
				return saveErr
			}
			return model.AppendAuditIntentTx(tx, auditEvent)
		})
		if err == nil {
			err = model.ApplyOptionValues(values)
		}
	} else {
		optionUpdateCrossKeyMu.Lock()
		defer optionUpdateCrossKeyMu.Unlock()
		switch option.Key {
		case "EmailDomainRestrictionEnabled":
			common.OptionMapRWMutex.RLock()
			hasWhitelist := len(common.EmailDomainWhitelist) > 0
			common.OptionMapRWMutex.RUnlock()
			if valueStr == "true" && !hasWhitelist {
				common.ApiErrorT(c, "Cannot enable the email domain restriction. Enter the allowed email domains first.")
				return
			}
		case "EmailDomainWhitelist":
			parsed := model.ParseEmailDomainWhitelist(valueStr)
			valueStr = strings.Join(parsed, ",")
			common.OptionMapRWMutex.RLock()
			restrictionEnabled := common.EmailDomainRestrictionEnabled
			common.OptionMapRWMutex.RUnlock()
			if restrictionEnabled && len(parsed) == 0 {
				common.ApiErrorT(c, "Cannot clear the email domain whitelist while email domain restriction is enabled.")
				return
			}
		case "TurnstileCheckEnabled":
			common.OptionMapRWMutex.RLock()
			hasSiteKey := strings.TrimSpace(common.TurnstileSiteKey) != ""
			hasSecretKey := strings.TrimSpace(common.TurnstileSecretKey) != ""
			common.OptionMapRWMutex.RUnlock()
			if valueStr == "true" && (!hasSiteKey || !hasSecretKey) {
				common.ApiErrorT(c, "Cannot enable Turnstile verification. Enter the Turnstile settings first.")
				return
			}
		case "TurnstileSiteKey", "TurnstileSecretKey":
			common.OptionMapRWMutex.RLock()
			turnstileEnabled := common.TurnstileCheckEnabled
			common.OptionMapRWMutex.RUnlock()
			if turnstileEnabled && strings.TrimSpace(valueStr) == "" {
				common.ApiErrorT(c, "Cannot clear Turnstile settings while Turnstile verification is enabled.")
				return
			}
		case setting.BEpusdtOptionKeyEnabled:
			if strings.EqualFold(strings.TrimSpace(valueStr), "true") {
				baseURL, hasSecret, tradeTypes := effectiveBEpusdtConfigForValidation()
				validatedURL, urlErr := setting.ValidateBEpusdtBaseURL(baseURL)
				if urlErr != nil || validatedURL == "" || !hasSecret || !setting.BEpusdtHasValidTradeType(tradeTypes) {
					common.ApiErrorT(c, "Cannot enable USDT payments. Configure a valid gateway URL, API secret, and at least one supported chain first.")
					return
				}
			}
		case setting.BEpusdtOptionKeyBaseURL:
			if isBEpusdtCurrentlyEnabled() && strings.TrimSpace(valueStr) == "" {
				common.ApiErrorT(c, "Cannot clear the BEpusdt gateway URL while USDT payments are enabled.")
				return
			}
		case setting.BEpusdtOptionKeySecret:
			if isBEpusdtCurrentlyEnabled() && strings.TrimSpace(valueStr) == "" {
				common.ApiErrorT(c, "Cannot clear the BEpusdt API secret while USDT payments are enabled.")
				return
			}
		case setting.BEpusdtOptionKeyTradeTypes:
			if isBEpusdtCurrentlyEnabled() {
				var parsed []string
				if err := common.UnmarshalJsonStr(valueStr, &parsed); err != nil || !setting.BEpusdtHasValidTradeType(parsed) {
					common.ApiErrorT(c, "At least one supported USDT chain must remain enabled while USDT payments are enabled.")
					return
				}
			}
		}
		err = model.UpdateOptionWithAudit(option.Key, valueStr, auditEvent, func(tx *gorm.DB, beforeRaw string) (model.AuditLog, error) {
			if option.Key == "ServerAddress" || option.Key == "adty_site_setting.api_base_url" {
				if err := service.ValidateAdtyMainAddressTx(tx, option.Key, valueStr); err != nil {
					return model.AuditLog{}, err
				}
			}
			if option.Key == "GroupRatio" && option.ExpectedVersion != groupRatioVersion(beforeRaw) {
				return model.AuditLog{}, service.ErrAdtySitePricingConflict
			}
			auditBefore := formatOptionAuditValue(option.Key, beforeRaw)
			auditAfter := formatOptionAuditValue(option.Key, valueStr)
			auditParams := buildOptionAuditParams(option.Key, beforeRaw, valueStr)
			auditEvent = prepareManageAuditChange(c, c.GetInt("id"), "option.update", auditParams, auditBefore, auditAfter, "", "")
			return auditEvent, nil
		})
	}
	if errors.Is(err, service.ErrAdtySitePricingConflict) || errors.Is(err, errSiteChatConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, err)
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if option.Key == "ServerAddress" || option.Key == "adty_site_setting.api_base_url" {
		service.InvalidateAdtySiteCache()
	}
	switch option.Key {
	case "console_setting.uptime_kuma_enabled",
		"console_setting.uptime_kuma_groups",
		"console_setting.model_probe_interval_minutes",
		"console_setting.image_probe_interval_minutes",
		"console_setting.model_probe_timeout_seconds":
		InvalidateUptimeStatusCache()
	}
	deliverCommittedAudits(c, []model.AuditLog{auditEvent})
	response := gin.H{"success": true, "message": ""}
	if option.Key == "GroupRatio" {
		response["version"] = groupRatioVersion(valueStr)
	} else if option.Key == model.SiteChatOptionKey {
		response["version"] = chatVersion
	}
	c.JSON(http.StatusOK, response)
}

// The virtual key accepts a complete replacement. Old Tawk clients still submit
// one ID at a time, validated against the provider locked in the same transaction.
func updateSiteChatOption(c *gin.Context, key, raw, expectedVersion string) (model.AuditLog, string, error) {
	var event model.AuditLog
	field := strings.TrimPrefix(key, "adty_site_setting.")
	changes := make(map[string]string)
	if key == model.SiteChatOptionKey {
		var input map[string]*string
		fields := []string{"chat_provider", "salesmartly_project", "tawk_property_id", "tawk_widget_id"}
		data := []byte(raw)
		if common.ValidateJSONNoDuplicateOrFoldedKeys(data, nil) != nil || common.Unmarshal(data, &input) != nil || len(input) != len(fields) {
			return event, "", common.NewMessage("Invalid parameters")
		}
		for _, name := range fields {
			if input[name] == nil {
				return event, "", common.NewMessage("Invalid parameters")
			}
			changes[name] = *input[name]
		}
		if changes["chat_provider"] == "" {
			return event, "", common.NewMessage("Invalid value for {{key}}", map[string]any{"key": "chat_provider"})
		}
		changes["tawk_property_id"] = strings.TrimSpace(changes["tawk_property_id"])
		changes["tawk_widget_id"] = strings.TrimSpace(changes["tawk_widget_id"])
	} else {
		changes[field] = strings.TrimSpace(raw)
	}
	var version string
	err := model.UpdateSiteChatOptions(changes, func(tx *gorm.DB, before, after map[string]string) (model.AuditLog, error) {
		if key == model.SiteChatOptionKey {
			if expectedVersion != siteChatVersion(before) {
				return event, errSiteChatConflict
			}
			if err := service.ValidateAdtyChatConfig(after["chat_provider"], after["salesmartly_project"], after["tawk_property_id"], after["tawk_widget_id"]); err != nil {
				return event, err
			}
		} else {
			if before["chat_provider"] != "" || before["salesmartly_project"] != "" {
				return event, errSiteChatConflict
			}
			// The old form can repair only one ID per request.
			if err := service.ValidateAdtyTawkID(after[field]); err != nil {
				return event, err
			}
		}
		if after["chat_provider"] == "salesmartly" && (before["chat_provider"] != after["chat_provider"] || before["salesmartly_project"] != after["salesmartly_project"]) {
			if err := service.ValidateAdtyChatOriginTx(tx, c.Request.Host); err != nil {
				return event, err
			}
		}
		version = siteChatVersion(after)
		params := map[string]any{"key": key, "before": before, "after": after}
		if key != model.SiteChatOptionKey {
			params["before"], params["after"] = before[field], after[field]
		}
		event = prepareManageAuditChange(c, c.GetInt("id"), "option.update", params, params["before"], params["after"], "", "")
		return event, nil
	})
	return event, version, err
}
