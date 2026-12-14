package service

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/require"
)

func TestLightweightProbesUseStaticChannelAuthenticationAndProxy(t *testing.T) {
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
			io.WriteString(w, `{"data":[{"b64_json":"aW1hZ2U="}]}`)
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
				channel := &model.Channel{HeaderOverride: common.GetPointer(`{"X-Api-Key":"prefix {api_key}","X-Client-Only":"{client_header:X-Secret}","X-Adty-Probe-Identity":"override","*":"true"}`)}
				if useProxy {
					channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL})
				}
				var status int
				var message string
				if image {
					status, _, message = dispatchAdtyImageProbeCtx(t.Context(), channel, "test-image", "openai", "http://probe.example/v1/chat/completions", "channel-secret", time.Second)
				} else {
					status, _, message = dispatchAdtyModelProbeCtx(t.Context(), channel, "test-model", "openai", "http://probe.example/v1/chat/completions", "channel-secret", time.Second)
				}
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
				status, _, _ = dispatchAdtyModelProbeCtx(t.Context(), channel, "test-model", "openai", "http://127.0.0.1/v1/chat/completions", "channel-secret", time.Second)
				require.Equal(t, model.AdtyModelProbeStatusDown, status)
				requestsMu.Lock()
				after := len(requests)
				requestsMu.Unlock()
				require.Equal(t, before, after, "the proxy must not receive a private target request")
				status, _, _ = dispatchAdtyModelProbeCtx(t.Context(), channel, "test-model", "openai", "http://probe.example/redirect/chat/completions", "channel-secret", time.Second)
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
	channel := &model.Channel{}
	channel.SetSetting(dto.ChannelSettings{Proxy: proxy.URL, TLSInsecureSkipVerify: true})
	status, _, _ := dispatchAdtyModelProbeCtx(t.Context(), channel, "test-model", "openai", "https://probe.example/v1/chat/completions", "synthetic-secret", time.Second)
	require.Equal(t, model.AdtyModelProbeStatusDown, status, "channel TLS bypass must never weaken probe TLS verification")
}

func TestRemovedGroupModelSkipsManualAndScheduledProbes(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.AdtyGroup{}, &model.Channel{})
	for _, id := range []string{"current", "other"} {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: id, Names: model.AdtyLangText{"en": id}, Descs: model.AdtyLangText{}}).Error)
	}
	ch := model.Channel{Group: "current", Models: "moved-model", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	settings := console_setting.GetConsoleSetting()
	prev := settings.UptimeKumaGroups
	t.Cleanup(func() { settings.UptimeKumaGroups = prev })
	settings.UptimeKumaGroups = `[{"groupId":"current","models":["moved-model"]}]`
	require.NoError(t, db.Model(&ch).Update("group", "other").Error)
	for _, scheduled := range []bool{false, true} {
		result, err := runAdtyModelProbes(t.Context(), "current", scheduled)
		require.NoError(t, err)
		require.Zero(t, result.Probed)
		rows, err := model.ListAdtyModelProbesSince(0)
		require.NoError(t, err)
		require.Empty(t, rows)
	}
}
