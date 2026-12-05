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

// Reverse the settled lot through the billing model so a regression dropping
// the link between a returned share and its original spend is observable here.
func TestReferralRefundUsesOriginalConsumption(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			require.NoError(t, r.db.AutoMigrate(&model.PaymentOrder{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}))
			now := time.Now().Unix()
			unit := common.QuotaPerUnitDecimal().IntPart()
			order := model.PaymentOrder{TradeNo: "paid", UserId: 12, SiteId: site, Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup}
			require.NoError(t, r.db.Create(&order).Error)
			batch := model.AdtyFundBatch{UserId: 12, SiteId: &site, Kind: "principal", Source: "paid", Original: 400 * unit}
			require.NoError(t, r.db.Create(&batch).Error)
			spend := func(key string, usd int64, at int64) {
				require.NoError(t, r.db.Create(&model.AdtyFundAllocation{UserId: 12, BatchId: batch.Id, OperationId: key, Kind: "principal", Source: batch.Source, Held: usd * unit, Settled: usd * unit}).Error)
				r.event(t, key, usd, at)
			}
			refund := func(key, original string, usd int64) {
				require.NoError(t, r.db.Transaction(func(tx *gorm.DB) error {
					return model.ReverseSettledAdtyFundAllocationsTx(tx, 12, original, key, usd*unit)
				}))
			}
			net := func(want int64) {
				t.Helper()
				var credited, debts decimal.Decimal
				gross := "commission_amount + offset_applied_usd"
				if site > 0 {
					gross = "commission_amount" // subsite retains its gross even after offset
				}
				require.NoError(t, r.db.Model(&model.ReferralCommission{}).Where("invitee_user_id = 12").Select("COALESCE(SUM("+gross+"),0)").Scan(&credited).Error)
				require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debts).Error)
				require.True(t, credited.Sub(debts).Equal(decimal.NewFromInt(want)), "gross %s less reversals %s, want %d", credited, debts, want)
			}
			spend("direct:first", 100, now-7500)
			r.settle(t, now-7200)
			r.rate(t, 20)
			spend("direct:second", 100, now-4000)
			r.settle(t, now-3600)
			net(30)
			// The second charge predates per-event commission snapshots.
			require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "direct:second").Update("metadata", "").Error)
			r.rate(t, 5)
			refund("partial-1", "direct:first", 60)
			spend("direct:new", 20, now)
			r.settle(t, now+3600)
			net(25) // $30 - $6 (old 10%) + $1 (new 5%)
			refund("partial-2", "direct:first", 40)
			refund("other-rate", "direct:second", 50)
			r.settle(t, now+7200)
			r.settle(t, now+7200)
			net(11) // $25 - $4 - $10
			// One stream reconciliation returns pieces of two old rounds plus
			// a round that never qualified for commission.
			r.rate(t, 0)
			spend("direct:zero", 20, now)
			r.settle(t, now+10800)
			r.rate(t, 25)
			require.NoError(t, adtyRecordPrincipalConsumeEventsTx(r.db, 12, "combined", []model.AdtyPrincipalBatchDelta{
				{SiteId: site, Source: "paid", OriginalOperation: "direct:second", Quota: -20 * unit},
				{SiteId: site, Source: "paid", OriginalOperation: "direct:new", Quota: -20 * unit},
				{SiteId: site, Source: "paid", OriginalOperation: "direct:zero", Quota: -20 * unit},
			}))
			r.settle(t, now+14400)
			net(6) // $11 - $4 (20%) - $1 (5%) - $0
		})
	}
}

func TestReferralRefundRoundsCumulativeOriginalCommission(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			require.NoError(t, r.db.AutoMigrate(&model.PaymentOrder{}))
			require.NoError(t, r.db.Create(&model.PaymentOrder{UserId: 12, SiteId: site, TradeNo: "paid"}).Error)
			at := time.Now().Unix()
			delta := func(op, origin string, quota int64) {
				require.NoError(t, adtyRecordPrincipalConsumeEventsTx(r.db, 12, op, []model.AdtyPrincipalBatchDelta{{SiteId: site, Source: "paid", Quota: quota, OriginalOperation: origin}}))
			}
			delta("first", "", 3)
			delta("second", "", 22)
			r.settle(t, at+3600)
			r.rate(t, 5)
			for i := 0; i < 22; i++ {
				delta(fmt.Sprintf("refund-%d", i), "second", -1)
				r.settle(t, at+7200)
			}
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			want := decimal.RequireFromString("0.000004") // 5 micros posted, 1 attributed to first
			if site > 0 {
				want = decimal.RequireFromString("0.00000440")
			}
			require.True(t, want.Equal(debt), "partial refunds accumulated %s, want %s", debt, want)
		})
	}
}

func TestRefundOnlyUsesConsumptionBeforeEachReturn(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			end := time.Now().Unix()
			r.event(t, "early-refund", -100, end-3)
			r.event(t, "new-spend", 100, end-2)
			r.event(t, "later-refund", -10, end-1)
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.Equal(t, "9", amount.String())
			r.settle(t, end)
			r.settle(t, end)
			r.assertCommissions(t, 10)
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			require.Equal(t, "1", debt.String())
		})
	}
}

func TestReferralEstimateRoundsSameBatchUnlinkedRefundLikePosting(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprint(site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			want := decimal.New(1, -6)
			if site != 0 {
				require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: site, Enabled: true, Rate: decimal.New(1, -3)}))
				want = decimal.New(1, -8)
			}
			at := time.Now().Unix()
			for i, e := range []struct {
				direction string
				quota     int64
			}{{"spend", 3}, {"refund", -1}} {
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
					Direction: e.direction, OperationKey: e.direction, UserId: 12, SiteId: site, Quota: e.quota, AmountUSD: decimal.New(e.quota*2, -6), CreatedAt: at - 2 + int64(i)}).Error)
			}
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			require.True(t, amount.IsZero(), "estimated %s", amount)
			r.settle(t, at)
			var debt decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
			require.True(t, want.Equal(debt), "posted clawback %s", debt)
		})
	}
}

func TestReferralUnlinkedRefundWithMixedHistoricalRatesStaysPending(t *testing.T) {
	r := newReferralConsumeFixture(t, 0)
	now := time.Now().Unix()
	r.event(t, "first", 100, now-8000)
	r.settle(t, now-7200)
	r.rate(t, 20)
	r.event(t, "second", 100, now-4000)
	r.settle(t, now-3600)
	r.event(t, "old-unlinked-refund", -50, now-10)
	_, err := settleMainReferralConsumeHourTx("legacy-review", now, now)
	require.ErrorContains(t, err, "multiple historical commission rates")
	var outstanding int64
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ? AND settled = ?", "old-unlinked-refund", false).Count(&outstanding).Error)
	require.EqualValues(t, 1, outstanding)
}

func TestReferralLegacyRefundIncludesSameBatchChargeRate(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			at := time.Now().Unix()
			r.event(t, "paid-at-ten", 100, at-4000)
			r.settle(t, at-3600)
			r.rate(t, 20)
			r.event(t, "pending-at-twenty", 100, at-20)
			r.event(t, "unlinked", -50, at-10)
			var err error
			if site == 0 {
				_, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				_, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.ErrorIs(t, err, errReferralRefundNeedsReview)
			if site == 0 {
				_, err = settleMainReferralConsumeHourTx("mixed", at, at)
			} else {
				_, err = settleSiteInviteConsumeHourTx("mixed", at, at, site)
			}
			require.ErrorIs(t, err, errReferralRefundNeedsReview)
			r.assertCommissions(t, 10)
		})
	}
}

func TestReferralExactReturnCannotSpendSameBatchNewCommission(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			at := time.Now().Unix()
			r.event(t, "original", 100, at-8000)
			r.settle(t, at-7200)
			r.event(t, "legacy-exhausts-original", -100, at-4000)
			r.settle(t, at-3600)
			r.event(t, "new-spend", 300, at-30)
			r.event(t, "exact-original", -100, at-20)
			require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "exact-original").
				Update("metadata", `{"sources":{"original":50000000}}`).Error)
			r.event(t, "smaller-unlinked-return", -10, at-10)
			var amount decimal.Decimal
			var err error
			if site == 0 {
				amount, err = GetAdtyMainReferralPendingHourUSD(3)
			} else {
				amount, err = GetAdtySiteInvitePendingHourUSD(site, 11)
			}
			require.NoError(t, err)
			// New gross 30, previously outstanding debt 10, new unlinked clawback 1.
			require.Equal(t, "19", amount.String())
			r.settle(t, at)
			var total decimal.Decimal
			require.NoError(t, r.db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd), 0)").Scan(&total).Error)
			require.Equal(t, "11", total.String())
		})
	}
}

func TestPG18SiteReferralProfileShowsUnresolvedRefundWithoutHidingAccount(t *testing.T) {
	r := seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), 22)
	now := time.Now().Unix()
	r.event(t, "first", 100, now-9000)
	r.settle(t, now-8000)
	r.rate(t, 20)
	r.event(t, "second", 100, now-7000)
	r.settle(t, now-6000)
	r.event(t, "unlinked-refund", -50, now-10)

	profile, err := GetAdtySiteCustomerReferralProfile(11)
	require.NoError(t, err)
	require.EqualValues(t, 1, profile.InvitedCount)
	data, err := common.Marshal(profile)
	require.NoError(t, err)
	var response map[string]any
	require.NoError(t, common.Unmarshal(data, &response))
	require.Equal(t, true, response["pending_hour_needs_review"])
	require.NotContains(t, response, "pending_hour_usd")
	r.assertCommissions(t, 30)
	var refund model.AdtyOperatingPrincipalEvent
	require.NoError(t, r.db.Where("operation_key = ?", "unlinked-refund").Take(&refund).Error)
	require.False(t, refund.Settled)
}

func TestPG18ReferralConcurrentDeliveryAndRefund(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	r := seedReferralConsumeFixture(t, db, 0)
	at := time.Now().Unix()
	require.NoError(t, db.Create(&model.Task{ID: 1, UserId: 12, Status: model.TaskStatusInProgress}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{OperationKey: "initial", UserId: 12, Kind: "request", ReferenceId: 1, State: model.BillingSettled}).Error)
	r.event(t, "initial", 100, at-10)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "paid", UserId: 12}).Error)
	refund := func(tx *gorm.DB, key string) error {
		return adtyRecordPrincipalConsumeEventsTx(tx, 12, key, []model.AdtyPrincipalBatchDelta{{Source: "paid", OriginalOperation: "initial", Quota: -20 * common.FixedQuotaPerUnit}})
	}
	final := db.Begin()
	require.NoError(t, final.Error)
	defer final.Rollback()
	require.NoError(t, final.Model(&model.Task{}).Where("id = 1").Update("status", model.TaskStatusSuccess).Error)
	require.NoError(t, refund(final, "final-adjust"))
	r.settle(t, at+3600) // pending charge is visible, uncommitted delivery is not
	r.assertCommissions(t, 0)
	require.NoError(t, final.Commit().Error)
	r.settle(t, at+3600)
	r.assertCommissions(t, 8)
	r.rate(t, 5)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return refund(tx, "later-refund") }))
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			_, err := settleMainReferralConsumeHourTx("pg-replay", at+7200, at+7200)
			results <- err
		}()
	}
	for i := 0; i < 2; i++ {
		require.NoError(t, <-results)
	}
	var debt decimal.Decimal
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Select("COALESCE(SUM(total_negative_usd),0)").Scan(&debt).Error)
	require.True(t, debt.Equal(decimal.NewFromInt(2)), "concurrent refund reversed %s", debt)
}

func TestSplitTinyReferralSpendsRetainRoundingBasis(t *testing.T) {
	for _, site := range []int{0, 22} {
		t.Run(fmt.Sprintf("site%d", site), func(t *testing.T) {
			r := newReferralConsumeFixture(t, site)
			want := decimal.New(1, -6)
			if site != 0 {
				require.NoError(t, model.SaveAdtySiteReferralRateTx(r.db, model.AdtySiteReferralRate{SiteId: site, Enabled: true, Rate: decimal.New(1, -3)}))
				want = decimal.New(1, -8)
			}
			end := time.Now().Unix()
			for _, key := range []string{"tiny-first", "tiny-second"} {
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
					Direction: "spend", OperationKey: key, UserId: 12, SiteId: site, Quota: 2, AmountUSD: decimal.New(4, -6), CreatedAt: end - 1}).Error)
				r.settle(t, end)
			}
			r.settle(t, end)
			var rows []model.ReferralCommission
			require.NoError(t, r.db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			require.True(t, rows[0].CommissionAmount.IsZero())
			require.True(t, rows[1].CommissionAmount.Equal(want), "posted %s, want %s", rows[1].CommissionAmount, want)
			require.NotNil(t, rows[0].RefundableCommissionUSD)
			require.True(t, rows[0].RefundableCommissionUSD.IsZero())
		})
	}
}

func TestRefundEstimateUsesPostedCommission(t *testing.T) {
	for _, database := range []string{"offline", "postgres18"} {
		for _, site := range []int{0, 22} {
			t.Run(fmt.Sprintf("%s/site%d", database, site), func(t *testing.T) {
				var r referralConsumeFixture
				if database == "postgres18" {
					r = seedReferralConsumeFixture(t, openIsolatedServicePG18DB(t), site)
				} else {
					r = newReferralConsumeFixture(t, site)
				}
				at := time.Now().Truncate(time.Hour).Unix()
				r.event(t, "posted-at-ten-percent", 100, at-7200)
				r.settle(t, at-3600)
				r.rate(t, 20)
				// One invitee's refund reduces the same inviter's pending
				// commissions even if all new spending belongs to someone else.
				require.NoError(t, r.db.Create(&model.User{Id: 14, SiteId: site, Username: "ref14", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
				require.NoError(t, r.db.Create(&model.ReferralBinding{SiteId: site, AffiliateId: 3, InviterUserId: 11, InviteeUserId: 14}).Error)
				require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "new-at-twenty-percent", Direction: "spend", UserId: 14, SiteId: site, AmountUSD: decimal.NewFromInt(100), Quota: 100 * common.FixedQuotaPerUnit, CreatedAt: at - 10}).Error)
				assertEstimate := func(expected string) {
					t.Helper()
					var estimate decimal.Decimal
					var err error
					if site == 0 {
						estimate, err = GetAdtyMainReferralPendingHourUSD(3)
					} else {
						estimate, err = GetAdtySiteInvitePendingHourUSD(site, 11)
					}
					require.NoError(t, err)
					require.Equal(t, expected, estimate.String())
				}
				refund := func(name string, when int64) {
					r.event(t, name, -25, when)
					require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", name).
						Update("metadata", `{"sources":{"posted-at-ten-percent":12500000}}`).Error)
				}
				refund("before-joining", at-2)
				assertEstimate("17.5")
				require.NoError(t, r.db.AutoMigrate(&model.AdtyTeamMember{}))
				require.NoError(t, r.db.Create(&model.AdtyTeamMember{TeamId: 1, UserId: 12, ReferralCutoffAt: at}).Error)
				refund("after-joining", at+2)
				assertEstimate("15")
				assertEstimate("15") // Previews must not consume the original refund allowance.
				r.settle(t, at+3600)
				assertEstimate("0")
				var original model.ReferralCommission
				require.NoError(t, r.db.Where("invitee_user_id = ?", 12).First(&original).Error)
				require.NotNil(t, original.RefundableCommissionUSD)
				require.Equal(t, "5", original.RefundableCommissionUSD.String())
			})
		}
	}
}

// A refund that needs reconciliation holds back only its own invitee: other
// invitees' matured commissions still release on schedule and the hourly run
// reports the dispute instead of failing.
func TestReferralDisputedRefundHoldsOnlyItsInvitee(t *testing.T) {
	r := newReferralConsumeFixture(t, 0)
	require.NoError(t, r.db.AutoMigrate(&model.SystemTask{}, &model.AdtyHourlySettlementRun{}, &model.AdtySiteEarningEvent{}))
	require.NoError(t, r.db.Create(&model.User{Id: 14, Username: "ref14", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, r.db.Create(&model.ReferralBinding{AffiliateId: 3, InviterUserId: 11, InviteeUserId: 14}).Error)
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "1"}))
	now := time.Now()
	start := now.Add(-72 * time.Hour).Unix()
	r.event(t, "disputed-first", 100, start-20)
	require.NoError(t, r.db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "other-spend",
		Direction: "spend", UserId: 14, AmountUSD: decimal.NewFromInt(100), Quota: 100 * 500000, CreatedAt: start - 20}).Error)
	r.settle(t, start)
	r.rate(t, 20)
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_referral_setting.freeze_days": "1"}))
	r.event(t, "disputed-second", 100, start+100)
	r.settle(t, start+200)
	r.event(t, "disputed-unlinked-refund", -50, now.Add(-2*time.Hour).Unix())

	summary, err := RunAdtyHourlySettlement(now)
	require.NoError(t, err)
	assert.True(t, summary.ReferralRefundsNeedReview)

	status := func(invitee int) []string {
		var got []string
		require.NoError(t, r.db.Model(&model.ReferralCommission{}).Where("invitee_user_id = ?", invitee).Order("id").Pluck("status", &got).Error)
		return got
	}
	assert.Equal(t, []string{model.ReferralCommissionStatusAvailable}, status(14))
	assert.Equal(t, []string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusPending}, status(12))
	var outstanding int64
	require.NoError(t, r.db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ? AND settled = ?", "disputed-unlinked-refund", false).Count(&outstanding).Error)
	assert.EqualValues(t, 1, outstanding)

	// The administrative release of the disputed invitee's commission still waits.
	released, err := ReleaseMainReferralsAfterHourlyRefunds(now, nil)
	require.NoError(t, err)
	assert.Zero(t, released)
	assert.Equal(t, []string{model.ReferralCommissionStatusPending, model.ReferralCommissionStatusPending}, status(12))
}

func TestPG18ZeroDayManualCommissionReleaseWaitsForRefunds(t *testing.T) {
	for _, mode := range []string{"main", "site_covered", "site_risk", "site_restore"} {
		t.Run(mode, func(t *testing.T) {
			db := openIsolatedServicePG18DB(t)
			siteID := 22
			if mode == "main" {
				siteID = 0
			}
			r := seedReferralConsumeFixture(t, db, siteID)
			now := time.Now().Unix()
			r.event(t, "unresolved-refund", -10, now-7200)
			var row model.ReferralCommission
			if siteID == 0 {
				row = model.ReferralCommission{ProgramKind: model.ReferralProgramMain, AffiliateId: 3, AffiliateUserId: 11, InviteeUserId: 12, SourceType: model.ReferralSourceConsume,
					SourceTradeNo: "manual-zero-day", Status: model.ReferralCommissionStatusRiskHeld, CommissionAmount: decimal.NewFromInt(10), CreatedAt: now - 10800, SettleAt: now - 10800}
				require.NoError(t, db.Create(&row).Error)
				account, err := model.FindReferralCommissionAccount(db, 3)
				require.NoError(t, err)
				account.PendingAmount = decimal.NewFromInt(10)
				rawAccount := model.FromReferralCommissionAccount(*account)
				require.NoError(t, db.Save(&rawAccount).Error)
			} else {
				require.NoError(t, db.Create(&model.User{Id: 13, Username: "owner13", Status: common.UserStatusEnabled}).Error)
				aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{SiteId: siteID, UserId: 11, Status: model.AdtySiteAffiliateStatusApproved, SettlementEnabled: mode != "site_restore", WithdrawalEnabled: true})
				require.NoError(t, db.Create(&aff).Error)
				status := model.AdtySiteCommissionCovered
				covered, coveredAt := decimal.NewFromInt(10), now-10800
				if mode == "site_risk" {
					status, covered, coveredAt = model.AdtySiteCommissionRiskHeld, decimal.Zero, 0
				}
				row = model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{SiteId: siteID, InviterId: 11, InviteeId: 12, TradeNo: "manual-zero-day",
					Status: status, AmountUSD: decimal.NewFromInt(10), CoveredUSD: covered, EarningsHoldUSD: covered, ObservationDays: 0, CoveredAt: coveredAt, AvailableAt: coveredAt, CreatedAt: now - 10800})
				require.NoError(t, db.Create(&row).Error)
				require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletEarnings).Update("frozen_usd", covered).Error)
			}
			if mode == "main" {
				require.NoError(t, ReleaseMainReferralRiskHeldCommission(int(row.Id), 99, "verified risk", "", ""))
			} else if mode == "site_restore" {
				require.NoError(t, UpdateAdtyOwnerSiteReferralAffiliate(siteID, 13, 11, AdtySiteAffiliateUpdateInput{Action: "restore_settlement", Reason: "verified risk"}, "", ""))
			} else {
				require.NoError(t, ReleaseSiteInviteRiskHeldCommission(siteID, 13, int64(row.Id), "verified risk", "", ""))
			}
			require.NoError(t, db.First(&row, row.Id).Error)
			expected := model.AdtySiteCommissionCovered
			if mode == "main" {
				expected = model.ReferralCommissionStatusPending
			}
			assert.Equal(t, expected, row.Status, "unresolved refunds must stay ahead of available commission")
			if mode == "main" {
				account, err := model.FindReferralCommissionAccount(db, 3)
				require.NoError(t, err)
				assert.True(t, account.AvailableAmount.IsZero())
			}
			require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Where("operation_key = ?", "unresolved-refund").Update("settled", true).Error)
			for range 2 {
				if mode == "main" {
					_, err := ReleaseMainReferralsAfterHourlyRefunds(time.Unix(now+7200, 0), nil)
					require.NoError(t, err)
				} else {
					require.NoError(t, ReleaseAdtySiteInviteCommissions(time.Unix(now+7200, 0)))
				}
			}
			require.NoError(t, db.First(&row, row.Id).Error)
			assert.Equal(t, model.ReferralCommissionStatusAvailable, row.Status)
		})
	}
}
