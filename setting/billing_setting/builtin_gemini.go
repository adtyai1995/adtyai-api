package billing_setting

func init() {
	registerBuiltinBillingExpr(map[string]string{
		// Google Gemini defaults (USD per 1M tokens).
		"gemini-4-hydrogen":                   `tier("standard", p * 1.5 + cr * 0.075 + c * 7.5)`,
		"gemini-4-carbon":                     `tier("standard", p * 2 + cr * 0.1 + c * 10)`,
		"gemini-4-argon":                      `tier("standard", p * 2 + cr * 0.1 + c * 10)`,
		"gemini-3.8-flash":                    `tier("standard", p * 0.75 + cr * 0.075 + c * 3.75)`,
		"gemini-3.6-flash":                    `tier("standard", p * 0.75 + cr * 0.075 + c * 3.75)`,
		"gemini-3.5-flash-lite":               `tier("standard", p * 0.3 + cr * 0.03 + c * 2.5)`,
		"gemini-robotics-er-2-preview":        `tier("standard", p * 1 + cr * 0.1 + c * 5)`,
		"gemini-2.5-pro-exp-03-25":            `tier("standard", p * 1.25 + c * 10)`,
		"gemini-2.5-pro":                      `tier("standard", p * 1.25 + c * 10)`,
		"gemini-2.5-flash-preview-04-17":      `tier("standard", p * 0.15 + ai * 1 + c * 3.5)`,
		"gemini-2.5-flash-lite-preview-06-17": `tier("standard", p * 0.1 + ai * 1 + c * 0.4)`,
		"gemini-2.5-flash":                    `tier("standard", p * 0.3 + ai * 1 + c * 2.5)`,
		"gemini-embedding-001":                `tier("standard", p * 0.15 + c * 0.6)`,
		"text-embedding-004":                  `tier("standard", p * 0.002 + c * 0.002)`,
	})
}
