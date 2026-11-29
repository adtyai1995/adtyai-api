package billing_setting

const claudeSonnet4TieredExpr = `len <= 200000 ? tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15) : tier("long_context", p * 6 + cr * 0.6 + cc * 7.5 + cc1h * 12 + c * 22.5)`

func init() {
	registerBuiltinBillingExpr(map[string]string{
		// Anthropic Claude defaults (USD per 1M tokens; 5m cache write 125%, 1h cache write 200%).
		"claude-fable-5-2":           `tier("standard", p * 8 + cr * 0.2 + cc * 10 + cc1h * 16 + c * 40)`,
		"claude-opus-5-5":            `tier("standard", p * 4 + cr * 0.2 + cc * 5 + cc1h * 8 + c * 20)`,
		"claude-sonnet-5-5":          `tier("standard", p * 2 + cr * 0.1 + cc * 2.5 + cc1h * 4 + c * 10)`,
		"claude-opus-5":              `tier("standard", p * 5 + cr * 0.5 + cc * 6.25 + cc1h * 10 + c * 25)`,
		"claude-sonnet-5":            `tier("standard", p * 2 + cr * 0.2 + cc * 2.5 + cc1h * 4 + c * 10)`,
		"claude-sonnet-4-6":          claudeSonnet4TieredExpr,
		"claude-haiku-4-5-20251001":  `tier("standard", p * 1 + cr * 0.1 + cc * 1.25 + cc1h * 2 + c * 5)`,
		"claude-sonnet-4-5-20250929": claudeSonnet4TieredExpr,
		"claude-sonnet-4":            claudeSonnet4TieredExpr,
		"claude-sonnet-4-20250514":   claudeSonnet4TieredExpr,
		"claude-opus-4-5-20251101":   `tier("standard", p * 5 + cr * 0.5 + cc * 6.25 + cc1h * 10 + c * 25)`,
		"claude-opus-4-6":            `tier("standard", p * 5 + cr * 0.5 + cc * 6.25 + cc1h * 10 + c * 25)`,
		"claude-opus-4-7":            `tier("standard", p * 5 + cr * 0.5 + cc * 6.25 + cc1h * 10 + c * 25)`,
		"claude-opus-4-8":            `tier("standard", p * 5 + cr * 0.5 + cc * 6.25 + cc1h * 10 + c * 25)`,
		"claude-opus-4-20250514":     `tier("standard", p * 15 + cr * 1.5 + cc * 18.75 + cc1h * 30 + c * 75)`,
		"claude-opus-4-1-20250805":   `tier("standard", p * 15 + cr * 1.5 + cc * 18.75 + cc1h * 30 + c * 75)`,
		"claude-3-7-sonnet-20250219": `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15)`,
		"claude-3-5-sonnet-20241022": `tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15)`,
		"claude-3-5-haiku-20241022":  `tier("standard", p * 0.8 + cr * 0.08 + cc * 1 + cc1h * 1.6 + c * 4)`,
	})
}
