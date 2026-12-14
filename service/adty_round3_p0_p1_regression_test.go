package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound3P0_01_SettleAdtySiteOffsetsPendingNegativeAndForbidsOverdraft(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyCommissionOffset{},
		&model.ReferralAffiliate{},
		&model.AdtyAccount{},
		&model.Log{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9101, Username: "r3_owner1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 91, OwnerUserId: 9101, Subdomain: "r3s91", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 91, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(10), FrozenUSD: decimal.NewFromInt(8),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:91", PendingNegativeUSD: decimal.NewFromInt(30),
	}).Error)
	// Pending positive earning of $50 must first pay off $30 pending negative, crediting net $20.
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId: 91, SiteOwnerUserId: 9101, UserId: 9102, Day: "2026-06-01",
		Kind: model.AdtySiteEarningUsage, Status: model.AdtySiteEarningPending,
		Earning: decimal.NewFromInt(50),
	}).Error)

	settled, err := settleAdtySite(91, "2026-06-02", time.Now().Unix())
	require.NoError(t, err)
	assert.True(t, settled)

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 91, model.AdtySiteWalletEarnings).First(&w).Error)
	assert.True(t, w.Balance.Equal(decimal.NewFromInt(30)), "expected 10 + (50 - 30) = 30, got %s", w.Balance)
	var off model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, "site:91").First(&off).Error)
	assert.True(t, off.PendingNegativeUSD.IsZero(), "pending negative must be cleared, got %s", off.PendingNegativeUSD)

	// Now settle a -$40 pending refund: available is 30 - 8 = 22, so balance stops at 8 (never pierces FrozenUSD=8)
	// and uncovered $18 goes into pending_negative_usd.
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId: 91, SiteOwnerUserId: 9101, UserId: 9102, Day: "2026-06-02",
		Kind: model.AdtySiteEarningRefund, Status: model.AdtySiteEarningPending,
		Earning: decimal.NewFromInt(-40),
	}).Error)
	settled, err = settleAdtySite(91, "2026-06-03", time.Now().Unix())
	require.NoError(t, err)
	assert.True(t, settled)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", 91, model.AdtySiteWalletEarnings).First(&w).Error)
	assert.True(t, w.Balance.Equal(decimal.NewFromInt(8)), "must clamp at FrozenUSD=8 without overdraft, got %s", w.Balance)
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, "site:91").First(&off).Error)
	assert.True(t, off.PendingNegativeUSD.Equal(decimal.NewFromInt(18)), "uncovered 40-22=18 must be carried, got %s", off.PendingNegativeUSD)
}

func TestRound3P0_02_DeleteForfeitReleasesAvailableAndPartialPendingCoverageSiteInviteHolds(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyGiftFulfillment{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyWithdrawal{},
	)
	InitAdtyHooks()
	require.NoError(t, db.Create(&model.User{Id: 9201, Username: "r3_sowner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9202, Username: "r3_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 92}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 92, OwnerUserId: 9201, Subdomain: "r3s92", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 92, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(50), FrozenUSD: decimal.NewFromInt(15),
	}).Error)
	// One available site_invite ($10 held) and one partially-covered pending_coverage ($5 held out of $12).
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramSiteInvite, SiteId: 92, AffiliateUserId: 9202, InviteeUserId: 9203,
		SourceType: "consume_hour", SourceTradeNo: "TR9201",
		Status: model.AdtySiteCommissionAvailable, CommissionAmount: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10), MarginHoldUSD: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramSiteInvite, SiteId: 92, AffiliateUserId: 9202, InviteeUserId: 9204,
		SourceType: "consume_hour", SourceTradeNo: "TR9202",
		Status: model.AdtySiteCommissionPendingCoverage, CommissionAmount: decimal.NewFromInt(12),
		EarningsHoldUSD: decimal.NewFromInt(5), MarginHoldUSD: decimal.Zero,
	}).Error)

	// Precheck must require waiver because of available + pending_coverage site_invite commissions.
	pre, err := model.GetUserDeletePrecheckSummary(9202)
	require.NoError(t, err)
	assert.True(t, pre.CanDelete)
	assert.True(t, pre.WaiverRequired)
	assert.Equal(t, "10", pre.CommissionsByStatus[model.AdtySiteCommissionAvailable])

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, 9202)
	}))

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 92, model.AdtySiteWalletEarnings).First(&w).Error)
	assert.True(t, w.FrozenUSD.IsZero(), "both available ($10) and partial pending_coverage ($5) holds must be released, got %s", w.FrozenUSD)
}

func TestRound3P1_01_02_AdminUserCreateCommonUserAndArchivedOwnerPromoteBlocked(t *testing.T) {
	// R3-P1-01: admin.user.create must allow RoleCommonUser (1) and RoleAdminUser (10), reject Guest (0) and Root (100).
	_, err := BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdminUserCreate,
		Context: json.RawMessage(`{"role":1}`),
	})
	require.NoError(t, err)
	_, err = BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdminUserCreate,
		Context: json.RawMessage(`{"role":10}`),
	})
	require.NoError(t, err)
	_, err = BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdminUserCreate,
		Context: json.RawMessage(`{"role":0}`),
	})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)
	_, err = BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdminUserCreate,
		Context: json.RawMessage(`{"role":100}`),
	})
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)

	// R3-P1-02: archived site owner must be blocked from promotion to Admin.
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyTeamMember{},
		&model.UserAccessToken{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9301, Username: "r3_arch_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 93, OwnerUserId: 9301, Subdomain: "r3s93", Status: model.AdtySiteStatusClosed}).Error)
	err = db.Transaction(func(tx *gorm.DB) error {
		_, err := model.ApplyManagedUserAccessForActorTx(tx, &model.User{Id: 9301, Role: common.RoleAdminUser}, common.RoleRootUser, false)
		return err
	})
	assert.ErrorIs(t, err, model.ErrCannotPromoteScopedUser)
}

func TestRound3P1_03_04_05_06_DeletePrecheckAdminAdjustNonSpreadAndPendingGift(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyFundBatch{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyGiftFulfillment{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyWithdrawal{},
	)
	InitAdtyHooks()
	// R3-P1-03: main_referral adty_accounts balance without ReferralCommission rows (admin_adjust) must require waiver and zero out.
	require.NoError(t, db.Create(&model.User{Id: 9401, Username: "r3_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{Id: 941, UserId: 9401, InviteCode: "R3AFF941"}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, OwnerId: 941, Kind: model.AdtyAccountKindCommission,
		Balance: decimal.NewFromInt(25),
	}).Error)
	pre, err := model.GetUserDeletePrecheckSummary(9401)
	require.NoError(t, err)
	assert.True(t, pre.WaiverRequired)
	assert.Equal(t, "25", pre.CommissionsByStatus[model.ReferralCommissionStatusAvailable])

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, 9401)
	}))
	var acc model.AdtyAccount
	require.NoError(t, db.Where("domain = ? AND owner_id = ? AND kind = ?", model.AdtyAccountDomainMainReferral, 941, model.AdtyAccountKindCommission).First(&acc).Error)
	assert.True(t, acc.Balance.IsZero(), "admin_adjust balance must be zeroed on delete, got %s", acc.Balance)

	// R3-P1-05: non-spread AdtySiteEarningDaily (bonus/skipped) must NOT block archived owner deletion.
	require.NoError(t, db.Create(&model.User{Id: 9402, Username: "r3_arch2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 94, OwnerUserId: 9402, Subdomain: "r3s94", Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId: 94, SiteOwnerUserId: 9402, UserId: 9499, Day: "2026-06-01",
		Kind: model.AdtySiteEarningBonus, Status: model.AdtySiteEarningPending,
		Earning: decimal.NewFromInt(-5),
	}).Error)
	require.NoError(t, model.CheckUserDeletePreconditions(9402))

	// R3-P1-06: customer with pending AdtyGiftFulfillment must be blocked from deletion.
	require.NoError(t, db.Create(&model.User{Id: 9403, Username: "r3_giftcust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo: "TR9403", UserId: 9403, SiteId: 94, Status: model.AdtyGiftFulfillmentPending,
		BonusQuota: 500000, BonusUSD: decimal.NewFromInt(1),
	}).Error)
	assert.ErrorIs(t, model.CheckUserDeletePreconditions(9403), model.ErrUserDeletePendingGiftFulfillment)
}

func TestRound3P1_08_TierDowngradeAndActiveMarginRefundDoNotTriggerFalseMarginAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.PaymentOrder{},
		&model.AdtyOrderPaymentEvent{},
		&model.BillingOperation{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9501, Username: "r3_tier_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 95, OwnerUserId: 9501, Subdomain: "r3s95", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 95, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(1000), RequiredBalance: decimal.NewFromInt(1000),
		CycleTierUSD: decimal.NewFromInt(1000), CycleUsedUSD: decimal.NewFromInt(600),
	}).Error)
	// Downgrade tier deposit from 1000 -> 500: legal prior usage ($600 <= 0.9*1000) must be carried in cycle_carry_frozen_usd.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return downgradeMarginCycleTierTx(tx, []int{95}, decimal.NewFromInt(500))
	}))
	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 95, model.AdtySiteWalletMargin).First(&w).Error)
	assert.True(t, w.CycleTierUSD.Equal(decimal.NewFromInt(500)))
	assert.True(t, w.CycleCarryFrozenUSD.Equal(decimal.NewFromInt(600)))

	// Active full margin refund ($1000 frozen on $1000 margin wallet) must not flag margin_anomaly.
	require.NoError(t, db.Create(&model.AdtySite{Id: 96, OwnerUserId: 9501, Subdomain: "r3s96", Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 96, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(1000), FrozenUSD: decimal.NewFromInt(1000),
		CycleTierUSD: decimal.NewFromInt(1000),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 96, WalletKind: model.AdtySiteWalletMargin, Type: "margin_topup",
		Delta: decimal.NewFromInt(1000), BalanceAfter: decimal.NewFromInt(1000),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainSiteOwnerMarginRefund, SiteId: 96, UserId: 9501,
		AmountUSD: decimal.NewFromInt(1000), Status: model.AdtyWithdrawalStatusPending,
	}).Error)
	anomalies, err := detectExistingAdtyFundAnomalies(model.DB, 96)
	require.NoError(t, err)
	for _, a := range anomalies {
		assert.NotEqual(t, "margin_anomaly", a.Kind, "active full margin refund must not trigger margin_anomaly")
	}
}
