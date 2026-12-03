package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound4P0_01_ClosedSiteTwoSameAmountNegativeBatchesDeductTwice(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningLine{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.AdtyAnomalyDisposition{},
		&model.Log{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9401, Username: "r4_closed_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 941, OwnerUserId: 9401, Subdomain: "r4s941", Status: model.AdtySiteStatusClosed, ClosedAt: 1700000000,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 941, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 941, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 941, Kind: model.AdtySiteWalletOperating, Balance: decimal.Zero,
	}).Error)

	// Two equal -$5 spread refund events in the SAME hour slot (revenue=-$10, markup=2.0, cost_factor=1.0 -> platform=-$5, earning=-$5).
	loc := model.AdtyBusinessLocation(nil)
	slotStart := time.Date(2026, 6, 1, 14, 0, 0, 0, loc).Unix()
	slot := "2026-06-01T14"
	quotaNeg10 := int(-10 * common.QuotaPerUnit)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p0_ev1", RootOperationKey: "r4p0_root1", SiteId: 941, SiteOwnerUserId: 9401, UserId: 9402,
		Day: "2026-06-01", Quota: quotaNeg10, Markup: 2.0, CostFactor: 1.0,
		CreatedAt: slotStart + 60,
	}).Error)

	_, err := settleAdtySiteHourStep1(941, slot, slotStart+3600, slotStart+3600)
	require.NoError(t, err)

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 941, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.Balance.Equal(decimal.NewFromInt(95)), "first batch must deduct $5 from margin, got %s", margin.Balance)

	// Second equal -$5 refund arrives in the SAME hour slot.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p0_ev2", RootOperationKey: "r4p0_root2", SiteId: 941, SiteOwnerUserId: 9401, UserId: 9402,
		Day: "2026-06-01", Quota: quotaNeg10, Markup: 2.0, CostFactor: 1.0,
		CreatedAt: slotStart + 120,
	}).Error)

	_, err = settleAdtySiteHourStep1(941, slot, slotStart+3600, slotStart+3700)
	require.NoError(t, err)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", 941, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.Balance.Equal(decimal.NewFromInt(90)), "second same-amount batch must deduct another $5, got %s", margin.Balance)

	// Direct guard: reusing an existing refSuffix must fail loudly instead of silently erasing debt.
	require.NoError(t, addSiteOwnerNegativeCarryTx(db, model.AdtyCommissionOffsetScopeSiteEarning, "site:941", decimal.NewFromInt(5)))
	var site model.AdtySite
	require.NoError(t, db.First(&site, 941).Error)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := settleAdtySiteCloseResidualNegativeTx(tx, &site, "dup-ref"); err != nil {
			return err
		}
		if err := addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSiteEarning, "site:941", decimal.NewFromInt(5)); err != nil {
			return err
		}
		return settleAdtySiteCloseResidualNegativeTx(tx, &site, "dup-ref")
	})
	assert.ErrorIs(t, err, ErrAdtySiteWalletIdempotencyConflict)
}

func TestRound4P0_02_VoucherMarginExcessSubtractsUncoveredPendingNegative(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9411, Username: "r4_vowner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 942, OwnerUserId: 9411, Subdomain: "r4s942", Status: model.AdtySiteStatusActive,
	}).Error)
	// T=0 tier (floor=0): earnings=$0, margin=$300, pending_negative_usd=$100 -> max usable excess is $200.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 942, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 942, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(300),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:942", PendingNegativeUSD: decimal.NewFromInt(100),
	}).Error)

	// Attempting to freeze $250 must be rejected (would pierce $100 pending negative reserve).
	err := db.Transaction(func(tx *gorm.DB) error {
		_, err := adtyFreezeOwnerAutoFundingTx(tx, 942, 9411, decimal.NewFromInt(250), "v1", "voucher", "v1:earn", "v1:margin")
		return err
	})
	assert.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)

	// Freezing $200 must succeed, leaving $100 unencumbered margin to cover pending negative.
	err = db.Transaction(func(tx *gorm.DB) error {
		split, err := adtyFreezeOwnerAutoFundingTx(tx, 942, 9411, decimal.NewFromInt(200), "v2", "voucher", "v2:earn", "v2:margin")
		if err != nil {
			return err
		}
		assert.True(t, split.EarningsUSD.IsZero())
		assert.True(t, split.MarginUSD.Equal(decimal.NewFromInt(200)))
		return nil
	})
	require.NoError(t, err)

	// Defense-in-depth: direct MarginExcessOnly call for $1 more must also be rejected.
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := applyAdtySiteWalletChangeTx(tx, 942, model.AdtySiteWalletMargin, decimal.NewFromInt(-1), AdtySiteWalletChange{
			Type: "financial_adjustment", RefType: "test", RefID: "fa1", IdempotencyKey: "fa1:margin", MarginExcessOnly: true,
		})
		return err
	})
	assert.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)
}

func TestRound4P1_06_PartnerRefundUsesRootCreatedAtAndClosedReferrerSettlesMargin(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningLine{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.ReferralCommission{},
		&model.AdtyAnomalyDisposition{},
		&model.Log{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9421, Username: "r4_ref_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9422, Username: "r4_child_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	loc := model.AdtyBusinessLocation(nil)
	slotStart := time.Date(2026, 6, 1, 10, 0, 0, 0, loc).Unix()
	slot := "2026-06-01T10"
	closeAt := slotStart + 1800

	rate5 := decimal.NewFromInt(5)
	// Referrer site 943 is already closed at closeAt, with $100 unencumbered margin.
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 943, OwnerUserId: 9421, Subdomain: "r4ref", Status: model.AdtySiteStatusClosed, ClosedAt: closeAt,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 944, OwnerUserId: 9422, Subdomain: "r4child", Status: model.AdtySiteStatusActive,
		ReferrerSiteId: 943, ReferrerRate: &rate5, ReferrerBoundAt: slotStart, ReferrerStoppedAt: closeAt,
	}).Error)
	for _, sid := range []int{943, 944} {
		require.NoError(t, db.Create(&model.AdtySiteWallet{Domain: model.AdtyAccountDomainSiteOwner, SiteId: sid, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
		require.NoError(t, db.Create(&model.AdtySiteWallet{Domain: model.AdtyAccountDomainSiteOwner, SiteId: sid, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100)}).Error)
		require.NoError(t, db.Create(&model.AdtySiteWallet{Domain: model.AdtyAccountDomainSiteOwner, SiteId: sid, Kind: model.AdtySiteWalletOperating, Balance: decimal.Zero}).Error)
	}

	// Revenue=$120, Markup=1.2, CostFactor=1.0 -> Platform supply=$100, Earning=$20.
	quota120 := int(120 * common.QuotaPerUnit)
	// Root consumption happened BEFORE closeAt (eligible), already projected.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p6_root_ok", RootOperationKey: "r4p6_root_ok", SiteId: 944, SiteOwnerUserId: 9422, UserId: 9429,
		Day: "2026-06-01", Quota: quota120, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: slotStart + 60, Projected: true, HourSlot: slot, SettledAt: slotStart + 3600,
	}).Error)
	// Historical settled partner commission for the eligible root slot ($100 supply * 5% = $5).
	priorComm := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot:           slot,
		ReferrerSiteId:     943,
		ReferredSiteId:     944,
		SupplyNetUSD:       decimal.NewFromInt(100),
		RatePercent:        rate5,
		GrossCommissionUSD: decimal.NewFromInt(5),
		CreditedUSD:        decimal.NewFromInt(5),
		Status:             "settled",
		AvailableAt:        slotStart + 3600,
		SettledAt:          slotStart + 3600,
	})
	require.NoError(t, db.Create(&priorComm).Error)
	// Pre-bind root consumption happened BEFORE ReferrerBoundAt (NOT eligible).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p6_root_prebind", RootOperationKey: "r4p6_root_prebind", SiteId: 944, SiteOwnerUserId: 9422, UserId: 9429,
		Day: "2026-06-01", Quota: quota120, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: slotStart - 600, Projected: true, HourSlot: "2026-06-01T09", SettledAt: slotStart,
	}).Error)
	// Refund for eligible root arrives AFTER closeAt -> MUST still claw back $5 (5% of -$100) AND settle closed referrer margin ($100 -> $95).
	// Refund for pre-bind root arrives AFTER ReferrerBoundAt -> MUST NOT deduct from referrer.
	refundSlot := "2026-06-01T11"
	refundSlotStart := slotStart + 3600
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p6_ref_ok", RootOperationKey: "r4p6_root_ok", SiteId: 944, SiteOwnerUserId: 9422, UserId: 9429,
		Day: "2026-06-01", Quota: -quota120, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: refundSlotStart + 60,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p6_ref_prebind", RootOperationKey: "r4p6_root_prebind", SiteId: 944, SiteOwnerUserId: 9422, UserId: 9429,
		Day: "2026-06-01", Quota: -quota120, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: refundSlotStart + 120,
	}).Error)

	_, err := settleAdtySiteHourStep1(944, refundSlot, refundSlotStart+3600, refundSlotStart+3600)
	require.NoError(t, err)

	var refMargin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 943, model.AdtySiteWalletMargin).First(&refMargin).Error)
	assert.True(t, refMargin.Balance.Equal(decimal.NewFromInt(95)), "closed referrer margin should drop from 100 to 95 (only eligible refund clawed back), got %s", refMargin.Balance)

	pendingNeg, err := adtySiteOwnerPendingNegativeTx(db, 943, false)
	require.NoError(t, err)
	assert.True(t, pendingNeg.IsZero(), "closed referrer pending negative must be fully cleared from margin, got %s", pendingNeg)
}

func TestRound4P1_07_DeferredPartnerCatchUpUsesSettledAtAndDualHoldClears(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyCommissionOffset{},
		&model.BillingOperation{},
		&model.ReferralCommission{},
	)
	setTestPartnerFreezeDays(t, 0)
	require.NoError(t, db.Create(&model.User{Id: 9431, Username: "r4_p7_ref", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9432, Username: "r4_p7_child", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	loc := model.AdtyBusinessLocation(nil)
	slotStart := time.Date(2026, 6, 1, 14, 0, 0, 0, loc).Unix()
	slot := "2026-06-01T14"
	rate5 := decimal.NewFromInt(5)
	require.NoError(t, db.Create(&model.AdtySite{Id: 945, OwnerUserId: 9431, Subdomain: "r4p7ref", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 946, OwnerUserId: 9432, Subdomain: "r4p7child", Status: model.AdtySiteStatusActive,
		ReferrerSiteId: 945, ReferrerRate: &rate5, ReferrerBoundAt: slotStart,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{Domain: model.AdtyAccountDomainSiteOwner, SiteId: 945, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)

	// First batch already settled at 15:00 with $100 supply ($5 commission).
	quota120 := int(120 * common.QuotaPerUnit)
	quota240 := int(240 * common.QuotaPerUnit)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p7_e1", SiteId: 946, SiteOwnerUserId: 9432, UserId: 9439, Day: "2026-06-01",
		Quota: quota120, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: slotStart + 60, Projected: true, HourSlot: slot, SettledAt: slotStart + 3600,
	}).Error)
	rc := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot: slot, ReferrerSiteId: 945, ReferredSiteId: 946,
		SupplyNetUSD: decimal.NewFromInt(100), RatePercent: rate5,
		GrossCommissionUSD: decimal.NewFromInt(5), CreditedUSD: decimal.NewFromInt(5),
		SettledAt: slotStart + 3600,
	})
	require.NoError(t, db.Create(&rc).Error)

	// Second batch in SAME hour (created_at=14:30 < rc.settle_at=15:00) projected later at 15:10 while referrer was held.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r4p7_e2", SiteId: 946, SiteOwnerUserId: 9432, UserId: 9439, Day: "2026-06-01",
		Quota: quota240, Markup: 1.2, CostFactor: 1.0,
		CreatedAt: slotStart + 1800, Projected: true, HourSlot: slot, SettledAt: slotStart + 4200,
	}).Error)

	// Dual-hold clear check: with unresolved=0 and SettleHoldReason="" must still return cleared=true.
	cleared, err := clearAdtyEarningReviewHold(945)
	require.NoError(t, err)
	assert.True(t, cleared)

	// Catch-up reconciliation must detect e2 via settled_at >= rc.settle_at and pay $10 delta (5% of $200).
	n, err := reconcileAllDeferredPartnerHoursLocked(slotStart + 4500)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	var earn model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 945, model.AdtySiteWalletEarnings).First(&earn).Error)
	assert.True(t, earn.Balance.Equal(decimal.NewFromInt(10)), "deferred second-batch partner commission should credit $10, got %s", earn.Balance)
}

func TestRound4P1_09_10_ReferralAndSiteInviteNegativeClawbackAndCrossBucketOffset(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.ReferralCommission{},
		&model.AdtySiteReferralRate{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()

	// Seed main referral affiliate (user 9441) + two invitees (9442, 9443).
	require.NoError(t, db.Create(&model.User{Id: 9441, Username: "r4_mref", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9442, Username: "r4_invA", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9443, Username: "r4_invB", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)

	rate10 := common.NewDecimalNumberPtr(decimal.NewFromInt(10))
	aff := &model.ReferralAffiliate{
		Id: 9401, SiteId: 0, UserId: 9441, InviteCode: "R4MREF",
		Status: model.ReferralAffiliateStatusApproved, RateOverride: rate10,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id),
		Kind: model.AdtyAccountKindCommission, UserId: 9441, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 9401, InviterUserId: 9441, InviteeUserId: 9442}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 9401, InviterUserId: 9441, InviteeUserId: 9443}).Error)
	// Prior settled commission of $50 (10% of $500) from invitee A.
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: 9401, AffiliateUserId: 9441, InviteeUserId: 9442,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "consume:2026-06-01T09:u9442:prior",
		HourSlot: "2026-06-01T09", BaseAmount: decimal.NewFromInt(500), SettlementBaseAmount: decimal.NewFromInt(500),
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(50),
	}).Error)

	// Disable referral globally, then invitee A refunds $500 -> must STILL record $50 pending negative offset!
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled": "false",
	}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"})
	})

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		OperationKey: "r4_ref_neg_A",
		SiteId:       0, UserId: 9442, EventType: model.AdtyPrincipalEventTypeConsume, Direction: "refund",
		AmountUSD: decimal.NewFromInt(-500), CreatedAt: now - 10, Settled: false,
	}).Error)

	_, err := settleMainReferralConsumeHourTx("2026-06-01T10", now, now)
	require.NoError(t, err)

	pendingMain, err := adtyMainReferralPendingNegativeTx(db, 9401, false)
	require.NoError(t, err)
	assert.True(t, pendingMain.Equal(decimal.NewFromInt(50)), "disabled-referral negative refund must record $50 offset, got %s", pendingMain)

	// Re-enable referral at 10%: invitee B consumes $800 ($80 raw comm) -> must cross-offset invitee A's $50 bucket, crediting net $30!
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
	}))

	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		OperationKey: "r4_ref_pos_B",
		SiteId:       0, UserId: 9443, EventType: model.AdtyPrincipalEventTypeConsume, Direction: "consume",
		AmountUSD: decimal.NewFromInt(800), CreatedAt: now - 5, Settled: false,
	}).Error)

	_, err = settleMainReferralConsumeHourTx("2026-06-01T11", now, now)
	require.NoError(t, err)

	// Under default 7-day freeze, invitee B's unmatured pending commission must NOT prematurely burn
	// invitee A's $50 debt; cross-bucket offset executes atomically at maturity (SettleAt).
	pendingMain, err = adtyMainReferralPendingNegativeTx(db, 9401, false)
	require.NoError(t, err)
	assert.True(t, pendingMain.Equal(decimal.NewFromInt(50)), "unmatured frozen commission must preserve $50 negative bucket until maturity, got %s", pendingMain)

	mainSiteZero := 0
	_, _, err = RunReferralSettlementOnceBatchForSite(now+7*86400, 100, &mainSiteZero, nil)
	require.NoError(t, err)

	pendingMain, err = adtyMainReferralPendingNegativeTx(db, 9401, false)
	require.NoError(t, err)
	assert.True(t, pendingMain.IsZero(), "matured invitee B commission must cross-offset invitee A negative bucket to 0, got %s", pendingMain)

	var commB model.ReferralCommission
	require.NoError(t, db.Where("affiliate_id = ? AND invitee_user_id = ?", 9401, 9443).First(&commB).Error)
	assert.True(t, commB.CommissionAmount.Equal(decimal.NewFromInt(30)), "net commission after maturity cross-invitee offset should be $30, got %s", commB.CommissionAmount)
}
