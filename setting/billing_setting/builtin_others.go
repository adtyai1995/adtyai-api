package billing_setting

func init() {
	registerBuiltinBillingExpr(map[string]string{
		// Baidu ERNIE (RMB converted at USD2RMB=7.3).
		"ERNIE-3.5-8K-0205":  `tier("standard", p * 3.2876712329 + c * 3.2876712329)`,
		"ERNIE-Bot-8K":       `tier("standard", p * 3.2876712329 + c * 3.2876712329)`,
		"ernie-light-dt-1.0": `tier("standard", p * 1.095890411 + cr * 0.1095890411 + c * 3.8356164384)`,
		"ERNIE-Lite-8K-0308": `tier("standard", p * 0.4109589041 + c * 0.8219178082)`,
		"Embedding-V1":       `tier("standard", p * 0.2739726027 + c * 0.2739726027)`,
		"bge-large-zh":       `tier("standard", p * 0.2739726027 + c * 0.2739726027)`,
		"bge-large-en":       `tier("standard", p * 0.2739726027 + c * 0.2739726027)`,
		"tao-8k":             `tier("standard", p * 0.2739726027 + c * 0.2739726027)`,

		// Zhipu GLM (RMB converted at USD2RMB=7.3).
		"chatglm_turbo":  `tier("standard", p * 0.7144 + c * 0.7144)`,
		"chatglm_pro":    `tier("standard", p * 1.4286 + c * 1.4286)`,
		"chatglm_std":    `tier("standard", p * 0.7144 + c * 0.7144)`,
		"chatglm_lite":   `tier("standard", p * 0.2858 + c * 0.2858)`,
		"glm-5.3":        `tier("standard", p * 1.095890411 + cr * 0.2739726027 + c * 3.8356164384)`,
		"glm-5.3-flash":  `tier("standard", p * 0.1095890411 + cr * 0.0315068493 + c * 0.3835616438)`,
		"glm-5.3-flashx": `tier("standard", p * 0.2739726027 + cr * 0.0780821918 + c * 0.9589041096)`,
		"glm-5.2":        `tier("standard", p * 1.095890411 + cr * 0.2739726027 + c * 3.8356164384)`,
		"glm-4":          `tier("standard", p * 14.286 + c * 14.286)`,
		"glm-4v":         `tier("standard", p * 6.8493150685 + c * 6.8493150685)`,
		"glm-4-alltools": `tier("standard", p * 13.698630137 + c * 13.698630137)`,
		"glm-3-turbo":    `tier("standard", p * 0.7144 + c * 0.7144)`,
		"glm-4-plus":     `tier("standard", p * 6.8493150685 + c * 6.8493150685)`,
		"glm-4-0520":     `tier("standard", p * 13.698630137 + c * 13.698630137)`,
		"glm-4-air":      `tier("standard", p * 0.1369863014 + c * 0.1369863014)`,
		"glm-4-airx":     `tier("standard", p * 1.3698630137 + c * 1.3698630137)`,
		"glm-4-long":     `tier("standard", p * 0.1369863014 + c * 0.1369863014)`,
		"glm-4-flash":    `tier("free", p * 0 + c * 0)`,
		"glm-4v-plus":    `tier("standard", p * 1.3698630137 + c * 1.3698630137)`,

		// Alibaba Qwen (RMB converted at USD2RMB=7.3).
		"qwen-turbo":                   `tier("standard", p * 1.7144 + c * 1.7144)`,
		"qwen-plus":                    `tier("standard", p * 20 + c * 20)`,
		"qwen3.8-flash":                `tier("standard", p * 0.1095890411 + cr * 0.0109589041 + cc * 0.1369863014 + c * 0.3698630137)`,
		"qwen3.7-text-embedding":       `tier("standard", p * 0.0684931507 + c * 0.0684931507)`,
		"qwen3.7-text-embedding-flash": `tier("standard", p * 0.0171232877 + c * 0.0171232877)`,
		"text-embedding-v1":            `tier("standard", p * 0.1 + c * 0.1)`,

		// Tencent Hunyuan (RMB converted at USD2RMB=7.3).
		"hy4":         `tier("standard", p * 0.8219178082 + cr * 0.0410958904 + c * 2.4657534247)`,
		"hy4-preview": `tier("standard", p * 0.8219178082 + cr * 0.0410958904 + c * 2.4657534247)`,
		"hy3":         `tier("standard", p * 0.1369863014 + cr * 0.0342465753 + c * 0.5479452055)`,

		// 01.AI Yi.
		"yi-34b-chat-0205":     `tier("standard", p * 0.36 + c * 0.36)`,
		"yi-34b-chat-200k":     `tier("standard", p * 1.728 + c * 1.728)`,
		"yi-vl-plus":           `tier("standard", p * 0.864 + c * 0.864)`,
		"yi-large":             `tier("standard", p * 2.7397260274 + c * 2.7397260274)`,
		"yi-medium":            `tier("standard", p * 0.3424657534 + c * 0.3424657534)`,
		"yi-vision":            `tier("standard", p * 0.8219178082 + c * 0.8219178082)`,
		"yi-medium-200k":       `tier("standard", p * 1.6438356164 + c * 1.6438356164)`,
		"yi-spark":             `tier("standard", p * 0.1369863014 + c * 0.1369863014)`,
		"yi-large-rag":         `tier("standard", p * 3.4246575342 + c * 3.4246575342)`,
		"yi-large-turbo":       `tier("standard", p * 1.6438356164 + c * 1.6438356164)`,
		"yi-large-preview":     `tier("standard", p * 2.7397260274 + c * 2.7397260274)`,
		"yi-large-rag-preview": `tier("standard", p * 3.4246575342 + c * 3.4246575342)`,

		// Cohere Command.
		"command":                `tier("standard", p * 1 + c * 4)`,
		"command-nightly":        `tier("standard", p * 1 + c * 4)`,
		"command-light":          `tier("standard", p * 1 + c * 4)`,
		"command-light-nightly":  `tier("standard", p * 1 + c * 4)`,
		"command-r":              `tier("standard", p * 0.5 + c * 1.5)`,
		"command-r-plus":         `tier("standard", p * 3 + c * 15)`,
		"command-r-08-2024":      `tier("standard", p * 0.15 + c * 0.6)`,
		"command-r-plus-08-2024": `tier("standard", p * 2.5 + c * 10)`,

		// xAI Grok.
		"grok-3-beta":            `tier("standard", p * 3 + c * 3)`,
		"grok-3-mini-beta":       `tier("standard", p * 0.3 + c * 0.3)`,
		"grok-2":                 `tier("standard", p * 2 + c * 2)`,
		"grok-2-vision":          `tier("standard", p * 2 + c * 2)`,
		"grok-beta":              `tier("standard", p * 5 + c * 5)`,
		"grok-vision-beta":       `tier("standard", p * 5 + c * 5)`,
		"grok-3-fast-beta":       `tier("standard", p * 5 + c * 5)`,
		"grok-3-mini-fast-beta":  `tier("standard", p * 0.6 + c * 0.6)`,
		"grok-imagine-image-2.0": `tier("image", fixed(0.04)) * image_count`,

		// Open-source / submodels.
		"NousResearch/Hermes-4-405B-FP8": `tier("standard", p * 1.6 + c * 1.6)`,
	})
}
