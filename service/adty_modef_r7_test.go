package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
