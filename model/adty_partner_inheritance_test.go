package model

import (
	"errors"
	"os"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPG18PartnerInheritanceMigrationPreservesHistoryOnRetry(t *testing.T) {
	dsn := os.Getenv("ADTY_TEST_PG18_DSN")
	if dsn == "" {
		t.Skip("set ADTY_TEST_PG18_DSN for the PostgreSQL 18 migration test")
	}
	db := openIsolatedPG18Schema(t, dsn)
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	t.Logf("PostgreSQL server_version_num=%d", version)
	require.NoError(t, db.AutoMigrate(&Option{}, &AdtySiteTier{}, &AdtySite{}))
	rate := decimal.NewFromInt(12)
	require.NoError(t, db.Create(&[]AdtySiteTier{
		{Code: "disabled", Name: "Disabled", Enabled: false, PartnerReferralRate: &rate},
		{Code: "enabled", Name: "Enabled", Enabled: true, PartnerReferralRate: &rate},
	}).Error)
	zero := decimal.Zero
	retained := AdtyJSONObject[AdtyPartnerInheritanceBasis]{Data: &AdtyPartnerInheritanceBasis{
		Source: AdtyPartnerRateSourceTier, TierCode: "previous", Reason: AdtyPartnerInheritanceTierDisabled,
	}}
	rows := []AdtySite{
		{Id: 1, OwnerUserId: 11, Subdomain: "legacy", TierCode: "disabled", ReferrerSiteId: 100},
		{Id: 2, OwnerUserId: 12, Subdomain: "current", TierCode: "enabled", ReferrerSiteId: 100},
		{Id: 3, OwnerUserId: 13, Subdomain: "explicit-zero", TierCode: "disabled", ReferrerSiteId: 100, ReferrerRate: &zero},
		{Id: 4, OwnerUserId: 14, Subdomain: "unbound", TierCode: "disabled"},
		{Id: 5, OwnerUserId: 15, Subdomain: "retained", TierCode: "disabled", ReferrerSiteId: 100, ReferrerInheritanceBasis: retained},
	}
	require.NoError(t, db.Create(&rows).Error)
	failure := errors.New("migration marker write interrupted")
	const callback = "test:interrupt_partner_inheritance_migration"
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*Option); ok && row.Value == "true" {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Create().Remove(callback) })
	require.ErrorIs(t, migrateAdtyPartnerInheritanceBasis(db), failure)
	var legacy AdtySite
	require.NoError(t, db.First(&legacy, 1).Error)
	assert.Nil(t, legacy.ReferrerInheritanceBasis.Data, "an interrupted migration must not partially change existing rates")
	require.NoError(t, db.Callback().Create().Remove(callback))
	require.NoError(t, migrateAdtyPartnerInheritanceBasis(db))
	var migrated []AdtySite
	require.NoError(t, db.Order("id ASC").Find(&migrated).Error)
	require.Len(t, migrated, 5)
	require.NotNil(t, migrated[0].ReferrerInheritanceBasis.Data)
	assert.Equal(t, AdtyPartnerRateSourceGlobal, migrated[0].ReferrerInheritanceBasis.Data.Source)
	assert.Empty(t, migrated[0].ReferrerInheritanceBasis.Data.TierCode)
	assert.Nil(t, migrated[1].ReferrerInheritanceBasis.Data)
	assert.Nil(t, migrated[2].ReferrerInheritanceBasis.Data)
	require.NotNil(t, migrated[2].ReferrerRate)
	assert.True(t, migrated[2].ReferrerRate.IsZero())
	assert.Nil(t, migrated[3].ReferrerInheritanceBasis.Data)
	assert.Equal(t, retained.Data, migrated[4].ReferrerInheritanceBasis.Data)
	// A later explicit return to current-tier inheritance must survive restart.
	require.NoError(t, db.Model(&AdtySite{}).Where("id = ?", 1).UpdateColumn("referrer_inheritance_basis", nil).Error)
	require.NoError(t, migrateAdtyPartnerInheritanceBasis(db))
	require.NoError(t, db.First(&legacy, 1).Error)
	assert.Nil(t, legacy.ReferrerInheritanceBasis.Data)
}
