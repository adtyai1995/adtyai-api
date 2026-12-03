package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_ZeroTierParkedBalanceDoesNotOpenMarginCycle(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()
	owner := model.User{Id: 3201, Username: "mf_cycle_owner", Role: 1, Status: 1}
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{
		Id: 321, OwnerUserId: owner.Id, Subdomain: "mf-cycle", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(300),
			"frozen_usd":                     decimal.Zero,
			"excess_frozen_usd":              decimal.Zero,
			"required_balance":               decimal.Zero,
			"cycle_tier_usd":                 decimal.Zero,
			"cycle_number":                   int64(0),
			"cycle_used_usd":                 decimal.Zero,
			"cycle_external_topup_accum_usd": decimal.Zero,
		}).Error)

	_, err := SetAdtySiteTier(site.Id, "starlight", AdtySiteTierModeManual, now)
	require.NoError(t, err)

	var parked model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&parked).Error)
	assert.True(t, parked.RequiredBalance.Equal(decimal.NewFromInt(300)))
	assert.True(t, parked.CycleTierUSD.IsZero(), "parked balance must not open a cycle, got tier %s", parked.CycleTierUSD)
	assert.Equal(t, int64(0), parked.CycleNumber)

	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site.Id, owner.Id, decimal.NewFromInt(1), "stacked qualified credit", "mf-cycle-1")
	require.NoError(t, err)
	var opened model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&opened).Error)
	assert.Equal(t, int64(1), opened.CycleNumber)
	assert.True(t, opened.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.True(t, opened.CycleUsedUSD.IsZero())
}
