package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostR10_P0_03_UserDeleteForfeitOperatingShortfallSetsSettleHoldReason(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
	)
	site := model.AdtySite{Id: 3101, OwnerUserId: 3201, Subdomain: "forfeit-hold", Status: model.AdtySiteStatusActive}
	user := model.User{Id: 3202, Username: "del_shortfall_u", SiteId: site.Id, Status: common.UserStatusEnabled, Quota: 25_000_000} // $50
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&user).Error)
	// Operating wallet only holds $10 while user has $50 non-legacy principal lot -> $40 operating_shortfall.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletOperating, Balance: decimal.NewFromInt(10),
	}).Error)
	sid := site.Id
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(user.Id),
		UserId: user.Id, SiteId: &sid, Kind: model.AdtyFundBatchKindPrincipal, Source: "topup:test",
		Original: 25_000_000, Remaining: 25_000_000, Status: model.AdtyFundBatchStatusActive,
	}).Error)

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := preLockAdtyUserDeleteHook(tx, user.Id); err != nil {
			return err
		}
		return forfeitUserAssetsServiceTx(tx, user.Id)
	})
	require.NoError(t, err)

	var afterSite model.AdtySite
	require.NoError(t, db.First(&afterSite, site.Id).Error)
	assert.Equal(t, AdtyAnomalyOperatingShortfall, afterSite.SettleHoldReason, "operating_shortfall during user delete forfeit must engage settle_hold_reason circuit breaker")

	var anom model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ?", AdtyAnomalyOperatingShortfall, site.Id).First(&anom).Error)
	assert.Equal(t, "open", anom.Status)
}
