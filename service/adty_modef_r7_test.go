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

func TestModeF_R7_P1_01_SettlePendingDailiesUnderSettlementLockDoesNotDeadlock(t *testing.T) {
	db := openModeFR6TestDB(t)
	tables := append([]any{&model.Log{}, &model.AdtySiteEarningEvent{}}, model.AdtySiteTables()...)
	require.NoError(t, db.AutoMigrate(tables...))
	prevLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = prevLogDB })

	owner := &model.User{
		Username: "r7_owner_deadlock",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		SiteId:   0,
	}
	require.NoError(t, db.Create(owner).Error)

	site := &model.AdtySite{
		OwnerUserId:      owner.Id,
		Subdomain:        "r7-deadlock",
		Status:           model.AdtySiteStatusActive,
		SettleHoldReason: model.AdtyEarningReviewHoldReason,
	}
	require.NoError(t, db.Create(site).Error)
	for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating} {
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			SiteId:  site.Id,
			Kind:    kind,
			Balance: decimal.Zero,
		}).Error)
	}
	// Seed a pending legacy daily usage row with 0 unresolved earning review events.
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId:  site.Id,
		Day:     "2026-12-01",
		Kind:    model.AdtySiteEarningUsage,
		Earning: decimal.RequireFromString("1.25"),
		Status:  model.AdtySiteEarningPending,
	}).Error)

	done := make(chan error, 1)
	go func() {
		unlock, lockErr := acquireAdtyHourlySettlementLock()
		if lockErr != nil {
			done <- lockErr
			return
		}
		defer unlock()
		done <- settlePendingAdtySiteEarningDailies(site.Id, time.Now().UTC())
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("settlePendingAdtySiteEarningDailies deadlocked while holding adtyHourlySettlementMu")
	}

	var reloaded model.AdtySite
	require.NoError(t, db.First(&reloaded, site.Id).Error)
	assert.Empty(t, reloaded.SettleHoldReason, "review hold must be cleared once unresolved events reach 0")

	var earnings model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&earnings).Error)
	assert.True(t, earnings.Balance.Equal(decimal.RequireFromString("1.25")), "earnings=%s", earnings.Balance)
}

// A usage mismatch older than the seven-day incremental window must still block
// "resume settlement": the day-to-day check only looks back a week, but lifting the
// hold re-verifies every recorded durable day.
func TestResumeKeepsUsageMismatchHoldForDifferenceOlderThanIncrementalWindow(t *testing.T) {
	db := openModeFR6TestDB(t)
	tables := append([]any{&model.Log{}, &model.AdtySiteEarningEvent{}, &model.BillingOperation{}}, model.AdtySiteTables()...)
	require.NoError(t, db.AutoMigrate(tables...))
	prevLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = prevLogDB })

	root := model.User{Username: "old-mismatch-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "old-mismatch-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "old-mismatch", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating} {
		require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: kind, Balance: decimal.Zero}).Error)
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldUsageMismatch, "usage earnings 1 do not match durable events 2")
	}))

	now := time.Now()
	cutoff := adtySettleCutoffDay(now.In(adtyFixedBusinessLocation()))
	cutoffDate, err := time.Parse("2006-01-02", cutoff)
	require.NoError(t, err)
	oldDay := cutoffDate.AddDate(0, 0, -9).Format("2006-01-02")
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "old-mismatch-op", SiteId: site.Id, SiteOwnerUserId: owner.Id, UserId: 77,
		Quota: 500000, Markup: 1.5, CostFactor: 1, Day: oldDay, Projected: true,
	}).Error)
	_, _, correct := AdtySiteEarningSplit(500000, decimal.NewFromFloat(1.5), decimal.NewFromFloat(1))
	daily := model.AdtySiteEarningDaily{
		SiteId: site.Id, SiteOwnerUserId: owner.Id, UserId: 77, Day: oldDay + "+op:1", Kind: model.AdtySiteEarningUsage,
		Quota: 500000, Earning: correct.Add(decimal.RequireFromString("0.5")), Status: model.AdtySiteEarningAvailable,
	}
	require.NoError(t, db.Create(&daily).Error)

	// The routine incremental check cannot see a nine-day-old difference; that is the optimisation.
	mismatch, _, err := adtyUsageReconcileMismatch(db, site.Id, cutoff)
	require.NoError(t, err)
	assert.False(t, mismatch)

	// Resuming must still refuse to drop the hold while the old difference is unfixed.
	_, _, err = ResumeAdtySiteSettlementWithAuditForActor(site.Id, root.Id, common.RoleRootUser, false, now)
	require.NoError(t, err)
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Contains(t, site.AdtySettlementHolds(), model.AdtyHoldUsageMismatch, "the old unfixed difference must keep the hold")

	// Once the daily books agree with the durable events, the full check passes.
	require.NoError(t, db.Model(&daily).Update("earning", correct).Error)
	mismatch, reason, err := adtyUsageReconcileMismatchScope(db, site.Id, cutoff, true)
	require.NoError(t, err)
	assert.False(t, mismatch, reason)
}

func TestMultipleSettlementHoldsSurviveReviewResolution(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}))
	var version int
	require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 180000)
	require.Less(t, version, 190000)
	owner := model.User{Username: "multiple-holds-owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "multiple-holds", Status: model.AdtySiteStatusActive,
		SettleHoldReason: model.AdtyEarningReviewHoldReason}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Model(&site).Update("settle_holds", `{"operating_shortfall":"operating_shortfall","earning_needs_review":"legacy task earnings require finance review"}`).Error)
	cleared, err := clearAdtyEarningReviewHold(site.Id)
	require.NoError(t, err)
	assert.False(t, cleared, "resolving review does not clear a remaining operating hold")
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, AdtyAnomalyOperatingShortfall, site.SettleHoldReason)
	held, err := adtySiteSettlementPositiveHeldTx(db, site.Id)
	require.NoError(t, err)
	assert.True(t, held)
	// Collection-only rows from upgrades or interrupted compatibility writes
	// must still guard actual money exits.
	require.NoError(t, db.Model(&site).Update("settle_hold_reason", "").Error)
	held, err = adtySiteSettlementPositiveHeldTx(db, site.Id)
	require.NoError(t, err)
	assert.True(t, held)
	// Adding a third reason and repeatedly removing it leaves both originals.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var locked model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&locked, site.Id).Error; err != nil {
			return err
		}
		if err := model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldLegacyManual, "manual investigation"); err != nil {
			return err
		}
		if err := model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldUsageMismatch, "usage earnings 1 do not match durable events 2"); err != nil {
			return err
		}
		if err := model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldUsageMismatch, ""); err != nil {
			return err
		}
		return model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldUsageMismatch, "")
	}))
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, map[string]string{model.AdtyHoldOperatingShortfall: AdtyAnomalyOperatingShortfall, model.AdtyHoldLegacyManual: "manual investigation"}, site.AdtySettlementHolds())
	// Repeated PG18 migration keeps causes and leaves already initialized rows
	// alone, including a prior, intentional per-cause release.
	require.NoError(t, model.MigrateAdtySettlementHolds(db))
	require.NoError(t, model.MigrateAdtySettlementHolds(db))
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Len(t, site.AdtySettlementHolds(), 2)
}

func TestPG18ReleaseOneHoldKeepsOtherUnresolvedCauses(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}, &model.BillingOperation{}, &model.Log{}))
	root := model.User{Username: "release-hold-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	owner := model.User{Username: "release-hold-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{Subdomain: "release-one-hold", OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, SettleHoldReason: AdtyAnomalyOperatingShortfall}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.SetAdtySettlementHoldTx(tx, &site, model.AdtyHoldEarningReview, model.AdtyEarningReviewHoldReason)
	}))
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{SiteId: site.Id, OperationKey: "release-one-review", ReviewStatus: model.AdtyEarningNeedsReview}).Error)
	updated, _, err := ResumeAdtySiteSettlementWithAuditForActor(site.Id, root.Id, common.RoleRootUser, false, time.Now(), AdtySettlementHoldRelease{HoldCode: model.AdtyHoldOperatingShortfall})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{model.AdtyHoldEarningReview: model.AdtyEarningReviewHoldReason}, updated.AdtySettlementHolds())
	_, _, err = ResumeAdtySiteSettlementWithAuditForActor(site.Id, root.Id, common.RoleRootUser, false, time.Now(), AdtySettlementHoldRelease{HoldCode: model.AdtyHoldEarningReview, Reason: "cannot bypass review"})
	require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)
}

func TestPG18SettlementHoldUpgradeKeepsLegacyAndRecoversHiddenCauses(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}))
	owner := model.User{Username: "upgrade-hold-owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Migrator().DropColumn(&model.AdtySite{}, "SettleHolds"))
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "hold-upgrade", Status: model.AdtySiteStatusActive, SettleHoldReason: "legacy investigation must survive"}
	require.NoError(t, db.Omit("SettleHolds").Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{SiteId: site.Id, OperationKey: "hold-upgrade-review", ReviewStatus: model.AdtyEarningNeedsReview}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{SiteId: site.Id, Kind: AdtyAnomalyOperatingShortfall, Ref: "hold-upgrade-shortfall", Status: "open"}).Error)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}))
	require.NoError(t, model.MigrateAdtySettlementHolds(db))
	require.NoError(t, db.First(&site, site.Id).Error)
	want := map[string]string{model.AdtyHoldLegacyManual: "legacy investigation must survive", model.AdtyHoldEarningReview: model.AdtyEarningReviewHoldReason, model.AdtyHoldOperatingShortfall: AdtyAnomalyOperatingShortfall}
	assert.Equal(t, want, site.AdtySettlementHolds())
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}))
	require.NoError(t, model.MigrateAdtySettlementHolds(db))
	require.NoError(t, db.First(&site, site.Id).Error)
	assert.Equal(t, want, site.AdtySettlementHolds())
}

func TestPG18HeldSiteCannotAddGiftOrCommissionFunding(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyManualRefund{}))
	owner := model.User{Username: "held-funding-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "held-funding", Status: model.AdtySiteStatusActive, SettleHoldReason: "manual financial investigation"}
	require.NoError(t, db.Create(&site).Error)
	customer := model.User{Username: "held-funding-customer", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Username: "held-funding-inviter", SiteId: site.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&customer).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, EnsureAdtySiteWallets(site.Id))
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(100), AdtySiteWalletChange{Type: "test_seed", IdempotencyKey: "held-funding-seed"})
	require.NoError(t, err)
	makeOrder := func(trade string) model.PaymentOrder {
		return model.PaymentOrder{TradeNo: trade, UserId: customer.Id, SiteId: site.Id, SiteOwnerUserId: owner.Id, Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup, Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(100), CreditQuota: 55_000_000, BonusUSD: decimal.NewFromInt(10)}
	}
	order := makeOrder("held-funding-new-reserve")
	err = db.Transaction(func(tx *gorm.DB) error {
		var locked model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&locked, site.Id).Error; err != nil {
			return err
		}
		return ReserveAdtySiteGiftTx(tx, &order)
	})
	assert.Error(t, err, "new gift reservation must be blocked while held")
	order = makeOrder("held-funding-pending-gift")
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{TradeNo: order.TradeNo, SiteId: site.Id, UserId: customer.Id, Status: model.AdtyGiftFulfillmentPending, BonusUSD: decimal.NewFromInt(10), BonusQuota: 5_000_000}).Error)
	done, err := fulfillPendingAdtyGiftFulfillment(order.TradeNo)
	assert.False(t, done, "pending gift cannot acquire new funds")
	assert.True(t, err == nil || err == errGiftGuaranteeShort || err == ErrAdtySiteSettlementHeld)
	commission := model.ReferralCommission{ProgramKind: model.ReferralProgramSiteInvite, SiteId: site.Id, AffiliateUserId: inviter.Id, InviteeUserId: customer.Id, SourceType: "consume_hourly", SourceTradeNo: "held-funding-commission", CommissionAmount: decimal.NewFromInt(10), Status: model.AdtySiteCommissionPendingCoverage}
	require.NoError(t, db.Create(&commission).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := coverAdtySiteInviteCommissionTx(tx, int64(commission.Id), time.Now(), true)
		return err
	}))
	require.NoError(t, db.First(&commission, commission.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionPendingCoverage, commission.Status)
	assert.True(t, commission.CoveredUSD.IsZero())
	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
	assert.True(t, wallet.FrozenUSD.IsZero())
	require.NoError(t, db.First(&customer, customer.Id).Error)
	assert.Zero(t, customer.Quota)
	// A fully funded original promise needs no new site funds. Preserve that
	// legitimate delivery even if a hold appears after its reservation.
	prepaid := makeOrder("held-funding-original-promise")
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var locked model.AdtySite
		if err := model.AdtyLockForUpdate(tx).First(&locked, site.Id).Error; err != nil {
			return err
		}
		if err := model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldLegacyManual, ""); err != nil {
			return err
		}
		if err := ReserveAdtySiteGiftTx(tx, &prepaid); err != nil {
			return err
		}
		return model.SetAdtySettlementHoldTx(tx, &locked, model.AdtyHoldLegacyManual, "new investigation")
	}))
	require.NoError(t, db.Create(&prepaid).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{TradeNo: prepaid.TradeNo, SiteId: site.Id, UserId: customer.Id, Status: model.AdtyGiftFulfillmentPending, BonusUSD: decimal.NewFromInt(10), BonusQuota: 5_000_000}).Error)
	done, err = fulfillPendingAdtyGiftFulfillment(prepaid.TradeNo)
	require.NoError(t, err)
	assert.True(t, done)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	assert.Equal(t, 5_000_000, customer.Quota)
	var stored model.AdtyGiftFulfillment
	require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&stored).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentPending, stored.Status, "the separate unfunded promise remains pending")
}
