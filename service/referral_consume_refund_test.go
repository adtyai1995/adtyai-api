package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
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
