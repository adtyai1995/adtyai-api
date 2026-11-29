package service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubSSRFResolver struct {
	lookups atomic.Int32
	fn      func(ctx context.Context, host string) ([]net.IPAddr, error)
}

func (s *stubSSRFResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	s.lookups.Add(1)
	return s.fn(ctx, host)
}

func TestSSRFProtectedRoundTripperSingleDialLookupAndContextHonor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	parsedSrv, err := url.Parse(srv.URL)
	require.NoError(t, err)

	resolver := &stubSSRFResolver{
		fn: func(ctx context.Context, host string) ([]net.IPAddr, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		},
	}

	rt := &ssrfProtectedRoundTripper{
		resolver: resolver,
		dialContext: (&net.Dialer{
			Timeout: 5 * time.Second,
		}).DialContext,
		getProtection: func() (*common.SSRFProtection, bool, error) {
			return &common.SSRFProtection{
				AllowPrivateIp:         true,
				DomainFilterMode:       false,
				IpFilterMode:           false,
				ApplyIPFilterForDomain: true,
			}, true, nil
		},
		proxy:      func(*http.Request) (*url.URL, error) { return nil, nil },
		transports: make(map[string]*http.Transport),
	}
	defer rt.CloseIdleConnections()

	// A canceled request context must short-circuit inside the resolver rather
	// than running an uncancelable background DNS pre-check.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	reqCanceled, err := http.NewRequestWithContext(canceledCtx, http.MethodGet, "http://nonexistent.invalid:"+parsedSrv.Port()+"/", nil)
	require.NoError(t, err)
	_, err = rt.RoundTrip(reqCanceled)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)

	// A normal request performs exactly one DNS resolution via the injected resolver.
	resolver.lookups.Store(0)
	reqOK, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://nonexistent.invalid:"+parsedSrv.Port()+"/", nil)
	require.NoError(t, err)
	resp, err := rt.RoundTrip(reqOK)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.EqualValues(t, 1, resolver.lookups.Load())
}

func TestPinnedSSRFProxyHTTPClientBlocksPrivateProxyAndTarget(t *testing.T) {
	withAdtyFetchSetting(t, true, false, []string{"80", "443", "8080"})

	client, err := newPinnedSSRFProxyHTTPClient("http://127.0.0.1:8080", dto.ChannelSettings{}, true, true)
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://93.184.216.34/", nil)
	require.NoError(t, err)
	_, err = client.Do(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "private IP")
}

func TestCodexClientVersionCacheSingleflightAndNonBlockingCancel(t *testing.T) {
	var hits atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"0.42.0","draft":false,"prerelease":false}`))
	}))
	defer srv.Close()

	var cache codexClientVersionCache
	now := time.Now()

	var wg sync.WaitGroup
	results := make([]string, 3)
	errs := make([]error, 3)

	// Caller 0 and 1 wait for completion; caller 2 cancels early while the HTTP
	// request is in flight and must return promptly without canceling caller 0/1.
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = cache.get(context.Background(), srv.Client(), srv.URL, now)
		}(i)
	}

	<-started
	cancelCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, errs[2] = cache.get(cancelCtx, srv.Client(), srv.URL, now)
	require.ErrorIs(t, errs[2], context.DeadlineExceeded)

	close(release)
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, "0.42.0", results[0])
	assert.Equal(t, "0.42.0", results[1])
	assert.EqualValues(t, 1, hits.Load(), "concurrent callers must coalesce via singleflight")
}

func TestShardedRoundTripperPickShardFastPath(t *testing.T) {
	rt := &shardedRoundTripper{n: 4}
	seen := make([]uint32, 0, 8)
	for range 8 {
		seen = append(seen, rt.pickShard("https://api.example.com"))
	}
	assert.Equal(t, []uint32{0, 1, 2, 3, 0, 1, 2, 3}, seen)
}

func TestGetImageFromUrlWithContextHonorsCancellation(t *testing.T) {
	withAdtyFetchSetting(t, false, true, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := GetImageFromUrlWithContext(ctx, "http://127.0.0.1:1/test.png")
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}
