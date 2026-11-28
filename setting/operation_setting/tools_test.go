package operation_setting

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
)

func TestToolPricesConcurrentLoadLookupAndExport(t *testing.T) {
	t.Cleanup(func() {
		LoadToolPricesFromJSONString(`{}`)
	})

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 50 {
			LoadToolPricesFromJSONString(`{"web_search": 12.5, "web_search:gpt-4o*": 20}`)
			LoadToolPricesFromJSONString(`{"web_search": 15}`)
		}
	})
	wg.Go(func() {
		for range 100 {
			price := GetToolPriceForModel("web_search", "gpt-4o-mini")
			assert.GreaterOrEqual(t, price, 0.0)
		}
	})
	wg.Go(func() {
		for range 50 {
			exported := config.GlobalConfig.ExportAllConfigs()
			assert.Contains(t, exported, ToolPriceOptionKey)
		}
	})
	wg.Wait()
}
