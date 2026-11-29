package jsplugin

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	vertexcore "github.com/QuantumNous/new-api/relay/channel/vertex"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskAdaptorBuildsMultipartFromJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	source := `
export const meta = {apiVersion:1,key:"json-multipart",name:"JSON Multipart",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  const parts = [{name:"model",value:"m"},{name:"prompt",value:ctx.requestBody.prompt},{name:"tag",value:"first"},{name:"tag",value:"second"},{name:"empty",value:""}];
  if (ctx.requestBody.reference) parts.push({name:"input_reference",fileRef:"request_file:input_reference"});
  return {url:ctx.baseUrl+"/submit",headers:{"Content-Type":ctx.requestHeaders["Content-Type"]},bodyType:"multipart",parts};
}
export function parseSubmitResponse(){return {taskId:"1"}} export function buildQueryRequest(){return {url:"https://example.com"}} export function parseTaskResult(){return {status:"SUCCESS"}}
`
	plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{})
	require.NoError(t, err)
	for _, testCase := range []struct {
		name      string
		reference bool
		wantError string
	}{
		{name: "text fields"},
		{name: "file reference requires an upload", reference: true, wantError: "multipart boundary not found"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			adaptor := New(plugin)
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: "https://provider.example"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			adaptor.Init(info)
			request := map[string]any{"model": "m", "prompt": "paper plane", "reference": testCase.reference}
			encoded, err := common.Marshal(request)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(encoded))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("task_request", request)

			body, err := adaptor.BuildRequestBody(c, info)
			if testCase.wantError != "" {
				require.EqualError(t, err, testCase.wantError)
				assert.Nil(t, body)
				return
			}
			require.NoError(t, err)
			upstreamRequest := httptest.NewRequest(http.MethodPost, "https://provider.example/submit", body)
			require.NoError(t, adaptor.BuildRequestHeader(c, upstreamRequest, info))
			assert.Equal(t, "application/json", c.GetHeader("Content-Type"))
			mediaType, params, err := mime.ParseMediaType(upstreamRequest.Header.Get("Content-Type"))
			require.NoError(t, err)
			assert.Equal(t, "multipart/form-data", mediaType)
			require.NotEmpty(t, params["boundary"])
			require.NoError(t, upstreamRequest.ParseMultipartForm(1024))
			t.Cleanup(func() { require.NoError(t, upstreamRequest.MultipartForm.RemoveAll()) })
			assert.Equal(t, map[string][]string{
				"model": {"m"}, "prompt": {"paper plane"}, "tag": {"first", "second"}, "empty": {""},
			}, upstreamRequest.MultipartForm.Value)
			assert.Empty(t, upstreamRequest.MultipartForm.File)
		})
	}
}

func TestSubmitContextExcludesUserSetting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	source := `
export const meta = {apiVersion:1,key:"no-user-setting",name:"No User Setting",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url:ctx.baseUrl+"/submit",body:{hasUserSetting:("userSetting" in ctx)}};
}
export function parseSubmitResponse(){return {taskId:"1"}} export function buildQueryRequest(){return {url:"https://example.com"}} export function parseTaskResult(){return {status:"SUCCESS"}}
`
	plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{})
	require.NoError(t, err)

	adaptor := New(plugin)
	info := &relaycommon.RelayInfo{
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://provider.example"},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{},
	}
	adaptor.Init(info)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader([]byte(`{"model":"m","prompt":"hi"}`)))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("task_request", map[string]any{"model": "m", "prompt": "hi"})

	ctx := adaptor.submitContext(c, info)
	_, exists := ctx["userSetting"]
	assert.False(t, exists, "userSetting must never be exposed to JS task plugins")

	body, err := adaptor.BuildRequestBody(c, info)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, common.DecodeJson(body, &payload))
	assert.Equal(t, false, payload["hasUserSetting"])
}

func TestResolveAuthHashedKeySingleflightAndCapacity(t *testing.T) {
	origAcquire := acquireAccessToken
	t.Cleanup(func() {
		acquireAccessToken = origAcquire
		pluginAuthCacheMu.Lock()
		pluginAuthCache = make(map[string]cachedAuth)
		pluginAuthCacheMu.Unlock()
	})
	pluginAuthCacheMu.Lock()
	pluginAuthCache = make(map[string]cachedAuth)
	pluginAuthCacheMu.Unlock()

	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	acquireAccessToken = func(creds vertexcore.Credentials, proxy string) (string, error) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return "tok-" + creds.ProjectID, nil
	}

	credJSON := `{"project_id":"proj-1","private_key":"-----BEGIN PRIVATE KEY-----\nSUPER_SECRET_KEY\n-----END PRIVATE KEY-----"}`
	meta := pluginruntime.AuthMeta{Type: "oauth2_jwt"}

	const workers = 4
	results := make([]map[string]any, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = resolveAuth(meta, credJSON, "http://proxy.internal")
		}(i)
	}

	<-started
	close(release)
	wg.Wait()

	assert.Equal(t, int32(1), calls.Load())
	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, "Bearer tok-proj-1", results[i]["authHeader"])
		assert.Equal(t, "proj-1", results[i]["projectId"])
	}

	expectedKey := pluginAuthCacheKey(credJSON, "http://proxy.internal")
	pluginAuthCacheMu.RLock()
	require.Len(t, pluginAuthCache, 1)
	for k := range pluginAuthCache {
		assert.Equal(t, expectedKey, k)
		assert.NotContains(t, k, "SUPER_SECRET_KEY")
	}
	pluginAuthCacheMu.RUnlock()

	now := time.Now()
	for i := range maxPluginAuthCacheEntries + 16 {
		key := pluginAuthCacheKey(fmt.Sprintf("key-%d", i), "")
		storeCachedPluginAuth(key, cachedAuth{
			header:    "Bearer tok",
			projectID: "p",
			expiresAt: now.Add(time.Duration(i+1) * time.Minute),
		}, now)
	}
	pluginAuthCacheMu.RLock()
	assert.LessOrEqual(t, len(pluginAuthCache), maxPluginAuthCacheEntries)
	pluginAuthCacheMu.RUnlock()
}

func TestParseResponseAlwaysMarksNoRetryAndAmbiguousOn2xxFailures(t *testing.T) {
	// D2-04: any post-2xx failure in ParseResponse (forbidden clientResponse,
	// empty taskId, or oversized taskData) must set NoRetry=true and mark
	// task_submit_ambiguous so paid work is never re-submitted or auto-refunded.
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name string
		js   string
	}{
		{
			name: "forbidden clientResponse",
			js:   `export function parseSubmitResponse() { return {taskId:"t1", clientResponse:{ok:true}}; }`,
		},
		{
			name: "empty taskId",
			js:   `export function parseSubmitResponse() { return {taskId:"   "}; }`,
		},
		{
			name: "oversized taskData",
			js:   `export function parseSubmitResponse() { return {taskId:"t1", taskData:{blob:"x".repeat(1200000)}}; }`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := `
export const meta = {apiVersion:1,key:"noretry-test",name:"NoRetry",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url:ctx.baseUrl+"/submit",body:{}}; }
` + tc.js + `
export function buildQueryRequest(ctx) { return {url:ctx.baseUrl+"/q/"+ctx.taskId}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }`
			plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{Key: "noretry-test"})
			require.NoError(t, err)
			adaptor := New(plugin)
			info := &relaycommon.RelayInfo{
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example", ApiKey: "k", UpstreamModelName: "m"},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "pub_1"},
			}
			adaptor.Init(info)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"up_1"}`)),
			}
			submitted, taskErr := adaptor.ParseResponse(c, resp, info)
			assert.Nil(t, submitted)
			require.NotNil(t, taskErr)
			assert.True(t, taskErr.NoRetry, "post-2xx ParseResponse error must set NoRetry=true")
			assert.True(t, c.GetBool("task_submit_ambiguous"), "post-2xx ParseResponse error must mark task_submit_ambiguous")
		})
	}
}
