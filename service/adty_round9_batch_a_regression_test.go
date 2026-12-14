package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound9P0_01_SitePartnerZeroRateLocksHourSlotAgainstRetroactiveRaise(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	setTestPartnerFreezeDays(t, 0)
	r0 := decimal.Zero
	r5 := decimal.NewFromInt(5)
	require.NoError(t, db.Create(&model.User{Id: 92010, Username: "r9refowner", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 92020, Username: "r9childowner", Status: common.UserStatusEnabled}).Error)
	refSite := &model.AdtySite{Id: 9201, Subdomain: "r9ref", OwnerUserId: 92010, Status: model.AdtySiteStatusActive}
	childSite := &model.AdtySite{Id: 9202, Subdomain: "r9child", OwnerUserId: 92020, Status: model.AdtySiteStatusActive, ReferrerSiteId: 9201, ReferrerRate: &r0}
	require.NoError(t, db.Create(refSite).Error)
	require.NoError(t, db.Create(childSite).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 9201, Kind: model.AdtySiteWalletEarnings, Currency: "USD",
	}).Error)

	// 1. Settle hour H1 while rate == 0% -> must persist a locked rate=0 ReferralCommission row with $0 payout!
	ok, err := settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-08-01T10", decimal.NewFromInt(10000), "b1", 1000, true)
	require.NoError(t, err)
	require.True(t, ok)

	var h1 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND hour_slot = ? AND site_id = ? AND referred_site_id = ?",
		model.ReferralProgramSitePartner, "2026-08-01T10", 9201, 9202).First(&h1).Error)
	assert.True(t, h1.Rate.IsZero(), "expected locked 0%% rate, got %s", h1.Rate)
	assert.True(t, h1.BaseAmount.Equal(decimal.NewFromInt(10000)))
	assert.True(t, h1.CommissionAmount.IsZero())

	// 2. Raise rate to 5% and deliver another positive delta in the same 0%-locked hour H1 -> MUST stay locked at 0% ($0 paid)!
	childSite.ReferrerRate = &r5
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-08-01T10", decimal.NewFromInt(2000), "b2", 1050, true)
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, db.First(&h1, h1.Id).Error)
	assert.True(t, h1.Rate.IsZero())
	assert.True(t, h1.BaseAmount.Equal(decimal.NewFromInt(12000)))
	assert.True(t, h1.CommissionAmount.IsZero())

	var earn model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 9201, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.IsZero(), "expected zero retroactive earnings payout on 0%%-locked hour, got %s", earn.Balance)

	// 3. New hour H2 after rate raise to 5% settles normally at 5% (+$50 on $1000).
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-08-01T11", decimal.NewFromInt(1000), "b3", 1100, true)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 9201, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.Equal(decimal.NewFromInt(50)))
}

func TestRound9P1_06_ClosedSiteCoveredCommissionReleaseVoidAndAnomalyAutoResolve(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyWithdrawal{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtySiteReferralAuditLog{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9210, Username: "r9_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9211, Username: "r9_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9212, Username: "r9_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 9215, Subdomain: "r9cl", OwnerUserId: 9211, Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 9215, Kind: model.AdtySiteWalletEarnings, Currency: "USD",
		Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 9215, Kind: model.AdtySiteWalletMargin, Currency: "USD",
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(30),
	}).Error)

	// 1. Covered commission #1 released directly to available.
	cov1 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 9215, InviterId: 9212, InviteeId: 9299, TradeNo: "r9-cov-rel",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10), MarginHoldUSD: decimal.NewFromInt(10),
		Status: model.AdtySiteCommissionCovered,
	})
	require.NoError(t, db.Create(&cov1).Error)
	require.NoError(t, ReleaseClosedSiteInviteCommissionForActor(int64(cov1.Id), 9210, common.RoleRootUser, false, "unblock closed covered", "", ""))
	var after1 model.ReferralCommission
	require.NoError(t, db.First(&after1, cov1.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, after1.Status)

	// 2. Covered commission #2 voided -> releases $20 margin_hold_usd back to site wallet & resolves shortfall anomaly!
	cov2 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 9215, InviterId: 9212, InviteeId: 9298, TradeNo: "r9-cov-void",
		AmountUSD: decimal.NewFromInt(20), CoveredUSD: decimal.NewFromInt(20), MarginHoldUSD: decimal.NewFromInt(20),
		Status: model.AdtySiteCommissionCovered,
	})
	require.NoError(t, db.Create(&cov2).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: "closed_site_commission_shortfall", Ref: "site:9215:comm:" + decimal.NewFromInt(int64(cov2.Id)).String(),
		SiteId: 9215, Status: "open",
	}).Error)

	require.NoError(t, VoidClosedSiteInviteCommissionForActor(int64(cov2.Id), 9210, common.RoleRootUser, false, "void closed covered", "", ""))
	var after2 model.ReferralCommission
	require.NoError(t, db.First(&after2, cov2.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, after2.Status)
	assert.True(t, after2.MarginHoldUSD.IsZero())
	assert.True(t, after2.CoveredUSD.IsZero())

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 9215, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.FrozenUSD.Equal(decimal.NewFromInt(10)), "expected $20 margin hold released leaving $10, got %s", margin.FrozenUSD)

	var anom model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 9215, "closed_site_commission_shortfall").First(&anom).Error)
	assert.Equal(t, "resolved", anom.Status)
}

func TestRound9P1_08_And_P2_02_SiteCloseOrphanSessionMatchAndActiveSiteMarginAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyFundBatch{},
		&model.BillingOperation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyWithdrawal{},
	)
	require.NoError(t, db.Create(&model.AdtySite{Id: 9230, Subdomain: "r9blk", OwnerUserId: 92300, Status: model.AdtySiteStatusActive}).Error)
	// R9-P1-08: session_id = gateway_trade_id blocks site close.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R9_CLOSE_ORD", SiteId: 9230, UserId: 92301, Provider: model.PaymentProviderAdtyBEpusdt,
		GatewayTradeId: "BEP_GW_9230", Status: common.TopUpStatusPending,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrphanEvent{
		EventID: "r9-close-orph", Provider: model.PaymentProviderAdtyBEpusdt,
		ReferenceID: "", SessionID: "BEP_GW_9230", Status: model.PaymentOrphanStatusPendingReview,
	}).Error)
	require.ErrorIs(t, checkAdtySiteCloseBlockersTx(db, 9230), ErrAdtySiteCloseBlocked)

	// R9-P2-02: active site with balance=100, excess_frozen=200 (0.9T=900, cycle_used=0) MUST flag margin_anomaly!
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 9230, Kind: model.AdtySiteWalletMargin, Currency: "USD",
		Balance: decimal.NewFromInt(100), ExcessFrozenUSD: decimal.NewFromInt(200),
		CycleTierUSD: decimal.NewFromInt(1000), RequiredBalance: decimal.NewFromInt(1000),
	}).Error)
	anoms, err := detectExistingAdtyFundAnomalies(model.DB, 9230)
	require.NoError(t, err)
	foundMargin := false
	for _, a := range anoms {
		if a.Kind == AdtyAnomalyMargin {
			foundMargin = true
			assert.Equal(t, "100", a.Difference)
		}
	}
	assert.True(t, foundMargin, "expected margin_anomaly when excess_frozen exceeds balance on active site")
}
