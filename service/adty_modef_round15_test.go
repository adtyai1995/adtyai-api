package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R15_03_VoidSlotPositiveSaleDoesNotOffsetRefundClawback(t *testing.T) {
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
	)
	setTestPartnerFreezeDays(t, 0)

	root := model.User{Id: 15301, Username: "r15_3_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerP := model.User{Id: 15302, Username: "r15_3_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 15303, Username: "r15_3_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 15304, Username: "r15_3_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 15312}
	for _, u := range []model.User{root, ownerP, ownerC, cust} {
		require.NoError(t, db.Create(&u).Error)
	}

	base := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	rate10 := decimal.NewFromInt(10)
	parent := model.AdtySite{Id: 15311, Subdomain: "r15-3-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{
		Id: 15312, Subdomain: "r15-3-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerRate: &rate10,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	const q = int(common.FixedQuotaPerUnit)
	slot0 := base.Format("2006-01-02T15")
	slot1 := base.Add(time.Hour).Format("2006-01-02T15")

	// H0 (freeze=0): S1 ($100 supply -> +$10 immediately credited to parent's earnings wallet).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-3-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 100 * q, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		HourSlot: slot0, Projected: true, CreatedAt: base.Add(time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot0, []string{"r15-3-s1"}, base.Add(time.Hour).Unix())
		return err
	}))

	// H1 (freeze=7): S2 ($20 supply -> +$2 pending), then Root voids C1 -> status='void'.
	setTestPartnerFreezeDays(t, 7)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-3-s2", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 20 * q, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r15-3-s2"}, base.Add(time.Hour+10*time.Minute).Unix())
		return err
	}))
	c1, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot1)
	require.NoError(t, err)
	_, err = VoidAdtySitePartnerCommissionWithAudit(int64(c1.Id), root.Id, "void H1")
	require.NoError(t, err)

	// Later in voided H1: unpaid positive sale S3 (+$40 supply -> +$4 unpaid) AND refund R1 of S1 (-$30 supply -> -$3).
	// Unpaid S3 MUST NOT offset R1's -$3 clawback!
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-3-s3", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 40 * q, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + 20*time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-3-r1", RootOperationKey: "r15-3-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: -30 * q, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + 21*time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r15-3-s3", "r15-3-r1"}, base.Add(2*time.Hour).Unix())
		return err
	}))

	var earnW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	assert.Equal(t, "7", earnW.Balance.String(), "R1's full $3 clawback must be collected from earnings wallet ($10 - $3 = $7)")
	c0, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot0)
	require.NoError(t, err)
	assert.Equal(t, "7", c0.RefundableCommissionUSD.String())
}

func TestModeF_R15_04_CrossHourPendingClawPreservesConservationAndFreezeWindow(t *testing.T) {
	runCase := func(t *testing.T, saleH1Dollars int, expectC1Comm string) {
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
		)
		setTestPartnerFreezeDays(t, 7)

		root := model.User{Id: 15401, Username: "r15_4_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
		ownerP := model.User{Id: 15402, Username: "r15_4_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
		ownerC := model.User{Id: 15403, Username: "r15_4_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
		cust := model.User{Id: 15404, Username: "r15_4_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 15412}
		for _, u := range []model.User{root, ownerP, ownerC, cust} {
			require.NoError(t, db.Create(&u).Error)
		}

		base := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		rate10 := decimal.NewFromInt(10)
		parent := model.AdtySite{Id: 15411, Subdomain: "r15-4-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusActive}
		child := model.AdtySite{
			Id: 15412, Subdomain: "r15-4-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
			ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerRate: &rate10,
		}
		require.NoError(t, db.Create(&parent).Error)
		require.NoError(t, db.Create(&child).Error)
		require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
		require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))
		// Pre-fund parent's unrelated earnings balance to detect any false over-debit.
		require.NoError(t, db.Model(&model.AdtySiteWallet{}).
			Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).
			Update("balance", decimal.NewFromInt(100)).Error)

		const q = int(common.FixedQuotaPerUnit)
		slot0 := base.Format("2006-01-02T15")
		slot1 := base.Add(time.Hour).Format("2006-01-02T15")
		slot2 := base.Add(2 * time.Hour).Format("2006-01-02T15")

		// H0: S1 ($100 -> C0 pending $10).
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: "r15-4-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
			Quota: 100 * q, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
			HourSlot: slot0, Projected: true, CreatedAt: base.Add(time.Minute).Unix(),
		}).Error)
		t0Settle := base.Add(time.Hour).Unix()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot0, []string{"r15-4-s1"}, t0Settle)
			return err
		}))

		// H1: R1 refunds $50 of S1 (-$5 targeting pending C0) AND new sale S3 ($saleH1Dollars -> +$saleH1Dollars/10).
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: "r15-4-s3", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
			Quota: saleH1Dollars * q, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
			HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + time.Minute).Unix(),
		}).Error)
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: "r15-4-r1", RootOperationKey: "r15-4-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
			Quota: -50 * q, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
			HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + 2*time.Minute).Unix(),
		}).Error)
		t1Settle := base.Add(2 * time.Hour).Unix()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r15-4-s3", "r15-4-r1"}, t1Settle)
			return err
		}))

		c0, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot0)
		require.NoError(t, err)
		c1, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot1)
		require.NoError(t, err)

		// Per-row conservation: C0 clawed $5 -> unreleased=$5, refundable=$5; C1 pending -> unreleased=S3_comm, refundable=S3_comm!
		s3Comm := decimal.NewFromInt(int64(saleH1Dollars)).Div(decimal.NewFromInt(10))
		assert.Equal(t, "5", c0.ClawedUSD.String())
		assert.Equal(t, "5", c0.CommissionAmount.Sub(c0.OffsetAppliedUSD).Sub(c0.CreditedUSD).Sub(c0.ClawedUSD).String())
		assert.Equal(t, "5", c0.RefundableCommissionUSD.String())
		assert.Equal(t, model.ReferralCommissionStatusPending, c1.Status)
		assert.Equal(t, expectC1Comm, c1.CommissionAmount.String())
		assert.Equal(t, "-5", c1.OffsetAppliedUSD.String())
		assert.Equal(t, s3Comm.String(), c1.CommissionAmount.Sub(c1.OffsetAppliedUSD).Sub(c1.CreditedUSD).Sub(c1.ClawedUSD).String())
		assert.Equal(t, s3Comm.String(), c1.RefundableCommissionUSD.String())

		// Void both C0 and C1 before freeze expires -> both drop to refundable=$0, ZERO cash earned.
		_, err = VoidAdtySitePartnerCommissionWithAudit(int64(c0.Id), root.Id, "void C0")
		require.NoError(t, err)
		_, err = VoidAdtySitePartnerCommissionWithAudit(int64(c1.Id), root.Id, "void C1")
		require.NoError(t, err)
		require.NoError(t, db.First(&c0, c0.Id).Error)
		require.NoError(t, db.First(&c1, c1.Id).Error)
		assert.True(t, c0.RefundableCommissionUSD.IsZero())
		assert.True(t, c1.RefundableCommissionUSD.IsZero())

		// H2: Refund S3 in full -> MUST NOT debit parent's unrelated $100 earnings wallet or create debt!
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: "r15-4-r3", RootOperationKey: "r15-4-s3", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
			Quota: -saleH1Dollars * q, Markup: 1, CostFactor: 1, Day: base.Add(2 * time.Hour).Format(time.DateOnly),
			HourSlot: slot2, Projected: true, CreatedAt: base.Add(2*time.Hour + time.Minute).Unix(),
		}).Error)
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot2, []string{"r15-4-r3"}, base.Add(3*time.Hour).Unix())
			return err
		}))

		var earnW model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
		assert.Equal(t, "100", earnW.Balance.String(), "unrelated earnings wallet must never be debited when $0 commission was earned")
	}

	t.Run("subcase_A_new_sale_larger_than_refund", func(t *testing.T) { runCase(t, 60, "1") })
	t.Run("subcase_B_new_sale_smaller_than_refund", func(t *testing.T) { runCase(t, 40, "-1") })
}

func TestModeF_R15_05_DeferredChildNegativeBlocksClearanceAndReconcilesOnAnomalyClose(t *testing.T) {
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
		&model.AdtyNotificationPublication{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	setTestPartnerFreezeDays(t, 0)

	root := model.User{Id: 15501, Username: "r15_5_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerP := model.User{Id: 15502, Username: "r15_5_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 15503, Username: "r15_5_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 15504, Username: "r15_5_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 15512}
	for _, u := range []model.User{root, ownerP, ownerC, cust} {
		require.NoError(t, db.Create(&u).Error)
	}

	base := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	rate10 := decimal.NewFromInt(10)
	closeAt := base.Add(2 * time.Hour).Unix()
	parent := model.AdtySite{Id: 15511, Subdomain: "r15-5-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusClosed, ClosedAt: closeAt}
	child := model.AdtySite{
		Id: 15512, Subdomain: "r15-5-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerStoppedAt: closeAt, ReferrerRate: &rate10,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	const q = int(common.FixedQuotaPerUnit)
	slot0 := base.Format("2006-01-02T15")
	slot1 := base.Add(3 * time.Hour).Format("2006-01-02T15")

	// Pre-close sale settled to parent ($100 -> +$10 credited to parent's earnings wallet).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-5-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 100 * q, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		HourSlot: slot0, Projected: true, CreatedAt: base.Add(time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot0, []string{"r15-5-s1"}, base.Add(time.Hour).Unix())
		return err
	}))

	// Open a reviewing anomaly on parent site -> causes post-close refund R1 of S1 to defer with projected=true, partner_accounting.settled=false.
	anom := model.AdtyAnomalyDisposition{
		Kind: "manual_check", Ref: "r15-5-anom", SiteId: parent.Id, AccountId: ownerP.Id,
		OrderRef: fmt.Sprintf("%s:%d:%d", slot1, parent.Id, child.Id), Status: "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-5-r1", RootOperationKey: "r15-5-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: -50 * q, Markup: 1, CostFactor: 1, Day: base.Add(3 * time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(3*time.Hour + time.Minute).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}},
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ok, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r15-5-r1"}, base.Add(4*time.Hour).Unix())
		require.NoError(t, err)
		assert.False(t, ok, "reviewing anomaly must defer negative partner clawback")
		return nil
	}))

	// Guard MUST detect this projected=true deferred negative child event!
	blocked, err := model.HasAdtyEligibleUnprojectedChildNegativesTx(db, []int{parent.Id})
	require.NoError(t, err)
	assert.True(t, blocked, "deferred projected=true unsettled child negative must block margin refund and owner deletion")

	// Closing the reviewing anomaly must automatically reconcile the deferred negative clawback!
	_, err = ReviewAdtyAnomalyDispositionWithAudit(anom.Id, root.Id, "closed", "resolved review")
	require.NoError(t, err)

	blockedAfter, err := model.HasAdtyEligibleUnprojectedChildNegativesTx(db, []int{parent.Id})
	require.NoError(t, err)
	assert.False(t, blockedAfter, "once deferred negative settles on anomaly close, guard must clear")
	var earnW model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&earnW).Error)
	assert.Equal(t, "5", earnW.Balance.String(), "deferred -$5 partner clawback must be collected on anomaly close")
}

func TestModeF_R15_06_ChildPositiveGuardAndDeletedOwnerFreezeGuard(t *testing.T) {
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
	)
	setTestPartnerFreezeDays(t, 7)

	ownerP := model.User{Id: 15602, Username: "r15_6_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 15603, Username: "r15_6_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 15604, Username: "r15_6_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 15612}
	for _, u := range []model.User{ownerP, ownerC, cust} {
		require.NoError(t, db.Create(&u).Error)
	}

	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	rate10 := decimal.NewFromInt(10)
	stopAt := base.Add(30 * time.Minute).Unix()
	parent := model.AdtySite{Id: 15611, Subdomain: "r15-6-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusClosed, ClosedAt: base.Add(time.Hour).Unix()}
	child := model.AdtySite{
		Id: 15612, Subdomain: "r15-6-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerStoppedAt: stopAt, ReferrerRate: &rate10,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	const q = int(common.FixedQuotaPerUnit)
	// Pre-stop unprojected positive sale on stopped child site MUST block owner deletion AND be discovered by close-flush helper.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r15-6-prestop", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 50 * q, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		Projected: false, CreatedAt: base.Add(10 * time.Minute).Unix(),
	}).Error)

	hasPos, err := model.HasAdtyEligibleUnsettledChildPositivesTx(db, []int{parent.Id})
	require.NoError(t, err)
	assert.True(t, hasPos, "unprojected pre-stop positive child event must block referrer owner deletion")

	flushChildren, err := adtyReferredChildrenToFlushForClose(parent.Id, true)
	require.NoError(t, err)
	assert.Contains(t, flushChildren, child.Id, "close flush must include stopped child with unprojected pre-stop events")

	// Soft-delete parent's owner and verify freezeDays > 0 refuses to create a stranded pending commission row.
	require.NoError(t, db.Delete(&ownerP).Error)
	slot := base.Format("2006-01-02T15")
	require.NoError(t, db.Model(&model.AdtySiteEarningEvent{}).Where("operation_key = ?", "r15-6-prestop").Updates(map[string]any{
		"projected": true, "hour_slot": slot,
		"partner_accounting": model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}},
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ok, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot, []string{"r15-6-prestop"}, base.Add(2*time.Hour).Unix())
		require.NoError(t, err)
		assert.False(t, ok, "freezeDays > 0 must not create stranded pending partner commission for deleted referrer owner")
		return nil
	}))
	var commCnt int64
	require.NoError(t, db.Model(&model.ReferralCommission{}).Where("site_id = ? AND referred_site_id = ?", parent.Id, child.Id).Count(&commCnt).Error)
	assert.Zero(t, commCnt)

	// reconcileAllDeferredPartnerHoursLocked must not spin on deleted-owner positive slots.
	settled, err := reconcileAllDeferredPartnerHoursLocked(base.Add(3 * time.Hour).Unix())
	require.NoError(t, err)
	assert.Zero(t, settled)
}
