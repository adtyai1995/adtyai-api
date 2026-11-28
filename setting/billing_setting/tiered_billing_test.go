package billing_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllBuiltinBillingExprsPassSmokeTest(t *testing.T) {
	builtins := GetBuiltinBillingExprCopy()
	require.Greater(t, len(builtins), 100, "all consolidated built-in billing expressions must be registered")

	for model, expr := range builtins {
		t.Run(model, func(t *testing.T) {
			require.NoError(t, SmokeTestExpr(expr), "builtin expression for %s failed smoke test: %s", model, expr)
		})
	}
}

func TestTaskExprGuardsRejectChatQuantities(t *testing.T) {
	schema := map[string]jsplugin.UsageFieldSchema{
		"seconds": {Type: "number", Unit: "second"},
		"resolution": {
			Enum: []string{"720p", "1080p"},
		},
	}

	// P0-1: chat token/image variables must be rejected across TaskExprCompatible, TaskPriceExpr, and SmokeTestTaskExpr.
	for _, bad := range []string{
		`p * 2 + c * 8`,
		`image_count * 0.04`,
		`u("seconds") * 0.1 + p * 0.01`,
		`len > 128000 ? 1 : 0.5`,
	} {
		assert.False(t, TaskExprCompatible(bad, schema), "TaskExprCompatible should reject %q", bad)
		assert.False(t, TaskPriceExpr(bad, true, false), "TaskPriceExpr should reject %q", bad)
		assert.False(t, TaskPriceExpr(bad, false, false), "TaskPriceExpr should reject %q", bad)
		assert.Error(t, SmokeTestTaskExpr(bad, schema), "SmokeTestTaskExpr should reject %q", bad)
	}

	// Valid task expressions using declared usage facts pass all guards.
	valid := `u("resolution") == "1080p" ? u("seconds") * 0.1 : u("seconds") * 0.05`
	assert.True(t, TaskExprCompatible(valid, schema))
	assert.True(t, TaskPriceExpr(valid, false, true))
	assert.True(t, TaskPriceExpr(valid, true, true))
	require.NoError(t, SmokeTestTaskExpr(valid, schema))

	// Constant expression without u() is accepted only when not shared with a chat relay model or when explicitly overridden.
	assert.True(t, TaskPriceExpr(`0.05`, false, false))
	assert.False(t, TaskPriceExpr(`0.05`, false, true))
	assert.True(t, TaskPriceExpr(`0.05`, true, true))
}

func TestAdminExplicitRatioOverrideWinsOverBuiltinTieredExpr(t *testing.T) {
	const model = "gpt-4o"
	origModelRatioJSON := ratio_setting.ModelRatio2JSONString()
	origModes := billingSetting.BillingMode.ReadAll()
	origExprs := billingSetting.BillingExpr.ReadAll()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateModelRatioByJSONString(origModelRatioJSON)
		billingSetting.BillingMode.ReplaceAll(origModes)
		billingSetting.BillingExpr.ReplaceAll(origExprs)
	})

	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{}`))
	billingSetting.BillingMode.ReplaceAll(map[string]string{})
	billingSetting.BillingExpr.ReplaceAll(map[string]string{})

	assert.Equal(t, BillingModeTieredExpr, GetBillingMode(model))
	expr, ok := GetBillingExpr(model)
	require.True(t, ok)
	assert.NotEmpty(t, expr)

	// Explicit administrator ratio override falls back to ratio mode when billing_mode is not explicitly pinned.
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1.5}`))
	assert.Equal(t, BillingModeRatio, GetBillingMode(model))
}
