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

func TestRound6P0_01_SiteOwnerWithdrawalPayoutBlocksHoldAndPendingNegative(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9701, Username: "r6_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9702, Username: "r6_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 971, Subdomain: "r6s1", OwnerUserId: 9702, Status: model.AdtySiteStatusActive,
		SettleHoldReason: AdtyAnomalyOperatingShortfall,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 971, Kind: model.AdtySiteWalletEarnings,
		Currency: "USD", Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(100),
	}).Error)
	idem := "r6-owner-wd-1"
	wd := &model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainSiteOwner, SiteId: 971, UserId: 9702,
		AmountUSD: decimal.NewFromInt(100), FeeUSD: decimal.NewFromInt(1), NetUSD: decimal.NewFromInt(99),
		Method: "usdt", Network: "TRC20", AccountNo: "TTestAddr123456789012345678901234",
		Rate: "1", PayoutAmount: "99", PayoutCurrency: "USDT",
		Status: model.AdtyWithdrawalStatusPending, IdempotencyKey: &idem,
	}
	require.NoError(t, db.Create(wd).Error)

	// 1. Blocked on MarkPaying while SettleHoldReason is set.
	_, _, err := MarkAdtySiteWithdrawalPayingWithAudit(wd.Id, 9701, 0)
	require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)

	// 2. Clear hold, inject PendingNegativeUSD -> still blocked on MarkPaying.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 971).Update("settle_hold_reason", "").Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:971", PendingNegativeUSD: decimal.NewFromInt(25),
	}).Error)
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(wd.Id, 9701, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// 3. Clear PendingNegativeUSD -> MarkPaying succeeds.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "site:971").Update("pending_negative_usd", decimal.Zero).Error)
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(wd.Id, 9701, 0)
	require.NoError(t, err)

	// 4. Re-introduce SettleHoldReason -> MarkPaid blocked.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 971).Update("settle_hold_reason", AdtyAnomalyOperatingShortfall).Error)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(wd.Id, 9701, "tx-r6-01", "proof", 1)
	require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)

	// 5. Clear hold -> MarkPaid succeeds.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 971).Update("settle_hold_reason", "").Error)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(wd.Id, 9701, "tx-r6-01", "proof", 1)
	require.NoError(t, err)
}

func TestRound6P1_02_ResumeSettlementAlwaysBlocksOpenOperatingShortfall(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	require.NoError(t, db.Create(&model.User{Id: 9701, Username: "r6_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9702, Username: "r6_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 972, Subdomain: "r6s2", OwnerUserId: 9702, Status: model.AdtySiteStatusActive,
		SettleHoldReason: "usage earnings 0.00 do not match durable events 1.00",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyOperatingShortfall, Ref: "site:972:slot:2026-06-01T12:abc",
		SiteId: 972, Status: "open", Difference: "10.00000000",
	}).Error)

	_, _, err := ResumeAdtySiteSettlementWithAuditForActor(972, 9701, common.RoleRootUser, false, time.Now())
	require.ErrorIs(t, err, ErrAdtySiteShortfallUnresolved)
}

func TestRound6P1_03_HistoricalRateRefundCapSubtractsExistingPendingNegative(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.enabled": "false"}))

	require.NoError(t, db.Create(&model.User{Id: 9711, Username: "r6_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9712, Username: "r6_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 975, SiteId: 0, UserId: 9711, InviteCode: "R6CAP1",
		Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: 975,
		Kind: model.AdtyAccountKindCommission, UserId: 9711, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: 0, AffiliateId: 975, InviterUserId: 9711, InviteeUserId: 9712}).Error)

	// Lifetime cap is $1 + $1 + $2 = $4. This pre-lineage fixture has a
	// single historical rate, so its refund amount is unambiguous.
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateId: 975, AffiliateUserId: 9711, InviteeUserId: 9712,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "c1", Rate: decimal.NewFromInt(20),
		CommissionAmount: decimal.NewFromInt(1), Status: model.ReferralCommissionStatusAvailable,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateId: 975, AffiliateUserId: 9711, InviteeUserId: 9712,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "c2", Rate: decimal.NewFromInt(20),
		CommissionAmount: decimal.NewFromInt(1), Status: model.ReferralCommissionStatusAvailable,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateId: 975, AffiliateUserId: 9711, InviteeUserId: 9712,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "c3", Rate: decimal.NewFromInt(20),
		CommissionAmount: decimal.NewFromInt(2), Status: model.ReferralCommissionStatusAvailable,
	}).Error)

	now := time.Now().Unix()
	// Hour 4 refund -$100 -> raw -$20 clamped to -$4 -> PendingNegativeUSD = $4.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r6_ref_1", Direction: "refund",
		SiteId: 0, UserId: 9712, Quota: -50_000_000, AmountUSD: decimal.NewFromInt(-100), Settled: false, CreatedAt: now - 20,
	}).Error)
	_, err := settleMainReferralConsumeHourTx("2026-06-01T14", now, now)
	require.NoError(t, err)

	neg1, err := GetAdtyMainReferralPendingNegativeUSD(975)
	require.NoError(t, err)
	assert.True(t, neg1.Equal(decimal.NewFromInt(4)), "expected $4 cap after first refund, got %s", neg1)

	// Hour 5 refund -$100 -> remainingCap = $4 - $4 = $0 -> MUST NOT inflate debt to $8!
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "r6_ref_2", Direction: "refund",
		SiteId: 0, UserId: 9712, Quota: -50_000_000, AmountUSD: decimal.NewFromInt(-100), Settled: false, CreatedAt: now - 10,
	}).Error)
	_, err = settleMainReferralConsumeHourTx("2026-06-01T15", now, now)
	require.NoError(t, err)

	neg2, err := GetAdtyMainReferralPendingNegativeUSD(975)
	require.NoError(t, err)
	assert.True(t, neg2.Equal(decimal.NewFromInt(4)), "multi-hour refunds must never exceed lifetime settled $4, got %s", neg2)
}
