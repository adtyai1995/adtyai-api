package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenRouterSyncRejectsUnboundedPriceFields(t *testing.T) {
	for _, field := range []string{"prompt", "completion", "input_cache_read", "input_cache_write"} {
		for _, value := range []string{"1e1000", "1e-1000", "1e1000000000", "1e-1000000000", strings.Repeat("9", 140)} {
			t.Run(field+"/"+value[:min(len(value), 16)], func(t *testing.T) {
				pricing := map[string]string{"prompt": "0.000003", "completion": "0.000015"}
				pricing[field] = value
				body, err := common.Marshal(map[string]any{"data": []any{
					map[string]any{"id": "bad-model", "pricing": pricing},
					map[string]any{"id": "valid-model", "pricing": map[string]string{"prompt": "3e-6", "completion": "1.5e-5", "input_cache_read": "3e-7", "input_cache_write": "3.75e-6"}},
				}})
				require.NoError(t, err)
				entries, err := convertOpenRouterToBillingExprs(strings.NewReader(string(body)))
				require.NoError(t, err)
				assert.NotContains(t, entries, "bad-model", "unsafe fields must reject the entry before decimal rescaling, including optional cache prices")
				assert.Equal(t, `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + c * 15)`, entries["valid-model"].Expr)
			})
		}
	}
}

func TestRatioSyncValidationNoCachePollutionAndCacheWriteMapping(t *testing.T) {
	t.Run("NewAPI ratio_config and pricing formats reject negative/task/invalid exprs without polluting cache", func(t *testing.T) {
		billingexpr.InvalidateCache()
		t.Cleanup(billingexpr.InvalidateCache)
		require.Equal(t, 0, billingexpr.CacheLen())

		ratioConfigPayload := `{
			"success": true,
			"data": {
				"billing_mode": {
					"valid-model": "tiered_expr",
					"neg-model": "tiered_expr",
					"task-model": "tiered_expr",
					"bad-syntax": "tiered_expr"
				},
				"billing_expr": {
					"valid-model": "tier(\"standard\", p * 2 + c * 8)",
					"neg-model": "tier(\"bad\", p * -1 + c * 2)",
					"task-model": "tier(\"task\", u(\"seconds\") * 0.4)",
					"bad-syntax": "p +"
				},
				"model_ratio": {
					"neg-model": 1.5
				},
				"completion_ratio": {
					"neg-model": 4
				}
			}
		}`
		entries1, err := convertNewAPIToBillingExprs(strings.NewReader(ratioConfigPayload))
		require.NoError(t, err)
		assert.Equal(t, `tier("standard", p * 2 + c * 8)`, entries1["valid-model"].Expr)
		assert.Equal(t, `tier("standard", p * 3 + c * 12)`, entries1["neg-model"].Expr, "invalid expr must fall back rather than adopting negative expr")
		_, hasTask := entries1["task-model"]
		assert.False(t, hasTask, "task usage variable expression must be rejected")
		_, hasBad := entries1["bad-syntax"]
		assert.False(t, hasBad, "syntax error expression must be rejected")
		assert.Equal(t, 0, billingexpr.CacheLen(), "ratio_sync must not pollute global compiled-expression cache")

		pricingPayload := `{
			"success": true,
			"data": [
				{"model_name": "valid-list", "billing_mode": "tiered_expr", "billing_expr": "tier(\"standard\", p * 1 + c * 4)"},
				{"model_name": "neg-list", "billing_mode": "tiered_expr", "billing_expr": "tier(\"bad\", p * 1 + cr * -5 + c * 4)"},
				{"model_name": "task-list", "quota_type": 1, "model_price": 0, "billing_mode": "tiered_expr", "billing_expr": "tier(\"task\", u(\"seconds\") * 0.2)"},
				{"model_name": "broken-zero-price", "quota_type": 1, "model_price": 0, "billing_mode": "tiered_expr", "billing_expr": "p +"}
			]
		}`
		entries2, err := convertNewAPIToBillingExprs(strings.NewReader(pricingPayload))
		require.NoError(t, err)
		assert.Equal(t, `tier("standard", p * 1 + c * 4)`, entries2["valid-list"].Expr)
		_, hasNegList := entries2["neg-list"]
		assert.False(t, hasNegList)
		_, hasTaskList := entries2["task-list"]
		assert.False(t, hasTaskList, "task expr with legacy quota_type=1, model_price=0 must never fall back to fixed(0)")
		_, hasBrokenZero := entries2["broken-zero-price"]
		assert.False(t, hasBrokenZero, "broken tiered_expr with legacy model_price=0 must never fall back to fixed(0)")
		assert.Equal(t, 0, billingexpr.CacheLen(), "pricing list sync must not pollute global compiled-expression cache")
	})

	t.Run("OpenRouter sync maps input_cache_write to cc", func(t *testing.T) {
		orPayload := `{
			"data": [
				{
					"id": "anthropic/claude-sonnet-4",
					"pricing": {
						"prompt": "0.000003",
						"completion": "0.000015",
						"input_cache_read": "0.0000003",
						"input_cache_write": "0.00000375"
					}
				},
				{
					"id": "openai/gpt-4.1",
					"pricing": {
						"prompt": "0.000002",
						"completion": "0.000008",
						"input_cache_read": "0.0000005"
					}
				}
			]
		}`
		entries, err := convertOpenRouterToBillingExprs(strings.NewReader(orPayload))
		require.NoError(t, err)
		assert.Equal(t, `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + c * 15)`, entries["anthropic/claude-sonnet-4"].Expr)
		assert.Equal(t, `tier("standard", p * 2 + cr * 0.5 + c * 8)`, entries["openai/gpt-4.1"].Expr)
	})

	t.Run("models.dev sync maps cost.cache_write to cc", func(t *testing.T) {
		modelsDevPayload := `{
			"anthropic": {
				"models": {
					"claude-sonnet-4": {
						"cost": {
							"input": 3,
							"output": 15,
							"cache_read": 0.3,
							"cache_write": 3.75
						}
					}
				}
			}
		}`
		entries, err := convertModelsDevToBillingExprs(strings.NewReader(modelsDevPayload))
		require.NoError(t, err)
		assert.Equal(t, `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + c * 15)`, entries["claude-sonnet-4"].Expr)
	})
}
