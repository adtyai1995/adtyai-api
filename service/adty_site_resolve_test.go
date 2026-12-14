package service

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdtySiteSnapshotInvalidationDuringLoad(t *testing.T) {
	for _, mode := range []string{"local", "redis", "redis_with_reader"} {
		t.Run(mode, func(t *testing.T) {
			db := setupAdtyServiceTestDB(t, &model.AdtySite{}, &model.AdtySiteDomain{})
			site := model.AdtySite{
				Subdomain: "chat", RootDomain: "example.org", Status: model.AdtySiteStatusActive,
				Brand: `{"chat_provider":"tawk"}`,
			}
			require.NoError(t, db.Create(&site).Error)
			invalidate := InvalidateAdtySiteCache
			if mode != "local" {
				server, _ := withTestMiniredis(t)
				require.NoError(t, server.Set(adtySiteCacheVersionRedisKey, "first"))
				invalidate = func() {
					require.NoError(t, server.Set(adtySiteCacheVersionRedisKey, "second"))
				}
			}

			// Hold the pre-save rows after the SELECT has released its connection.
			loaded, resume := make(chan struct{}), make(chan struct{})
			var held atomic.Bool
			const callback = "test:hold_site_snapshot"
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(query *gorm.DB) {
				if _, ok := query.Statement.Dest.(*[]model.AdtySite); ok && held.CompareAndSwap(false, true) {
					close(loaded)
					<-resume
				}
			}))
			t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
			// Read the snapshot itself: request-time brand checks must not mask
			// a stale load incorrectly published to the metadata cache.
			lookup := func() *model.AdtySite { return AdtySiteById(site.Id) }
			var readers sync.WaitGroup
			release := sync.OnceFunc(func() { close(resume) })
			defer readers.Wait()
			defer release()
			result := make(chan *model.AdtySite, 1)
			readers.Go(func() { result <- lookup() })
			select {
			case <-loaded:
			case <-time.After(5 * time.Second):
				t.Fatal("site lookup did not reach the snapshot read")
			}
			const updated = `{"chat_provider":"off"}`
			require.NoError(t, db.Model(&site).Update("brand", updated).Error)
			invalidate()
			if mode != "redis" {
				// A post-save reader must not join the blocked, invalidated load.
				fresh := make(chan *model.AdtySite, 1)
				readers.Go(func() { fresh <- lookup() })
				select {
				case current := <-fresh:
					if assert.NotNil(t, current) {
						assert.Equal(t, updated, current.Brand)
					}
				case <-time.After(5 * time.Second):
					t.Error("post-save lookup waited for the invalidated snapshot")
				}
			}
			release()
			first := <-result
			require.NotNil(t, first)
			assert.Equal(t, updated, first.Brand)
			cached := lookup()
			require.NotNil(t, cached)
			assert.Equal(t, updated, cached.Brand)
		})
	}
}

func TestAdtyLegacyHostsYieldToPlatformBindings(t *testing.T) {
	checkAdtyLegacyHosts(t, setupAdtyServiceTestDB(t, &model.AdtySite{}, &model.AdtySiteDomain{}))
}

func TestAdtyLegacyHostsYieldToPlatformBindingsPG18(t *testing.T) {
	checkAdtyLegacyHosts(t, openIsolatedServicePG18DB(t))
}

func checkAdtyLegacyHosts(t *testing.T, db *gorm.DB) {
	t.Helper()
	InvalidateAdtySiteCache()
	site := model.AdtySite{Id: 7, Subdomain: "shop", RootDomain: "shops.test", Status: model.AdtySiteStatusActive}
	other := model.AdtySite{Id: 8, Subdomain: "other", RootDomain: "shops.test", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&other).Error)
	// The default label is already taken by another tenant's API binding.
	claim := model.AdtySiteDomain{SiteId: other.Id, Hostname: "api-s7.shops.test",
		Role: model.AdtySiteDomainRoleBaseURL, Status: model.AdtySiteDomainActive}
	require.NoError(t, db.Create(&claim).Error)
	live := func(host string) *model.AdtySite {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+"/api/adty/site", nil)
		current, err := AdtyLiveSiteForRequest(c, site.Id)
		require.NoError(t, err)
		return current
	}
	const web, api = "shop.shops.test", "api-s7-1.shops.test"
	for _, host := range []string{web, api} {
		require.NotNil(t, AdtySiteForHost(host), host)
		require.NotNil(t, live(host), host)
	}
	assert.Nil(t, live(claim.Hostname))
	assert.Nil(t, live("api-s7-2.shops.test"))
	owner := AdtySiteForHost(claim.Hostname)
	require.NotNil(t, owner)
	require.Equal(t, other.Id, owner.Id)

	// A second node commits removal without invalidating this node. The
	// name remains reserved during cleanup, after cleanup and on rebind.
	for _, state := range []struct{ status, desired string }{
		{model.AdtySiteDomainActive, "removed"},
		{model.AdtySiteDomainRemoved, "removed"},
		{model.AdtySiteDomainPending, "serve"},
	} {
		require.NoError(t, db.Model(&claim).Updates(map[string]any{"status": state.status, "desired_state": state.desired}).Error)
		assert.Nil(t, AdtySiteForHost(claim.Hostname))
		assert.Nil(t, live(claim.Hostname))
		require.NotNil(t, live(api))
		assert.Equal(t, adtyScheme()+"://"+api, AdtySiteAPIBaseURL(&site))
		InvalidateAdtySiteCache()
		assert.False(t, AdtyIsApiOnlyHost(claim.Hostname))
		assert.True(t, AdtyIsApiOnlyHost(api))
		for host, want := range map[string]bool{claim.Hostname: false, api: true, "api-s7-2.shops.test": false} {
			got, err := AdtyIsApiOnlyHostTx(db, host)
			require.NoError(t, err)
			assert.Equal(t, want, got, host)
		}
	}

	// A row for the role disables the old generated name even when the new
	// hostname differs. Check both the stale and the rebuilt routing views.
	for _, binding := range []model.AdtySiteDomain{
		{SiteId: site.Id, ManagedBy: "platform", Hostname: "new.shops.test", Role: "site", Status: model.AdtySiteDomainPending},
		{SiteId: site.Id, ManagedBy: "platform", Hostname: "new-api.shops.test", Role: "base_url", Status: model.AdtySiteDomainRemoved},
	} {
		require.NoError(t, db.Create(&binding).Error)
	}
	assert.Nil(t, live(web))
	assert.Nil(t, live(api))
	assert.Empty(t, AdtySiteAPIBaseURL(&site))
	InvalidateAdtySiteCache()
	assert.Nil(t, AdtySiteForHost(web))
	assert.Nil(t, AdtySiteForHost(api))
}

func TestAdtyMainSiteChangeRequiresDisablingEdge(t *testing.T) {
	cfg := config.GlobalConfig.Get(adty_setting.ResellerSettingModule).(*adty_setting.ResellerSetting)
	common.OptionMapRWMutex.Lock()
	oldEnabled, oldHost := cfg.EdgeMainSiteEnabled, cfg.EdgeMainSiteHost
	cfg.EdgeMainSiteEnabled, cfg.EdgeMainSiteHost = true, "panel.example.org"
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		cfg.EdgeMainSiteEnabled, cfg.EdgeMainSiteHost = oldEnabled, oldHost
		common.OptionMapRWMutex.Unlock()
	})
	const next = "https://next.example.org"
	for _, api := range []string{"", "https://api.example.org"} {
		assert.NoError(t, ValidateMainSiteDomainSeparation("https://PANEL.example.org.:8443", api))
		assert.Error(t, ValidateMainSiteDomainSeparation(next, api))
		assert.Error(t, ValidateMainSiteDomainSeparation("", api))
	}
	common.OptionMapRWMutex.Lock()
	cfg.EdgeMainSiteEnabled = false
	common.OptionMapRWMutex.Unlock()
	assert.NoError(t, ValidateMainSiteDomainSeparation(next, ""))
}
