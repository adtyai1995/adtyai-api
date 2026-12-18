package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestModeF_R21_01_UnicodeEscapedJSONKeysCanonicalizedForBillingExpr(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(path, body string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		c.Request = req
		return c
	}

	t.Run("openai chat escaped reasoning_effort evaluated by billingexpr", func(t *testing.T) {
		c := makeCtx("/v1/chat/completions", `{"model":"gpt-5","reasoning\u005feffort":"high","messages":[{"role":"user","content":"hi"}]}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5",
			Request:         &dto.GeneralOpenAIRequest{Model: "gpt-5"},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "high", gjson.GetBytes(input.Body, "reasoning_effort").String())

		expr := `param("reasoning_effort") == "high" ? 10 : 1`
		_, trace, err := billingexpr.RunExprByHashWithRequest(expr, "r21-oai-escape", billingexpr.TokenParams{P: 1000000, C: 0, Len: 1000000}, input)
		require.NoError(t, err)
		assert.Equal(t, "10", trace.CostDec.String())
	})

	t.Run("openai responses escaped nested effort evaluated by billingexpr", func(t *testing.T) {
		c := makeCtx("/v1/responses", `{"model":"gpt-5","\u0072easoning":{"\u0065ffort":"high"},"input":"hi"}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-5",
			Request:         &dto.OpenAIResponsesRequest{Model: "gpt-5"},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "high", gjson.GetBytes(input.Body, "reasoning.effort").String())
	})

	t.Run("gemini escaped snake keys normalized for billingexpr", func(t *testing.T) {
		c := makeCtx("/v1beta/models/gemini-2.5-pro:generateContent", `{"contents":[{"parts":[{"text":"hi"}]}],"generation\u005fconfig":{"image\u005fconfig":{"image\u005fsize":"4K"}}}`)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			RelayMode:       relayconstant.RelayModeGemini,
			OriginModelName: "gemini-2.5-pro",
			Request:         &dto.GeminiChatRequest{},
		}
		input, err := ResolveIncomingBillingExprRequestInput(c, info, true)
		require.NoError(t, err)
		assert.Equal(t, "4K", gjson.GetBytes(input.Body, "generationConfig.imageConfig.imageSize").String())
	})
}
