package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"time"
)

// AdtyGiftExpirationItem summarizes one expired gift batch cleared by the daily task.
type AdtyGiftExpirationItem struct {
	BatchID      int64  `json:"batch_id"`
	UserID       int    `json:"user_id"`
	Source       string `json:"source"`
	Original     int64  `json:"original"`
	Consumed     int64  `json:"consumed"`
	ExpiredQuota int64  `json:"expired_quota"`
	LedgerID     int64  `json:"ledger_id"`
}

// AdtyGiftExpiryMidnightUnix returns the 00:00:00 Unix timestamp of the calendar
// day containing expiresAtUnix in loc (defaults to configured business timezone
// when loc is nil — R1-077).
func AdtyGiftExpiryMidnightUnix(expiresAtUnix int64, loc *time.Location) int64 {
	if loc == nil {
		loc = AdtyBusinessLocation(nil)
	}
	t := time.Unix(expiresAtUnix, 0).In(loc)
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc).Unix()
}

// ExpireAdtyGiftBatches runs the daily post-midnight expiration sweep at now,
// clearing unconsumed remaining quota on expired gift batches and recording
// a gift_expire balance ledger row per batch (DEC-031).
// Each batch runs in its own short transaction (R1-028) so one user's shortfall
// or lock error never rolls back expiration across the rest of the platform.
func ExpireAdtyGiftBatches(now time.Time) ([]AdtyGiftExpirationItem, error) {
	if DB == nil {
		return nil, nil
	}
	if err := adtyRequireFundBatchTable(DB); err != nil {
		return nil, err
	}
	if err := AdtyFundAllocationTableReady(DB); err != nil {
		return nil, err
	}
	loc := now.Location()
	if loc == nil || loc == time.Local || loc == time.UTC {
		loc = AdtyBusinessLocation(DB)
		now = now.In(loc)
	}
	nowUnix := now.Unix()
	dayStart := AdtyGiftExpiryMidnightUnix(nowUnix, loc)
	nextDay := time.Unix(dayStart, 0).In(loc).AddDate(0, 0, 1).Unix()
	const batchLimit = 1000
	items := make([]AdtyGiftExpirationItem, 0)
	seenUsers := map[int]struct{}{}
	var firstErr error
	var lastUserID int
	var lastID int64
	hasCursor := false
	for {
		var candidates []AdtyFundBatch
		q := DB.Select("id", "user_id").
			Where("owner_type = ? AND expires_at IS NOT NULL AND expires_at > 0 AND expires_at < ? AND remaining > 0", AdtyBalanceOwnerUser, nextDay)
		if hasCursor {
			q = q.Where("(user_id > ? OR (user_id = ? AND id > ?))", lastUserID, lastUserID, lastID)
		}
		if err := q.Order("user_id ASC, id ASC").Limit(batchLimit).Find(&candidates).Error; err != nil {
			return items, err
		}
		if len(candidates) == 0 {
			break
		}
		last := candidates[len(candidates)-1]
		lastUserID, lastID, hasCursor = last.UserId, last.Id, true
		for _, cand := range candidates {
			var item *AdtyGiftExpirationItem
			txErr := DB.Transaction(func(tx *gorm.DB) error {
				var err error
				item, err = expireSingleAdtyGiftBatchTx(tx, cand.Id, now, loc)
				return err
			})
			if txErr != nil {
				common.SysError(common.LogText("expire gift batch id=%d user=%d failed (isolated): %s", cand.Id, cand.UserId, txErr.Error()))
				if firstErr == nil {
					firstErr = txErr
				}
				continue
			}
			if item == nil {
				continue
			}
			items = append(items, *item)
			if _, ok := seenUsers[item.UserID]; !ok {
				seenUsers[item.UserID] = struct{}{}
				_ = invalidateUserCache(item.UserID)
				_ = PublishUserAuthCache(item.UserID)
			}
		}
		if len(candidates) < batchLimit {
			break
		}
	}
	return items, firstErr
}

// ExpireAdtyGiftBatchesAt runs ExpireAdtyGiftBatches at the given Unix timestamp
// in the configured business timezone (R1-077).
func ExpireAdtyGiftBatchesAt(nowUnix int64) ([]AdtyGiftExpirationItem, error) {
	return ExpireAdtyGiftBatches(time.Unix(nowUnix, 0).In(AdtyBusinessLocation(DB)))
}

func expireSingleAdtyGiftBatchTx(tx *gorm.DB, batchID int64, now time.Time, loc *time.Location) (*AdtyGiftExpirationItem, error) {
	nowUnix := now.Unix()
	var stub AdtyFundBatch
	if err := tx.Select("id", "user_id").First(&stub, batchID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	balanceBefore, _, _, err := loadLockedUserLogicalQuotaTx(tx, stub.UserId)
	if err != nil {
		return nil, err
	}
	var batch AdtyFundBatch
	if err := lockForUpdate(tx).First(&batch, batchID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if !batch.IsExpiringGift() || batch.ExpiresAt == nil || *batch.ExpiresAt <= 0 || batch.Remaining <= 0 {
		return nil, nil
	}
	midnightCutoff := AdtyGiftExpiryMidnightUnix(*batch.ExpiresAt, loc)
	if nowUnix < midnightCutoff {
		return nil, nil
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, batch.UserId)
	if err != nil {
		return nil, err
	}
	held := heldByBatch[batch.Id]
	clearQuota := batch.Remaining - held
	if clearQuota < 0 {
		clearQuota = 0
	}
	consumed := batch.Original - batch.Remaining - batch.ExpiredQuota
	if consumed < 0 {
		consumed = 0
	}
	if clearQuota == 0 {
		return nil, nil
	}
	idemKey := fmt.Sprintf("gift_expire:batch:%d:through:%d", batch.Id, batch.ExpiredQuota+clearQuota)
	debitQuota := clearQuota
	if debitQuota > balanceBefore {
		return nil, ErrAdtyFundBatchShortfall
	}
	if _, debited, err := AdtyDebitUserQuotaTx(tx, batch.UserId, debitQuota); err != nil {
		return nil, err
	} else if debited != debitQuota {
		return nil, ErrAdtyFundBatchShortfall
	}
	ledger := &AdtyBalanceLedger{
		UserId:         batch.UserId,
		DeltaQuota:     -debitQuota,
		BalanceBefore:  balanceBefore,
		BalanceAfter:   balanceBefore - debitQuota,
		Type:           AdtyLedgerTypeGiftExpire,
		RefType:        "fund_batch",
		RefId:          fmt.Sprintf("batch:%d|source:%s", batch.Id, batch.Source),
		Reason:         fmt.Sprintf("expired gift batch %d (source=%s, expired_quota=%d)", batch.Id, batch.Source, clearQuota),
		IdempotencyKey: &idemKey,
	}
	if err := RecordAdtyBalanceLedgerTx(tx, ledger); err != nil {
		return nil, err
	}
	nextRemaining := batch.Remaining - clearQuota
	nextStatus := AdtyFundBatchStatusExpired
	if nextRemaining > 0 {
		nextStatus = AdtyFundBatchStatusActive
	}
	if err := tx.Model(&AdtyFundBatch{}).
		Where("id = ? AND remaining = ?", batch.Id, batch.Remaining).
		Updates(map[string]any{
			"remaining":     nextRemaining,
			"expired_quota": batch.ExpiredQuota + clearQuota,
			"expired_at":    nowUnix,
			"status":        nextStatus,
		}).Error; err != nil {
		return nil, err
	}
	return &AdtyGiftExpirationItem{
		BatchID:      batch.Id,
		UserID:       batch.UserId,
		Source:       batch.Source,
		Original:     batch.Original,
		Consumed:     consumed,
		ExpiredQuota: clearQuota,
		LedgerID:     ledger.Id,
	}, nil
}

// ExpireAdtyGiftBatchesTx clears unconsumed quota on all expiring gift batches
// whose expiration cutoff has passed as of now inside tx. Already-consumed
// portions are never cleared again.
func ExpireAdtyGiftBatchesTx(tx *gorm.DB, now time.Time) ([]AdtyGiftExpirationItem, error) {
	if tx == nil {
		return nil, nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return nil, err
	}
	if err := AdtyFundAllocationTableReady(tx); err != nil {
		return nil, err
	}
	loc := now.Location()
	if loc == nil || loc == time.Local || loc == time.UTC {
		loc = AdtyBusinessLocation(tx)
		now = now.In(loc)
	}
	nowUnix := now.Unix()
	dayStart := AdtyGiftExpiryMidnightUnix(nowUnix, loc)
	nextDay := time.Unix(dayStart, 0).In(loc).AddDate(0, 0, 1).Unix()
	const batchLimit = 1000
	items := make([]AdtyGiftExpirationItem, 0)
	var lastUserID int
	var lastID int64
	hasCursor := false
	for {
		var candidates []AdtyFundBatch
		q := tx.Select("id", "user_id").
			Where("owner_type = ? AND expires_at IS NOT NULL AND expires_at > 0 AND expires_at < ? AND remaining > 0", AdtyBalanceOwnerUser, nextDay)
		if hasCursor {
			q = q.Where("(user_id > ? OR (user_id = ? AND id > ?))", lastUserID, lastUserID, lastID)
		}
		if err := q.Order("user_id ASC, id ASC").Limit(batchLimit).Find(&candidates).Error; err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			break
		}
		last := candidates[len(candidates)-1]
		lastUserID, lastID, hasCursor = last.UserId, last.Id, true
		for i := range candidates {
			item, err := expireSingleAdtyGiftBatchTx(tx, candidates[i].Id, now, loc)
			if err != nil {
				return nil, err
			}
			if item != nil {
				items = append(items, *item)
			}
		}
		if len(candidates) < batchLimit {
			break
		}
	}
	return items, nil
}

// isAdtyFundBatchExpiredAt reports whether batch is an expiring gift lot whose
// business-midnight cutoff has already passed at nowUnix (R12-027).
func isAdtyFundBatchExpiredAt(batch *AdtyFundBatch, nowUnix int64, loc *time.Location) bool {
	if batch == nil {
		return false
	}
	if batch.Status == AdtyFundBatchStatusExpired {
		return true
	}
	if !batch.IsExpiringGift() || batch.ExpiresAt == nil || *batch.ExpiresAt <= 0 {
		return false
	}
	return nowUnix >= AdtyGiftExpiryMidnightUnix(*batch.ExpiresAt, loc)
}

// ExpireOverdueAdtyGiftBatchesForUserTx synchronously expires any overdue
// expiring-gift batches for an already-locked user inside tx (R12-027).
// Each batch runs in a savepoint so restricted-write / shortfall conditions
// never roll back live billing settlements.
func ExpireOverdueAdtyGiftBatchesForUserTx(tx *gorm.DB, userID int, now time.Time) (int64, error) {
	if tx == nil || userID <= 0 {
		return 0, nil
	}
	hasBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return 0, err
	}
	hasAllocTable, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return 0, err
	}
	hasLedgerTable, err := AdtyTableExists(tx, &AdtyBalanceLedger{})
	if err != nil {
		return 0, err
	}
	if !hasBatchTable || !hasAllocTable || !hasLedgerTable {
		return 0, nil
	}
	loc := now.Location()
	if loc == nil || loc == time.Local || loc == time.UTC {
		loc, err = AdtyBusinessLocationStrict(tx)
		if err != nil {
			return 0, err
		}
		now = now.In(loc)
	}
	nowUnix := now.Unix()
	dayStart := AdtyGiftExpiryMidnightUnix(nowUnix, loc)
	nextDay := time.Unix(dayStart, 0).In(loc).AddDate(0, 0, 1).Unix()
	var candidates []AdtyFundBatch
	if err := tx.Select("id").
		Where("owner_type = ? AND user_id = ? AND expires_at IS NOT NULL AND expires_at > 0 AND expires_at < ? AND remaining > 0", AdtyBalanceOwnerUser, userID, nextDay).
		Order("id ASC").
		Find(&candidates).Error; err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	var expiredTotal int64
	for _, cand := range candidates {
		var item *AdtyGiftExpirationItem
		spErr := tx.Transaction(func(sp *gorm.DB) error {
			var err error
			item, err = expireSingleAdtyGiftBatchTx(sp, cand.Id, now, loc)
			return err
		})
		if spErr != nil {
			if errors.Is(spErr, ErrAdtyFundWriteRestricted) || errors.Is(spErr, ErrAdtyFundBatchShortfall) {
				continue
			}
			return expiredTotal, spErr
		}
		if item != nil {
			expiredTotal += item.ExpiredQuota
		}
	}
	return expiredTotal, nil
}

// overdueUnsweptExpiringGiftQuotaTx sums remaining unheld quota on expiring
// gift batches whose midnight cutoff has already passed (e.g., if a reviewing
// restriction prevented sweeping them), so spendable balance never includes them.
func overdueUnsweptExpiringGiftQuotaTx(tx *gorm.DB, userID int, now time.Time) (int64, error) {
	if tx == nil || userID <= 0 {
		return 0, nil
	}
	hasBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return 0, err
	}
	if !hasBatchTable {
		return 0, nil
	}
	loc, err := AdtyBusinessLocationStrict(tx)
	if err != nil {
		return 0, err
	}
	now = now.In(loc)
	nowUnix := now.Unix()
	dayStart := AdtyGiftExpiryMidnightUnix(nowUnix, loc)
	nextDay := time.Unix(dayStart, 0).In(loc).AddDate(0, 0, 1).Unix()
	var batches []AdtyFundBatch
	if err := tx.Where("owner_type = ? AND user_id = ? AND expires_at IS NOT NULL AND expires_at > 0 AND expires_at < ? AND remaining > 0", AdtyBalanceOwnerUser, userID, nextDay).
		Order("id ASC").
		Find(&batches).Error; err != nil {
		return 0, err
	}
	if len(batches) == 0 {
		return 0, nil
	}
	heldByBatch := map[int64]int64{}
	hasAllocTable, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return 0, err
	}
	if hasAllocTable {
		heldByBatch, err = outstandingAdtyFundAllocationByBatchTx(tx, userID)
		if err != nil {
			return 0, err
		}
	}
	var overdue int64
	for i := range batches {
		if !isAdtyFundBatchExpiredAt(&batches[i], nowUnix, loc) {
			continue
		}
		unheld := batches[i].Remaining - heldByBatch[batches[i].Id]
		if unheld > 0 {
			overdue += unheld
		}
	}
	return overdue, nil
}

// adtyMoveFundBatchesToSiteTx 把迁移用户的批次一起搬到目标站（ISS-R4-0047）。
//
// 站迁移以前不需要碰批次表：那张表里根本没有站点字段。加了 site_id 之后不动它，
// 迁移完就是「客户在新站、本金挂在旧站」，按站点算本金负债会把两个站同时算错。
//
// 只搬 site_id 等于原站的行：NULL 是「当时就证不出站点」的历史行，搬过去只是把
// 未知换成错的已知。表不存在说明这套库还没建批次表，没有批次可搬，不是错误。
func adtyMoveFundBatchesToSiteTx(tx *gorm.DB, userIDs []int, fromSite, toSite int) error {
	if tx == nil || len(userIDs) == 0 || fromSite == toSite {
		return nil
	}
	hasBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return err
	}
	if !hasBatchTable {
		return nil
	}
	return tx.Model(&AdtyFundBatch{}).
		Where("user_id IN ? AND site_id = ?", userIDs, fromSite).
		Update("site_id", toSite).Error
}
