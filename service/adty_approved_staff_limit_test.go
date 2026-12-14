package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestApprovedSiteStaffLimitCountsDisabledAccounts(t *testing.T) {
	db := setupAdtyServiceTestDB(t, &model.User{}, &model.AdtySite{}, &model.AdtySiteStaff{}, &model.AdtySiteAudit{}, &model.AuditIntent{}, &model.AuditLog{})
	checkApprovedSiteStaffLimit(t, db)
}

func TestPG18ApprovedSiteStaffLimitCountsDisabledAccounts(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteStaff{}))
	checkApprovedSiteStaffLimit(t, db)
}

func checkApprovedSiteStaffLimit(t *testing.T, db *gorm.DB) {
	t.Helper()
	owner := model.User{Username: "staff-limit-owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "stafflimit", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	for i := 0; i < 20; i++ {
		require.NoError(t, db.Create(&model.AdtySiteStaff{SiteId: site.Id, OwnerUserId: owner.Id, UserId: 100 + i,
			Username: fmt.Sprintf("staff%d", i), Status: "disabled"}).Error)
	}
	_, err := CreateAdtyStaff(owner.Id, site.Id, AdtyStaffInput{Username: "staff-over-limit", DisplayName: "extra", Password: "StrongStaffPassword123!", Role: "support"})
	require.Error(t, err, "disabled staff still occupy a staff slot")
	var count int64
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "staff-over-limit").Count(&count).Error)
	require.Zero(t, count, "limit rejection must not leave a new login account")
	require.NoError(t, db.Model(&model.AdtySiteStaff{}).Where("site_id = ? AND user_id = ?", site.Id, 100).Update("status", "deleted").Error)
	created, err := CreateAdtyStaff(owner.Id, site.Id, AdtyStaffInput{Username: "staff-last-slot", DisplayName: "last", Password: "StrongStaffPassword123!", Role: "support"})
	require.NoError(t, err, "deleted staff free their slot without changing disabled accounts")
	require.NotNil(t, created)
}
