package billingexpr

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/expr-lang/expr/parser"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestRequestInputsRequireLiteralPaths(t *testing.T) {
	for _, source := range []string{
		`tier("base", p * (param("dur" + "ation") == 10 ? 2 : 1))`,
		`tier("base", p * (header("X-" + "Tier") == "vip" ? 2 : 1))`,
		`tier("base", p * (param(header("X-Path")) == 10 ? 2 : 1))`,
		`false ? tier("skip", p * (param("a" + "b") == 1 ? 2 : 1)) : tier("base", p)`,
	} {
		t.Run(source, func(t *testing.T) {
			require.Error(t, ValidateExpr(source), "request input paths must be statically freezable, including unreachable branches")
		})
	}
	const source = `tier("base", p * (param("duration") == 10 && header("X-Tier") == "vip" ? 2 : 1))`
	require.NoError(t, ValidateExpr(source))
	headers, params, err := FreezeRequestInputs(source, "", RequestInput{
		Body:    []byte(`{"duration":10,"prompt":"do not persist"}`),
		Headers: map[string]string{"X-Tier": "vip", "X-Unused": "do not persist"},
	})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"x-tier": "vip"}, headers)
	require.Equal(t, map[string]any{"duration": float64(10)}, params)
}

type testEmbeddedMeta struct {
	Promoted string `json:"promoted"`
}

type testPricingStruct struct {
	testEmbeddedMeta
	Name        string          `expr:"model_name" json:"json_name"`
	TierFactor  decimal.Decimal `json:"tier_factor"`
	FloatRate   float64         `json:"float_rate"`
	IntRate     int             `json:"int_rate"`
	Hidden      string          `expr:"-"`
	secret      string
	DangerousFn func() string
}

func (t testPricingStruct) SecretMethod() string {
	return "must-never-be-called"
}

func (t *testPricingStruct) PtrMethod() int {
	return 999
}

func evalParsedForTest(t *testing.T, src string, env *decimalEvalEnv) (any, error) {
	t.Helper()
	tree, err := parser.Parse(src)
	require.NoError(t, err)
	if env == nil {
		env = &decimalEvalEnv{}
	}
	env.src = src
	if env.trace == nil {
		env.trace = &TraceResult{}
	}
	return evalNode(tree.Node, env)
}

func TestEvalDecimalMemberAccessAndOptionalChaining(t *testing.T) {
	t.Run("map dot and bracket access with missing key returning nil", func(t *testing.T) {
		env := &decimalEvalEnv{
			extras: map[string]any{
				"meta": map[string]any{
					"foo": "bar",
					"num": 1.25,
				},
				"extra": map[string]any{
					"x": 42,
				},
				"decMap": map[string]decimal.Decimal{
					"rate": decimal.RequireFromString("0.1"),
				},
				"floatMap": map[string]float64{
					"rate": 0.2,
				},
				"intMap": map[string]int{
					"count": 3,
				},
				"numKeyMap": map[int]string{
					1: "one",
				},
			},
		}

		v, err := evalParsedForTest(t, `meta.foo`, env)
		require.NoError(t, err)
		require.Equal(t, "bar", v)

		v, err = evalParsedForTest(t, `extra["x"]`, env)
		require.NoError(t, err)
		require.Equal(t, decimal.NewFromInt(42), v)

		v, err = evalParsedForTest(t, `meta.missing == nil`, env)
		require.NoError(t, err)
		require.Equal(t, true, v)

		v, err = evalParsedForTest(t, `decMap.rate + floatMap.rate`, env)
		require.NoError(t, err)
		d, ok := v.(decimal.Decimal)
		require.True(t, ok)
		require.True(t, d.Equal(decimal.RequireFromString("0.3")), "got %s", d.String())

		v, err = evalParsedForTest(t, `intMap["count"] * meta.num`, env)
		require.NoError(t, err)
		d, ok = v.(decimal.Decimal)
		require.True(t, ok)
		require.True(t, d.Equal(decimal.RequireFromString("3.75")), "got %s", d.String())

		v, err = evalParsedForTest(t, `numKeyMap[1]`, env)
		require.NoError(t, err)
		require.Equal(t, "one", v)
	})

	t.Run("optional chaining and nil coalescing", func(t *testing.T) {
		envNil := &decimalEvalEnv{
			extras: map[string]any{
				"extra": nil,
			},
		}
		v, err := evalParsedForTest(t, `extra?.nested?.val ?? 0`, envNil)
		require.NoError(t, err)
		require.True(t, v.(decimal.Decimal).IsZero())

		envMidNil := &decimalEvalEnv{
			extras: map[string]any{
				"extra": map[string]any{
					"nested": nil,
				},
			},
		}
		v, err = evalParsedForTest(t, `extra?.nested?.val ?? 0`, envMidNil)
		require.NoError(t, err)
		require.True(t, v.(decimal.Decimal).IsZero())

		envChainNonOptAfterOpt := &decimalEvalEnv{
			extras: map[string]any{
				"extra": nil,
			},
		}
		v, err = evalParsedForTest(t, `extra?.nested.val ?? 7`, envChainNonOptAfterOpt)
		require.NoError(t, err)
		require.Equal(t, decimal.NewFromInt(7), v)

		envPresent := &decimalEvalEnv{
			extras: map[string]any{
				"extra": map[string]any{
					"nested": map[string]any{
						"val": 2.5,
					},
				},
			},
		}
		v, err = evalParsedForTest(t, `extra?.nested?.val ?? 0`, envPresent)
		require.NoError(t, err)
		require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("2.5")))

		// Non-nil zero value should NOT fall through to RHS of ??
		envZero := &decimalEvalEnv{
			extras: map[string]any{
				"extra": map[string]any{
					"nested": map[string]any{
						"val": 0,
					},
				},
			},
		}
		v, err = evalParsedForTest(t, `extra?.nested?.val ?? 9`, envZero)
		require.NoError(t, err)
		require.True(t, v.(decimal.Decimal).IsZero())
	})

	t.Run("slice array indexing and slicing", func(t *testing.T) {
		env := &decimalEvalEnv{
			extras: map[string]any{
				"tags":  []string{"alpha", "beta", "gamma"},
				"items": []any{10, 20, 30},
				"arr":   [3]int{7, 8, 9},
				"label": "abcdef",
			},
		}

		v, err := evalParsedForTest(t, `tags[0]`, env)
		require.NoError(t, err)
		require.Equal(t, "alpha", v)

		v, err = evalParsedForTest(t, `tags[-1]`, env)
		require.NoError(t, err)
		require.Equal(t, "gamma", v)

		v, err = evalParsedForTest(t, `arr[1]`, env)
		require.NoError(t, err)
		require.Equal(t, decimal.NewFromInt(8), v)

		v, err = evalParsedForTest(t, `len(items)`, env)
		require.NoError(t, err)
		require.Equal(t, decimal.NewFromInt(3), v)

		v, err = evalParsedForTest(t, `label[1:4]`, env)
		require.NoError(t, err)
		require.Equal(t, "bcd", v)

		v, err = evalParsedForTest(t, `len(tags[1:])`, env)
		require.NoError(t, err)
		require.Equal(t, decimal.NewFromInt(2), v)

		_, err = evalParsedForTest(t, `tags[99]`, env)
		require.Error(t, err)
	})
}

func TestEvalDecimalOperatorsAndBuiltins(t *testing.T) {
	env := &decimalEvalEnv{
		extras: map[string]any{
			"model": "gpt-6.1-sol",
			"items": []any{"a", "b", "c"},
			"nums":  []float64{0.1, 0.2, 0.3},
		},
	}

	v, err := evalParsedForTest(t, `model in ["gpt-6.1-sol", "b"]`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `model not in ["a", "b"]`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `"x" in {x: 1, y: 2}`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `({a: 1, b: 2})["b"]`, env)
	require.NoError(t, err)
	require.Equal(t, decimal.NewFromInt(2), v)

	v, err = evalParsedForTest(t, `model contains "6.1"`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `model startsWith "gpt-"`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `model endsWith "-sol"`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `model matches "^gpt-[0-9]+\\.[0-9]+"`, env)
	require.NoError(t, err)
	require.Equal(t, true, v)

	v, err = evalParsedForTest(t, `lower(upper(trim("  AbC  ")))`, env)
	require.NoError(t, err)
	require.Equal(t, "abc", v)

	v, err = evalParsedForTest(t, `int(3.9) + float("0.1") + float("0.2")`, env)
	require.NoError(t, err)
	require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("3.3")))

	v, err = evalParsedForTest(t, `string(round(1.235, 2))`, env)
	require.NoError(t, err)
	require.Equal(t, "1.24", v)

	v, err = evalParsedForTest(t, `min(nums) + max(nums)`, env)
	require.NoError(t, err)
	require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("0.4")))

	v, err = evalParsedForTest(t, `abs(-2.5) + ceil(1.1) + floor(1.9)`, env)
	require.NoError(t, err)
	require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("5.5")))
}

func TestEvalDecimalStructSafetyAndPrecision(t *testing.T) {
	item := &testPricingStruct{
		testEmbeddedMeta: testEmbeddedMeta{Promoted: "ok"},
		Name:             "claude-sonnet",
		TierFactor:       decimal.RequireFromString("0.1"),
		FloatRate:        0.2,
		IntRate:          3,
		Hidden:           "nope",
		secret:           "private",
		DangerousFn:      func() string { return "boom" },
	}
	env := &decimalEvalEnv{
		vars: map[string]decimal.Decimal{
			"p": decimal.NewFromInt(1000),
		},
		extras: map[string]any{
			"cfg":    item,
			"nilCfg": (*testPricingStruct)(nil),
		},
	}

	// expr tag lookup
	v, err := evalParsedForTest(t, `cfg.model_name`, env)
	require.NoError(t, err)
	require.Equal(t, "claude-sonnet", v)

	// json tag lookup & decimal precision: 0.1 + 0.2 == 0.3 exactly
	v, err = evalParsedForTest(t, `(cfg.tier_factor + cfg.float_rate) * p`, env)
	require.NoError(t, err)
	require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("300")), "got %v", v)

	// promoted embedded field lookup
	v, err = evalParsedForTest(t, `cfg.promoted`, env)
	require.NoError(t, err)
	require.Equal(t, "ok", v)

	// nil struct pointer optional access
	v, err = evalParsedForTest(t, `nilCfg?.tier_factor ?? 1.5`, env)
	require.NoError(t, err)
	require.True(t, v.(decimal.Decimal).Equal(decimal.RequireFromString("1.5")))

	// Safety: MUST reject method calls, unexported fields, expr:"-" fields, and func fields.
	_, err = evalParsedForTest(t, `cfg.SecretMethod()`, env)
	require.Error(t, err)

	_, err = evalParsedForTest(t, `cfg.PtrMethod()`, env)
	require.Error(t, err)

	_, err = evalParsedForTest(t, `cfg.SecretMethod`, env)
	require.Error(t, err)

	_, err = evalParsedForTest(t, `cfg.secret`, env)
	require.Error(t, err)

	_, err = evalParsedForTest(t, `cfg.Hidden`, env)
	require.Error(t, err)

	_, err = evalParsedForTest(t, `cfg.DangerousFn`, env)
	require.Error(t, err)
}

func TestRunExprWithRequestMemberNodeAndParamAccess(t *testing.T) {
	exprStr := `(param("stream_options")?.include_usage ?? false) ? tier("stream", p * 2 + c * 4) : tier("base", p * 1 + c * 2)`

	cost, trace, err := RunExprWithRequest(exprStr, TokenParams{P: 1000, C: 500}, RequestInput{
		Body: []byte(`{"stream_options":{"include_usage":true},"messages":[{"role":"user"}]}`),
	})
	require.NoError(t, err)
	require.Equal(t, "stream", trace.MatchedTier)
	require.True(t, trace.CostDec.Equal(decimal.NewFromInt(4000)), "got %s", trace.CostDec.String())
	require.InDelta(t, 4000.0, cost, 1e-9)

	// Empty body (as in smoke test) must cleanly take fallback branch without MemberNode error.
	_, traceEmpty, err := RunExprWithRequest(exprStr, TokenParams{P: 1000, C: 500}, RequestInput{})
	require.NoError(t, err)
	require.Equal(t, "base", traceEmpty.MatchedTier)
	require.True(t, traceEmpty.CostDec.Equal(decimal.NewFromInt(2000)))

	// Usage map nested member access via u("meta").rate
	usageExpr := `tier("task", (u("meta")?.rate ?? 0.5) * (u("count") ?? 1))`
	_, traceUsage, err := RunExprWithRequest(usageExpr, TokenParams{}, RequestInput{
		Usage: map[string]any{
			"meta":  map[string]any{"rate": 0.1},
			"count": 3,
		},
	})
	require.NoError(t, err)
	require.True(t, traceUsage.CostDec.Equal(decimal.RequireFromString("0.3")), "got %s", traceUsage.CostDec.String())
}

func TestFreezeRequestInputsCompactionAndErrors(t *testing.T) {
	exprStr := `header("X-Tier") == "vip" || param("opts") != nil ? tier("a", p * 2) : tier("b", p * 1)`

	// Padded JSON larger than 4096 bytes raw, but well under 4096 bytes after json.Compact.
	paddedOpts := `{"a":` + strings.Repeat(" ", 4200) + `1}`
	bodyCompactable := []byte(`{"opts":` + paddedOpts + `}`)
	headers, params, err := FreezeRequestInputs(exprStr, "", RequestInput{
		Headers: map[string]string{"x-tier": "vip"},
		Body:    bodyCompactable,
	})
	require.NoError(t, err)
	require.Equal(t, "vip", headers["x-tier"])
	require.Equal(t, map[string]any{"a": float64(1)}, params["opts"])

	// Truly oversized param (>4096 bytes even after compaction) must return error rather than dropping silently.
	oversizedVal := strings.Repeat("x", maxFrozenRequestValueBytes+10)
	bodyOversized := []byte(`{"opts":"` + oversizedVal + `"}`)
	_, _, err = FreezeRequestInputs(exprStr, "", RequestInput{
		Body: bodyOversized,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum frozen size")

	// Oversized header must return explicit error.
	_, _, err = FreezeRequestInputs(exprStr, "", RequestInput{
		Headers: map[string]string{"X-Tier": strings.Repeat("h", maxFrozenRequestValueBytes+1)},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum frozen size")

	// Oversized pre-frozen param must also return explicit error.
	_, _, err = FreezeRequestInputs(exprStr, "", RequestInput{
		FrozenParams: map[string]any{"opts": oversizedVal},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum frozen size")

	// Invalid expression must return compile error instead of silently returning nil.
	_, _, err = FreezeRequestInputs("p +", "", RequestInput{})
	require.Error(t, err)
}

func TestPowFractionalExpansionAndEqualityStepBudget(t *testing.T) {
	t.Run("pow rejects fractional precision blowup before allocation", func(t *testing.T) {
		_, _, err := RunExpr(`1.0000001 ** 32`, TokenParams{})
		require.Error(t, err)

		// Negative exponent on high-precision fraction also expands intermediate positive power.
		_, _, err = RunExpr(`1.0000001 ** -32`, TokenParams{})
		require.Error(t, err)

		// Modest fractional power stays within bounds.
		cost, _, err := RunExpr(`1.5 ** 4`, TokenParams{})
		require.NoError(t, err)
		require.InDelta(t, 5.0625, cost, 1e-9)

		// Exact 1 with trailing zeros does not trigger false precision blowup.
		cost, _, err = RunExpr(`1.0000000 ** 32`, TokenParams{})
		require.NoError(t, err)
		require.InDelta(t, 1.0, cost, 1e-9)
	})

	t.Run("exactEquality consumes evalSteps on large collections", func(t *testing.T) {
		bigA := make([]any, 200)
		bigB := make([]any, 200)
		for i := range bigA {
			rowA := make([]any, 60)
			rowB := make([]any, 60)
			for j := range rowA {
				rowA[j] = i*100 + j
				rowB[j] = i*100 + j
			}
			bigA[i] = rowA
			bigB[i] = rowB
		}
		env := &decimalEvalEnv{
			extras: map[string]any{"a": bigA, "b": bigB},
		}
		_, err := evalParsedForTest(t, `a == b`, env)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeded maximum")
	})

	t.Run("map equality consumes evalSteps", func(t *testing.T) {
		mA := make(map[string]any, 150)
		mB := make(map[string]any, 150)
		for i := 0; i < 150; i++ {
			k := string(rune('a'+(i%26))) + strings.Repeat("k", i/26+1)
			mA[k] = i
			mB[k] = i
		}
		env := &decimalEvalEnv{
			extras: map[string]any{"a": mA, "b": mB},
		}
		_, err := evalParsedForTest(t, `a == b`, env)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeded maximum")
	})
}

func TestUsedVarsAndUsedUsageKeysReturnClones(t *testing.T) {
	exprStr := `p * 2 + u("seconds") * 3`
	v1 := UsedVars(exprStr)
	require.True(t, v1["p"])
	v1["p"] = false
	v1["injected"] = true

	v2 := UsedVars(exprStr)
	require.True(t, v2["p"])
	require.False(t, v2["injected"])

	u1 := UsedUsageKeys(exprStr)
	require.True(t, u1["seconds"])
	u1["seconds"] = false
	u1["injected"] = true

	u2 := UsedUsageKeys(exprStr)
	require.True(t, u2["seconds"])
	require.False(t, u2["injected"])
}

func TestCompileFromCacheErrorOnlyAndSettlePrecision(t *testing.T) {
	require.NoError(t, CompileFromCache(`p * 1.5 + c * 2`))
	require.NoError(t, CompileFromCacheByHash(`p * 1.5 + c * 2`, ExprHashString(`p * 1.5 + c * 2`)))
	require.Error(t, CompileFromCache(`unknownVar * 2`))

	// S06-P2-01: multiplying by unit (500,000) before dividing by 1,000,000
	// preserves exact precision without premature division truncation.
	// 1 / 3 * 3 = 1/3 * 500_000 / 1_000_000 vs premature division.
	// Use a value where exprOutput / 1_000_000 would exceed default 16-digit Div precision:
	// exprOutput = 1e-12 -> Div(1e6) truncates to 0 at 16 decimal places, whereas Mul(500000).Div(1e6) = 5e-13.
	tiny := decimal.RequireFromString("0.000000000001") // 1e-12
	got := quotaConversionDecimal(tiny, &BillingSnapshot{})
	expected := decimal.RequireFromString("0.0000000000005") // 5e-13
	require.True(t, got.Equal(expected), "expected %s, got %s", expected, got)
}

func TestBoundedStringAndHasBuiltinsAndTimezoneCache(t *testing.T) {
	huge := strings.Repeat("a", maxExprStringConcatBytes+1)
	env := &decimalEvalEnv{
		extras: map[string]any{
			"hugeStr": huge,
			"hugeArr": []string{strings.Repeat("b", 40000), strings.Repeat("c", 40000)},
		},
	}

	_, err := evalParsedForTest(t, `string(hugeStr)`, env)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")

	_, err = evalParsedForTest(t, `string(hugeArr)`, env)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")

	_, err = evalParsedForTest(t, `has(hugeArr, "bbb")`, env)
	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds maximum")

	okVal, err := evalParsedForTest(t, `has(["alpha", "beta"], "alp")`, env)
	require.NoError(t, err)
	require.Equal(t, true, okVal)

	// S06-P2-03: timezone cache populates and serves repeated lookups consistently.
	tzLocationCache.Clear()
	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t1 := instantInZone(ts, "Asia/Shanghai", "")
	require.Equal(t, 20, t1.Hour())
	cached, hit := tzLocationCache.Get("Asia/Shanghai")
	require.True(t, hit)
	require.True(t, cached.ok)
	require.NotNil(t, cached.loc)

	t2 := instantInZone(ts, "Asia/Shanghai", "")
	require.Equal(t, t1.Hour(), t2.Hour())

	// Invalid timezone is also cached and falls back to Asia/Shanghai (GAP-P1-09).
	tBad := instantInZone(ts, "No/Such_Zone", "")
	require.Equal(t, 20, tBad.Hour())
	cachedBad, hitBad := tzLocationCache.Get("No/Such_Zone")
	require.True(t, hitBad)
	require.False(t, cachedBad.ok)

	// hour/weekday windows ignore a stored zone and stay on Asia/Shanghai.
	envNow := &decimalEvalEnv{now: ts}
	require.Equal(t, 20, envNow.timeInZone("UTC").Hour())
	require.Equal(t, 20, envNow.timeInZone("America/New_York").Hour())
	require.Equal(t, 20, envNow.timeInZone("Asia/Shanghai").Hour())
}

func TestUsesChatQuantities(t *testing.T) {
	chatExprs := []string{
		`p * 2 + c * 8`,
		`len > 200000 ? tier("long", p * 4) : tier("base", p * 2)`,
		`cr * 0.25 + cc * 2.5`,
		`cc1h * 4 + cc12h * 3`,
		`img * 2 + img_cr * 0.5 + img_o * 10`,
		`ai * 1 + ao * 4`,
		`image_count * 0.04`,
		`u("seconds") * 0.1 + p * 0.001`,
	}
	for _, exprStr := range chatExprs {
		require.True(t, UsesChatQuantities(exprStr), "expected chat quantities detected for %q", exprStr)
	}

	taskExprs := []string{
		`u("seconds") * 0.1`,
		`u("resolution") == "1080p" ? u("duration") * 0.08 : u("duration") * 0.04`,
		`u("units") * 0.14`,
		`0.05`,
		`len(u("tags") ?? []) * 0.02`,
	}
	for _, exprStr := range taskExprs {
		require.False(t, UsesChatQuantities(exprStr), "expected no chat quantities for %q", exprStr)
	}
}

func TestValidateExprAndCompileUncachedDoNotPolluteCache(t *testing.T) {
	InvalidateCache()
	t.Cleanup(InvalidateCache)

	require.NoError(t, CompileFromCache(`tier("cached", p * 1 + c * 2)`))
	require.Equal(t, 1, CacheLen())

	for i := range 10 {
		exprStr := `tier("uncached", p * ` + strconv.Itoa(i+2) + ` + c * 5)`
		require.NoError(t, ValidateExpr(exprStr))
		compiled, err := CompileUncached(exprStr)
		require.NoError(t, err)
		cost, trace, err := compiled.RunWithRequest(TokenParams{P: 1000, C: 200}, RequestInput{})
		require.NoError(t, err)
		require.Equal(t, "uncached", trace.MatchedTier)
		require.InDelta(t, float64((i+2)*1000+5*200), cost, 1e-9)
	}
	require.Equal(t, 1, CacheLen(), "ValidateExpr and CompileUncached must not insert into global FIFO cache")

	require.Error(t, ValidateExpr(`p +`))
	_, err := CompileUncached(`tier("bad", fixed(-1))`)
	require.Error(t, err)
	require.Equal(t, 1, CacheLen())
}

func TestComputeTieredQuotaMinOneQuotaClamp(t *testing.T) {
	cases := []struct {
		name           string
		expr           string
		groupRatio     float64
		wantBeforeDec  string
		wantAfterQuota int
	}{
		{
			name:           "free_model_zero_stays_zero",
			expr:           `tier("free", p * 0)`,
			groupRatio:     1,
			wantBeforeDec:  "0",
			wantAfterQuota: 0,
		},
		{
			name:           "free_group_zero_stays_zero",
			expr:           `tier("paid", p * 3)`,
			groupRatio:     0,
			wantBeforeDec:  "1.5",
			wantAfterQuota: 0,
		},
		{
			name:           "positive_0_01_clamps_to_1",
			expr:           `tier("tiny", p * 0.02)`,
			groupRatio:     1,
			wantBeforeDec:  "0.01",
			wantAfterQuota: 1,
		},
		{
			name:           "positive_0_49_clamps_to_1",
			expr:           `tier("subhalf", p * 0.98)`,
			groupRatio:     1,
			wantBeforeDec:  "0.49",
			wantAfterQuota: 1,
		},
		{
			name:           "positive_0_5_rounds_to_1",
			expr:           `tier("half", p * 1)`,
			groupRatio:     1,
			wantBeforeDec:  "0.5",
			wantAfterQuota: 1,
		},
		{
			name:           "positive_1_5_rounds_to_2",
			expr:           `tier("one_half", p * 3)`,
			groupRatio:     1,
			wantBeforeDec:  "1.5",
			wantAfterQuota: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := &BillingSnapshot{
				ExprString: tc.expr,
				ExprHash:   ExprHashString(tc.expr),
				GroupRatio: tc.groupRatio,
			}
			res, err := ComputeTieredQuotaWithRequest(snap, TokenParams{P: 1, Len: 1}, RequestInput{})
			require.NoError(t, err)
			require.True(t, res.ActualQuotaBeforeGroupDec.Equal(decimal.RequireFromString(tc.wantBeforeDec)),
				"expected before-group decimal %s, got %s", tc.wantBeforeDec, res.ActualQuotaBeforeGroupDec.String())
			require.Equal(t, tc.wantAfterQuota, res.ActualQuotaAfterGroup)
		})
	}
}
