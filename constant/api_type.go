package constant

const (
	APITypeOpenAI = iota
	APITypeAnthropic
	_ // retired: PaLM
	_ // retired: Baidu
	_ // retired: Zhipu
	APITypeAli
	_ // retired: Xunfei
	_ // retired: AIProxyLibrary
	_ // retired: Tencent
	APITypeGemini
	_ // retired: ZhipuV4
	_ // retired: Ollama
	_ // retired: Perplexity
	APITypeAws
	_ // retired: Cohere
	_ // retired: Dify
	_ // retired: Jina
	_ // retired: Cloudflare
	_ // retired: SiliconFlow
	APITypeVertexAi
	_ // retired: Mistral
	APITypeDeepSeek
	_ // retired: MokaAI
	APITypeVolcEngine
	_ // retired: BaiduV2
	APITypeOpenRouter
	_ // retired: Xinference
	APITypeXai
	_ // retired: Coze
	_ // retired: Jimeng
	APITypeMoonshot
	_ // retired: Submodel
	APITypeMiniMax
	_ // retired: Replicate
	APITypeCodex
	APITypeAdvancedCustom
	APITypeSub2API
	APITypeNewAPI
	APITypeDummy // this one is only for count, do not add any channel after this
)
