package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWave2BPartnerNullRateClearAndMarginDualTrack(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.Option{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyGiftFulfillment{},
		&model.ReferralCommission{},
	))

	root := &model.User{Username: "w2b_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	ownerA := &model.User{Username: "w2b_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerB := &model.User{Username: "w2b_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(ownerA).Error)
	require.NoError(t, db.Create(ownerB).Error)

	// GAP-P1-07: Late-binding without explicit rate stores NULL (dynamic default inheritance);
	// explicit rate overrides, and ClearRate resets back to NULL.
	siteA := &model.AdtySite{OwnerUserId: ownerA.Id, Subdomain: "w2ba", RootDomain: "fz.test", Status: model.AdtySiteStatusActive, CreatedAt: time.Now().Unix()}
	siteB := &model.AdtySite{OwnerUserId: ownerB.Id, Subdomain: "w2bb", RootDomain: "fz.test", Status: model.AdtySiteStatusActive, CreatedAt: time.Now().Unix()}
	require.NoError(t, db.Create(siteA).Error)
	require.NoError(t, db.Create(siteB).Error)

	bound, err := ManageAdtySitePartnerReferral(siteB.Id, root.Id, AdtySitePartnerManageInput{
		BindReferrerSiteId: siteA.Id,
		Reason:             "late bind dynamic",
	})
	require.NoError(t, err)
	assert.Equal(t, siteA.Id, bound.ReferrerSiteId)
	assert.Nil(t, bound.ReferrerRate, "late bind with nil rate must keep referrer_rate NULL")

	customRate := decimal.RequireFromString("8")
	updated, err := ManageAdtySitePartnerReferral(siteB.Id, root.Id, AdtySitePartnerManageInput{
		RatePercent: &customRate,
		Reason:      "override rate",
	})
	require.NoError(t, err)
	require.NotNil(t, updated.ReferrerRate)
	assert.True(t, updated.ReferrerRate.Equal(customRate))

	cleared, err := ManageAdtySitePartnerReferral(siteB.Id, root.Id, AdtySitePartnerManageInput{
		ClearRate: true,
		Reason:    "revert to global default",
	})
	require.NoError(t, err)
	assert.Nil(t, cleared.ReferrerRate, "ClearRate must reset referrer_rate back to NULL")

	// GAP-P1-08: Margin dual-track cumulative >= 0.1T cycle reset, downgrade sync,
	// dedicated excess floor max(T, T_current), zero-tier earning-to-margin.
	cf := decimal.RequireFromString("0.8")
	tierZero := model.AdtySiteTier{Code: "zero", Name: "Zero", DepositUSD: decimal.Zero, CostFactor: &cf, Enabled: true, SortOrder: 1}
	tierPro := model.AdtySiteTier{Code: "pro", Name: "Pro", DepositUSD: decimal.RequireFromString("1000"), CostFactor: &cf, Enabled: true, SortOrder: 2}
	tierMid := model.AdtySiteTier{Code: "mid", Name: "Mid", DepositUSD: decimal.RequireFromString("500"), CostFactor: &cf, Enabled: true, SortOrder: 3}
	require.NoError(t, db.Create(&tierZero).Error)
	require.NoError(t, db.Create(&tierPro).Error)
	require.NoError(t, db.Create(&tierMid).Error)

	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteA.Id).Updates(map[string]any{
		"tier_code": "zero", "tier_cost_factor": cf,
	}).Error)
	require.NoError(t, EnsureAdtySiteWallets(siteA.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.RequireFromString("200")).Error)

	// Zero-tier site MUST be allowed to run earning-to-margin!
	require.NoError(t, TransferAdtyEarningToMargin(siteA.Id, ownerA.Id, decimal.RequireFromString("50"), "zero-tier-e2m-1"))

	// Upgrade to Pro ($1000 deposit), open initial cycle via $1000 topup, use $300 in cycle.
	_, err = SetAdtySiteTier(siteA.Id, "pro", AdtySiteTierModeManual, time.Now().Unix())
	require.NoError(t, err)
	_, err = ApplyAdtySiteWalletChange(siteA.Id, model.AdtySiteWalletMargin, decimal.RequireFromString("1000"), AdtySiteWalletChange{
		Type: "margin_topup", IdempotencyKey: "w2b-open-pro", OpenMarginCycle: true,
	})
	require.NoError(t, err)
	_, err = ApplyAdtySiteWalletChange(siteA.Id, model.AdtySiteWalletMargin, decimal.RequireFromString("-300"), AdtySiteWalletChange{
		Type: "gift_spend", IdempotencyKey: "w2b-use-300",
	})
	require.NoError(t, err)

	// Penny topup ($10 < 0.1*1000 = $100) MUST NOT reset CycleUsedUSD; accumulates to $10.
	_, err = ApplyAdtySiteWalletChange(siteA.Id, model.AdtySiteWalletMargin, decimal.RequireFromString("10"), AdtySiteWalletChange{
		Type: "margin_topup", IdempotencyKey: "w2b-penny-1", OpenMarginCycle: true,
	})
	require.NoError(t, err)
	var mw model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&mw).Error)
	assert.True(t, mw.CycleUsedUSD.Equal(decimal.RequireFromString("300")), "penny topup must not reset cycle_used_usd, got %s", mw.CycleUsedUSD)
	assert.True(t, mw.CycleExternalTopupAccumUSD.Equal(decimal.RequireFromString("10")))

	// Second topup ($90 -> cumulative $100 >= 0.1*1000) opens a new cycle and zeroes CycleUsedUSD & accum.
	_, err = ApplyAdtySiteWalletChange(siteA.Id, model.AdtySiteWalletMargin, decimal.RequireFromString("90"), AdtySiteWalletChange{
		Type: "margin_topup", IdempotencyKey: "w2b-reach-100", OpenMarginCycle: true,
	})
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&mw).Error)
	assert.True(t, mw.CycleUsedUSD.IsZero(), "reaching >= 0.1T must reset cycle_used_usd")
	assert.True(t, mw.CycleExternalTopupAccumUSD.IsZero())

	// Downgrade to Mid ($500): must immediately lower cycle_tier_usd from 1000 to 500 without touching balance.
	_, err = SetAdtySiteTier(siteA.Id, "mid", AdtySiteTierModeManual, time.Now().Unix())
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&mw).Error)
	assert.True(t, mw.CycleTierUSD.Equal(decimal.RequireFromString("500")), "downgrade must sync cycle_tier_usd, got %s", mw.CycleTierUSD)
}

func TestWave2BTimezoneRoundingBonusCapAndCancelDeadline(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.Option{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyAccountLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyAccount{},
		&model.AdtyCommissionOffset{},
		&model.AdtyOperatingPrincipalEvent{},
	))

	// GAP-P1-09: billingexpr empty/invalid timezone falls back to Asia/Shanghai (UTC+8), never UTC.
	// 2026-01-15 16:30 UTC == 2026-01-16 00:30 Asia/Shanghai (hour == 0, day == 16).
	ts := time.Date(2026, 1, 15, 16, 30, 0, 0, time.UTC)
	cost, _, err := billingexpr.RunExprWithRequest(`hour() == 0 ? 10 : 1`, billingexpr.TokenParams{P: 1}, billingexpr.RequestInput{AcceptedAt: ts})
	require.NoError(t, err)
	assert.Equal(t, float64(10), cost, "empty timezone must default to Asia/Shanghai, not UTC")
	assert.Equal(t, "2026-01-16", AdtySiteTierPeriodID(ts.Unix()))

	// GAP-P1-15: External PaymentOrder.View() never projects "refunded".
	ord := &model.PaymentOrder{TradeNo: "RF-1", Status: model.TopUpStatusRefunded, RefundReason: "internal-only"}
	view := ord.View()
	assert.Equal(t, "closed", view.Status)
	assert.Equal(t, "closed", view.Ext.Status)
	assert.Empty(t, view.Ext.RefundReason)

	// GAP-P1-19 #2: Active pending bonus order cap enforced atomically.
	u := &model.User{Username: "w2b_bonus_cap", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(u).Error)
	now := time.Now().Unix()
	for i := 0; i < 2; i++ {
		err := model.CreateAdtyTopUpWithPolicy(&model.PaymentOrder{
			Business:              model.AdtyBusinessWalletTopup,
			TradeNo:               "BCAP-" + string(rune('A'+i)),
			UserId:                u.Id,
			Provider:              model.PaymentProviderAdtyBEpusdt,
			Method:                "usdt.trc20",
			Status:                common.TopUpStatusPending,
			FaceUSD:               decimal.RequireFromString("50"),
			BonusUSD:              decimal.RequireFromString("5"),
			ExpireAt:              now + 600,
			MaxActivePending:      10,
			MaxActiveBonusPending: 2,
		}, nil, nil)
		require.NoError(t, err)
	}
	err = model.CreateAdtyTopUpWithPolicy(&model.PaymentOrder{
		Business:              model.AdtyBusinessWalletTopup,
		TradeNo:               "BCAP-C",
		UserId:                u.Id,
		Provider:              model.PaymentProviderAdtyBEpusdt,
		Method:                "usdt.trc20",
		Status:                common.TopUpStatusPending,
		FaceUSD:               decimal.RequireFromString("50"),
		BonusUSD:              decimal.RequireFromString("5"),
		ExpireAt:              now + 600,
		MaxActivePending:      10,
		MaxActiveBonusPending: 2,
	}, nil, nil)
	require.ErrorIs(t, err, model.ErrAdtyTooManyBonusPendingOrders)

	// GAP-P1-10: Cumulative-base exact commission rounding for split main-site batches (scale=6).
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	withdrawalOptions := map[string]string{
		"adty_referral_setting.enabled":                "true",
		"adty_referral_setting.cancel_window_minutes":  "30",
		"adty_referral_setting.min_withdraw_usd":       "10",
		"adty_referral_setting.usdt_withdraw_fee":      "1",
		adty_setting.ReferralKeyUSDTNetworkFees:        "null",
		"adty_referral_setting.withdraw_methods":       `["usdt"]`,
		"adty_referral_setting.withdraw_usdt_networks": `["TRC20"]`,
	}
	require.NoError(t, model.SaveOptionsTx(db, withdrawalOptions))
	require.NoError(t, model.ApplyOptionValues(withdrawalOptions))
	inviter := &model.User{Username: "w2b_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	invitee := &model.User{Username: "w2b_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(inviter).Error)
	require.NoError(t, db.Create(invitee).Error)
	customPct := common.NewDecimalNumberPtr(decimal.RequireFromString("10"))
	aff := &model.ReferralAffiliate{
		UserId: inviter.Id, InviteCode: "W2BAFF", Status: model.ReferralAffiliateStatusApproved,
		RateOverride: customPct, SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id),
		Kind: model.AdtyAccountKindCommission, UserId: inviter.Id, Currency: "USD",
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{AffiliateId: aff.Id, InviteeUserId: invitee.Id}).Error)
	slotStart := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC).Unix()
	slotEnd := slotStart + 3600
	hourSlot := "2026-02-01T10"
	// 3 split batches: 0.000033 + 0.000033 + 0.000034 = 0.000100 USD @ 10% = 0.000010 USD exact.
	// Per-batch rounding would give 0.000003 + 0.000003 + 0.000003 = 0.000009 (drift!).
	// Cumulative rounding gives 0.000003 + 0.000004 + 0.000003 = 0.000010 (zero drift!).
	for idx, amt := range []string{"0.000033", "0.000033", "0.000034"} {
		require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
			EventType:    model.AdtyPrincipalEventTypeConsume,
			OperationKey: "w2b-cum-" + string(rune('1'+idx)),
			Direction:    "spend",
			SiteId:       0,
			UserId:       invitee.Id,
			Quota:        1,
			AmountUSD:    decimal.RequireFromString(amt),
			CreatedAt:    slotStart + int64(idx+1),
		}).Error)
		_, sErr := settleMainReferralConsumeHourTx(hourSlot, slotEnd, slotEnd+60)
		require.NoError(t, sErr)
	}
	var commRows []decimal.Decimal
	require.NoError(t, db.Model(&model.ReferralCommission{}).
		Where("affiliate_id = ? AND invitee_user_id = ?", aff.Id, invitee.Id).
		Pluck("commission_amount", &commRows).Error)
	sumComm := decimal.Zero
	for _, c := range commRows {
		sumComm = sumComm.Add(c)
	}
	assert.True(t, sumComm.Equal(decimal.RequireFromString("0.00001")), "split batches must sum to exact 0.000010, got %s", sumComm)

	// GAP-P2-10: main_referral withdrawal freezes cancel_deadline on creation.
	require.NoError(t, db.Model(&model.AdtyAccount{}).
		Where("domain = ? AND owner_id = ?", model.AdtyAccountDomainMainReferral, aff.Id).
		Update("balance", decimal.RequireFromString("50")).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		AffiliateId: aff.Id, AffiliateUserId: inviter.Id, InviteeUserId: invitee.Id,
		SourceType: model.ReferralSourceConsume, SourceTradeNo: "seed-w2b-wd",
		CommissionAmount: decimal.RequireFromString("50"), Status: model.ReferralCommissionStatusAvailable,
	}).Error)
	rs := &ReferralService{}
	wd, err := rs.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId:          inviter.Id,
		Amount:          decimal.RequireFromString("20"),
		AccountType:     model.ReferralWithdrawToUSDT,
		AccountNetwork:  "TRC20",
		AccountNo:       "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb",
		ExpectedUSDTFee: &common.BoundedDecimal{Decimal: decimal.NewFromInt(1)},
		ExpectedUSDTNet: &common.BoundedDecimal{Decimal: decimal.RequireFromString("19")},
		IdempotencyKey:  "w2b-freeze-cancel-1",
	})
	require.NoError(t, err)
	assert.Equal(t, wd.SubmittedAt+30*60, wd.CancelDeadline)
	// Shrink live CancelWindowMinutes to 1 minute -> order MUST still honor frozen 30-min deadline at +10 min!
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.cancel_window_minutes": "1",
	}))
	require.NoError(t, rs.CancelWithdrawal(wd.Id, inviter.Id, wd.SubmittedAt+10*60))
	_ = adty_setting.GetTopupSetting()
}
