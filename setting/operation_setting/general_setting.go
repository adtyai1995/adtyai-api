package operation_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/config"
)

// 额度展示类型
const (
	QuotaDisplayTypeUSD    = "USD"
	QuotaDisplayTypeCNY    = "CNY"
	QuotaDisplayTypeTokens = "TOKENS"
	QuotaDisplayTypeCustom = "CUSTOM"
)

type GeneralSetting struct {
	DocsLink            string `json:"docs_link"`
	PingIntervalEnabled bool   `json:"ping_interval_enabled"`
	PingIntervalSeconds int    `json:"ping_interval_seconds"`
	// Current quota display is fixed USD; legacy values are normalized on load.
	QuotaDisplayType string `json:"quota_display_type"`
	// 自定义货币符号，用于 CUSTOM 展示类型
	CustomCurrencySymbol string `json:"custom_currency_symbol"`
	// 自定义货币与美元汇率（1 USD = X Custom）
	CustomCurrencyExchangeRate float64 `json:"custom_currency_exchange_rate"`
}

// 默认配置
var generalSetting = GeneralSetting{
	// 二开：默认为空，顶栏的「文档」指向站内 /docs（任务 8.9）
	DocsLink:                   "",
	PingIntervalEnabled:        false,
	PingIntervalSeconds:        60,
	QuotaDisplayType:           QuotaDisplayTypeUSD,
	CustomCurrencySymbol:       "¤",
	CustomCurrencyExchangeRate: 1.0,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("general_setting", &generalSetting)
	logger.SetQuotaDisplayProvider(func() logger.QuotaDisplayConfig {
		gs := GetGeneralSetting()
		return logger.QuotaDisplayConfig{
			DisplayType:  gs.QuotaDisplayType,
			USDRate:      GetUSDExchangeRate(),
			CustomRate:   gs.CustomCurrencyExchangeRate,
			CustomSymbol: gs.CustomCurrencySymbol,
		}
	})
}

func GetGeneralSetting() *GeneralSetting {
	common.OptionMapRWMutex.RLock()
	snap := generalSetting
	common.OptionMapRWMutex.RUnlock()
	snap.QuotaDisplayType = QuotaDisplayTypeUSD
	return &snap
}

// IsCurrencyDisplay reports the fixed USD currency presentation.
func IsCurrencyDisplay() bool {
	return GetGeneralSetting().QuotaDisplayType != QuotaDisplayTypeTokens
}

// IsCNYDisplay 是否以人民币展示
func IsCNYDisplay() bool {
	return GetGeneralSetting().QuotaDisplayType == QuotaDisplayTypeCNY
}

// GetQuotaDisplayType 返回额度展示类型
func GetQuotaDisplayType() string {
	return GetGeneralSetting().QuotaDisplayType
}

// GetCurrencySymbol 返回当前展示类型对应符号
func GetCurrencySymbol() string {
	gs := GetGeneralSetting()
	switch gs.QuotaDisplayType {
	case QuotaDisplayTypeUSD:
		return "$"
	case QuotaDisplayTypeCNY:
		return "¥"
	case QuotaDisplayTypeCustom:
		if gs.CustomCurrencySymbol != "" {
			return gs.CustomCurrencySymbol
		}
		return "¤"
	default:
		return ""
	}
}

// GetUsdToCurrencyRate 返回 1 USD = X <currency> 的 X（TOKENS 不适用）
func GetUsdToCurrencyRate(usdToCny float64) float64 {
	gs := GetGeneralSetting()
	switch gs.QuotaDisplayType {
	case QuotaDisplayTypeUSD:
		return 1
	case QuotaDisplayTypeCNY:
		return usdToCny
	case QuotaDisplayTypeCustom:
		if gs.CustomCurrencyExchangeRate > 0 {
			return gs.CustomCurrencyExchangeRate
		}
		return 1
	default:
		return 1
	}
}
