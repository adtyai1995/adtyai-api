package claude

import (
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R12_01_NonStreamClaudePreservesFallbackPromptInBillingUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "claude-sonnet-4-5",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "claude-sonnet-4-5",
		},
	}
	info.SetEstimatePromptTokens(45)

	claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
	httpResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
	body := []byte(`{"id":"msg_r12","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Hello from Claude"}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":19}}`)

	apiErr := HandleClaudeResponseData(c, info, claudeInfo, httpResp, body)
	require.Nil(t, apiErr)
	assert.Equal(t, 45, claudeInfo.Usage.PromptTokens)
	assert.Equal(t, 19, claudeInfo.Usage.CompletionTokens)
	require.NotNil(t, claudeInfo.Usage.BillingUsage)
	assert.True(t, claudeInfo.Usage.BillingUsage.Estimated)

	canon, ok := claudeInfo.Usage.BillingUsage.CanonicalUsage()
	require.True(t, ok)
	assert.Equal(t, 45, canon.PromptTokens, "BillingUsage canonical prompt tokens must reflect estimated prompt tokens")
	assert.Equal(t, 19, canon.CompletionTokens)
}
