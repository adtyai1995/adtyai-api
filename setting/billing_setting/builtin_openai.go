package billing_setting

func init() {
	registerBuiltinBillingExpr(map[string]string{
		// OpenAI legacy & standard chat / reasoning / audio / embedding defaults
		// (migrated from legacy ratio_setting defaults; USD per 1M tokens).
		"gpt-4o":                  `tier("standard", p * 2.5 + cr * 1.25 + c * 10)`,
		"gpt-4o-2024-08-06":       `tier("standard", p * 2.5 + cr * 1.25 + c * 10)`,
		"gpt-4o-2024-11-20":       `tier("standard", p * 2.5 + cr * 1.25 + c * 10)`,
		"gpt-4o-mini":             `tier("standard", p * 0.15 + cr * 0.075 + c * 0.6)`,
		"gpt-4o-mini-2024-07-18":  `tier("standard", p * 0.15 + cr * 0.075 + c * 0.6)`,
		"gpt-4.1":                 `tier("standard", p * 2 + cr * 0.5 + c * 4)`,
		"gpt-4.1-2025-04-14":      `tier("standard", p * 2 + cr * 0.5 + c * 4)`,
		"gpt-4.1-mini":            `tier("standard", p * 0.4 + cr * 0.1 + c * 0.8)`,
		"gpt-4.1-mini-2025-04-14": `tier("standard", p * 0.4 + cr * 0.1 + c * 0.8)`,
		"o3":                      `tier("standard", p * 2 + c * 8)`,
		"o3-2025-04-16":           `tier("standard", p * 2 + c * 8)`,
		"o3-pro":                  `tier("standard", p * 20 + c * 80)`,
		"o3-pro-2025-06-10":       `tier("standard", p * 20 + c * 80)`,
		"gpt-5":                   `tier("standard", p * 1.25 + cr * 0.125 + c * 10)`,
		"gpt-5-2025-08-07":        `tier("standard", p * 1.25 + cr * 0.125 + c * 10)`,
		"gpt-5-mini":              `tier("standard", p * 0.25 + cr * 0.025 + c * 2)`,
		"gpt-5-mini-2025-08-07":   `tier("standard", p * 0.25 + cr * 0.025 + c * 2)`,
		"gpt-5-nano":              `tier("standard", p * 0.05 + cr * 0.005 + c * 0.4)`,
		"gpt-5-nano-2025-08-07":   `tier("standard", p * 0.05 + cr * 0.005 + c * 0.4)`,
		"gpt-5.5":                 `tier("standard", p * 5 + c * 30)`,
		"gpt-5.6-sol":             `tier("standard", p * 5 + cc * 6.25 + cc12h * 12.5 + c * 30)`,
		"gpt-5.6-terra":           `tier("standard", p * 2.5 + cc * 3.125 + cc12h * 6.25 + c * 15)`,
		"gpt-5.6-luna":            `tier("standard", p * 1 + cc * 1.25 + cc12h * 2.5 + c * 6)`,
		"whisper-1":               `tier("standard", p * 30 + c * 30)`,
		"tts-1":                   `tier("standard", p * 15 + c * 15 + ao * 0)`,
		"tts-1-hd":                `tier("standard", p * 30 + c * 30 + ao * 0)`,
		"gpt-4o-mini-tts":         `tier("request", fixed(0.3))`,
		"text-embedding-3-small":  `tier("standard", p * 0.02 + c * 0.02)`,
		"text-embedding-3-large":  `tier("standard", p * 0.13 + c * 0.13)`,
		"text-embedding-ada-002":  `tier("standard", p * 0.1 + c * 0.1)`,
	})
}
