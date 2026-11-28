package performance_setting

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
)

func TestPerformanceSettingConcurrentUpdateAndSync(t *testing.T) {
	orig := GetPerformanceSetting()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		performanceSetting = *orig
		common.OptionMapRWMutex.Unlock()
		UpdateAndSync()
	})

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 50 {
			common.OptionMapRWMutex.Lock()
			_ = config.UpdateConfigFromMap(&performanceSetting, map[string]string{
				"disk_cache_threshold_mb": "16",
				"monitor_cpu_threshold":   "85",
			})
			common.OptionMapRWMutex.Unlock()
			UpdateAndSync()
		}
	})
	wg.Go(func() {
		for range 50 {
			UpdateAndSync()
			snap := GetPerformanceSetting()
			assert.NotNil(t, snap)
		}
	})
	wg.Wait()
}
