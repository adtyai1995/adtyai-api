package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func setupModeFRound20TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyOperatingPrincipalEvent{},
	))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	return db
}

func TestModeF_R20_03_UnboundMainReferralSettlementLocksUserAndPrelocksSpends(t *testing.T) {
	db := setupModeFRound20TestDB(t)

	user := model.User{Id: 20031, Username: "unbound_r20", Role: 1, Status: 1, SiteId: 0}
	require.NoError(t, db.Create(&user).Error)

	now := time.Now().Unix()
	// Two settled spends in H1 with id(spend1) < id(spend2), reversed in reverse order in H2.
	spend1 := model.AdtyOperatingPrincipalEvent{
		SiteId: 0, UserId: user.Id, EventType: model.AdtyPrincipalEventTypeConsume,
		Direction: "spend", OperationKey: "direct:req20:2", Quota: 1000,
		Settled: true, HourSlot: "2026-12-19 01:00",
		Metadata:  `{"trade_no":"T-R20","gross":"2","quota":1000}`,
		CreatedAt: now - 7200,
	}
	spend2 := model.AdtyOperatingPrincipalEvent{
		SiteId: 0, UserId: user.Id, EventType: model.AdtyPrincipalEventTypeConsume,
		Direction: "spend", OperationKey: "direct:req20:10", Quota: 1000,
		Settled: true, HourSlot: "2026-12-19 01:00",
		Metadata:  `{"trade_no":"T-R20","gross":"2","quota":1000}`,
		CreatedAt: now - 7100,
	}
	require.NoError(t, db.Create(&spend1).Error)
	require.NoError(t, db.Create(&spend2).Error)

	// Refund event arrives referencing both spends (lexicographically :10 < :2, opposite of id ASC).
	refund := model.AdtyOperatingPrincipalEvent{
		SiteId: 0, UserId: user.Id, EventType: model.AdtyPrincipalEventTypeConsume,
		Direction: "refund", OperationKey: "refund:req20:downward", Quota: -1500,
		Settled: false,
		Metadata:  `{"sources":{"direct:req20:10":1000,"direct:req20:2":500}}`,
		CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&refund).Error)

	// Unbound customer binding still succeeds and settles cleanly without error.
	var binding model.ReferralBinding
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		binding, err = mainReferralSettlementBinding(tx, user.Id)
		return err
	}))
	assert.Zero(t, binding.Id)

	_, err := settleMainReferralConsumeHourTx("2026-12-19 02:00", now-1800, now)
	require.NoError(t, err)

	var after model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.First(&after, refund.Id).Error)
	assert.True(t, after.Settled)
}

func TestModeF_R20_04_RecoverExternalPartnerAdjustsCreditedAndClawedUSD(t *testing.T) {
	db := setupModeFRound20TestDB(t)

	now := time.Now().Unix()
	referrerSite := model.AdtySite{Id: 20401, OwnerUserId: 20411, Subdomain: "ref204", Status: model.AdtySiteStatusActive}
	referredSite := model.AdtySite{Id: 20402, OwnerUserId: 20412, Subdomain: "sub204", Status: model.AdtySiteStatusActive, ReferrerSiteId: referrerSite.Id}
	require.NoError(t, db.Create(&referrerSite).Error)
	require.NoError(t, db.Create(&referredSite).Error)

	wallet := model.AdtySiteWallet{
		SiteId:  referrerSite.Id,
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.RequireFromString("5.00000000"),
	}
	require.NoError(t, db.Create(&wallet).Error)

	// Case 1: Settled commission ($5 credited) reversed in full from earnings wallet.
	settledRow := model.ReferralCommission{
		SiteId:           referrerSite.Id,
		ReferredSiteId:   referredSite.Id,
		ProgramKind:      model.ReferralProgramSitePartner,
		SourceTradeNo:    "partner:20401:20402:2026-12-19 01:00",
		CommissionAmount: decimal.RequireFromString("5"),
		CreditedUSD:      decimal.RequireFromString("5"),
		ClawedUSD:        decimal.Zero,
		Status:           "settled",
		CreatedAt:        now - 3600,
	}
	require.NoError(t, db.Create(&settledRow).Error)

	var recovered, carry decimal.Decimal
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		recovered, carry, err = recoverExternalPartnerTx(tx, 9901, 1001, &settledRow, decimal.RequireFromString("5"))
		return err
	}))
	assert.True(t, recovered.Equal(decimal.RequireFromString("5")))
	assert.True(t, carry.IsZero())

	var reloaded model.ReferralCommission
	require.NoError(t, db.First(&reloaded, settledRow.Id).Error)
	assert.True(t, reloaded.CreditedUSD.IsZero(), "credited_usd must decrease by wallet deduction (got %s)", reloaded.CreditedUSD)
	assert.True(t, reloaded.ClawedUSD.Equal(decimal.RequireFromString("5")), "clawed_usd must increase by wallet deduction (got %s)", reloaded.ClawedUSD)

	// Case 2: Partially credited pending commission ($5 total, $2 credited, $3 pending), wallet has $1 -> $3 unfunded + $1 cash + $1 carry.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("id = ?", wallet.Id).Update("balance", decimal.RequireFromString("1")).Error)
	partialRow := model.ReferralCommission{
		SiteId:           referrerSite.Id,
		ReferredSiteId:   referredSite.Id,
		ProgramKind:      model.ReferralProgramSitePartner,
		SourceTradeNo:    "partner:20401:20402:2026-12-19 02:00",
		CommissionAmount: decimal.RequireFromString("5"),
		CreditedUSD:      decimal.RequireFromString("2"),
		ClawedUSD:        decimal.Zero,
		Status:           model.ReferralCommissionStatusPending,
		CreatedAt:        now - 1800,
	}
	require.NoError(t, db.Create(&partialRow).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		recovered, carry, err = recoverExternalPartnerTx(tx, 9902, 1002, &partialRow, decimal.RequireFromString("5"))
		return err
	}))
	assert.True(t, recovered.Equal(decimal.RequireFromString("4")))
	assert.True(t, carry.Equal(decimal.RequireFromString("1")))

	var reloadedPartial model.ReferralCommission
	require.NoError(t, db.First(&reloadedPartial, partialRow.Id).Error)
	assert.Equal(t, "settled", reloadedPartial.Status)
	assert.True(t, reloadedPartial.CreditedUSD.Equal(decimal.RequireFromString("1")), "credited_usd should reflect net +2-1=1 (got %s)", reloadedPartial.CreditedUSD)
	assert.True(t, reloadedPartial.ClawedUSD.Equal(decimal.RequireFromString("4")), "clawed_usd should reflect 3 unfunded + 1 cash = 4 (got %s)", reloadedPartial.ClawedUSD)
	// Conservation invariant: commission_amount - offset - credited - clawed == 0
	rem := reloadedPartial.CommissionAmount.Sub(reloadedPartial.OffsetAppliedUSD).Sub(reloadedPartial.CreditedUSD).Sub(reloadedPartial.ClawedUSD)
	assert.True(t, rem.IsZero(), "unreleased remainder must be 0, got %s", rem)
}
