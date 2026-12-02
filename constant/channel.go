package constant

import (
	"net/url"
	"strings"
)

// 渠道类型编号（与 channels.type 持久化整数严格对应，禁止复用或更改历史编号）。
// 当前现行核心渠道：OpenAI(1)、Midjourney(2)、Azure(3)、Custom(8)、Anthropic(14)、
// Ali(17)、OpenRouter(20)、Gemini(24)、Moonshot(25)、Aws(33)、MiniMax(35)、
// VertexAi(41)、DeepSeek(43)、VolcEngine(45)、Xai(48)、Kling(50)、Jimeng(51)、
// Vidu(52)、DoubaoVideo(54)、Codex(57)、AdvancedCustom(58)、Sub2API(59)、
// NewAPI(60)、TaskPlugin(61)、vLLM(62)、SGLang(63)、Zhipu GLM(64)。
const (
	ChannelTypeUnknown        = 0
	ChannelTypeOpenAI         = 1
	ChannelTypeMidjourney     = 2
	ChannelTypeAzure          = 3
	ChannelTypeCustom         = 8
	ChannelTypeAnthropic      = 14
	ChannelTypeAli            = 17
	ChannelTypeOpenRouter     = 20
	ChannelTypeGemini         = 24
	ChannelTypeMoonshot       = 25
	ChannelTypeAws            = 33
	ChannelTypeMiniMax        = 35
	ChannelTypeVertexAi       = 41
	ChannelTypeDeepSeek       = 43
	ChannelTypeVolcEngine     = 45
	ChannelTypeXai            = 48
	ChannelTypeKling          = 50
	ChannelTypeJimeng         = 51
	ChannelTypeVidu           = 52
	ChannelTypeDoubaoVideo    = 54
	ChannelTypeCodex          = 57
	ChannelTypeAdvancedCustom = 58
	ChannelTypeSub2API        = 59
	ChannelTypeNewAPI         = 60
	ChannelTypeTaskPlugin     = 61
	ChannelTypeVLLM           = 62
	ChannelTypeSGLang         = 63
	ChannelTypeZhipu          = 64
	ChannelTypeDummy          = 65 // this one is only for count, do not add any channel after this
)

// ChannelBaseURLs 保存各现行渠道类型的内置默认 Base URL。
// 非空值会通过 /api/channel/default_base_urls 下发到前端，作为渠道表单的 API 地址占位提示；
// 已裁剪的历史渠道编号位置保留空串占位以维持数组下标与渠道编号严格一致。
var ChannelBaseURLs = []string{
	"",                               // 0  Unknown
	"https://api.openai.com",         // 1  OpenAI
	"",                               // 2  Midjourney (requires custom proxy URL)
	"",                               // 3  Azure
	"",                               // 4  reserved
	"",                               // 5  reserved
	"",                               // 6  reserved
	"",                               // 7  reserved
	"",                               // 8  Custom
	"",                               // 9  reserved
	"",                               // 10 reserved
	"",                               // 11 reserved
	"",                               // 12 reserved
	"",                               // 13 reserved
	"https://api.anthropic.com",      // 14 Anthropic
	"",                               // 15 reserved
	"",                               // 16 reserved
	"https://dashscope.aliyuncs.com", // 17 Ali
	"",                               // 18 reserved
	"",                               // 19 reserved
	"https://openrouter.ai/api",      // 20 OpenRouter
	"",                               // 21 reserved
	"",                               // 22 reserved
	"",                               // 23 reserved
	"https://generativelanguage.googleapis.com", // 24 Gemini
	"https://api.moonshot.cn",                   // 25 Moonshot
	"",                                          // 26 reserved
	"",                                          // 27 reserved
	"",                                          // 28 reserved
	"",                                          // 29 reserved
	"",                                          // 30 reserved
	"",                                          // 31 reserved
	"",                                          // 32 reserved
	"",                                          // 33 AWS
	"",                                          // 34 reserved
	"https://api.minimax.chat",                  // 35 MiniMax
	"",                                          // 36 reserved
	"",                                          // 37 reserved
	"",                                          // 38 reserved
	"",                                          // 39 reserved
	"",                                          // 40 reserved
	"",                                          // 41 VertexAI
	"",                                          // 42 reserved
	"https://api.deepseek.com",                  // 43 DeepSeek
	"",                                          // 44 reserved
	"https://ark.cn-beijing.volces.com",         // 45 VolcEngine
	"",                                          // 46 reserved
	"",                                          // 47 reserved
	"https://api.x.ai",                          // 48 xAI
	"",                                          // 49 reserved
	"https://api.klingai.com",                   // 50 Kling
	"https://visual.volcengineapi.com",          // 51 Jimeng
	"https://api.vidu.cn",                       // 52 Vidu
	"",                                          // 53 reserved
	"https://ark.cn-beijing.volces.com",         // 54 DoubaoVideo
	"",                                          // 55 reserved
	"",                                          // 56 reserved
	"https://chatgpt.com",                       // 57 Codex
	"",                                          // 58 AdvancedCustom
	"",                                          // 59 Sub2API
	"",                                          // 60 NewAPI
	"",                                          // 61 TaskPlugin
	"",                                          // 62 vLLM
	"",                                          // 63 SGLang
	"https://open.bigmodel.cn/api/paas/v4",      // 64 Zhipu GLM
}

// ZhipuAPIRoot accepts a versioned API root, built-in Coding Plan preset, or a bare OpenAI-compatible gateway.
func ZhipuAPIRoot(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return GetChannelBaseURL(ChannelTypeZhipu)
	}
	if special, ok := ChannelSpecialBases[base]; ok && special.OpenAIBaseURL != "" {
		return strings.TrimRight(special.OpenAIBaseURL, "/")
	}
	u, err := url.Parse(base)
	if err == nil && u.Host != "" && u.Path == "" {
		return base + "/v1"
	}
	return base
}

func GetChannelBaseURL(channelType int) string {
	if channelType < 0 || channelType >= len(ChannelBaseURLs) {
		return ""
	}
	return ChannelBaseURLs[channelType]
}

var ChannelTypeNames = map[int]string{
	ChannelTypeUnknown:        "Unknown",
	ChannelTypeOpenAI:         "OpenAI",
	ChannelTypeMidjourney:     "Midjourney",
	ChannelTypeAzure:          "Azure",
	ChannelTypeCustom:         "Custom",
	ChannelTypeAnthropic:      "Anthropic",
	ChannelTypeAli:            "Ali",
	ChannelTypeOpenRouter:     "OpenRouter",
	ChannelTypeGemini:         "Gemini",
	ChannelTypeMoonshot:       "Moonshot",
	ChannelTypeAws:            "AWS",
	ChannelTypeMiniMax:        "MiniMax",
	ChannelTypeVertexAi:       "VertexAI",
	ChannelTypeDeepSeek:       "DeepSeek",
	ChannelTypeVolcEngine:     "VolcEngine",
	ChannelTypeXai:            "xAI",
	ChannelTypeKling:          "Kling",
	ChannelTypeJimeng:         "Jimeng",
	ChannelTypeVidu:           "Vidu",
	ChannelTypeDoubaoVideo:    "Doubao",
	ChannelTypeCodex:          "ChatGPT Subscription (Codex)",
	ChannelTypeAdvancedCustom: "Advanced Custom",
	ChannelTypeSub2API:        "Sub2API",
	ChannelTypeNewAPI:         "New API",
	ChannelTypeTaskPlugin:     "Task Plugin",
	ChannelTypeVLLM:           "vLLM",
	ChannelTypeSGLang:         "SGLang",
	ChannelTypeZhipu:          "Zhipu GLM",
}

func GetChannelTypeName(channelType int) string {
	if name, ok := ChannelTypeNames[channelType]; ok {
		return name
	}
	return "Unknown"
}

type ChannelSpecialBase struct {
	ClaudeBaseURL string
	OpenAIBaseURL string
}

var ChannelSpecialBases = map[string]ChannelSpecialBase{
	"glm-coding-plan": {
		ClaudeBaseURL: "https://open.bigmodel.cn/api/anthropic",
		OpenAIBaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
	},
	"glm-coding-plan-international": {
		ClaudeBaseURL: "https://api.z.ai/api/anthropic",
		OpenAIBaseURL: "https://api.z.ai/api/coding/paas/v4",
	},
	"kimi-coding-plan": {
		ClaudeBaseURL: "https://api.kimi.com/coding",
		OpenAIBaseURL: "https://api.kimi.com/coding/v1",
	},
	"doubao-coding-plan": {
		ClaudeBaseURL: "https://ark.cn-beijing.volces.com/api/coding",
		OpenAIBaseURL: "https://ark.cn-beijing.volces.com/api/coding/v3",
	},
}

// IsAdvancedCustomChannel includes named channels backed by route presets.
func IsAdvancedCustomChannel(channelType int) bool {
	switch channelType {
	case ChannelTypeAdvancedCustom, ChannelTypeVLLM, ChannelTypeSGLang:
		return true
	default:
		return false
	}
}

// IsActiveChannelType reports whether channelType is one of the 23 active
// provider types allowed for newly created channels (R10-P2-06).
func IsActiveChannelType(channelType int) bool {
	switch channelType {
	case ChannelTypeOpenAI,
		ChannelTypeMidjourney,
		ChannelTypeAzure,
		ChannelTypeCustom,
		ChannelTypeAnthropic,
		ChannelTypeAli,
		ChannelTypeOpenRouter,
		ChannelTypeGemini,
		ChannelTypeMoonshot,
		ChannelTypeAws,
		ChannelTypeMiniMax,
		ChannelTypeVertexAi,
		ChannelTypeDeepSeek,
		ChannelTypeVolcEngine,
		ChannelTypeXai,
		ChannelTypeCodex,
		ChannelTypeAdvancedCustom,
		ChannelTypeSub2API,
		ChannelTypeNewAPI,
		ChannelTypeTaskPlugin,
		ChannelTypeVLLM,
		ChannelTypeSGLang,
		ChannelTypeZhipu:
		return true
	default:
		return false
	}
}

// IsSupportedChannelType reports whether channelType is one of the 27 retained
// backend channel constants (23 active + 4 legacy video types kept for existing rows).
func IsSupportedChannelType(channelType int) bool {
	if IsActiveChannelType(channelType) {
		return true
	}
	switch channelType {
	case ChannelTypeKling,
		ChannelTypeJimeng,
		ChannelTypeVidu,
		ChannelTypeDoubaoVideo:
		return true
	default:
		return false
	}
}
