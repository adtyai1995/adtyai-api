package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupR2LedgerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&Option{},
		&User{},
		&Token{},
		&AdtySite{},
		&AdtySiteOwnership{},
		&AdtySiteCustomer{},
		&AdtySiteWallet{},
		&AdtySiteWalletLedger{},
		&AdtySiteEarningEvent{},
		&AdtyTeam{},
		&AdtyTeamMember{},
		&AdtyTeamLedger{},
		&AdtyTeamFundLot{},
		&AdtyTeamFundAllocation{},
		&AdtyFundBatch{},
		&AdtyFundAllocation{},
		&AdtyBalanceLedger{},
		&AdtyFinancialAdjustment{},
		&AdtyManualRefund{},
		&AdtyAnomalyDisposition{},
		&TopUp{},
		&AdtyTopupOrder{},
		&BillingOperation{},
		&BillingOperationMovement{},
		&Task{},
		&Model{},
		&Vendor{},
		&AuditIntent{},
		&AuditLog{},
	))

	oldDB, oldLogDB := DB, LOG_DB
	oldRedis, oldMem, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldTeamHook := AdtyTeamSettleHook
	oldEarnHook := AdtyApplySiteEarningTx
	oldFundAdjHook := AdtyFundFinancialAdjustmentTx
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()

	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	initCol()
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.BatchUpdateEnabled = false
	AdtyTeamSettleHook = nil
	AdtyApplySiteEarningTx = nil
	AdtyFundFinancialAdjustmentTx = nil
	ResetAdtyTableExistsCache()
	InvalidateCatalogModelShelfCache()

	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		initCol()
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldMem, oldBatch
		AdtyTeamSettleHook = oldTeamHook
		AdtyApplySiteEarningTx = oldEarnHook
		AdtyFundFinancialAdjustmentTx = oldFundAdjHook
		ResetAdtyTableExistsCache()
		InvalidateCatalogModelShelfCache()
		_ = sqlDB.Close()
	})
	return db
}

// TestP002PartnerExcludedQuotaTaskAndStreamRefund verifies that reversing personal
// consumption backed by Root compensation ("adjust:*") or expiring_bonus records
// matching negative PartnerExcludedQuota on both async task refunds and Realtime
// downward stream settlements (P0-02 / S03-P0-01).
func TestP002PartnerExcludedQuotaTaskAndStreamRefund(t *testing.T) {
	db := setupR2LedgerTestDB(t)
	loc := AdtyBusinessLocation(db)
	futureExp := time.Now().In(loc).AddDate(0, 0, 5).Unix()

	siteID := 10
	require.NoError(t, db.Create(&AdtySite{
		Id: siteID, OwnerUserId: 100, Subdomain: "partner-subsite", Status: AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&User{
		Id: 200, Username: "subsite_user_p002", Password: "hashedpassword", Status: common.UserStatusEnabled,
		SiteId: siteID, Quota: 1500,
	}).Error)
	// Seed expiring bonus (500) + Root free compensation (1000).
	require.NoError(t, db.Create(&AdtyFundBatch{
		UserId: 200, SiteId: AdtyFundBatchSiteID(siteID), Kind: AdtyFundBatchKindExpiringBonus,
		GiftCategory: AdtyGiftCategoryExpiring, Source: "root_gift:p002", Original: 500, Remaining: 500,
		ExpiresAt: &futureExp, Status: AdtyFundBatchStatusActive,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundBatch{
		UserId: 200, SiteId: AdtyFundBatchSiteID(siteID), Kind: AdtyFundBatchKindPrincipal,
		Source: "adjust:root-free-comp", Original: 1000, Remaining: 1000, Status: AdtyFundBatchStatusActive,
	}).Error)

	// Part A: Async task charge (900) followed by full refund (-900).
	_, err := ReserveBillingOperation(BillingOperation{
		OperationKey:    "task:1001",
		EarningRootKey:  "task:1001",
		Kind:            "request",
		UserId:          200,
		SiteId:          siteID,
		SiteOwnerUserId: 100,
		SiteMarkup:      1.5,
		SiteCostFactor:  0.6,
	}, 900)
	require.NoError(t, err)

	task := &Task{
		ID:     1001,
		TaskID: "task_p002_1",
		UserId: 200,
		Quota:  900,
		Status: TaskStatusSubmitted,
		PrivateData: TaskPrivateData{
			BillingOperationKey: "task:1001",
			BillingContext: &TaskBillingContext{
				SiteId:          siteID,
				SiteOwnerUserId: 100,
				SiteMarkup:      1.5,
				SiteCostFactor:  0.6,
			},
		},
	}
	require.NoError(t, task.Insert())

	_, applied, err := ApplyBillingSettlement("task:1001")
	require.NoError(t, err)
	require.True(t, applied)

	var chargeEvt AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "task:1001").First(&chargeEvt).Error)
	assert.Equal(t, int64(900), chargeEvt.PartnerExcludedQuota, "charge from expiring bonus + Root adjust must be fully excluded")

	refundKey, err := QueueTaskBillingOperation(task, 0, true)
	require.NoError(t, err)
	require.Equal(t, "task:1001:refund", refundKey)

	_, applied, err = ApplyBillingSettlement(refundKey)
	require.NoError(t, err)
	require.True(t, applied)

	var refundEvt AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", refundKey).First(&refundEvt).Error)
	assert.Equal(t, int64(-900), refundEvt.PartnerExcludedQuota, "task refund must record matching negative PartnerExcludedQuota")

	// Verify both batches were restored intact.
	var giftBatch, compBatch AdtyFundBatch
	require.NoError(t, db.Where("source = ?", "root_gift:p002").First(&giftBatch).Error)
	require.NoError(t, db.Where("source = ?", "adjust:root-free-comp").First(&compBatch).Error)
	assert.Equal(t, int64(500), giftBatch.Remaining)
	assert.Equal(t, int64(1000), compBatch.Remaining)

	// Part B: Realtime WSS direct chunk charge (600) + downward final refund (-350).
	_, err = ReserveBillingOperation(BillingOperation{
		OperationKey:    "request:ws-p002",
		EarningRootKey:  "request:ws-p002",
		Kind:            "request",
		UserId:          200,
		SiteId:          siteID,
		SiteOwnerUserId: 100,
		SiteMarkup:      1.5,
		SiteCostFactor:  0.6,
	}, 0)
	require.NoError(t, err)

	require.NoError(t, QueueDirectBillingDelta(BillingOperation{
		OperationKey:    "direct:ws-p002:1",
		EarningRootKey:  "request:ws-p002",
		UserId:          200,
		SiteId:          siteID,
		SiteOwnerUserId: 100,
		SiteMarkup:      1.5,
		SiteCostFactor:  0.6,
	}, 600))
	_, applied, err = ApplyBillingSettlement("direct:ws-p002:1")
	require.NoError(t, err)
	require.True(t, applied)

	var chunkEvt AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "direct:ws-p002:1").First(&chunkEvt).Error)
	assert.Equal(t, int64(600), chunkEvt.PartnerExcludedQuota)

	require.NoError(t, QueueBillingSettlement("request:ws-p002", 250, false))
	_, applied, err = ApplyBillingSettlement("request:ws-p002")
	require.NoError(t, err)
	require.True(t, applied)

	var wsRefundEvt AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "request:ws-p002").First(&wsRefundEvt).Error)
	assert.Equal(t, int64(-350), wsRefundEvt.PartnerExcludedQuota, "Realtime downward refund must record negative PartnerExcludedQuota")
	assert.Equal(t, int64(250), chunkEvt.PartnerExcludedQuota+wsRefundEvt.PartnerExcludedQuota, "net excluded quota must equal net consumed 250")
}

// TestP002SiteFundedAdjustmentNotExcludedFromPartner verifies that subsite-owner
// funded balance adjustments use the "site_adjust:" source prefix and are NOT
// excluded from partner supply settlement, while Root free "adjust:" credits
// remain excluded and legacy site-funded "adjust:" records stay recognized (P0-02).
func TestP002SiteFundedAdjustmentNotExcludedFromPartner(t *testing.T) {
	db := setupR2LedgerTestDB(t)
	siteID := 20
	require.NoError(t, db.Create(&AdtySite{
		Id: siteID, OwnerUserId: 101, Subdomain: "owner-funded-site", Status: AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&User{
		Id: 101, Username: "root_actor_p002", Password: "hashedpassword",
		Role: common.RoleRootUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&User{
		Id: 201, Username: "subsite_user_funded", Password: "hashedpassword", Status: common.UserStatusEnabled,
		SiteId: siteID, Quota: 0,
	}).Error)
	require.NoError(t, db.Create(&TopUp{
		UserId: 201, TradeNo: "ord-funded-orig", Status: common.TopUpStatusSuccess,
		PaymentProvider: PaymentProviderAdtyEpay, Amount: 10,
	}).Error)
	require.NoError(t, db.Create(&AdtyTopupOrder{
		TradeNo: "ord-funded-orig", UserId: 201, SiteId: siteID, SiteOwnerUserId: 101,
		Business: AdtyBusinessWalletTopup, Provider: PaymentProviderAdtyEpay,
		CreditQuota: 1000, PayAmount: decimal.NewFromInt(10), PayCurrency: "USD",
	}).Error)
	AdtyFundFinancialAdjustmentTx = func(_ *gorm.DB, _ AdtyFinancialAdjustment) error {
		return nil
	}

	// Site-owner-funded balance increase via AdjustUserQuotaWithLedger.
	_, err := AdjustUserQuotaWithLedger(
		201, 101, common.RoleRootUser, "add", 1000, "owner funded topup", "idem-site-funded-1",
		AdtyQuotaAdjustProvenance{
			OrderRef:      "ord-funded-orig",
			FundingSource: AdtyStaffFundingSourceEarnings,
		},
	)
	require.NoError(t, err)

	var batch AdtyFundBatch
	require.NoError(t, db.Where("user_id = ?", 201).First(&batch).Error)
	assert.True(t, strings.HasPrefix(batch.Source, "site_adjust:"), "site-owner funded adjustment must use site_adjust: prefix, got %q", batch.Source)

	_, err = ReserveBillingOperation(BillingOperation{
		OperationKey:    "request:site-funded-1",
		EarningRootKey:  "request:site-funded-1",
		Kind:            "request",
		UserId:          201,
		SiteId:          siteID,
		SiteOwnerUserId: 101,
		SiteMarkup:      1.5,
		SiteCostFactor:  0.6,
	}, 400)
	require.NoError(t, err)
	require.NoError(t, QueueBillingSettlement("request:site-funded-1", 400, false))
	_, applied, err := ApplyBillingSettlement("request:site-funded-1")
	require.NoError(t, err)
	require.True(t, applied)

	var evt AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "request:site-funded-1").First(&evt).Error)
	assert.Equal(t, int64(0), evt.PartnerExcludedQuota, "site-owner funded principal must not be excluded from partner settlement")

	// Legacy compatibility: historical "adjust:<sha1>" backed by site_margin adjustment
	// must also be recognized as site-funded, whereas platform_correction stays excluded.
	legacySiteKey := "legacy-site-margin-key"
	legacySiteSrc := adtyAdjustFundSource(legacySiteKey)
	legacySiteBatch := AdtyFundBatch{
		UserId: 201, SiteId: AdtyFundBatchSiteID(siteID), Kind: AdtyFundBatchKindPrincipal,
		Source: legacySiteSrc, Original: 500, Remaining: 500, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&legacySiteBatch).Error)
	require.NoError(t, db.Create(&AdtyFinancialAdjustment{
		UserId: 201, SiteId: siteID, Mode: "add", Direction: AdtyAdjustDirectionIncrease,
		DeltaQuota: 500, FundingSource: AdtyStaffFundingSourceMargin, IdempotencyKey: legacySiteKey,
	}).Error)

	excludedSite, err := adtyShareExcludedFromPartnerTx(db, legacySiteBatch.Id, legacySiteBatch.Kind, legacySiteBatch.Source)
	require.NoError(t, err)
	assert.False(t, excludedSite, "historical site_margin adjust: lot must not be excluded")

	legacyRootBatch := AdtyFundBatch{
		UserId: 201, SiteId: AdtyFundBatchSiteID(siteID), Kind: AdtyFundBatchKindPrincipal,
		Source: adtyAdjustFundSource("legacy-root-free-key"), Original: 500, Remaining: 500, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&legacyRootBatch).Error)
	excludedRoot, err := adtyShareExcludedFromPartnerTx(db, legacyRootBatch.Id, legacyRootBatch.Kind, legacyRootBatch.Source)
	require.NoError(t, err)
	assert.True(t, excludedRoot, "Root free adjust: lot must remain excluded")
}

// TestP003TeamStreamDownwardRefundRestoresFundLot verifies that ApplyBillingSettlement
// persists folded StreamWalletQuota before invoking AdtyTeamSettleHook so
// ApplyAdtyTeamFundMovementTx restores team direct-chunk fund lots on downward refunds (P0-03).
func TestP003TeamStreamDownwardRefundRestoresFundLot(t *testing.T) {
	db := setupR2LedgerTestDB(t)

	team := AdtyTeam{
		Id: 77, SiteId: 0, LeaderUserId: 301, Name: "r2-team", Discount: decimal.NewFromInt(1),
		Status: AdtyTeamStatusActive, SharedQuota: 400, // 1000 initial - 600 direct chunk already settled
	}
	require.NoError(t, db.Create(&team).Error)
	lot := AdtyTeamFundLot{
		TeamId: 77, Kind: "topup", Source: "ord-team-p003", Original: 1000, Available: 400,
	}
	require.NoError(t, db.Create(&lot).Error)
	require.NoError(t, db.Create(&User{
		Id: 301, Username: "team_member_p003", Password: "hashedpassword", Status: common.UserStatusEnabled,
	}).Error)

	// Direct chunk already settled for 600 against lot.
	require.NoError(t, db.Create(&BillingOperation{
		OperationKey:   "direct:team-ws-1:1",
		EarningRootKey: "request:team-ws-1",
		Kind:           "direct",
		UserId:         301,
		PayerKind:      BillingPayerTeam,
		PayerTeamId:    77,
		State:          BillingSettled,
		ActualQuota:    600,
		AppliedQuota:   600,
	}).Error)
	require.NoError(t, db.Create(&AdtyTeamFundAllocation{
		TeamId: 77, LotId: lot.Id, OperationKey: "direct:team-ws-1:1", RootKey: "request:team-ws-1", Quota: 600,
	}).Error)

	// Root request queued for downward final settlement to 250 (DB stream_wallet_quota is still 0).
	require.NoError(t, db.Create(&BillingOperation{
		OperationKey:      "request:team-ws-1",
		EarningRootKey:    "request:team-ws-1",
		Kind:              "request",
		UserId:            301,
		PayerKind:         BillingPayerTeam,
		PayerTeamId:       77,
		State:             BillingSettlePending,
		ReservedQuota:     0,
		StreamWalletQuota: 0,
		ActualQuota:       250,
	}).Error)

	// Wire team settlement hook mirroring service/adty_team.go behavior.
	AdtyTeamSettleHook = func(tx *gorm.DB, teamID int64, actorUserID int, delta int, ref string) (bool, int, error) {
		var locked AdtyTeam
		if err := lockForUpdate(tx).First(&locked, teamID).Error; err != nil {
			return false, 0, err
		}
		applied := delta
		if delta > 0 && int64(delta) > locked.SharedQuota {
			applied = int(locked.SharedQuota)
		}
		if applied == 0 {
			return true, 0, nil
		}
		moveKind := "spend"
		if applied < 0 {
			moveKind = "refund"
		}
		if err := ApplyAdtyTeamFundMovementTx(tx, &locked, moveKind, ref, int64(-applied)); err != nil {
			return false, 0, err
		}
		if err := tx.Model(&AdtyTeam{}).Where("id = ?", teamID).
			Update("shared_quota", gorm.Expr("shared_quota - ?", applied)).Error; err != nil {
			return false, 0, err
		}
		return true, applied, nil
	}

	op, applied, err := ApplyBillingSettlement("request:team-ws-1")
	require.NoError(t, err)
	require.True(t, applied)
	assert.Equal(t, BillingSettled, op.State)
	assert.Equal(t, 600, op.StreamWalletQuota, "folded StreamWalletQuota must be persisted")

	var updatedTeam AdtyTeam
	require.NoError(t, db.First(&updatedTeam, 77).Error)
	assert.Equal(t, int64(750), updatedTeam.SharedQuota, "team shared_quota must refund 350 (400 -> 750)")

	var updatedLot AdtyTeamFundLot
	require.NoError(t, db.First(&updatedLot, lot.Id).Error)
	assert.Equal(t, int64(750), updatedLot.Available, "team fund lot Available must match SharedQuota (750) without split")
}

// TestS03P102ReverseAllocationSkipsExpiredAndGuardsCeiling verifies that reversing
// settled allocations never revives expired/overdue expiring_bonus batches and
// enforces the remaining + delta <= original - expired_quota upper bound (S03-P1-02).
func TestS03P102ReverseAllocationSkipsExpiredAndGuardsCeiling(t *testing.T) {
	db := setupR2LedgerTestDB(t)
	loc := AdtyBusinessLocation(db)
	todayMidnight := AdtyGiftExpiryMidnightUnix(time.Now().In(loc).Unix(), loc)
	overdueExp := todayMidnight // midnight cutoff <= now
	futureExp := time.Now().In(loc).AddDate(0, 0, 5).Unix()

	uid := 501
	expiredBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindExpiringBonus, GiftCategory: AdtyGiftCategoryExpiring,
		Source: "gift-expired", Original: 500, Remaining: 0, ExpiredQuota: 200,
		ExpiresAt: &futureExp, Status: AdtyFundBatchStatusExpired,
	}
	overdueBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindExpiringBonus, GiftCategory: AdtyGiftCategoryExpiring,
		Source: "gift-overdue", Original: 500, Remaining: 0,
		ExpiresAt: &overdueExp, Status: AdtyFundBatchStatusActive,
	}
	principalBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindPrincipal, Source: "ord-p102",
		Original: 500, Remaining: 200, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&expiredBatch).Error)
	require.NoError(t, db.Create(&overdueBatch).Error)
	require.NoError(t, db.Create(&principalBatch).Error)

	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: principalBatch.Id, OperationId: "op:p102", Seq: 1,
		Kind: principalBatch.Kind, Source: principalBatch.Source, Held: 300, Settled: 300,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: overdueBatch.Id, OperationId: "op:p102", Seq: 2,
		Kind: overdueBatch.Kind, Source: overdueBatch.Source, Held: 300, Settled: 300,
	}).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: expiredBatch.Id, OperationId: "op:p102", Seq: 3,
		Kind: expiredBatch.Kind, Source: expiredBatch.Source, Held: 300, Settled: 300,
	}).Error)

	shares, skippedExpired, err := reverseSettledAdtyFundSourcesTx(db, uid, []string{"op:p102"}, "op:p102:refund", 900)
	require.NoError(t, err)
	assert.Equal(t, int64(600), skippedExpired, "expired and overdue expiring bonus shares must be skipped")
	assert.Len(t, shares, 3)

	var gotExpired, gotOverdue, gotPrincipal AdtyFundBatch
	require.NoError(t, db.First(&gotExpired, expiredBatch.Id).Error)
	require.NoError(t, db.First(&gotOverdue, overdueBatch.Id).Error)
	require.NoError(t, db.First(&gotPrincipal, principalBatch.Id).Error)
	assert.Equal(t, int64(0), gotExpired.Remaining, "expired gift batch must not revive")
	assert.Equal(t, int64(0), gotOverdue.Remaining, "overdue unswept gift batch must not revive")
	assert.Equal(t, int64(500), gotPrincipal.Remaining, "principal batch must be restored to 500")

	// Subcase B: Ceiling guard blocks remaining + delta > original - expired_quota.
	ceilingBatch := AdtyFundBatch{
		UserId: uid, Kind: AdtyFundBatchKindPrincipal, Source: "ord-ceiling",
		Original: 500, Remaining: 450, ExpiredQuota: 0, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&ceilingBatch).Error)
	require.NoError(t, db.Create(&AdtyFundAllocation{
		UserId: uid, BatchId: ceilingBatch.Id, OperationId: "op:ceiling", Seq: 1,
		Kind: ceilingBatch.Kind, Source: ceilingBatch.Source, Held: 100, Settled: 100,
	}).Error)

	_, _, err = reverseSettledAdtyFundSourcesTx(db, uid, []string{"op:ceiling"}, "op:ceiling:refund", 100)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrBillingOperationConflict), "ceiling violation must fail with ErrBillingOperationConflict")

	var gotCeiling AdtyFundBatch
	require.NoError(t, db.First(&gotCeiling, ceilingBatch.Id).Error)
	assert.Equal(t, int64(450), gotCeiling.Remaining, "batch remaining must stay untouched after ceiling rejection")
}

// TestS03P103ClosedOwnerBatchMigrateGuardsFrozenUSD verifies that migrating an
// unencumbered owner principal batch off a closed subsite rejects the migration
// instead of clamping or breaching operating wallet FrozenUSD (S03-P1-03).
func TestS03P103ClosedOwnerBatchMigrateGuardsFrozenUSD(t *testing.T) {
	db := setupR2LedgerTestDB(t)
	siteID := 33
	ownerID := 400
	require.NoError(t, db.Create(&AdtySite{
		Id: siteID, OwnerUserId: ownerID, Subdomain: "closed-site-p103", Status: AdtySiteStatusClosed,
	}).Error)
	wallet := AdtySiteWallet{
		SiteId: siteID, Kind: AdtySiteWalletOperating, Currency: "USD",
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(90), // available = 10 USD
	}
	require.NoError(t, db.Create(&wallet).Error)

	lotQuota := int64(25) * int64(common.QuotaPerUnit) // 25 USD > 10 USD available
	batch := AdtyFundBatch{
		UserId: ownerID, SiteId: AdtyFundBatchSiteID(siteID), Kind: AdtyFundBatchKindPrincipal,
		Source: "ord-owner-p103", Original: lotQuota, Remaining: lotQuota, Status: AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&batch).Error)

	// Attempt migration when available (10 USD) < lot remaining (25 USD): must fail cleanly.
	err := db.Transaction(func(tx *gorm.DB) error {
		return migrateClosedOwnerBatchIfUnencumberedTx(tx, siteID, ownerID, batch.Id, "", ownerID, "close migrate", "idem-p103-1")
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrAdtyOperatingWalletFrozenInsufficient))

	var afterFailBatch AdtyFundBatch
	var afterFailWallet AdtySiteWallet
	require.NoError(t, db.First(&afterFailBatch, batch.Id).Error)
	require.NoError(t, db.First(&afterFailWallet, wallet.Id).Error)
	require.NotNil(t, afterFailBatch.SiteId)
	assert.Equal(t, siteID, *afterFailBatch.SiteId, "batch site_id must remain unchanged on rejection")
	assert.True(t, afterFailWallet.Balance.Equal(decimal.NewFromInt(100)), "operating balance must not be breached")

	// Release frozen funds so available (30 USD) >= 25 USD: migration now succeeds.
	require.NoError(t, db.Model(&wallet).Update("frozen_usd", decimal.NewFromInt(70)).Error)
	err = db.Transaction(func(tx *gorm.DB) error {
		return migrateClosedOwnerBatchIfUnencumberedTx(tx, siteID, ownerID, batch.Id, "", ownerID, "close migrate", "idem-p103-2")
	})
	require.NoError(t, err)

	var migratedBatch AdtyFundBatch
	var updatedWallet AdtySiteWallet
	require.NoError(t, db.First(&migratedBatch, batch.Id).Error)
	require.NoError(t, db.First(&updatedWallet, wallet.Id).Error)
	require.NotNil(t, migratedBatch.SiteId)
	assert.Equal(t, 0, *migratedBatch.SiteId, "batch must migrate to main site (0)")
	assert.True(t, updatedWallet.Balance.Equal(decimal.NewFromInt(75)), "operating balance must debit exact 25 USD (100 -> 75)")
}

// TestS03P106CatalogModelCallableAtomicSnapshotAndInvalidation verifies that
// CatalogModelCallable serves from its atomic in-process snapshot and refreshes
// immediately upon explicit invalidation or Model.Update (S03-P1-06).
func TestS03P106CatalogModelCallableAtomicSnapshotAndInvalidation(t *testing.T) {
	db := setupR2LedgerTestDB(t)
	m := &Model{
		ModelName: "gpt-r2-shelf-test",
		NameRule:  NameRuleExact,
		Status:    1,
	}
	require.NoError(t, m.Insert())
	assert.True(t, CatalogModelCallable("gpt-r2-shelf-test"))

	// Direct SQL mutation bypassing cache invalidation must still observe the cached snapshot.
	require.NoError(t, db.Exec("UPDATE models SET status = 0 WHERE id = ?", m.Id).Error)
	assert.True(t, CatalogModelCallable("gpt-r2-shelf-test"), "must hit in-process atomic snapshot without scanning DB")

	// Explicit invalidation refreshes the snapshot immediately.
	InvalidateCatalogModelShelfCache()
	assert.False(t, CatalogModelCallable("gpt-r2-shelf-test"), "invalidated snapshot must reflect off-shelf status")

	// Model.Update automatically invalidates the snapshot.
	m.Status = 1
	require.NoError(t, m.Update())
	assert.True(t, CatalogModelCallable("gpt-r2-shelf-test"), "Model.Update must refresh shelf snapshot immediately")
}
