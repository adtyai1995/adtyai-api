package newapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R11_05_NewAPIForwardsClaudeBetaAndModelHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origBytes, err := common.Marshal(model_setting.GetClaudeSettings().HeadersSettings)
	require.NoError(t, err)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"claude.model_headers_settings": `{"claude-sonnet-4-5":{"x-custom-model-header":["enabled-r11"]}}`,
	}))
	t.Cleanup(func() {
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			"claude.model_headers_settings": string(origBytes),
		})
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Add("anthropic-beta", "context-1m-2025-08-07")
	c.Request.Header.Add("anthropic-beta", "interleaved-thinking-2025-05-14")
	c.Request.Header.Set("anthropic-version", "2023-06-01")

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "claude-sonnet-4-5",
		ChannelMeta:     &relaycommon.ChannelMeta{ApiKey: "test-key"},
	}
	headers := make(http.Header)
	a := &Adaptor{}
	require.NoError(t, a.SetupRequestHeader(c, &headers, info))

	assert.Equal(t, "test-key", headers.Get("x-api-key"))
	assert.Equal(t, "2023-06-01", headers.Get("anthropic-version"))
	assert.Equal(t, "context-1m-2025-08-07,interleaved-thinking-2025-05-14", headers.Get("anthropic-beta"))
	assert.Equal(t, "enabled-r11", headers.Get("x-custom-model-header"))
}
