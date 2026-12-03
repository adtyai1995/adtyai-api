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

func TestModeF_R8_P1_01_MarginCycleBounceCannotBypassTenPercentReset(t *testing.T) {
	db := openModeFR6TestDB(t)
	require.NoError(t, db.AutoMigrate(append([]any{&model.PaymentOrder{}}, model.AdtySiteTables()...)...))

	cfSilver := decimal.RequireFromString("0.85")
	cfGold := decimal.RequireFromString("0.75")
	require.NoError(t, SaveAdtySiteTiers([]model.AdtySiteTier{
		{Code: "silver", Name: "Silver", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(100), CostFactor: &cfSilver, Enabled: true, SortOrder: 1},
		{Code: "gold", Name: "Gold", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(1000), CostFactor: &cfGold, Enabled: true, SortOrder: 2},
	}))

	root := &model.User{Username: "r8_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := &model.User{Username: "r8_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	require.NoError(t, db.Create(owner).Error)

	site := &model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r8-bounce",
		Status:      model.AdtySiteStatusActive,
		TierCode:    "silver",
		TierMode:    AdtySiteTierModeAuto,
	}
	require.NoError(t, db.Create(site).Error)
	initBal := decimal.NewFromInt(1000)
	now := time.Now().Unix()

	// Seed site downgraded from gold ($1000, CycleUsedUSD=900) to silver ($100) at balance=$990.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:                     model.AdtyAccountDomainSiteOwner,
		SiteId:                     site.Id,
		Kind:                       model.AdtySiteWalletMargin,
		Balance:                    decimal.NewFromInt(990),
		RequiredBalance:            decimal.NewFromInt(100),
		CycleTierUSD:               decimal.NewFromInt(100),
		CycleNumber:                1,
		CycleStartedAt:             now - 3600,
		CycleInitialUSD:            &initBal,
		CycleUsedUSD:               decimal.NewFromInt(900),
		CycleCarryFrozenUSD:        decimal.NewFromInt(900),
		CycleExternalTopupAccumUSD: decimal.Zero,
	}).Error)

	// 1. Single-tx bypass attempt: +$10 (0.1*silver, only 1% of gold) brings balance to $1000 and auto-upgrades to gold.
	// Must NOT reset CycleUsedUSD=900 or increment CycleNumber.
	_, _, _, err := CreditAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.NewFromInt(10), "single-tx bounce", "r8-bounce-1")
	require.NoError(t, err)

	var s model.AdtySite
	require.NoError(t, db.First(&s, site.Id).Error)
	assert.Equal(t, "gold", s.TierCode)

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.Equal(t, int64(1), w.CycleNumber, "single-tx bounce must not increment cycle_number")
	assert.True(t, w.CycleUsedUSD.Equal(decimal.NewFromInt(900)), "single-tx bounce must preserve cycle_used_usd=900, got %s", w.CycleUsedUSD)
	assert.True(t, w.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(10)), "accum=%s", w.CycleExternalTopupAccumUSD)
	assert.True(t, AdtyMarginNewDraw(AdtyMarginDrawInput{
		Balance: w.Balance, Frozen: w.FrozenUSD, ExcessFrozen: w.ExcessFrozenUSD,
		TierUSD: w.CycleTierUSD, Used: w.CycleUsedUSD, CycleOpened: true,
	}).IsZero(), "single-tx bounce must not unlock fresh gold draw")

	// 2. Two-tx bypass attempt: downgrade again at balance=$989, top up $10 -> $999, then $1 -> $1000.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Update("tier_code", "silver").Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("id = ?", w.Id).Updates(map[string]any{
		"balance":                        decimal.NewFromInt(989),
		"required_balance":               decimal.NewFromInt(100),
		"cycle_tier_usd":                 decimal.NewFromInt(100),
		"cycle_number":                   int64(1),
		"cycle_used_usd":                 decimal.NewFromInt(900),
		"cycle_carry_frozen_usd":         decimal.NewFromInt(900),
		"cycle_external_topup_accum_usd": decimal.Zero,
	}).Error)

	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.NewFromInt(10), "two-tx step 1", "r8-bounce-2a")
	require.NoError(t, err)
	require.NoError(t, db.First(&w, w.Id).Error)
	assert.Equal(t, int64(1), w.CycleNumber, "step 1 ($10) on downgraded cycle with used=900 must NOT reset")
	assert.True(t, w.CycleUsedUSD.Equal(decimal.NewFromInt(900)), "step 1 must preserve cycle_used_usd=900, got %s", w.CycleUsedUSD)
	assert.True(t, w.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(10)))

	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.NewFromInt(1), "two-tx step 2", "r8-bounce-2b")
	require.NoError(t, err)
	require.NoError(t, db.First(&w, w.Id).Error)
	assert.Equal(t, int64(1), w.CycleNumber, "step 2 (+$1 -> total $11 < $100) must NOT reset")
	assert.True(t, w.CycleUsedUSD.Equal(decimal.NewFromInt(900)), "step 2 must preserve cycle_used_usd=900, got %s", w.CycleUsedUSD)
	assert.True(t, w.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(11)))

	// 3. Legitimate remaining $89 (cumulative $100 >= 0.1*$1000) DOES reset cycle cleanly.
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site.Id, root.Id, decimal.NewFromInt(89), "legit 10% reset", "r8-bounce-3")
	require.NoError(t, err)
	require.NoError(t, db.First(&w, w.Id).Error)
	assert.Equal(t, int64(2), w.CycleNumber)
	assert.True(t, w.CycleUsedUSD.IsZero(), "cumulative >= 0.1*1000 must reset cycle_used_usd to 0")
	assert.True(t, w.CycleExternalTopupAccumUSD.IsZero())
}

func TestModeF_R8_P1_02_UnderCollateralizedTierUpgradeDoesNotUnlockZeroTopupDraw(t *testing.T) {
	db := openModeFR6TestDB(t)
	require.NoError(t, db.AutoMigrate(append([]any{&model.PaymentOrder{}}, model.AdtySiteTables()...)...))

	cf1 := decimal.RequireFromString("0.85")
	cf2 := decimal.RequireFromString("0.75")
	require.NoError(t, SaveAdtySiteTiers([]model.AdtySiteTier{
		{Code: "tier1", Name: "Tier 1", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(500), CostFactor: &cf1, Enabled: true, SortOrder: 1},
		{Code: "tier2", Name: "Tier 2", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(1000), CostFactor: &cf2, Enabled: true, SortOrder: 2},
	}))

	owner := &model.User{Username: "r8_undercoll_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(owner).Error)

	site := &model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r8-undercoll",
		Status:      model.AdtySiteStatusActive,
		TierCode:    "tier1",
		TierMode:    AdtySiteTierModeManual,
	}
	require.NoError(t, db.Create(site).Error)
	initBal := decimal.NewFromInt(500)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:          model.AdtyAccountDomainSiteOwner,
		SiteId:          site.Id,
		Kind:            model.AdtySiteWalletMargin,
		Balance:         decimal.NewFromInt(500),
		RequiredBalance: decimal.NewFromInt(500),
		CycleTierUSD:    decimal.NewFromInt(500),
		CycleNumber:     1,
		CycleStartedAt:  now - 3600,
		CycleInitialUSD: &initBal,
		CycleUsedUSD:    decimal.NewFromInt(450),
	}).Error)

	// 1. Manual pin to tier2 ($1000) while balance is only $500 must NOT raise cycle_tier_usd to $1000.
	_, err := SetAdtySiteTier(site.Id, "tier2", AdtySiteTierModeManual, now)
	require.NoError(t, err)

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.True(t, w.CycleTierUSD.Equal(decimal.NewFromInt(500)), "under-collateralized manual pin must keep cycle_tier_usd=500, got %s", w.CycleTierUSD)
	assert.True(t, AdtyMarginNewDraw(AdtyMarginDrawInput{
		Balance: w.Balance, Frozen: w.FrozenUSD, ExcessFrozen: w.ExcessFrozenUSD,
		TierUSD: w.CycleTierUSD, Used: w.CycleUsedUSD, CycleOpened: true,
	}).IsZero(), "under-collateralized manual pin must unlock $0 draw")

	// 2. Raising tier1 deposit_usd from $500 to $1000 while balance is $500 must also keep cycle_tier_usd=500.
	_, err = SetAdtySiteTier(site.Id, "tier1", AdtySiteTierModeManual, now)
	require.NoError(t, err)
	require.NoError(t, SaveAdtySiteTiers([]model.AdtySiteTier{
		{Code: "tier1", Name: "Tier 1", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(1000), CostFactor: &cf1, Enabled: true, SortOrder: 1},
		{Code: "tier2", Name: "Tier 2", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.NewFromInt(1500), CostFactor: &cf2, Enabled: true, SortOrder: 2},
	}))
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.True(t, w.CycleTierUSD.Equal(decimal.NewFromInt(500)), "under-collateralized tier deposit raise must keep cycle_tier_usd=500, got %s", w.CycleTierUSD)
	assert.True(t, AdtyMarginNewDraw(AdtyMarginDrawInput{
		Balance: w.Balance, Frozen: w.FrozenUSD, ExcessFrozen: w.ExcessFrozenUSD,
		TierUSD: w.CycleTierUSD, Used: w.CycleUsedUSD, CycleOpened: true,
	}).IsZero(), "under-collateralized tier deposit raise must unlock $0 draw")
}

func TestModeF_R8_P1_03_ClosedSiteNegativeAnomalyResolvesOnImmediatePartnerSettlementAndSweep(t *testing.T) {
	db := openModeFR6TestDB(t)
	require.NoError(t, db.AutoMigrate(append([]any{&model.PaymentOrder{}}, model.AdtySiteTables()...)...))
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.partner_referral_freeze_days":   "0",
		"adty_reseller_setting.partner_referral_default_rate":  "10",
	}))

	ownerA := &model.User{Username: "r8_closed_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerB := &model.User{Username: "r8_active_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(ownerA).Error)
	require.NoError(t, db.Create(ownerB).Error)

	now := time.Now().Unix()
	siteA := &model.AdtySite{
		OwnerUserId: ownerA.Id,
		Subdomain:   "r8-closed-a",
		Status:      model.AdtySiteStatusClosed,
		ClosedAt:    now - 1800,
	}
	require.NoError(t, db.Create(siteA).Error)
	for _, kind := range []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin, model.AdtySiteWalletOperating} {
		require.NoError(t, db.Create(&model.AdtySiteWallet{
			Domain:  model.AdtyAccountDomainSiteOwner,
			SiteId:  siteA.Id,
			Kind:    kind,
			Balance: decimal.Zero,
		}).Error)
	}

	siteB := &model.AdtySite{
		OwnerUserId:    ownerB.Id,
		Subdomain:      "r8-active-b",
		Status:         model.AdtySiteStatusActive,
		ReferrerSiteId: siteA.Id,
	}
	require.NoError(t, db.Create(siteB).Error)

	// Seed $10 residual negative offset and open close-negative anomaly on closed site A.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey:           fmt.Sprintf("site:%d", siteA.Id),
		PendingNegativeUSD: decimal.NewFromInt(10),
	}).Error)
	anomalyRef := fmt.Sprintf("site:%d:close-negative", siteA.Id)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    anomalyRef,
		SiteId: siteA.Id,
		Status: "open",
	}).Error)

	// 1. Immediate (freezeDays=0) pre-close partner settlement of $100 supply * 10% = $10 clears
	//    PendingNegativeUSD to 0 and must automatically resolve site:A:close-negative.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleSitePartnerHourTxWithCutoff(tx, siteA, siteB, "2026-12-03T01", decimal.NewFromInt(100), "r8-p1-03-batch", now, true)
		return err
	}))

	var offset model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, fmt.Sprintf("site:%d", siteA.Id)).First(&offset).Error)
	assert.True(t, offset.PendingNegativeUSD.IsZero(), "offset must be cleared to 0, got %s", offset.PendingNegativeUSD)

	var disp model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND ref = ?", AdtyAnomalyBalanceLedgerGap, anomalyRef).First(&disp).Error)
	assert.Equal(t, "resolved", disp.Status, "immediate partner settlement clearing negative debt must resolve close-negative anomaly")

	// 2. Defense-in-depth: if a closed site has a stale open close-negative anomaly with PendingNegativeUSD == 0,
	//    settleClosedSitesPendingInviteOffsets(0, ...) self-heals and resolves it.
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("id = ?", disp.Id).Update("status", "open").Error)
	require.NoError(t, settleClosedSitesPendingInviteOffsets(0, "r8-self-heal"))
	require.NoError(t, db.First(&disp, disp.Id).Error)
	assert.Equal(t, "resolved", disp.Status, "hourly closed-site sweep must self-heal stale open close-negative anomaly when debt is zero")
}
