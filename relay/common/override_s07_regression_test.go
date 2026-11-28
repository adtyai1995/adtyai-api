package common

import (
	"net/http"
	"net/http/httptest"
	"testing"

	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func TestProcessNegativeIndex_MultiLevelAndHyphenatedFieldNames(t *testing.T) {
	payload := []byte(`{
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "first"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "a"}, {"type": "text", "text": "last"}]}
		],
		"models": {
			"gpt-1": {"name": "keep-me"}
		}
	}`)

	if got := processNegativeIndex(payload, "messages.-1.content.-1.text"); got != "messages.1.content.1.text" {
		t.Fatalf("expected multi-level negative index to resolve to messages.1.content.1.text, got %q", got)
	}
	if val := gjson.GetBytes(payload, processNegativeIndex(payload, "messages.-1.content.-1.text")).String(); val != "last" {
		t.Fatalf("expected resolved value 'last', got %q", val)
	}

	// Field name containing "-1" must not be misinterpreted as a negative array index.
	if got := processNegativeIndex(payload, "models.gpt-1.name"); got != "models.gpt-1.name" {
		t.Fatalf("expected hyphenated field name unchanged, got %q", got)
	}
	if val := gjson.GetBytes(payload, processNegativeIndex(payload, "models.gpt-1.name")).String(); val != "keep-me" {
		t.Fatalf("expected hyphenated field value 'keep-me', got %q", val)
	}
}

func TestParamOverrideHeaderOps_BlockHostAndHopByHopHeaders(t *testing.T) {
	blocked := []string{
		"Host",
		"host",
		"Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Proxy-Authenticate",
		"Proxy-Authorization",
		"TE",
		"Trailer",
		"Transfer-Encoding",
		"Upgrade",
	}

	for _, hdr := range blocked {
		ctx := map[string]any{
			paramOverrideContextRequestHeaders: map[string]any{
				"x-safe": "ok",
			},
		}
		if err := setHeaderOverrideInContext(ctx, hdr, "evil", false); err == nil {
			t.Fatalf("expected set_header for blocked header %q to fail", hdr)
		}
		if err := copyHeaderInContext(ctx, "x-safe", hdr, false); err == nil {
			t.Fatalf("expected copy_header targeting blocked header %q to fail", hdr)
		}
		if err := moveHeaderInContext(ctx, "x-safe", hdr, false); err == nil {
			t.Fatalf("expected move_header targeting blocked header %q to fail", hdr)
		}
	}

	// pass_headers silently skips Host and hop-by-hop headers while forwarding safe headers.
	ops := []ParamOperation{
		{
			Mode:  "pass_headers",
			Value: []string{"Host", "Connection", "Transfer-Encoding", "X-Trace-Id"},
		},
	}
	condCtx := map[string]any{
		paramOverrideContextRequestHeaders: map[string]any{
			"host":              "evil.internal",
			"connection":        "keep-alive",
			"transfer-encoding": "chunked",
			"x-trace-id":        "trace-123",
		},
	}
	if _, err := applyOperations([]byte(`{"model":"gpt-4"}`), ops, condCtx); err != nil {
		t.Fatalf("pass_headers failed unexpectedly: %v", err)
	}
	overrides := ensureMapKeyInContext(condCtx, paramOverrideContextHeaderOverride)
	if overrides["x-trace-id"] != "trace-123" {
		t.Fatalf("expected safe header x-trace-id forwarded, got %#v", overrides)
	}
	for _, k := range []string{"host", "connection", "transfer-encoding"} {
		if _, exists := overrides[k]; exists {
			t.Fatalf("blocked header %q must not appear in overrides: %#v", k, overrides)
		}
	}

	sanitized := sanitizeHeaderOverrideMap(map[string]any{
		"Host":              "evil.local",
		"Transfer-Encoding": "chunked",
		"X-Custom":          "val",
	})
	if len(sanitized) != 1 || sanitized["x-custom"] != "val" {
		t.Fatalf("sanitizeHeaderOverrideMap failed to drop blocked headers: %#v", sanitized)
	}
}

func TestPruneObjects_InMemoryPathEvaluation(t *testing.T) {
	payload := []byte(`{
		"messages": [
			{"role": "user", "content": [
				{"type": "text", "text": "hello"},
				{"type": "thinking", "text": "drop me"},
				{"type": "meta", "nested": {"flag": true, "score": 90}}
			]}
		]
	}`)
	ops := []ParamOperation{
		{
			Mode: "prune_objects",
			Path: "messages",
			Value: map[string]any{
				"logic": "OR",
				"conditions": []any{
					map[string]any{"path": "type", "mode": "full", "value": "thinking"},
					map[string]any{"path": "nested.score", "mode": "gte", "value": 80},
				},
			},
		},
	}
	out, err := applyOperations(payload, ops, nil)
	if err != nil {
		t.Fatalf("prune_objects failed: %v", err)
	}
	arr := gjson.GetBytes(out, "messages.0.content").Array()
	if len(arr) != 1 || arr[0].Get("type").String() != "text" {
		t.Fatalf("expected only text item retained, got %s", string(out))
	}
}

func TestGenRelayInfo_InitializesConversionChainForCompactionAndAlphaSearch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)

	compactInfo, err := GenRelayInfo(c, types.RelayFormatOpenAIResponsesCompaction, &dto.OpenAIResponsesCompactionRequest{Model: "gpt-4.1"}, nil)
	if err != nil {
		t.Fatalf("GenRelayInfo compaction failed: %v", err)
	}
	if len(compactInfo.RequestConversionChain) == 0 || compactInfo.RequestConversionChain[0] != types.RelayFormatOpenAIResponsesCompaction {
		t.Fatalf("expected RequestConversionChain initialized for compaction, got %#v", compactInfo.RequestConversionChain)
	}

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", nil)
	alphaInfo, err := GenRelayInfo(c2, types.RelayFormatOpenAIAlphaSearch, &appdto.AlphaSearchRequest{Model: "alpha"}, nil)
	if err != nil {
		t.Fatalf("GenRelayInfo alpha search failed: %v", err)
	}
	if len(alphaInfo.RequestConversionChain) == 0 || alphaInfo.RequestConversionChain[0] != types.RelayFormatOpenAIAlphaSearch {
		t.Fatalf("expected RequestConversionChain initialized for alpha search, got %#v", alphaInfo.RequestConversionChain)
	}
}
