package common

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestParamOverrideRejectsMalformedOperationsBeforeAnyMutation(t *testing.T) {
	for _, invalid := range []any{
		nil, "not an array", []any{"not an object"},
		[]any{map[string]any{"path": "secret"}},
		[]any{map[string]any{"path": "secret", "mode": 3}},
		[]any{map[string]any{"path": "secret", "mode": ""}},
		[]any{map[string]any{"path": "secret", "mode": "unknown"}},
		[]any{map[string]any{"path": "secret", "mode": "delete", "conditions": true}},
		[]any{map[string]any{"path": "secret", "mode": "delete", "conditions": []any{map[string]any{"path": "model", "mode": "unknown", "value": "m"}}}},
	} {
		config := map[string]any{"model": "changed", "operations": invalid}
		if ops, ok := invalid.([]any); ok {
			config["operations"] = append([]any{map[string]any{"mode": "set_header", "path": "X-Changed", "value": "changed"}, map[string]any{"mode": "delete", "path": "secret"}, map[string]any{"mode": "return_error", "value": "blocked"}}, ops...)
		}
		ctx := map[string]any{}
		out, err := ApplyParamOverride([]byte(`{"model":"m","secret":"private"}`), config, ctx)
		assert.Error(t, err, "invalid operations must never become legacy fields: %v", invalid)
		assert.True(t, out == nil, "rejected configuration must not produce a body")
		assert.Empty(t, ctx, "validate the complete configuration before header/body side effects")
	}
}

func TestParamOverrideLegacyAndWildcardOperationOrder(t *testing.T) {
	legacy, err := ApplyParamOverride([]byte(`{"model":"m","n":1}`), map[string]any{"n": 2, "literal.key": "v"}, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"m","n":2,"literal.key":"v"}`, string(legacy))
	for _, tc := range []struct{ name, body, config, want string }{
		{"array order and conditions", `{"messages":[{"content":" first "},{"content":" last "}],"n":1}`, `{"n":2,"operations":[{"mode":"trim_space","path":"messages.*.content"},{"mode":"to_upper","path":"messages.*.content"},{"mode":"append","path":"messages.*.content","value":"!","conditions":{"messages.0.content":"FIRST"}},{"mode":"set","path":"messages.-1.extra","value":false}]}`, `{"messages":[{"content":"FIRST!"},{"content":"LAST!","extra":false}],"n":2}`},
		{"object literals and missing final field", `{"items":{"b":{"text":" B "},"a.b":{"text":" A "},"star*":{"text":" C "}}}`, `{"operations":[{"mode":"trim_space","path":"items.*.text"},{"mode":"set","path":"items.*.enabled","value":false},{"mode":"set","path":"items.*.text","value":"kept","keep_origin":true}]}`, `{"items":{"b":{"text":"B","enabled":false},"a.b":{"text":"A","enabled":false},"star*":{"text":"C","enabled":false}}}`},
		{"delete array members together", `{"values":["a","b","c"],"next":[]}`, `{"operations":[{"mode":"delete","path":"values.*"},{"mode":"append","path":"values","value":"after"}]}`, `{"values":["after"],"next":[]}`},
		{"missing prune and empty matches stay absent", `{"items":[{},{}],"empty":{}}`, `{"operations":[{"mode":"prune_objects","path":"items.*.missing","value":"drop"},{"mode":"set","path":"empty.*.value","value":1}]}`, `{"items":[{},{}],"empty":{}}`},
		{"append prepend merge and prune", `{"items":[{"value":[{"type":"drop"},{"type":"keep"}]},{"value":[{"type":"drop"}]}]}`, `{"operations":[{"mode":"append","path":"items.*.value","value":[{"type":"last"}]},{"mode":"prepend","path":"items.*.value","value":{"type":"first"}},{"mode":"prune_objects","path":"items.*.value","value":"drop"}]}`, `{"items":[{"value":[{"type":"first"},{"type":"keep"},{"type":"last"}]},{"value":[{"type":"first"},{"type":"last"}]}]}`},
		{"object merge and nested negative indices", `{"items":[{"value":{"keep":1,"replace":null},"parts":["a","b"]},{"value":{"keep":2},"parts":["c"]}]}`, `{"operations":[{"mode":"append","path":"items.*.value","value":{"keep":3,"replace":false},"keep_origin":true},{"mode":"to_upper","path":"items.*.parts.-1"}]}`, `{"items":[{"value":{"keep":1,"replace":false},"parts":["a","B"]},{"value":{"keep":2,"replace":false},"parts":["C"]}]}`},
		{"string operations and escaped segments", `{"items":{"a.b":{"text*":"[A]"},"b":{"text*":"[B]"}}}`, `{"operations":[{"mode":"trim_prefix","path":"items.*.text\\*","value":"["},{"mode":"trim_suffix","path":"items.*.text\\*","value":"]"},{"mode":"to_lower","path":"items.*.text\\*"},{"mode":"ensure_prefix","path":"items.*.text\\*","value":"pre-"},{"mode":"ensure_suffix","path":"items.*.text\\*","value":"-end"},{"mode":"replace","path":"items.*.text\\*","from":"pre-","to":"start-"},{"mode":"regex_replace","path":"items.*.text\\*","from":"-[ab]-","to":"-x-"}]}`, `{"items":{"a.b":{"text*":"start-x-end"},"b":{"text*":"start-x-end"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var config map[string]any
			require.NoError(t, appcommon.UnmarshalJsonStr(tc.config, &config))
			out, err := ApplyParamOverride([]byte(tc.body), config, nil)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(out))
		})
	}
	// Unrelated numeric values and object order survive a wildcard mutation.
	out, err := ApplyParamOverride([]byte(`{"payload":{"z":9007199254740993,"a":0},"items":["a","b"]}`), map[string]any{"operations": []any{map[string]any{"mode": "to_upper", "path": "items.*"}}}, nil)
	require.NoError(t, err)
	assert.Equal(t, `{"z":9007199254740993,"a":0}`, gjson.GetBytes(out, "payload").Raw)
}

func TestParamOverrideExpansionRespectsRequestBodyLimit(t *testing.T) {
	old := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = old })
	for _, config := range []map[string]any{
		{"padding": strings.Repeat("x", 1<<20)},
		{"operations": []any{map[string]any{"mode": "set", "path": "items.*.padding", "value": strings.Repeat("x", 600<<10)}}},
	} {
		out, err := ApplyParamOverride([]byte(`{"items":[{},{}]}`), config, nil)
		assert.ErrorIs(t, err, appcommon.ErrRequestBodyTooLarge)
		assert.True(t, out == nil, "oversized override must not produce a body")
	}
	body, closer, err := NewOutboundJSONBody([]byte(strings.Repeat("x", (1<<20)+1)))
	if closer != nil {
		require.NoError(t, closer.Close())
	}
	assert.ErrorIs(t, err, appcommon.ErrRequestBodyTooLarge)
	assert.Nil(t, body)
	exact := []byte(`{"items":["` + strings.Repeat("x", (1<<20)-len(`{"items":[""]}`)) + `"]}`)
	out, err := ApplyParamOverride(exact, map[string]any{"operations": []any{map[string]any{"mode": "to_upper", "path": "items.*"}}}, nil)
	require.NoError(t, err)
	assert.Len(t, out, 1<<20, "the existing cap is inclusive")
}

func BenchmarkParamOverrideWildcard(b *testing.B) {
	for _, count := range []int{16, 64, 256} {
		b.Run(fmt.Sprintf("matches=%d", count), func(b *testing.B) {
			body := []byte(`{"padding":"` + strings.Repeat("x", 1<<20) + `","items":[` + strings.TrimSuffix(strings.Repeat(`{"value":"a"},`, count), ",") + `]}`)
			config := map[string]any{"operations": []any{map[string]any{"mode": "set", "path": "items.*.value", "value": "b"}}}
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				_, err := ApplyParamOverride(body, config, nil)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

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

// A client may authenticate Gemini-style with ?key=<platform key>. TokenAuth moves it into the
// Authorization header, but the URL still carried it into RequestURLPath, which several channel
// adaptors append to the upstream address: the customer's platform key would reach a third party's
// access logs and could be used there to spend the customer's balance.
func TestGenRelayInfo_RequestURLPathNeverCarriesThePlatformKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"key among other parameters", "/v1beta/models/gemini-x:generateContent?alt=sse&key=sk-platform&x=1", "/v1beta/models/gemini-x:generateContent?alt=sse&x=1"},
		{"key only", "/v1beta/models/gemini-x:generateContent?key=sk-platform", "/v1beta/models/gemini-x:generateContent"},
		{"key repeated and escaped name", "/v1beta/models/gemini-x:generateContent?key=sk-a&%6bey=sk-b&alt=sse&key", "/v1beta/models/gemini-x:generateContent?alt=sse"},
		{"no key keeps the query byte for byte", "/v1/chat/completions?api-version=2024-02-01&a=b%20c", "/v1/chat/completions?api-version=2024-02-01&a=b%20c"},
		{"similar names are not credentials", "/v1/models?keyword=k&mykey=1&Key=2", "/v1/models?keyword=k&mykey=1&Key=2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.url, nil)
			info, err := GenRelayInfo(c, types.RelayFormatOpenAIResponsesCompaction, &dto.OpenAIResponsesCompactionRequest{Model: "gpt-4.1"}, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, info.RequestURLPath)
			assert.NotContains(t, info.RequestURLPath, "sk-")
			assert.NotContains(t, info.ToString(), "sk-")
			assert.NotContains(t, GetFullRequestURL("https://upstream.example", info.RequestURLPath, 0), "sk-")
		})
	}
}
