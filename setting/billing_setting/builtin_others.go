package billing_setting

func init() {
	registerBuiltinBillingExpr(map[string]string{
		// DeepSeek active chat / reasoning models (official USD per 1M tokens).
		"deepseek-chat":     `tier("standard", p * 0.28 + cr * 0.028 + c * 0.42)`,
		"deepseek-reasoner": `tier("standard", p * 0.28 + cr * 0.028 + c * 0.42)`,

		// Alibaba Qwen (Bailian active models, RMB converted at USD2RMB=7.3).
		"qwen-turbo":                   `tier("standard", p * 0.0410958904 + c * 0.0821917808)`,
		"qwen-plus":                    `tier("standard", p * 0.1095890411 + c * 0.2739726027)`,
		"qwen-max":                     `tier("standard", p * 0.3287671233 + c * 1.3150684932)`,
		"qwen3.8-flash":                `tier("standard", p * 0.1095890411 + cr * 0.0109589041 + cc * 0.1369863014 + c * 0.3698630137)`,
		"qwen3.7-text-embedding":       `tier("standard", p * 0.0684931507 + c * 0.0684931507)`,
		"qwen3.7-text-embedding-flash": `tier("standard", p * 0.0171232877 + c * 0.0171232877)`,
		"text-embedding-v1":            `tier("standard", p * 0.1 + c * 0.1)`,

		// xAI Grok (official USD per 1M tokens / per image).
		"grok-3":                 `tier("standard", p * 3 + c * 15)`,
		"grok-3-beta":            `tier("standard", p * 3 + c * 15)`,
		"grok-3-mini":            `tier("standard", p * 0.3 + c * 0.5)`,
		"grok-3-mini-beta":       `tier("standard", p * 0.3 + c * 0.5)`,
		"grok-3-fast-beta":       `tier("standard", p * 5 + c * 25)`,
		"grok-3-mini-fast-beta":  `tier("standard", p * 0.6 + c * 4)`,
		"grok-2":                 `tier("standard", p * 2 + c * 10)`,
		"grok-2-1212":            `tier("standard", p * 2 + c * 10)`,
		"grok-2-vision":          `tier("standard", p * 2 + c * 10)`,
		"grok-2-vision-1212":     `tier("standard", p * 2 + c * 10)`,
		"grok-beta":              `tier("standard", p * 5 + c * 15)`,
		"grok-vision-beta":       `tier("standard", p * 5 + c * 15)`,
		"grok-imagine-image-2.0": `tier("image", fixed(0.04)) * image_count`,

		// Midjourney per-request actions (19 built-in fixed-price expressions).
		"mj_video":          `tier("request", fixed(0.8))`,
		"mj_imagine":        `tier("request", fixed(0.1))`,
		"mj_edits":          `tier("request", fixed(0.1))`,
		"mj_variation":      `tier("request", fixed(0.1))`,
		"mj_reroll":         `tier("request", fixed(0.1))`,
		"mj_blend":          `tier("request", fixed(0.1))`,
		"mj_modal":          `tier("request", fixed(0.1))`,
		"mj_zoom":           `tier("request", fixed(0.1))`,
		"mj_shorten":        `tier("request", fixed(0.1))`,
		"mj_high_variation": `tier("request", fixed(0.1))`,
		"mj_low_variation":  `tier("request", fixed(0.1))`,
		"mj_pan":            `tier("request", fixed(0.1))`,
		"mj_inpaint":        `tier("request", fixed(0))`,
		"mj_custom_zoom":    `tier("request", fixed(0))`,
		"mj_describe":       `tier("request", fixed(0.05))`,
		"mj_upscale":        `tier("request", fixed(0.05))`,
		"mj_upload":         `tier("request", fixed(0.05))`,
		"swap_face":         `tier("request", fixed(0.05))`,
		"mj_swap_face":      `tier("request", fixed(0.05))`,
	})
}
