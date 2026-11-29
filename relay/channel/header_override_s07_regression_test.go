package channel

import (
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func TestHeaderOverride_BlocksHostAndRFC9110HopByHopHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	clientReq := httptest.NewRequest(http.MethodPost, "https://gateway.example/v1/chat/completions", nil)
	clientReq.Host = "evil-client.example"
	clientReq.Header.Set("Host", "evil-client.example")
	clientReq.Header.Set("Connection", "keep-alive, X-Custom-Hop, X-Passthrough-Hop")
	clientReq.Header.Set("X-Custom-Hop", "must-not-forward")
	clientReq.Header.Set("X-Passthrough-Hop", "must-not-forward")
	clientReq.Header.Set("Transfer-Encoding", "chunked")
	clientReq.Header.Set("Upgrade", "h2c")
	clientReq.Header.Set("Proxy-Authorization", "Basic secret")
	clientReq.Header.Set("X-Safe-Client", "client-val")
	c.Request = clientReq

	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiKey: "sk-test",
			HeadersOverride: map[string]any{
				"*":                   "",
				"Host":                "spoofed.internal",
				"Connection":          "close",
				"Keep-Alive":          "timeout=5",
				"Proxy-Connection":    "keep-alive",
				"Proxy-Authenticate":  "Basic",
				"Proxy-Authorization": "Basic injected",
				"TE":                  "trailers",
				"Trailer":             "Expires",
				"Transfer-Encoding":   "chunked",
				"Upgrade":             "websocket",
				"X-Custom-Hop":        "explicit-hop",
				"X-Allowed-Header":    "ok-{api_key}",
			},
		},
	}

	resolved, err := ResolveHeaderOverride(info, c)
	if err != nil {
		t.Fatalf("ResolveHeaderOverride failed: %v", err)
	}
	for _, forbidden := range []string{
		"host", "connection", "keep-alive", "proxy-connection",
		"proxy-authenticate", "proxy-authorization", "te",
		"trailer", "transfer-encoding", "upgrade", "x-passthrough-hop",
	} {
		if _, exists := resolved[forbidden]; exists {
			t.Fatalf("expected header %q to be blocked, got %#v", forbidden, resolved)
		}
	}
	// D2-02: admin explicit overrides must not be blocked by client-supplied Connection header.
	if resolved["x-custom-hop"] != "explicit-hop" {
		t.Fatalf("expected admin explicit override x-custom-hop to survive client Connection nomination, got %#v", resolved)
	}
	if resolved["x-safe-client"] != "client-val" {
		t.Fatalf("expected safe wildcard header x-safe-client, got %#v", resolved)
	}
	if resolved["x-allowed-header"] != "ok-sk-test" {
		t.Fatalf("expected explicit safe override x-allowed-header, got %#v", resolved)
	}

	upstreamReq, err := http.NewRequest(http.MethodPost, "https://api.upstream.example/v1/chat/completions", nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	if err := ApplyHeaderOverride(info, c, upstreamReq); err != nil {
		t.Fatalf("ApplyHeaderOverride failed: %v", err)
	}
	if upstreamReq.Host != "api.upstream.example" {
		t.Fatalf("expected upstream req.Host untouched, got %q", upstreamReq.Host)
	}
	if upstreamReq.Header.Get("Host") != "" {
		t.Fatalf("expected Host header not set, got %q", upstreamReq.Header.Get("Host"))
	}
	if upstreamReq.Header.Get("X-Allowed-Header") != "ok-sk-test" {
		t.Fatalf("expected X-Allowed-Header applied, got %q", upstreamReq.Header.Get("X-Allowed-Header"))
	}
}
