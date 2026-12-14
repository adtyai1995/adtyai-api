package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound7P0_01_MarginCycleDeductsUncoveredPendingNegative(t *testing.T) {
	// Unit check on AdtyMarginNewDraw directly.
	room := AdtyMarginNewDraw(AdtyMarginDrawInput{
		TierUSD:           decimal.NewFromInt(1000),
		Balance:           decimal.NewFromInt(1000),
		UncoveredNegative: decimal.NewFromInt(800),
	})
	assert.True(t, room.Equal(decimal.NewFromInt(100)), "expected $1000 - $100 retained - $800 uncovered = $100, got %s", room)

	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.PaymentOrder{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9801, Username: "r7_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 981, Subdomain: "r7s1", OwnerUserId: 9801, Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 981, Kind: model.AdtySiteWalletEarnings,
		Currency: "USD", Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 981, Kind: model.AdtySiteWalletMargin,
		Currency: "USD", Balance: decimal.NewFromInt(1000), RequiredBalance: decimal.NewFromInt(1000), CycleTierUSD: decimal.NewFromInt(1000),
	}).Error)
	require.NoError(t, db.Create(&model.Option{Key: "adty_site_bonus_margin_fill_981", Value: "1"}).Error)
	require.NoError(t, db.Create(&model.Option{Key: commissionMarginOptionKey(981), Value: "1"}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:981", PendingNegativeUSD: decimal.NewFromInt(800),
	}).Error)

	// Remaining margin room above $100 retained + $800 uncovered negative is only $100.
	// Trying to reserve $150 gift must fail; $80 must succeed.
	err := SiteBonusEarningCovers(981, decimal.NewFromInt(150))
	require.ErrorIs(t, err, ErrAdtySiteBonusQuotaUnavailable)

	orderOver := &model.PaymentOrder{
		TradeNo: "r7-bonus-over", SiteId: 981, SiteOwnerUserId: 9801, UserId: 9801,
		BonusUSD: decimal.NewFromInt(150), BonusMethod: "usdt", Method: "usdt",
	}
	err = ReserveAdtySiteGiftTx(db, orderOver, true)
	require.ErrorIs(t, err, ErrAdtySiteBonusQuotaUnavailable)

	orderOK := &model.PaymentOrder{
		TradeNo: "r7-bonus-ok", SiteId: 981, SiteOwnerUserId: 9801, UserId: 9801,
		BonusUSD: decimal.NewFromInt(80), BonusMethod: "usdt", Method: "usdt",
	}
	require.NoError(t, ReserveAdtySiteGiftTx(db, orderOK, true))
	assert.True(t, orderOK.GiftReserveMargin.Equal(decimal.NewFromInt(80)))

	// Only $20 margin room remains; site invite commission freeze for $50 must take at most $20.
	taken, err := freezeSiteCommissionMarginTx(db, 981, decimal.NewFromInt(50), "r7-inv-1", false)
	require.NoError(t, err)
	assert.True(t, taken.Equal(decimal.NewFromInt(20)), "expected $20 capped margin freeze, got %s", taken)
}

func TestRound7P0_02_ReferralAndSiteInviteWithdrawApprovePayChecksPendingNegative(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtySiteReferralAuditLog{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9810, Username: "r7_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9811, Username: "r7_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9812, Username: "r7_owner2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	// --- Main referral withdrawal collateral guard ---
	aff := &model.ReferralAffiliate{Id: 981, UserId: 9811, InviteCode: "R7MAIN", Status: "active"}
	require.NoError(t, db.Create(aff).Error)
	acc := &model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, OwnerId: int64(aff.Id), Kind: "commission", UserId: 9811, Currency: "USD",
		Balance: decimal.NewFromInt(10), FrozenUSD: decimal.NewFromInt(100),
	}
	require.NoError(t, db.Create(acc).Error)
	wdMain := &model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainMainReferral, UserId: 9811, AffiliateId: aff.Id,
		AmountUSD: decimal.NewFromInt(100), FeeUSD: decimal.NewFromInt(1), NetUSD: decimal.NewFromInt(99),
		Method: model.ReferralWithdrawToUSDT, Network: "TRC20", AccountNo: "TTestAddrMain12345678901234567890",
		Status: model.ReferralWithdrawalStatusPending,
	}
	require.NoError(t, db.Create(wdMain).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:981:9999", PendingNegativeUSD: decimal.NewFromInt(25),
	}).Error)

	svc := &ReferralService{}
	// Available ($10) < PendingNegativeUSD ($25) -> approve blocked.
	err := svc.ReviewWithdrawalForActor(int(wdMain.Id), 9810, common.RoleRootUser, false, true, "ok", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// Increase available collateral to $30 (>= $25) -> approve succeeds.
	require.NoError(t, db.Model(&model.AdtyAccount{}).Where("id = ?", acc.Id).Update("balance", decimal.NewFromInt(30)).Error)
	require.NoError(t, svc.ReviewWithdrawalForActor(int(wdMain.Id), 9810, common.RoleRootUser, false, true, "ok", "", ""))

	// Raise PendingNegativeUSD to $40 (> $30) -> MarkPaid blocked.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "mref:981:9999").Update("pending_negative_usd", decimal.NewFromInt(40)).Error)
	err = svc.MarkWithdrawalPaidForActor(int(wdMain.Id), 9810, common.RoleRootUser, false, "tx-main-1", "", "note", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// Lower PendingNegativeUSD to $20 (<= $30) -> MarkPaid succeeds.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "mref:981:9999").Update("pending_negative_usd", decimal.NewFromInt(20)).Error)
	require.NoError(t, svc.MarkWithdrawalPaidForActor(int(wdMain.Id), 9810, common.RoleRootUser, false, "tx-main-1", "", "note", "", ""))

	// --- Site invite withdrawal collateral guard ---
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtySite{Id: 982, Subdomain: "r7s2", OwnerUserId: 9812, Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 982, Kind: model.AdtySiteWalletEarnings,
		Currency: "USD", Balance: decimal.NewFromInt(200), FrozenUSD: decimal.NewFromInt(120),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 982, Kind: model.AdtySiteWalletMargin,
		Currency: "USD", Balance: decimal.NewFromInt(100),
	}).Error)
	c1 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 982, InviterId: 9811, InviteeId: 9819, TradeNo: "r7-si-c1",
		AmountUSD: decimal.NewFromInt(100), CoveredUSD: decimal.NewFromInt(100),
		EarningsHoldUSD: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(100),
		Status: model.AdtySiteCommissionAvailable, AvailableAt: now - 10, CreatedAt: now - 10,
	})
	c2 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 982, InviterId: 9811, InviteeId: 9819, TradeNo: "r7-si-c2",
		AmountUSD: decimal.NewFromInt(20), CoveredUSD: decimal.NewFromInt(20),
		EarningsHoldUSD: decimal.NewFromInt(20), FrozenUSD: decimal.Zero,
		Status: model.AdtySiteCommissionAvailable, AvailableAt: now - 10, CreatedAt: now - 10,
	})
	require.NoError(t, db.Create(&c1).Error)
	require.NoError(t, db.Create(&c2).Error)
	wdSite := &model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainSiteInvite, SiteId: 982, UserId: 9811,
		AmountUSD: decimal.NewFromInt(100), FeeUSD: decimal.NewFromInt(1), NetUSD: decimal.NewFromInt(99),
		Method: "usdt", Network: "TRC20", AccountNo: "TTestAddrSite12345678901234567890",
		Rate: "1", PayoutAmount: "99", PayoutCurrency: "USDT",
		Status: model.AdtySiteInviteWithdrawPending,
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{
			{Id: 1, CommissionId: int64(c1.Id), AmountUSD: decimal.NewFromInt(100), Status: model.AdtySiteInviteWithdrawItemFrozen},
		},
	}
	require.NoError(t, db.Create(wdSite).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:982:9811:9819", PendingNegativeUSD: decimal.NewFromInt(30),
	}).Error)

	// Unfrozen free ($20) < PendingNegativeUSD ($30) -> approve blocked.
	err = ReviewAdtySiteInviteWithdrawalWithClientMeta(9812, wdSite.Id, true, "ok", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// Lower PendingNegativeUSD to $15 (<= $20) -> approve succeeds.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "sinv:982:9811:9819").Update("pending_negative_usd", decimal.NewFromInt(15)).Error)
	require.NoError(t, ReviewAdtySiteInviteWithdrawalWithClientMeta(9812, wdSite.Id, true, "ok", "", ""))

	// Raise PendingNegativeUSD to $25 (> $20) -> MarkPaid blocked.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "sinv:982:9811:9819").Update("pending_negative_usd", decimal.NewFromInt(25)).Error)
	err = MarkAdtySiteInviteWithdrawalPaidWithClientMeta(9812, wdSite.Id, "tx-si-1", "proof", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// Lower PendingNegativeUSD to $15 (<= $20) -> MarkPaid succeeds.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "sinv:982:9811:9819").Update("pending_negative_usd", decimal.NewFromInt(15)).Error)
	require.NoError(t, MarkAdtySiteInviteWithdrawalPaidWithClientMeta(9812, wdSite.Id, "tx-si-1", "proof", "", ""))
}

func TestRound7P1_01_SitePartnerLockedRateAndZeroRateRefundClawback(t *testing.T) {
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
	r5 := decimal.NewFromInt(5)
	r10 := decimal.NewFromInt(10)
	r0 := decimal.Zero
	require.NoError(t, db.Create(&model.User{Id: 9821, Username: "r7_ref_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9822, Username: "r7_child_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	refSite := &model.AdtySite{Id: 983, Subdomain: "r7ref", OwnerUserId: 9821, Status: model.AdtySiteStatusActive}
	childSite := &model.AdtySite{Id: 984, Subdomain: "r7child", OwnerUserId: 9822, Status: model.AdtySiteStatusActive, ReferrerSiteId: 983, ReferrerRate: &r5}
	require.NoError(t, db.Create(refSite).Error)
	require.NoError(t, db.Create(childSite).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 983, Kind: model.AdtySiteWalletEarnings, Currency: "USD",
	}).Error)

	// 1. Settle hour H1 at 5% on $1000 supply -> +$50.
	ok, err := settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-07-01T10", decimal.NewFromInt(1000), "b1", 1000, true)
	require.NoError(t, err)
	require.True(t, ok)

	// 2. Root raises rate to 10%, then same-hour H1 refund -$1000 arrives -> must use locked 5% (-$50), NOT 10% (-$100), and keep rate=5.
	// With R8-P1-01, negative partner commissions debit free earnings first ($50 -> $0) instead of trapping an offset while free earnings exist.
	childSite.ReferrerRate = &r10
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-07-01T10", decimal.NewFromInt(-1000), "b2", 1010, true)
	require.NoError(t, err)
	require.True(t, ok)

	var h1 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND hour_slot = ?", model.ReferralProgramSitePartner, "2026-07-01T10").First(&h1).Error)
	assert.True(t, h1.Rate.Equal(r5), "rate must stay locked at 5%%, got %s", h1.Rate)
	assert.True(t, h1.CommissionAmount.IsZero(), "net H1 commission should be 0, got %s", h1.CommissionAmount)

	var earn model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 983, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.IsZero(), "expected $50 clawback debited directly from free earnings, got balance=%s", earn.Balance)

	var offCount int64
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("scope = ? AND owner_key = ? AND pending_negative_usd > 0", model.AdtyCommissionOffsetScopeSitePartner, "partner:983:984").Count(&offCount).Error)
	assert.Equal(t, int64(0), offCount, "expected zero pending offset when free earnings covered full -$50 clawback")

	// 3. Settle H2 at 5% (+$100 on $2000), freeze $60 of earnings (leaving $40 free),
	// then lower rate to 0% and refund -$3000 in H3 -> must claw back at historical 5%, capped at net settled ($100),
	// debiting $40 from free earnings and carrying only the uncovered $60 into PendingNegativeUSD.
	childSite.ReferrerRate = &r5
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-07-01T11", decimal.NewFromInt(2000), "b3", 1020, true)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 983, model.AdtySiteWalletEarnings).Update("frozen_usd", decimal.NewFromInt(60)).Error)

	childSite.ReferrerRate = &r0
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-07-01T12", decimal.NewFromInt(-3000), "b4", 1030, true)
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", 983, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.Equal(decimal.NewFromInt(60)), "expected $40 free earnings debited leaving $60 frozen, got %s", earn.Balance)

	var off model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSitePartner, "partner:983:984").First(&off).Error)
	assert.True(t, off.PendingNegativeUSD.Equal(decimal.NewFromInt(60)), "expected $60 uncovered offset after $40 earnings debit under 0%% rate cap ($100 total), got %s", off.PendingNegativeUSD)

	// Second refund in H4 under 0% rate must see netPriorCap = 0, persist a rate=0 lock row
	// (preventing retroactive clawback on future rate raises), and incur zero debit/debt.
	ok, err = settleSitePartnerHourTxWithCutoff(db, refSite, childSite, "2026-07-01T13", decimal.NewFromInt(-1000), "b5", 1040, true)
	require.NoError(t, err)
	assert.True(t, ok)

	var h4 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND hour_slot = ?", model.ReferralProgramSitePartner, "2026-07-01T13").First(&h4).Error)
	assert.True(t, h4.Rate.IsZero(), "H4 lock row rate must be 0, got %s", h4.Rate)
	assert.True(t, h4.CommissionAmount.IsZero(), "H4 lock row commission must be 0, got %s", h4.CommissionAmount)
	assert.True(t, h4.BaseAmount.Equal(decimal.NewFromInt(-1000)), "H4 lock row base_amount must be -1000, got %s", h4.BaseAmount)
	assert.Equal(t, "settled", h4.Status)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", 983, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.Equal(decimal.NewFromInt(60)), "H4 zero-cap refund must not debit earnings, got %s", earn.Balance)
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSitePartner, "partner:983:984").First(&off).Error)
	assert.True(t, off.PendingNegativeUSD.Equal(decimal.NewFromInt(60)), "H4 zero-cap refund must not add offset debt, got %s", off.PendingNegativeUSD)
}

func TestRound7P1_02_ClosedSiteInviteRiskHeldAndPendingCoverageClosure(t *testing.T) {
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
		&model.AdtyFundBatch{},
		&model.BillingOperation{},
		&model.PaymentOrder{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtySiteReferralAuditLog{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9830, Username: "r7_root3", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9831, Username: "r7_owner3", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9832, Username: "r7_inviter3", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	// 1. Closing site owner can void/release risk_held commissions.
	require.NoError(t, db.Create(&model.AdtySite{Id: 985, Subdomain: "r7closing", OwnerUserId: 9831, Status: model.AdtySiteStatusClosing}).Error)
	rhClosing := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 985, InviterId: 9832, InviteeId: 9839, TradeNo: "r7-closing-rh",
		AmountUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionRiskHeld,
	})
	require.NoError(t, db.Create(&rhClosing).Error)
	require.NoError(t, VoidSiteInviteRiskHeldCommission(985, 9831, int64(rhClosing.Id), "clear before close", "", ""))

	// 2. Closed site with $0 earnings and $100 margin (no active margin auth, beyond 0.9T):
	// releasing risk_held covers via full unoccupied margin without triggering margin_anomaly;
	// insolvent pending_coverage ($60 with only $20 margin left -> $20 covered, $40 shortfall)
	// raises closed_site_commission_shortfall and voiding writes off only the $40 shortfall,
	// leaving the $20 covered portion available!
	require.NoError(t, db.Create(&model.AdtySite{Id: 986, Subdomain: "r7closed", OwnerUserId: 9831, Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 986, Kind: model.AdtySiteWalletEarnings, Currency: "USD", Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 986, Kind: model.AdtySiteWalletMargin, Currency: "USD",
		Balance: decimal.NewFromInt(100), RequiredBalance: decimal.NewFromInt(100), CycleTierUSD: decimal.NewFromInt(100),
	}).Error)

	rhClosed := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 986, InviterId: 9832, InviteeId: 9839, TradeNo: "r7-closed-rh",
		AmountUSD: decimal.NewFromInt(95), Status: model.AdtySiteCommissionRiskHeld,
	})
	require.NoError(t, db.Create(&rhClosed).Error)
	require.NoError(t, ReleaseAdminReferralCommissionForActor(rhClosed.Id, 9830, common.RoleRootUser, false, "release closed risk", "", ""))
	var afterRH model.ReferralCommission
	require.NoError(t, db.First(&afterRH, rhClosed.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, afterRH.Status)
	assert.True(t, afterRH.CoveredUSD.Equal(decimal.NewFromInt(95)))

	// Verify closed-site margin > 0.9T does not falsely flag margin_anomaly.
	anoms, err := detectExistingAdtyFundAnomalies(model.DB, 986)
	require.NoError(t, err)
	for _, a := range anoms {
		assert.NotEqual(t, AdtyAnomalyMargin, a.Kind)
	}

	// Only $5 margin left -> pending_coverage of $25 gets $5 covered + $20 shortfall anomaly -> void keeps $5 available!
	pcClosed := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 986, InviterId: 9832, InviteeId: 9839, TradeNo: "r7-closed-pc",
		AmountUSD: decimal.NewFromInt(25), Status: model.AdtySiteCommissionPendingCoverage,
	})
	require.NoError(t, db.Create(&pcClosed).Error)
	require.NoError(t, ReleaseAdminReferralCommissionForActor(pcClosed.Id, 9830, common.RoleRootUser, false, "try cover", "", ""))
	var afterPartial model.ReferralCommission
	require.NoError(t, db.First(&afterPartial, pcClosed.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionPendingCoverage, afterPartial.Status)
	assert.True(t, afterPartial.CoveredUSD.Equal(decimal.NewFromInt(5)))

	var anomCount int64
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("site_id = ? AND kind = ?", 986, "closed_site_commission_shortfall").Count(&anomCount).Error)
	assert.Equal(t, int64(1), anomCount)

	require.NoError(t, VoidAdminReferralCommissionForActor(pcClosed.Id, 9830, common.RoleRootUser, false, "write off uncovered", "", ""))
	var afterVoid model.ReferralCommission
	require.NoError(t, db.First(&afterVoid, pcClosed.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, afterVoid.Status)
	assert.True(t, afterVoid.ClawedUSD.Equal(decimal.NewFromInt(20)))
	assert.True(t, afterVoid.CoveredUSD.Equal(decimal.NewFromInt(5)))
}

func TestRound7P1_03_ArchivedOwnerDeletePrecheckBlocksUnsettledR49AndSessionOrphan(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9841, Username: "r7_arch_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 987, Subdomain: "r7arch", OwnerUserId: 9841, Status: model.AdtySiteStatusClosed, SettleHoldReason: AdtyAnomalyOperatingShortfall,
	}).Error)

	// 1. Blocked by settle_hold_reason.
	err := model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 987).Update("settle_hold_reason", "").Error)

	// 2. Blocked by unprojected R-49 earning event.
	ev := &model.AdtySiteEarningEvent{OperationKey: "r7-ev-1", SiteId: 987, Quota: 100, Projected: false}
	require.NoError(t, db.Create(ev).Error)
	err = model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteUnsettledSiteEarning)
	require.NoError(t, db.Model(ev).Update("projected", true).Error)

	// 3. Blocked by needs_review R-49 earning event.
	require.NoError(t, db.Model(ev).Update("review_status", model.AdtyEarningNeedsReview).Error)
	err = model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteUnsettledSiteEarning)
	require.NoError(t, db.Model(ev).Update("review_status", "").Error)

	// 4. Blocked by unsettled operating principal event.
	op := &model.AdtyOperatingPrincipalEvent{OperationKey: "r7-op-1", Direction: "spend", SiteId: 987, Quota: 100, Settled: false}
	require.NoError(t, db.Create(op).Error)
	err = model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(op).Update("settled", true).Error)

	// 5. Blocked by in-flight billing_operation.
	bo := &model.BillingOperation{OperationKey: "r7-bo-1", UserId: 9842, SiteId: 987, State: model.BillingReserved}
	require.NoError(t, db.Create(bo).Error)
	err = model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(bo).Update("state", model.BillingSettled).Error)

	// 6. Blocked by session_id-matched orphan event.
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "r7-ord-sess", SiteId: 987, UserId: 9842, Status: common.TopUpStatusPending}).Error)
	orph := &model.PaymentOrphanEvent{EventID: "r7-orph-1", ReferenceID: "other-ref", SessionID: "r7-ord-sess", Status: model.PaymentOrphanStatusPendingReview}
	require.NoError(t, db.Create(orph).Error)
	err = model.CheckUserDeletePreconditions(9841)
	require.ErrorIs(t, err, model.ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(orph).Update("status", model.PaymentOrphanStatusDismissed).Error)

	// 7. All clear -> passes!
	require.NoError(t, model.CheckUserDeletePreconditions(9841))
}
