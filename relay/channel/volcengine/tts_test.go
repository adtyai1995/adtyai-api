package volcengine

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVolcengineTTSTrafficAfterAudio(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal *Message
		outcome  relaycommon.ResponseOutcome
	}{
		{"negative sequence", &Message{MsgType: MsgTypeAudioOnlyServer, MsgTypeFlag: MsgTypeFlagNegativeSeq, Sequence: -2}, relaycommon.ResponseOutcomeCompleted},
		{"upstream error", &Message{MsgType: MsgTypeError, ErrorCode: 3003, Payload: []byte("unavailable")}, relaycommon.ResponseOutcomeFailed},
		{"EOF", nil, relaycommon.ResponseOutcomeFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var frames [][]byte
			for _, msg := range []*Message{{MsgType: MsgTypeAudioOnlyServer, MsgTypeFlag: MsgTypeFlagPositiveSeq, Sequence: 1, Payload: []byte("audio")}, tc.terminal} {
				if msg == nil {
					continue
				}
				msg.Version, msg.HeaderSize = Version1, HeaderSize4
				frame, err := msg.Marshal()
				require.NoError(t, err)
				frames = append(frames, frame)
			}
			local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				conn, err := upgrader.Upgrade(w, r, nil)
				if !assert.NoError(t, err) {
					return
				}
				defer conn.Close()
				_, _, err = conn.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				for _, frame := range frames {
					assert.NoError(t, conn.WriteMessage(websocket.BinaryMessage, frame))
				}
			}))
			defer local.Close()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: "local|test"}}
			info.SetEstimatePromptTokens(12)
			usage, apiErr := handleTTSWebSocketResponse(c, "ws"+strings.TrimPrefix(local.URL, "http"), VolcengineTTSRequest{}, info, "pcm")
			require.Nil(t, apiErr)
			require.IsType(t, &dto.Usage{}, usage)
			assert.Equal(t, 12, usage.(*dto.Usage).PromptTokens)
			assert.Equal(t, "audio", w.Body.String())
			assert.NotZero(t, info.TrafficFirstOutputTime)
			assert.Equal(t, tc.outcome, info.StreamStatus.OutcomeSnapshot().Response)
		})
	}
}
