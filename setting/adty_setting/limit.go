package adty_setting

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	LimitSettingKeyDefaultRPM         = "adty_limit_setting.default_rpm"
	LimitSettingKeyDefaultTPM         = "adty_limit_setting.default_tpm"
	LimitSettingKeyDefaultConcurrency = "adty_limit_setting.default_concurrency"

	MaxDefaultRPM         = 1_000_000
	MaxDefaultTPM         = 1_000_000_000
	MaxDefaultConcurrency = 100_000
)

// LimitSetting 是按用户的请求限制（任务 7.4），键名 adty_limit_setting.<json 标签>。
// 默认值 0 表示不限；单个用户可以在 adty_user_limits 里另设（-1 表示跟默认）。
type LimitSetting struct {
	Enabled            bool `json:"enabled"`
	DefaultRPM         int  `json:"default_rpm"`
	DefaultTPM         int  `json:"default_tpm"`
	DefaultConcurrency int  `json:"default_concurrency"`
}

var limitSetting = LimitSetting{}

func init() {
	config.GlobalConfig.Register("adty_limit_setting", &limitSetting)
}

// GetLimitSetting 返回当前的限制设置快照。
func GetLimitSetting() *LimitSetting {
	common.OptionMapRWMutex.RLock()
	snap := limitSetting
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

// ValidateLimitSettingOption validates numeric bounds for a single adty_limit_setting.* option key.
func ValidateLimitSettingOption(key, value string) error {
	var minVal, maxVal int
	switch key {
	case LimitSettingKeyDefaultRPM:
		minVal, maxVal = 0, MaxDefaultRPM
	case LimitSettingKeyDefaultTPM:
		minVal, maxVal = 0, MaxDefaultTPM
	case LimitSettingKeyDefaultConcurrency:
		minVal, maxVal = 0, MaxDefaultConcurrency
	default:
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < minVal || n > maxVal {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": key})
	}
	return nil
}

// ValidateLimitSetting validates all numeric fields of LimitSetting against allowed bounds.
func ValidateLimitSetting(s *LimitSetting) error {
	if s == nil {
		return nil
	}
	if s.DefaultRPM < 0 || s.DefaultRPM > MaxDefaultRPM {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": LimitSettingKeyDefaultRPM})
	}
	if s.DefaultTPM < 0 || s.DefaultTPM > MaxDefaultTPM {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": LimitSettingKeyDefaultTPM})
	}
	if s.DefaultConcurrency < 0 || s.DefaultConcurrency > MaxDefaultConcurrency {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": LimitSettingKeyDefaultConcurrency})
	}
	return nil
}
