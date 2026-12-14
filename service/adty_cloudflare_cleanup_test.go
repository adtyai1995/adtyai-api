package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoveActiveLegacyDomainRevokesBeforeRetryableCleanup(t *testing.T) {
	db := setupEdgeTestEnv(t, nil)

	var (
		mu              sync.Mutex
		deleteAttempts  = map[string]int{}
		failFirstDelete = true
	)
	cfServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected Cloudflare method: %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !strings.Contains(r.URL.Path, "/zones/zone-adtyaicf/custom_hostnames/") {
			t.Errorf("unexpected Cloudflare path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hostnameID := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		mu.Lock()
		deleteAttempts[hostnameID]++
		shouldFail := hostnameID == "cf-shop" && failFirstDelete
		if shouldFail {
			failFirstDelete = false
		}
		mu.Unlock()
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"success":false,"errors":[{"code":1000,"message":"temporary cleanup failure"}]}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true,"result":{}}`)
	}))
	t.Cleanup(cfServer.Close)
	AdtyCloudflare = &AdtyCloudflareClient{BaseURL: cfServer.URL, HTTP: cfServer.Client(), Token: func() string { return "cf-test-token" }}

	site := model.AdtySite{OwnerUserId: 501, Subdomain: "cleanup", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	now := time.Now()
	shop := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "shop.cleanup.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", AutomationState: "", Status: model.AdtySiteDomainActive,
		ProviderZone: "zone-adtyaicf", CFHostnameId: "cf-shop", Generation: 7,
		LeaseToken: "existing-worker", LeaseUntil: now.Add(5 * time.Minute).Unix(),
	}
	api := model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "api.cleanup.example.com", Role: model.AdtySiteDomainRoleBaseURL,
		ManagedBy: "owner", DesiredState: "serve", AutomationState: "", Status: model.AdtySiteDomainActive,
		ProviderZone: "zone-adtyaicf", CFHostnameId: "cf-api", Generation: 3,
	}
	require.NoError(t, db.Create(&shop).Error)
	require.NoError(t, db.Create(&api).Error)
	InvalidateAdtySiteCache()

	require.Equal(t, site.Id, AdtySiteForHost("shop.cleanup.example.com").Id)
	require.True(t, AdtyIsApiOnlyHost(api.Hostname))
	apiLiveCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	apiLiveCtx.Request = httptest.NewRequest(http.MethodGet, "https://"+api.Hostname+"/v1/models", nil)
	apiLiveSite, err := AdtyLiveSiteForRequest(apiLiveCtx, site.Id)
	require.NoError(t, err)
	require.NotNil(t, apiLiveSite)
	require.Zero(t, AdtyRejectSessionAPIStatus(api.Hostname))
	manifest, err := BuildAdtyEdgeManifest(context.Background(), now)
	require.NoError(t, err)
	manifestHosts := make([]string, 0, len(manifest.CustomDomains))
	for _, domain := range manifest.CustomDomains {
		manifestHosts = append(manifestHosts, domain.Hostname)
	}
	require.Contains(t, manifestHosts, shop.Hostname)
	beforeRemovalVersion := manifest.Version

	// A legacy active row is revoked transactionally even while an older lease is held.
	require.NoError(t, removeAdtySiteDomain(context.Background(), &shop))
	var queued model.AdtySiteDomain
	require.NoError(t, db.First(&queued, shop.Id).Error)
	assert.Equal(t, "removed", queued.DesiredState)
	assert.Equal(t, "queued", queued.AutomationState)
	assert.Equal(t, int64(8), queued.Generation)
	assert.Equal(t, "existing-worker", queued.LeaseToken)
	assert.Equal(t, shop.LeaseUntil, queued.LeaseUntil)
	mu.Lock()
	assert.Equal(t, 0, deleteAttempts["cf-shop"], "Cloudflare cleanup must wait for the automation worker")
	mu.Unlock()

	// Repeating the unbind while the old lease is held is idempotent and keeps the new generation.
	require.NoError(t, removeAdtySiteDomain(context.Background(), &shop))
	require.NoError(t, db.First(&queued, shop.Id).Error)
	assert.Equal(t, int64(8), queued.Generation)
	assert.Equal(t, "existing-worker", queued.LeaseToken)

	InvalidateAdtySiteCache()
	routed, err := AdtySiteForHostWithError(shop.Hostname)
	require.NoError(t, err)
	assert.Nil(t, routed)
	liveCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	liveCtx.Request = httptest.NewRequest(http.MethodGet, "https://"+shop.Hostname+"/", nil)
	liveSite, err := AdtyLiveSiteForRequest(liveCtx, site.Id)
	require.NoError(t, err)
	assert.Nil(t, liveSite)
	manifest, err = BuildAdtyEdgeManifest(context.Background(), now.Add(time.Minute))
	require.NoError(t, err)
	assert.NotEqual(t, beforeRemovalVersion, manifest.Version, "the edge manifest version must change as soon as the removal intent commits")
	queuedManifestVersion := manifest.Version
	manifestHosts = manifestHosts[:0]
	for _, domain := range manifest.CustomDomains {
		manifestHosts = append(manifestHosts, domain.Hostname)
	}
	assert.NotContains(t, manifestHosts, shop.Hostname)

	// The first external cleanup fails, but its retry state must never restore routing.
	require.NoError(t, db.Model(&model.AdtySiteDomain{}).Where("id = ?", shop.Id).
		Updates(map[string]any{"lease_until": 0}).Error)
	err = RunAdtyDomainAutomationOnce(context.Background(), now)
	require.Error(t, err)
	var retrying model.AdtySiteDomain
	require.NoError(t, db.First(&retrying, shop.Id).Error)
	assert.Equal(t, "removed", retrying.DesiredState)
	assert.Equal(t, "retry", retrying.AutomationState)
	assert.Equal(t, model.AdtySiteDomainActive, retrying.Status)
	routed, err = AdtySiteForHostWithError(shop.Hostname)
	require.NoError(t, err)
	assert.Nil(t, routed)
	manifest, err = BuildAdtyEdgeManifest(context.Background(), now.Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, queuedManifestVersion, manifest.Version, "failed cleanup must leave the revoked manifest unchanged")
	for _, domain := range manifest.CustomDomains {
		assert.NotEqual(t, shop.Hostname, domain.Hostname)
	}

	// The next scheduled attempt succeeds and finalizes removal.
	require.NoError(t, RunAdtyDomainAutomationOnce(context.Background(), now.Add(2*time.Hour)))
	var removed model.AdtySiteDomain
	require.NoError(t, db.First(&removed, shop.Id).Error)
	assert.Equal(t, model.AdtySiteDomainRemoved, removed.Status)
	assert.Equal(t, "removed", removed.DesiredState)
	assert.Equal(t, "removed", removed.AutomationState)
	assert.Equal(t, "", removed.CFHostnameId)
	mu.Lock()
	assert.Equal(t, 2, deleteAttempts["cf-shop"])
	mu.Unlock()

	// Removing the API binding also drops it from API-only routing immediately.
	require.True(t, AdtyIsApiOnlyHost(api.Hostname))
	require.NoError(t, removeAdtySiteDomain(context.Background(), &api))
	assert.False(t, AdtyIsApiOnlyHost(api.Hostname))
	assert.Equal(t, http.StatusNotFound, AdtyRejectSessionAPIStatus(api.Hostname))
	liveCtx, _ = gin.CreateTestContext(httptest.NewRecorder())
	liveCtx.Request = httptest.NewRequest(http.MethodGet, "https://"+api.Hostname+"/v1/models", nil)
	liveSite, err = AdtyLiveSiteForRequest(liveCtx, site.Id)
	require.NoError(t, err)
	assert.Nil(t, liveSite)
	require.NoError(t, RunAdtyDomainAutomationOnce(context.Background(), now.Add(3*time.Hour)))
}
