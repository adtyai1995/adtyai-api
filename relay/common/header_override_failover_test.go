package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newHeaderOverrideTestGinContext(headers map[string]string) *gin.Context {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c.Request = req
	return c
}

func TestHeaderOverride_FirstRequestPassesCodexTurnState(t *testing.T) {
	clientHeaders := map[string]string{
		"X-Codex-Turn-State": "turn-state-initial",
		"Session-Id":         "sess-001",
		"Originator":         "codex_cli_rs",
	}

	t.Run("runtime_headers_override_from_pass_headers", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		info := &RelayInfo{
			RetryIndex:                0,
			ChannelMeta:               &ChannelMeta{},
			UseRuntimeHeadersOverride: true,
			RuntimeHeadersOverride: map[string]any{
				"X-Codex-Turn-State": "turn-state-initial",
				"Session-Id":         "sess-001",
				"Originator":         "codex_cli_rs",
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		assert.Equal(t, "turn-state-initial", resolved["x-codex-turn-state"])
		assert.Equal(t, "sess-001", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Equal(t, "turn-state-initial", upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-001", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})

	t.Run("wildcard_passthrough", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		info := &RelayInfo{
			RetryIndex: 0,
			ChannelMeta: &ChannelMeta{
				HeadersOverride: map[string]any{
					"*": "*",
				},
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		assert.Equal(t, "turn-state-initial", resolved["x-codex-turn-state"])
		assert.Equal(t, "sess-001", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Equal(t, "turn-state-initial", upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-001", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})
}

func TestHeaderOverride_RetryStripsCodexTurnState(t *testing.T) {
	clientHeaders := map[string]string{
		"X-Codex-Turn-State": "turn-state-stale",
		"Session-Id":         "sess-retry-1",
		"Originator":         "codex_cli_rs",
	}

	t.Run("runtime_headers_override_direct", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		info := &RelayInfo{
			RetryIndex:                1,
			ChannelMeta:               &ChannelMeta{},
			UseRuntimeHeadersOverride: true,
			RuntimeHeadersOverride: map[string]any{
				"X-Codex-Turn-State": "turn-state-stale",
				"Session-Id":         "sess-retry-1",
				"Originator":         "codex_cli_rs",
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		_, hasTurnState := resolved["x-codex-turn-state"]
		assert.False(t, hasTurnState, "重试时应从 ResolveHeaderOverride 中剥离 x-codex-turn-state")
		assert.Equal(t, "sess-retry-1", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		upstreamReq.Header.Set("X-Codex-Turn-State", "preexisting-stale-state")
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Empty(t, upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-retry-1", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})

	t.Run("runtime_headers_override_via_pass_headers_operation", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		info := &RelayInfo{
			RetryIndex:     1,
			RequestHeaders: clientHeaders,
			ChannelMeta: &ChannelMeta{
				ParamOverride: map[string]any{
					"operations": []map[string]any{
						{
							"mode":        "pass_headers",
							"value":       []string{"X-Codex-Turn-State", "Session-Id", "Originator"},
							"keep_origin": true,
						},
					},
				},
			},
		}

		_, err := ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-5"}`), info)
		require.NoError(t, err)
		require.True(t, info.UseRuntimeHeadersOverride)
		require.Equal(t, "turn-state-stale", info.RuntimeHeadersOverride["x-codex-turn-state"])

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		_, hasTurnState := resolved["x-codex-turn-state"]
		assert.False(t, hasTurnState, "经 pass_headers 生成的 RuntimeHeadersOverride 在重试时应剥离 x-codex-turn-state")
		assert.Equal(t, "sess-retry-1", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Empty(t, upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-retry-1", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})

	t.Run("wildcard_passthrough", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		info := &RelayInfo{
			RetryIndex: 2,
			ChannelMeta: &ChannelMeta{
				HeadersOverride: map[string]any{
					"*": "*",
				},
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		_, hasTurnState := resolved["x-codex-turn-state"]
		assert.False(t, hasTurnState, "重试时通配符透传也应剥离 x-codex-turn-state")
		assert.Equal(t, "sess-retry-1", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		upstreamReq.Header.Set("X-Codex-Turn-State", "preexisting-stale-state")
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Empty(t, upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-retry-1", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})
}

func TestHeaderOverride_FailoverSwitchedContextStripsCodexTurnState(t *testing.T) {
	clientHeaders := map[string]string{
		"X-Codex-Turn-State": "turn-state-cooldown-pool",
		"Session-Id":         "sess-switched-1",
		"Originator":         "codex_cli_rs",
	}

	t.Run("runtime_headers_override_and_clears_existing_req_header", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		appcommon.SetContextKey(c, constant.ContextKeyChannelFailoverSwitched, true)

		info := &RelayInfo{
			RetryIndex:                0,
			ChannelMeta:               &ChannelMeta{},
			UseRuntimeHeadersOverride: true,
			RuntimeHeadersOverride: map[string]any{
				"X-Codex-Turn-State": "turn-state-cooldown-pool",
				"Session-Id":         "sess-switched-1",
				"Originator":         "codex_cli_rs",
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		_, hasTurnState := resolved["x-codex-turn-state"]
		assert.False(t, hasTurnState, "主动避让冷却切换渠道时应剥离 x-codex-turn-state")
		assert.Equal(t, "sess-switched-1", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		upstreamReq.Header.Set("X-Codex-Turn-State", "already-set-on-request")
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Empty(t, upstreamReq.Header.Get("X-Codex-Turn-State"), "ApplyHeaderOverride 应清除 req.Header 中已有的 X-Codex-Turn-State")
		assert.Equal(t, "sess-switched-1", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})

	t.Run("wildcard_passthrough_and_clears_existing_req_header", func(t *testing.T) {
		c := newHeaderOverrideTestGinContext(clientHeaders)
		appcommon.SetContextKey(c, constant.ContextKeyChannelFailoverSwitched, true)

		info := &RelayInfo{
			RetryIndex: 0,
			ChannelMeta: &ChannelMeta{
				HeadersOverride: map[string]any{
					"*": "*",
				},
			},
		}

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		_, hasTurnState := resolved["x-codex-turn-state"]
		assert.False(t, hasTurnState, "主动避让冷却切换渠道时通配符透传也应剥离 x-codex-turn-state")
		assert.Equal(t, "sess-switched-1", resolved["session-id"])
		assert.Equal(t, "codex_cli_rs", resolved["originator"])

		upstreamReq := httptest.NewRequest(http.MethodPost, "https://upstream.example/v1/responses", nil)
		upstreamReq.Header.Set("X-Codex-Turn-State", "already-set-on-request")
		require.NoError(t, ApplyHeaderOverride(info, c, upstreamReq))
		assert.Empty(t, upstreamReq.Header.Get("X-Codex-Turn-State"))
		assert.Equal(t, "sess-switched-1", upstreamReq.Header.Get("Session-Id"))
		assert.Equal(t, "codex_cli_rs", upstreamReq.Header.Get("Originator"))
	})
}
