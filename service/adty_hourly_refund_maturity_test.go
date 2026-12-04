package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHourlySpreadRefundMaturity(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupB2ServiceTestDB(t, &model.AdtySite{}, &model.AdtySiteWallet{}, &model.AdtySiteWalletLedger{},
			&model.AdtySiteEarningDaily{}, &model.AdtyCommissionOffset{}, &model.AdtyAnomalyDisposition{},
			&model.AdtyGiftFulfillment{}, &model.ReferralCommission{})
		checkHourlySpreadRefundMaturity(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkHourlySpreadRefundMaturity(t, openIsolatedServicePG18DB(t))
	})
}

func TestHourlySpreadRefundMaturityMigrationPG18(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	event := model.AdtySiteEarningEvent{OperationKey: "legacy", RootOperationKey: "root",
		SiteId: 1, UserId: 2, Quota: 50, Projected: true}
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}))
	require.NoError(t, db.Create(&event).Error)
	require.NoError(t, db.Migrator().DropColumn(&event, "SpreadUnlockAt"))
	require.NoError(t, db.Migrator().DropColumn(&event, "SpreadRefundableUSD"))
	for range 2 {
		require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}))
	}
	var saved model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", event.OperationKey).First(&saved).Error)
	require.True(t, saved.Projected)
	require.Equal(t, event.Quota, saved.Quota)
	require.Equal(t, event.RootOperationKey, saved.RootOperationKey)
	require.Zero(t, saved.SpreadUnlockAt)
	require.True(t, saved.SpreadRefundableUSD.IsZero())
	require.True(t, db.Migrator().HasIndex(&event, "RootOperationKey"))
	require.Error(t, db.Create(&event).Error)
}

func checkHourlySpreadRefundMaturity(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}, &model.BillingOperation{}))
	site := model.AdtySite{Subdomain: "hourly-refund", OwnerUserId: 91, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(60)}).Error)
	base := time.Date(2026, 12, 2, 9, 1, 23, 0, time.UTC)
	now := base
	window := base.Truncate(time.Hour)
	db.Config.NowFunc = func() time.Time { return now }
	sale := func(key, root string, usd int) {
		t.Helper()
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{OperationKey: key, RootOperationKey: root,
			SiteId: site.Id, SiteOwnerUserId: site.OwnerUserId, UserId: 92, Markup: 2, CostFactor: 1,
			Quota: usd * 1000000, Day: window.Format(time.DateOnly), CreatedAt: window.Unix() - 1}).Error)
	}
	settle := func() {
		t.Helper()
		// Late events use exactly the same business slot and reconciliation clock.
		_, err := settleAdtySiteHourStep1(site.Id, window.Add(-time.Hour).Format("2006-01-02T15"), window.Unix(), window.Unix())
		require.NoError(t, err)
	}
	check := func(balance int64, locked map[int]string) {
		t.Helper()
		var wallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
		require.Equal(t, decimal.NewFromInt(balance).String(), wallet.Balance.String())
		got := map[int]string{}
		for _, item := range wallet.SpreadMaturities {
			hour := int(time.Unix(item.UnlockAt, 0).Sub(base.Add(24*time.Hour)) / time.Hour)
			require.Equal(t, base.Add(time.Duration(hour+24)*time.Hour).Unix(), item.UnlockAt)
			got[hour] = item.AmountUSD.String()
		}
		require.Equal(t, locked, got)
	}
	sale("sale-a", "root-a", 30)
	sale("sale-b", "root-b", 10)
	settle()
	now = base.Add(time.Hour)
	sale("sale-c", "", 25)
	settle()
	now = base.Add(2 * time.Hour)
	sale("refund-c", "sale-c", -10)
	settle()
	settle()
	check(115, map[int]string{0: "40", 1: "15"})
	// Equal net: returned goods are replaced by new sales with a later unlock.
	now = base.Add(3 * time.Hour)
	sale("refund-a", "root-a", -20)
	sale("sale-d", "root-d", 20)
	settle()
	settle()
	check(115, map[int]string{0: "20", 1: "15", 3: "20"})
	// Only the remaining $10 of A's credit can be traced. The $5 excess uses
	// older available funds, leaving B's $10 in the same batch untouched.
	now = base.Add(4 * time.Hour)
	sale("refund-a-again", "root-a", -15)
	settle()
	check(100, map[int]string{0: "10", 1: "15", 3: "20"})
	// A same-batch sale and its own refund create only their actual net credit.
	now = base.Add(5 * time.Hour)
	sale("sale-e", "root-e", 20)
	sale("refund-e", "root-e", -12)
	settle()
	check(108, map[int]string{0: "10", 1: "15", 3: "20", 5: "8"})
	// A family may contain multiple task billing adjustments. Returning the
	// original charge must not move a later positive adjustment's unlock earlier.
	now = base.Add(6 * time.Hour)
	sale("refund-e-later", "root-e", -8)
	sale("other-e-charge", "root-e", 3)
	settle()
	check(103, map[int]string{0: "10", 1: "15", 3: "20", 6: "3"})
	now = base.Add(7 * time.Hour)
	sale("refund-by-operation", "other-e-charge", -2)
	sale("replacement", "replacement", 4)
	settle()
	check(105, map[int]string{0: "10", 1: "15", 3: "20", 6: "1", 7: "4"})
	now = base.Add(8 * time.Hour)
	// Internal funding has spent $3 of the replacement's $4. Its refund may
	// reverse at most the $1 still present at that date.
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(-3),
		AdtySiteWalletChange{Type: "earning_to_margin", OperatorID: site.OwnerUserId, IdempotencyKey: "use-replacement"})
	require.NoError(t, err)
	sale("return-replacement", "replacement", -4)
	sale("new-after-transfer", "", 4)
	settle()
	check(102, map[int]string{0: "10", 1: "15", 3: "20", 6: "1", 8: "4"})

	// A legacy sale in the same slot has no recorded 24h hold. Preserve new
	// holds and apply the deficit to mature funds first.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{OperationKey: "pre-upgrade", SiteId: site.Id,
		UserId: 92, Quota: 10000000, Markup: 2, CostFactor: 1, Projected: true, HourSlot: "2026-12-02T08"}).Error)
	now = base.Add(9 * time.Hour)
	sale("return-legacy", "pre-upgrade", -10)
	sale("return-without-root", "", -5)
	sale("new-after-legacy", "pre-upgrade", 15)
	settle()
	check(102, map[int]string{0: "10", 1: "15", 3: "20", 6: "1", 8: "4", 9: "15"})

	// After closure a sale at its exact unlock boundary is already mature.
	// Its return must leave the new sale's full 24h in place.
	now = base.Add(24 * time.Hour)
	require.NoError(t, db.Model(&site).Update("status", model.AdtySiteStatusClosed).Error)
	sale("return-mature-b", "root-b", -10)
	sale("new-b-adjustment", "root-b", 10)
	settle()
	settle()
	check(102, map[int]string{1: "15", 3: "20", 6: "1", 8: "4", 9: "15", 24: "10"})

	// A root reused by a different customer or site cannot authorize a release.
	now = base.Add(25 * time.Hour)
	sale("foreign-customer", "new-b-adjustment", -3)
	require.NoError(t, db.Model(&model.AdtySiteEarningEvent{}).Where("operation_key = ?", "foreign-customer").Update("user_id", 93).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{OperationKey: "foreign-site", SiteId: site.Id + 1, UserId: 92,
		Projected: true, SpreadUnlockAt: base.Add(48 * time.Hour).Unix(), SpreadRefundableUSD: decimal.NewFromInt(4)}).Error)
	sale("return-foreign-site", "foreign-site", -4)
	settle()
	check(95, map[int]string{3: "20", 6: "1", 8: "4", 9: "15", 24: "10"})

	// In the next real business window a full refund cancels its own $100
	// freeze, preserving every dollar of the opening withdrawable balance.
	now = base.Add(49 * time.Hour)
	window = now.Truncate(time.Hour)
	sale("sale-next-window", "", 100)
	settle()
	check(195, map[int]string{49: "100"})
	now = now.Add(time.Hour)
	window = now.Truncate(time.Hour)
	sale("refund-next-window", "sale-next-window", -100)
	settle()
	settle()
	check(95, map[int]string{})

	now = now.Add(time.Hour)
	window = now.Truncate(time.Hour)
	sale("only-blank-root-refund", "", -5)
	sale("replacement-after-blank-root", "", 5)
	settle()
	settle()
	check(95, map[int]string{51: "5"})
}
