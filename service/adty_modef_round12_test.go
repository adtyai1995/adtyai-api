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

func TestModeF_R12_05_PreCutoverRealtimeSettlesWithoutConflict(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.BillingOperation{},
		&model.AdtyOperatingPrincipalEvent{},
	)

	legacyOp := model.BillingOperation{
		OperationKey:      "req:r12-legacy-rt",
		Kind:              "request",
		UserId:            12501,
		SiteId:            12510,
		State:             model.BillingSettled,
		StreamWalletQuota: 500000,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:       model.SiteInviteFundingLegacy,
				Reason:        "pre_cutover",
				TermsCaptured: true,
				Eligible:      true,
				InviterID:     12502,
				Rate:          decimal.RequireFromString("0.1"),
			},
		},
	}
	require.NoError(t, db.Create(&legacyOp).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return finalizeAdtySiteInviteFundingTx(tx, &legacyOp)
	}))
	var reloaded model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", legacyOp.OperationKey).First(&reloaded).Error)
	require.NotNil(t, reloaded.SiteInviteFunding.Data)
	assert.False(t, reloaded.SiteInviteFunding.Data.Posted, "legacy realtime root must not be prematurely marked posted")

	v1Op := model.BillingOperation{
		OperationKey:      "req:r12-v1-rt",
		Kind:              "request",
		UserId:            12501,
		SiteId:            12510,
		State:             model.BillingSettled,
		StreamWalletQuota: 500000,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:      model.SiteInviteFundingV1,
				InviterID:    12502,
				Rate:         decimal.RequireFromString("0.1"),
				QuotaCeiling: 500000,
				EarningsUSD:  decimal.RequireFromString("0.1"),
			},
		},
	}
	require.NoError(t, db.Create(&v1Op).Error)
	err := db.Transaction(func(tx *gorm.DB) error {
		return finalizeAdtySiteInviteFundingTx(tx, &v1Op)
	})
	assert.ErrorIs(t, err, model.ErrBillingOperationConflict, "V1 funded op with StreamWalletQuota != 0 must still fail closed")
}

func TestModeF_R12_06_DeleteForfeitUpdatesRefundableCommissionUSD(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyAnomalyDisposition{},
	)

	site := model.AdtySite{Id: 12601, Subdomain: "r12-forfeit", OwnerUserId: 12610, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(100), "frozen_usd": decimal.NewFromInt(13)}).Error)

	affUser := model.User{Id: 12611, Username: "r12_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id}
	require.NoError(t, db.Create(&affUser).Error)
	aff := model.ReferralAffiliate{Id: 12621, UserId: affUser.Id, Status: "active"}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain:     model.AdtyAccountDomainMainReferral,
		OwnerId:    int64(aff.Id),
		Kind:       model.AdtyAccountKindCommission,
		Balance:    decimal.NewFromInt(17),
		PendingUSD: decimal.NewFromInt(10),
	}).Error)

	ref10a, ref10b, ref10c, ref10d := decimal.NewFromInt(10), decimal.NewFromInt(10), decimal.NewFromInt(10), decimal.NewFromInt(10)
	// 1. site_invite partial-settled ($3 converted, $4 unpaid cross-row clawed, $3 unpaid forfeited)
	// => RefundableCommissionUSD must drop by ONLY the $3 forfeited (10 -> 7).
	siPartial := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramSiteInvite,
		SiteId:                  site.Id,
		AffiliateUserId:         affUser.Id,
		InviteeUserId:           12631,
		SourceTradeNo:           "r12-si-partial",
		Status:                  model.AdtySiteCommissionAvailable,
		CommissionAmount:        decimal.NewFromInt(10),
		CoveredUSD:              decimal.NewFromInt(6),
		ConvertedUSD:            decimal.NewFromInt(3),
		ClawedUSD:               decimal.NewFromInt(4),
		EarningsHoldUSD:         decimal.NewFromInt(3),
		RefundableCommissionUSD: &ref10a,
	}
	// 2. site_invite full-void ($4 unpaid cross-row clawed, $6 unpaid forfeited)
	// => RefundableCommissionUSD must drop by $6 (10 -> 4).
	siVoid := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramSiteInvite,
		SiteId:                  site.Id,
		AffiliateUserId:         affUser.Id,
		InviteeUserId:           12632,
		SourceTradeNo:           "r12-si-void",
		Status:                  model.AdtySiteCommissionCovered,
		CommissionAmount:        decimal.NewFromInt(10),
		CoveredUSD:              decimal.NewFromInt(6),
		ClawedUSD:               decimal.NewFromInt(4),
		EarningsHoldUSD:         decimal.NewFromInt(6),
		RefundableCommissionUSD: &ref10b,
	}
	// 3. main_referral partial-withdrawn ($3 withdrawn out of $10 => $7 forfeited)
	// => RefundableCommissionUSD must drop by $7 (10 -> 3).
	mainPartial := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramMain,
		AffiliateId:             aff.Id,
		AffiliateUserId:         affUser.Id,
		InviteeUserId:           12633,
		SourceTradeNo:           "r12-main-partial",
		Status:                  model.ReferralCommissionStatusAvailable,
		CommissionAmount:        decimal.NewFromInt(10),
		RefundableCommissionUSD: &ref10c,
	}
	// 4. main_referral full-void ($10 unpaid forfeited, $0 withdrawn)
	// => RefundableCommissionUSD must drop by $10 (10 -> 0).
	mainVoid := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramMain,
		AffiliateId:             aff.Id,
		AffiliateUserId:         affUser.Id,
		InviteeUserId:           12634,
		SourceTradeNo:           "r12-main-void",
		Status:                  model.ReferralCommissionStatusPending,
		CommissionAmount:        decimal.NewFromInt(10),
		RefundableCommissionUSD: &ref10d,
	}
	for _, row := range []*model.ReferralCommission{&siPartial, &siVoid, &mainPartial, &mainVoid} {
		require.NoError(t, db.Create(row).Error)
	}
	require.NoError(t, db.Create(&model.AdtyWithdrawal{
		Domain:      model.AdtyWithdrawalDomainMainReferral,
		AffiliateId: aff.Id,
		UserId:      affUser.Id,
		Status:      model.AdtyWithdrawalStatusPaid,
		AmountUSD:   decimal.NewFromInt(3),
		Items: model.AdtyJSONSlice[model.AdtyWithdrawalItemEntry]{
			{CommissionId: int64(mainPartial.Id), AmountUSD: decimal.NewFromInt(3), Status: model.ReferralWithdrawalItemStatusWithdrawn},
		},
	}).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, affUser.Id)
	}))

	reload := func(id int) model.ReferralCommission {
		var row model.ReferralCommission
		require.NoError(t, db.First(&row, id).Error)
		require.NotNil(t, row.RefundableCommissionUSD)
		return row
	}
	gotSIPartial := reload(siPartial.Id)
	gotSIVoid := reload(siVoid.Id)
	gotMainPartial := reload(mainPartial.Id)
	gotMainVoid := reload(mainVoid.Id)

	assert.Equal(t, model.AdtySiteCommissionAvailable, gotSIPartial.Status)
	assert.Equal(t, "7", gotSIPartial.RefundableCommissionUSD.String())
	assert.Equal(t, model.ReferralCommissionStatusVoid, gotSIVoid.Status)
	assert.Equal(t, "4", gotSIVoid.RefundableCommissionUSD.String())
	assert.Equal(t, model.ReferralCommissionStatusPaid, gotMainPartial.Status)
	assert.Equal(t, "3", gotMainPartial.RefundableCommissionUSD.String())
	assert.Equal(t, model.ReferralCommissionStatusVoid, gotMainVoid.Status)
	assert.True(t, gotMainVoid.RefundableCommissionUSD.IsZero())
}

func TestModeF_R12_07_FinalEarningsClearanceBlockedByPendingPartnerAndOpenSiteInvite(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyWithdrawal{},
		&model.ReferralCommission{},
	)

	site := model.AdtySite{Id: 12701, Subdomain: "r12-clear", OwnerUserId: 12710, Status: model.AdtySiteStatusClosed, ClosedAt: time.Now().Add(-time.Hour).Unix()}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	amount := decimal.RequireFromString("0.00012345")
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", amount).Error)

	// Baseline: clean closed site qualifies for final earnings clearance.
	ok, err := adtySiteFinalEarningsClearanceTx(db, &site, site.OwnerUserId, amount, false)
	require.NoError(t, err)
	assert.True(t, ok)

	// 1. Pending site_partner commission must block final clearance.
	partnerComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSitePartner,
		SiteId:           site.Id,
		ReferredSiteId:   12799,
		HourSlot:         "2026-12-10T01",
		SourceTradeNo:    "r12-partner-pending",
		Status:           model.ReferralCommissionStatusPending,
		CommissionAmount: decimal.NewFromInt(5),
	}
	require.NoError(t, db.Create(&partnerComm).Error)
	ok, err = adtySiteFinalEarningsClearanceTx(db, &site, site.OwnerUserId, amount, false)
	require.NoError(t, err)
	assert.False(t, ok, "pending site_partner commission must block final earnings clearance")

	require.NoError(t, db.Model(&partnerComm).Update("status", model.ReferralCommissionStatusAvailable).Error)
	ok, err = adtySiteFinalEarningsClearanceTx(db, &site, site.OwnerUserId, amount, false)
	require.NoError(t, err)
	assert.True(t, ok)

	// 2. Open site_invite commission (pending_coverage / risk_held / covered) must block final clearance.
	inviteComm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  12720,
		InviteeUserId:    12721,
		SourceTradeNo:    "r12-invite-pending",
		Status:           model.AdtySiteCommissionPendingCoverage,
		CommissionAmount: decimal.NewFromInt(2),
	}
	require.NoError(t, db.Create(&inviteComm).Error)
	ok, err = adtySiteFinalEarningsClearanceTx(db, &site, site.OwnerUserId, amount, false)
	require.NoError(t, err)
	assert.False(t, ok, "pending_coverage site_invite commission must block final earnings clearance")

	require.NoError(t, db.Model(&inviteComm).Update("status", model.AdtySiteCommissionAvailable).Error)
	ok, err = adtySiteFinalEarningsClearanceTx(db, &site, site.OwnerUserId, amount, false)
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestModeF_R12_08_ExactSaleExternalSpreadRefundFallsBackToMatureThenOldest(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyCommissionOffset{},
	)

	now := time.Now().UTC()
	site := model.AdtySite{Id: 12801, Subdomain: "r12-spread", OwnerUserId: 12810, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))

	unlockA := now.Add(6 * time.Hour).Unix()
	unlockB := now.Add(18 * time.Hour).Unix()
	// Wallet has $100 free balance: $30 mature cash + $20 immature (unlockA) + $50 immature (unlockB).
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{
			"balance": decimal.NewFromInt(100),
			"spread_maturities": model.AdtyJSONSlice[model.AdtySpreadMaturity]{
				{UnlockAt: unlockA, AmountUSD: decimal.NewFromInt(20)},
				{UnlockAt: unlockB, AmountUSD: decimal.NewFromInt(50)},
			},
		}).Error)

	// Original sale is ALREADY mature (SpreadUnlockAt < now), refundable spread = $50.
	orig := model.AdtySiteEarningEvent{
		OperationKey:        "r12-orig-mature",
		SiteId:              site.Id,
		SiteOwnerUserId:     site.OwnerUserId,
		UserId:              12820,
		Quota:               500000,
		Projected:           true,
		SettledAt:           now.Add(-48 * time.Hour).Unix(),
		SpreadUnlockAt:      now.Add(-24 * time.Hour).Unix(),
		SpreadRefundableUSD: decimal.NewFromInt(50),
	}
	require.NoError(t, db.Create(&orig).Error)

	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)

	var deducted, carry decimal.Decimal
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		deducted, carry, err = applyOriginalSpreadRefundTx(tx, &wallet, &orig, decimal.NewFromInt(50), 99001)
		return err
	}))
	assert.Equal(t, "50", deducted.String())
	assert.True(t, carry.IsZero())

	require.NoError(t, db.First(&wallet, wallet.Id).Error)
	assert.Equal(t, "50", wallet.Balance.String())
	// $50 debit consumes $30 mature cash first, then all $20 from oldest immature bucket unlockA, leaving only $50 at unlockB!
	require.Len(t, wallet.SpreadMaturities, 1)
	assert.Equal(t, unlockB, wallet.SpreadMaturities[0].UnlockAt)
	assert.Equal(t, "50", wallet.SpreadMaturities[0].AmountUSD.String())
}

func TestModeF_R12_09_DeferredPartnerReconcileSkipsSettledAndOutOfWindowHours(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.BillingOperation{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyGiftFulfillment{},
	)
	setTestPartnerFreezeDays(t, 7)

	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	rate5 := decimal.NewFromInt(5)
	parent := model.AdtySite{Id: 12901, Subdomain: "r12-ref-p", OwnerUserId: 12911, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{
		Id: 12902, Subdomain: "r12-ref-c", OwnerUserId: 12912, Status: model.AdtySiteStatusActive,
		ReferrerSiteId:    parent.Id,
		ReferrerBoundAt:   base.Unix(),
		ReferrerStoppedAt: base.Add(3 * time.Hour).Unix(),
		ReferrerRate:      &rate5,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	const supplyQuota = int(100 * common.FixedQuotaPerUnit)
	// 1. Already settled hour (partner_accounting.settled = true, settled_at == rc.settle_at)
	settledSlot := base.Format("2006-01-02T15")
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r12-partner-settled", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: 12920,
		Quota: supplyQuota, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		HourSlot: settledSlot, Projected: true, CreatedAt: base.Add(time.Minute).Unix(), SettledAt: base.Add(time.Hour).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{
			Data: &model.AdtyPartnerEventAccounting{Version: 1, Settled: true},
		},
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramSitePartner, SiteId: parent.Id, ReferredSiteId: child.Id,
		HourSlot: settledSlot, SourceType: "site_partner", SourceTradeNo: "r12-partner-rc1",
		Status: model.ReferralCommissionStatusPending, CommissionAmount: decimal.NewFromInt(5),
		SettleAt: base.Add(time.Hour).Unix(),
	}).Error)

	// 2. Out-of-window events: before ReferrerBoundAt and after ReferrerStoppedAt (unsettled)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r12-partner-prebind", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: 12920,
		Quota: supplyQuota, Markup: 1, CostFactor: 1, Day: base.Add(-time.Hour).Format(time.DateOnly),
		HourSlot: base.Add(-time.Hour).Format("2006-01-02T15"), Projected: true, CreatedAt: base.Add(-30 * time.Minute).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}},
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r12-partner-poststop", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: 12920,
		Quota: supplyQuota, Markup: 1, CostFactor: 1, Day: base.Add(4 * time.Hour).Format(time.DateOnly),
		HourSlot: base.Add(4 * time.Hour).Format("2006-01-02T15"), Projected: true, CreatedAt: base.Add(4 * time.Hour).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}},
	}).Error)

	// 3. One genuinely deferred in-window unsettled hour
	deferredSlot := base.Add(time.Hour).Format("2006-01-02T15")
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r12-partner-deferred", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: 12920,
		Quota: supplyQuota, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: deferredSlot, Projected: true, CreatedAt: base.Add(time.Hour + time.Minute).Unix(),
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{Data: &model.AdtyPartnerEventAccounting{Version: 1}},
	}).Error)

	// First tick settles ONLY the deferred in-window hour.
	count, err := reconcileAllDeferredPartnerHoursLocked(base.Add(5 * time.Hour).Unix())
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	// Second tick finds 0 candidate pairs (settled + out-of-window events excluded in SQL).
	count2, err := reconcileAllDeferredPartnerHoursLocked(base.Add(6 * time.Hour).Unix())
	require.NoError(t, err)
	assert.Equal(t, 0, count2)

	// Verify the SQL candidate query directly returns 0 rows now.
	var remaining int64
	require.NoError(t, db.Table("adty_site_earning_events e").
		Joins("JOIN adty_sites s ON s.id = e.site_id AND s.referrer_site_id > 0 AND s.referrer_site_id <> s.id").
		Joins("JOIN adty_sites r ON r.id = s.referrer_site_id AND r.status NOT IN ? AND NOT "+model.AdtySettlementHeldSQL("r"),
			[]string{model.AdtySiteStatusPending, model.AdtySiteStatusDeleting}).
		Joins("LEFT JOIN referral_commissions rc ON rc.program_kind = ? AND rc.site_id = s.referrer_site_id AND rc.referred_site_id = e.site_id AND rc.hour_slot = e.hour_slot",
			model.ReferralProgramSitePartner).
		Where("e.projected = ? AND e.hour_slot <> '' AND (e.review_status IS NULL OR e.review_status NOT IN ?) AND COALESCE(CAST(json_extract(e.partner_accounting, '$.settled') AS TEXT), 'false') NOT IN ('true', '1') AND (rc.id IS NULL OR e.partner_accounting IS NOT NULL OR e.settled_at > rc.settle_at OR e.created_at > rc.settle_at) AND e.created_at >= s.referrer_bound_at AND (e.quota < 0 OR ((s.referrer_stopped_at = 0 OR e.created_at <= s.referrer_stopped_at) AND (r.closed_at = 0 OR e.created_at <= r.closed_at)))",
			true, []string{model.AdtyEarningNeedsReview, model.AdtyEarningOriginalSkipped, model.AdtyEarningTaskUnearned}).
		Count(&remaining).Error)
	assert.Equal(t, int64(0), remaining, "settled and out-of-window events must produce zero candidate rows on subsequent ticks")
}
