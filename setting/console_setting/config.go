package console_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

type ConsoleSetting struct {
	ActiveProbeEnabled            bool   `json:"active_probe_enabled"`
	TrafficEnabled                bool   `json:"traffic_enabled"`
	OfficialStatusEnabled         bool   `json:"official_status_enabled"`
	OfficialStatusSources         string `json:"official_status_sources"`
	OfficialStatusIntervalMinutes int    `json:"official_status_interval_minutes"`
	StatusStaleMinutes            int    `json:"status_stale_minutes"`
	StatusMinSamples              int    `json:"status_min_samples"`
	StatusFailureThreshold        int    `json:"status_failure_threshold"`
	StatusRecoveryThreshold       int    `json:"status_recovery_threshold"`
	UptimeKumaGroups              string `json:"uptime_kuma_groups"`           // 模型探活分组配置 (JSON 数组字符串)
	ModelProbeIntervalMinutes     int    `json:"model_probe_interval_minutes"` // 内置模型探活间隔（分钟，1-60）
	ImageProbeIntervalMinutes     int    `json:"image_probe_interval_minutes"` // 内置图像模型探活间隔（分钟，15-360）
	ModelProbeTimeoutSeconds      int    `json:"model_probe_timeout_seconds"`  // 内置模型探活单次超时（秒，5-60）
	Announcements                 string `json:"announcements"`                // 系统公告 (JSON 数组字符串)
	FAQ                           string `json:"faq"`                          // 常见问题 (JSON 数组字符串)
	UptimeKumaEnabled             bool   `json:"uptime_kuma_enabled"`          // 是否启用模型状态探活面板
	AnnouncementsEnabled          bool   `json:"announcements_enabled"`        // 是否启用系统公告面板
	FAQEnabled                    bool   `json:"faq_enabled"`                  // 是否启用常见问答面板
}

// 默认配置
var defaultConsoleSetting = ConsoleSetting{
	TrafficEnabled: true, OfficialStatusEnabled: true,
	OfficialStatusIntervalMinutes: 5, StatusStaleMinutes: 15,
	StatusMinSamples: 100, StatusFailureThreshold: 3, StatusRecoveryThreshold: 3,
	UptimeKumaGroups:          "",
	ModelProbeIntervalMinutes: 10,
	ImageProbeIntervalMinutes: 60,
	ModelProbeTimeoutSeconds:  15,
	Announcements:             "",
	FAQ:                       "",
	UptimeKumaEnabled:         true,
	AnnouncementsEnabled:      true,
	FAQEnabled:                true,
}

// 全局实例
var consoleSetting = defaultConsoleSetting

func init() {
	// 注册到全局配置管理器，键名为 console_setting
	config.GlobalConfig.Register("console_setting", &consoleSetting)
}

// GetConsoleSetting 获取 ConsoleSetting 配置快照
func GetConsoleSetting() *ConsoleSetting {
	common.OptionMapRWMutex.RLock()
	snap := consoleSetting
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

// DefaultConsoleSetting is the installation baseline for missing SQL rows.
func DefaultConsoleSetting() ConsoleSetting { return defaultConsoleSetting }

// ApplyMonitorOptionsLocked preserves announcements and FAQ. Publish the copy
// only after every scalar has decoded, including on a replica reload.
func ApplyMonitorOptionsLocked(fields map[string]string) error {
	next := consoleSetting
	if err := config.UpdateConfigFromMapLocked(&next, fields); err != nil {
		return err
	}
	consoleSetting = next
	return nil
}
