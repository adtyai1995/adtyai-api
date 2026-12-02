package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostR10_P1_05_OwnerReleaseAndVoidSupportCoveredCommissions(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	site := model.AdtySite{Id: 4101, OwnerUserId: 4201, Subdomain: "cov-owner", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(20),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(50),
	}).Error)

	// Covered commission #1 -> owner releases -> promotes to available.
	c1 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 4301, InviteeId: 4401, TradeNo: "T-COV-1",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered,
	})
	// Covered commission #2 -> owner voids -> releases $10 earnings hold back and marks clawed_back.
	c2 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 4301, InviteeId: 4402, TradeNo: "T-COV-2",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered,
	})
	require.NoError(t, db.Create(&c1).Error)
	require.NoError(t, db.Create(&c2).Error)

	require.NoError(t, ReleaseSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(c1.Id), "approved", "127.0.0.1", "test"))
	var after1 model.ReferralCommission
	require.NoError(t, db.First(&after1, c1.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, after1.Status)

	require.NoError(t, VoidSiteInviteRiskHeldCommission(site.Id, site.OwnerUserId, int64(c2.Id), "fraud", "127.0.0.1", "test"))
	var after2 model.ReferralCommission
	require.NoError(t, db.First(&after2, c2.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, after2.Status)
	assert.True(t, after2.CoveredUSD.IsZero())
	assert.True(t, after2.EarningsHoldUSD.IsZero())

	var earnW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	assert.True(t, earnW.FrozenUSD.Equal(decimal.NewFromInt(10)), "voiding covered commission must release $10 hold, remaining $10 for c1, got %s", earnW.FrozenUSD.String())
}

func TestPostR10_P1_07_ClosedSiteResidualNegativeAutoResolvesAnomalyAndSweepsAfterHoldRelease(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
	)
	site := model.AdtySite{Id: 4501, OwnerUserId: 4601, Subdomain: "close-neg-fix", Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&site).Error)
	// Margin wallet initially fully encumbered ($100 balance, $100 frozen) so close-negative opens anomaly.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:4501", PendingNegativeUSD: decimal.NewFromInt(15),
	}).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return settleAdtySiteCloseResidualNegativeTx(tx, &site, "close-1")
	}))
	var anom model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND ref = ?", AdtyAnomalyBalanceLedgerGap, "site:4501:close-negative").First(&anom).Error)
	assert.Equal(t, "open", anom.Status)

	// Simulate hold release (e.g. voucher cancelled / withdrawal rejected): FrozenUSD drops to 0.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).Update("frozen_usd", decimal.Zero).Error)

	// Sweep picks up site_earning offset on closed site, deducts $15 from margin, zeroes offset, and auto-resolves anomaly!
	require.NoError(t, settleClosedSitesPendingInviteOffsets(0, "sweep-2"))

	var off model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, "site:4501").First(&off).Error)
	assert.True(t, off.PendingNegativeUSD.IsZero(), "residual site_earning negative offset must settle to 0")

	require.NoError(t, db.First(&anom, anom.Id).Error)
	assert.Equal(t, "resolved", anom.Status, "site:4501:close-negative anomaly must auto-resolve once debt hits 0")
}

func TestPostR10_P1_06_P2_02_P2_03_ClosingStatusPayloadRefundProjectionAndReferralNetAvailable(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteDomain{},
		&model.AdtyOutboxDelivery{},
		&model.PaymentOrder{},
		&model.ReferralBinding{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
	)
	now := time.Now().Unix()
	site := model.AdtySite{
		Id: 4701, OwnerUserId: 4801, Subdomain: "closing-banner", RootDomain: "example.test",
		Status: model.AdtySiteStatusClosing, CloseExecuteAt: now + 86400*7,
	}
	require.NoError(t, db.Create(&site).Error)
	batch := model.FromAdtySiteCloseMailBatch(model.AdtySiteCloseMailBatch{
		SiteId: site.Id, Revision: 3, ExecuteAt: site.CloseExecuteAt, CreatedAt: now, UpdatedAt: now,
	})
	require.NoError(t, db.Create(&batch).Error)

	// Snapshot picks up CloseRevision=3 and AdtyOverrideStatus exposes close_execute_at + close_revision.
	InvalidateAdtySiteCache()
	snap := buildAdtySiteSnapshot(time.Now(), "")
	loaded := snap.byId[site.Id]
	require.NotNil(t, loaded)
	assert.Equal(t, 3, loaded.CloseRevision)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("adty_site", loaded)
	statusData := map[string]any{}
	AdtyOverrideStatus(c, statusData)
	adtySite, ok := statusData["adty_site"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, site.CloseExecuteAt, adtySite["close_execute_at"])
	assert.Equal(t, 3, adtySite["close_revision"])

	// P2-02: ListAdtyOwnerCustomerTopUps projects refunded -> closed.
	cust := model.User{Id: 4802, Username: "cust_ref", SiteId: site.Id, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&cust).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "TR-REF-1", UserId: cust.Id, SiteId: site.Id, Status: model.TopUpStatusRefunded,
		FaceUSD: decimal.NewFromInt(10), CreatedAt: now,
	}).Error)
	topups, total, err := ListAdtyOwnerCustomerTopUps(&site, cust.Id, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	assert.Equal(t, "closed", topups[0].Status, "external owner/staff customer topup list must project refunded -> closed")

	// P2-03: Owner referral overview & affiliates deduct pending_negative_usd and expose pending_negative_usd.
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: cust.Id, InviteeUserId: 4803}).Error)
	cAvail := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: cust.Id, InviteeId: 4803, TradeNo: "TR-COMM-1",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10),
		Status: model.AdtySiteCommissionAvailable, AvailableAt: now - 10,
	})
	require.NoError(t, db.Create(&cAvail).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:4701:4802:4803", PendingNegativeUSD: decimal.NewFromInt(8),
	}).Error)

	ov, err := LoadAdtyOwnerSiteReferralOverview(site.Id, time.Now())
	require.NoError(t, err)
	assert.Equal(t, "2.00", ov.Available)
	assert.Equal(t, "8.00", ov.PendingNegativeUSD)

	affs, affTotal, err := ListAdtyOwnerSiteReferralAffiliates(site.Id, "", 0, 20, time.Now())
	require.NoError(t, err)
	require.Equal(t, int64(1), affTotal)
	assert.Equal(t, "2.00", affs[0].Available)
	assert.Equal(t, "8.00", affs[0].PendingNegativeUSD)
}
