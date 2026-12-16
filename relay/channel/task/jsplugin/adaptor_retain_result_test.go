package jsplugin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P1_09_RetainResultFalseAllowsOversizedImmediateTaskDataAndStreamAccumulation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	retainFalse := false

	t.Run("immediate terminal JSON taskData exceeds 1MiB", func(t *testing.T) {
		source := `
export const meta = {apiVersion:1,key:"retain-false-json",name:"RetainFalseJSON",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url:ctx.baseUrl+"/submit",body:{}}; }
export function parseSubmitResponse() { return {taskId:"t1", taskData:{blob:"x".repeat(1200000)}, immediate:{status:"SUCCESS"}}; }
export function buildQueryRequest(ctx) { return {url:ctx.baseUrl+"/q/"+ctx.taskId}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }`
		plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{Key: "retain-false-json"})
		require.NoError(t, err)
		adaptor := New(plugin)
		info := &relaycommon.RelayInfo{
			ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example", ApiKey: "k", UpstreamModelName: "m"},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "pub_1"},
		}
		adaptor.Init(info)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/native/img", nil)
		c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
			Plugin: plugin,
			Route:  pluginruntime.Route{Method: http.MethodPost, Path: "/v1/native/img", RetainResult: &retainFalse},
		})
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}
		submitted, taskErr := adaptor.ParseResponse(c, resp, info)
		require.Nil(t, taskErr)
		require.NotNil(t, submitted)
		assert.Greater(t, len(submitted.TaskData), maxTaskPluginPersistedJSONBytes)
	})

	t.Run("non-immediate async taskData still rejects over 1MiB even with retainResult false", func(t *testing.T) {
		source := `
export const meta = {apiVersion:1,key:"retain-false-async",name:"RetainFalseAsync",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url:ctx.baseUrl+"/submit",body:{}}; }
export function parseSubmitResponse() { return {taskId:"t1", taskData:{blob:"x".repeat(1200000)}}; }
export function buildQueryRequest(ctx) { return {url:ctx.baseUrl+"/q/"+ctx.taskId}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }`
		plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{Key: "retain-false-async"})
		require.NoError(t, err)
		adaptor := New(plugin)
		info := &relaycommon.RelayInfo{
			ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example", ApiKey: "k", UpstreamModelName: "m"},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "pub_2"},
		}
		adaptor.Init(info)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/native/img", nil)
		c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
			Plugin: plugin,
			Route:  pluginruntime.Route{Method: http.MethodPost, Path: "/v1/native/img", RetainResult: &retainFalse},
		})
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
		}
		submitted, taskErr := adaptor.ParseResponse(c, resp, info)
		assert.Nil(t, submitted)
		require.NotNil(t, taskErr)
		assert.True(t, taskErr.NoRetry)
	})

	t.Run("SSE delta stream accumulation exceeds 1MiB when retainResult false", func(t *testing.T) {
		source := `
export const meta = {apiVersion:1,key:"retain-false-sse",name:"RetainFalseSSE",version:"1.0.0",author:{name:"Test"},models:["m"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url:ctx.baseUrl+"/submit",body:{},responseType:"sse"}; }
export function parseSubmitEventDelta(ctx, ev, state) {
	const count = (state && state.count ? state.count : 0) + 1;
	const changes = count === 1
		? [{op:"set", path:[], value:{chunks:[ev.data]}}]
		: [{op:"append", path:["chunks"], value:ev.data}];
	return {
		changes,
		state: {count},
		done: count >= 3
	};
}
export function parseSubmitResponse(ctx, res) {
	return {taskId:"t-sse", taskData:res.body, immediate:{status:"SUCCESS"}};
}
export function buildQueryRequest(ctx) { return {url:ctx.baseUrl+"/q/"+ctx.taskId}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }`
		plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{Key: "retain-false-sse"})
		require.NoError(t, err)
		adaptor := New(plugin)
		info := &relaycommon.RelayInfo{
			ChannelMeta:   &relaycommon.ChannelMeta{ChannelBaseUrl: "https://upstream.example", ApiKey: "k", UpstreamModelName: "m"},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "pub_3"},
		}
		adaptor.Init(info)
		adaptor.submit = &requestDescriptor{ResponseType: "sse"}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/native/sse", nil)
		c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
			Plugin: plugin,
			Route:  pluginruntime.Route{Method: http.MethodPost, Path: "/v1/native/sse", RetainResult: &retainFalse},
		})
		chunk := strings.Repeat("a", 450000)
		sseBody := "data: " + chunk + "\n\n" + "data: " + chunk + "\n\n" + "data: " + chunk + "\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		}
		submitted, taskErr := adaptor.ParseResponse(c, resp, info)
		require.Nil(t, taskErr)
		require.NotNil(t, submitted)
		assert.Greater(t, len(submitted.TaskData), maxTaskPluginPersistedJSONBytes)
	})
}
