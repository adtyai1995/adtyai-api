package jsplugin

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	runtimeplugin "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginOutboundClientRoutesAllowedHostThroughChannelProxy(t *testing.T) {
	prev := system_setting.GetFetchSetting()
	applyFetch := func(enableSSRF, allowPrivate bool, ports []string) {
		rawPorts, err := common.Marshal(ports)
		require.NoError(t, err)
		b := func(v bool) string {
			if v {
				return "true"
			}
			return "false"
		}
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": b(enableSSRF),
			"fetch_setting.allow_private_ip":       b(allowPrivate),
			"fetch_setting.allowed_ports":          string(rawPorts),
		}))
	}
	t.Cleanup(func() {
		applyFetch(prev.EnableSSRFProtection, prev.AllowPrivateIp, prev.AllowedPorts)
	})

	var proxyHits atomic.Int32
	var receivedHost atomic.Value
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		receivedHost.Store(r.Host)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer proxySrv.Close()

	// Enable SSRF protection while disallowing private IPs to verify private
	// targets on allowedHosts are still blocked even when a channel proxy is set.
	applyFetch(true, false, []string{"80", "443"})
	_, _, err := pluginOutboundClient(
		"https://api.vendor.example",
		proxySrv.URL,
		"http://127.0.0.1/secret",
		appdto.ChannelSettings{Proxy: proxySrv.URL},
	)
	require.Error(t, err)

	// With public/allowed target, requests to allowedHosts must flow through
	// the configured channel proxy instead of bypassing it.
	applyFetch(true, true, []string{"80", "443"})
	client, cleanup, err := pluginOutboundClient(
		"https://api.vendor.example",
		"",
		"http://93.184.216.34/asset.json",
		appdto.ChannelSettings{Proxy: proxySrv.URL},
	)
	require.NoError(t, err)
	require.NotNil(t, client)
	require.NotNil(t, cleanup, "ephemeral SSRF proxy client must return a cleanup hook")
	defer cleanup()

	resp, err := client.Get("http://93.184.216.34/asset.json")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, proxyHits.Load())
	assert.Equal(t, "93.184.216.34", receivedHost.Load())
}

func TestFactoryDeliveryAcrossUpgrade(t *testing.T) {
	for _, tc := range []struct{ key, old, model, body string }{
		{"alibaba", "1.5.1", "wan2.6-t2v", `{"output":{"task_status":"SUCCEEDED"}}`},
		{"alibaba", "1.5.1", "wan2.6-image", `{"output":{"task_status":"SUCCEEDED","choices":[{"message":{"content":[{"text":"only text"}]}}]}}`},
		{"doubao", "1.5.1", "doubao-seedance-1-0-pro-250528", `{"status":"succeeded","content":{"file_url":"https://cdn.example/model","last_frame_url":"https://cdn.example/preview.png"}}`},
		{"hailuo", "1.5.0", "MiniMax-Hailuo-2.3", `{"status":"Success","file_id":{}}`},
		{"jimeng", "1.2.0", "jimeng_vgfm_t2v_l20", `{"code":10000,"data":{"status":"done"}}`},
		{"kling", "1.2.1", "kling-v1", `{"data":{"task_status":"succeed","task_result":{"videos":[]}}}`},
		{"xai", "1.2.0", "grok-imagine-video", `{"status":"done"}`},
		{"vidu", "1.2.0", "viduq3-pro", `{"state":"success","creations":[{"url":"not-a-url"}]}`},
		{"vertex-ai", "1.3.1", "veo-3.0-generate-001", `{"name":"op","done":true,"response":{"videos":[{"gcsUri":{},"bytesBase64Encoded":true,"mimeType":"video/mp4"}]}}`},
		{"vertex-ai", "1.3.1", "gemini-omni-1.2-flash", `{"status":"completed","steps":[{"type":"model_output","content":[{"type":"video","data":{"invalid":true},"uri":{}}]}]}`},
	} {
		archived, ok := plugins.ArchivedFactory(tc.key, tc.old)
		require.True(t, ok)
		current, ok := runtimeplugin.DefaultRegistry.FactoryPlugin(tc.key)
		require.True(t, ok)
		for _, driver := range []*runtimeplugin.LoadedPlugin{archived, current} {
			t.Run(tc.model+"/"+driver.Meta.Version, func(t *testing.T) {
				a := New(driver)
				a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeNewAPI, ApiKey: "local"}})
				task := &model.Task{TaskID: "task_public", Action: constant.TaskActionTextToVideo, Properties: model.Properties{OriginModelName: tc.model}, Data: []byte(tc.body)}
				if tc.model == "wan2.6-image" {
					task.Action = "text_to_image"
				}
				result, err := a.ParseTaskResult(t.Context(), task, &http.Response{StatusCode: 200}, task.Data)
				require.NoError(t, err)
				require.Equal(t, model.TaskStatusFailure, result.Status)
				assert.Nil(t, result.ExtractUsage)
				if tc.key == "jimeng" || tc.key == "xai" {
					task.Status = model.TaskStatusFailure
					view, err := a.NativeView(task)
					require.NoError(t, err)
					raw, err := common.Marshal(view)
					require.NoError(t, err)
					method := "videoStatus"
					if tc.key == "jimeng" {
						method = "taskResult"
					}
					out, err := driver.Engine.CallPath(t.Context(), "native", []string{method}, map[string]any{}, runtimeplugin.RawJSON(raw))
					require.NoError(t, err)
					assert.NotContains(t, out.(map[string]any), "usage")
					assert.NotContains(t, fmt.Sprint(out), "done")
				}
			})
		}
	}
}

func TestPinnedArtifactMatchesSelectedOutput(t *testing.T) {
	for _, tc := range []struct{ key, old, model, body string }{
		{"kling", "1.2.1", "kling-4.0", `{"data":[{"id":"other","status":"succeeded","outputs":[{"type":"video","url":"https://cdn.example/other.mp4"}]},{"id":"target","status":"succeeded","outputs":[{"type":"video"},{"type":"video","url":"https://cdn.example/out.mp4"}]}]}`},
		{"alibaba", "1.5.1", "wan2.6-t2v", `{"output":{"task_status":"SUCCEEDED","video_url":"https://cdn.example/out.mp4","results":[{"url":"https://cdn.example/thumb.png"}]}}`},
		{"vidu", "1.2.0", "viduq3-pro", `{"state":"success","creations":[{},{"url":"https://cdn.example/out.mp4"}]}`},
	} {
		archived, ok := plugins.ArchivedFactory(tc.key, tc.old)
		require.True(t, ok)
		current, ok := runtimeplugin.DefaultRegistry.FactoryPlugin(tc.key)
		require.True(t, ok)
		for _, driver := range []*runtimeplugin.LoadedPlugin{archived, current} {
			t.Run(tc.key+"/"+driver.Meta.Version, func(t *testing.T) {
				a := New(driver)
				a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeNewAPI, ApiKey: "local"}})
				task := &model.Task{TaskID: "task_public", Action: constant.TaskActionTextToVideo, Properties: model.Properties{OriginModelName: tc.model}, PrivateData: model.TaskPrivateData{UpstreamTaskID: "target"}, Data: []byte(tc.body)}
				if tc.key == "kling" {
					task.PrivateData.PluginState = []byte(`{"resolution":"1080p","dynamic_range":"sdr"}`)
				}
				result, err := a.ParseTaskResult(t.Context(), task, &http.Response{StatusCode: 200}, task.Data)
				require.NoError(t, err)
				require.Equal(t, model.TaskStatusSuccess, result.Status)
				assert.Equal(t, "https://cdn.example/out.mp4", result.Url)
				task.Status = model.TaskStatusSuccess
				items, err := a.ListArtifacts(task)
				require.NoError(t, err)
				require.Len(t, items, 1)
				assert.Equal(t, "video", items[0].Type)
				d, err := a.BuildContentRequest(t.Context(), task, items[0].Key, channel.TaskArtifactClientRequest{Method: "GET"})
				require.NoError(t, err)
				assert.Equal(t, result.Url, d.URL)
				if tc.key == "kling" {
					task.PrivateData.UpstreamTaskID = "unmatched"
					_, err = a.ListArtifacts(task)
					require.Error(t, err)
				}
			})
		}
	}
}

func TestVertexPinnedVideoLocation(t *testing.T) {
	archived, ok := plugins.ArchivedFactory("vertex-ai", "1.3.1")
	require.True(t, ok)
	current, ok := runtimeplugin.DefaultRegistry.FactoryPlugin("vertex-ai")
	require.True(t, ok)
	for _, driver := range []*runtimeplugin.LoadedPlugin{archived, current} {
		t.Run(driver.Meta.Version, func(t *testing.T) {
			a := New(driver)
			a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeNewAPI, ApiKey: "local"}})
			task := &model.Task{Status: model.TaskStatusSuccess, TaskID: "task_vertex", Action: constant.TaskActionTextToVideo, Properties: model.Properties{OriginModelName: "gemini-omni-1.2-flash"}, PrivateData: model.TaskPrivateData{UpstreamTaskID: "job"}}
			result, err := a.ParseTaskResult(t.Context(), task, &http.Response{StatusCode: 200}, []byte(`{"status":"completed","steps":[{"type":"model_output","content":[{"type":"video"},{"type":"video","data":"YWJj"}]}]}`))
			require.NoError(t, err)
			require.Equal(t, model.TaskStatusSuccess, result.Status)
			task.PrivateData.PluginState = result.PluginState
			task.Data = []byte(`{"status":"completed","steps":[{"type":"model_output","content":[{"type":"video"},{"type":"video"}]}]}`)
			hook, err := a.taskArtifactContext(task)
			require.NoError(t, err)
			hook["auth"] = map[string]any{"projectId": "demo"}
			hook["baseUrl"] = "https://upstream.invalid"
			hook["artifactKey"] = "video"
			hook["upstreamTaskId"] = "job"
			request, err := a.requestDescriptor(t.Context(), "buildContentRequest", hook)
			require.NoError(t, err)
			path, err := normalizeContentPath(request.ContentPath)
			require.NoError(t, err)
			assert.Equal(t, "steps[0].content[1].data", path)
			task.PrivateData.PluginState = nil
			task.Properties.OriginModelName = "veo-3.0-generate-001"
			task.Data = []byte(`{"name":"operation","done":true,"response":{"videos":[{"gcsUri":"gs://bucket/out.mp4"}]}}`)
			video, err := a.ConvertToOpenAIVideo(task)
			require.NoError(t, err)
			assert.Contains(t, string(video), "gs://bucket/out.mp4")
		})
	}
}

func TestModeFR28_P2_06_QueryRedirectAllowsAllowedHostAndStripsUntrustedOrigin(t *testing.T) {
	prev := system_setting.GetFetchSetting()
	applyFetch := func(enableSSRF, allowPrivate bool, ports []string) {
		rawPorts, err := common.Marshal(ports)
		require.NoError(t, err)
		b := func(v bool) string {
			if v {
				return "true"
			}
			return "false"
		}
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": b(enableSSRF),
			"fetch_setting.allow_private_ip":       b(allowPrivate),
			"fetch_setting.allowed_ports":          string(rawPorts),
		}))
	}
	t.Cleanup(func() {
		applyFetch(prev.EnableSSRFProtection, prev.AllowPrivateIp, prev.AllowedPorts)
	})

	var apiSawAuth, cdnSawAuth atomic.Value
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "93.184.216.34":
			apiSawAuth.Store(r.Header.Get("Authorization"))
			http.Redirect(w, r, "http://93.184.216.35/signed-result.json", http.StatusFound)
		case "93.184.216.35":
			cdnSawAuth.Store(r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"done"}`))
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer proxySrv.Close()

	applyFetch(true, true, []string{"80", "443"})

	current, ok := runtimeplugin.DefaultRegistry.FactoryPlugin("alibaba")
	require.True(t, ok)
	copied := *current
	copied.Meta.AllowedHosts = []string{"93.184.216.34"}
	a := New(&copied)
	a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:    constant.ChannelTypeTaskPlugin,
		ChannelBaseUrl: "http://base.vendor.example",
		ApiKey:         "secret-key",
		ChannelSetting: appdto.ChannelSettings{Proxy: proxySrv.URL},
	}})

	resp, err := a.doFetchDescriptor(t.Context(), "http://base.vendor.example", "secret-key", proxySrv.URL, requestDescriptor{
		Method:  http.MethodGet,
		URL:     "http://93.184.216.34/tasks/123",
		Headers: map[string]string{"Authorization": "Bearer secret-key"},
	})
	require.NoError(t, err, "redirect from allowedHosts to public CDN with stripped credentials must succeed")
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "Bearer secret-key", apiSawAuth.Load())
	assert.Equal(t, "", cdnSawAuth.Load(), "credentials must be stripped when redirecting outside allowedHosts")
}
