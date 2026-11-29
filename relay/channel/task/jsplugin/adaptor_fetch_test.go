package jsplugin

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	appdto "github.com/QuantumNous/new-api/dto"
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
	_, err := pluginOutboundClient(
		"https://api.vendor.example",
		proxySrv.URL,
		"http://127.0.0.1/secret",
		appdto.ChannelSettings{Proxy: proxySrv.URL},
	)
	require.Error(t, err)

	// With public/allowed target, requests to allowedHosts must flow through
	// the configured channel proxy instead of bypassing it.
	applyFetch(true, true, []string{"80", "443"})
	client, err := pluginOutboundClient(
		"https://api.vendor.example",
		"",
		"http://93.184.216.34/asset.json",
		appdto.ChannelSettings{Proxy: proxySrv.URL},
	)
	require.NoError(t, err)
	require.NotNil(t, client)

	resp, err := client.Get("http://93.184.216.34/asset.json")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, proxyHits.Load())
	assert.Equal(t, "93.184.216.34", receivedHost.Load())
}
