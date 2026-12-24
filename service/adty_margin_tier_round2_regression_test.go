package service

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRound2MarginTierTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	InitAdtyHooks()
	db, _, _ := setupPartnerV2TestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AdtyVoucher{},
		&model.AdtyVoucherLiability{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtySiteCustomer{},
	))
	seedPartnerV2ThreeTiers(t)
	ResetAdtyVoucherGuesses()
	t.Cleanup(ResetAdtyVoucherGuesses)
	return db
}

func TestPG18HeldSiteFinancialAdjustmentKeepsCommittedReplay(t *testing.T) {
	InitAdtyHooks()
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFinancialAdjustment{}))
	owner := model.User{Username: "held-adjust-owner", Status: common.UserStatusEnabled}
	root := model.User{Username: "held-adjust-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&root).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "held-adjust", Status: model.AdtySiteStatusActive, TierMode: AdtySiteTierModeManual}
	require.NoError(t, db.Create(&site).Error)
	customer := model.User{Username: "held-adjust-customer", SiteId: site.Id, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&customer).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "HELD_ADJUST_ORDER", UserId: customer.Id, SiteId: site.Id,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(1)}).Error)
	require.NoError(t, EnsureAdtySiteWallets(site.Id))
	for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin} {
		_, err := ApplyAdtySiteWalletChange(site.Id, kind, decimal.NewFromInt(10), AdtySiteWalletChange{Type: "test_seed", IdempotencyKey: "held-adjust-seed:" + kind})
		require.NoError(t, err)
	}
	adjust := func(source, key string) (*model.AdtyQuotaAdjustResult, error) {
		return model.AdjustUserQuotaWithLedgerForActor(customer.Id, root.Id, common.RoleRootUser, false,
			"add", 500000, "fund original order", key,
			model.AdtyQuotaAdjustProvenance{OrderRef: "HELD_ADJUST_ORDER", FundingSource: source})
	}
	first, err := adjust(model.AdtyStaffFundingSourceMargin, "pg18-held-original")
	require.NoError(t, err)
	require.False(t, first.Replayed)
	require.NoError(t, db.Model(&site).Update("settle_hold_reason", AdtyAnomalyOperatingShortfall).Error)
	for _, source := range []string{model.AdtyStaffFundingSourceMargin, model.AdtyStaffFundingSourceEarnings} {
		_, err := adjust(source, "pg18-held-new:"+source)
		require.ErrorIs(t, err, ErrAdtySiteSettlementHeld)
	}
	replay, err := adjust(model.AdtyStaffFundingSourceMargin, "pg18-held-original")
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	var count int64
	require.NoError(t, db.Model(&model.AdtyFinancialAdjustment{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	require.NoError(t, db.First(&customer, customer.Id).Error)
	require.Equal(t, 500000, customer.Quota)
}

func TestRound2P1_14_PostCommitTierRefreshCollectorDeterministicAndNoConnPoolHijack(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	owner := model.User{Id: 3001, Username: "r2_p114_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 3002, Username: "r2_p114_cust", SiteId: 301, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	root := model.User{Id: 3003, Username: "r2_p114_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{owner, cust, root} {
		require.NoError(t, db.Create(&u).Error)
	}

	cfStar := decimal.RequireFromString("0.8")
	site := model.AdtySite{
		Id: 301, OwnerUserId: owner.Id, Subdomain: "r2-p114", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cfStar, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_P114_TOPUP", UserId: cust.Id, SiteId: site.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3500 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(350),
			"required_balance": decimal.NewFromInt(300),
			"cycle_tier_usd":   decimal.NewFromInt(300),
			"cycle_number":     int64(1),
		}).Error)

	// 1. Rollback must NEVER trigger post-commit tier refresh.
	sentinelErr := errors.New("intentional rollback")
	var rolledBackCollector *model.AdtyPostCommitTierRefreshCollector
	err := db.Transaction(func(tx *gorm.DB) error {
		tx, rolledBackCollector = model.WithAdtyPostCommitTierRefresh(tx)
		origPool := tx.Statement.ConnPool
		require.NoError(t, tx.Model(&model.AdtySiteWallet{}).
			Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
			Update("balance", decimal.NewFromInt(100)).Error)
		scheduleAdtySiteAutoTierRefreshAfterTx(tx, site.Id)
		assert.Same(t, origPool, tx.Statement.ConnPool, "ConnPool must never be mutated")
		return sentinelErr
	})
	require.ErrorIs(t, err, sentinelErr)
	assert.Equal(t, []int{site.Id}, rolledBackCollector.SiteIDs())
	var afterRollback model.AdtySite
	require.NoError(t, db.First(&afterRollback, site.Id).Error)
	assert.Equal(t, "starlight", afterRollback.TierCode, "rolled-back tx must not downgrade tier")

	// 2. Unmanaged tx without collector must NOT mutate ConnPool and must NOT spawn async refresh.
	err = db.Transaction(func(tx *gorm.DB) error {
		origPool := tx.Statement.ConnPool
		require.NoError(t, tx.Model(&model.AdtySiteWallet{}).
			Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
			Update("balance", decimal.NewFromInt(200)).Error)
		scheduleAdtySiteAutoTierRefreshAfterTx(tx, site.Id)
		assert.Same(t, origPool, tx.Statement.ConnPool, "unmanaged tx ConnPool must stay untouched")
		return nil
	})
	require.NoError(t, err)
	var afterUnmanaged model.AdtySite
	require.NoError(t, db.First(&afterUnmanaged, site.Id).Error)
	assert.Equal(t, "starlight", afterUnmanaged.TierCode, "unmanaged tx without collector must not silently mutate tier")

	// 3. Managed tx with collector: deduplicated synchronous refresh executes strictly after commit.
	var commitCollector *model.AdtyPostCommitTierRefreshCollector
	err = db.Transaction(func(tx *gorm.DB) error {
		tx, commitCollector = model.WithAdtyPostCommitTierRefresh(tx)
		scheduleAdtySiteAutoTierRefreshAfterTx(tx, site.Id)
		scheduleAdtySiteAutoTierRefreshAfterTx(tx, site.Id)
		var midTx model.AdtySite
		require.NoError(t, tx.First(&midTx, site.Id).Error)
		assert.Equal(t, "starlight", midTx.TierCode, "refresh must not run before commit")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []int{site.Id}, commitCollector.SiteIDs(), "collector must deduplicate site IDs")
	model.FlushAdtyPostCommitTierRefresh(commitCollector)

	var afterFlush model.AdtySite
	require.NoError(t, db.First(&afterFlush, site.Id).Error)
	assert.Equal(t, "diamond", afterFlush.TierCode, "synchronous post-commit flush must immediately downgrade starlight -> diamond when margin is $200")

	// 4. Non-transactional call (tx == nil) refreshes synchronously.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.NewFromInt(350)).Error)
	scheduleAdtySiteAutoTierRefreshAfterTx(nil, site.Id)
	var afterSync model.AdtySite
	require.NoError(t, db.First(&afterSync, site.Id).Error)
	assert.Equal(t, "starlight", afterSync.TierCode, "non-tx schedule call must refresh synchronously")

	// 5. End-to-end AdjustUserQuotaWithLedgerForActor using margin funding commits cleanly and flushes post-commit collector.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(550),
			"required_balance": decimal.NewFromInt(300),
			"cycle_tier_usd":   decimal.NewFromInt(300),
		}).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", cust.Id).Update("quota", 100*oneUSD).Error)
	_, err = model.AdjustUserQuotaWithLedgerForActor(
		cust.Id, root.Id, common.RoleRootUser, false,
		"add", int(100*oneUSD),
		"r2 p114 margin funded adjust", "r2-p114-adj-1",
		model.AdtyQuotaAdjustProvenance{
			OrderRef:      "R2_P114_TOPUP",
			FundingSource: model.AdtyStaffFundingSourceMargin,
		},
	)
	require.NoError(t, err)
	var mAfterAdj model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&mAfterAdj).Error)
	assert.True(t, mAfterAdj.Balance.Equal(decimal.NewFromInt(450)), "expected margin balance 450 after $100 adjustment, got %s", mAfterAdj.Balance)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("settle_hold_reason", AdtyAnomalyOperatingShortfall).Error)
	for _, funding := range []string{model.AdtyStaffFundingSourceMargin, model.AdtyStaffFundingSourceEarnings} {
		_, holdErr := model.AdjustUserQuotaWithLedgerForActor(cust.Id, root.Id, common.RoleRootUser, false,
			"add", int(oneUSD), "held site funding", "held-source-"+funding,
			model.AdtyQuotaAdjustProvenance{OrderRef: "R2_P114_TOPUP", FundingSource: funding})
		require.ErrorIs(t, holdErr, ErrAdtySiteSettlementHeld)
	}
	replay, err := model.AdjustUserQuotaWithLedgerForActor(cust.Id, root.Id, common.RoleRootUser, false,
		"add", int(100*oneUSD), "r2 p114 margin funded adjust", "r2-p114-adj-1",
		model.AdtyQuotaAdjustProvenance{OrderRef: "R2_P114_TOPUP", FundingSource: model.AdtyStaffFundingSourceMargin})
	require.NoError(t, err, "an already committed request remains replayable while held")
	require.True(t, replay.Replayed)
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("settle_hold_reason", "").Error)

	// 6. End-to-end ApplyBillingSettlement spending margin-backed bonus triggers synchronous post-commit downgrade (no sleep).
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
		"tier_code": "starlight", "tier_mode": AdtySiteTierModeAuto,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(320),
			"frozen_usd":       decimal.NewFromInt(50),
			"required_balance": decimal.NewFromInt(300),
			"cycle_tier_usd":   decimal.NewFromInt(300),
			"cycle_number":     int64(1),
		}).Error)
	giftTradeNo := "R2_P114_GIFT_TOPUP"
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: giftTradeNo, UserId: cust.Id, SiteId: site.Id, SiteOwnerUserId: owner.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(200), CreditQuota: 200 * oneUSD,
		BonusUSD: decimal.NewFromInt(50), GiftFulfillmentStatus: model.AdtyGiftFulfillmentFulfilled,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo: giftTradeNo, UserId: cust.Id, SiteId: site.Id,
		Status: model.AdtyGiftFulfillmentFulfilled, BonusUSD: decimal.NewFromInt(50), BonusQuota: 50 * oneUSD,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, WalletId: mAfterAdj.Id,
		WalletKind: model.AdtySiteWalletMargin, Delta: decimal.Zero, HoldDelta: decimal.NewFromInt(50),
		BalanceBefore: decimal.NewFromInt(320), BalanceAfter: decimal.NewFromInt(320),
		Type: "gift_reserve", RefType: "topup", RefId: giftTradeNo, IdempotencyKey: "r2-p114-gift-res:margin",
	}).Error)
	require.NoError(t, db.Where("user_id = ?", cust.Id).Delete(&model.AdtyFundBatch{}).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId: cust.Id, SiteId: model.AdtyFundBatchSiteID(site.Id), Source: giftTradeNo, Kind: model.AdtyFundBatchKindBonus,
		Original: 50 * oneUSD, Remaining: 50 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", cust.Id).Update("quota", 50*oneUSD).Error)
	opKey := "direct:r2-p114-req:1"
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: opKey, EarningRootKey: "request:r2-p114-req",
		Kind: "direct", State: model.BillingSettlePending,
		UserId: cust.Id, SiteId: site.Id,
		ReservedQuota: 0, ActualQuota: int(50 * oneUSD),
	}).Error)
	_, applied, err := model.ApplyBillingSettlement(opKey)
	require.NoError(t, err)
	assert.True(t, applied)
	var siteAfterSettle model.AdtySite
	require.NoError(t, db.First(&siteAfterSettle, site.Id).Error)
	assert.Equal(t, "diamond", siteAfterSettle.TierCode, "ApplyBillingSettlement must synchronously downgrade starlight -> diamond after margin drops to $270")
	var marginAfterSettle model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&marginAfterSettle).Error)
	assert.True(t, marginAfterSettle.Balance.Equal(decimal.NewFromInt(270)), "expected margin balance 270 after $50 bonus spend, got %s", marginAfterSettle.Balance)
	assert.True(t, marginAfterSettle.CycleTierUSD.IsZero(), "downgrade to diamond ($0) must lower cycle_tier_usd to 0")
}

func TestRound2P1_15_UpgradeMarginCycleSyncAndVoucherFulfillmentOrder(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	root := model.User{Id: 3101, Username: "r2_p115_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerA := model.User{Id: 3102, Username: "r2_p115_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerB := model.User{Id: 3103, Username: "r2_p115_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	custA := model.User{Id: 3104, Username: "r2_p115_cust_a", SiteId: 311, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	custB := model.User{Id: 3105, Username: "r2_p115_cust_b", SiteId: 312, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	affB := model.User{Id: 3106, Username: "r2_p115_aff_b", SiteId: 312, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{root, ownerA, ownerB, custA, custB, affB} {
		require.NoError(t, db.Create(&u).Error)
	}

	cfDiamond := decimal.RequireFromString("0.9")
	siteA := model.AdtySite{
		Id: 311, OwnerUserId: ownerA.Id, Subdomain: "r2-p115-a", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cfDiamond, CreatedAt: now - 3600,
	}
	siteB := model.AdtySite{
		Id: 312, OwnerUserId: ownerB.Id, Subdomain: "r2-p115-b", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cfDiamond, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, db.Create(&siteB).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteA.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteB.Id))

	// Site A has $3500 customer principal (>= starlight $3000) and $600 earnings.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_P115_TOPUP_A1", UserId: custA.Id, SiteId: siteA.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3500 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(600)).Error)

	// 1. 0-tier (diamond) -> earning_to_margin $300 -> auto-upgrades to starlight ($300)
	// and atomically opens cycle #1 at cycle_tier_usd=$300 with updated MarginCycleAfter snapshot.
	require.NoError(t, TransferAdtyEarningToMargin(siteA.Id, ownerA.Id, decimal.NewFromInt(300), "p115-e2m-star"))

	var sA model.AdtySite
	require.NoError(t, db.First(&sA, siteA.Id).Error)
	assert.Equal(t, "starlight", sA.TierCode)

	var wA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.RequiredBalance.Equal(decimal.NewFromInt(300)))
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(300)), "cycle_tier_usd must sync to 300 on upgrade, got %s", wA.CycleTierUSD)
	assert.Equal(t, int64(1), wA.CycleNumber)
	assert.True(t, wA.CycleUsedUSD.IsZero())
	require.NotNil(t, wA.CycleInitialUSD)
	assert.True(t, wA.CycleInitialUSD.Equal(decimal.NewFromInt(300)))

	var e2mLedger model.AdtySiteWalletLedger
	require.NoError(t, db.Where("site_id = ? AND wallet_kind = ? AND type = ?", siteA.Id, model.AdtySiteWalletMargin, "earning_to_margin").Order("id DESC").First(&e2mLedger).Error)
	require.NotNil(t, e2mLedger.MarginCycleAfter)
	var afterSnap adtyMarginCycleSnapshot
	require.NoError(t, common.Unmarshal([]byte(*e2mLedger.MarginCycleAfter), &afterSnap))
	assert.Equal(t, int64(1), afterSnap.CycleNumber)
	assert.True(t, afterSnap.TierUSD.Equal(decimal.NewFromInt(300)), "ledger MarginCycleAfter must reflect upgraded cycle_tier_usd=300, got %s", afterSnap.TierUSD)

	// 2. Existing positive cycle (starlight $300) with used=$200 and carry_frozen=$120, balance=$490, principal=$5500:
	// a small $10 credit (< 0.1*300) upgrades to king ($500), raises cycle_tier_usd to $500,
	// and MUST NOT reset cycle_used_usd or cycle_carry_frozen_usd (blocks 10% cycle-reset bypass).
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_P115_TOPUP_A2", UserId: custA.Id, SiteId: siteA.Id,
		Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(2000), CreditQuota: 2000 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(490),
			"cycle_used_usd":                 decimal.NewFromInt(200),
			"cycle_carry_frozen_usd":         decimal.NewFromInt(120),
			"cycle_external_topup_accum_usd": decimal.Zero,
		}).Error)

	kingLedger, _, _, err := CreditAdtySiteMarginByRootWithAudit(siteA.Id, root.Id, decimal.NewFromInt(10), "small topup crossing king", "p115-king-small")
	require.NoError(t, err)
	require.NoError(t, db.First(&sA, siteA.Id).Error)
	assert.Equal(t, "king", sA.TierCode)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.RequiredBalance.Equal(decimal.NewFromInt(500)))
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(500)), "cycle_tier_usd must rise to 500, got %s", wA.CycleTierUSD)
	assert.Equal(t, int64(1), wA.CycleNumber, "small topup < 0.1T must not increment cycle_number")
	assert.True(t, wA.CycleUsedUSD.Equal(decimal.NewFromInt(200)), "cycle_used_usd must NOT be cleared on tier upgrade, got %s", wA.CycleUsedUSD)
	assert.True(t, wA.CycleCarryFrozenUSD.Equal(decimal.NewFromInt(120)), "cycle_carry_frozen_usd must NOT be cleared on tier upgrade, got %s", wA.CycleCarryFrozenUSD)
	assert.True(t, wA.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(10)))
	require.NotNil(t, kingLedger.MarginCycleAfter)
	var kingSnap adtyMarginCycleSnapshot
	require.NoError(t, common.Unmarshal([]byte(*kingLedger.MarginCycleAfter), &kingSnap))
	assert.True(t, kingSnap.TierUSD.Equal(decimal.NewFromInt(500)))
	assert.True(t, kingSnap.UsedUSD.Equal(decimal.NewFromInt(200)))

	// 3. Re-entry from 0-tier after prior cycle #1:
	// First downgrade manually to diamond ($0) -> cycle_tier_usd becomes 0 while cycle_number stays 1 & cycle_used stays 200.
	_, err = SetAdtySiteTier(siteA.Id, "diamond", AdtySiteTierModeManual, now)
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.CycleTierUSD.IsZero())
	assert.Equal(t, int64(1), wA.CycleNumber)
	assert.True(t, wA.CycleUsedUSD.Equal(decimal.NewFromInt(200)))

	// Manual SetAdtySiteTier back to starlight ($300) raises cycle_tier_usd to 300 WITHOUT clearing cycle_used_usd=200.
	_, err = SetAdtySiteTier(siteA.Id, "starlight", AdtySiteTierModeManual, now)
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.Equal(t, int64(1), wA.CycleNumber)
	assert.True(t, wA.CycleUsedUSD.Equal(decimal.NewFromInt(200)))

	// Downgrade to diamond ($0) again, set auto mode + balance=$250 + cycle_external_topup_accum_usd=0;
	// then credit $50 (>= 0.1*300 = $30) -> auto-upgrades to starlight ($300) AND opens cycle #2 with cycle_used_usd=0!
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteA.Id).Updates(map[string]any{
		"tier_code": "diamond", "tier_mode": AdtySiteTierModeAuto,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(250),
			"required_balance":               decimal.Zero,
			"cycle_tier_usd":                 decimal.Zero,
			"cycle_number":                   int64(1),
			"cycle_used_usd":                 decimal.NewFromInt(200),
			"cycle_external_topup_accum_usd": decimal.Zero,
		}).Error)
	reopenLedger, _, _, err := CreditAdtySiteMarginByRootWithAudit(siteA.Id, root.Id, decimal.NewFromInt(50), "re-enter starlight >= 10%", "p115-reenter-50")
	require.NoError(t, err)
	require.NoError(t, db.First(&sA, siteA.Id).Error)
	assert.Equal(t, "starlight", sA.TierCode)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.Equal(t, int64(2), wA.CycleNumber)
	assert.True(t, wA.CycleUsedUSD.IsZero(), "qualified >= 0.1*newDeposit credit on re-entry must open new cycle and reset cycle_used_usd")
	require.NotNil(t, reopenLedger.MarginCycleAfter)
	var reopenSnap adtyMarginCycleSnapshot
	require.NoError(t, common.Unmarshal([]byte(*reopenLedger.MarginCycleAfter), &reopenSnap))
	assert.Equal(t, int64(2), reopenSnap.CycleNumber)
	assert.True(t, reopenSnap.TierUSD.Equal(decimal.NewFromInt(300)))

	// 3b. Re-entry from 0-tier (historical CycleNumber=2, CycleUsedUSD=270) via tiny $10 (< 0.1*300)
	// crossing balance $290 -> $300 upgrades to starlight ($300) and raises cycle_tier_usd=300,
	// but MUST NOT clear CycleUsedUSD=270 (blocks $0.01/small-topup re-entry cycle-reset exploit).
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteA.Id).Updates(map[string]any{
		"tier_code": "diamond", "tier_mode": AdtySiteTierModeAuto,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(290),
			"required_balance":               decimal.Zero,
			"cycle_tier_usd":                 decimal.Zero,
			"cycle_number":                   int64(2),
			"cycle_used_usd":                 decimal.NewFromInt(270),
			"cycle_external_topup_accum_usd": decimal.Zero,
		}).Error)
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(siteA.Id, root.Id, decimal.NewFromInt(10), "re-enter starlight < 10%", "p115-reenter-10")
	require.NoError(t, err)
	require.NoError(t, db.First(&sA, siteA.Id).Error)
	assert.Equal(t, "starlight", sA.TierCode)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.Equal(t, int64(2), wA.CycleNumber)
	assert.True(t, wA.CycleUsedUSD.Equal(decimal.NewFromInt(270)), "small re-entry topup < 0.1*newDeposit must preserve cycle_used_usd=270, got %s", wA.CycleUsedUSD)
	assert.True(t, wA.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(10)))

	// 3c. Initial 0-tier (CycleNumber=0, Balance=250, Frozen=100 -> netFree=200 < 300 after +$50)
	// crediting $50 (>= 0.1*300) upgrades to starlight ($300) AND opens cycle #1 via >= 0.1*newDeposit rule.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteA.Id).Updates(map[string]any{
		"tier_code": "diamond", "tier_mode": AdtySiteTierModeAuto,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(250),
			"frozen_usd":                     decimal.NewFromInt(100),
			"required_balance":               decimal.Zero,
			"cycle_tier_usd":                 decimal.Zero,
			"cycle_number":                   int64(0),
			"cycle_used_usd":                 decimal.Zero,
			"cycle_carry_frozen_usd":         decimal.Zero,
			"cycle_external_topup_accum_usd": decimal.Zero,
		}).Error)
	frozenUpgradeLedger, _, _, err := CreditAdtySiteMarginByRootWithAudit(siteA.Id, root.Id, decimal.NewFromInt(50), "initial upgrade with frozen hold", "p115-init-frozen-50")
	require.NoError(t, err)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&wA).Error)
	assert.True(t, wA.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.Equal(t, int64(1), wA.CycleNumber)
	assert.True(t, wA.CycleCarryFrozenUSD.Equal(decimal.NewFromInt(100)))
	require.NotNil(t, frozenUpgradeLedger.MarginCycleAfter)
	var frozenUpgradeSnap adtyMarginCycleSnapshot
	require.NoError(t, common.Unmarshal([]byte(*frozenUpgradeLedger.MarginCycleAfter), &frozenUpgradeSnap))
	assert.Equal(t, int64(1), frozenUpgradeSnap.CycleNumber)
	assert.True(t, frozenUpgradeSnap.TierUSD.Equal(decimal.NewFromInt(300)))

	// 4. Margin voucher redemption order: RefreshAdtySiteAutoTier MUST run BEFORE
	// ResumePendingAdtyGiftFulfillments and ResumeAdtySiteInviteCoverage so the newly
	// opened starlight ($300) margin cycle immediately covers pending gift & invite commission!
	require.NoError(t, SetAdtyVoucherIssuanceLimit(root.Id, decimal.NewFromInt(10000)))
	// Enable margin coverage authorizations for site B (bonus margin fill + site invite commission margin fill).
	require.NoError(t, db.Create(&model.Option{
		Key:   adty_setting.TopupSettingKeySiteBonusMarginFill,
		Value: `{"312":true}`,
	}).Error)
	require.NoError(t, db.Create(&model.Option{
		Key:   commissionMarginOptionKey(siteB.Id),
		Value: "1",
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_P115_TOPUP_B1", UserId: custB.Id, SiteId: siteB.Id, SiteOwnerUserId: ownerB.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3520 * oneUSD,
		BonusUSD: decimal.NewFromInt(20), GiftFulfillmentStatus: model.AdtyGiftFulfillmentPending,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo: "R2_P115_TOPUP_B1", UserId: custB.Id, SiteId: siteB.Id,
		Status: model.AdtyGiftFulfillmentPending, BonusUSD: decimal.NewFromInt(20), BonusQuota: 20 * oneUSD,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramSiteInvite, SiteId: siteB.Id,
		AffiliateUserId: affB.Id, InviteeUserId: custB.Id,
		SourceType: "consume_hourly", SourceTradeNo: "R2_P115_INV_B1",
		CommissionAmount: decimal.NewFromInt(15), Status: model.AdtySiteCommissionPendingCoverage,
		CreatedAt: now - 60,
	}).Error)

	marginVoucher, err := IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId: root.Id, Purpose: model.AdtyVoucherPurposeSiteMargin, SiteId: siteB.Id,
		DesignatedOwnerId: ownerB.Id, AmountUSD: decimal.NewFromInt(300), Reason: "upgrade & resume coverage",
	})
	require.NoError(t, err)

	redeemed, err := RedeemAdtyVoucherWithScope(ownerB.Id, siteB.Id, marginVoucher.Code, []string{model.AdtyVoucherPurposeSiteMargin})
	require.NoError(t, err)
	assert.False(t, redeemed.Replayed)

	var sB model.AdtySite
	require.NoError(t, db.First(&sB, siteB.Id).Error)
	assert.Equal(t, "starlight", sB.TierCode)

	var wB model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteB.Id, model.AdtySiteWalletMargin).First(&wB).Error)
	assert.True(t, wB.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.Equal(t, int64(1), wB.CycleNumber)

	var giftB model.AdtyGiftFulfillment
	require.NoError(t, db.Where("trade_no = ?", "R2_P115_TOPUP_B1").First(&giftB).Error)
	assert.Equal(t, model.AdtyGiftFulfillmentFulfilled, giftB.Status, "pending gift must be fulfilled immediately via newly opened margin cycle")

	var invB model.ReferralCommission
	require.NoError(t, db.Where("source_trade_no = ?", "R2_P115_INV_B1").First(&invB).Error)
	assert.Contains(t, []string{model.AdtySiteCommissionCovered, model.AdtySiteCommissionAvailable}, invB.Status, "pending invite commission must be covered immediately via newly opened margin cycle")
	assert.True(t, invB.MarginHoldUSD.Equal(decimal.NewFromInt(15)), "invite commission must hold $15 from newly opened margin cycle, got %s", invB.MarginHoldUSD)
}

func TestRound2P1_16_MarginStatsUsePostedDepositThroughVoucherHolds(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	owner := model.User{Id: 3201, Username: "r2_p116_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 3202, Username: "r2_p116_cust", SiteId: 321, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&cust).Error)

	cfStar := decimal.RequireFromString("0.8")
	site := model.AdtySite{
		Id: 321, OwnerUserId: owner.Id, Subdomain: "r2-p116", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cfStar, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))

	// Customer principal = $5500 (>= king $5000).
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R2_P116_TOPUP", UserId: cust.Id, SiteId: site.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(5500), CreditQuota: 5500 * oneUSD,
	}).Error)

	// Both kinds of holds affect spending, while the posted deposit determines the tier.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":           decimal.NewFromInt(300),
			"frozen_usd":        decimal.NewFromInt(200),
			"excess_frozen_usd": decimal.Zero,
			"required_balance":  decimal.NewFromInt(300),
			"cycle_tier_usd":    decimal.NewFromInt(300),
			"cycle_number":      int64(1),
		}).Error)

	stats, err := ComputeAdtySiteTierStats(site.Id)
	require.NoError(t, err)
	assert.True(t, stats.MarginBalanceUSD.Equal(decimal.NewFromInt(300)), "regular FrozenUSD must NOT be subtracted from qualifying margin")
	refreshed, err := RefreshAdtySiteAutoTier(site.Id, now)
	require.NoError(t, err)
	assert.Equal(t, "starlight", refreshed.TierCode)

	// Even a historical hold larger than the deposit does not change its posted value.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":           decimal.NewFromInt(100),
			"excess_frozen_usd": decimal.NewFromInt(250),
		}).Error)
	statsClamp, err := ComputeAdtySiteTierStats(site.Id)
	require.NoError(t, err)
	assert.True(t, statsClamp.MarginBalanceUSD.Equal(decimal.NewFromInt(100)))

	// Set balance=$500, FrozenUSD=$0, ExcessFrozenUSD=$0 on starlight ($300), then owner issues $200 customer voucher
	// funded from excess margin (above $300 floor) -> ExcessFrozenUSD becomes $200, the posted margin remains $500.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":           decimal.NewFromInt(500),
			"frozen_usd":        decimal.Zero,
			"excess_frozen_usd": decimal.Zero,
			"required_balance":  decimal.NewFromInt(300),
			"cycle_tier_usd":    decimal.NewFromInt(300),
			"cycle_number":      int64(1),
		}).Error)
	issued, err := IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId: owner.Id, Purpose: model.AdtyVoucherPurposeSiteCustomer, SiteId: site.Id,
		AmountUSD: decimal.NewFromInt(200), Source: model.AdtyVoucherSourceMargin, Reason: "promo voucher",
	})
	require.NoError(t, err)
	assert.True(t, issued.FrozenMarginUSD.Equal(decimal.NewFromInt(200)))

	// Voucher holds limit new spending, while the full posted deposit qualifies.
	refreshed, err = RefreshAdtySiteAutoTier(site.Id, now)
	require.NoError(t, err)
	assert.Equal(t, "king", refreshed.TierCode)

	_, err = CancelAdtySiteVoucherWithAudit(owner.Id, site.Id, issued.Id, "203.0.113.16")
	require.NoError(t, err)

	var afterCancel model.AdtySite
	require.NoError(t, db.First(&afterCancel, site.Id).Error)
	assert.Equal(t, "king", afterCancel.TierCode)

	var wAfterCancel model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&wAfterCancel).Error)
	assert.True(t, wAfterCancel.ExcessFrozenUSD.IsZero())
	assert.True(t, wAfterCancel.CycleTierUSD.Equal(decimal.NewFromInt(500)))
}

func TestRound2P2_03_06_07_08_TierDisplayOrderClosingRefreshAndArchivedNextTier(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()

	// Configure global default partner referral rate = 5%.
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.partner_referral_default_rate": "5",
	}))

	// P2-06: Tie-breaking by CostFactor (lower CostFactor = higher tier) in both adtySiteTierHigher and ListAdtySiteTiers.
	cf09 := decimal.RequireFromString("0.9")
	cf08 := decimal.RequireFromString("0.8")
	tA := model.AdtySiteTier{Id: 100, Code: "tie_a", MinPrincipalUSD: decimal.NewFromInt(1000), DepositUSD: decimal.NewFromInt(100), SortOrder: 5, CostFactor: &cf09}
	tB := model.AdtySiteTier{Id: 99, Code: "tie_b", MinPrincipalUSD: decimal.NewFromInt(1000), DepositUSD: decimal.NewFromInt(100), SortOrder: 5, CostFactor: &cf08}
	assert.True(t, adtySiteTierHigher(tB, tA), "lower CostFactor must rank higher when thresholds & SortOrder tie")
	assert.False(t, adtySiteTierHigher(tA, tB))

	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "tie_better", Name: "Tie Better", MinPrincipalUSD: decimal.NewFromInt(1000), DepositUSD: decimal.NewFromInt(100),
		SortOrder: 5, CostFactor: &cf08, Enabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "tie_worse", Name: "Tie Worse", MinPrincipalUSD: decimal.NewFromInt(1000), DepositUSD: decimal.NewFromInt(100),
		SortOrder: 5, CostFactor: &cf09, Enabled: true,
	}).Error)
	listed, err := ListAdtySiteTiers()
	require.NoError(t, err)
	idxWorse, idxBetter := -1, -1
	for i, row := range listed {
		if row.Code == "tie_worse" {
			idxWorse = i
		}
		if row.Code == "tie_better" {
			idxBetter = i
		}
	}
	require.True(t, idxWorse >= 0 && idxBetter >= 0)
	assert.Less(t, idxWorse, idxBetter, "ListAdtySiteTiers must place higher CostFactor before lower CostFactor (cost_factor DESC)")

	// Remove tie tiers before testing clean 3-tier progress.
	require.NoError(t, db.Where("code IN ?", []string{"tie_better", "tie_worse"}).Delete(&model.AdtySiteTier{}).Error)

	// B32: a tier disabled after a site was placed in it keeps supplying its partner
	// referral rate to that existing site; disabling only stops new placements.
	disabledRate := decimal.RequireFromString("12")
	require.NoError(t, db.Create(&model.AdtySiteTier{
		Code: "legacy_vip", Name: "Legacy VIP", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.Zero,
		CostFactor: &cf08, PartnerReferralRate: &disabledRate, Enabled: false, SortOrder: 99,
	}).Error)

	owner1 := model.User{Id: 3301, Username: "r2_p2_o1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	owner2 := model.User{Id: 3302, Username: "r2_p2_o2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	owner3 := model.User{Id: 3303, Username: "r2_p2_o3", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{owner1, owner2, owner3} {
		require.NoError(t, db.Create(&u).Error)
	}

	siteDisabledTier := model.AdtySite{
		Id: 331, OwnerUserId: owner1.Id, Subdomain: "r2-p2-disabled-tier", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "legacy_vip", TierMode: AdtySiteTierModeManual,
		TierCostFactor: &cf08, CreatedAt: now - 3600,
	}
	siteClosing := model.AdtySite{
		Id: 332, OwnerUserId: owner2.Id, Subdomain: "r2-p2-closing", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusClosing, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf09, TierPrincipalAdjustmentUSD: decimal.NewFromInt(3500), CreatedAt: now - 3600,
	}
	siteClosed := model.AdtySite{
		Id: 333, OwnerUserId: owner3.Id, Subdomain: "r2-p2-closed", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusClosed, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf09, CreatedAt: now - 3600,
	}
	for _, s := range []model.AdtySite{siteDisabledTier, siteClosing, siteClosed} {
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, ensureAdtySiteWalletsTx(db, s.Id))
	}

	// B32: the settlement resolver and the owner's progress view must agree, and both
	// must keep the disabled tier's own rate (12%), not drop to the global default.
	progDisabled, err := GetAdtyOwnerSiteTierProgress(siteDisabledTier.Id)
	require.NoError(t, err)
	resolvedRate, source, err := resolveAdtyPartnerRatePercentTx(db, &siteDisabledTier)
	require.NoError(t, err)
	assert.True(t, resolvedRate.Equal(decimal.NewFromInt(12)), "disabled tier must keep its own rate for an existing site, got %s", resolvedRate)
	assert.Equal(t, "tier", source, "the rate source must stay the tier, not silently become the global default")
	assert.True(t, progDisabled.PartnerReferralRate.Equal(resolvedRate), "owner view must match settlement, got %s", progDisabled.PartnerReferralRate)

	// Verify P2-08: closed site must NOT return NextTier; closing auto site still returns NextTier.
	progClosed, err := GetAdtyOwnerSiteTierProgress(siteClosed.Id)
	require.NoError(t, err)
	assert.Nil(t, progClosed.NextTier, "closed archived site must not return NextTier")

	progClosing, err := GetAdtyOwnerSiteTierProgress(siteClosing.Id)
	require.NoError(t, err)
	require.NotNil(t, progClosing.NextTier, "closing auto site should still return NextTier")
	assert.Equal(t, "starlight", progClosing.NextTier.Code)

	// Verify P2-07: refreshActiveAutoSitesAfterTierChange refreshes closing auto sites as well as active ones.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteClosing.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.NewFromInt(300)).Error)
	// Trigger tier config save (UpdateAdtySiteTiers calls refreshActiveAutoSitesAfterTierChange).
	prStar := decimal.RequireFromString("2")
	require.NoError(t, UpdateAdtySiteTiers([]model.AdtySiteTier{
		{
			Code: "starlight", Name: "星耀分站", MinPrincipalUSD: decimal.NewFromInt(3000),
			DepositUSD: decimal.NewFromInt(300), CostFactor: &cf08, PartnerReferralRate: &prStar,
			Enabled: true, SortOrder: 2,
		},
	}))
	var closingAfter model.AdtySite
	require.NoError(t, db.First(&closingAfter, siteClosing.Id).Error)
	assert.Equal(t, "starlight", closingAfter.TierCode, "closing auto site must be refreshed after tier change")
}

func TestRound2P2_09_RootMarginAuditIPAndPausedClosingDebit(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()

	root := model.User{Id: 3401, Username: "r2_p209_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owners := []model.User{
		{Id: 3402, Username: "r2_p209_o_active", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 3403, Username: "r2_p209_o_paused", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 3404, Username: "r2_p209_o_closing", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 3405, Username: "r2_p209_o_closed", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 3406, Username: "r2_p209_o_pending", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 3407, Username: "r2_p209_o_deleting", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	}
	require.NoError(t, db.Create(&root).Error)
	for _, u := range owners {
		require.NoError(t, db.Create(&u).Error)
	}

	cfStar := decimal.RequireFromString("0.8")
	mkSite := func(id, ownerID int, status string) model.AdtySite {
		s := model.AdtySite{
			Id: id, OwnerUserId: ownerID, Subdomain: "r2-p209-" + status, RootDomain: "adtyai-fz.top",
			Status: status, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
			TierCostFactor: &cfStar, TierPrincipalAdjustmentUSD: decimal.NewFromInt(3500),
			CreatedAt: now - 3600,
		}
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, ensureAdtySiteWalletsTx(db, s.Id))
		require.NoError(t, db.Model(&model.AdtySiteWallet{}).
			Where("site_id = ? AND kind = ?", s.Id, model.AdtySiteWalletMargin).
			Updates(map[string]any{
				"balance":          decimal.NewFromInt(350),
				"required_balance": decimal.NewFromInt(300),
				"cycle_tier_usd":   decimal.NewFromInt(300),
				"cycle_number":     int64(1),
			}).Error)
		return s
	}

	sActive := mkSite(341, 3402, model.AdtySiteStatusActive)
	sPaused := mkSite(342, 3403, "paused")
	sClosing := mkSite(343, 3404, model.AdtySiteStatusClosing)
	sClosed := mkSite(344, 3405, model.AdtySiteStatusClosed)
	sPending := mkSite(345, 3406, model.AdtySiteStatusPending)
	sDeleting := mkSite(346, 3407, model.AdtySiteStatusDeleting)

	// 1. Root margin credit records caller IP in official audit.
	_, creditEventID, _, err := CreditAdtySiteMarginByRootWithAudit(sActive.Id, root.Id, decimal.NewFromInt(50), "root credit ip test", "p209-credit-ip", "203.0.113.10")
	require.NoError(t, err)
	require.NotEmpty(t, creditEventID)
	var creditAudit model.AuditLog
	require.NoError(t, db.Where("event_id = ?", creditEventID).First(&creditAudit).Error)
	assert.Equal(t, "203.0.113.10", creditAudit.Ip)

	// 2. Root margin debit allowed on paused site and records caller IP.
	pausedLedger, pausedEventID, _, err := DebitAdtySiteMarginByRootWithAudit(sPaused.Id, root.Id, decimal.NewFromInt(100), "paused violation penalty", "p209-debit-paused", "198.51.100.21")
	require.NoError(t, err)
	assert.True(t, pausedLedger.BalanceAfter.Equal(decimal.NewFromInt(250)))
	var pausedAudit model.AuditLog
	require.NoError(t, db.Where("event_id = ?", pausedEventID).First(&pausedAudit).Error)
	assert.Equal(t, "198.51.100.21", pausedAudit.Ip)

	// 3. Root margin debit allowed on closing site, records caller IP, AND triggers auto-tier downgrade & cycle sync.
	closingLedger, closingEventID, _, err := DebitAdtySiteMarginByRootWithAudit(sClosing.Id, root.Id, decimal.NewFromInt(100), "closing violation penalty", "p209-debit-closing", "198.51.100.22")
	require.NoError(t, err)
	assert.True(t, closingLedger.BalanceAfter.Equal(decimal.NewFromInt(250)))
	var closingAudit model.AuditLog
	require.NoError(t, db.Where("event_id = ?", closingEventID).First(&closingAudit).Error)
	assert.Equal(t, "198.51.100.22", closingAudit.Ip)

	var closingReloaded model.AdtySite
	require.NoError(t, db.First(&closingReloaded, sClosing.Id).Error)
	assert.Equal(t, "diamond", closingReloaded.TierCode, "closing site debit dropping below $300 must downgrade starlight -> diamond")
	var closingWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", sClosing.Id, model.AdtySiteWalletMargin).First(&closingWallet).Error)
	assert.True(t, closingWallet.CycleTierUSD.IsZero(), "closing site downgrade to diamond ($0) must lower cycle_tier_usd to 0")

	// 4. pending, closed, and deleting sites must still be rejected.
	for _, rejected := range []model.AdtySite{sPending, sClosed, sDeleting} {
		_, _, _, rejErr := DebitAdtySiteMarginByRootWithAudit(rejected.Id, root.Id, decimal.NewFromInt(10), "should reject", "p209-rej-"+strings.ToLower(rejected.Status), "198.51.100.99")
		require.Error(t, rejErr, "status=%s must be rejected for root margin debit", rejected.Status)
	}
}

// The Root debit pre-check must reserve the same uncovered cross-bucket negative
// balance as the ledger write, so any amount that passes the pre-check can be
// booked. A wallet review that restricts the site must not change which amounts
// are refused as insufficient.
func TestRootMarginDebitPrecheckReservesUncoveredNegative(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		db := setupSiteFinanceMarginOverdraftTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.AdtyCommissionOffset{}, &model.AuditIntent{}))
		checkRootMarginDebitPrecheckReservesUncoveredNegative(t, db)
	})
	t.Run("postgres18", func(t *testing.T) {
		checkRootMarginDebitPrecheckReservesUncoveredNegative(t, openIsolatedServicePG18DB(t))
	})
}

func checkRootMarginDebitPrecheckReservesUncoveredNegative(t *testing.T, db *gorm.DB) {
	t.Helper()
	root := model.User{Username: "precheck_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Username: "precheck_owner", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&model.AdtySiteTier{Code: "zero", Enabled: true}).Error)
	site := model.AdtySite{OwnerUserId: owner.Id, Status: model.AdtySiteStatusActive, Subdomain: "debit-precheck", TierMode: AdtySiteTierModeManual, TierCode: "zero"}
	require.NoError(t, db.Create(&site).Error)
	_, err := ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(1000), AdtySiteWalletChange{Type: "margin_root_credit", IdempotencyKey: "precheck-deposit"})
	require.NoError(t, err)
	offset := model.AdtyCommissionOffset{Scope: model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey: "site:" + strconv.Itoa(site.Id), PendingNegativeUSD: decimal.NewFromInt(300)}
	require.NoError(t, db.Create(&offset).Error)
	marginBalance := func() string {
		t.Helper()
		var wallet model.AdtySiteWallet
		require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&wallet).Error)
		return wallet.Balance.String()
	}
	debit := func(key string, amount string) error {
		t.Helper()
		_, _, _, err := DebitAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.RequireFromString(amount), "policy penalty", key)
		return err
	}

	// $1000 margin, no hold, $300 negative balance with an empty earnings wallet.
	require.ErrorIs(t, debit("over-by-negative", "800"), ErrAdtySiteWalletInsufficient)
	require.ErrorIs(t, debit("over-by-one-cent", "700.01"), ErrAdtySiteWalletInsufficient)
	assert.Equal(t, "1000", marginBalance())

	// A restricted wallet review is only consulted by the ledger write. The
	// pre-check alone must already refuse the over-limit amount as insufficient.
	review := model.AdtyAnomalyDisposition{Kind: "margin_anomaly", Ref: "precheck-review", Status: "reviewing", SiteId: site.Id}
	require.NoError(t, db.Create(&review).Error)
	require.ErrorIs(t, debit("over-while-restricted", "800"), ErrAdtySiteWalletInsufficient)
	require.NoError(t, db.Delete(&review).Error)

	require.NoError(t, debit("exact-limit", "700"))
	assert.Equal(t, "300", marginBalance())

	// Free earnings cover part of the negative balance: $100 free leaves $200
	// to reserve, so only $100 of the remaining $300 can be debited.
	_, err = ApplyAdtySiteWalletChange(site.Id, model.AdtySiteWalletEarnings, decimal.NewFromInt(100), AdtySiteWalletChange{Type: "site_referral_earning", IdempotencyKey: "precheck-earning"})
	require.NoError(t, err)
	require.ErrorIs(t, debit("covered-over", "100.01"), ErrAdtySiteWalletInsufficient)
	require.NoError(t, debit("covered-exact", "100"))
	assert.Equal(t, "200", marginBalance())
}

func TestOwnerFundingPreviewMatchesVoucherSplit(t *testing.T) {
	r := newReferralConsumeFixture(t, 22)
	db := r.db
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = 22 AND kind = ?", model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = 22 AND kind = ?", model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": 500, "cycle_tier_usd": 450, "required_balance": 300, "excess_frozen_usd": 20}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{Scope: model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey: "site:22", PendingNegativeUSD: decimal.NewFromInt(80)}).Error)
	rows, err := ListAdtyOwnerFundingWallets(22)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "20", rows[0].FundingAvailableUSD.String())
	require.Equal(t, "450", rows[1].FundingFloorUSD.String())
	require.Equal(t, "30", rows[1].FundingAvailableUSD.String())
	split, err := adtyResolveOwnerFundingSplitTx(db, 22, 13, decimal.NewFromInt(50))
	require.NoError(t, err)
	require.True(t, split.EarningsUSD.Equal(rows[0].FundingAvailableUSD))
	require.True(t, split.MarginUSD.Equal(rows[1].FundingAvailableUSD))
	_, err = adtyResolveOwnerFundingSplitTx(db, 22, 13, decimal.NewFromInt(51))
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)
}

func TestOwnerMarginCyclePreviewNetsUncoveredEarnings(t *testing.T) {
	db := newReferralConsumeFixture(t, 22).db
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = 22 AND kind = ?", model.AdtySiteWalletEarnings).Update("balance", 0).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = 22 AND kind = ?", model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": 100, "cycle_tier_usd": 100, "required_balance": 100}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{Scope: model.AdtyCommissionOffsetScopeSiteEarning, OwnerKey: "site:22", PendingNegativeUSD: decimal.NewFromInt(30)}).Error)
	rows, err := ListAdtyOwnerFundingWallets(22)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	data, err := common.Marshal(rows[1])
	require.NoError(t, err)
	require.Contains(t, string(data), `"cycle_available_usd":"60"`)
	require.True(t, rows[1].FundingAvailableUSD.IsZero())
}
