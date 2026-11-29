package model

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPopulateReadOnlyPricingFieldsCacheAndZeroInputCompletionRatio(t *testing.T) {
	readOnlyPricingProbeCacheMu.Lock()
	readOnlyPricingProbeCache = make(map[string]readOnlyPricingFields)
	readOnlyPricingProbeCacheMu.Unlock()

	t.Run("p=0 and c>0 sets non-zero completion ratio instead of 0", func(t *testing.T) {
		p := Pricing{
			ModelName:   "free-input-paid-output",
			BillingExpr: `tier("standard", p * 0 + c * 10)`,
		}
		populateReadOnlyPricingFieldsFromExpr(&p)
		require.NotNil(t, p.ModelRatio)
		assert.Equal(t, 0.0, *p.ModelRatio)
		assert.InDelta(t, 5.0, p.CompletionRatio, 1e-9, "c=$10/1M should surface completion ratio 5 when p=0")
	})

	t.Run("p=0 and c=0 keeps completion ratio 1", func(t *testing.T) {
		p := Pricing{
			ModelName:   "fully-free-token",
			BillingExpr: `tier("free", p * 0 + c * 0)`,
		}
		populateReadOnlyPricingFieldsFromExpr(&p)
		require.NotNil(t, p.ModelRatio)
		assert.Equal(t, 0.0, *p.ModelRatio)
		assert.InDelta(t, 1.0, p.CompletionRatio, 1e-9)
	})

	t.Run("non-time expressions are cached by ExprHash and return isolated pointers", func(t *testing.T) {
		expr := `tier("standard", p * 2 + cr * 0.5 + c * 8)`
		hash := billingexpr.ExprHashString(expr)

		p1 := Pricing{ModelName: "m1", BillingExpr: expr}
		populateReadOnlyPricingFieldsFromExpr(&p1)
		require.NotNil(t, p1.ModelRatio)
		assert.InDelta(t, 1.0, *p1.ModelRatio, 1e-9)
		assert.InDelta(t, 4.0, p1.CompletionRatio, 1e-9)
		require.NotNil(t, p1.CacheRatio)
		assert.InDelta(t, 0.25, *p1.CacheRatio, 1e-9)

		readOnlyPricingProbeCacheMu.RLock()
		_, cached := readOnlyPricingProbeCache[hash]
		readOnlyPricingProbeCacheMu.RUnlock()
		assert.True(t, cached)

		// Mutating returned pointer must not corrupt cached entry.
		*p1.ModelRatio = 999
		*p1.CacheRatio = 999

		p2 := Pricing{ModelName: "m2", BillingExpr: expr}
		populateReadOnlyPricingFieldsFromExpr(&p2)
		require.NotNil(t, p2.ModelRatio)
		assert.InDelta(t, 1.0, *p2.ModelRatio, 1e-9)
		require.NotNil(t, p2.CacheRatio)
		assert.InDelta(t, 0.25, *p2.CacheRatio, 1e-9)
	})

	t.Run("time-dependent expressions bypass cross-refresh probe cache", func(t *testing.T) {
		timeExpr := `hour("Asia/Shanghai") >= 0 ? tier("a", p * 2 + c * 6) : tier("b", p * 1 + c * 3)`
		timeHash := billingexpr.ExprHashString(timeExpr)

		p := Pricing{ModelName: "peak-model", BillingExpr: timeExpr}
		populateReadOnlyPricingFieldsFromExpr(&p)
		require.NotNil(t, p.ModelRatio)
		assert.InDelta(t, 1.0, *p.ModelRatio, 1e-9)

		readOnlyPricingProbeCacheMu.RLock()
		_, cached := readOnlyPricingProbeCache[timeHash]
		readOnlyPricingProbeCacheMu.RUnlock()
		assert.False(t, cached, "time-dependent expressions must not be cached across pricing refreshes")
	})
}
