package operation_setting

import (
	"fmt"
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type QuotaSetting struct {
	EnableFreeModelPreConsume bool    `json:"enable_free_model_pre_consume"` // 是否对免费模型启用预消耗
	TrustQuotaUSD             float64 `json:"trust_quota_usd"`               // 钱包免预扣门槛，0 表示禁用
	PreConsumeMultiplier      float64 `json:"pre_consume_multiplier"`        // 预计输入费用的预扣倍率，仅影响预留
}

// 默认配置
var quotaSetting = QuotaSetting{
	EnableFreeModelPreConsume: true,
	TrustQuotaUSD:             0,
	PreConsumeMultiplier:      1,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("quota_setting", &quotaSetting)
}

func GetQuotaSetting() *QuotaSetting {
	common.OptionMapRWMutex.RLock()
	snap := quotaSetting
	common.OptionMapRWMutex.RUnlock()
	// USER-LOCKED invariants (A.7 / GAP-P0-06): free models always enforce
	// positive-balance pre-admission, and TrustQuotaUSD bypass is disabled.
	snap.EnableFreeModelPreConsume = true
	snap.TrustQuotaUSD = 0
	return &snap
}

// ValidateQuotaOption validates reservation settings before they are persisted.
func ValidateQuotaOption(key, value string) error {
	switch key {
	case "quota_setting.enable_free_model_pre_consume":
		if value != "true" && value != "1" {
			return fmt.Errorf("%s is locked to true and cannot be disabled", key)
		}
		return nil
	case "quota_setting.trust_quota_usd":
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number != 0 {
			return fmt.Errorf("%s must be 0 (pre-consume bypass is disabled)", key)
		}
		return nil
	case "quota_setting.pre_consume_multiplier":
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 1 {
			return fmt.Errorf("%s must be a finite number greater than or equal to 1", key)
		}
		return nil
	default:
		return nil
	}
}

// InputPreConsumeMultiplier rejects invalid runtime settings as well as invalid saves.
func InputPreConsumeMultiplier() (float64, error) {
	common.OptionMapRWMutex.RLock()
	multiplier := quotaSetting.PreConsumeMultiplier
	common.OptionMapRWMutex.RUnlock()
	if multiplier < 1 || math.IsNaN(multiplier) || math.IsInf(multiplier, 0) {
		return 0, fmt.Errorf("pre-consume multiplier must be a finite number greater than or equal to 1")
	}
	return multiplier, nil
}
