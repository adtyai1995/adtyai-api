package newapi

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_13_And_14_NewAPIAdaptorRewritesGeminiAndRealtimeMappedModels(t *testing.T) {
	adaptor := &Adaptor{}

	// F-P2-14: Gemini mapped model rewrites /models/<origin>:action while preserving action and query.
	gemInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatGemini,
		OriginModelName: "my-alias",
		RequestURLPath:  "/v1beta/models/my-alias:streamGenerateContent?alt=sse",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeNewAPI,
			ChannelBaseUrl:    "https://upstream.newapi.example",
			UpstreamModelName: "gemini-2.5-pro",
			IsModelMapped:     true,
		},
	}
	gemURL, err := adaptor.GetRequestURL(gemInfo)
	require.NoError(t, err)
	assert.Equal(t, "https://upstream.newapi.example/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse", gemURL)

	// F-P2-13: Realtime mapped model rewrites ?model= query parameter.
	rtInfo := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeRealtime,
		OriginModelName: "my-rt-alias",
		RequestURLPath:  "/v1/realtime?model=my-rt-alias",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeNewAPI,
			ChannelBaseUrl:    "https://upstream.newapi.example",
			UpstreamModelName: "gpt-4o-realtime",
			IsModelMapped:     true,
		},
	}
	rtURL, err := adaptor.GetRequestURL(rtInfo)
	require.NoError(t, err)
	assert.Contains(t, rtURL, "model=gpt-4o-realtime")
	assert.NotContains(t, rtURL, "my-rt-alias")
}
