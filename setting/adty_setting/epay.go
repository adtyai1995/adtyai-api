package adty_setting

import (
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// EpaySetting 是易支付多通道的运行设置（任务 5.3），键名 adty_epay_setting.<json 标签>。
type EpaySetting struct {
	UnpaidThreshold      int  `json:"unpaid_threshold"`       // 同一通道连续未付多少笔转维护，0 表示关闭全局自动转维护
	ProbeEnabled         bool `json:"probe_enabled"`          // 探活默认关
	ProbeIntervalMinutes int  `json:"probe_interval_minutes"` // 探活间隔
	QueryAfterSeconds    int  `json:"query_after_seconds"`    // 下单多久还没回调就补查
	ExpiredQuerySeconds  int  `json:"expired_query_seconds"`  // 过期后继续补查时长（秒），<=0 时默认按 24 小时补查
	// 下单请求超时配置（不自动换通道，见 DEC-027）：单次通道请求超时与一次下单总时长上限，保存时校验 1 ≤ 单通道 ≤ 总时长 ≤ 30。
	ChannelTimeoutSeconds int `json:"channel_timeout_seconds"`
	TotalTimeoutSeconds   int `json:"total_timeout_seconds"`
}

// 下单请求超时与运行参数的配置键，保存前要校验（controller/option.go）。
const (
	EpaySettingKeyUnpaidThreshold      = "adty_epay_setting.unpaid_threshold"
	EpaySettingKeyProbeIntervalMinutes = "adty_epay_setting.probe_interval_minutes"
	EpaySettingKeyQueryAfterSeconds    = "adty_epay_setting.query_after_seconds"
	EpaySettingKeyExpiredQuerySeconds  = "adty_epay_setting.expired_query_seconds"
	EpaySettingKeyChannelTimeout       = "adty_epay_setting.channel_timeout_seconds"
	EpaySettingKeyTotalTimeout         = "adty_epay_setting.total_timeout_seconds"
	DefaultEpayChannelTimeoutSeconds   = 5
	DefaultEpayTotalTimeoutSeconds     = 12
	DefaultEpayExpiredQuerySeconds     = 24 * 60 * 60
	epayMaxTotalTimeoutSeconds         = 30

	MinEpayUnpaidThreshold      = 0
	MaxEpayUnpaidThreshold      = 1000
	MinEpayProbeIntervalMinutes = 1
	MaxEpayProbeIntervalMinutes = 1440
	MinEpayQueryAfterSeconds    = 10
	MaxEpayQueryAfterSeconds    = 86400
	MinEpayExpiredQuerySeconds  = 0
	MaxEpayExpiredQuerySeconds  = 7 * 24 * 60 * 60
)

var (
	epayTimeoutReaderMu sync.RWMutex
	epayTimeoutReader   func() (map[string]string, error)
)

var epaySetting = EpaySetting{
	UnpaidThreshold:       0,
	ProbeEnabled:          false,
	ProbeIntervalMinutes:  5,
	QueryAfterSeconds:     120,
	ExpiredQuerySeconds:   DefaultEpayExpiredQuerySeconds,
	ChannelTimeoutSeconds: DefaultEpayChannelTimeoutSeconds,
	TotalTimeoutSeconds:   DefaultEpayTotalTimeoutSeconds,
}

func init() {
	config.GlobalConfig.Register("adty_epay_setting", &epaySetting)
}

// GetEpaySetting 返回当前易支付设置的只读快照副本。
func GetEpaySetting() *EpaySetting {
	common.OptionMapRWMutex.RLock()
	snap := epaySetting
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

// IsEpayTimeoutKey 判断配置键是否属于易支付下单超时设置。
func IsEpayTimeoutKey(key string) bool {
	return key == EpaySettingKeyChannelTimeout || key == EpaySettingKeyTotalTimeout
}

// SetAuthoritativeEpayTimeoutReader 注册用于读取当前权威 SQL 时限配置的函数。
func SetAuthoritativeEpayTimeoutReader(reader func() (map[string]string, error)) {
	epayTimeoutReaderMu.Lock()
	defer epayTimeoutReaderMu.Unlock()
	epayTimeoutReader = reader
}

// ReadAuthoritativeEpayTimeouts 通过已注册的权威读取器获取当前易支付超时配置；
// 若尚未注册读取器（如单测或未加载 controller 包），回退读取内存配置快照。
func ReadAuthoritativeEpayTimeouts() (map[string]string, error) {
	epayTimeoutReaderMu.RLock()
	reader := epayTimeoutReader
	epayTimeoutReaderMu.RUnlock()
	if reader != nil {
		return reader()
	}
	snap := GetEpaySetting()
	return map[string]string{
		EpaySettingKeyChannelTimeout: strconv.Itoa(snap.ChannelTimeoutSeconds),
		EpaySettingKeyTotalTimeout:   strconv.Itoa(snap.TotalTimeoutSeconds),
	}, nil
}

// ValidateEpayTimeoutPair 校验单通道与总时长的配对关系：1 ≤ 单通道 ≤ 总时长 ≤ 30。
func ValidateEpayTimeoutPair(channelSeconds, totalSeconds int) error {
	if channelSeconds < 1 || channelSeconds > totalSeconds || totalSeconds > epayMaxTotalTimeoutSeconds {
		return common.NewMessage("The per-channel timeout must be at least 1 second and not above the total, and the total at most 30 seconds")
	}
	return nil
}

// ValidateEpaySettingOption validates numeric bounds for non-timeout adty_epay_setting.* keys.
func ValidateEpaySettingOption(key, value string) error {
	var minVal, maxVal int
	switch key {
	case EpaySettingKeyUnpaidThreshold:
		minVal, maxVal = MinEpayUnpaidThreshold, MaxEpayUnpaidThreshold
	case EpaySettingKeyProbeIntervalMinutes:
		minVal, maxVal = MinEpayProbeIntervalMinutes, MaxEpayProbeIntervalMinutes
	case EpaySettingKeyQueryAfterSeconds:
		minVal, maxVal = MinEpayQueryAfterSeconds, MaxEpayQueryAfterSeconds
	case EpaySettingKeyExpiredQuerySeconds:
		minVal, maxVal = MinEpayExpiredQuerySeconds, MaxEpayExpiredQuerySeconds
	default:
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < minVal || n > maxVal {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": key})
	}
	return nil
}

// ValidateEpaySetting validates all numeric fields of EpaySetting against allowed bounds.
func ValidateEpaySetting(s *EpaySetting) error {
	if s == nil {
		return nil
	}
	if s.UnpaidThreshold < MinEpayUnpaidThreshold || s.UnpaidThreshold > MaxEpayUnpaidThreshold {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": EpaySettingKeyUnpaidThreshold})
	}
	if s.ProbeIntervalMinutes < MinEpayProbeIntervalMinutes || s.ProbeIntervalMinutes > MaxEpayProbeIntervalMinutes {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": EpaySettingKeyProbeIntervalMinutes})
	}
	if s.QueryAfterSeconds < MinEpayQueryAfterSeconds || s.QueryAfterSeconds > MaxEpayQueryAfterSeconds {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": EpaySettingKeyQueryAfterSeconds})
	}
	if s.ExpiredQuerySeconds < MinEpayExpiredQuerySeconds || s.ExpiredQuerySeconds > MaxEpayExpiredQuerySeconds {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": EpaySettingKeyExpiredQuerySeconds})
	}
	return ValidateEpayTimeoutPair(s.ChannelTimeoutSeconds, s.TotalTimeoutSeconds)
}

// ValidateEpayTimeoutWithCurrent 基于给定的当前权威键值映射校验单个时限键的写入，并返回校验通过后的 (channel, total)。
func ValidateEpayTimeoutWithCurrent(key, value string, current map[string]string) (int, int, error) {
	if !IsEpayTimeoutKey(key) {
		return 0, 0, common.NewMessage("Invalid parameters")
	}
	seconds, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, 0, common.NewMessage("Timeouts must be whole seconds")
	}
	channel, total := DefaultEpayChannelTimeoutSeconds, DefaultEpayTotalTimeoutSeconds
	if current != nil {
		if rawChannel, ok := current[EpaySettingKeyChannelTimeout]; ok && strings.TrimSpace(rawChannel) != "" {
			parsedChannel, parseErr := strconv.Atoi(strings.TrimSpace(rawChannel))
			if parseErr != nil {
				return 0, 0, common.NewMessage("Timeouts must be whole seconds")
			}
			channel = parsedChannel
		}
		if rawTotal, ok := current[EpaySettingKeyTotalTimeout]; ok && strings.TrimSpace(rawTotal) != "" {
			parsedTotal, parseErr := strconv.Atoi(strings.TrimSpace(rawTotal))
			if parseErr != nil {
				return 0, 0, common.NewMessage("Timeouts must be whole seconds")
			}
			total = parsedTotal
		}
	}
	if key == EpaySettingKeyChannelTimeout {
		channel = seconds
	} else {
		total = seconds
	}
	if err := ValidateEpayTimeoutPair(channel, total); err != nil {
		return 0, 0, err
	}
	return channel, total, nil
}
