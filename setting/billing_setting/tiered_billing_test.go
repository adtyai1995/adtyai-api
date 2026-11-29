package billing_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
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

func TestAdminDBBillingExprOverrideWinsOverBuiltin(t *testing.T) {
	const model = "gpt-4o"
	origModes := billingSetting.BillingMode.ReadAll()
	origExprs := billingSetting.BillingExpr.ReadAll()
	t.Cleanup(func() {
		billingSetting.BillingMode.ReplaceAll(origModes)
		billingSetting.BillingExpr.ReplaceAll(origExprs)
	})

	billingSetting.BillingMode.ReplaceAll(map[string]string{})
	billingSetting.BillingExpr.ReplaceAll(map[string]string{})

	assert.Equal(t, BillingModeTieredExpr, GetBillingMode(model))
	builtinExpr, ok := GetBillingExpr(model)
	require.True(t, ok)
	assert.NotEmpty(t, builtinExpr)

	// Plan A single-track: DB BillingExpr overrides the built-in expression.
	const customExpr = `tier("custom", p * 9 + c * 18)`
	billingSetting.BillingExpr.ReplaceAll(map[string]string{model: customExpr})
	got, ok := GetBillingExpr(model)
	require.True(t, ok)
	assert.Equal(t, customExpr, got)
	assert.Equal(t, BillingModeTieredExpr, GetBillingMode(model))
}

func TestBuiltinPricingFixesAndCoverage(t *testing.T) {
	evalUSD := func(t *testing.T, model string, params billingexpr.TokenParams) float64 {
		t.Helper()
		expr, ok := GetBuiltinBillingExpr(model)
		require.True(t, ok, "missing builtin expression for %s", model)
		if params.Len == 0 {
			params.Len = params.P + params.CR + params.CC + params.AI + params.Img
		}
		cost, _, err := billingexpr.RunExpr(expr, params)
		require.NoError(t, err, "RunExpr failed for %s (%s)", model, expr)
		return cost / 1_000_000
	}

	// D2-01: fixed output prices on gpt-4.1*, gpt-4o-mini-tts token billing, and grok-*.
	assert.InDelta(t, 10.0, evalUSD(t, "gpt-4.1", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 2.0, evalUSD(t, "gpt-4.1-mini", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 12.6, evalUSD(t, "gpt-4o-mini-tts", billingexpr.TokenParams{P: 1_000_000, AO: 1_000_000}), 1e-6)
	assert.InDelta(t, 18.0, evalUSD(t, "grok-3-beta", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 0.8, evalUSD(t, "grok-3-mini-beta", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 30.0, evalUSD(t, "grok-3-fast-beta", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 4.6, evalUSD(t, "grok-3-mini-fast-beta", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 12.0, evalUSD(t, "grok-2", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)

	// D2-08: >200K long-context tiers, cache pricing, and newly added default models.
	assert.InDelta(t, 1.125, evalUSD(t, "gemini-2.5-pro", billingexpr.TokenParams{P: 100_000, C: 100_000}), 1e-6)
	assert.InDelta(t, 2.25, evalUSD(t, "gemini-2.5-pro", billingexpr.TokenParams{P: 300_000, C: 100_000}), 1e-6)
	assert.InDelta(t, 1.8, evalUSD(t, "claude-sonnet-4-6", billingexpr.TokenParams{P: 100_000, C: 100_000}), 1e-6)
	assert.InDelta(t, 4.05, evalUSD(t, "claude-sonnet-4-6", billingexpr.TokenParams{P: 300_000, C: 100_000}), 1e-6)
	assert.InDelta(t, 0.7, evalUSD(t, "deepseek-chat", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 5.5, evalUSD(t, "o4-mini", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 0.5, evalUSD(t, "gpt-4.1-nano", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 1e-6)
	assert.InDelta(t, 0.1, evalUSD(t, "mj_imagine", billingexpr.TokenParams{}), 1e-6)
	assert.InDelta(t, 0.05, evalUSD(t, "swap_face", billingexpr.TokenParams{}), 1e-6)

	// D2-03: audio variable detection works directly on built-in billingexpr.
	assert.True(t, ModelUsesAudioInput("gpt-4o-transcribe"))
	assert.True(t, ModelUsesAudioOutput("gpt-4o-mini-tts"))
	assert.False(t, ModelUsesAudioInput("gpt-4.1"))

	// D2-10: pruned-channel antique models removed; qwen-plus updated from legacy $20/$20.
	for _, removed := range []string{"ERNIE-3.5-8K", "chatglm_pro", "SparkDesk", "command-r", "yi-large"} {
		_, ok := GetBuiltinBillingExpr(removed)
		assert.False(t, ok, "pruned-channel model %s should have been removed", removed)
	}
	assert.Less(t, evalUSD(t, "qwen-plus", billingexpr.TokenParams{P: 1_000_000, C: 1_000_000}), 2.0)
}

func TestBuiltinModerationLegacyImagesLookupAndSmokeNoCachePollution(t *testing.T) {
	// P1-8: default moderation models are free fixed(0).
	for _, mod := range []string{"omni-moderation-latest", "text-moderation-latest", "text-moderation-stable"} {
		expr, ok := GetBuiltinBillingExpr(mod)
		require.True(t, ok, "missing builtin expr for %s", mod)
		cost, trace, err := billingexpr.RunExpr(expr, billingexpr.TokenParams{P: 1000, Len: 1000})
		require.NoError(t, err)
		assert.Equal(t, billingexpr.BillingUnitRequest, trace.BillingUnit)
		assert.Equal(t, 0.0, cost)
	}

	// P1-8: gpt-image-1 official token rates ($5 text, $1.25 cached text, $10 img, $2.5 cached img, $40 output).
	gptImgExpr, ok := GetBuiltinBillingExpr("gpt-image-1")
	require.True(t, ok)
	cost, _, err := billingexpr.RunExpr(gptImgExpr, billingexpr.TokenParams{
		P: 200_000, CR: 100_000, Img: 300_000, ImgCR: 100_000, C: 100_000, Len: 700_000,
	})
	require.NoError(t, err)
	// 0.2*5 + 0.1*1.25 + 0.3*10 + 0.1*2.5 + 0.1*40 = 1 + 0.125 + 3 + 0.25 + 4 = 8.375 USD
	assert.InDelta(t, 8.375, cost/1_000_000, 1e-9)

	// P1-8: dall-e-3 official size x quality matrix and image_count multiplier.
	dalle3Expr, ok := GetBuiltinBillingExpr("dall-e-3")
	require.True(t, ok)
	two := 2
	for _, tc := range []struct {
		name    string
		body    string
		count   *int
		wantUSD float64
	}{
		{name: "standard 1024x1024", body: `{"size":"1024x1024","quality":"standard"}`, wantUSD: 0.04},
		{name: "standard 1024x1792", body: `{"size":"1024x1792","quality":"standard"}`, wantUSD: 0.08},
		{name: "hd 1024x1024", body: `{"size":"1024x1024","quality":"hd"}`, wantUSD: 0.08},
		{name: "hd 1792x1024", body: `{"size":"1792x1024","quality":"hd"}`, wantUSD: 0.12},
		{name: "hd 1792x1024 x2", body: `{"size":"1792x1024","quality":"hd"}`, count: &two, wantUSD: 0.24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, trace, runErr := billingexpr.RunExprWithRequest(dalle3Expr, billingexpr.TokenParams{}, billingexpr.RequestInput{
				Body:       []byte(tc.body),
				ImageCount: tc.count,
			})
			require.NoError(t, runErr)
			assert.Equal(t, billingexpr.BillingUnitRequest, trace.BillingUnit)
			assert.InDelta(t, tc.wantUSD, c/1_000_000, 1e-9)
		})
	}

	// P3-3: GetBillingExpr and GetBuiltinBillingExpr both prefer exact match before wildcard.
	const exactModel = "gemini-2.5-pro-thinking-1024"
	const wildcardModel = "gemini-2.5-pro-thinking-*"
	origExprs := billingSetting.BillingExpr.ReadAll()
	origExact, hadExact := builtinBillingExpr[exactModel]
	origWildcard, hadWildcard := builtinBillingExpr[wildcardModel]
	t.Cleanup(func() {
		billingSetting.BillingExpr.ReplaceAll(origExprs)
		if hadExact {
			builtinBillingExpr[exactModel] = origExact
		} else {
			delete(builtinBillingExpr, exactModel)
		}
		if hadWildcard {
			builtinBillingExpr[wildcardModel] = origWildcard
		} else {
			delete(builtinBillingExpr, wildcardModel)
		}
	})

	billingSetting.BillingExpr.ReplaceAll(map[string]string{})
	builtinBillingExpr[exactModel] = `tier("builtin_exact", p * 3 + c * 12)`
	builtinBillingExpr[wildcardModel] = `tier("builtin_wildcard", p * 9 + c * 18)`

	gotBuiltin, ok := GetBuiltinBillingExpr(exactModel)
	require.True(t, ok)
	assert.Equal(t, builtinBillingExpr[exactModel], gotBuiltin)

	gotEffective, ok := GetBillingExpr(exactModel)
	require.True(t, ok)
	assert.Equal(t, builtinBillingExpr[exactModel], gotEffective, "exact builtin must beat wildcard builtin")

	// DB wildcard overrides builtin; DB exact overrides DB wildcard.
	billingSetting.BillingExpr.ReplaceAll(map[string]string{
		wildcardModel: `tier("db_wildcard", p * 5 + c * 10)`,
	})
	gotEffective, ok = GetBillingExpr(exactModel)
	require.True(t, ok)
	assert.Equal(t, `tier("db_wildcard", p * 5 + c * 10)`, gotEffective)

	billingSetting.BillingExpr.ReplaceAll(map[string]string{
		wildcardModel: `tier("db_wildcard", p * 5 + c * 10)`,
		exactModel:    `tier("db_exact", p * 7 + c * 14)`,
	})
	gotEffective, ok = GetBillingExpr(exactModel)
	require.True(t, ok)
	assert.Equal(t, `tier("db_exact", p * 7 + c * 14)`, gotEffective)

	// P2-12: SmokeTestExpr rejects negative costs and u() calls without writing to global cache.
	billingexpr.InvalidateCache()
	require.Equal(t, 0, billingexpr.CacheLen())
	require.NoError(t, SmokeTestExpr(`tier("ok", p * 1.5 + c * 3)`))
	require.Error(t, SmokeTestExpr(`tier("neg_p", p * -1 + c * 1)`))
	require.Error(t, SmokeTestExpr(`tier("neg_cc", p * 1 + cc * -2 + c * 1)`))
	require.Error(t, SmokeTestExpr(`tier("task_u", u("seconds") * 0.4)`))
	require.Error(t, SmokeTestExpr(`tier("dyn_u", u(param("k")) * 0.4)`))
	assert.Equal(t, 0, billingexpr.CacheLen(), "SmokeTestExpr must not pollute global compiled cache")
}
