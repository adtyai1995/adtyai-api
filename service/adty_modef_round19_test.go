package service

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R19_04_EdgeCertCNAMEBeforeCFAndZoneCacheAndCooldowns(t *testing.T) {
	db := setupR37DomainTest(t, func(rs *adty_setting.ResellerSetting) {
		rs.DomainAutomationEnabled = true
		rs.EdgeMainlandEnabled = true
		rs.EdgeACMEAliasSuffix = "acme.adtyaicf.top"
		rs.CloudflareZoneId = "zone-1234567890abcdef"
	})
	require.NoError(t, db.AutoMigrate(&model.AdtyEdgeCert{}))

	oldCF := AdtyCloudflare
	oldCNAME := adtyEdgeLookupCNAME
	t.Cleanup(func() {
		AdtyCloudflare = oldCF
		adtyEdgeLookupCNAME = oldCNAME
	})

	var zoneHits atomic.Int32
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/zones/zone-1234567890abcdef" {
			zoneHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result":  map[string]any{"id": "zone-1234567890abcdef", "name": "adtyaicf.top"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(cfSrv.Close)

	AdtyCloudflare = &AdtyCloudflareClient{
		BaseURL: cfSrv.URL,
		HTTP:    cfSrv.Client(),
		Token:   func() string { return "cf-token-r19" },
	}

	// 1. Missing CNAME must fail locally with 0 Cloudflare API calls.
	adtyEdgeLookupCNAME = func(context.Context, string) (string, error) {
		return "", &net.DNSError{IsNotFound: true}
	}
	cfg := resellerSetting()
	cert := &model.AdtyEdgeCert{
		CertName:    "www.r19.example.com",
		AliasFQDN:   "d1-abcdef.acme.adtyaicf.top",
		Environment: adtyEdgeACMEEnvironment(cfg),
	}
	_, err := adtyIssueEdgeCert(context.Background(), cfg, cert, cert.Environment)
	require.ErrorIs(t, err, errAdtyEdgeWaitingDNS)
	assert.Zero(t, zoneHits.Load(), "missing CNAME must not call Cloudflare GET /zones/{id}")

	// 2. Repeated verifyHostInZone calls reuse in-memory TTL zone cache (1 CF API call total).
	z1, err := AdtyCloudflare.verifyHostInZone(context.Background(), "zone-1234567890abcdef", "d1-abcdef.acme.adtyaicf.top", false)
	require.NoError(t, err)
	assert.Equal(t, "adtyaicf.top", z1)
	z2, err := AdtyCloudflare.verifyHostInZone(context.Background(), "zone-1234567890abcdef", "d2-abcdef.acme.adtyaicf.top", false)
	require.NoError(t, err)
	assert.Equal(t, "adtyaicf.top", z2)
	assert.Equal(t, int32(1), zoneHits.Load(), "zone lookup should be cached")

	// 3. Remote-backed pending domain (CFHostnameId != "") enforces 15s cooldown.
	site := createR37TestSite(t, db, 1901, "r19site")
	now := time.Now()
	dom := model.AdtySiteDomain{
		SiteId:          site.Id,
		Hostname:        "www.r19cooldown.example.com",
		Role:            model.AdtySiteDomainRoleSite,
		ManagedBy:       "owner",
		DesiredState:    "serve",
		AutomationState: "validating",
		Status:          model.AdtySiteDomainPending,
		CFHostnameId:    "cf-host-19",
		LastCheckedAt:   now.Unix(),
		EdgeACMEAlias:   "d19-abcdef12",
		CreatedAt:       now.Add(-time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&dom).Error)

	_, err = CheckAdtySiteDomainNowWithMode(context.Background(), 1901, dom.Id, "dns")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Please wait a moment")

	// 4. Manual edge_cert check enforces 30s cooldown on recent LastCheckedAt.
	_, err = CheckAdtySiteDomainNowWithMode(context.Background(), 1901, dom.Id, "edge_cert")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Please wait a moment")

	// 5. Even after LastCheckedAt cooldown expires, active ACME rate-limit backoff (NextRunAt) is NOT bypassed.
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", dom.Id).Update("last_checked_at", now.Add(-2*time.Minute).Unix()).Error)
	rateLimitedCert := model.AdtyEdgeCert{
		CertName:    dom.Hostname,
		Kind:        model.AdtyEdgeCertKindCustom,
		DomainId:    dom.Id,
		AliasFQDN:   "d19-abcdef12.acme.adtyaicf.top",
		Environment: adtyEdgeACMEEnvironment(cfg),
		Status:      model.AdtyEdgeCertStatusFailed,
		LastError:   adtyEdgeRateLimitErrorMarker,
		NextRunAt:   now.Add(30 * time.Minute).Unix(),
		Attempts:    1,
	}
	require.NoError(t, db.Create(&rateLimitedCert).Error)

	_, err = CheckAdtySiteDomainNowWithMode(context.Background(), 1901, dom.Id, "edge_cert")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rate-limited")
	assert.Equal(t, int32(1), zoneHits.Load(), "rate-limited cert check must not hit CF/ACME")
}
