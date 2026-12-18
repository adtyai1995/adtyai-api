package newapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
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

func TestModeF_R5_02_NewAPIAdaptorDoRequestDialsWebSocketForRealtime(t *testing.T) {
	gin.SetMode(gin.TestMode)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	gotQuery := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_, _, _ = conn.ReadMessage()
	}))
	defer srv.Close()

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime?model=my-rt-alias", nil)

	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeRealtime,
		RelayFormat:     types.RelayFormatOpenAIRealtime,
		OriginModelName: "my-rt-alias",
		RequestURLPath:  "/v1/realtime?model=my-rt-alias",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeNewAPI,
			ChannelBaseUrl:    srv.URL,
			ApiKey:            "sk-test-rt",
			UpstreamModelName: "gpt-4o-realtime",
			IsModelMapped:     true,
		},
	}
	adaptor.Init(info)

	resp, err := adaptor.DoRequest(c, info, nil)
	require.NoError(t, err)
	wsConn, ok := resp.(*websocket.Conn)
	require.True(t, ok, "RelayModeRealtime on ChannelTypeNewAPI must return *websocket.Conn, got %T", resp)
	_ = wsConn.Close()
	assert.Equal(t, "model=gpt-4o-realtime", gotQuery)
}
