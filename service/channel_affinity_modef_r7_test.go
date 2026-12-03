package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R7_P2_02_CLIOverrideTemplateIndependentOfAffinity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origSetting := operation_setting.GetChannelAffinitySetting()
	require.NotNil(t, origSetting)
	origCopy := *origSetting
	t.Cleanup(func() {
		*origSetting = origCopy
	})

	t.Run("missing affinity key still applies Claude CLI ParamOverrideTemplate", func(t *testing.T) {
		origSetting.Enabled = true
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		// Affinity lookup fails because there is no metadata.user_id body key.
		chID, hit := GetPreferredChannelByAffinity(c, "claude-sonnet-4", "default")
		assert.Equal(t, 0, chID)
		assert.False(t, hit)

		merged, applied := ApplyChannelAffinityOverrideTemplate(c, nil, "claude-sonnet-4")
		assert.True(t, applied, "CLI ParamOverrideTemplate must apply even when no affinity key was extracted")
		ops, ok := merged["operations"].([]any)
		require.True(t, ok && len(ops) > 0, "merged operations=%#v", merged)
		op, _ := ops[0].(map[string]any)
		assert.Equal(t, "pass_headers", op["mode"])
		assert.Contains(t, op["value"], "Anthropic-Beta")
		assert.False(t, ShouldSkipRetryAfterChannelAffinityFailure(c), "affinity skip-retry must remain unset")
	})

	t.Run("globally disabled affinity still applies Codex CLI ParamOverrideTemplate", func(t *testing.T) {
		origSetting.Enabled = false
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		chID, hit := GetPreferredChannelByAffinity(c, "gpt-5", "default")
		assert.Equal(t, 0, chID)
		assert.False(t, hit)

		merged, applied := ApplyChannelAffinityOverrideTemplate(c, nil, "gpt-5")
		assert.True(t, applied, "CLI ParamOverrideTemplate must apply even when channel_affinity_setting.enabled=false")
		ops, ok := merged["operations"].([]any)
		require.True(t, ok && len(ops) > 0, "merged operations=%#v", merged)
		op, _ := ops[0].(map[string]any)
		assert.Equal(t, "pass_headers", op["mode"])
		assert.Contains(t, op["value"], "X-Codex-Beta-Features")
	})

	t.Run("pinned channel bypassing GetPreferredChannelByAffinity still applies ParamOverrideTemplate", func(t *testing.T) {
		origSetting.Enabled = true
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)

		// Do not invoke GetPreferredChannelByAffinity (simulating pinned channel or WS upgrade).
		merged, applied := ApplyChannelAffinityOverrideTemplate(c, map[string]any{"temperature": 0.2}, "gpt-5")
		assert.True(t, applied)
		ops, ok := merged["operations"].([]any)
		require.True(t, ok && len(ops) > 0, "merged operations=%#v", merged)
		op, _ := ops[0].(map[string]any)
		assert.Equal(t, "pass_headers", op["mode"])
		assert.Equal(t, 0.2, merged["temperature"])
	})
}
