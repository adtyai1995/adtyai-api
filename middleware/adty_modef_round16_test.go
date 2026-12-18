package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R16_04_HTTP200StreamFailureDoesNotRepinChannelAffinity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = origRedis })

	ptr, ok := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
	require.True(t, ok)
	orig := *operation_setting.GetChannelAffinitySetting()
	config.WithWriteLock(func() {
		*ptr = operation_setting.ChannelAffinitySetting{
			Enabled:    true,
			MaxEntries: 100,
			Rules: []operation_setting.ChannelAffinityRule{
				{
					Name:       "r16-test",
					ModelRegex: []string{"^gpt-4o$"},
					PathRegex:  []string{"^/v1/responses$"},
					KeySources: []operation_setting.ChannelAffinityKeySource{
						{Type: "request_header", Key: "Session-Id"},
					},
					TTLSeconds: 3600,
				},
			},
		}
	})
	t.Cleanup(func() {
		_, _ = service.ClearChannelAffinityCacheAll()
		config.WithWriteLock(func() { *ptr = orig })
	})

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req.Header.Set("Session-Id", "sess-r16-fail")
	c.Request = req
	c.Set("group", "default")
	c.Set("original_model", "gpt-4o")

	ch := &model.Channel{Id: 16401, Name: "broken-stream-ch"}
	_, _ = service.GetPreferredChannelByAffinity(c, "gpt-4o", "default")
	// Simulate a relay attempt that wrote HTTP 200 SSE headers, failed, and
	// cleared affinity (policy.Attempts == 1, policy.Successful == false).
	policy := service.RequestPolicy(c)
	policy.BeginAttempt(ch, "default")
	c.Status(http.StatusOK)
	service.ClearCurrentChannelAffinityCache(c)

	// Replicate Distribute() post-Next guard: must NOT re-pin failed channel.
	if ch != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest && (policy.Attempts == 0 || policy.Successful) {
		service.RecordChannelAffinity(c, ch.Id)
	}
	_, hit := service.GetPreferredChannelByAffinity(c, "gpt-4o", "default")
	assert.False(t, hit, "failed HTTP 200 streaming attempt must not re-pin channel affinity")

	// When policy.Successful == true, affinity IS recorded normally.
	policy.Successful = true
	if ch != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest && (policy.Attempts == 0 || policy.Successful) {
		service.RecordChannelAffinity(c, ch.Id)
	}
	gotID, hit := service.GetPreferredChannelByAffinity(c, "gpt-4o", "default")
	assert.True(t, hit)
	assert.Equal(t, ch.Id, gotID)
}
