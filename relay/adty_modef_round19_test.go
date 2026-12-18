package relay

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/newapi"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	"github.com/QuantumNous/new-api/relay/channel/vertex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R19_01_02_ProviderURLBuildersRejectTraversalAndActionInjection(t *testing.T) {
	t.Run("azure rejects traversal model", func(t *testing.T) {
		adaptor := &openai.Adaptor{}
		info := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeEmbeddings,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeAzure,
				ChannelBaseUrl:    "https://azure.example.com",
				ApiVersion:        "2024-02-01",
				UpstreamModelName: "text-embedding-3-small/../text-embedding-3-large",
			},
		}
		_, err := adaptor.GetRequestURL(info)
		assert.Error(t, err)
	})

	t.Run("gemini rejects traversal and colon injection", func(t *testing.T) {
		adaptor := &gemini.Adaptor{}
		for _, bad := range []string{"gemini-2.5-flash/../gemini-2.5-pro", "gemini-2.5-flash:evil", "gemini-2.5-flash?alt=sse"} {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeGemini,
					ChannelBaseUrl:    "https://generativelanguage.googleapis.com",
					UpstreamModelName: bad,
				},
			}
			_, err := adaptor.GetRequestURL(info)
			assert.Error(t, err, "bad=%q", bad)
		}
	})

	t.Run("vertex rejects traversal model", func(t *testing.T) {
		adaptor := &vertex.Adaptor{RequestMode: vertex.RequestModeGemini}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeVertexAi,
				ChannelBaseUrl:    "https://aiplatform.googleapis.com",
				UpstreamModelName: "gemini-2.5-flash-lite/../gemini-2.5-pro",
				ChannelOtherSettings: appdto.ChannelOtherSettings{
					VertexKeyType:   appdto.VertexKeyTypeAPIKey,
					VertexProjectID: "proj-1",
				},
			},
		}
		_, err := adaptor.GetRequestURL(info)
		assert.Error(t, err)
	})

	t.Run("advancedcustom rejects traversal in model placeholder", func(t *testing.T) {
		adaptor := &advancedcustom.Adaptor{}
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			OriginModelName: "cheap-model",
			RequestURLPath:  "/v1/chat/completions",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeAdvancedCustom,
				ChannelBaseUrl:    "https://upstream.example.com/v1",
				UpstreamModelName: "cheap-model/../expensive-model",
				ChannelOtherSettings: appdto.ChannelOtherSettings{
					AdvancedCustom: &appdto.AdvancedCustomConfig{
						Routes: []appdto.AdvancedCustomRoute{
							{
								IncomingPath: "/v1/chat/completions",
								UpstreamPath: "/models/{model}:generateContent",
								Converter:    "openai_chat_to_gemini_content",
							},
						},
					},
				},
			},
		}
		_, err := adaptor.GetRequestURL(info)
		assert.Error(t, err)
	})

	t.Run("newapi rejects gemini path traversal and unknown action", func(t *testing.T) {
		adaptor := &newapi.Adaptor{}
		badPaths := []string{
			"/v1beta/models/gemini-2.5-flash-lite:x/../gemini-2.5-pro:generateContent",
			"/v1/models/gemini-2.5-flash-lite:arbitraryRpc",
			"/v1beta/models/gemini-2.5-flash-lite:countTokens",
		}
		for _, p := range badPaths {
			info := &relaycommon.RelayInfo{
				RelayFormat:     types.RelayFormatGemini,
				OriginModelName: "gemini-2.5-flash-lite",
				RequestURLPath:  p,
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:       constant.ChannelTypeNewAPI,
					ChannelBaseUrl:    "https://upstream.newapi.example",
					UpstreamModelName: "gemini-2.5-flash-lite",
				},
			}
			_, err := adaptor.GetRequestURL(info)
			assert.Error(t, err, "path=%q must fail", p)
		}

		okInfo := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "alias",
			RequestURLPath:  "/v1beta/models/alias:generateContent?alt=sse",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeNewAPI,
				ChannelBaseUrl:    "https://upstream.newapi.example",
				UpstreamModelName: "gemini-2.5-pro",
			},
		}
		got, err := adaptor.GetRequestURL(okInfo)
		require.NoError(t, err)
		assert.Equal(t, "https://upstream.newapi.example/v1beta/models/gemini-2.5-pro:generateContent?alt=sse", got)
	})
}

func TestModeF_R19_03_UnsupportedEndpointErrorsRetryWithoutDisableOrCooldown(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. FilterRequestPath excludes unsupported channel types upfront.
	openaiCh := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI}
	codexCh := &model.Channel{Id: 2, Type: constant.ChannelTypeCodex}
	deepseekCh := &model.Channel{Id: 3, Type: constant.ChannelTypeDeepSeek}
	claudeCh := &model.Channel{Id: 4, Type: constant.ChannelTypeAnthropic}

	ok, kind := model.ChannelSatisfiesFilters(openaiCh, "gpt-5", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/alpha/search"}})
	assert.False(t, ok)
	assert.Equal(t, appdto.FilterRequestPath, kind)

	ok, _ = model.ChannelSatisfiesFilters(codexCh, "gpt-5", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/alpha/search"}})
	assert.True(t, ok)

	ok, _ = model.ChannelSatisfiesFilters(openaiCh, "deepseek-search", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/tools/search"}})
	assert.False(t, ok)
	ok, _ = model.ChannelSatisfiesFilters(deepseekCh, "deepseek-search", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/tools/search"}})
	assert.True(t, ok)

	ok, _ = model.ChannelSatisfiesFilters(claudeCh, "rerank-v1", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/rerank"}})
	assert.False(t, ok)
	ok, _ = model.ChannelSatisfiesFilters(openaiCh, "rerank-v1", []appdto.ChannelFilter{{Kind: appdto.FilterRequestPath, RequestPath: "/v1/rerank"}})
	assert.True(t, ok)

	// 2. AlphaSearchHelper / relayRawToolRequest returns 501 + ErrorCodeChannelEndpointUnsupported -> retryable, no disable, no cooldown.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", nil)
	c.Set("channel_type", constant.ChannelTypeOpenAI)
	info := &relaycommon.RelayInfo{
		Request: &appdto.AlphaSearchRequest{RawBody: []byte(`{"model":"gpt-5","query":"hi"}`)},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenAI,
		},
	}
	apiErr := AlphaSearchHelper(c, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusNotImplemented, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeChannelEndpointUnsupported, apiErr.GetErrorCode())
	assert.Equal(t, "retry", service.DecideRelayRetry(c, apiErr, true).Action)
	assert.False(t, service.ShouldDisableChannel(apiErr))
	assert.False(t, service.ShouldCooldownChannelOnError(c, apiErr))

	// 3. RerankHelper on unsupported channel (e.g. Claude / Codex / NewAPI) returns 501 + ErrorCodeChannelEndpointUnsupported -> retryable, no disable, no cooldown.
	for _, tc := range []struct {
		chType  int
		apiType int
	}{
		{constant.ChannelTypeAnthropic, constant.APITypeAnthropic},
		{constant.ChannelTypeCodex, constant.APITypeCodex},
		{constant.ChannelTypeNewAPI, constant.APITypeNewAPI},
	} {
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Request = httptest.NewRequest(http.MethodPost, "/v1/rerank", nil)
		c2.Set("channel_type", tc.chType)
		c2.Set("original_model", "bge-reranker")
		rInfo := &relaycommon.RelayInfo{
			RelayMode: relayconstant.RelayModeRerank,
			Request:   &dto.RerankRequest{Model: "bge-reranker", Query: "q", Documents: []any{"doc"}},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: tc.chType,
				ApiType:     tc.apiType,
			},
		}
		rErr := RerankHelper(c2, rInfo)
		require.NotNil(t, rErr, "channelType=%d", tc.chType)
		assert.Equal(t, http.StatusNotImplemented, rErr.StatusCode, "channelType=%d", tc.chType)
		assert.Equal(t, types.ErrorCodeChannelEndpointUnsupported, rErr.GetErrorCode(), "channelType=%d", tc.chType)
		assert.Equal(t, "retry", service.DecideRelayRetry(c2, rErr, true).Action, "channelType=%d", tc.chType)
		assert.False(t, service.ShouldDisableChannel(rErr), "channelType=%d", tc.chType)
		assert.False(t, service.ShouldCooldownChannelOnError(c2, rErr), "channelType=%d", tc.chType)
	}
}
