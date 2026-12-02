package model

import (
	"context"
	"slices"
	"sync"
	"time"

	"gorm.io/gorm"
)

type ownerLotScopeKey struct{}
type ownerWalletPreAdjustedKey struct{}
type adtyPostCommitTierRefreshCollectorKey struct{}

// AdtyPostCommitTierRefreshCollector collects subsite IDs whose margin wallet changed
// inside a model-owned transaction so auto-tier evaluation runs strictly after commit.
type AdtyPostCommitTierRefreshCollector struct {
	mu      sync.Mutex
	siteIDs []int
}

func (c *AdtyPostCommitTierRefreshCollector) Add(siteID int) {
	if c == nil || siteID <= 0 {
		return
	}
	c.mu.Lock()
	if !slices.Contains(c.siteIDs, siteID) {
		c.siteIDs = append(c.siteIDs, siteID)
	}
	c.mu.Unlock()
}

func (c *AdtyPostCommitTierRefreshCollector) SiteIDs() []int {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	ids := append([]int(nil), c.siteIDs...)
	c.mu.Unlock()
	return ids
}

// AdtyOnPostCommitTierRefresh is registered by service/adty_init.go at startup to run
// RefreshAdtySiteAutoTier synchronously after model transactions commit.
var AdtyOnPostCommitTierRefresh func(siteIDs []int)

// WithAdtyPostCommitTierRefresh attaches a post-commit tier-refresh collector to tx.
func WithAdtyPostCommitTierRefresh(tx *gorm.DB) (*gorm.DB, *AdtyPostCommitTierRefreshCollector) {
	if tx == nil {
		return nil, nil
	}
	if tx.Statement != nil && tx.Statement.Context != nil {
		if existing, ok := tx.Statement.Context.Value(adtyPostCommitTierRefreshCollectorKey{}).(*AdtyPostCommitTierRefreshCollector); ok && existing != nil {
			return tx, existing
		}
	}
	collector := &AdtyPostCommitTierRefreshCollector{}
	ctx := context.Background()
	if tx.Statement != nil && tx.Statement.Context != nil {
		ctx = tx.Statement.Context
	}
	return tx.WithContext(context.WithValue(ctx, adtyPostCommitTierRefreshCollectorKey{}, collector)), collector
}

// RecordAdtyPostCommitTierRefreshTx records siteID into the transaction's collector if attached.
func RecordAdtyPostCommitTierRefreshTx(tx *gorm.DB, siteID int) bool {
	if siteID <= 0 || tx == nil || tx.Statement == nil || tx.Statement.Context == nil {
		return false
	}
	collector, ok := tx.Statement.Context.Value(adtyPostCommitTierRefreshCollectorKey{}).(*AdtyPostCommitTierRefreshCollector)
	if !ok || collector == nil {
		return false
	}
	collector.Add(siteID)
	return true
}

// FlushAdtyPostCommitTierRefresh executes the registered service hook for all collected sites.
func FlushAdtyPostCommitTierRefresh(collector *AdtyPostCommitTierRefreshCollector) {
	if collector == nil || AdtyOnPostCommitTierRefresh == nil {
		return
	}
	ids := collector.SiteIDs()
	if len(ids) == 0 {
		return
	}
	AdtyOnPostCommitTierRefresh(ids)
}

// Attach the immutable payer scope to all batch queries in this transaction.
func withOwnerFundScope(tx *gorm.DB, op *BillingOperation) (*gorm.DB, error) {
	ctx := tx.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, ownerWalletPreAdjustedKey{}, true)
	if op.PayerKind != BillingPayerOwner {
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return nil, err
		}
		if !hasSiteTable {
			return tx.WithContext(ctx), nil
		}
	}
	id := 0
	if op.PayerKind == BillingPayerOwner {
		id = op.SiteId
	}
	return tx.WithContext(context.WithValue(ctx, ownerLotScopeKey{}, id)), nil
}

// Reverse only settled shares belonging to this original self-use request.
func reverseOwnerPrincipalTx(tx *gorm.DB, op *BillingOperation, amount int64) ([]AdtyReversedFundShare, int64, error) {
	root := op.EarningRootKey
	if root == "" {
		root = op.OperationKey
	}
	var sources []BillingOperation
	if err := tx.Where("user_id = ? AND site_id = ? AND payer_kind = ? AND (operation_key = ? OR earning_root_key = ?) AND operation_key <> ?", op.UserId, op.SiteId, BillingPayerOwner, root, root, op.OperationKey).Order("created_at DESC, operation_key DESC").Find(&sources).Error; err != nil {
		return nil, 0, err
	}
	keys := make([]string, 0, len(sources))
	for _, source := range sources {
		keys = append(keys, source.OperationKey)
	}
	var settled int64
	if err := tx.Model(&AdtyFundAllocation{}).Where("user_id = ? AND operation_id IN ?", op.UserId, keys).Select("COALESCE(SUM(settled),0)").Scan(&settled).Error; err != nil {
		return nil, 0, err
	}
	if settled < amount {
		return nil, 0, ErrBillingOperationConflict
	}
	return reverseSettledAdtyFundSourcesTx(tx, op.UserId, keys, op.OperationKey, amount)
}

// reversePersonalStreamAllocationsTx reverses already-settled shares from a personal
// request's Realtime WSS child stream operations (direct:*) and root operation when
// final settlement returns quota below StreamWalletQuota (R2-002).
func reversePersonalStreamAllocationsTx(tx *gorm.DB, op *BillingOperation, amount int64) ([]AdtyReversedFundShare, int64, error) {
	if tx == nil || op == nil || amount <= 0 {
		return nil, 0, nil
	}
	root := op.EarningRootKey
	if root == "" {
		root = op.OperationKey
	}
	var sources []BillingOperation
	if err := tx.Select("operation_key").
		Where("user_id = ? AND (operation_key = ? OR earning_root_key = ?) AND operation_key <> ?", op.UserId, root, root, op.OperationKey).
		Order("created_at DESC, operation_key DESC").
		Find(&sources).Error; err != nil {
		return nil, 0, err
	}
	keys := make([]string, 0, len(sources)+1)
	seen := map[string]struct{}{}
	for _, s := range sources {
		if s.OperationKey != "" {
			if _, ok := seen[s.OperationKey]; !ok {
				seen[s.OperationKey] = struct{}{}
				keys = append(keys, s.OperationKey)
			}
		}
	}
	if _, ok := seen[root]; !ok && root != "" {
		keys = append(keys, root)
	}
	if len(keys) == 0 {
		return nil, 0, nil
	}
	return reverseSettledAdtyFundSourcesTx(tx, op.UserId, keys, op.OperationKey, amount)
}

func eligibleFundLots(tx *gorm.DB, userID int) *gorm.DB {
	q := tx.Where("user_id = ?", userID)
	id, ok := tx.Statement.Context.Value(ownerLotScopeKey{}).(int)
	if !ok {
		return q
	}
	if id > 0 {
		return q.Where("site_id = ? AND kind = ?", id, "principal")
	}
	// R13-015: Owner principal lots still pinned to any owned site (active or closed
	// pending post-review migration) remain booked to operating(site_id) and must stay
	// excluded from ordinary personal wallet allocation until migrated to site_id = 0.
	return q.Where("(kind <> 'principal' OR site_id IS NULL OR site_id NOT IN (?))", tx.Model(&AdtySite{}).Select("id").Where("owner_user_id = ?", userID))
}

// Available site principal excludes shares still reserved by another request.
func AdtyOwnerPrincipalAvailable(tx *gorm.DB, userID, siteID int) (int64, error) {
	q := tx.Model(&AdtyFundBatch{}).Where("user_id = ? AND kind = ? AND remaining > 0", userID, "principal")
	if siteID > 0 {
		q = q.Where("site_id = ?", siteID)
	} else {
		q = q.Where("site_id IN (?)", tx.Model(&AdtySite{}).Select("id").Where("owner_user_id = ?", userID))
	}
	const sum = "COALESCE(SUM(remaining - COALESCE((SELECT SUM(a.held-a.settled) FROM adty_fund_allocations a WHERE a.batch_id=adty_fund_batches.id AND a.held>a.settled),0)),0)"
	var available int64
	err := q.Select(sum).Scan(&available).Error
	return available, err
}

// AdtyOwnerScopedWallet exposes the owner self-use vs ordinary wallet isolation
// calculation for non-transactional pre-checks such as Realtime WSS streaming.
func AdtyOwnerScopedWallet(tx *gorm.DB, op *BillingOperation, balance int) (int, error) {
	if tx == nil {
		tx = DB
	}
	if op == nil {
		return balance, nil
	}
	return ownerScopedWallet(tx, op, balance)
}

func ownerScopedWallet(tx *gorm.DB, op *BillingOperation, balance int) (int, error) {
	if op.PayerKind != BillingPayerOwner {
		hasSiteTable, err := AdtyTableExists(tx, &AdtySite{})
		if err != nil {
			return 0, err
		}
		if !hasSiteTable {
			overdueGift, err := overdueUnsweptExpiringGiftQuotaTx(tx, op.UserId, time.Now())
			if err != nil {
				return 0, err
			}
			return int(max(0, int64(balance)-overdueGift)), nil
		}
	}
	siteID := 0
	if op.PayerKind == BillingPayerOwner {
		siteID = op.SiteId
	}
	available, err := AdtyOwnerPrincipalAvailable(tx, op.UserId, siteID)
	if err != nil {
		return 0, err
	}
	if siteID > 0 {
		return int(min(int64(balance), available)), nil
	}
	overdueGift, err := overdueUnsweptExpiringGiftQuotaTx(tx, op.UserId, time.Now())
	if err != nil {
		return 0, err
	}
	return int(max(0, int64(balance)-available-overdueGift)), nil
}
