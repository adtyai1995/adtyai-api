package passkey

import (
	"crypto/tls"
	"net/http"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectSchemeTrustsOnlyTLSOrTrustedProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		_ = common.ConfigureTrustedProxies(gin.New(), nil)
	})

	require.NoError(t, common.ConfigureTrustedProxies(gin.New(), nil))

	t.Run("nil_request", func(t *testing.T) {
		assert.Equal(t, "", detectScheme(nil))
	})

	t.Run("untrusted_forwarded_headers_ignored", func(t *testing.T) {
		req := &http.Request{
			RemoteAddr: "203.0.113.10:54321",
			Header: http.Header{
				"X-Forwarded-Proto":    []string{"https"},
				"X-Forwarded-Protocol": []string{"https"},
			},
			URL: &url.URL{Scheme: "https", Host: "example.com"},
		}
		assert.Equal(t, "http", detectScheme(req))
	})

	t.Run("direct_tls_wins_over_forged_header", func(t *testing.T) {
		req := &http.Request{
			RemoteAddr: "203.0.113.10:54321",
			TLS:        &tls.ConnectionState{},
			Header: http.Header{
				"X-Forwarded-Proto": []string{"http"},
			},
		}
		assert.Equal(t, "https", detectScheme(req))
	})

	t.Run("trusted_proxy_honors_single_valid_proto", func(t *testing.T) {
		require.NoError(t, common.ConfigureTrustedProxies(gin.New(), []string{"127.0.0.1/32"}))

		trustedReq := &http.Request{
			RemoteAddr: "127.0.0.1:44444",
			Header: http.Header{
				"X-Forwarded-Proto": []string{"https"},
			},
		}
		assert.Equal(t, "https", detectScheme(trustedReq))

		untrustedPeer := &http.Request{
			RemoteAddr: "198.51.100.2:44444",
			Header: http.Header{
				"X-Forwarded-Proto": []string{"https"},
			},
		}
		assert.Equal(t, "http", detectScheme(untrustedPeer))

		malformedFromProxy := &http.Request{
			RemoteAddr: "127.0.0.1:44444",
			Header: http.Header{
				"X-Forwarded-Proto": []string{"https", "http"},
			},
		}
		assert.Equal(t, "http", detectScheme(malformedFromProxy))

		legacyHeaderIgnored := &http.Request{
			RemoteAddr: "127.0.0.1:44444",
			Header: http.Header{
				"X-Forwarded-Protocol": []string{"https"},
			},
		}
		assert.Equal(t, "http", detectScheme(legacyHeaderIgnored))
	})
}
