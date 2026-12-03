package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R5_P0_01_AllBuiltinPluginsAdmittedWithRealOuterRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	outer := gin.New()
	SetApiRouter(outer)
	SetRelayRouter(outer)
	SetTaskPluginProtocolRouter(outer)
	SetVideoRouter(outer)
	SetTaskRouter(outer)
	SetAdtyWebRoutes(outer)

	reg := jsplugin.NewRegistry()
	builtinKeys := []string{"alibaba", "doubao", "hailuo", "jimeng", "kling", "vertex-ai", "vidu", "xai"}
	for _, key := range builtinKeys {
		source, err := plugins.Source(key)
		require.NoError(t, err, "load builtin source %s", key)
		_, err = reg.RegisterFactory(source, jsplugin.Options{Key: key})
		require.NoError(t, err, "register builtin plugin %s", key)
	}

	var capturedKey string
	var capturedRoute jsplugin.Route
	var capturedParams map[string]string
	builder := newPluginGenerationBuilder(outer.Routes(), nil, func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		binding := group.Bindings[0]
		return []gin.HandlerFunc{
			func(c *gin.Context) {
				capturedKey = binding.Plugin.Meta.Key
				capturedRoute = binding.Route
				capturedParams = jsplugin.RouteParams(c.Params, binding.Route)
				c.Status(http.StatusOK)
			},
		}
	})
	require.NoError(t, reg.SetGenerationPreparer(builder.prepare))

	assert.Empty(t, reg.RoutingErrors(), "all 8 builtin task plugins must be admitted without routing errors")

	gen := reg.Generation()
	require.NotNil(t, gen)
	for _, key := range builtinKeys {
		_, ok := gen.Get(key)
		assert.True(t, ok, "builtin plugin %q must be active in published generation", key)
	}

	// Verify previously rejected channel types remain registered.
	hailuo, ok := gen.GetByChannelType(35)
	require.True(t, ok)
	assert.Equal(t, "hailuo", hailuo.Meta.Key)
	kling, ok := gen.GetByChannelType(50)
	require.True(t, ok)
	assert.Equal(t, "kling", kling.Meta.Key)
	xai, ok := gen.GetByChannelType(48)
	require.True(t, ok)
	assert.Equal(t, "xai", xai.Meta.Key)

	// Verify conflicting top-level routes are skipped while /{key} pinned routes remain active.
	skippedByKey := make(map[string]string)
	for _, sr := range gen.SkippedRoutes() {
		skippedByKey[sr.PluginKey+" "+sr.Route.Method+" "+sr.Route.Path] = sr.Reason
	}
	assert.Equal(t, "host_route", skippedByKey["hailuo GET /v1/files/retrieve"])
	assert.Equal(t, "host_route", skippedByKey["xai GET /v1/videos/:request_id"])
	assert.Equal(t, "host_namespace", skippedByKey["jimeng POST /api/common/v3/submit_task_v2"])
	assert.Equal(t, "host_namespace", skippedByKey["jimeng POST /api/common/v3/get_result_v2"])

	assert.False(t, gen.MatchesRoute(http.MethodGet, "/v1/files/retrieve"))
	assert.True(t, gen.MatchesRoute(http.MethodGet, "/hailuo/v1/files/retrieve"))
	assert.False(t, gen.MatchesRoute(http.MethodGet, "/v1/videos/req-1"))
	assert.True(t, gen.MatchesRoute(http.MethodGet, "/xai/v1/videos/req-1"))
	assert.True(t, gen.MatchesRoute(http.MethodPost, "/v1/videos/generations"))
	assert.True(t, gen.MatchesRoute(http.MethodPost, "/xai/v1/videos/generations"))
	assert.True(t, gen.MatchesRoute(http.MethodPost, "/v1/videos/text2video"))
	assert.True(t, gen.MatchesRoute(http.MethodGet, "/v1/videos/text2video/task-1"))
	assert.True(t, gen.MatchesRoute(http.MethodGet, "/kling/tasks"))
	assert.True(t, gen.MatchesRoute(http.MethodGet, "/tasks"))
	assert.False(t, gen.MatchesRoute(http.MethodPost, "/api/common/v3/submit_task_v2"))
	assert.True(t, gen.MatchesRoute(http.MethodPost, "/jimeng/api/common/v3/submit_task_v2"))

	// Verify positional wildcards from RouteGroups() map back to declared param names via RouteParams().
	req := httptest.NewRequest(http.MethodGet, "/xai/v1/videos/req-789", nil)
	rec := httptest.NewRecorder()
	gen.RuntimeHandler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "xai", capturedKey)
	assert.Equal(t, "request_id", capturedRoute.TaskIDParam)
	assert.Equal(t, map[string]string{"request_id": "req-789"}, capturedParams)
}

func TestModeF_R6_P1_02_PreflightAndFactoryPrecedence(t *testing.T) {
	gin.SetMode(gin.TestMode)

	outer := gin.New()
	SetApiRouter(outer)
	SetRelayRouter(outer)
	SetTaskPluginProtocolRouter(outer)
	SetVideoRouter(outer)
	SetTaskRouter(outer)
	SetAdtyWebRoutes(outer)

	conflictingSrc := `export const meta = {
  apiVersion: 1,
  key: "aaa-custom",
  name: "AAA Custom",
  version: "1.0.0",
  author: { name: "Test" },
  models: ["aaa-custom-video"],
  fetchMode: "per_task",
  routes: [
    { method: "POST", path: "/v1/videos/text2video", type: "submit", decode: "dec", render: "ren" },
  ],
};
export const native = {
  dec(ctx) { return { kind: "submit", model: "aaa-custom-video", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { url: "https://example.test/submit", method: "POST", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t1", taskData: {} }; }
export function buildQueryRequest() { return { url: "https://example.test/query", method: "GET" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`
	tempReg := jsplugin.NewRegistry()
	conflicting, err := tempReg.Register(conflictingSrc, jsplugin.Options{})
	require.NoError(t, err)

	// 1. Live generation preflight MUST reject native-route conflict naming "kling".
	liveReg := jsplugin.NewRegistry()
	for _, key := range []string{"kling", "xai"} {
		src, srcErr := plugins.Source(key)
		require.NoError(t, srcErr)
		_, regErr := liveReg.RegisterFactory(src, jsplugin.Options{Key: key})
		require.NoError(t, regErr)
	}
	builder := newPluginGenerationBuilder(outer.Routes(), nil, productionPluginRouteHandlers)
	require.NoError(t, liveReg.SetGenerationPreparer(builder.prepare))

	preflightErr := liveReg.PreflightCandidate(conflicting)
	require.Error(t, preflightErr, "PreflightCandidate must reject native-route conflict with kling")
	assert.Contains(t, preflightErr.Error(), "kling")

	// 2. Cold bootstrap with alphabetically-earlier conflicting override present BEFORE SetGenerationPreparer:
	// built-in factory "kling" MUST win and NEVER be evicted by "aaa-custom".
	coldReg := jsplugin.NewRegistry()
	klingSrc, err := plugins.Source("kling")
	require.NoError(t, err)
	_, err = coldReg.RegisterFactory(klingSrc, jsplugin.Options{Key: "kling"})
	require.NoError(t, err)
	_, err = coldReg.Register(conflictingSrc, jsplugin.Options{})
	require.NoError(t, err)

	require.NoError(t, coldReg.SetGenerationPreparer(builder.prepare))
	coldGen := coldReg.Generation()
	require.NotNil(t, coldGen)
	_, klingActive := coldGen.Get("kling")
	assert.True(t, klingActive, "factory plugin kling must never be evicted by alphabetically-earlier override")
	_, customActive := coldGen.Get("aaa-custom")
	assert.False(t, customActive, "conflicting override aaa-custom must be rejected into routingErrors")
	assert.Contains(t, coldReg.RoutingErrors()["aaa-custom"], "kling")
}
