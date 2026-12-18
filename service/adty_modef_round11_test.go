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

func TestModeF_R11_01_SitePartnerLinkedRefundTargetsOriginalRowFirstAndPreventsOverDebit(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.BillingOperation{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
		&model.AdtySiteEarningDaily{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.Log{},
	)
	setTestPartnerFreezeDays(t, 7)

	root := model.User{Id: 11001, Username: "r11_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerP := model.User{Id: 11002, Username: "r11_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 11003, Username: "r11_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	customer := model.User{Id: 11004, Username: "r11_cust_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 11102}
	for _, u := range []model.User{root, ownerP, ownerC, customer} {
		require.NoError(t, db.Create(&u).Error)
	}

	base := time.Date(2026, 12, 10, 1, 0, 0, 0, time.UTC)
	rate5 := decimal.NewFromInt(5)
	parent := model.AdtySite{Id: 11101, Subdomain: "r11-parent", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{
		Id: 11102, Subdomain: "r11-child", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerRate: &rate5,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))
	// Referrer P starts with $100 of its OWN unrelated earnings.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)

	// 1 unit = 500,000 quota ($1). Supply = $200 => 100,000,000 quota at cost_factor=1.
	const supply200Quota = int(200 * common.FixedQuotaPerUnit)
	slot1 := base.Format("2006-01-02T15")
	slot2 := base.Add(time.Hour).Format("2006-01-02T15")
	slot3 := base.Add(2 * time.Hour).Format("2006-01-02T15")
	slot5 := base.Add(4 * time.Hour).Format("2006-01-02T15")

	// Hour 1: S1 ($200 supply -> comm1 $10 pending)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r11-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: customer.Id,
		Quota: supply200Quota, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r11-s1"}, base.Add(time.Hour).Unix())
		return err
	}))

	// Hour 2: S2 ($200 supply -> comm2 $10 pending)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r11-s2", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: customer.Id,
		Quota: supply200Quota, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot2, Projected: true, CreatedAt: base.Add(time.Hour + time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot2, []string{"r11-s2"}, base.Add(2*time.Hour).Unix())
		return err
	}))

	comm1, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot1)
	require.NoError(t, err)
	comm2, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot2)
	require.NoError(t, err)
	require.Equal(t, model.ReferralCommissionStatusPending, comm1.Status)
	require.Equal(t, model.ReferralCommissionStatusPending, comm2.Status)
	require.Equal(t, "10", comm1.CommissionAmount.String())
	require.Equal(t, "10", comm2.CommissionAmount.String())

	// Hour 3: R1 refunds S1 (-$200). MUST cancel comm1 ITSELF, leaving comm2 untouched!
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r11-r1", RootOperationKey: "r11-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: customer.Id,
		Quota: -supply200Quota, Markup: 1, CostFactor: 1, Day: base.Add(2 * time.Hour).Format(time.DateOnly),
		HourSlot: slot3, Projected: true, CreatedAt: base.Add(2*time.Hour + time.Minute).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{
			Version: 1, SourcesKnown: true,
			Sources: []model.AdtyPartnerRefundSource{{OperationKey: "r11-s1", Quota: int64(supply200Quota)}},
		}},
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot3, []string{"r11-r1"}, base.Add(3*time.Hour).Unix())
		return err
	}))

	require.NoError(t, db.First(&comm1, comm1.Id).Error)
	require.NoError(t, db.First(&comm2, comm2.Id).Error)
	assert.Equal(t, "settled", comm1.Status, "R1 must cancel comm1 itself")
	assert.Equal(t, "10", comm1.ClawedUSD.String())
	assert.True(t, comm1.RefundableCommissionUSD.IsZero())
	assert.Equal(t, model.ReferralCommissionStatusPending, comm2.Status, "clean comm2 must stay pending (no freeze bypass or destruction)")
	assert.True(t, comm2.ClawedUSD.IsZero())
	assert.Equal(t, "10", comm2.RefundableCommissionUSD.String())

	// Hour 4: Void pending commissions (Stop with VoidPending -> voids comm2 cleanly, cannot touch settled comm1).
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, vErr := voidPendingPartnerCommissionRowTx(tx, comm2)
		return vErr
	}))
	require.NoError(t, db.First(&comm2, comm2.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusVoid, comm2.Status)
	assert.True(t, comm2.RefundableCommissionUSD.IsZero())

	// Hour 5: R2 refunds S2 (-$200). Must NOT debit P's own $100 earnings wallet or create phantom debt!
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r11-r2", RootOperationKey: "r11-s2", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: customer.Id,
		Quota: -supply200Quota, Markup: 1, CostFactor: 1, Day: base.Add(4 * time.Hour).Format(time.DateOnly),
		HourSlot: slot5, Projected: true, CreatedAt: base.Add(4*time.Hour + time.Minute).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{
			Version: 1, SourcesKnown: true,
			Sources: []model.AdtyPartnerRefundSource{{OperationKey: "r11-s2", Quota: int64(supply200Quota)}},
		}},
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot5, []string{"r11-r2"}, base.Add(5*time.Hour).Unix())
		return err
	}))

	var parentWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&parentWallet).Error)
	assert.Equal(t, "100", parentWallet.Balance.String(), "referrer's own $100 earnings must never be over-debited")
	pendingNeg, err := adtySiteOwnerPendingNegativeTx(db, parent.Id, false)
	require.NoError(t, err)
	assert.True(t, pendingNeg.IsZero(), "no phantom negative offset debt may be created")
}

func TestModeF_R11_01_MainReferralAndSiteInviteLinkedRefundTargetOriginalRowFirst(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
	)

	// --- Part A: main_referral ---
	aff := model.ReferralAffiliate{Id: 11201, UserId: 11211, SettlementEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	acct := model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id), Kind: "commission",
		Balance: decimal.NewFromInt(10), PendingUSD: decimal.NewFromInt(20),
	}
	require.NoError(t, db.Create(&acct).Error)
	ref10a, ref10b, ref10c := decimal.NewFromInt(10), decimal.NewFromInt(10), decimal.NewFromInt(10)
	c0 := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: aff.Id, AffiliateUserId: 11211, InviteeUserId: 11212,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "consume:s0", Status: model.ReferralCommissionStatusAvailable,
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10), RefundableCommissionUSD: &ref10a,
	}
	c1 := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: aff.Id, AffiliateUserId: 11211, InviteeUserId: 11212,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "consume:s1", Status: model.ReferralCommissionStatusRiskHeld,
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10), RefundableCommissionUSD: &ref10b,
	}
	c2 := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: aff.Id, AffiliateUserId: 11211, InviteeUserId: 11212,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "consume:s2", Status: model.ReferralCommissionStatusPending,
		Rate: decimal.NewFromInt(10), CommissionAmount: decimal.NewFromInt(10), RefundableCommissionUSD: &ref10c,
	}
	for _, row := range []*model.ReferralCommission{&c0, &c1, &c2} {
		require.NoError(t, db.Create(row).Error)
	}

	// Linked refund of s1 MUST cancel c1 (risk_held) itself, NOT c2 (pending).
	batch1 := &referralConsumeBatch{byTrade: map[string]decimal.Decimal{"consume:s1": decimal.NewFromInt(10)}}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		locked := []model.ReferralCommission{c0, c1, c2}
		rawComm, targets, err := batch1.reversePostedCommissionsWithTargetsTx(tx, locked, decimal.NewFromInt(30))
		require.NoError(t, err)
		require.Equal(t, "-10", rawComm.String())
		accView, err := lockReferralAccountTx(tx, aff.Id)
		require.NoError(t, err)
		rem, err := clawBackUnreleasedMainReferralCommissionsTx(tx, accView, locked, rawComm.Abs(), "consume:r1", "2026-12-18T01", "b1", targets)
		require.NoError(t, err)
		assert.True(t, rem.IsZero())
		return nil
	}))

	require.NoError(t, db.First(&c1, c1.Id).Error)
	require.NoError(t, db.First(&c2, c2.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusClawedBack, c1.Status, "refund of s1 must claw c1 itself")
	assert.True(t, c1.RefundableCommissionUSD.IsZero())
	assert.Equal(t, model.ReferralCommissionStatusPending, c2.Status, "clean c2 must stay pending")
	assert.Equal(t, "10", c2.CommissionAmount.String())
	assert.Equal(t, "10", c2.RefundableCommissionUSD.String())

	// --- Part B: site_invite ---
	site := model.AdtySite{Id: 11250, Subdomain: "r11-inv", OwnerUserId: 11251, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(100), "frozen_usd": decimal.NewFromInt(10)}).Error)

	sRef1, sRef2 := decimal.NewFromInt(10), decimal.NewFromInt(10)
	sc1 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 11261, InviteeId: 11262, TradeNo: "site_invite_legacy:s1",
		Status: model.AdtySiteCommissionRiskHeld, AmountUSD: decimal.NewFromInt(10),
	})
	sc1.RefundableCommissionUSD = &sRef1
	sc2 := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 11261, InviteeId: 11262, TradeNo: "site_invite_legacy:s2",
		Status: model.AdtySiteCommissionCovered, AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10),
	})
	sc2.RefundableCommissionUSD = &sRef2
	require.NoError(t, db.Create(&sc1).Error)
	require.NoError(t, db.Create(&sc2).Error)

	sBatch := &referralConsumeBatch{byTrade: map[string]decimal.Decimal{"site_invite_legacy:s1": decimal.NewFromInt(10)}}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		locked := []model.ReferralCommission{sc1, sc2}
		rawComm, targets, err := sBatch.reversePostedCommissionsWithTargetsTx(tx, locked, decimal.NewFromInt(20))
		require.NoError(t, err)
		require.Equal(t, "-10", rawComm.String())
		rem, _, err := clawBackUnreleasedSiteInviteCommissionsTx(tx, &site, locked, rawComm.Abs(), time.Now().Unix(), "r11-si", targets)
		require.NoError(t, err)
		assert.True(t, rem.IsZero())
		return nil
	}))
	require.NoError(t, db.First(&sc1, sc1.Id).Error)
	require.NoError(t, db.First(&sc2, sc2.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, sc1.Status, "linked refund of s1 must claw sc1 itself")
	assert.Equal(t, model.AdtySiteCommissionCovered, sc2.Status, "clean covered sc2 must stay intact")
	assert.Equal(t, "10", sc2.EarningsHoldUSD.String())
}

func TestModeF_R11_02_ReferralAndSiteInviteWithdrawalsBlockOrderAndInviteeReviewingAnomalies(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.Log{},
	)

	// --- Main referral ---
	root := model.User{Id: 11301, Username: "r11_w_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	affUser := model.User{Id: 11302, Username: "r11_w_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	invitee := model.User{Id: 11303, Username: "r11_w_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{root, affUser, invitee} {
		require.NoError(t, db.Create(&u).Error)
	}
	aff := model.ReferralAffiliate{Id: 11310, UserId: affUser.Id, Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true, WithdrawalEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id), Kind: "commission",
		Balance: decimal.NewFromInt(20), FrozenUSD: decimal.NewFromInt(10),
	}).Error)
	comm := model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: aff.Id, AffiliateUserId: affUser.Id, InviteeUserId: invitee.Id,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "ORDER-R11-REV-1",
		Status: model.ReferralCommissionStatusAvailable, CommissionAmount: decimal.NewFromInt(30),
	}
	require.NoError(t, db.Create(&comm).Error)

	// Pre-existing pending & approved main withdrawals pointing to comm.
	pendingW := model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainMainReferral, SiteId: 0, UserId: affUser.Id, AffiliateId: aff.Id,
		RequestedUSD: decimal.NewFromInt(10), AmountUSD: decimal.NewFromInt(10), NetUSD: decimal.NewFromInt(10),
		Method: model.ReferralWithdrawToUSDT, Network: "TRC20", AccountNo: "TTestAddr1234567890123456789012345",
		Rate: "1", PayoutAmount: "10.000000", Status: model.ReferralWithdrawalStatusPending,
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{{Id: 1, CommissionId: int64(comm.Id), AmountUSD: decimal.NewFromInt(10), Status: model.ReferralWithdrawalItemStatusFrozen}},
	}
	approvedW := pendingW
	approvedW.Status = model.ReferralWithdrawalStatusApproved
	require.NoError(t, db.Create(&pendingW).Error)
	require.NoError(t, db.Create(&approvedW).Error)

	for _, tc := range []struct {
		name string
		disp model.AdtyAnomalyDisposition
	}{
		{
			name: "order_scoped_reviewing",
			disp: model.AdtyAnomalyDisposition{
				Kind: "external_reversal_shortfall", SiteId: 0, AccountId: 0, OrderRef: "ORDER-R11-REV-1",
				Ref: "r11-order-rev", Status: "reviewing",
			},
		},
		{
			name: "invitee_scoped_reviewing",
			disp: model.AdtyAnomalyDisposition{
				Kind: "balance_ledger_gap", SiteId: 0, AccountId: invitee.Id, OrderRef: "",
				Ref: "r11-invitee-rev", Status: "reviewing",
			},
		},
	} {
		t.Run("main/"+tc.name, func(t *testing.T) {
			require.NoError(t, db.Where("1 = 1").Delete(&model.AdtyAnomalyDisposition{}).Error)
			require.NoError(t, db.Create(&tc.disp).Error)

			_, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
				UserId: affUser.Id, Amount: decimal.NewFromInt(5),
				AccountType: model.ReferralWithdrawToBalance, IdempotencyKey: "r11-create-" + tc.name,
			})
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "CreateWithdrawal must block %s", tc.name)

			err = Referral.ReviewWithdrawalForActor(int(pendingW.Id), root.Id, common.RoleRootUser, false, true, "ok", "127.0.0.1", "test")
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "ReviewWithdrawal(approve) must block %s", tc.name)

			err = Referral.MarkWithdrawalPaidForActor(int(approvedW.Id), root.Id, common.RoleRootUser, false, "txhash-"+tc.name, "", "ok", "127.0.0.1", "test")
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "MarkWithdrawalPaid must block %s", tc.name)
		})
	}

	// --- Site invite ---
	owner := model.User{Id: 11351, Username: "r11_si_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	siteInviter := model.User{Id: 11352, Username: "r11_si_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 11360}
	siteInvitee := model.User{Id: 11353, Username: "r11_si_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 11360}
	for _, u := range []model.User{owner, siteInviter, siteInvitee} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 11360, Subdomain: "r11-si-w", OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(100), "frozen_usd": decimal.NewFromInt(30)}).Error)

	siComm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: siteInviter.Id, InviteeId: siteInvitee.Id, TradeNo: "SITE-ORDER-R11-1",
		Status: model.AdtySiteCommissionAvailable, AmountUSD: decimal.NewFromInt(30), CoveredUSD: decimal.NewFromInt(30),
		EarningsHoldUSD: decimal.NewFromInt(30), FrozenUSD: decimal.NewFromInt(10),
		AvailableAt: time.Now().Unix() - 60,
	})
	require.NoError(t, db.Create(&siComm).Error)

	siPending := model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainSiteInvite, SiteId: site.Id, UserId: siteInviter.Id,
		RequestedUSD: decimal.NewFromInt(10), AmountUSD: decimal.NewFromInt(10), NetUSD: decimal.NewFromInt(10),
		Method: "usdt", Network: "TRC20", AccountNo: "TTestAddr1234567890123456789012345",
		Rate: "1", PayoutAmount: "10.000000", Status: model.AdtySiteInviteWithdrawPending,
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{{Id: 1, CommissionId: int64(siComm.Id), AmountUSD: decimal.NewFromInt(10), Status: model.AdtySiteInviteWithdrawItemFrozen}},
	}
	siApproved := siPending
	siApproved.Status = model.AdtySiteInviteWithdrawApproved
	require.NoError(t, db.Create(&siPending).Error)
	require.NoError(t, db.Create(&siApproved).Error)

	for _, tc := range []struct {
		name string
		disp model.AdtyAnomalyDisposition
	}{
		{
			name: "order_scoped_reviewing",
			disp: model.AdtyAnomalyDisposition{
				Kind: "external_reversal_shortfall", SiteId: site.Id, AccountId: 0, OrderRef: "SITE-ORDER-R11-1",
				Ref: "r11-si-order-rev", Status: "reviewing",
			},
		},
		{
			name: "invitee_scoped_reviewing",
			disp: model.AdtyAnomalyDisposition{
				Kind: "balance_ledger_gap", SiteId: site.Id, AccountId: siteInvitee.Id, OrderRef: "",
				Ref: "r11-si-invitee-rev", Status: "reviewing",
			},
		},
	} {
		t.Run("site_invite/"+tc.name, func(t *testing.T) {
			require.NoError(t, db.Where("1 = 1").Delete(&model.AdtyAnomalyDisposition{}).Error)
			require.NoError(t, db.Create(&tc.disp).Error)

			err := ConvertAdtySiteInviteCommission(siteInviter.Id, int64(siComm.Id), decimal.NewFromInt(5), "r11-cvt-"+tc.name)
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "ConvertAdtySiteInviteCommission must block %s", tc.name)

			_, err = CreateAdtySiteInviteWithdrawal(AdtySiteInviteWithdrawalInput{
				UserID: siteInviter.Id, SiteID: site.Id, Amount: decimal.NewFromInt(5),
				Method: "balance", IdempotencyKey: "r11-si-create-" + tc.name,
			})
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "CreateAdtySiteInviteWithdrawal must block %s", tc.name)

			_, _, err = reviewSiteInviteWithdrawalWithAudit(owner.Id, 0, false, siPending.Id, true, "ok", false, model.AdtySiteInviteWithdrawPending, "127.0.0.1", "test")
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "site invite approve must block %s", tc.name)

			_, _, err = paySiteInviteWithdrawalWithAudit(owner.Id, 0, false, siApproved.Id, "txhash-si-"+tc.name, "", false, "127.0.0.1", "test")
			assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted, "site invite payout must block %s", tc.name)
		})
	}
}
