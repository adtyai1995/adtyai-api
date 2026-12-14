package jsplugin

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func minimalPluginSource(key string, extra string) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: "Test Plugin",
  version: "1.0.0",
  author: { name: "Test" },
  models: ["m1"],
  fetchMode: "per_task",
  allowedHosts: [],
  routes: [
    { method: "POST", path: "/%s/v1/tasks", type: "submit", decode: "decode", render: "render" },
    { method: "GET", path: "/%s/v1/tasks/:task_id", type: "query", render: "render" }
  ],
  protocols: []
};
export const native = {
  decode: function () { return { kind: "submit", model: "m1", requestBody: {} }; },
  render: function () { return {}; }
};
export function buildSubmitRequest(ctx) { return { url: ctx.baseUrl + "/submit", method: "POST", headers: {}, body: {} }; }
export function parseSubmitResponse() { return { taskId: "t1", taskData: {} }; }
export function buildQueryRequest(ctx) { return { url: ctx.baseUrl + "/q/" + ctx.taskId, method: "GET", headers: {} }; }
export function parseTaskResult() { return { status: "SUCCESS" }; }
%s
`, key, key, key, extra)
}

func TestFindForbiddenSyntaxUnicodeBypasses(t *testing.T) {
	blocked := []struct {
		name string
		src  string
		want string
	}{
		{"line comment LS async", "// comment\u2028async function f() {}", "async"},
		{"line comment PS await", "// comment\u2029const x = await y;", "await"},
		{"line comment LS import", "// comment\u2028import x from 'y';", "import"},
		{"NBSP before import", "\u00A0import x from 'y';", "import"},
		{"BOM before async", "\uFEFFasync function f() {}", "async"},
		{"ideographic space before import", "\u3000import('evil')", "import"},
		{"regex terminated by LS", "const r = /abc\u2028async function f(){}", "async"},
		{"unicode escape import", "\\u0069mport x from 'y';", "import"},
		{"unicode brace escape async", "\\u{61}sync function f(){}", "async"},
		{"object method async", "const o = { async foo() {} };", "async"},
	}
	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, findForbiddenSyntax(tc.src))
			_, err := Compile(tc.src, Options{Key: "unicode-check"})
			require.Error(t, err)
		})
	}

	allowed := []struct {
		name string
		src  string
	}{
		{"object keys and member access", "export const x = { async: 1, await: 2, import: 3 }; export function f(o) { return o.async + o.await + o.import; }"},
		{"string literals with unicode", "export const s = '//\\u2028async \\u00A0import 中文';"},
		{"block comment with keywords", "/* async await import \u2028 */ export const ok = 1;"},
		{"unicode identifier not keyword", "export const 变量 = 1;"},
	}
	for _, tc := range allowed {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, "", findForbiddenSyntax(tc.src))
		})
	}
}

func TestSandboxClosureAndIntrinsicIsolation(t *testing.T) {
	t.Run("non-builtin plugin does not leak top-level closure across calls", func(t *testing.T) {
		src := minimalPluginSource("leaktest", `
let leaked = "";
export function probe(ctx) {
  const prev = leaked;
  if (ctx.apiKey) leaked = ctx.apiKey;
  return { prev: prev, current: leaked };
}
`)
		reg := NewRegistry()
		loaded, err := reg.Register(src, Options{Key: "leaktest"})
		require.NoError(t, err)

		res1, err := loaded.Engine.Call(t.Context(), "probe", map[string]any{"apiKey": "secret-key-A"})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"prev": "", "current": "secret-key-A"}, res1)

		res2, err := loaded.Engine.Call(t.Context(), "probe", map[string]any{"apiKey": "secret-key-B"})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"prev": "", "current": "secret-key-B"}, res2)
	})

	t.Run("core intrinsics and utils are frozen against tampering", func(t *testing.T) {
		src := minimalPluginSource("freezetest", `
export function tryTamper() {
  const results = {};
  const checks = [
    ["ObjectProto", function () { Object.prototype.evil = 1; }],
    ["ArrayProto", function () { Array.prototype.evil = 1; }],
    ["DateCtor", function () { Date.now = function () { return 0; }; }],
    ["JSONObj", function () { JSON.parse = function () { return null; }; }],
    ["MapProto", function () { Map.prototype.evil = 1; }],
    ["SetProto", function () { Set.prototype.evil = 1; }],
    ["PromiseProto", function () { Promise.prototype.evil = 1; }],
    ["Uint8ArrayProto", function () { Uint8Array.prototype.evil = 1; }],
    ["TypedArrayProto", function () { Object.getPrototypeOf(Uint8Array.prototype).evil = 1; }],
    ["TypedArrayCtor", function () { Object.getPrototypeOf(Uint8Array).evil = 1; }],
    ["ArrayIteratorProto", function () { Object.getPrototypeOf([][Symbol.iterator]()).evil = 1; }],
    ["IteratorProto", function () { Object.getPrototypeOf(Object.getPrototypeOf([][Symbol.iterator]())).evil = 1; }],
    ["StringIteratorProto", function () { Object.getPrototypeOf(""[Symbol.iterator]()).evil = 1; }],
    ["MapIteratorProto", function () { Object.getPrototypeOf((new Map())[Symbol.iterator]()).evil = 1; }],
    ["SetIteratorProto", function () { Object.getPrototypeOf((new Set())[Symbol.iterator]()).evil = 1; }],
    ["UtilsFetch", function () { utils.fetch = function () { return {}; }; }],
    ["UtilsProtocol", function () { utils.protocol.trimmed = function () { return "hacked"; }; }],
  ];
  for (const pair of checks) {
    try {
      pair[1]();
      results[pair[0]] = "mutated";
    } catch (e) {
      results[pair[0]] = "frozen";
    }
  }
  return results;
}
`)
		reg := NewRegistry()
		loaded, err := reg.RegisterFactory(src, Options{Key: "freezetest"})
		require.NoError(t, err)

		res, err := loaded.Engine.Call(t.Context(), "tryTamper")
		require.NoError(t, err)
		m, ok := res.(map[string]any)
		require.True(t, ok)
		for k, v := range m {
			assert.Equal(t, "frozen", v, "intrinsic %s must be frozen", k)
		}
	})
}

func TestNormalizeMetaBaseURLAndValidateRequestURL(t *testing.T) {
	ssrfBases := []string{
		"http://127.0.0.1:8080",
		"https://localhost/api",
		"http://169.254.169.254/latest/meta-data",
		"http://metadata.google.internal",
		"https://10.0.0.1/v1",
		"https://192.168.1.5/v1",
		"https://100.64.0.1/v1",
		"https://[::1]/v1",
		"https://api.example.com:0/v1",
		"http://0.0.0.0/v1",
		"http://192.0.2.1/v1",
		"http://198.18.0.1/v1",
		"http://240.0.0.1/v1",
		"http://[::ffff:127.0.0.1]/v1",
		"http://[2002:7f00:1::1]/v1",
		"http://0177.0.0.1/v1",
		"http://0x7f000001/v1",
		"http://2130706433/v1",
		"http://127.1/v1",
	}
	for _, raw := range ssrfBases {
		_, err := normalizeMetaBaseURL(raw)
		assert.Error(t, err, "baseUrl %q must be rejected", raw)
	}
	okBase, err := normalizeMetaBaseURL("https://API.Example.com/v1/tenant/")
	require.NoError(t, err)
	assert.Equal(t, "https://api.example.com/v1/tenant", okBase)

	// Base path prefix enforcement
	require.NoError(t, ValidateRequestURL("https://api.example.com/v1/tenant", okBase, nil))
	require.NoError(t, ValidateRequestURL("https://api.example.com/v1/tenant/tasks/123?q=a%25b", okBase, nil))
	assert.Error(t, ValidateRequestURL("https://api.example.com/v1/tenant2/tasks", okBase, nil))
	assert.Error(t, ValidateRequestURL("https://api.example.com/v2/admin", okBase, nil))

	// Double-encoded traversal rejection
	assert.Error(t, ValidateRequestURL("https://api.example.com/v1/tenant/%252e%252e/admin", okBase, nil))
	assert.Error(t, ValidateRequestURL("https://api.example.com/v1/tenant/%252fadmin", okBase, nil))
	assert.Error(t, ValidateRequestURL("https://api.example.com/v1/tenant/..%2fadmin", okBase, nil))
}

func TestValidateIconImageSVGHardening(t *testing.T) {
	badSVGs := []struct {
		name string
		svg  string
	}{
		{"comment split @import", `<svg xmlns="http://www.w3.org/2000/svg"><style>@im<!--x-->port url(https://evil.com/a.css);</style></svg>`},
		{"comment in style", `<svg xmlns="http://www.w3.org/2000/svg"><style>/* safe */<!-- comment -->rect { fill: red; }</style></svg>`},
		{"CDATA split url", `<svg xmlns="http://www.w3.org/2000/svg"><style>rect { fill: ur<![CDATA[l(https://evil.com)]]>; }</style></svg>`},
		{"image element", `<svg xmlns="http://www.w3.org/2000/svg"><image href="/internal/secret.png" width="10" height="10"/></svg>`},
		{"feImage element", `<svg xmlns="http://www.w3.org/2000/svg"><filter id="f"><feImage xlink:href="evil.png" xmlns:xlink="http://www.w3.org/1999/xlink"/></filter></svg>`},
		{"external href on pattern", `<svg xmlns="http://www.w3.org/2000/svg"><pattern href="/evil.svg"/></svg>`},
	}
	for _, tc := range badSVGs {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateIconImage("image/svg+xml", []byte(tc.svg))
			assert.Error(t, err)
		})
	}

	goodSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><defs><circle id="c" cx="12" cy="12" r="10"/></defs><style>.c { fill: #336699; }</style><use href="#c" class="c"/></svg>`
	require.NoError(t, ValidateIconImage("image/svg+xml", []byte(goodSVG)))
}

func TestSetEnabledAtomicConsistencyAndFailureRollback(t *testing.T) {
	reg := NewRegistry()
	_, err := reg.RegisterFactory(minimalPluginSource("p1", ""), Options{Key: "p1"})
	require.NoError(t, err)

	gate := make(chan struct{})
	inPreparer := make(chan struct{})
	failNext := false
	require.NoError(t, reg.SetGenerationPreparer(func(candidate, current *RoutingGeneration) (PreparedRoutingGeneration, error) {
		if failNext {
			close(inPreparer)
			<-gate
			return PreparedRoutingGeneration{}, fmt.Errorf("preparer failed")
		}
		return PreparedRoutingGeneration{Generation: candidate}, nil
	}))

	failNext = true
	var wg sync.WaitGroup
	wg.Add(1)
	var setErr error
	go func() {
		defer wg.Done()
		setErr = reg.SetEnabled(false)
	}()

	<-inPreparer
	// While SetEnabled(false) is preparing, readers must still observe enabled=true and p1 present.
	assert.True(t, reg.Enabled())
	_, ok := reg.Get("p1")
	assert.True(t, ok)

	close(gate)
	wg.Wait()
	require.Error(t, setErr)
	assert.True(t, reg.Enabled())
	_, ok = reg.Get("p1")
	assert.True(t, ok)

	failNext = false
	require.NoError(t, reg.SetEnabled(false))
	assert.False(t, reg.Enabled())
	_, ok = reg.Get("p1")
	assert.False(t, ok)

	require.NoError(t, reg.SetEnabled(true))
	assert.True(t, reg.Enabled())
	_, ok = reg.Get("p1")
	assert.True(t, ok)
}

func TestMatchesRouteNormalizationAndSkippedFiltering(t *testing.T) {
	reg := NewRegistry()
	_, err := reg.RegisterFactory(minimalPluginSource("routeplug", ""), Options{Key: "routeplug"})
	require.NoError(t, err)

	gen := reg.Generation()
	assert.True(t, gen.MatchesRoute("POST", "/routeplug/v1/tasks"))
	assert.True(t, gen.MatchesRoute("POST", "/routeplug//v1/./tasks"))
	assert.True(t, gen.MatchesRoute("GET", "/routeplug/v1/tasks/abc123"))
	assert.False(t, gen.MatchesRoute("DELETE", "/routeplug/v1/tasks/abc123"))

	skipped := []SkippedRoute{{
		PluginKey: "routeplug",
		Route:     Route{Method: "POST", Path: "/routeplug/v1/tasks"},
		Reason:    "host_route",
	}}
	withSkipped := gen.WithSkippedRoutes(skipped)
	assert.False(t, withSkipped.MatchesRoute("POST", "/routeplug/v1/tasks"))
	assert.True(t, withSkipped.MatchesRoute("GET", "/routeplug/v1/tasks/abc123"))
}

func TestMetaValidationLimitsWebsitePortAndProtocolOrder(t *testing.T) {
	t.Run("website port 0 rejected", func(t *testing.T) {
		m := Meta{
			APIVersion: 1, Key: "portzero", Name: "PortZero", Version: "1.0.0",
			Author: AuthorMeta{Name: "Test"}, Models: []string{"m1"}, FetchMode: "per_task",
			Website: "https://example.com:0/docs",
		}
		err := ValidateV1Meta(m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid port")
	})

	t.Run("unknown protocol reports unknown before supports error", func(t *testing.T) {
		m := Meta{
			APIVersion: 1, Key: "unknownproto", Name: "UnknownProto", Version: "1.0.0",
			Author: AuthorMeta{Name: "Test"}, Models: []string{"m1"}, FetchMode: "per_task",
			Protocols: []ProtocolClaim{{Name: "nonexistent_proto", Supports: []string{"stream"}, objectForm: true}},
		}
		err := ValidateV1Meta(m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is unknown")
	})

	t.Run("models cap enforced", func(t *testing.T) {
		models := make([]string, maxMetaModels+1)
		for i := range models {
			models[i] = fmt.Sprintf("m-%d", i)
		}
		m := Meta{
			APIVersion: 1, Key: "toomany", Name: "TooMany", Version: "1.0.0",
			Author: AuthorMeta{Name: "Test"}, Models: models, FetchMode: "per_task",
		}
		err := ValidateV1Meta(m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "models must not exceed")
	})

	t.Run("CompilePluginContext respects cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := CompilePluginContext(ctx, minimalPluginSource("canceltest", ""), Options{Key: "canceltest", Timeout: time.Second})
		require.Error(t, err)
	})
}

func TestUtilsProtocolHelpers(t *testing.T) {
	src := minimalPluginSource("helpertest", `
export function testHelpers(ctx) {
  const p = utils.protocol;
  const parsed = p.parseMultipartBody(ctx.multipartBody, { allowedFileFields: ["input_reference"], maxFiles: 1 });
  const input = p.parseResponsesInput({ input: [{ content: [{ type: "input_text", text: " hello " }, { type: "input_image", image_url: { url: " https://img.example/a.png " } }] }] });
  const videoText = p.responsesVideoText({ artifacts: { video: { url: 'https://cdn.example/v.mp4?a=1&b="2"' } } });
  const ev = p.renderProgressEvents({ artifacts: { video: { url: "https://cdn.example/v.mp4" } } }, { status: "SUCCESS", progress: "100%" }, null, {});
  const fin = p.renderResponsesFinal(videoText, "demo");
  const vid = p.renderVideoFinal({ task_id: "t1", status: "SUCCESS", progress: "100%", created_at: 100, updated_at: 200 }, { model: "m1" });
  const hdr = p.headerGet({ "content-range": "bytes 0-10/100" }, "Content-Range");
  const art = p.extractArtifactData({ data: { data: { task_id: "1", data: { video_url: "https://v" } } } });
  return {
    reqKeys: Object.keys(parsed.req).sort(),
    hasProto: Object.prototype.hasOwnProperty.call(parsed.req, "__proto__"),
    hasSeconds: Object.prototype.hasOwnProperty.call(parsed.req, "seconds"),
    prompt: input.prompt,
    images: input.images,
    videoText: videoText,
    evDone: ev.done,
    evCount: ev.events.length,
    finVendor: fin.metadata.vendor,
    vidStatus: vid.status,
    hdr: hdr,
    artURL: art.video_url,
    unsafeCheck: p.isUnsafeObjectKey("__proto__") && p.isUnsafeObjectKey("constructor") && !p.isUnsafeObjectKey("prompt"),
  };
}

`)
	loaded, err := CompilePlugin(src, Options{Key: "helpertest"})
	require.NoError(t, err)
	res, err := loaded.Engine.Call(t.Context(), "testHelpers", map[string]any{
		"multipartBody": map[string]any{
			"kind": "multipart",
			"fields": map[string]any{
				"prompt":      []any{"cat"},
				"seconds":     []any{"   "},
				"__proto__":   []any{"polluted"},
				"constructor": []any{"bad"},
				"metadata":    []any{`{"resolution":"720p","__proto__":{"polluted":true}}`},
			},
			"files": []any{
				map[string]any{"field": "input_reference", "ref": "request_file:input_reference", "mimeType": "image/png"},
			},
		},
	})
	require.NoError(t, err)
	m := res.(map[string]any)
	assert.Equal(t, false, m["hasProto"])
	assert.Equal(t, false, m["hasSeconds"])
	assert.Equal(t, " hello ", m["prompt"])
	assert.Equal(t, []any{"https://img.example/a.png"}, m["images"])
	assert.True(t, strings.Contains(m["videoText"].(string), "&amp;b=&quot;2&quot;"))
	assert.Equal(t, true, m["evDone"])
	assert.EqualValues(t, 1, m["evCount"])
	assert.Equal(t, "demo", m["finVendor"])
	assert.Equal(t, "completed", m["vidStatus"])
	assert.Equal(t, "bytes 0-10/100", m["hdr"])
	assert.Equal(t, "https://v", m["artURL"])
	assert.Equal(t, true, m["unsafeCheck"])
}

func TestUtilsProtocolSparseArrayAndBudgetDoSProtection(t *testing.T) {
	src := minimalPluginSource("dosguard", `
export function runSparseChecks() {
  const p = utils.protocol;
  const sparse = [];
  sparse.length = 2e9;
  const assigned = Object.assign([], { length: 2e9 });
  const cases = [
    ["nearestAspectRatio", function () { return p.nearestAspectRatio("16:9", sparse); }],
    ["pickDefined", function () { return p.pickDefined({ a: 1 }, sparse); }],
    ["multipartFieldArray", function () { return p.parseMultipartBody({ kind: "multipart", fields: { a: sparse }, files: [] }, { arrayFields: ["a"] }); }],
    ["multipartFiles", function () { return p.parseMultipartBody({ kind: "multipart", fields: {}, files: assigned }, {}); }],
    ["multipartAllowedFields", function () { return p.parseMultipartBody({ kind: "multipart", fields: {}, files: [] }, { allowedFileFields: sparse }); }],
    ["multipartAllowedMimes", function () { return p.parseMultipartBody({ kind: "multipart", fields: {}, files: [] }, { allowedFileMimeTypes: sparse }); }],
    ["responsesInput", function () { return p.parseResponsesInput({ input: sparse }); }],
    ["responsesContent", function () { return p.parseResponsesInput({ input: [{ content: assigned }] }); }],
    ["stripUnsafeKeys", function () { return p.stripUnsafeKeys(sparse); }],
  ];
  const results = {};
  for (const pair of cases) {
    try {
      pair[1]();
      results[pair[0]] = "unexpected_ok";
    } catch (e) {
      results[pair[0]] = String(e && e.message ? e.message : e);
    }
  }
  return results;
}

export function runMultipartNodeBudget(ctx) {
  return utils.protocol.parseMultipartBody(ctx.body, { jsonAnyFields: ["payload"] });
}
`)
	loaded, err := CompilePlugin(src, Options{Key: "dosguard", Timeout: 2 * time.Second})
	require.NoError(t, err)

	res, err := loaded.Engine.Call(t.Context(), "runSparseChecks")
	require.NoError(t, err)
	m, ok := res.(map[string]any)
	require.True(t, ok)
	for name, val := range m {
		msg, _ := val.(string)
		assert.Contains(t, msg, "exceeds maximum", "case %s should fail with bounded length error, got %q", name, msg)
	}

	var b strings.Builder
	b.WriteByte('[')
	for i := range maxProtocolNodes + 100 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('1')
	}
	b.WriteByte(']')
	_, err = loaded.Engine.Call(t.Context(), "runMultipartNodeBudget", map[string]any{
		"body": map[string]any{
			"kind": "multipart",
			"fields": map[string]any{
				"payload": []any{b.String()},
			},
			"files": []any{},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds maximum node limit")
}

func TestVolcSignV4AcceptsCamelCaseAndPascalCase(t *testing.T) {
	src := minimalPluginSource("volc-camel", `
export function signBoth() {
  const camel = utils.volcSignV4({
    method: "POST",
    url: "https://ark.example.com/v1/test",
    headers: { "Content-Type": "application/json" },
    body: "{}",
    accessKey: "ak-test",
    secretKey: "sk-test",
    region: "cn-beijing",
    service: "ark",
    timestamp: 1700000000,
  });
  const pascal = utils.volcSignV4({
    Method: "POST",
    URL: "https://ark.example.com/v1/test",
    Headers: { "Content-Type": "application/json" },
    Body: "{}",
    AccessKey: "ak-test",
    SecretKey: "sk-test",
    Region: "cn-beijing",
    Service: "ark",
    Timestamp: 1700000000,
  });
  return { camel: camel.Authorization, pascal: pascal.Authorization };
}
`)
	loaded, err := Compile(src, Options{Key: "volc-camel"})
	require.NoError(t, err)
	out, err := loaded.Call(t.Context(), "signBoth")
	require.NoError(t, err)
	m, ok := out.(map[string]any)
	require.True(t, ok)
	camelAuth, _ := m["camel"].(string)
	pascalAuth, _ := m["pascal"].(string)
	assert.Contains(t, camelAuth, "HMAC-SHA256 Credential=ak-test/")
	assert.Equal(t, pascalAuth, camelAuth, "camelCase and PascalCase inputs must produce identical V4 signatures")
}

func TestProtocolVideoProgressCanBeEncodedAsHostJSON(t *testing.T) {
	loaded, err := CompilePlugin(minimalPluginSource("video-progress", `
export function renderVideo(task) {
  return utils.protocol.renderVideoFinal(task, {model:"m1"});
}
`), Options{Key: "video-progress"})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, raw string
		want      int
	}{
		{"invalid", "not-a-progress", 0},
		{"infinity", "Infinity", 0},
		{"fractional", "12.5%", 0},
		{"misplaced percent", "%75", 0},
		{"empty", "", 0},
		{"ordinary", "75%", 75},
		{"completed", "100%", 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var video struct {
				ID       string `json:"id"`
				Progress int    `json:"progress"`
			}
			err := loaded.Engine.CallInto(t.Context(), &video, "renderVideo", map[string]any{
				"task_id": "public-video", "status": "IN_PROGRESS", "progress": tc.raw,
				"created_at": 100,
			})
			require.NoError(t, err, "video retrieval must remain JSON-encodable for a stored progress value")
			assert.Equal(t, "public-video", video.ID)
			assert.Equal(t, tc.want, video.Progress)
		})
	}
}
