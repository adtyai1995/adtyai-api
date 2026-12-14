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

func initWave1ATestOptionMap(t *testing.T) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	old := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = old
		common.OptionMapRWMutex.Unlock()
	})
}

func TestWave1ACrossBucketPendingNegativeBlocksAllOwnerAndGiftExits(t *testing.T) {
	initWave1ATestOptionMap(t)
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyVoucher{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	require.NoError(t, db.Create(&model.User{
		Id: 101, Username: "owner101", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	oneDec := decimal.RequireFromString("1")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "t1", Name: "Tier 1", Enabled: true, DepositUSD: decimal.RequireFromString("100"), CostFactor: &oneDec,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 11, OwnerUserId: 101, Subdomain: "s11", Status: model.AdtySiteStatusActive, TierCode: "t1",
	}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 11))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", 11, model.AdtySiteWalletEarnings).
		Update("balance", decimal.RequireFromString("100")).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", 11, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": decimal.RequireFromString("100"), "required_balance": decimal.RequireFromString("100"), "cycle_tier_usd": decimal.RequireFromString("100")}).Error)

	// Cross-bucket PendingNegativeUSD: $30 on site:11 + $40 on partner:11:22 => $70 total negative, leaving only $30 available.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:11", PendingNegativeUSD: decimal.RequireFromString("30"),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSitePartner, OwnerKey: "partner:11:22", PendingNegativeUSD: decimal.RequireFromString("40"),
	}).Error)

	// Configure site withdrawal rules.
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"},
	}, 1)
	require.NoError(t, err)

	// 1) Withdrawal of $35 must fail (only $30 available after $70 cross-bucket negative).
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: 11, OwnerID: 101, AmountUSD: decimal.RequireFromString("35"),
		Method: "usdt", Network: "TRC20", AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(34)), IdempotencyKey: "wd-over-1",
	})
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)

	// 2) TransferAdtyEarningToMargin of $35 must fail.
	err = TransferAdtyEarningToMargin(11, 101, decimal.RequireFromString("35"), "e2m-over-1")
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)

	// 3) Issuing site_customer voucher of $35 (margin has 0 excess above $100 floor) must fail.
	_, err = IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId: 101, Purpose: model.AdtyVoucherPurposeSiteCustomer, SiteId: 11,
		AmountUSD: decimal.RequireFromString("35"), Reason: "promo", IntentKey: "vch-over-1",
	})
	require.ErrorIs(t, err, ErrAdtyVoucherFunds)

	// 4) Gift bonus cover check of $35 must fail, while $30 succeeds.
	require.ErrorIs(t, SiteBonusEarningCovers(11, decimal.RequireFromString("35")), ErrAdtySiteBonusQuotaUnavailable)
	require.NoError(t, SiteBonusEarningCovers(11, decimal.RequireFromString("30")))

	// 5) Site earning summary available balance reflects cross-bucket negative deduction ($30).
	var earnWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 11, model.AdtySiteWalletEarnings).First(&earnWallet).Error)
	avail, _, err := ownerEarningsWalletReadOnlyTx(db, 11, 0, &earnWallet)
	require.NoError(t, err)
	assert.True(t, avail.Equal(decimal.RequireFromString("30")), "expected 30 available, got %s", avail)

	// A stale quote must not freeze the $30 that can still be withdrawn.
	input := AdtySiteWithdrawInput{
		SiteID: 11, OwnerID: 101, AmountUSD: decimal.NewFromInt(30),
		Method: "usdt", Network: "TRC20", AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
		ExpectedRate: decimal.RequireFromString("0.99"), IdempotencyKey: "wd-ok-1",
	}
	var rateChanged *RateChangedError
	_, err = CreateAdtySiteWithdrawal(input)
	require.ErrorAs(t, err, &rateChanged)
	assert.Equal(t, "1", rateChanged.Change.Rate)

	input.ExpectedRate = decimal.Zero
	input.ExpectedFee = new(decimal.NewFromInt(1))
	expectedPayout := decimal.NewFromInt(28)
	input.ExpectedPayout = &expectedPayout
	_, err = CreateAdtySiteWithdrawal(input)
	require.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged)
	expectedPayout = decimal.NewFromInt(29)
	input.ExpectedFee = new(decimal.RequireFromString("1.00000001"))
	_, err = CreateAdtySiteWithdrawal(input)
	require.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged)
	input.ExpectedFee = new(decimal.NewFromInt(1))
	wd, err := CreateAdtySiteWithdrawal(input)
	require.NoError(t, err)
	assert.Equal(t, "29", wd.PayoutAmount)
	assert.Equal(t, "1", wd.Rate)
}

// B02: new owner USDT withdrawals are six-decimal end to end. A seventh or
// eighth decimal on the amount or on the network fee must be refused before
// anything is frozen, so the account keeps the sub-micro remainder instead of
// paying out a rounded figure while debiting the longer one.
func TestSiteOwnerWithdrawalNewOrdersAreSixDecimal(t *testing.T) {
	initWave1ATestOptionMap(t)
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	require.NoError(t, db.Create(&model.User{Id: 111, Username: "owner111", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 21, OwnerUserId: 111, Subdomain: "s21", Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 21))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", 21, model.AdtySiteWalletEarnings).
		Update("balance", decimal.RequireFromString("100.00000049")).Error)
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD: "10", Networks: []string{"TRC20", "BEP20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1", "BEP20": "1.00000001"},
	}, 1)
	require.Error(t, err, "new network fee configuration must use at most six decimal places")
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD: "10", Networks: []string{"TRC20", "BEP20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1", "BEP20": "1.000001"},
	}, 1)
	require.NoError(t, err)

	frozen := func() decimal.Decimal {
		var wallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", 21, model.AdtySiteWalletEarnings).First(&wallet).Error)
		return wallet.FrozenUSD
	}
	rows := func() int64 {
		var n int64
		require.NoError(t, db.Model(&model.AdtyWithdrawal{}).Count(&n).Error)
		return n
	}
	create := func(key, network, amount, fee, payout string) (*model.AdtySiteWithdrawal, error) {
		return CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
			SiteID: 21, OwnerID: 111, AmountUSD: decimal.RequireFromString(amount),
			Method: "usdt", Network: network, AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
			ExpectedFee: new(decimal.RequireFromString(fee)), ExpectedPayout: new(decimal.RequireFromString(payout)), IdempotencyKey: key,
		})
	}

	// Seventh/eighth decimal on the amount: rejected, nothing frozen, nothing stored.
	_, err = create("six-over", "TRC20", "10.00000049", "1", "9")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAdtySiteWalletInsufficient)
	assert.True(t, frozen().IsZero(), "a rejected over-precision request must not freeze funds, got %s", frozen())
	assert.Zero(t, rows())
	_, err = create("six-over-7", "TRC20", "10.0000001", "1", "9")
	require.Error(t, err)
	assert.Zero(t, rows())

	// A stale quote that carries an eight-decimal fee cannot produce a new order.
	_, err = create("fee-over", "BEP20", "20", "1.00000001", "19")
	require.Error(t, err)
	assert.True(t, frozen().IsZero())
	assert.Zero(t, rows())

	// The same six-decimal amount is accepted and the remainder stays on the account.
	wd, err := create("six-ok", "TRC20", "10.000001", "1", "9.000001")
	require.NoError(t, err)
	assert.Equal(t, "9.000001", wd.PayoutAmount)
	assert.True(t, wd.AmountUSD.Equal(decimal.RequireFromString("10.000001")))
	assert.True(t, frozen().Equal(decimal.RequireFromString("10.000001")), "frozen %s", frozen())

	// The quote endpoint applies the same rule.
	_, err = QuoteSiteWithdrawal(decimal.RequireFromString("21.12345678"), "usdt", "TRC20")
	require.Error(t, err)
	_, err = QuoteSiteWithdrawal(decimal.RequireFromString("21.1234567"), "usdt", "TRC20")
	require.Error(t, err)
	quoteBEP, err := QuoteSiteWithdrawal(decimal.RequireFromString("20"), "usdt", "BEP20")
	require.NoError(t, err)
	assert.Equal(t, "18.999999", quoteBEP.PayoutAmount.String())
	quote, err := QuoteSiteWithdrawal(decimal.RequireFromString("21.123456"), "usdt", "TRC20")
	require.NoError(t, err)
	assert.Equal(t, "20.123456", quote.PayoutAmount.String())
}

// B02/B22: the final full clearance of a formally closed site is the one withdrawal that may fall below
// the ordinary minimum and carry sub-micro decimals. The balance is debited exactly, the payout is rounded
// UP to whole six-decimal USDT, and the platform funds the difference as a separate zero-delta ledger line.
func TestSiteOwnerFinalClearanceWaivesMinimumAndRoundsUp(t *testing.T) {
	initWave1ATestOptionMap(t)
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	root := model.User{Id: 9, Username: "root_final", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&model.User{Id: 112, Username: "owner112", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	closed := model.AdtySite{Id: 22, OwnerUserId: 112, Subdomain: "s22", Status: model.AdtySiteStatusClosed}
	closing := model.AdtySite{Id: 23, OwnerUserId: 112, Subdomain: "s23", Status: model.AdtySiteStatusClosing}
	require.NoError(t, db.Create(&closed).Error)
	require.NoError(t, db.Create(&closing).Error)
	for _, id := range []int{closed.Id, closing.Id} {
		require.NoError(t, ensureAdtySiteWalletsTx(db, id))
		require.NoError(t, db.Model(&model.AdtySiteWallet{}).
			Where("site_id = ? AND kind = ?", id, model.AdtySiteWalletEarnings).
			Update("balance", decimal.RequireFromString("5.00000049")).Error)
	}
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "0.1"},
	}, root.Id)
	require.NoError(t, err)

	create := func(siteID int, key, amount, fee, payout string) (*model.AdtySiteWithdrawal, error) {
		return CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
			SiteID: siteID, OwnerID: 112, AmountUSD: decimal.RequireFromString(amount),
			Method: "usdt", Network: "TRC20", AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
			ExpectedFee: new(decimal.RequireFromString(fee)), ExpectedPayout: new(decimal.RequireFromString(payout)), IdempotencyKey: key,
		})
	}
	earnings := func(siteID int) model.AdtySiteWallet {
		var wallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).First(&wallet).Error)
		return wallet
	}

	// Not final: a part of the balance, or a site still in its notice period, keeps the ordinary minimum.
	_, err = create(closed.Id, "part", "3", "0.1", "2.9")
	require.ErrorContains(t, err, "minimum")
	_, err = create(closing.Id, "closing-full", "5.00000049", "0.1", "4.900001")
	require.Error(t, err)
	assert.True(t, earnings(closing.Id).FrozenUSD.IsZero())
	_, err = QuoteSiteWithdrawal(decimal.RequireFromString("5.00000049"), "usdt", "TRC20")
	require.Error(t, err, "the ordinary quote never waives the minimum or the six-decimal rule")
	_, err = QuoteSiteWithdrawalForOwner(closed.Id, 112, decimal.NewFromInt(3), "usdt", "TRC20")
	require.Error(t, err)

	// Final: the server confirms the amount is the owner's whole clean balance of a closed site.
	quote, err := QuoteSiteWithdrawalForOwner(closed.Id, 112, decimal.RequireFromString("5.00000049"), "usdt", "TRC20")
	require.NoError(t, err)
	assert.True(t, quote.Final)
	assert.Equal(t, "4.900001", quote.PayoutAmount.String())
	assert.Equal(t, "0.00000051", quote.PlatformSupplementUSD.String())

	_, err = create(closed.Id, "stale", "5.00000049", "0.1", "4.9")
	require.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged, "the confirmed payout must be the rounded-up one")
	assert.True(t, earnings(closed.Id).FrozenUSD.IsZero())

	wd, err := create(closed.Id, "final", "5.00000049", "0.1", "4.900001")
	require.NoError(t, err)
	assert.Equal(t, "4.900001", wd.PayoutAmount)
	assert.True(t, wd.AmountUSD.Equal(decimal.RequireFromString("5.00000049")), "the debited amount stays exact, got %s", wd.AmountUSD)
	assert.True(t, wd.PlatformSupplementUSD.Equal(decimal.RequireFromString("0.00000051")), "supplement %s", wd.PlatformSupplementUSD)
	assert.True(t, earnings(closed.Id).FrozenUSD.Equal(decimal.RequireFromString("5.00000049")))
	replay, err := create(closed.Id, "final", "5.00000049", "0.1", "4.900001")
	require.NoError(t, err)
	assert.Equal(t, wd.Id, replay.Id)

	// Paying and paying again records exactly one supplement and clears the wallet.
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(wd.Id, root.Id, 0)
	require.NoError(t, err)
	_, replayed, err := MarkAdtySiteWithdrawalPaidWithAudit(wd.Id, root.Id, "tx-final-1", "paid", 1)
	require.NoError(t, err)
	assert.False(t, replayed)
	_, replayed, err = MarkAdtySiteWithdrawalPaidWithAudit(wd.Id, root.Id, "tx-final-1", "paid", 1)
	require.NoError(t, err)
	assert.True(t, replayed)
	wallet := earnings(closed.Id)
	assert.True(t, wallet.Balance.IsZero(), "balance %s", wallet.Balance)
	assert.True(t, wallet.FrozenUSD.IsZero())
	var lines []model.AdtySiteWalletLedger
	require.NoError(t, db.Where("site_id = ? AND type = ?", closed.Id, "withdraw_platform_supplement").Find(&lines).Error)
	require.Len(t, lines, 1)
	assert.True(t, lines[0].Delta.IsZero() && lines[0].HoldDelta.IsZero(), "the supplement line must not move the wallet")
	assert.True(t, lines[0].PlatformSupplementUSD.Equal(decimal.RequireFromString("0.00000051")))
	assert.Equal(t, wd.Id, lines[0].WithdrawalId)

	// The margin refund of a closed site is always a full clearance and rounds up the same way.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", closed.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.RequireFromString("10.0000004")).Error)
	refund, err := CreateAdtySiteMarginRefund(AdtySiteWithdrawInput{
		SiteID: closed.Id, OwnerID: 112, Method: "usdt", Network: "TRC20", AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
		AmountUSD:   decimal.RequireFromString("10.0000004"),
		ExpectedFee: new(decimal.RequireFromString("0.1")), ExpectedPayout: new(decimal.RequireFromString("9.900001")), IdempotencyKey: "margin-final",
	})
	require.NoError(t, err)
	assert.Equal(t, "9.900001", refund.PayoutAmount)
	assert.True(t, refund.AmountUSD.Equal(decimal.RequireFromString("10.0000004")))
	assert.True(t, refund.PlatformSupplementUSD.Equal(decimal.RequireFromString("0.0000006")), "supplement %s", refund.PlatformSupplementUSD)
}

func TestWave1APendingNegativeBlocksReferralAndSiteInviteConvert(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyTeamMember{},
		&model.AdtyTeam{},
	)

	// Main referral user with $50 available and $30 pending negative -> can only withdraw <= $20.
	require.NoError(t, db.Create(&model.User{
		Id: 201, Username: "ref201", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		Id: 501, SiteId: 0, UserId: 201, InviteCode: "REF501",
		Status: model.ReferralAffiliateStatusApproved, WithdrawalEnabled: true, SettlementEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, OwnerId: 501, Kind: "commission",
		Balance: decimal.RequireFromString("50"), Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:501:999",
		PendingNegativeUSD: decimal.RequireFromString("30"),
	}).Error)

	svc := &ReferralService{}
	_, err := svc.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId: 201, Amount: decimal.RequireFromString("25"),
		AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "mref-over-1",
	})
	require.ErrorIs(t, err, ErrReferralInsufficient)

	// Subsite invite customer with $20 available commission and $12 pending negative -> ConvertAdtySiteInviteCommission($10) fails, $8 succeeds.
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 22, OwnerUserId: 202, Subdomain: "s22", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 22))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", 22, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.RequireFromString("20"), "frozen_usd": decimal.RequireFromString("20")}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 203, Username: "cust203", SiteId: 22, Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	commRow := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 22, InviterId: 203, InviteeId: 204, TradeNo: "SINV-203-1",
		FaceUSD: decimal.RequireFromString("200"), Rate: decimal.RequireFromString("0.1"),
		AmountUSD: decimal.RequireFromString("20"), EarningsHoldUSD: decimal.RequireFromString("20"),
		Status: model.AdtySiteCommissionAvailable, AvailableAt: time.Now().Unix() - 3600, CreatedAt: time.Now().Unix() - 3600,
	})
	require.NoError(t, db.Create(&commRow).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:22:203:204",
		PendingNegativeUSD: decimal.RequireFromString("12"),
	}).Error)

	// Both ConvertAdtySiteInviteCommission ($10 > $8) and CreateAdtySiteInviteWithdrawal ($10 > $8) must fail.
	err = ConvertAdtySiteInviteCommission(203, int64(commRow.Id), decimal.RequireFromString("10"), "cvt-over-1")
	require.Error(t, err)
	_, err = CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
		UserID: 203, SiteID: 22, Amount: decimal.RequireFromString("10"), Method: "balance", IdempotencyKey: "swd-over-1",
	})
	require.Error(t, err)

	// Converting $8 (within $20 - $12) succeeds.
	require.NoError(t, ConvertAdtySiteInviteCommission(203, int64(commRow.Id), decimal.RequireFromString("8"), "cvt-ok-1"))
}

func TestWave1AOperatingShortfallCircuitBreakerAndPartnerHold(t *testing.T) {
	initWave1ATestOptionMap(t)
	setTestPartnerFreezeDays(t, 0)
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.BillingOperation{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyWithdrawal{},
		&model.AdtyVoucher{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	now := time.Now().UTC().Unix()
	slot := "2026-12-01T10"
	rateFive := decimal.RequireFromString("5")

	require.NoError(t, db.Create(&model.User{Id: 301, Username: "ownerA", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 302, Username: "ownerB", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 303, Username: "custA", SiteId: 31, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 304, Username: "custB", SiteId: 32, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	oneDec := decimal.RequireFromString("1")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "t1", Name: "Tier 1", Enabled: true, DepositUSD: decimal.RequireFromString("100"), CostFactor: &oneDec,
	}).Error)

	// Referrer site A (id=31) and referred child site B (id=32).
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 31, OwnerUserId: 301, Subdomain: "s31", Status: model.AdtySiteStatusActive, TierCode: "t1",
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 32, OwnerUserId: 302, Subdomain: "s32", Status: model.AdtySiteStatusActive, TierCode: "t1",
		ReferrerSiteId: 31, ReferrerBoundAt: now - 7200, ReferrerRate: &rateFive,
	}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 31))
	require.NoError(t, ensureAdtySiteWalletsTx(db, 32))
	// Give site A $5 operating balance, $50 earnings, and $100 margin; create $10 operating consume shortfall + $2 positive earning event.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletOperating).
		Update("balance", decimal.RequireFromString("5")).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletEarnings).
		Update("balance", decimal.RequireFromString("50")).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": decimal.RequireFromString("100"), "required_balance": decimal.RequireFromString("100"), "cycle_tier_usd": decimal.RequireFromString("100")}).Error)

	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeOperating, SiteId: 31, UserId: 303,
		Quota: -5_000_000, AmountUSD: decimal.RequireFromString("-10"), CreatedAt: now - 600,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "op-a-1", SiteId: 31, SiteOwnerUserId: 301, UserId: 303, Day: "2026-12-01",
		Quota: 6_000_000, Markup: 1.2, CostFactor: 1.0, CreatedAt: now - 600,
	}).Error)

	// Step 1 on site A triggers operating_shortfall -> caps op debit to $5, writes site-level disposition (OrderRef="", AccountId=0),
	// sets SettleHoldReason="operating_shortfall", and holds positive earning event unprojected.
	_, err := settleAdtySiteHourStep1(31, slot, now, now)
	require.NoError(t, err)

	var siteA model.AdtySite
	require.NoError(t, db.First(&siteA, 31).Error)
	assert.Equal(t, AdtyAnomalyOperatingShortfall, siteA.SettleHoldReason)

	var disp model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ?", AdtyAnomalyOperatingShortfall, 31).First(&disp).Error)
	assert.Equal(t, "", disp.OrderRef)
	assert.Equal(t, 0, disp.AccountId)
	assert.Equal(t, "5.00000000", disp.Difference)

	var evA model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "op-a-1").First(&evA).Error)
	assert.False(t, evA.Projected, "positive spread event must stay unprojected while held")

	// All 3 owner exits must reject with ErrAdtySiteSettlementHeld.
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"}}, 1)
	require.NoError(t, err)
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: 31, OwnerID: 301, AmountUSD: decimal.RequireFromString("20"),
		Method: "usdt", Network: "TRC20", AccountNo: "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
		ExpectedRate: decimal.RequireFromString("1"), IdempotencyKey: "held-wd-1",
	})
	require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)
	require.ErrorIs(t, TransferAdtyEarningToMargin(31, 301, decimal.RequireFromString("10"), "held-e2m-1"), ErrAdtySiteSettlementHeld)
	_, err = IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId: 301, Purpose: model.AdtyVoucherPurposeSiteCustomer, SiteId: 31,
		AmountUSD: decimal.RequireFromString("10"), Reason: "held", IntentKey: "held-vch-1",
	})
	require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)

	// GAP-P0-03: Child site B settles an earning event -> 5% partner commission MUST NOT credit held referrer site A.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "op-b-1", SiteId: 32, SiteOwnerUserId: 302, UserId: 304, Day: "2026-12-01",
		Quota: 50_000_000, Markup: 1.0, CostFactor: 1.0, CreatedAt: now - 600,
	}).Error)
	step1B, err := settleAdtySiteHourStep1(32, slot, now, now)
	require.NoError(t, err)
	assert.True(t, step1B.Settled)
	assert.False(t, step1B.PartnerSettled, "partner payout to held referrer must be blocked")

	var earnA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.RequireFromString("50")), "held referrer earnings must remain unchanged, got %s", earnA.Balance)

	// Non-Root admin cannot resume settlement, and even Root must resolve the open
	// operating_shortfall anomaly disposition before resuming (R5-P1-08).
	_, _, err = ResumeAdtySiteSettlementWithAuditForActor(31, 2, common.RoleAdminUser, false, time.Unix(now+3600, 0))
	require.ErrorIs(t, err, model.ErrUserQuotaPermission)
	_, _, err = ResumeAdtySiteSettlementWithAuditForActor(31, 1, common.RoleRootUser, false, time.Unix(now+3600, 0))
	require.ErrorIs(t, err, ErrAdtySiteShortfallUnresolved)

	// Once Root resolves the operating_shortfall disposition and resumes site A settlement,
	// deferred partner commission ($100 * 5% = $5) reconciles cleanly.
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("id = ?", disp.Id).Update("status", "resolved").Error)
	_, _, err = ResumeAdtySiteSettlementWithAuditForActor(31, 1, common.RoleRootUser, false, time.Unix(now+3600, 0))
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletEarnings).First(&earnA).Error)
	// Initial $50 + $2 (op-a-1: 12 USD / 1.2 = 10 supply => 2 spread) + $5 (partner 5% of $100 supply) = $57.
	assert.True(t, earnA.Balance.Equal(decimal.RequireFromString("57")), "expected $57 after resume reconciliation, got %s", earnA.Balance)
}

func TestWave1ASiteCloseBlockerResidualNegativeAndOperatingShortfall(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyVoucher{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamInvite{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyGiftFulfillment{},
		&model.AdtySiteDomain{},
		&model.AdtySitePrice{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyOutboxDelivery{},
		&model.AdtyTelegramBinding{},
		&model.ReferralCommission{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	now := time.Now().UTC().Unix()
	require.NoError(t, db.Create(&model.User{Id: 401, Username: "owner401", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 402, Username: "cust402", SiteId: 41, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 5_000_000}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 41, OwnerUserId: 401, Subdomain: "s41", Status: model.AdtySiteStatusClosing, CloseExecuteAt: now - 10,
	}).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, 41))
	site41ID := 41
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId: 402, SiteId: &site41ID, Kind: model.AdtyFundBatchKindPrincipal, Source: "pay-402",
		Original: 5_000_000, Remaining: 5_000_000,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "PAY-41-ORPH", UserId: 402, SiteId: 41, Provider: "epay", Status: common.TopUpStatusPending,
	}).Error)

	// Operating balance $4 < migrated principal $10 => close must record operating_shortfall anomaly instead of silent truncation.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletOperating).
		Update("balance", decimal.RequireFromString("4")).Error)
	// Earnings $15 ($5 frozen -> $10 available), Margin $50 ($30 frozen -> $20 unencumbered), PendingNegativeUSD = $45:
	// Close settles $10 from earnings + $20 from unencumbered margin (preserving $30 margin frozen), leaving $15 uncovered + open anomaly.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.RequireFromString("15"), "frozen_usd": decimal.RequireFromString("5")}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": decimal.RequireFromString("50"), "frozen_usd": decimal.RequireFromString("30")}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:41", PendingNegativeUSD: decimal.RequireFromString("45"),
	}).Error)

	// 1) Pre-close blocker rejects while pending_review orphan exists.
	require.NoError(t, db.Create(&model.PaymentOrphanEvent{
		Provider: "epay", EventID: "orph-41-1", EventType: "payment_callback", ReferenceID: "PAY-41-ORPH", Status: model.PaymentOrphanStatusPendingReview,
	}).Error)
	require.ErrorIs(t, ExecuteAdtySiteClose(41, now), ErrAdtySiteCloseBlocked)

	// Resolve orphan -> close proceeds.
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("event_id = ?", "orph-41-1").Update("status", model.PaymentOrphanStatusDismissed).Error)
	require.NoError(t, ExecuteAdtySiteClose(41, now))

	var closedSite model.AdtySite
	require.NoError(t, db.First(&closedSite, 41).Error)
	assert.Equal(t, model.AdtySiteStatusClosed, closedSite.Status)

	// Verify earnings deducted $10 (balance $5 == frozen $5), margin deducted $20 (balance $30 == frozen $30, frozen never pierced).
	var earnW, marginW, opW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletEarnings).First(&earnW).Error)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletMargin).First(&marginW).Error)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 41, model.AdtySiteWalletOperating).First(&opW).Error)
	assert.True(t, earnW.Balance.Equal(decimal.RequireFromString("5")), "earn=%s", earnW.Balance)
	assert.True(t, marginW.Balance.Equal(decimal.RequireFromString("30")), "margin=%s", marginW.Balance)
	assert.True(t, marginW.FrozenUSD.Equal(decimal.RequireFromString("30")), "margin frozen=%s", marginW.FrozenUSD)
	assert.True(t, opW.Balance.IsZero(), "op=%s", opW.Balance)

	// Residual negative offset reduced from $45 to $15.
	var offset model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, "site:41").First(&offset).Error)
	assert.True(t, offset.PendingNegativeUSD.Equal(decimal.RequireFromString("15")), "offset=%s", offset.PendingNegativeUSD)

	// Both operating_shortfall ($6) and uncovered residual negative ($15) anomalies recorded.
	var opAnomaly, negAnomaly model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND ref = ?", AdtyAnomalyOperatingShortfall, "site:41:close").First(&opAnomaly).Error)
	assert.Equal(t, "6.00000000", opAnomaly.Difference)
	require.NoError(t, db.Where("kind = ? AND ref = ?", AdtyAnomalyBalanceLedgerGap, "site:41:close-negative").First(&negAnomaly).Error)
	assert.Equal(t, "15.00000000", negAnomaly.Difference)
}
