package dto

import "github.com/QuantumNous/new-api/constant"

// GetAdvancedCustomPreset returns fresh default Advanced Custom routes for
// self-hosted OpenAI-compatible engines (vLLM / SGLang).
func GetAdvancedCustomPreset(channelType int) *AdvancedCustomConfig {
	if channelType != constant.ChannelTypeVLLM && channelType != constant.ChannelTypeSGLang {
		return nil
	}
	config := &AdvancedCustomConfig{}
	for _, path := range []string{"/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/embeddings", "/v1/messages", AdvancedCustomModelListPath} {
		config.Routes = append(config.Routes, AdvancedCustomRoute{
			IncomingPath: path, UpstreamPath: path, Converter: "none",
			Auth: &AdvancedCustomRouteAuth{Type: AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"},
		})
	}
	if channelType == constant.ChannelTypeSGLang {
		for _, path := range []string{"/v1/rerank", "/rerank"} {
			config.Routes = append(config.Routes, AdvancedCustomRoute{
				IncomingPath: path, UpstreamPath: "/v1/rerank", Converter: AdvancedCustomConverterSGLangRerank,
			})
		}
	}
	return config
}
