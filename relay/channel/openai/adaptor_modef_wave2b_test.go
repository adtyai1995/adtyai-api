package openai

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_13_And_15_OpenAIAdaptorRealtimeMappingAndAzureGeminiURL(t *testing.T) {
	adaptor := &Adaptor{}

	// F-P2-13: Realtime model mapping rewrites ?model= query parameter.
	rtInfo := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeRealtime,
		OriginModelName: "alias-rt",
		RequestURLPath:  "/v1/realtime?model=alias-rt&voice=alloy",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeOpenAI,
			ChannelBaseUrl:    "https://api.openai.com",
			UpstreamModelName: "gpt-4o-realtime-preview",
			IsModelMapped:     true,
		},
	}
	rtURL, err := adaptor.GetRequestURL(rtInfo)
	require.NoError(t, err)
	assert.Contains(t, rtURL, "model=gpt-4o-realtime-preview")
	assert.Contains(t, rtURL, "voice=alloy")
	assert.NotContains(t, rtURL, "alias-rt")

	// F-P2-15: Azure + RelayFormatGemini maps to /openai/deployments/{model}/chat/completions?api-version=...
	azInfo := &relaycommon.RelayInfo{
		RelayFormat:    types.RelayFormatGemini,
		RequestURLPath: "/v1beta/models/gemini-2.5-pro:generateContent",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAzure,
			ChannelBaseUrl:    "https://demo.openai.azure.com",
			ApiVersion:        "2024-10-21",
			UpstreamModelName: "gpt-4o",
			ChannelCreateTime: constant.AzureNoRemoveDotTime + 100,
		},
	}
	azURL, err := adaptor.GetRequestURL(azInfo)
	require.NoError(t, err)
	assert.Equal(t, "https://demo.openai.azure.com/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21", azURL)
}
