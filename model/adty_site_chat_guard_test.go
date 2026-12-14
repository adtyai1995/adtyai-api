package model

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSiteChatLegacyBrandWriterPG18(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("requires an isolated PostgreSQL 18 database")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, false))
	const legacy = `{"name":"legacy","tawk_property_id":"p","tawk_widget_id":"w"}`
	site := AdtySite{Subdomain: "mixed", Status: AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	write := func(brand string, seo bool) error {
		return db.Model(&AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{"brand": brand, "seo_index": seo}).Error
	}
	require.NoError(t, write(legacy, false))
	const sale = `{"name":"modern","chat_provider":"salesmartly","salesmartly_project":"project_1_2_3"}`
	require.NoError(t, write(sale, false))
	require.NoError(t, migrateAdtySiteTablesOnWithPreMigrated(db, false))
	for _, current := range []string{sale, `{"chat_provider":"off","tawk_property_id":"p","tawk_widget_id":"w","salesmartly_project":"project_1_2_3"}`, `{"chat_provider":"off","salesmartly_project":""}`} {
		require.NoError(t, write(current, false))
		require.ErrorContains(t, write(legacy, true), "legacy brand writer")
		var saved AdtySite
		require.NoError(t, db.First(&saved, site.Id).Error)
		require.Equal(t, current, saved.Brand)
		require.False(t, saved.SeoIndex)
	}
	// A project-only draft from the transition period is protected too.
	other := AdtySite{Subdomain: "draft", Brand: `{"salesmartly_project":"project_4_5_6"}`}
	require.NoError(t, db.Create(&other).Error)
	require.ErrorContains(t, db.Model(&other).Update("brand", legacy).Error, "legacy brand writer")
}
