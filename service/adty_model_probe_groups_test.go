package service

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func enableProbeFixture(t *testing.T) (string, *model.Channel) {
	t.Helper()
	if os.Getenv("ADTY_TEST_PG_DSN") != "" {
		t.Cleanup(model.InitColumnNames)
		db := openIsolatedServicePG18DB(t)
		model.InitColumnNames()
		require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}, &model.Channel{}, &model.Ability{}))
	} else {
		setupB2ServiceTestDB(t, &model.Option{}, &model.AdtyGroup{}, &model.Channel{}, &model.Ability{})
	}
	db := model.DB
	for _, id := range []string{"text", "image"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
	}
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Group: "text,image", Key: "local", Models: "test-model,test-image", Status: common.ChannelStatusEnabled, ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0)}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.uptime_kuma_groups", Value: `[{"groupId":"text","monitorMode":"active","probeModel":"test-model"},{"groupId":"image","monitorMode":"active","probeModel":"test-image"}]`}).Error)
	snapshot, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	return snapshot.ProbeConfigVersion(), ch
}

func dispatchAdtyModelProbeCtx(ctx context.Context, target probeTarget, channel *model.Channel, upstreamModel, protocol, endpoint, key string, timeout time.Duration) (int, float64, string, error) {
	snapshot, err := model.ReadMonitorOptions(model.DB)
	if err != nil {
		return probeSkipped, 0, "", err
	}
	route, _ := snapshot.ProbeRoute(target.groupID)
	target.revision = route.Revision
	probe, err := prepareAdtyModelProbe(target, channel, upstreamModel, protocol, endpoint, key, timeout)
	if err != nil {
		return probeSkipped, 0, "", err
	}
	return probe.dispatch(ctx)
}

func TestLightweightProbesUseStaticChannelAuthenticationAndProxy(t *testing.T) {
	version, baseChannel := enableProbeFixture(t)
	getAdtyStrictNoRedirectSSRFClient(time.Second)
	old := adtyStrictSSRFClient
	t.Cleanup(func() { adtyStrictSSRFClient = old })
	type observed struct {
		proxy                   bool
		key, clientOnly, marker string
	}
	var requests []observed
	var requestsMu sync.Mutex
	handler := func(viaProxy bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			requestsMu.Lock()
			requests = append(requests, observed{viaProxy, r.Header.Get("X-Api-Key"), r.Header.Get("X-Client-Only"), r.Header.Get(AdtyGroupProbeHeader)})
			requestsMu.Unlock()
			if r.URL.Path == "/redirect/chat/completions" {
				w.Header().Set("Location", "http://127.0.0.1/private")
				w.WriteHeader(302)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("X-Api-Key") != "prefix channel-secret" {
				w.WriteHeader(401)
				return
			}
			if r.URL.Path == "/v1/images/generations" {
				io.WriteString(w, `{"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4//8/AAX+Av4N70a4AAAAAElFTkSuQmCC"}]}`)
			} else {
				io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
			}
		}
	}
	upstream := httptest.NewServer(handler(false))
	t.Cleanup(upstream.Close)
	proxy := httptest.NewServer(handler(true))
	t.Cleanup(proxy.Close)
	dial := (&net.Dialer{}).DialContext
	rt := &ssrfProtectedRoundTripper{
		resolver: &stubSSRFResolver{fn: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("9.9.9.9")}}, nil
		}},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address == proxy.Listener.Addr().String() {
				return dial(ctx, network, address)
			}
			return dial(ctx, network, upstream.Listener.Addr().String())
		},
		getProtection:    adtyAlwaysOnSSRFProtection,
		proxy:            func(*http.Request) (*url.URL, error) { return nil, nil },
		forceVerifiedTLS: true, transports: make(map[string]*http.Transport),
	}
	t.Cleanup(rt.CloseIdleConnections)
	adtyStrictSSRFClient = &http.Client{Transport: rt, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, image := range []bool{false, true} {
		for _, useProxy := range []bool{false, true} {
			t.Run(fmt.Sprintf("image=%t/proxy=%t", image, useProxy), func(t *testing.T) {
				channel := *baseChannel
				channel.HeaderOverride = common.GetPointer(`{"X-Api-Key":"prefix {api_key}","X-Client-Only":"{client_header:X-Secret}","X-Adty-Probe-Identity":"override","*":"true"}`)
				if useProxy {
					channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL})
				}
				require.NoError(t, model.DB.Model(&channel).Select("HeaderOverride", "Setting").Updates(&channel).Error)
				snapshot, err := model.ReadMonitorOptions(model.DB)
				require.NoError(t, err)
				version = snapshot.ProbeConfigVersion()
				var status int
				var message string
				if image {
					status, _, message, err = dispatchAdtyModelProbeCtx(t.Context(), probeTarget{version: version, groupID: "image", modelName: "test-image", isImage: true}, &channel, "test-image", "openai", "http://probe.example/v1/chat/completions", "channel-secret", time.Second)
				} else {
					status, _, message, err = dispatchAdtyModelProbeCtx(t.Context(), probeTarget{version: version, groupID: "text", modelName: "test-model"}, &channel, "test-model", "openai", "http://probe.example/v1/chat/completions", "channel-secret", time.Second)
				}
				require.NoError(t, err)
				require.Equal(t, model.AdtyModelProbeStatusUp, status, message)
				require.NotEmpty(t, requests)
				got := requests[len(requests)-1]
				require.Equal(t, useProxy, got.proxy)
				require.Equal(t, "prefix channel-secret", got.key)
				require.Empty(t, got.clientOnly)
				require.Equal(t, AdtyGroupProbeIdentity, got.marker)
				requestsMu.Lock()
				before := len(requests)
				requestsMu.Unlock()
				status, _, _, err = dispatchAdtyModelProbeCtx(t.Context(), probeTarget{version: version, groupID: "text", modelName: "test-model"}, &channel, "test-model", "openai", "http://127.0.0.1/v1/chat/completions", "channel-secret", time.Second)
				require.NoError(t, err)
				require.Equal(t, model.AdtyModelProbeStatusDown, status)
				requestsMu.Lock()
				after := len(requests)
				requestsMu.Unlock()
				require.Equal(t, before, after, "the proxy must not receive a private target request")
				status, _, _, err = dispatchAdtyModelProbeCtx(t.Context(), probeTarget{version: version, groupID: "text", modelName: "test-model"}, &channel, "test-model", "openai", "http://probe.example/redirect/chat/completions", "channel-secret", time.Second)
				require.NoError(t, err)
				require.Equal(t, model.AdtyModelProbeStatusDown, status)
				requestsMu.Lock()
				after = len(requests)
				requestsMu.Unlock()
				require.Equal(t, before+1, after, "redirect must never reach a second target")
			})
		}
	}
}

func TestLightweightProbeProxyRejectsUntrustedTLS(t *testing.T) {
	version, baseChannel := enableProbeFixture(t)
	getAdtyStrictNoRedirectSSRFClient(time.Second)
	old := adtyStrictSSRFClient
	t.Cleanup(func() { adtyStrictSSRFClient = old })
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unverified TLS reached HTTP handler") }))
	t.Cleanup(upstream.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			w.WriteHeader(400)
			return
		}
		remote, err := net.Dial("tcp", upstream.Listener.Addr().String())
		if err != nil {
			return
		}
		defer remote.Close()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { io.Copy(remote, conn); remote.Close() }()
		io.Copy(conn, remote)
	}))
	t.Cleanup(proxy.Close)
	rt := &ssrfProtectedRoundTripper{
		resolver: &stubSSRFResolver{fn: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("9.9.9.9")}}, nil
		}},
		dialContext: (&net.Dialer{}).DialContext, getProtection: adtyAlwaysOnSSRFProtection,
		transports: make(map[string]*http.Transport),
	}
	t.Cleanup(rt.CloseIdleConnections)
	adtyStrictSSRFClient = &http.Client{Transport: rt, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	channel := *baseChannel
	channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL, TLSInsecureSkipVerify: true})
	require.NoError(t, model.DB.Model(&channel).Update("setting", channel.Setting).Error)
	snapshot, err := model.ReadMonitorOptions(model.DB)
	require.NoError(t, err)
	version = snapshot.ProbeConfigVersion()
	status, _, _, err := dispatchAdtyModelProbeCtx(t.Context(), probeTarget{version: version, groupID: "text", modelName: "test-model"}, &channel, "test-model", "openai", "https://probe.example/v1/chat/completions", "synthetic-secret", time.Second)
	require.NoError(t, err)
	require.Equal(t, model.AdtyModelProbeStatusDown, status, "channel TLS bypass must never weaken probe TLS verification")
}

func TestRemovedGroupModelSkipsManualAndScheduledProbes(t *testing.T) {
	_, ch := enableProbeFixture(t)
	snapshot, err := model.ReadMonitorOptions(model.DB)
	require.NoError(t, err)
	version := snapshot.Version
	require.NoError(t, model.DB.Model(ch).Update("group", "other").Error)
	req := AdtyModelProbeRequest{ExpectedVersion: version, GroupID: "text", Model: "test-model"}
	result, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	assert.Zero(t, result.Probed)
	result, err = runAdtyModelProbes(t.Context(), nil)
	require.NoError(t, err)
	assert.Zero(t, result.Probed)
	rows, err := model.ListAdtyModelProbesSince(0)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestPaidProbeSendsOnceAndRequiresOutput(t *testing.T) {
	version, channel := enableProbeFixture(t)
	getAdtyStrictNoRedirectSSRFClient(time.Second)
	saved := adtyStrictSSRFClient
	t.Cleanup(func() { adtyStrictSSRFClient = saved })
	for _, tc := range []struct {
		model string
		image bool
		path  string
		code  int
		body  string
		want  int
	}{
		{"nano-banana", true, "/v1/chat/completions", 400, `{"error":{"type":"invalid_request_error"}}`, 0},
		{"nano-banana", true, "/v1/chat/completions", 200, `{"choices":[{"message":{"content":"text only"}}]}`, 0},
		{"nano-banana", true, "/v1/chat/completions", 200, `{"choices":[{"message":{"images":[{"url":"https://example.org/image"}]}}]}`, 1},
		{"gpt-image-1", true, "/v1/images/generations", 200, `{"data":[]}`, 0},
		{"gpt-image-1", true, "/v1/images/generations", 200, `{"data":["pending"]}`, 0},
		{"gpt-image-1", true, "/v1/images/generations", 200, `{"error":{"code":"failed"},"data":[{"url":"https://example.org/image"}]}`, 0},
		{"nano-banana", true, "/v1/chat/completions", 200, `{"choices":[{"message":{"content":["only text"]}}]}`, 0},
		{"text-embedding-3", false, "/v1/embeddings", 200, `{"data":[{"embedding":[null]}]}`, 0},
		{"chat", false, "/v1/chat/completions", 400, `{"error":{"message":"unsupported max_tokens, use max_completion_tokens"}}`, 0},
		{"sora", false, "/v1/chat/completions", 400, `{"error":{"type":"invalid_request_error"}}`, 0},
		{"chat", false, "/v1/chat/completions", 200, `{"error":{"message":"overloaded"}}`, 0},
		{"chat", false, "/v1/chat/completions", 200, `{}`, 0},
		{"chat", false, "/v1/chat/completions", 200, `{"choices":[{"message":{"refusal":"declined","content":"declined"},"finish_reason":"stop"}]}`, 0},
		{"gpt-image-1", true, "/v1/images/generations", 200, `{"status":"pending","data":[{"url":"https://example.org/task/42"}]}`, 0},
		{"gpt-image-1", true, "/v1/images/generations", 200, `{"data":[{"b64_json":"iVBORw0KGgo="}]}`, 0},
		{"text-embedding-3", false, "/v1/embeddings", 200, `{"data":[{"embedding":[0.2,0.3]}]}`, 1},
	} {
		target := probeTarget{version: version, groupID: "text", modelName: "test-model"}
		if tc.image {
			target = probeTarget{version: version, groupID: "image", modelName: "test-image", isImage: true}
		}
		var calls atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls.Add(1)
			assert.Equal(t, tc.path, req.URL.Path)
			w.WriteHeader(tc.code)
			_, _ = io.WriteString(w, tc.body)
		}))
		adtyStrictSSRFClient = server.Client()
		run := func() int {
			status, _, _, err := dispatchAdtyModelProbeCtx(t.Context(), target, channel, tc.model, "openai", server.URL+"/v1/chat/completions", "", time.Second)
			if status == probeSkipped {
				require.ErrorIs(t, err, model.ErrMonitorConflict)
			} else {
				require.NoError(t, err)
			}
			return status
		}
		require.Equal(t, tc.want, run(), tc.model)
		require.NoError(t, model.DB.Model(&model.Option{}).Where("key = ?", "console_setting.active_probe_enabled").Update("value", "false").Error)
		require.Equal(t, probeSkipped, run())
		require.NoError(t, model.DB.Model(&model.Option{}).Where("key = ?", "console_setting.active_probe_enabled").Update("value", "true").Error)
		server.Close()
		require.Equal(t, int32(1), calls.Load(), tc.model)
	}
}

func TestPaidProbeProtocolOutput(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4//8/AAX+Av4N70a4AAAAAElFTkSuQmCC"
	for _, tc := range []struct {
		mime, finish string
		want         bool
	}{{"image/png", "STOP", true}, {"audio/wav", "STOP", false}, {"image/png", "SAFETY", false}} {
		body := fmt.Sprintf(`{"candidates":[{"finishReason":%q,"content":{"parts":[{"inlineData":{"mimeType":%q,"data":%q}}]}}]}`, tc.finish, tc.mime, png)
		assert.Equal(t, tc.want, verifyAdtyImageResponsePayload("gemini-native", []byte(body)))
	}
	assert.False(t, validModelProbeResult("gemini", true, []byte(`{"embedding":{"values":[1,null]}}`)))
	assert.True(t, validModelProbeResult("gemini", true, []byte(`{"embedding":{"values":[1,0]}}`)))
	assert.False(t, validModelProbeResult("gemini", false, []byte(`{"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"}]},"finishReason":"MAX_TOKENS"}]}`)))
	_, url, _ := deriveAdtyModelProbeTarget(&model.Channel{Type: constant.ChannelTypeVolcEngine}, "bot-test", "openai", "https://example.org/api/v3/chat/completions")
	assert.Equal(t, "https://example.org/api/v3/bots/chat/completions", url)
	_, url, _ = deriveAdtyModelProbeTarget(&model.Channel{Type: constant.ChannelTypeGemini}, "gemini-1.0-pro", "gemini", "https://example.org/v1/chat/completions")
	assert.Equal(t, "https://example.org/v1/models/gemini-1.0-pro:generateContent", url)
	_, err := model.AdtyProbeUpstreamModel(&model.Channel{ModelMapping: common.GetPointer(`{"a":"b","b":"a"}`)}, "a")
	require.Error(t, err)
}

func useLocalProbeUpstream(t *testing.T, server *httptest.Server) {
	t.Helper()
	local := server.Client().Transport.(*http.Transport).Clone()
	local.TLSClientConfig.ServerName = "example.com"
	local.Proxy = nil
	local.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	getAdtyStrictNoRedirectSSRFClient(time.Second)
	old := adtyStrictSSRFClient
	t.Cleanup(func() { adtyStrictSSRFClient = old; local.CloseIdleConnections() })
	adtyStrictSSRFClient = &http.Client{Transport: local}
}

func TestPaidProbeAliasAndBatchPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AdtyGroup{}))
	image := model.Channel{Group: "art", Models: "canvas", Key: "local", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0),
		BaseURL: common.GetPointer("https://9.9.9.9/tenant"), ModelMapping: common.GetPointer(`{"canvas":"alias","alias":"nano-banana"}`)}
	custom := model.Channel{Group: "custom", Models: "chat", Key: "local", Type: constant.ChannelTypeCustom, Status: common.ChannelStatusEnabled,
		ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0),
		BaseURL: common.GetPointer("https://9.9.9.9/custom/{model}/invoke"), ModelMapping: common.GetPointer(`{"chat":"org/model"}`)}
	for _, ch := range []*model.Channel{&image, &custom} {
		ResetAdtyModelProbeGroup(ch.Group)
		t.Cleanup(func() { ResetAdtyModelProbeGroup(ch.Group) })
		require.NoError(t, db.Create(&model.AdtyGroup{ID: ch.Group, Names: model.AdtyLangText{"en": ch.Group}, Descs: model.AdtyLangText{}}).Error)
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: ch.Id, Model: ch.Models, Group: ch.Group, Enabled: true}).Error)
	}
	const groups = `[{"groupId":"art","monitorMode":"active","probeType":"auto","probeModel":"canvas"},{"groupId":"custom","monitorMode":"active","probeModel":"chat"}]`
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.uptime_kuma_groups", Value: groups}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "console_setting.active_probe_enabled", Value: "true"}).Error)
	snap, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload map[string]any
		assert.NoError(t, common.DecodeJson(r.Body, &payload))
		switch r.URL.EscapedPath() {
		case "/tenant/v1/chat/completions":
			assert.Equal(t, "nano-banana", payload["model"])
			assert.Contains(t, fmt.Sprint(payload["messages"]), "image")
			assert.NotContains(t, payload, "max_tokens")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"images":[{"url":"https://example.org/image"}]}}]}`)
		case "/custom/org%2Fmodel/invoke":
			assert.Equal(t, "org/model", payload["model"])
			assert.NoError(t, db.Model(&model.Channel{}).Where("id = ?", custom.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
		default:
			t.Errorf("unexpected route %s", r.URL.EscapedPath())
		}
	}))
	defer server.Close()
	useLocalProbeUpstream(t, server)
	request := AdtyModelProbeRequest{ExpectedVersion: snap.Version, All: true, IdempotencyKey: "batch", OperatorID: 1}
	for i, change := range []map[string]any{
		{"status": common.ChannelStatusManuallyDisabled},
		{"status": common.ChannelStatusEnabled, "header_override": `{"X Bad":"invalid name"}`},
		{"header_override": nil, "setting": `{"proxy":"invalid"}`},
	} {
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", custom.Id).Updates(change).Error)
		updated, e := model.ReadMonitorOptions(db)
		require.NoError(t, e)
		require.NotEqual(t, snap.Version, updated.Version)
		rejected := request
		rejected.ExpectedVersion = updated.Version
		rejected.IdempotencyKey = fmt.Sprintf("preflight-%d", i)
		_, err = RunAdtyModelProbesOnce(t.Context(), rejected)
		require.ErrorIs(t, err, model.ErrMonitorConflict)
		require.Zero(t, calls.Load(), "preflight: %v", change)
	}
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", custom.Id).Update("setting", nil).Error)
	summary, err := RunAdtyModelProbesOnce(t.Context(), request)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.True(t, summary.Partial)
	require.Equal(t, 1, summary.Up)
	require.Equal(t, []AdtyModelProbeResult{
		{GroupID: "art", Model: "canvas", Sent: true, Status: "up"},
		{GroupID: "custom", Model: "chat", Sent: true, Status: "unconfirmed"},
	}, summary.Results)
	replay, err := RunAdtyModelProbesOnce(t.Context(), request)
	require.NoError(t, err)
	require.Equal(t, summary, replay)
	rows, err := model.ListAdtyModelProbesSince(0)
	require.NoError(t, err)
	require.Len(t, rows, 1, "late success on a disabled route must not be published")
	assert.Equal(t, "canvas", rows[0].ModelName)
	assert.Equal(t, "image", rows[0].ProbeType)
	// A cold scheduler after 20 minutes is due for text (10m) but not images (60m).
	ResetAdtyModelProbeGroup("art")
	var times map[string]int64
	const store = model.AdtyStoreOptionPrefix + "model_probe_dispatch"
	_, err = model.ReadOptionStoreJSON(db, store, &times)
	require.NoError(t, err)
	for key := range times {
		times[key] -= (20 * time.Minute).Milliseconds()
	}
	require.NoError(t, model.WriteOptionStoreJSON(db, store, times))
	_, err = runAdtyModelProbes(t.Context(), nil)
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	for field, value := range map[string]string{"header_override": `{"X-Route":"new"}`, "setting": `{"proxy":"http://127.0.0.1:8080"}`} {
		route, _ := snap.ProbeRoute("art")
		probe, err := prepareAdtyModelProbe(probeTarget{version: snap.ProbeConfigVersion(), revision: route.Revision, groupID: "art", modelName: "canvas", isImage: true}, &image, "nano-banana", "openai", "https://9.9.9.9/tenant/v1/chat/completions", image.Key, time.Second)
		require.NoError(t, err)
		query := db.Model(&model.Channel{}).Where("id = ?", image.Id)
		require.NoError(t, query.Update(field, value).Error)
		status, _, _, err := probe.dispatch(t.Context())
		require.ErrorIs(t, err, model.ErrMonitorConflict)
		assert.Equal(t, probeSkipped, status)
		assert.Equal(t, int32(2), calls.Load())
		require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", image.Id).Update(field, nil).Error)
	}
}

func TestPaidProbeDurableAdmissionPG18(t *testing.T) {
	t.Cleanup(model.InitColumnNames)
	db := openIsolatedServicePG18DB(t)
	model.InitColumnNames()
	var pg int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&pg).Error)
	require.Less(t, pg, 190000)
	t.Logf("PostgreSQL server_version_num=%d", pg)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AdtyGroup{}))
	const group = "paid-probe"
	ResetAdtyModelProbeGroup(group)
	t.Cleanup(func() { ResetAdtyModelProbeGroup(group) })
	name := strings.Repeat("a", 129)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: group, Names: model.AdtyLangText{"en": "Probe"}, Descs: model.AdtyLangText{}}).Error)
	ch := model.Channel{Group: group, Models: name, Key: "first\nsecond", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: common.GetPointer(1.0), BaseURL: common.GetPointer("https://9.9.9.9"), ModelMapping: common.GetPointer(fmt.Sprintf(`{%q:"alias","alias":"o3"}`, name)), ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling, MultiKeySize: 2}}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: ch.Id, Model: name, Group: group, Enabled: true}).Error)
	const paid = "console_setting.active_probe_enabled"
	const groups = "console_setting.uptime_kuma_groups"
	raw := fmt.Sprintf(`[{"groupId":%q,"monitorMode":"active","probeType":"text","probeModel":%q}]`, group, name)
	require.NoError(t, db.Create(&model.Option{Key: groups, Value: raw}).Error)
	require.NoError(t, db.Create(&model.Option{Key: paid, Value: "true"}).Error)
	snapshot, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	req := AdtyModelProbeRequest{ExpectedVersion: snapshot.Version, GroupID: group, Model: name}
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		assert.NoError(t, common.DecodeJson(r.Body, &payload))
		if r.URL.Path == "/v1/images/generations" {
			assert.Equal(t, float64(1), payload["n"])
			calls.Add(1)
			_, _ = io.WriteString(w, `{"data":[{"url":"https://example.org/img"}]}`)
			return
		}
		assert.Equal(t, "o3", payload["model"])
		assert.Equal(t, float64(1), payload["max_completion_tokens"])
		assert.NotContains(t, payload, "max_tokens")
		if calls.Add(1) == 1 {
			cancel()
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"hi"}}]}`)
	}))
	defer server.Close()
	useLocalProbeUpstream(t, server)
	req.IdempotencyKey = "interrupted"
	result, err := RunAdtyModelProbesOnce(ctx, req)
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, result.Probed)
	require.True(t, result.Partial)
	require.Equal(t, []AdtyModelProbeResult{{GroupID: group, Model: name, Sent: true, Status: "unconfirmed"}}, result.Results)
	replay, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, result, replay)
	req.IdempotencyKey = ""
	require.Equal(t, int32(1), calls.Load())
	ResetAdtyModelProbeGroup(group)
	result, err = runAdtyModelProbes(t.Context(), nil)
	require.NoError(t, err)
	require.Zero(t, result.Probed)
	assert.Equal(t, int32(1), calls.Load())
	result, err = RunAdtyModelProbesOnce(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, 1, result.Up)
	rows, err := model.ListAdtyModelProbesSince(0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, name, rows[0].ModelName)
	assert.Equal(t, "text", rows[0].ProbeType)
	require.NoError(t, model.DeleteAdtyModelProbesByGroup(group))
	ResetAdtyModelProbeGroup(group)
	result, err = runAdtyModelProbes(t.Context(), nil)
	require.NoError(t, err)
	require.Zero(t, result.Probed)
	// Two cold schedulers race for a newly selected probe type, sharing only SQL.
	imageGroups := strings.Replace(raw, `"text"`, `"image"`, 1)
	require.NoError(t, db.Model(&model.Option{}).Where("key = ?", groups).Update("value", imageGroups).Error)
	imageSnap, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	target := probeTarget{groupID: group, modelName: name, version: imageSnap.ProbeConfigVersion(), isImage: true, scheduled: true}
	ready := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			<-ready
			status, _, _, err := dispatchAdtyModelProbeCtx(t.Context(), target, &ch, "gpt-image-1", "openai", "https://9.9.9.9/v1/chat/completions", "first", 5*time.Second)
			assert.NoError(t, err)
			assert.Contains(t, []int{probeSkipped, model.AdtyModelProbeStatusUp}, status)
		})
	}
	close(ready)
	wg.Wait()
	require.Equal(t, int32(3), calls.Load())
	require.NoError(t, db.Model(&model.Option{}).Where("key = ?", paid).Update("value", "false").Error)
	target.scheduled = false
	_, _, _, err = dispatchAdtyModelProbeCtx(t.Context(), target, &ch, "gpt-image-1", "openai", "https://9.9.9.9/v1/chat/completions", "first", 5*time.Second)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	_, err = RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	ResetAdtyModelProbeGroup(group)
	runScheduledAdtyModelProbes(t.Context())
	assert.Equal(t, int32(3), calls.Load())
}

func TestPaidProbeRevisionAndRecoveryPG18(t *testing.T) {
	if os.Getenv("ADTY_TEST_PG_DSN") == "" {
		t.Skip("ADTY_TEST_PG_DSN not set")
	}
	_, ch := enableProbeFixture(t)
	db := model.DB
	require.NoError(t, db.Model(ch).Update("base_url", "https://9.9.9.9").Error)
	for _, id := range []string{"text", "image"} {
		ResetAdtyModelProbeGroup(id)
		t.Cleanup(func() { ResetAdtyModelProbeGroup(id) })
	}
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := calls.Add(1)
		if i == 2 {
			for _, status := range []int{common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled} {
				assert.NoError(t, db.Model(&model.Channel{}).Where("id = ?", ch.Id).Update("status", status).Error)
			}
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	t.Cleanup(server.Close)
	useLocalProbeUpstream(t, server)
	snapshot := func() model.MonitorOptions {
		t.Helper()
		s, err := model.ReadMonitorOptions(db)
		require.NoError(t, err)
		return s
	}
	req := AdtyModelProbeRequest{ExpectedVersion: snapshot().Version, OperatorID: 1, IdempotencyKey: "original", Model: "test-model", GroupID: "text"}
	require.NoError(t, db.Model(ch).Update("used_quota", 123).Error)
	require.Equal(t, req.ExpectedVersion, snapshot().Version)
	require.NoError(t, db.Model(ch).Update("model_mapping", `{"test-model":"gpt-image-1"}`).Error)
	_, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.NoError(t, db.Model(ch).Update("model_mapping", nil).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", ch.Id).Update("enabled", false).Error)
	runScheduledAdtyModelProbes(t.Context())
	require.Zero(t, calls.Load())
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", ch.Id).Update("enabled", true).Error)
	require.NotEqual(t, req.ExpectedVersion, snapshot().Version)
	require.NoError(t, db.Exec(`INSERT INTO options(key,value) VALUES ('console_setting.image_probe_interval_minutes','0')`).Error)
	all := AdtyModelProbeRequest{All: true, ExpectedVersion: snapshot().Version, OperatorID: 1, IdempotencyKey: "batch"}
	_, err = RunAdtyModelProbesOnce(t.Context(), all)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	req.ExpectedVersion, req.IdempotencyKey = all.ExpectedVersion, all.IdempotencyKey
	_, err = RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.Zero(t, calls.Load())
	require.NoError(t, db.Exec(`DELETE FROM options WHERE key='console_setting.image_probe_interval_minutes'`).Error)
	req.ExpectedVersion, req.IdempotencyKey = snapshot().Version, "completed"
	require.NoError(t, db.Exec(`ALTER TABLE options ADD CONSTRAINT fail_receipt CHECK (key NOT LIKE 'adty_store.model_probe_confirmations.%' OR value NOT LIKE '%"probed":1%')`).Error)
	result, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, 1, result.Up)
	require.NoError(t, db.Exec(`ALTER TABLE options DROP CONSTRAINT fail_receipt`).Error)
	replay, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, result, replay)
	require.Equal(t, int32(1), calls.Load())
	req.IdempotencyKey = "in-flight"
	interrupted, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.True(t, interrupted.Partial)
	require.Zero(t, interrupted.Probed)
	rows, err := model.ListAdtyModelProbesSince(0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, model.WriteOptionStoreRaw(db, model.AdtyStoreOptionPrefix+"model_probe_dispatch", " "))
	ResetAdtyModelProbeGroup("text")
	runScheduledAdtyModelProbes(t.Context())
	assert.Equal(t, int32(2), calls.Load())
}

func TestPaidProbeDoesNotReplayAfterBodyRead(t *testing.T) {
	_, ch := enableProbeFixture(t)
	require.NoError(t, model.DB.Model(ch).Updates(map[string]any{"base_url": "https://9.9.9.9", "header_override": `{"Idempotency-Key":"fixed"}`}).Error)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NotEmpty(t, body)
		assert.Equal(t, "fixed", r.Header.Get("Idempotency-Key"))
		if calls.Add(1) == 2 {
			assert.NoError(t, model.DB.Model(&model.Option{}).Where("key = ?", "console_setting.active_probe_enabled").Update("value", "false").Error)
			conn, _, err := w.(http.Hijacker).Hijack()
			if assert.NoError(t, err) {
				_ = conn.Close()
			}
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	t.Cleanup(server.Close)
	useLocalProbeUpstream(t, server)
	s, err := model.ReadMonitorOptions(model.DB)
	require.NoError(t, err)
	req := AdtyModelProbeRequest{ExpectedVersion: s.Version, OperatorID: 1, GroupID: "text", Model: "test-model", IdempotencyKey: "a"}
	first, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, 1, first.Up)
	req.IdempotencyKey = "b"
	second, err := RunAdtyModelProbesOnce(t.Context(), req)
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.True(t, second.Partial)
	assert.Equal(t, int32(2), calls.Load())
}

func TestMonitorSourceCadenceRevalidatesAssignmentsPG18(t *testing.T) {
	if os.Getenv("ADTY_TEST_PG_DSN") == "" {
		t.Skip("ADTY_TEST_PG_DSN not set")
	}
	_, ch := enableProbeFixture(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.AuditIntent{}))
	previous := console_setting.GetConsoleSetting()
	common.OptionMapRWMutex.Lock()
	previousOptions := maps.Clone(common.OptionMap)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		common.OptionMap = previousOptions
		*config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting) = *previous
	})
	const key = "console_setting.official_status_sources"
	src := console_setting.OfficialSources("")[0]
	src.Enabled = true
	src.IntervalMinutes = 5
	encode := func() string {
		b, e := common.Marshal([]console_setting.OfficialSource{src})
		require.NoError(t, e)
		return string(b)
	}
	require.NoError(t, db.Create(&model.Option{Key: key, Value: encode()}).Error)
	require.NoError(t, db.Model(ch).Update("models", "gone").Error)
	save := func() error {
		snap, err := model.ReadMonitorOptions(db)
		require.NoError(t, err)
		_, err = model.UpdateMonitorOptions(snap.Version, map[string]string{key: encode()}, func(_, _ model.MonitorOptions) model.AuditLog {
			return model.AuditLog{EventId: common.GetUUID(), CreatedAt: time.Now().Unix(), Category: "manage", Action: "option.update"}
		})
		return err
	}
	src.IntervalMinutes = 6
	require.Error(t, save())
	src.IntervalMinutes = 5
	src.Enabled = false
	require.NoError(t, save())
	src.Enabled = true
	require.Error(t, save())
	snap, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	require.False(t, snap.Sources[0].Enabled)
	assert.Equal(t, 5, snap.Sources[0].IntervalMinutes)
}
