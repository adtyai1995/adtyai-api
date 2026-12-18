package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R16_01_ClientHeaderTemplateInjectionBlockedAcrossAllOverrideModes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const secretKey = "sk-super-secret-upstream-key-99999"

	t.Run("pass_headers/copy_header/move_header/sync_fields/mapping never expand api_key or trigger channel auto-ban on malformed client_header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.Header.Set("X-Client-Request-Id", "prefix-{api_key}")
		req.Header.Set("User-Agent", "{client_header:")
		req.Header.Set("Anthropic-Beta", "interleaved-thinking-2025-05-14,{api_key}")
		req.Header.Set("X-Src-Copy", "{api_key}")
		req.Header.Set("X-Src-Move", "{client_header:missing")
		req.Header.Set("Connection", "X-Drop-Me")
		req.Header.Set("X-Drop-Me", "hop-by-hop-val")
		c.Request = req

		info := &RelayInfo{
			ChannelMeta: &ChannelMeta{
				ApiKey: secretKey,
				HeadersOverride: map[string]any{
					"X-Admin-Auth": "Bearer {api_key}",
				},
				ParamOverride: map[string]any{
					"operations": []any{
						map[string]any{
							"mode":  "pass_headers",
							"value": []any{"X-Client-Request-Id", "User-Agent", "X-Drop-Me"},
						},
						map[string]any{
							"mode": "copy_header",
							"from": "X-Src-Copy",
							"to":   "X-Dst-Copy",
						},
						map[string]any{
							"mode": "move_header",
							"from": "X-Src-Move",
							"to":   "X-Dst-Move",
						},
						map[string]any{
							"mode": "sync_fields",
							"from": "json:metadata.trace_id",
							"to":   "header:X-Trace-From-Body",
						},
						map[string]any{
							"mode": "set_header",
							"path": "Anthropic-Beta",
							"value": map[string]any{
								"interleaved-thinking-2025-05-14": "interleaved-thinking-2025-05-14",
							},
						},
					},
				},
			},
			RequestHeaders: map[string]string{
				"X-Client-Request-Id": "prefix-{api_key}",
				"User-Agent":          "{client_header:",
				"Anthropic-Beta":      "interleaved-thinking-2025-05-14,{api_key}",
				"X-Src-Copy":          "{api_key}",
				"X-Src-Move":          "{client_header:missing",
				"X-Drop-Me":           "hop-by-hop-val",
			},
		}

		body := []byte(`{"model":"gpt-5","metadata":{"trace_id":"body-{api_key}"}}`)
		_, err := ApplyParamOverrideWithRelayInfo(body, info)
		require.NoError(t, err)

		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err, "malformed client_header in client-supplied header must never cause channel:header_override_invalid")

		assert.Equal(t, "Bearer "+secretKey, resolved["x-admin-auth"], "admin-configured header template must still expand {api_key}")
		assert.Equal(t, "prefix-{api_key}", resolved["x-client-request-id"], "pass_headers must not expand {api_key}")
		assert.Equal(t, "{client_header:", resolved["user-agent"], "pass_headers must keep malformed {client_header: literal")
		assert.Equal(t, "{api_key}", resolved["x-dst-copy"], "copy_header from client must not expand {api_key}")
		assert.Equal(t, "{client_header:missing", resolved["x-dst-move"], "move_header from client must not expand or fail")
		assert.Equal(t, "body-{api_key}", resolved["x-trace-from-body"], "sync_fields from client JSON body must not expand {api_key}")
		assert.Equal(t, "interleaved-thinking-2025-05-14,{api_key}", resolved["anthropic-beta"], "set_header mapping passthrough must not expand {api_key}")
		_, hasHopByHop := resolved["x-drop-me"]
		assert.False(t, hasHopByHop, "RFC 9110 Connection-nominated hop-by-hop literal header must be stripped")
	})

	t.Run("admin explicit set_header string overwrites literal marker and still evaluates placeholders", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req.Header.Set("X-Custom", "client-val")
		c.Request = req

		info := &RelayInfo{
			ChannelMeta: &ChannelMeta{
				ApiKey: secretKey,
				ParamOverride: map[string]any{
					"operations": []any{
						map[string]any{"mode": "pass_headers", "value": []any{"X-Custom"}},
						map[string]any{"mode": "set_header", "path": "X-Custom", "value": "Bearer {api_key}"},
					},
				},
			},
			RequestHeaders: map[string]string{"X-Custom": "client-val"},
		}
		_, err := ApplyParamOverrideWithRelayInfo([]byte(`{"model":"gpt-5"}`), info)
		require.NoError(t, err)
		resolved, err := ResolveHeaderOverride(info, c)
		require.NoError(t, err)
		assert.Equal(t, "Bearer "+secretKey, resolved["x-custom"])
	})
}
