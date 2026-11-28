package model

import (
	"context"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// quotaDisplayOptionMutex serializes display derivation, persistence and runtime
// publication with reloads in this process. Acquire it before ADTY group,
// request-policy and OptionMap locks; never acquire it from updateOptionMap.
var quotaDisplayOptionMutex sync.Mutex

func isQuotaDisplayOption(key string) bool {
	return key == "general_setting.quota_display_type" || key == "DisplayInCurrencyEnabled"
}

func expandQuotaDisplayOptions(values map[string]string) map[string]string {
	if legacy, ok := values["DisplayInCurrencyEnabled"]; ok {
		if _, explicit := values["general_setting.quota_display_type"]; !explicit {
			displayType := operation_setting.GetQuotaDisplayType()
			if legacy != "true" {
				displayType = operation_setting.QuotaDisplayTypeTokens
			} else if displayType == "" || displayType == operation_setting.QuotaDisplayTypeTokens {
				displayType = operation_setting.QuotaDisplayTypeUSD
			}
			values = maps.Clone(values)
			values["general_setting.quota_display_type"] = displayType
		}
	}
	if displayType, ok := values["general_setting.quota_display_type"]; ok {
		// Persist the legacy flag in the same transaction. Otherwise a stale false
		// row can override the display type during reload, depending on row order.
		// The explicit display type takes precedence over a conflicting legacy flag.
		values = maps.Clone(values)
		values["DisplayInCurrencyEnabled"] = strconv.FormatBool(displayType != operation_setting.QuotaDisplayTypeTokens)
	}
	return values
}

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

func AllOption() ([]*Option, error) {
	var options []*Option
	if err := DB.Order(commonKeyCol).Find(&options).Error; err != nil {
		return nil, err
	}
	var legacyPlaintext []*Option
	for _, option := range options {
		if !isAdtySecretOption(option.Key) {
			continue
		}
		if option.Value == "" || strings.HasPrefix(option.Value, "adty:secret:") {
			plain, err := decodeAdtyOptionSecret(option.Key, option.Value)
			if err != nil {
				return nil, err
			}
			option.Value = plain
			continue
		}
		legacyPlaintext = append(legacyPlaintext, option)
	}
	if len(legacyPlaintext) == 0 {
		return options, nil
	}
	// Deterministic key order keeps legacy plaintext secret upgrades safe across nodes.
	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, option := range legacyPlaintext {
			value, _, err := readAdtyOptionSecret(tx, option.Key)
			if err != nil {
				return err
			}
			option.Value = value
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return options, nil
}

const (
	optionsReloadRedisChannel = "adty:options:reload"
	retiredThemeOptionKey     = "Theme"
)

var (
	knownBaseOptionKeysMu sync.RWMutex
	knownBaseOptionKeys   = map[string]struct{}{}
	optionNodeID          = common.GetRandomString(16)
)

// internalSystemOptionKeys are DB-backed coordination/sentinel rows stored in
// the options table that must never be exposed or overwritten through generic
// option APIs (B1-P0-13).
var internalSystemOptionKeys = map[string]struct{}{
	"metadata_sync_lock":        {},
	"CompletionRatioMeta":       {},
	"ResendKeyConfigured":       {},
	"TurnstileSecretConfigured": {},
	"BEpusdtSecretConfigured":   {},
	"LegacyAccessTokenRetireAt": {},
	retiredThemeOptionKey:       {},
}

func IsInternalSystemOptionKey(key string) bool {
	if _, ok := internalSystemOptionKeys[key]; ok {
		return true
	}
	return strings.HasPrefix(key, "adty_migration_") ||
		strings.HasPrefix(key, "adty_schema_") ||
		strings.HasSuffix(key, "_lock")
}

// IsAllowedWritableOptionKey enforces a strict allowlist for generic option
// writes (PUT /api/option/), rejecting internal anchors and arbitrary keys.
func IsAllowedWritableOptionKey(key string) bool {
	if key == "" || len(key) > 128 || strings.TrimSpace(key) != key {
		return false
	}
	if IsInternalSystemOptionKey(key) || IsRetiredTelegramOAuthOptionKey(key) {
		return false
	}
	if key == operation_setting.ToolPriceOptionKey ||
		key == operation_setting.ChannelTestConcurrencyOptionKey ||
		key == operation_setting.LogMaxRangeDaysOptionKey ||
		key == AdtyGroupModelAllowOption ||
		key == "theme.frontend" ||
		key == "GroupGroupRatio" ||
		key == "TopupGroupRatio" ||
		key == "AutoGroups" ||
		key == "MaxTokenAutoGroups" ||
		key == "DefaultUseAutoGroup" {
		return true
	}
	knownBaseOptionKeysMu.RLock()
	_, inBase := knownBaseOptionKeys[key]
	knownBaseOptionKeysMu.RUnlock()
	if inBase {
		return true
	}
	if moduleName, fieldKey, ok := strings.Cut(key, "."); ok && moduleName != "" && fieldKey != "" {
		if config.GlobalConfig.HasField(moduleName, fieldKey) {
			return true
		}
	}
	// Fallback for tests that call UpdateOption without running InitOptionMap first.
	switch key {
	case "PasswordLoginEnabled", "PasswordRegisterEnabled", "EmailVerificationEnabled",
		"TurnstileCheckEnabled", "RegisterEnabled", "AutomaticDisableChannelEnabled",
		"AutomaticEnableChannelEnabled", "LogConsumeEnabled", "DisplayInCurrencyEnabled",
		"DisplayTokenStatEnabled", "DrawingEnabled", "TaskEnabled", "TaskPluginEnabled",
		"DataExportEnabled", "ChannelDisableThreshold", "EmailDomainRestrictionEnabled",
		"EmailAliasRestrictionEnabled", "EmailDomainWhitelist", "SMTPServer",
		"EmailProvider", "ResendApiKey", "ResendFrom", "SMTPFrom", "SMTPPort",
		"SMTPAccount", "SMTPToken", "SMTPSSLEnabled", "SMTPStartTLSEnabled",
		"SMTPInsecureSkipVerify", "SMTPForceAuthLogin", "Notice", "About",
		"HomePageContent", "Footer", "SystemName", "Logo", "ServerAddress",
		"TaskPublicAddress", "WorkerUrl", "WorkerValidKey",
		"WorkerAllowHttpImageRequestEnabled", "CustomCallbackAddress", "Price",
		"USDExchangeRate", "MinTopUp", "TurnstileSiteKey", "TurnstileSecretKey",
		"QuotaForNewUser", "QuotaRemindEnabled", "QuotaRemindThreshold",
		"PreConsumedQuota", "ModelRequestRateLimitCount",
		"ModelRequestRateLimitDurationMinutes", "ModelRequestRateLimitSuccessCount",
		"ModelRequestRateLimitGroup", "ModelRatio", "ModelPrice", "CacheRatio",
		"CreateCacheRatio", "GroupRatio", "UserUsableGroups", "CompletionRatio",
		"ImageRatio", "AudioRatio", "AudioCompletionRatio", "QuotaPerUnit",
		"RetryTimes", "DataExportInterval", "DataExportDefaultTime",
		"DefaultCollapseSidebar", "MjNotifyEnabled", "MjAccountFilterEnabled",
		"MjModeClearEnabled", "MjForwardUrlEnabled", "MjActionCheckSuccessEnabled",
		"CheckSensitiveEnabled", "DemoSiteEnabled", "SelfUseModeEnabled",
		"ModelRequestRateLimitEnabled", "CheckSensitiveOnPromptEnabled",
		"SensitiveWords", "AutomaticDisableKeywords", "AutomaticDisableStatusCodes",
		"AutomaticRetryStatusCodes", "ExposeRatioEnabled":
		return true
	}
	return false
}

func publishOptionsReload() {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := common.RDB.Publish(ctx, optionsReloadRedisChannel, optionNodeID).Err(); err != nil {
		common.SysError(common.LogText("failed to publish option reload event: %s", err.Error()))
	}
}

func InitOptionMap() {
	common.OptionMapRWMutex.Lock()
	common.OptionMap = make(map[string]string)

	// 添加原有的系统配置
	common.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(common.PasswordLoginEnabled)
	common.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(common.PasswordRegisterEnabled)
	common.OptionMap["EmailVerificationEnabled"] = strconv.FormatBool(common.EmailVerificationEnabled)
	common.OptionMap["TurnstileCheckEnabled"] = strconv.FormatBool(common.TurnstileCheckEnabled)
	common.OptionMap["RegisterEnabled"] = strconv.FormatBool(common.RegisterEnabled)
	common.OptionMap["AutomaticDisableChannelEnabled"] = strconv.FormatBool(common.AutomaticDisableChannelEnabled)
	common.OptionMap["AutomaticEnableChannelEnabled"] = strconv.FormatBool(common.AutomaticEnableChannelEnabled)
	common.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(common.LogConsumeEnabled)
	common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(common.DisplayInCurrencyEnabled)
	common.OptionMap["DisplayTokenStatEnabled"] = strconv.FormatBool(common.DisplayTokenStatEnabled)
	common.OptionMap["DrawingEnabled"] = strconv.FormatBool(common.DrawingEnabled)
	common.OptionMap["TaskEnabled"] = strconv.FormatBool(common.TaskEnabled)
	common.OptionMap["TaskPluginEnabled"] = strconv.FormatBool(constant.TaskPluginEnabled)
	if err := jsplugin.DefaultRegistry.SetEnabled(constant.TaskPluginEnabled); err != nil {
		common.SysError(common.LogText("failed to initialize task plugin registry enabled state: %s", err.Error()))
	}
	common.OptionMap[setting.TaskPluginMarketplaceSourcesKey] = setting.TaskPluginMarketplaceSources2JsonString()
	common.OptionMap[setting.TaskPluginDisabledFactoryKeysKey] = "[]"
	jsplugin.DefaultRegistry.SetDisabledFactoryKeys(nil)
	common.OptionMap["DataExportEnabled"] = strconv.FormatBool(common.DataExportEnabled)
	common.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(common.ChannelDisableThreshold, 'f', -1, 64)
	common.OptionMap["EmailDomainRestrictionEnabled"] = strconv.FormatBool(common.EmailDomainRestrictionEnabled)
	common.OptionMap["EmailAliasRestrictionEnabled"] = strconv.FormatBool(common.EmailAliasRestrictionEnabled)
	common.OptionMap["EmailDomainWhitelist"] = strings.Join(common.EmailDomainWhitelist, ",")
	common.OptionMap["SMTPServer"] = ""
	common.OptionMap["EmailProvider"] = "smtp"
	common.OptionMap["ResendApiKey"] = ""
	common.OptionMap["ResendFrom"] = ""
	common.OptionMap["SMTPFrom"] = ""
	common.OptionMap["SMTPPort"] = strconv.Itoa(common.SMTPPort)
	common.OptionMap["SMTPAccount"] = ""
	common.OptionMap["SMTPToken"] = ""
	common.OptionMap["SMTPSSLEnabled"] = strconv.FormatBool(common.SMTPSSLEnabled)
	common.OptionMap["SMTPStartTLSEnabled"] = strconv.FormatBool(common.SMTPStartTLSEnabled)
	common.OptionMap["SMTPInsecureSkipVerify"] = strconv.FormatBool(common.SMTPInsecureSkipVerify)
	common.OptionMap["SMTPForceAuthLogin"] = strconv.FormatBool(common.SMTPForceAuthLogin)
	common.OptionMap["Notice"] = ""
	common.OptionMap["About"] = ""
	common.OptionMap["HomePageContent"] = ""
	common.OptionMap["Footer"] = common.Footer
	common.OptionMap["SystemName"] = common.SystemName
	common.OptionMap["Logo"] = common.Logo
	common.OptionMap["ServerAddress"] = ""
	common.OptionMap["TaskPublicAddress"] = system_setting.TaskPublicAddress
	common.OptionMap["WorkerUrl"] = system_setting.WorkerUrl
	common.OptionMap["WorkerValidKey"] = system_setting.WorkerValidKey
	common.OptionMap["WorkerAllowHttpImageRequestEnabled"] = strconv.FormatBool(system_setting.WorkerAllowHttpImageRequestEnabled)
	common.OptionMap["CustomCallbackAddress"] = ""
	common.OptionMap["Price"] = strconv.FormatFloat(operation_setting.Price, 'f', -1, 64)
	common.OptionMap["USDExchangeRate"] = strconv.FormatFloat(operation_setting.USDExchangeRate, 'f', -1, 64)
	common.OptionMap["MinTopUp"] = strconv.Itoa(operation_setting.MinTopUp)
	common.OptionMap["TurnstileSiteKey"] = ""
	common.OptionMap["TurnstileSecretKey"] = ""
	common.OptionMap["QuotaForNewUser"] = strconv.Itoa(common.QuotaForNewUser)
	common.OptionMap["QuotaRemindEnabled"] = strconv.FormatBool(common.QuotaRemindEnabled)
	common.OptionMap["QuotaRemindThreshold"] = strconv.Itoa(common.QuotaRemindThreshold)
	common.OptionMap["PreConsumedQuota"] = strconv.Itoa(common.PreConsumedQuota)
	common.OptionMap["ModelRequestRateLimitCount"] = strconv.Itoa(setting.ModelRequestRateLimitCount)
	common.OptionMap["ModelRequestRateLimitDurationMinutes"] = strconv.Itoa(setting.ModelRequestRateLimitDurationMinutes)
	common.OptionMap["ModelRequestRateLimitSuccessCount"] = strconv.Itoa(setting.ModelRequestRateLimitSuccessCount)
	common.OptionMap["ModelRequestRateLimitGroup"] = setting.ModelRequestRateLimitGroup2JSONString()
	common.OptionMap["ModelRatio"] = ratio_setting.ModelRatio2JSONString()
	common.OptionMap["ModelPrice"] = ratio_setting.ModelPrice2JSONString()
	common.OptionMap["CacheRatio"] = ratio_setting.CacheRatio2JSONString()
	common.OptionMap["CreateCacheRatio"] = ratio_setting.CreateCacheRatio2JSONString()
	common.OptionMap["GroupRatio"] = ratio_setting.GroupRatio2JSONString()
	common.OptionMap["UserUsableGroups"] = setting.UserUsableGroups2JSONString()
	common.OptionMap["CompletionRatio"] = ratio_setting.CompletionRatio2JSONString()
	common.OptionMap["ImageRatio"] = ratio_setting.ImageRatio2JSONString()
	common.OptionMap["AudioRatio"] = ratio_setting.AudioRatio2JSONString()
	common.OptionMap["AudioCompletionRatio"] = ratio_setting.AudioCompletionRatio2JSONString()
	//common.OptionMap["ChatLink"] = common.ChatLink
	//common.OptionMap["ChatLink2"] = common.ChatLink2
	common.OptionMap["QuotaPerUnit"] = strconv.FormatFloat(common.QuotaPerUnit, 'f', -1, 64)
	common.OptionMap["RetryTimes"] = strconv.Itoa(common.RetryTimes)
	common.OptionMap["DataExportInterval"] = strconv.Itoa(common.DataExportInterval)
	common.OptionMap["DataExportDefaultTime"] = common.DataExportDefaultTime
	common.OptionMap["DefaultCollapseSidebar"] = strconv.FormatBool(common.DefaultCollapseSidebar)
	common.OptionMap["MjNotifyEnabled"] = strconv.FormatBool(setting.MjNotifyEnabled)
	common.OptionMap["MjAccountFilterEnabled"] = strconv.FormatBool(setting.MjAccountFilterEnabled)
	common.OptionMap["MjModeClearEnabled"] = strconv.FormatBool(setting.MjModeClearEnabled)
	common.OptionMap["MjForwardUrlEnabled"] = strconv.FormatBool(setting.MjForwardUrlEnabled)
	common.OptionMap["MjActionCheckSuccessEnabled"] = strconv.FormatBool(setting.MjActionCheckSuccessEnabled)
	common.OptionMap["CheckSensitiveEnabled"] = strconv.FormatBool(setting.CheckSensitiveEnabled)
	common.OptionMap["DemoSiteEnabled"] = strconv.FormatBool(operation_setting.DemoSiteEnabled)
	common.OptionMap["SelfUseModeEnabled"] = strconv.FormatBool(operation_setting.SelfUseModeEnabled)
	common.OptionMap["ModelRequestRateLimitEnabled"] = strconv.FormatBool(setting.ModelRequestRateLimitEnabled)
	common.OptionMap["CheckSensitiveOnPromptEnabled"] = strconv.FormatBool(setting.CheckSensitiveOnPromptEnabled)
	common.OptionMap["SensitiveWords"] = setting.SensitiveWordsToString()
	common.OptionMap["AutomaticDisableKeywords"] = operation_setting.AutomaticDisableKeywordsToString()
	common.OptionMap["AutomaticDisableStatusCodes"] = operation_setting.AutomaticDisableStatusCodesToString()
	common.OptionMap["AutomaticRetryStatusCodes"] = operation_setting.AutomaticRetryStatusCodesToString()
	common.OptionMap["ExposeRatioEnabled"] = strconv.FormatBool(ratio_setting.IsExposeRatioEnabled())

	// 自动添加所有注册的模型配置（此处已持有 OptionMapRWMutex 写锁）
	modelConfigs := config.GlobalConfig.ExportAllConfigsLocked()
	maps.Copy(common.OptionMap, modelConfigs)

	knownSnapshot := make(map[string]struct{}, len(common.OptionMap))
	for k := range common.OptionMap {
		knownSnapshot[k] = struct{}{}
	}
	knownBaseOptionKeysMu.Lock()
	knownBaseOptionKeys = knownSnapshot
	knownBaseOptionKeysMu.Unlock()

	common.OptionMapRWMutex.Unlock()
	purgeRetiredTelegramOAuthOptions()
	loadOptionsFromDatabase()
}

// Telegram OAuth is retired (docs/adty/conventions.md 约定 I: Telegram is a
// notification channel only). client_id/client_secret were the only plaintext
// credential pair this product kept in the options table, so they are dropped
// rather than preserved for upgrade compatibility.
var retiredTelegramOAuthOptionKeys = []string{
	"telegram.client_id",
	"telegram.client_secret",
}

// IsRetiredTelegramOAuthOptionKey reports option keys that belonged to the
// retired Telegram sign-in chain and must never be written again.
func IsRetiredTelegramOAuthOptionKey(key string) bool {
	return key == "TelegramOAuthEnabled" || slices.Contains(retiredTelegramOAuthOptionKeys, key)
}

func purgeRetiredTelegramOAuthOptions() {
	if DB == nil {
		return
	}
	if err := DB.Where(map[string]any{"key": retiredTelegramOAuthOptionKeys}).Delete(&Option{}).Error; err != nil {
		common.SysError(common.LogText("failed to drop retired Telegram OAuth credentials: %s", err.Error()))
	}
}

func loadOptionsFromDatabase() {
	quotaDisplayOptionMutex.Lock()
	defer quotaDisplayOptionMutex.Unlock()
	requestPolicyOptionMutex.Lock()
	defer requestPolicyOptionMutex.Unlock()
	defer func() {
		if err := refreshRequestPolicySnapshot(); err != nil {
			common.SysError(common.LogText("invalid request policy: %s", err.Error()))
		}
	}()
	options, err := AllOption()
	if err != nil {
		// 只清解不开的那一条：一条坏密文不该连带清掉另一条完好的密钥（ISS-R4-0122）。
		reloadAdtyOptionSecrets()
		common.SysError("could not load options; verify database access, CRYPTO_SECRET and encrypted site settings")
		// A broken provider credential must not suppress unrelated security policy.
		if err := DB.Where(commonKeyCol+" NOT IN ?", adtySecretOptionKeys).Find(&options).Error; err != nil {
			return
		}
	} else {
		// 这次整批都读得出来，之前「哪条被清空」的记录就该消失。
		recordAdtyClearedOptionSecrets(nil)
	}
	// Apply the legacy switch first: older databases can contain conflicting
	// rows, and an explicitly stored display type must win without reload writes.
	slices.SortStableFunc(options, func(a, b *Option) int {
		if a.Key == b.Key {
			return 0
		}
		if a.Key == "DisplayInCurrencyEnabled" {
			return -1
		}
		if b.Key == "DisplayInCurrencyEnabled" {
			return 1
		}
		return 0
	})
	for _, option := range options {
		err := updateOptionMap(option.Key, option.Value)
		if err != nil {
			common.SysLog(common.LogText("failed to update option map: %s", err.Error()))
		}
	}
}

func SyncOptions(frequency int) {
	SyncOptionsWithContext(context.Background(), frequency)
}

func SyncOptionsWithContext(ctx context.Context, frequency int) {
	if ctx == nil {
		ctx = context.Background()
	}
	if frequency < 1 {
		frequency = 60
	}
	if common.RedisEnabled && common.RDB != nil {
		go listenOptionsReloadPubSub(ctx)
	}
	ticker := time.NewTicker(time.Duration(frequency) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			common.SysLog(common.LogText("syncing options from database"))
			loadOptionsFromDatabase()
		}
	}
}

func listenOptionsReloadPubSub(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if common.RDB == nil {
			return
		}
		pubsub := common.RDB.Subscribe(ctx, optionsReloadRedisChannel)
		ch := pubsub.Channel()
		closed := false
		for !closed {
			select {
			case <-ctx.Done():
				_ = pubsub.Close()
				return
			case msg, ok := <-ch:
				if !ok {
					closed = true
					break
				}
				if msg != nil && msg.Payload == optionNodeID {
					continue
				}
				common.SysLog(common.LogText("received remote option reload notification; reloading options"))
				loadOptionsFromDatabase()
			}
		}
		_ = pubsub.Close()
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// fixedQuotaPerUnit is the only legal USD scale. DEC-001 forbids changing it through options.
const fixedQuotaPerUnit = 500000

func rejectChangedQuotaPerUnit(value string) error {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n != fixedQuotaPerUnit {
		return common.NewMessage("Quota per unit is fixed at 500000")
	}
	return nil
}

func validateOptionValue(key string, value string) error {
	if IsRetiredTelegramOAuthOptionKey(key) {
		return common.NewMessage("Telegram sign-in has been retired; Telegram is a notification channel only")
	}
	if key == "LegacyAccessTokenRetireAt" {
		return common.NewMessage("Invalid parameters")
	}
	if err := operation_setting.ValidateQuotaOption(key, value); err != nil {
		return err
	}
	if key == "EmailProvider" || key == "ResendApiKey" || key == "ResendFrom" {
		if key == "EmailProvider" && value != "smtp" && value != "resend" {
			return common.NewMessage("Email sending method must be SMTP or Resend")
		}
		common.OptionMapRWMutex.RLock()
		settings := map[string]string{
			"EmailProvider": common.OptionMap["EmailProvider"],
			"ResendApiKey":  common.OptionMap["ResendApiKey"],
			"ResendFrom":    common.OptionMap["ResendFrom"],
		}
		common.OptionMapRWMutex.RUnlock()
		settings[key] = value
		// While Resend is the active method, a change must keep settings it can
		// send with. Inactive drafts are checked when Resend is turned on.
		if settings["EmailProvider"] == "resend" {
			return common.ValidateResendConfiguration(settings["ResendApiKey"], settings["ResendFrom"])
		}
	}
	if key == "ResendKeyConfigured" {
		return common.NewMessage("Resend key configuration status is read-only")
	}
	if key == "TurnstileSecretConfigured" {
		return common.NewMessage("Turnstile secret configuration status is read-only")
	}
	if key == operation_setting.ToolPriceOptionKey {
		return operation_setting.ValidateToolPricesJSON(value)
	}
	if key == operation_setting.ChannelTestConcurrencyOptionKey {
		return operation_setting.ValidateChannelTestConcurrency(value)
	}
	if key == operation_setting.LogMaxRangeDaysOptionKey {
		return operation_setting.ValidateLogMaxRangeDays(value)
	}
	if key == "MaxTokenAutoGroups" {
		return setting.ValidateMaxTokenAutoGroups(value)
	}
	switch key {
	case "QuotaPerUnit":
		return rejectChangedQuotaPerUnit(value)
	case "Price", "USDExchangeRate":
		return requirePositiveOptionFloat(key, value)
	case "MinTopUp":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			return common.NewMessage("{{key}} must be a non-negative integer", map[string]any{"key": key})
		}
	case "TopupGroupRatio":
		parsed := map[string]float64{}
		if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
			return common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": key})
		}
		for _, ratio := range parsed {
			if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio <= 0 {
				return common.NewMessage("{{key}} must be a positive number", map[string]any{"key": key})
			}
		}
	case "GroupRatio":
		if err := ratio_setting.CheckGroupRatio(value); err != nil {
			return common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": key})
		}
	case "GroupGroupRatio":
		if err := ratio_setting.CheckGroupGroupRatio(value); err != nil {
			return common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": key})
		}
	case "UserUsableGroups":
		parsed := map[string]string{}
		if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
			return common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": key})
		}
	case "AutoGroups":
		parsed := []string{}
		if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
			return common.NewMessage("{{key}} must be a JSON array", map[string]any{"key": key})
		}
	case "ModelRequestRateLimitDurationMinutes":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 1 || n > 1440 {
			return common.NewMessage("{{key}} must be an integer between {{min}} and {{max}}", map[string]any{"key": key, "min": 1, "max": 1440})
		}
	case "ModelRequestRateLimitCount":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 || n > math.MaxInt32 {
			return common.NewMessage("{{key}} must be an integer between {{min}} and {{max}}", map[string]any{"key": key, "min": 0, "max": math.MaxInt32})
		}
	case "ModelRequestRateLimitSuccessCount":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 1 || n > math.MaxInt32 {
			return common.NewMessage("{{key}} must be an integer between {{min}} and {{max}}", map[string]any{"key": key, "min": 1, "max": math.MaxInt32})
		}
	case "DataExportInterval":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 1 || n > 1440 {
			return common.NewMessage("{{key}} must be an integer between {{min}} and {{max}}", map[string]any{"key": key, "min": 1, "max": 1440})
		}
	case "ModelRequestRateLimitGroup":
		if err := setting.CheckModelRequestRateLimitGroup(value); err != nil {
			return err
		}
	case "payment_setting.amount_options":
		parsed := []int{}
		if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
			return common.NewMessage("{{key}} must be a JSON array of integers", map[string]any{"key": key})
		}
	case "payment_setting.amount_discount":
		parsed := map[int]float64{}
		if err := common.UnmarshalJsonStr(value, &parsed); err != nil || parsed == nil {
			return common.NewMessage("{{key}} must be a JSON object", map[string]any{"key": key})
		}
	case AdtyGroupModelAllowOption:
		if _, err := ValidateAdtyGroupModelAllowSchema(value); err != nil {
			return err
		}
	}
	parts := strings.SplitN(key, ".", 2)
	if len(parts) == 2 {
		if cfg := config.GlobalConfig.Get(parts[0]); cfg != nil {
			if err := config.ValidateConfigValue(cfg, parts[1], value); err != nil {
				return err
			}
		}
	}
	return nil
}

func requirePositiveOptionFloat(key, value string) error {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return common.NewMessage("{{key}} must be a positive number", map[string]any{"key": key})
	}
	return nil
}

// UpdateOptionWithAudit freezes the optional SQL snapshot inside the writer's
// transaction. Policy, pricing and group writers retain their existing locks.
func UpdateOptionWithAudit(key, value string, event AuditLog, snapshot ...func(string) AuditLog) error {
	freeze := func(tx *gorm.DB) error {
		if len(snapshot) > 0 {
			seed := Option{Key: key}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			before, err := LockOptionValueTx(tx, key)
			if err != nil {
				return err
			}
			event = snapshot[0](before)
		}
		return AppendAuditIntentTx(tx, event)
	}
	if IsRequestPolicyOption(key) {
		return UpdateRequestPolicyOptions(map[string]string{key: value}, freeze)
	}
	if IsModelPricingOption(key) {
		return UpdateModelPricingOptions(map[string]string{key: value}, freeze)
	}
	if isQuotaDisplayOption(key) {
		quotaDisplayOptionMutex.Lock()
		defer quotaDisplayOptionMutex.Unlock()
	}
	unlock := lockAdtyGroupConfig(key)
	defer unlock()
	if err := validateOptionValue(key, value); err != nil {
		return err
	}
	values := map[string]string{key: value}
	if isQuotaDisplayOption(key) {
		values = expandQuotaDisplayOptions(values)
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := freeze(tx); err != nil {
			return err
		}
		if adtyGroupConfigOption(key) {
			if len(snapshot) == 0 {
				if err := preLockAdtyGroupOptionsTx(tx, []string{key}); err != nil {
					return err
				}
			}
			if ValidateAdtyGroupOptionTx != nil {
				if err := ValidateAdtyGroupOptionTx(tx, key, value); err != nil {
					return err
				}
			}
		}
		if err := SaveOptionsTx(tx, values); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	return ApplyOptionValues(values)
}

func UpdateOption(key string, value string) error {
	if isQuotaDisplayOption(key) {
		return UpdateOptionsBulk(map[string]string{key: value})
	}
	unlock := lockAdtyGroupConfig(key)
	defer unlock()
	if IsRequestPolicyOption(key) {
		return UpdateRequestPolicyOptions(map[string]string{key: value})
	}
	if IsModelPricingOption(key) {
		return UpdateModelPricingOptions(map[string]string{key: value})
	}
	if err := validateOptionValue(key, value); err != nil {
		return err
	}
	if adtyGroupConfigOption(key) {
		values := map[string]string{key: value}
		if err := DB.Transaction(func(tx *gorm.DB) error {
			if err := preLockAdtyGroupOptionsTx(tx, []string{key}); err != nil {
				return err
			}
			if ValidateAdtyGroupOptionTx != nil {
				if err := ValidateAdtyGroupOptionTx(tx, key, value); err != nil {
					return err
				}
			}
			return SaveOptionsTx(tx, values)
		}); err != nil {
			return err
		}
		return ApplyOptionValues(values)
	}
	// Save to database first via atomic single-statement UPSERT.
	stored, err := encodeAdtyOptionSecret(key, value)
	if err != nil {
		return err
	}
	option := Option{
		Key:   key,
		Value: stored,
	}
	if err := DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&option).Error; err != nil {
		return err
	}
	// Update OptionMap only after the row is stored.
	if err := updateOptionMap(key, value); err != nil {
		return err
	}
	publishOptionsReload()
	return nil
}

// UpdateOptionsBulk persists multiple key/value pairs in a single database
// transaction, then dispatches them through updateOptionMap in one pass. If
// any DB write fails the whole transaction rolls back and no in-memory state
// is touched — safe for callers that must commit a set of related options
// atomically (e.g. payment gateway binding).
func UpdateOptionsBulk(values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	_, legacyDisplay := values["DisplayInCurrencyEnabled"]
	_, quotaDisplay := values["general_setting.quota_display_type"]
	if legacyDisplay || quotaDisplay {
		quotaDisplayOptionMutex.Lock()
		defer quotaDisplayOptionMutex.Unlock()
		values = expandQuotaDisplayOptions(values)
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	unlock := lockAdtyGroupConfig(keys...)
	defer unlock()
	pricingValues := make(map[string]string)
	otherValues := make(map[string]string)
	for key, value := range values {
		if IsModelPricingOption(key) {
			pricingValues[key] = value
		} else {
			otherValues[key] = value
		}
	}
	for key, value := range otherValues {
		if err := validateOptionValue(key, value); err != nil {
			return err
		}
	}
	var policySnapshot *RequestPolicySnapshot
	for key := range otherValues {
		if IsRequestPolicyOption(key) {
			requestPolicyOptionMutex.Lock()
			defer requestPolicyOptionMutex.Unlock()
			options := maps.Clone(CurrentRequestPolicy().Options)
			for k, v := range otherValues {
				if IsRequestPolicyOption(k) {
					options[k] = v
				}
			}
			var err error
			policySnapshot, err = BuildRequestPolicy(options)
			if err != nil {
				return err
			}
			break
		}
	}

	saveOtherInTx := func(tx *gorm.DB) error {
		if len(otherValues) == 0 {
			return nil
		}
		groupKeys := make([]string, 0)
		for k := range otherValues {
			if adtyGroupConfigOption(k) {
				groupKeys = append(groupKeys, k)
			}
		}
		if len(groupKeys) > 0 {
			slices.Sort(groupKeys)
			if err := preLockAdtyGroupOptionsTx(tx, groupKeys); err != nil {
				return err
			}
			if ValidateAdtyGroupOptionTx != nil {
				for _, k := range groupKeys {
					if err := ValidateAdtyGroupOptionTx(tx, k, otherValues[k]); err != nil {
						return err
					}
				}
			}
		}
		return SaveOptionsTx(tx, otherValues)
	}

	if len(pricingValues) > 0 {
		if len(otherValues) == 0 {
			return UpdateModelPricingOptions(pricingValues)
		}
		if err := UpdateModelPricingOptions(pricingValues, saveOtherInTx); err != nil {
			return err
		}
		if err := ApplyOptionValues(otherValues); err != nil {
			return err
		}
		if policySnapshot != nil {
			requestPolicySnapshot.Store(policySnapshot)
		}
		return nil
	}

	err := DB.Transaction(saveOtherInTx)
	if err != nil {
		return err
	}
	if err := ApplyOptionValues(otherValues); err != nil {
		return err
	}
	if policySnapshot != nil {
		requestPolicySnapshot.Store(policySnapshot)
	}
	return nil
}

// LockOptionValueTx 在调用方的事务里读一行配置，并加行锁直到事务结束。
//
// 整串 JSON 覆盖写的读-改-写必须拿它当基准：基准若取本进程的内存快照，另一个
// 副本刚写进去的键会被这份陈旧快照静默覆盖（ISS-R4-0099）。行还不存在时返回
// 空串，写回时由 SaveOptionsTx 建行。加密类配置不走这里，仍用 readAdtyOptionSecret。
func LockOptionValueTx(tx *gorm.DB, key string) (string, error) {
	var row Option
	if err := lockForUpdate(tx).Where(&Option{Key: key}).Limit(1).Find(&row).Error; err != nil {
		return "", err
	}
	return row.Value, nil
}

// SaveOptionsTx 在调用方的事务里写配置。调用方提交成功后再 ApplyOptionValues，失败时内存保持原样。
func SaveOptionsTx(tx *gorm.DB, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if err := validateOptionValue(key, value); err != nil {
			return err
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		value := values[key]
		stored, err := encodeAdtyOptionSecret(key, value)
		if err != nil {
			return err
		}
		option := Option{Key: key, Value: stored}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "key"}},
			DoUpdates: clause.AssignmentColumns([]string{"value"}),
		}).Create(&option).Error; err != nil {
			return err
		}
	}
	return nil
}

// ApplyOptionValues 把已经提交的配置写进本进程内存，并广播给集群其他节点。
func ApplyOptionValues(values map[string]string) error {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if a == b {
			return 0
		}
		if a == "DisplayInCurrencyEnabled" {
			return -1
		}
		if b == "DisplayInCurrencyEnabled" {
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, key := range keys {
		if err := updateOptionMap(key, values[key]); err != nil {
			return err
		}
	}
	publishOptionsReload()
	return nil
}

// ParseEmailDomainWhitelist normalizes a comma-separated whitelist by trimming,
// lowercasing, and dropping empty entries so "" yields an empty slice.
func ParseEmailDomainWhitelist(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		domain := strings.ToLower(strings.TrimSpace(part))
		if domain != "" {
			out = append(out, domain)
		}
	}
	return out
}

func updateOptionMap(key string, value string) (err error) {
	if key == "adty_reseller_setting.unknown_host_mode" {
		value = "reject"
	}
	if key == "adty_reseller_setting.sender_domain_enabled" {
		value = "false"
	}
	if key == "adty_legal_setting.site_customer_terms" {
		value = "{}"
	}
	if key == "adty_legal_setting.site_customer_terms_version" {
		value = "0"
	}
	if key == retiredThemeOptionKey || key == "LegacyAccessTokenRetireAt" {
		common.OptionMapRWMutex.Lock()
		delete(common.OptionMap, key)
		common.OptionMapRWMutex.Unlock()
		return nil
	}
	var postHook func()
	common.OptionMapRWMutex.Lock()
	// 分层配置先解析成功再写入内存。解析失败不能显示成保存成功。
	if handled, hook, hookErr := handleConfigUpdate(key, value); handled {
		if hookErr != nil {
			common.OptionMapRWMutex.Unlock()
			return hookErr
		}
		common.OptionMap[key] = value
		common.OptionMapRWMutex.Unlock()
		if hook != nil {
			hook()
		}
		return nil
	}
	prevValue, hadPrev := common.OptionMap[key]
	defer func() {
		if err == nil {
			common.OptionMap[key] = value
		} else if key == "QuotaPerUnit" {
			common.OptionMap[key] = strconv.Itoa(fixedQuotaPerUnit)
		} else if hadPrev {
			common.OptionMap[key] = prevValue
		} else {
			delete(common.OptionMap, key)
		}
		common.OptionMapRWMutex.Unlock()
		if postHook != nil {
			postHook()
		}
	}()

	// 处理传统配置项...
	if strings.HasSuffix(key, "Enabled") || key == "DefaultCollapseSidebar" || key == "DefaultUseAutoGroup" || key == "SMTPForceAuthLogin" || key == "SMTPInsecureSkipVerify" {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			common.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			common.PasswordLoginEnabled = boolValue
		case "EmailVerificationEnabled":
			common.EmailVerificationEnabled = boolValue
		case "TurnstileCheckEnabled":
			common.TurnstileCheckEnabled = boolValue
		case "RegisterEnabled":
			common.RegisterEnabled = boolValue
		case "EmailDomainRestrictionEnabled":
			common.EmailDomainRestrictionEnabled = boolValue
		case "EmailAliasRestrictionEnabled":
			common.EmailAliasRestrictionEnabled = boolValue
		case "AutomaticDisableChannelEnabled":
			common.AutomaticDisableChannelEnabled = boolValue
		case "AutomaticEnableChannelEnabled":
			common.AutomaticEnableChannelEnabled = boolValue
		case "QuotaRemindEnabled":
			common.QuotaRemindEnabled = boolValue
		case "LogConsumeEnabled":
			common.LogConsumeEnabled = boolValue
		case "DisplayInCurrencyEnabled":
			// 兼容旧字段：同步到新配置 general_setting.quota_display_type（运行时生效）
			// false -> TOKENS；true 仅在当前未配置或为 TOKENS 时设为 USD，避免覆盖已有的 CNY/CUSTOM
			// 注意：此处已持有 OptionMapRWMutex 写锁，直接读 cfg 避免调用 GetQuotaDisplayType 自锁。
			common.DisplayInCurrencyEnabled = boolValue
			if cfg := config.GlobalConfig.Get("general_setting"); cfg != nil {
				if !boolValue {
					_ = config.UpdateConfigFromMapLocked(cfg, map[string]string{"quota_display_type": operation_setting.QuotaDisplayTypeTokens})
				} else if gs, ok := cfg.(*operation_setting.GeneralSetting); ok && gs != nil {
					if gs.QuotaDisplayType == "" || gs.QuotaDisplayType == operation_setting.QuotaDisplayTypeTokens {
						_ = config.UpdateConfigFromMapLocked(cfg, map[string]string{"quota_display_type": operation_setting.QuotaDisplayTypeUSD})
					}
				}
			}
		case "DisplayTokenStatEnabled":
			common.DisplayTokenStatEnabled = boolValue
		case "DrawingEnabled":
			common.DrawingEnabled = boolValue
		case "TaskEnabled":
			common.TaskEnabled = boolValue
		case "TaskPluginEnabled":
			constant.TaskPluginEnabled = boolValue
			if err := jsplugin.DefaultRegistry.SetEnabled(boolValue); err != nil {
				common.SysError(common.LogText("failed to update task plugin registry enabled state: %s", err.Error()))
			}
		case "DataExportEnabled":
			common.DataExportEnabled = boolValue
		case "DefaultCollapseSidebar":
			common.DefaultCollapseSidebar = boolValue
		case "MjNotifyEnabled":
			setting.MjNotifyEnabled = boolValue
		case "MjAccountFilterEnabled":
			setting.MjAccountFilterEnabled = boolValue
		case "MjModeClearEnabled":
			setting.MjModeClearEnabled = boolValue
		case "MjForwardUrlEnabled":
			setting.MjForwardUrlEnabled = boolValue
		case "MjActionCheckSuccessEnabled":
			setting.MjActionCheckSuccessEnabled = boolValue
		case "CheckSensitiveEnabled":
			setting.CheckSensitiveEnabled = boolValue
		case "DemoSiteEnabled":
			operation_setting.SetDemoSiteEnabled(boolValue)
		case "SelfUseModeEnabled":
			operation_setting.SetSelfUseModeEnabled(boolValue)
		case "CheckSensitiveOnPromptEnabled":
			setting.CheckSensitiveOnPromptEnabled = boolValue
		case "ModelRequestRateLimitEnabled":
			setting.SetModelRequestRateLimitEnabled(boolValue)
		case "SMTPSSLEnabled":
			common.SMTPSSLEnabled = boolValue
		case "SMTPStartTLSEnabled":
			common.SMTPStartTLSEnabled = boolValue
		case "SMTPInsecureSkipVerify":
			common.SMTPInsecureSkipVerify = boolValue
		case "SMTPForceAuthLogin":
			common.SMTPForceAuthLogin = boolValue
		case "WorkerAllowHttpImageRequestEnabled":
			system_setting.WorkerAllowHttpImageRequestEnabled = boolValue
		case "DefaultUseAutoGroup":
			setting.SetDefaultUseAutoGroup(boolValue)
		case "ExposeRatioEnabled":
			ratio_setting.SetExposeRatioEnabled(boolValue)
		}
	}
	if key == setting.TaskPluginDisabledFactoryKeysKey {
		jsplugin.DefaultRegistry.SetDisabledFactoryKeys(setting.ParseTaskPluginDisabledFactoryKeys(value))
	}
	switch key {
	case "EmailDomainWhitelist":
		common.EmailDomainWhitelist = ParseEmailDomainWhitelist(value)
	case "SMTPServer":
		common.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		common.SMTPPort = intValue
	case "SMTPAccount":
		common.SMTPAccount = value
	case "SMTPFrom":
		common.SMTPFrom = value
	case "SMTPToken":
		common.SMTPToken = value
	case "ServerAddress":
		system_setting.ServerAddress = value
	case "TaskPublicAddress":
		system_setting.TaskPublicAddress = value
	case "WorkerUrl":
		system_setting.WorkerUrl = value
	case "WorkerValidKey":
		system_setting.WorkerValidKey = value
	case "AutoGroups":
		err = setting.UpdateAutoGroupsByJsonString(value)
	case "MaxTokenAutoGroups":
		err = setting.UpdateMaxTokenAutoGroups(value)
	case "CustomCallbackAddress":
		operation_setting.SetCustomCallbackAddress(value)
	case "Price":
		n, parseErr := strconv.ParseFloat(value, 64)
		if parseErr != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return common.NewMessage("{{key}} must be a positive number", map[string]any{"key": key})
		}
		operation_setting.SetPrice(n)
	case "USDExchangeRate":
		n, parseErr := strconv.ParseFloat(value, 64)
		if parseErr != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
			return common.NewMessage("{{key}} must be a positive number", map[string]any{"key": key})
		}
		operation_setting.SetUSDExchangeRate(n)
	case "MinTopUp":
		n, parseErr := strconv.Atoi(value)
		if parseErr != nil || n < 0 {
			return common.NewMessage("{{key}} must be a non-negative integer", map[string]any{"key": key})
		}
		operation_setting.SetMinTopUp(n)
	case "TopupGroupRatio":
		err = common.UpdateTopupGroupRatioByJSONString(value)
	case "Footer":
		common.Footer = value
	case "SystemName":
		common.SystemName = value
	case "Logo":
		common.Logo = value
	case "TurnstileSiteKey":
		common.TurnstileSiteKey = value
	case "TurnstileSecretKey":
		common.TurnstileSecretKey = value
	case "QuotaForNewUser":
		common.QuotaForNewUser, _ = strconv.Atoi(value)
	case "QuotaRemindThreshold":
		common.QuotaRemindThreshold, _ = strconv.Atoi(value)
	case "PreConsumedQuota":
		common.PreConsumedQuota, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitCount":
		if v, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil && v >= 0 && v <= math.MaxInt32 {
			setting.SetModelRequestRateLimitCount(v)
		}
	case "ModelRequestRateLimitDurationMinutes":
		if v, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil && v >= 1 && v <= 1440 {
			setting.SetModelRequestRateLimitDurationMinutes(v)
		}
	case "ModelRequestRateLimitSuccessCount":
		if v, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil && v >= 1 && v <= math.MaxInt32 {
			setting.SetModelRequestRateLimitSuccessCount(v)
		}
	case "ModelRequestRateLimitGroup":
		err = setting.UpdateModelRequestRateLimitGroupByJSONString(value)
	case "RetryTimes":
		common.RetryTimes, _ = strconv.Atoi(value)
	case "DataExportInterval":
		if v, parseErr := strconv.Atoi(strings.TrimSpace(value)); parseErr == nil && v >= 1 && v <= 1440 {
			common.DataExportInterval = v
		}
	case "DataExportDefaultTime":
		common.DataExportDefaultTime = value
	case "ModelRatio":
		err = ratio_setting.UpdateModelRatioByJSONString(value)
	case "GroupRatio":
		err = ratio_setting.UpdateGroupRatioByJSONString(value)
	case "GroupGroupRatio":
		err = ratio_setting.UpdateGroupGroupRatioByJSONString(value)
	case "UserUsableGroups":
		err = setting.UpdateUserUsableGroupsByJSONString(value)
	case "CompletionRatio":
		err = ratio_setting.UpdateCompletionRatioByJSONString(value)
	case "ModelPrice":
		err = ratio_setting.UpdateModelPriceByJSONString(value)
	case "CacheRatio":
		err = ratio_setting.UpdateCacheRatioByJSONString(value)
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(value)
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(value)
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(value)
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(value)
	//case "ChatLink":
	//	common.ChatLink = value
	//case "ChatLink2":
	//	common.ChatLink2 = value
	case "ChannelDisableThreshold":
		common.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	case "QuotaPerUnit":
		if err = rejectChangedQuotaPerUnit(value); err != nil {
			// 拒绝的值不能留在 OptionMap 里：:596 已经把这个值无条件写进去了，
			// 而配置页（controller/option.go）直接读 OptionMap 显示。留着它就成了
			// 「界面显示 1000、实际换算 500000」。写回规范值，原值只留在日志里，
			// 「显示什么」和「生效什么」只剩一种答案；错误照旧返回，调用方仍能
			// 知道库里存的是非法值。
			common.OptionMap[key] = strconv.Itoa(fixedQuotaPerUnit)
			common.SysError(common.LogText("stored QuotaPerUnit %q is not 500000; showing the fixed value instead", value))
			return err
		}
		common.QuotaPerUnit = fixedQuotaPerUnit
	case "SensitiveWords":
		setting.SensitiveWordsFromString(value)
	case "AutomaticDisableKeywords":
		operation_setting.AutomaticDisableKeywordsFromString(value)
	case "AutomaticDisableStatusCodes":
		err = operation_setting.AutomaticDisableStatusCodesFromString(value)
	case "AutomaticRetryStatusCodes":
		err = operation_setting.AutomaticRetryStatusCodesFromString(value)
	}
	return err
}

// handleConfigUpdate 处理分层配置更新。第一个返回值表示这个键属于分层配置，
// 第二个返回值是须在释放 OptionMapRWMutex 后执行的后处理回调。
func handleConfigUpdate(key, value string) (bool, func(), error) {
	if key == operation_setting.ToolPriceOptionKey {
		operation_setting.LoadToolPricesFromJSONStringLocked(value)
		return true, nil, nil
	}

	parts := strings.SplitN(key, ".", 2)
	if len(parts) != 2 {
		return false, nil, nil // 不是分层配置
	}

	configName := parts[0]
	configKey := parts[1]

	// 获取配置对象
	cfg := config.GlobalConfig.Get(configName)
	if cfg == nil {
		return false, nil, nil // 未注册的配置
	}

	// 更新配置（此处已持有 OptionMapRWMutex 写锁）
	configMap := map[string]string{
		configKey: value,
	}
	if err := config.UpdateConfigFromMapLocked(cfg, configMap); err != nil {
		return true, nil, err
	}

	// 特定配置的后处理必须在释放 OptionMapRWMutex 后执行，避免与 updatePricingLock/channelSyncLock 成环（R14-001）。
	var postHook func()
	if configName == "performance_setting" {
		postHook = performance_setting.UpdateAndSync
	} else if configName == "billing_setting" {
		postHook = func() {
			InvalidatePricingCache()
			ratio_setting.InvalidateExposedDataCache()
		}
	} else if configName == "general_setting" && configKey == "quota_display_type" {
		// 此处已持有 OptionMapRWMutex 写锁，直接读 cfg 避免调用 IsCurrencyDisplay 自锁。
		if gs, ok := cfg.(*operation_setting.GeneralSetting); ok && gs != nil {
			common.DisplayInCurrencyEnabled = gs.QuotaDisplayType != operation_setting.QuotaDisplayTypeTokens
			common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(common.DisplayInCurrencyEnabled)
		}
	}

	return true, postHook, nil
}
