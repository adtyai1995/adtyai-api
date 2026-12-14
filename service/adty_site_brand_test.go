package service

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openAdtySiteBrandPG18DB(t *testing.T) *gorm.DB {
	t.Helper()
	db := openIsolatedServicePG18DB(t)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	return db
}

func TestAdtySiteChatSnapshotAfterRowLockPG18(t *testing.T) {
	db := openAdtySiteBrandPG18DB(t)
	owner, site := createR37SiteWithOwner(t, db, "chat")
	admin := model.User{Username: "chat_admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&admin).Error)
	baseline := map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "", "tawk_widget_id": ""}

	// A property ID change is still uncommitted when the admin edits only the widget.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx := db.WithContext(ctx).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(&site).Update("brand", `{"tawk_property_id":"new-property"}`).Error)
	var pid int
	require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	done := make(chan error, 1)
	go func() {
		_, _, err := AdjustAdtySiteWithAuditForActor(site.Id, admin.Id, admin.Role, false, AdtySiteAdjust{
			Brand: map[string]string{"tawk_widget_id": "stale-widget"}, ExpectedBrand: baseline,
		})
		done <- err
	}()
	assert.Eventually(t, func() bool {
		var waiting bool
		err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting).Error
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond, "admin should wait for the in-flight property change")
	require.NoError(t, tx.Commit().Error)
	select {
	case err := <-done:
		require.ErrorContains(t, err, "Setting changed since editing began: tawk_property_id")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	baseline["tawk_property_id"] = "new-property"
	require.NoError(t, SaveAdtyBrandPatch(site.Id, owner.Id, map[string]string{"tawk_widget_id": "fresh-widget"}, baseline, nil))
	stored, err := GetAdtySite(site.Id)
	require.NoError(t, err)
	brand := AdtyBrandFor(stored)
	assert.Equal(t, "new-property", brand.TawkPropertyID)
	assert.Equal(t, "fresh-widget", brand.TawkWidgetID)
	assert.Equal(t, "tawk", brand.ChatProvider)
	_, _, err = AdjustAdtySiteWithAuditForActor(site.Id, admin.Id, admin.Role, false, AdtySiteAdjust{
		Brand: map[string]string{"tawk_widget_id": "legacy-edit"},
	})
	require.ErrorContains(t, err, "Setting changed since editing began")
	baseline["chat_provider"], baseline["tawk_widget_id"] = "tawk", "fresh-widget"
	require.ErrorContains(t, SaveAdtyBrandPatch(site.Id, owner.Id, map[string]string{"chat_provider": ""}, baseline, nil), "chat_provider")
}

func TestAdtySiteChatSnapshotContract(t *testing.T) {
	value := func(v string) *string { return &v }
	current := func(provider, project, property, widget string) map[string]*string {
		return map[string]*string{
			"chat_provider":       value(provider),
			"salesmartly_project": value(project),
			"tawk_property_id":    value(property),
			"tawk_widget_id":      value(widget),
		}
	}
	full := map[string]string{
		"chat_provider":       "salesmartly",
		"salesmartly_project": "project_1_2_3",
		"tawk_property_id":    "property",
		"tawk_widget_id":      "widget",
	}

	require.NoError(t, checkAdtyChatSnapshot(
		current("", "", "property", "widget"),
		map[string]string{"tawk_widget_id": "new-widget"},
		nil,
	))
	require.NoError(t, checkAdtyChatSnapshot(
		current("", "", "property", "widget"),
		map[string]string{"tawk_widget_id": "new-widget"},
		map[string]string{"tawk_widget_id": "widget"},
	))
	assert.ErrorContains(t, checkAdtyChatSnapshot(
		current("", "", "property", "widget"),
		map[string]string{"tawk_widget_id": "new-widget"},
		map[string]string{"tawk_widget_id": "stale-widget"},
	), "tawk_widget_id")
	assert.ErrorContains(t, checkAdtyChatSnapshot(
		current("tawk", "", "property", "widget"),
		map[string]string{"tawk_widget_id": "new-widget"},
		map[string]string{"chat_provider": "tawk", "salesmartly_project": ""},
	), "tawk_property_id")
	require.NoError(t, checkAdtyChatSnapshot(
		current("salesmartly", "project_1_2_3", "property", "widget"),
		map[string]string{"salesmartly_project": "project_2_3_4"},
		full,
	))
	assert.ErrorContains(t, checkAdtyChatSnapshot(
		current("", "", "property", "widget"),
		map[string]string{"chat_provider": "tawk", "tawk_widget_id": "new-widget"},
		map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "property"},
	), "tawk_widget_id")
}

func TestDisableAdtySiteChatPreservesHistoricalBrandFields(t *testing.T) {
	before := `{"chat_provider":"salesmartly","salesmartly_project":"project_1_2_3","tawk_property_id":"property","tawk_widget_id":"widget","docs_url":"https://retired.example/docs","legacy_meta":{"count":2,"source":"old-admin"}}`
	full := map[string]string{
		"chat_provider":       "salesmartly",
		"salesmartly_project": "project_1_2_3",
		"tawk_property_id":    "property",
		"tawk_widget_id":      "widget",
	}
	after, err := disableAdtySiteChatPreservingBrand(before, map[string]string{"chat_provider": "off"}, full)
	require.NoError(t, err)
	assert.JSONEq(t, `{"chat_provider":"off","salesmartly_project":"project_1_2_3","tawk_property_id":"property","tawk_widget_id":"widget","docs_url":"https://retired.example/docs","legacy_meta":{"count":2,"source":"old-admin"}}`, after)
}

func TestAdtySiteBrandLinkClassificationUsesWarmSnapshot(t *testing.T) {
	db := setupR37TestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteDomain{}))
	_, site := createR37SiteWithOwner(t, db, "links")
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "shop.customer.test", Status: model.AdtySiteDomainActive, Role: model.AdtySiteDomainRoleSite,
	}).Error)
	InvalidateAdtySiteCache()
	t.Cleanup(InvalidateAdtySiteCache)
	require.NotNil(t, AdtySiteById(site.Id))
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("count_link_queries", func(*gorm.DB) { queries++ }))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove("count_link_queries")) })
	assert.True(t, AdtyIsPlatformOrSiteDomainHost(AdtySiteDisplayHost(&site)))
	assert.True(t, AdtyIsPlatformOrSiteDomainHost("api-s"+strconv.Itoa(site.Id)+"."+site.RootDomain))
	assert.True(t, AdtyIsPlatformOrSiteDomainHost("SHOP.customer.test:443"))
	assert.False(t, AdtyIsPlatformOrSiteDomainHost("docs.external.test"))
	assert.Zero(t, queries)
}

func TestAdtySiteBrandSingleConnection(t *testing.T) {
	db := setupR37TestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteDomain{}))
	checkAdtySiteBrandSingleConnection(t, db)
}

func TestAdtySiteBrandSingleConnectionPG18(t *testing.T) {
	checkAdtySiteBrandSingleConnection(t, openAdtySiteBrandPG18DB(t))
}

func checkAdtySiteBrandSingleConnection(t *testing.T, db *gorm.DB) {
	t.Helper()
	owner, site := createR37SiteWithOwner(t, db, "single")
	root := model.User{Username: "single_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: site.Id, Hostname: "retired.customer.test", Status: model.AdtySiteDomainRemoved,
	}).Error)
	t.Setenv("ADTY_CHAT_ORIGIN", "https://chat.vendor.test")
	InvalidateAdtySiteCache()
	t.Cleanup(InvalidateAdtySiteCache)

	// Bound the transaction and any accidental second checkout, including a cold cache load.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	waits := pool.Stats().WaitCount
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)
	defer func() { model.DB = db }()

	base := map[string]string{"chat_provider": "", "salesmartly_project": "", "tawk_property_id": "", "tawk_widget_id": ""}
	fields := map[string]string{"chat_provider": "salesmartly", "salesmartly_project": "project_1_2_3", "docs_url": "https://docs.customer.test/start"}
	home := "https://landing.customer.test/owner"
	require.NoError(t, SaveAdtyOwnerSitePatch(site.Id, owner.Id, AdtyOwnerSitePatch{
		Brand: fields, ExpectedBrand: base, HomePageContent: &home,
		LegalDocs: &model.AdtySiteLegalDocs{UserAgreement: map[string]string{"en": "Terms"}},
	}))
	base["chat_provider"], base["salesmartly_project"] = "salesmartly", "project_1_2_3"
	adminHome := "https://landing.customer.test/admin"
	updated, _, err := AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, AdtySiteAdjust{
		Brand: map[string]string{"chat_provider": "off", "title": "Admin"}, ExpectedBrand: base, HomePageContent: &adminHome,
	})
	require.NoError(t, err)
	brand := AdtyBrandFor(updated)
	assert.Equal(t, "off", brand.ChatProvider)
	assert.Equal(t, fields["docs_url"], brand.DocsURL)
	assert.Equal(t, adminHome, updated.HomePageContent)
	assert.Equal(t, "Terms", AdtySiteLegalFor(updated).UserAgreement["en"])

	// A removed custom binding, a legacy site and its synthesized API alias all
	// remain ineligible, even when the current root settings don't list them.
	base["chat_provider"], base["docs_url"] = "off", fields["docs_url"]
	for _, host := range []string{"RETIRED.customer.test.", AdtySiteDisplayHost(&site), "api-s" + strconv.Itoa(site.Id) + "." + site.RootDomain} {
		url := "https://" + host + "/"
		err := SaveAdtyBrandPatch(site.Id, owner.Id, map[string]string{"support_contact": "new", "docs_url": url}, base, nil)
		require.ErrorContains(t, err, "Documentation link cannot point to a platform domain", host)
		_, _, err = AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, AdtySiteAdjust{HomePageContent: &url})
		require.ErrorContains(t, err, "Home page URL cannot point to a platform domain", host)
	}
	// Once the saved documentation host is claimed, a mixed edit must still
	// validate that historical URL even when the patch omits docs_url.
	require.NoError(t, db.Create(&model.AdtySiteDomain{SiteId: site.Id, Hostname: "docs.customer.test", Status: model.AdtySiteDomainActive}).Error)
	mixed := map[string]string{"support_contact": "new", "notice": "announcement"}
	require.ErrorContains(t, SaveAdtyBrandPatch(site.Id, owner.Id, mixed, nil, nil), "Documentation link cannot point to a platform domain")
	_, _, err = AdjustAdtySiteWithAuditForActor(site.Id, root.Id, root.Role, false, AdtySiteAdjust{Brand: mixed})
	require.ErrorContains(t, err, "Documentation link cannot point to a platform domain")
	assert.Equal(t, waits, pool.Stats().WaitCount)
}
