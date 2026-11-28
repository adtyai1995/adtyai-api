package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExposedDataAndDefaultMapsReturnIsolatedCopies(t *testing.T) {
	InitRatioSettings()
	InvalidateExposedDataCache()

	first := GetExposedData()
	ratios, ok := first["model_ratio"].(map[string]float64)
	require.True(t, ok)
	ratios["__mutated_exposed__"] = 9999

	second := GetExposedData()
	ratios2, ok := second["model_ratio"].(map[string]float64)
	require.True(t, ok)
	assert.NotContains(t, ratios2, "__mutated_exposed__")

	defRatios := GetDefaultModelRatioMap()
	defRatios["__mutated_default_ratio__"] = 1234
	assert.NotContains(t, GetDefaultModelRatioMap(), "__mutated_default_ratio__")

	defPrices := GetDefaultModelPriceMap()
	defPrices["__mutated_default_price__"] = 5678
	assert.NotContains(t, GetDefaultModelPriceMap(), "__mutated_default_price__")
}
