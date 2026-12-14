package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSiteFinanceMarginOverdraftTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		_ = sqlDB.Close()
	})
	return db
}

func TestSiteSpreadWithdrawalMaturity(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupSiteFinanceMarginOverdraftTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningDaily{}, &model.AdtyWithdrawal{}))
		checkSiteSpreadWithdrawalMaturity(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkSiteSpreadWithdrawalMaturity(t, openIsolatedServicePG18DB(t))
	})
}

func checkSiteSpreadWithdrawalMaturity(t *testing.T, db *gorm.DB) {
	t.Helper()
	posted := time.Date(2026, 11, 6, 14, 25, 37, 0, time.UTC)
	now := posted
	db.Config.NowFunc = func() time.Time { return now }
	site := model.AdtySite{Id: 19, OwnerUserId: 93, Status: model.AdtySiteStatusClosed, Subdomain: "maturity"}
	require.NoError(t, db.Create(&site).Error)
	// A pre-upgrade spread credit, even one posted seconds before the upgrade,
	// was already withdrawable. Its balance must remain available.
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(20)}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{SiteId: site.Id, WalletKind: model.AdtySiteWalletEarnings, Type: "site_earning_settlement", Delta: decimal.NewFromInt(20), IdempotencyKey: "legacy"}).Error)
	apply := func(kind, key string, delta, hold int64, source ...string) error {
		ref := "site_earning"
		if len(source) > 0 {
			ref = source[0]
		}
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(delta), AdtySiteWalletChange{
				Type: kind, RefType: ref, RefID: "2026-10-01", OperatorID: site.OwnerUserId,
				IdempotencyKey: key, HoldDelta: decimal.NewFromInt(hold),
			})
			return err
		})
	}
	require.NoError(t, apply("site_earning_settlement", "spread1", 100, 0))
	require.NoError(t, apply("site_earning_settlement", "spread1", 100, 0))
	// A refund of an earlier, mature sale cannot release fresh spread.
	require.NoError(t, apply("site_earning_settlement", "earlier-refund", -20, 0))
	require.ErrorIs(t, apply("earning_withdraw_freeze", "after-earlier-refund", 0, 1), ErrAdtySiteWalletInsufficient)
	require.NoError(t, apply("site_referral_earning", "replacement-partner", 20, 0, "site_partner"))
	require.NoError(t, apply("site_referral_earning", "released-partner", 7, 0, "site_partner"))
	// An internal reservation can use recent spread. Releasing that reservation
	// must restore its original date, including across a spend and reversal.
	require.NoError(t, apply("gift_reserve", "reserve", 0, 50, "topup"))
	require.NoError(t, apply("gift_spend", "spend", -30, -30, "topup"))
	require.NoError(t, apply("gift_spend", "undo-spend", 30, 30, "topup"))
	require.NoError(t, apply("gift_release", "release", 0, -50, "topup"))
	balances, err := GetAdtyOwnerBalances(&site, site.OwnerUserId)
	require.NoError(t, err)
	assert.Equal(t, "100", balances.MaturingUSD.String())
	assert.Equal(t, "27", balances.AvailableUSD.String())
	encodedBalances, err := common.Marshal(balances)
	require.NoError(t, err)
	var balanceFields map[string]any
	require.NoError(t, common.Unmarshal(encodedBalances, &balanceFields))
	assert.Equal(t, "127", balanceFields["operating_available_usd"], "operating funds include immature spread, after holds")
	assert.Equal(t, posted.Add(24*time.Hour).Unix(), balances.NextUnlockAt)
	require.ErrorIs(t, apply("earning_withdraw_freeze", "too-early", 0, 28), ErrAdtySiteWalletInsufficient)
	require.NoError(t, apply("earning_withdraw_freeze", "prior-funds", 0, 27))
	require.NoError(t, apply("earning_withdraw_paid", "prior-paid", -27, -27))
	require.ErrorIs(t, apply("earning_withdraw_freeze", "after-paid", 0, 1), ErrAdtySiteWalletInsufficient)
	require.NoError(t, apply("earning_to_margin", "use-for-margin", -40, 0))
	require.NoError(t, apply("site_earning_settlement", "refund", -10, 0))
	now = posted.Add(time.Hour)
	require.NoError(t, apply("site_earning_settlement", "spread2", 25, 0))
	// With only immature funds, a refund can belong to the earlier batch.
	require.NoError(t, apply("site_earning_settlement", "refund-first-batch", -20, 0))
	now = posted.Add(24*time.Hour - time.Second)
	require.ErrorIs(t, apply("earning_withdraw_freeze", "just-before", 0, 1), ErrAdtySiteWalletInsufficient)
	now = posted.Add(24 * time.Hour)
	balances, err = GetAdtyOwnerBalances(&site, site.OwnerUserId)
	require.NoError(t, err)
	assert.Equal(t, "25", balances.MaturingUSD.String())
	assert.Equal(t, "30", balances.AvailableUSD.String())
	encodedBalances, err = common.Marshal(balances)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(encodedBalances, &balanceFields))
	assert.Equal(t, "55", balanceFields["operating_available_usd"])
	assert.Equal(t, posted.Add(25*time.Hour).Unix(), balances.NextUnlockAt)
	require.ErrorIs(t, apply("earning_withdraw_freeze", "unlocked-first-only", 0, 31), ErrAdtySiteWalletInsufficient)
	require.NoError(t, apply("earning_withdraw_freeze", "first-mature", 0, 30))
	now = posted.Add(25 * time.Hour)
	require.NoError(t, apply("earning_withdraw_freeze", "second-mature", 0, 25))
}

func TestMarginExcessOnlySettleAndCancelSucceedAfterAllowOverdraft(t *testing.T) {
	db := setupSiteFinanceMarginOverdraftTestDB(t)

	owner := model.User{Id: 11, Username: "margin_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{Id: 11, OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "margin11"}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, EnsureAdtySiteWallets(site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Update("required_balance", decimal.NewFromInt(100)).Error)

	// Fund margin to $150 ($50 excess above $100 floor).
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(150), AdtySiteWalletChange{
		Type: "margin_topup", RefType: "test", RefID: "m1", IdempotencyKey: "margin:seed:1",
	})
	require.NoError(t, err)

	applyTx := func(delta decimal.Decimal, change AdtySiteWalletChange) error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, delta, change)
			return err
		})
	}

	// Freeze two $20 MarginExcessOnly vouchers (total ExcessFrozenUSD = $40).
	require.NoError(t, applyTx(decimal.Zero, AdtySiteWalletChange{
		Type: "voucher_freeze", RefType: "voucher", RefID: "v1", IdempotencyKey: "vf:1",
		HoldDelta: decimal.NewFromInt(20), MarginExcessOnly: true,
	}))
	require.NoError(t, applyTx(decimal.Zero, AdtySiteWalletChange{
		Type: "voucher_freeze", RefType: "voucher", RefID: "v2", IdempotencyKey: "vf:2",
		HoldDelta: decimal.NewFromInt(20), MarginExcessOnly: true,
	}))

	// Simulate an AllowOverdraft debit that drops Balance below TotalFrozen ($150 -> $10 < $40).
	require.NoError(t, applyTx(decimal.NewFromInt(-140), AdtySiteWalletChange{
		Type: "forced_debit", RefType: "test", RefID: "od1", IdempotencyKey: "od:1",
		AllowOverdraft: true,
	}))

	// New MarginExcessOnly freeze (netNewUse > 0) must still fail with ErrAdtySiteWalletInsufficient.
	err = applyTx(decimal.Zero, AdtySiteWalletChange{
		Type: "voucher_freeze", RefType: "voucher", RefID: "v3", IdempotencyKey: "vf:3",
		HoldDelta: decimal.NewFromInt(5), MarginExcessOnly: true,
	})
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)

	// Settling already-frozen v1 (delta = -20, HoldDelta = -20 -> netNewUse = 0) MUST succeed even though Balance goes to -10.
	require.NoError(t, applyTx(decimal.NewFromInt(-20), AdtySiteWalletChange{
		Type: "voucher_spend", RefType: "voucher", RefID: "v1", IdempotencyKey: "vs:1",
		HoldDelta: decimal.NewFromInt(-20), MarginExcessOnly: true,
	}))

	// Canceling already-frozen v2 (delta = 0, HoldDelta = -20 -> netNewUse = -20) MUST succeed even while Balance is -10.
	require.NoError(t, applyTx(decimal.Zero, AdtySiteWalletChange{
		Type: "voucher_release", RefType: "voucher", RefID: "v2", IdempotencyKey: "vr:2",
		HoldDelta: decimal.NewFromInt(-20), MarginExcessOnly: true,
	}))

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.Balance.Equal(decimal.NewFromInt(-10)), "expected balance -10, got %s", margin.Balance)
	assert.True(t, margin.ExcessFrozenUSD.IsZero(), "expected excess_frozen_usd 0, got %s", margin.ExcessFrozenUSD)
}

func TestSaveAdtySiteTiersCanonicalLockAndLogUsageDecimalParsing(t *testing.T) {
	db := setupSiteFinanceMarginOverdraftTestDB(t)

	factor1 := decimal.RequireFromString("0.80")
	factor2 := decimal.RequireFromString("0.75")
	require.NoError(t, SaveAdtySiteTiers([]model.AdtySiteTier{
		{Code: "silver", Name: "Silver", CostFactor: &factor1, DepositUSD: decimal.NewFromInt(100), Enabled: true},
	}))
	site := model.AdtySite{
		Id: 21, OwnerUserId: 21, Status: model.AdtySiteStatusActive, Subdomain: "tier21",
		TierCode: "silver", TierCostFactor: &factor1,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, EnsureAdtySiteWallets(site.Id))

	require.NoError(t, UpdateAdtySiteTiers([]model.AdtySiteTier{
		{Code: "silver", Name: "Silver Updated", CostFactor: &factor2, DepositUSD: decimal.NewFromInt(250), Enabled: true},
	}))

	var reloaded model.AdtySite
	require.NoError(t, db.First(&reloaded, site.Id).Error)
	require.NotNil(t, reloaded.TierCostFactor)
	assert.True(t, reloaded.TierCostFactor.Equal(factor2))

	var margin model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&margin).Error)
	assert.True(t, margin.RequiredBalance.Equal(decimal.NewFromInt(250)))

	// Verify decimal string parsing in adtyLogUsageEarning avoids float64 drift.
	oneUSD := int(common.QuotaPerUnitDecimal().IntPart())
	earning, ok := adtyLogUsageEarning(model.Log{
		Type:  model.LogTypeConsume,
		Quota: 120 * oneUSD,
		Other: `{"admin_info":{"site_id":21,"site_markup":1.2,"site_cost_factor":0.7}}`,
	}, 21)
	require.True(t, ok)
	assert.True(t, earning.Equal(decimal.NewFromInt(20)), "expected exact $20 spread, got %s", earning)
}
