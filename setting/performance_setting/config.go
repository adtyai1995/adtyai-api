package performance_setting

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	PerformanceKeyDiskCacheThresholdMB   = "performance_setting.disk_cache_threshold_mb"
	PerformanceKeyDiskCacheMaxSizeMB     = "performance_setting.disk_cache_max_size_mb"
	PerformanceKeyMonitorCPUThreshold    = "performance_setting.monitor_cpu_threshold"
	PerformanceKeyMonitorMemoryThreshold = "performance_setting.monitor_memory_threshold"
	PerformanceKeyMonitorDiskThreshold   = "performance_setting.monitor_disk_threshold"

	MinDiskCacheThresholdMB = 1
	MaxDiskCacheThresholdMB = 10240
	MinDiskCacheMaxSizeMB   = 1
	MaxDiskCacheMaxSizeMB   = 1048576
	MinMonitorThresholdPct  = 1
	MaxMonitorThresholdPct  = 100
)

// PerformanceSetting 性能设置配置
type PerformanceSetting struct {
	// DiskCacheEnabled 是否启用磁盘缓存（磁盘换内存）
	DiskCacheEnabled bool `json:"disk_cache_enabled"`
	// DiskCacheThresholdMB 触发磁盘缓存的请求体大小阈值（MB）
	DiskCacheThresholdMB int `json:"disk_cache_threshold_mb"`
	// DiskCacheMaxSizeMB 磁盘缓存最大总大小（MB）
	DiskCacheMaxSizeMB int `json:"disk_cache_max_size_mb"`
	// DiskCachePath 磁盘缓存目录
	DiskCachePath string `json:"disk_cache_path"`

	// MonitorEnabled 是否启用性能监控
	MonitorEnabled bool `json:"monitor_enabled"`
	// MonitorCPUThreshold CPU 使用率阈值（%）
	MonitorCPUThreshold int `json:"monitor_cpu_threshold"`
	// MonitorMemoryThreshold 内存使用率阈值（%）
	MonitorMemoryThreshold int `json:"monitor_memory_threshold"`
	// MonitorDiskThreshold 磁盘使用率阈值（%）
	MonitorDiskThreshold int `json:"monitor_disk_threshold"`
}

// 默认配置
var performanceSetting = PerformanceSetting{
	DiskCacheEnabled:     false,
	DiskCacheThresholdMB: 10,   // 超过 10MB 使用磁盘缓存
	DiskCacheMaxSizeMB:   1024, // 最大 1GB 磁盘缓存
	DiskCachePath:        "",   // 空表示使用系统临时目录

	MonitorEnabled:         true,
	MonitorCPUThreshold:    90,
	MonitorMemoryThreshold: 90,
	MonitorDiskThreshold:   95,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("performance_setting", &performanceSetting)
	// 同步初始配置到 common 包
	syncToCommon()
}

func clampInt(v, minVal, maxVal, fallback int) int {
	if v < minVal || v > maxVal {
		return fallback
	}
	return v
}

// ValidatePerformanceSettingOption validates numeric bounds for a single performance_setting.* option key.
func ValidatePerformanceSettingOption(key, value string) error {
	var minVal, maxVal int
	switch key {
	case PerformanceKeyDiskCacheThresholdMB:
		minVal, maxVal = MinDiskCacheThresholdMB, MaxDiskCacheThresholdMB
	case PerformanceKeyDiskCacheMaxSizeMB:
		minVal, maxVal = MinDiskCacheMaxSizeMB, MaxDiskCacheMaxSizeMB
	case PerformanceKeyMonitorCPUThreshold, PerformanceKeyMonitorMemoryThreshold, PerformanceKeyMonitorDiskThreshold:
		minVal, maxVal = MinMonitorThresholdPct, MaxMonitorThresholdPct
	default:
		return nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < minVal || n > maxVal {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": key})
	}
	return nil
}

// ValidatePerformanceSetting validates all numeric fields of PerformanceSetting against allowed bounds.
func ValidatePerformanceSetting(s *PerformanceSetting) error {
	if s == nil {
		return nil
	}
	if s.DiskCacheThresholdMB < MinDiskCacheThresholdMB || s.DiskCacheThresholdMB > MaxDiskCacheThresholdMB {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": PerformanceKeyDiskCacheThresholdMB})
	}
	if s.DiskCacheMaxSizeMB < MinDiskCacheMaxSizeMB || s.DiskCacheMaxSizeMB > MaxDiskCacheMaxSizeMB {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": PerformanceKeyDiskCacheMaxSizeMB})
	}
	if s.MonitorCPUThreshold < MinMonitorThresholdPct || s.MonitorCPUThreshold > MaxMonitorThresholdPct {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": PerformanceKeyMonitorCPUThreshold})
	}
	if s.MonitorMemoryThreshold < MinMonitorThresholdPct || s.MonitorMemoryThreshold > MaxMonitorThresholdPct {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": PerformanceKeyMonitorMemoryThreshold})
	}
	if s.MonitorDiskThreshold < MinMonitorThresholdPct || s.MonitorDiskThreshold > MaxMonitorThresholdPct {
		return common.NewMessage("Invalid value for {{key}}", map[string]any{"key": PerformanceKeyMonitorDiskThreshold})
	}
	return nil
}

// syncToCommon 将配置同步到 common 包（先在 OptionMapRWMutex.RLock 下快照避免无锁读竞态）
func syncToCommon() {
	snap := GetPerformanceSetting()
	common.SetDiskCacheConfig(common.DiskCacheConfig{
		Enabled:     snap.DiskCacheEnabled,
		ThresholdMB: clampInt(snap.DiskCacheThresholdMB, MinDiskCacheThresholdMB, MaxDiskCacheThresholdMB, 10),
		MaxSizeMB:   clampInt(snap.DiskCacheMaxSizeMB, MinDiskCacheMaxSizeMB, MaxDiskCacheMaxSizeMB, 1024),
		Path:        snap.DiskCachePath,
	})

	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{
		Enabled:         snap.MonitorEnabled,
		CPUThreshold:    clampInt(snap.MonitorCPUThreshold, MinMonitorThresholdPct, MaxMonitorThresholdPct, 90),
		MemoryThreshold: clampInt(snap.MonitorMemoryThreshold, MinMonitorThresholdPct, MaxMonitorThresholdPct, 90),
		DiskThreshold:   clampInt(snap.MonitorDiskThreshold, MinMonitorThresholdPct, MaxMonitorThresholdPct, 95),
	})
}

// GetPerformanceSetting 获取性能设置快照（并发安全）
func GetPerformanceSetting() *PerformanceSetting {
	common.OptionMapRWMutex.RLock()
	snap := performanceSetting
	common.OptionMapRWMutex.RUnlock()
	return &snap
}

// UpdateAndSync 更新配置并同步到 common 包
// 当配置从数据库加载后，需要调用此函数同步
func UpdateAndSync() {
	syncToCommon()
}

// GetCacheStats 获取缓存统计信息（代理到 common 包）
func GetCacheStats() common.DiskCacheStats {
	return common.GetDiskCacheStats()
}

// ResetStats 重置统计信息
func ResetStats() {
	common.ResetDiskCacheStats()
}
