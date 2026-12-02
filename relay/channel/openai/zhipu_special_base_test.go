package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func TestModeF_R3_P2_01_ZhipuSpecialBasesResolution(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		preset     string
		wantOpenAI string
		wantClaude string
	}{
		{
			preset:     "glm-coding-plan",
			wantOpenAI: "https://open.bigmodel.cn/api/coding/paas/v4",
			wantClaude: "https://open.bigmodel.cn/api/anthropic",
		},
		{
			preset:     "glm-coding-plan-international",
			wantOpenAI: "https://api.z.ai/api/coding/paas/v4",
			wantClaude: "https://api.z.ai/api/anthropic",
		},
	}

	adaptor := &Adaptor{}
	for _, tc := range cases {
		t.Run(tc.preset, func(t *testing.T) {
			if got := constant.ZhipuAPIRoot(tc.preset); got != tc.wantOpenAI {
				t.Fatalf("ZhipuAPIRoot(%q) = %q, want %q", tc.preset, got, tc.wantOpenAI)
			}
			if got := relaycommon.GetFullRequestURL(tc.preset, "/v1/models", constant.ChannelTypeZhipu); got != tc.wantOpenAI+"/models" {
				t.Fatalf("GetFullRequestURL(/v1/models) = %q, want %q", got, tc.wantOpenAI+"/models")
			}

			oaiInfo := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:    constant.ChannelTypeZhipu,
					ChannelBaseUrl: tc.preset,
					ApiKey:         "zhipu-key",
				},
				RelayFormat:    types.RelayFormatOpenAI,
				RelayMode:      relayconstant.RelayModeChatCompletions,
				RequestURLPath: "/v1/chat/completions",
			}
			oaiURL, err := adaptor.GetRequestURL(oaiInfo)
			if err != nil {
				t.Fatalf("GetRequestURL(OpenAI): %v", err)
			}
			if oaiURL != tc.wantOpenAI+"/chat/completions" {
				t.Fatalf("OpenAI URL = %q, want %q", oaiURL, tc.wantOpenAI+"/chat/completions")
			}

			claudeInfo := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{
					ChannelType:    constant.ChannelTypeZhipu,
					ChannelBaseUrl: tc.preset,
					ApiKey:         "zhipu-key",
				},
				RelayFormat:    types.RelayFormatClaude,
				RelayMode:      relayconstant.RelayModeChatCompletions,
				RequestURLPath: "/v1/messages",
			}
			claudeURL, err := adaptor.GetRequestURL(claudeInfo)
			if err != nil {
				t.Fatalf("GetRequestURL(Claude): %v", err)
			}
			if claudeURL != tc.wantClaude+"/v1/messages" {
				t.Fatalf("Claude URL = %q, want %q", claudeURL, tc.wantClaude+"/v1/messages")
			}

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			hdr := make(http.Header)
			if err := adaptor.SetupRequestHeader(c, &hdr, claudeInfo); err != nil {
				t.Fatalf("SetupRequestHeader(Claude): %v", err)
			}
			if hdr.Get("x-api-key") != "zhipu-key" || hdr.Get("anthropic-version") == "" {
				t.Fatalf("expected Claude x-api-key and anthropic-version headers, got %v", hdr)
			}
		})
	}
}
