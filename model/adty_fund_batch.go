package model

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"strings"
	"time"
)

// ErrAdtyFundBatchShortfall is returned when FIFO lots cannot cover a debit.
var ErrAdtyFundBatchShortfall = errors.New("fund batches cannot cover the debit")

// ErrAdtyFundBatchTableMissing is returned when fund batches cannot be written
// or consumed because the batch table is absent.
var ErrAdtyFundBatchTableMissing = errors.New("adty fund batch table is missing")

const (
	AdtyFundBatchKindPrincipal     = "principal"
	AdtyFundBatchKindBonus         = "bonus"
	AdtyFundBatchKindExpiringBonus = "expiring_bonus"

	AdtyGiftCategoryPermanent = "permanent_bonus"
	AdtyGiftCategoryExpiring  = "expiring_bonus"

	AdtyFundBatchStatusActive    = "active"
	AdtyFundBatchStatusExhausted = "exhausted"
	AdtyFundBatchStatusExpired   = "expired"

	AdtyLedgerTypeGiftExpire       = "gift_expire"
	AdtyLedgerTypeRootExpiringGift = "root_expiring_gift"
)

func adtyFundBatchShortfallError(uncovered int64) error {
	return fmt.Errorf("%w: uncovered %d", ErrAdtyFundBatchShortfall, uncovered)
}

// AdtyFundBatch is one recharge principal, permanent recharge bonus, or
// time-limited Root gift lot (DEC-031 / G.3 / A.12).
//
// SiteId 是这批额度归属的站（0 是主站）。A.12.1 要求批次自带站点；
// 指针为 nil 表示「证不出站点」：历史行与没有订单/凭据可查的补建额度留 NULL，
// 不写推断值——推断值一旦落库就再也分不清真假。
type AdtyFundBatch struct {
	Id           int64  `json:"id"`
	OwnerType    string `json:"-" gorm:"type:varchar(16);not null;default:'user';uniqueIndex:idx_adty_fund_batch_user_source_kind,priority:1"`
	OwnerId      int64  `json:"-" gorm:"not null;default:0;uniqueIndex:idx_adty_fund_batch_user_source_kind,priority:2"`
	UserId       int    `json:"user_id" gorm:"uniqueIndex:idx_adty_fund_batch_user_source_kind,priority:3;index"`
	SiteId       *int   `json:"site_id,omitempty" gorm:"index"`
	Kind         string `json:"kind" gorm:"type:varchar(16);uniqueIndex:idx_adty_fund_batch_user_source_kind,priority:5;index"`
	GiftCategory string `json:"gift_category,omitempty" gorm:"type:varchar(32);index"`
	Source       string `json:"source" gorm:"type:varchar(191);uniqueIndex:idx_adty_fund_batch_user_source_kind,priority:4;index"`
	Original     int64  `json:"original"`
	Remaining    int64  `json:"remaining"`
	EffectiveAt  int64  `json:"-" gorm:"not null;default:0"`
	Reclaimed    int64  `json:"-" gorm:"not null;default:0"`
	ExpiredQuota int64  `json:"expired_quota,omitempty" gorm:"not null;default:0"`
	ExpiresAt    *int64 `json:"expires_at,omitempty" gorm:"index"`
	ExpiredAt    int64  `json:"expired_at,omitempty" gorm:"not null;default:0"`
	Status       string `json:"status,omitempty" gorm:"type:varchar(16);index;not null;default:'active'"`
	CreatedAt    int64  `json:"created_at" gorm:"autoCreateTime;index"`
}

func (AdtyFundBatch) TableName() string { return "adty_fund_batches" }

func (b *AdtyFundBatch) BeforeCreate(*gorm.DB) error {
	if b.OwnerType == "" {
		b.OwnerType = AdtyBalanceOwnerUser
	}
	if b.OwnerType == AdtyBalanceOwnerUser && b.OwnerId == 0 && b.UserId > 0 {
		b.OwnerId = int64(b.UserId)
	}
	return nil
}

// IsExpiringGift reports whether this batch is a time-limited gift lot (DEC-031)
// rather than principal or permanent recharge bonus.
func (b AdtyFundBatch) IsExpiringGift() bool {
	if b.Kind == AdtyFundBatchKindPrincipal {
		return false
	}
	if b.Kind == AdtyFundBatchKindExpiringBonus || b.GiftCategory == AdtyGiftCategoryExpiring {
		return true
	}
	return b.ExpiresAt != nil && *b.ExpiresAt > 0
}

// adtyMissingFundBatchKinds 返回 wanted 里按 (user_id, source, kind) 还不存在的那些行——
// 与唯一索引 idx_adty_fund_batch_user_source_kind 同一个维度。
func adtyMissingFundBatchKinds(tx *gorm.DB, userID int, source string, wanted []AdtyFundBatch) ([]AdtyFundBatch, error) {
	kinds := make([]string, 0, len(wanted))
	for _, row := range wanted {
		kinds = append(kinds, row.Kind)
	}
	var present []string
	if err := tx.Model(&AdtyFundBatch{}).
		Where("user_id = ? AND source = ? AND kind IN ?", userID, source, kinds).
		Pluck("kind", &present).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(present))
	for _, kind := range present {
		seen[kind] = true
	}
	missing := make([]AdtyFundBatch, 0, len(wanted))
	for _, row := range wanted {
		if !seen[row.Kind] {
			missing = append(missing, row)
		}
	}
	return missing, nil
}

// CreateAdtyFundBatchesTx records the principal and bonus lots for one credit.
// A replay of the same source does not insert a second pair.
// 站点不可知的调用方用它：批次落 NULL，不猜。
//
// 幂等判据是 (user_id, source, kind)，和唯一索引同维度：已经记过的 kind 不会重复插入，
// 但同一 source 下还缺的 kind 会补建。旧版只用 (user_id, source) 计数，existing > 0
// 就 return nil，于是「先只传 principal、后补 bonus」这种调用被静默吞掉、函数还返回成功
// （ISS-R4-0025）。
//
// 调用约束：一个 source 对应一次入账事件。同一 source 下分两次调用、各传一种 kind 是
// 允许的（第二次补建缺的那一种）；但本函数只按行去重，不比较金额——重复调用不会把
// remaining 改成新金额。新增调用点若自带新 source，必须自己保证这个 source 只有一个
// 「首次写入者」，否则第二次调用会被当成重放。
func CreateAdtyFundBatchesTx(tx *gorm.DB, userID int, source string, principal, bonus int64) error {
	return CreateAdtyFundBatchesWithSiteTx(tx, userID, nil, source, principal, bonus)
}

// AdtyFundBatchSiteID 把已知站点变成写进批次的指针。0 是主站，是具体值而不是
// 「未知」；未知只能传 nil。
func AdtyFundBatchSiteID(siteID int) *int { return &siteID }

// CreateAdtyFundBatchesWithSiteTx 同 CreateAdtyFundBatchesTx，并记下这批额度的
// 站点（ISS-R4-0047）。
//
// 站点是批次自带的属性，不是每次查询时反推的：站迁移时批次必须跟着客户一起搬
// （见 AdtySetUsersSiteTx），所以站点一旦写入就由账本自己维护。
func CreateAdtyFundBatchesWithSiteTx(tx *gorm.DB, userID int, siteID *int, source string, principal, bonus int64) error {
	if tx == nil || userID <= 0 || source == "" {
		return nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return err
	}
	now := common.GetTimestamp()
	wanted := make([]AdtyFundBatch, 0, 2)
	if principal > 0 {
		wanted = append(wanted, AdtyFundBatch{
			UserId:    userID,
			SiteId:    siteID,
			Kind:      AdtyFundBatchKindPrincipal,
			Source:    source,
			Original:  principal,
			Remaining: principal,
			Status:    AdtyFundBatchStatusActive,
			CreatedAt: now,
		})
	}
	if bonus > 0 {
		wanted = append(wanted, AdtyFundBatch{
			UserId:       userID,
			SiteId:       siteID,
			Kind:         AdtyFundBatchKindBonus,
			GiftCategory: AdtyGiftCategoryPermanent,
			Source:       source,
			Original:     bonus,
			Remaining:    bonus,
			Status:       AdtyFundBatchStatusActive,
			CreatedAt:    now,
		})
	}
	if len(wanted) == 0 {
		return nil
	}
	missing, err := adtyMissingFundBatchKinds(tx, userID, source, wanted)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	// Insert under a SAVEPOINT so a concurrent unique conflict does not
	// abort the caller's PostgreSQL transaction.
	err = tx.Transaction(func(inner *gorm.DB) error {
		return inner.Create(&missing).Error
	})
	if err == nil {
		return nil
	}
	if !isAdtyUniqueViolation(err) {
		return err
	}
	// 并发下另一个事务先插了其中一行。只有「这一笔想要的每种 kind 现在都在库里」
	// 才算幂等成功；缺任何一种就是这笔入账少落了一行，必须返回错误让调用方回滚，
	// 不能像旧代码那样把冲突一律吞成 nil。
	still, queryErr := adtyMissingFundBatchKinds(tx, userID, source, wanted)
	if queryErr != nil {
		return queryErr
	}
	if len(still) == 0 {
		return nil
	}
	return fmt.Errorf("adty fund batch insert conflicted and %d kind(s) are still missing: %w", len(still), err)
}

// CreateAdtyExpiringBonusBatchTx records one time-limited gift lot (DEC-031)
// distinct from permanent recharge bonus.
func CreateAdtyExpiringBonusBatchTx(tx *gorm.DB, userID int, siteID *int, source string, bonusQuota int64, expiresAt int64) (*AdtyFundBatch, error) {
	if tx == nil {
		return nil, errors.New("transaction is required")
	}
	source = strings.TrimSpace(source)
	if userID <= 0 || source == "" || bonusQuota <= 0 || expiresAt <= 0 {
		return nil, errors.New("invalid expiring gift batch parameters")
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return nil, err
	}
	var existing AdtyFundBatch
	err := tx.Where("user_id = ? AND source = ? AND kind IN ?", userID, source, []string{AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus}).
		First(&existing).Error
	if err == nil {
		if existing.Original != bonusQuota || existing.ExpiresAt == nil || *existing.ExpiresAt != expiresAt || !existing.IsExpiringGift() {
			return nil, ErrAdtyIdempotencyConflict
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	exp := expiresAt
	row := AdtyFundBatch{
		UserId:       userID,
		SiteId:       siteID,
		Kind:         AdtyFundBatchKindBonus,
		GiftCategory: AdtyGiftCategoryExpiring,
		Source:       source,
		Original:     bonusQuota,
		Remaining:    bonusQuota,
		ExpiresAt:    &exp,
		Status:       AdtyFundBatchStatusActive,
		CreatedAt:    common.GetTimestamp(),
	}
	createErr := tx.Transaction(func(inner *gorm.DB) error {
		return inner.Create(&row).Error
	})
	if createErr != nil {
		if isAdtyUniqueViolation(createErr) {
			if qErr := tx.Where("user_id = ? AND source = ? AND kind IN ?", userID, source, []string{AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus}).
				First(&existing).Error; qErr == nil {
				if existing.Original != bonusQuota || existing.ExpiresAt == nil || *existing.ExpiresAt != expiresAt || !existing.IsExpiringGift() {
					return nil, ErrAdtyIdempotencyConflict
				}
				return &existing, nil
			}
		}
		return nil, createErr
	}
	return &row, nil
}

func adtyRequireFundBatchTable(tx *gorm.DB) error {
	hasTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return err
	}
	if !hasTable {
		return ErrAdtyFundBatchTableMissing
	}
	return nil
}

func sortAdtyFundBatches(rows []AdtyFundBatch) {
	for i := 1; i < len(rows); i++ {
		item := rows[i]
		j := i
		for j > 0 && adtyFundBatchLess(item, rows[j-1]) {
			rows[j] = rows[j-1]
			j--
		}
		rows[j] = item
	}
}

func adtyFundBatchOrderRank(row AdtyFundBatch) int {
	if row.Kind == AdtyFundBatchKindPrincipal {
		return 0
	}
	if row.IsExpiringGift() {
		return 1
	}
	return 2
}

// adtyFundBatchLess enforces the DEC-031 / A.12.2 consumption order:
//  1. Principal lots (FIFO by CreatedAt, Id)
//  2. Time-limited gift lots (ordered by ExpiresAt ASC, then Id)
//  3. Permanent recharge bonus lots (FIFO by CreatedAt, Id)
func adtyFundBatchLess(a, b AdtyFundBatch) bool {
	rankA := adtyFundBatchOrderRank(a)
	rankB := adtyFundBatchOrderRank(b)
	if rankA != rankB {
		return rankA < rankB
	}
	if rankA == 1 {
		expA := int64(0)
		if a.ExpiresAt != nil {
			expA = *a.ExpiresAt
		}
		expB := int64(0)
		if b.ExpiresAt != nil {
			expB = *b.ExpiresAt
		}
		if expA != expB {
			return expA < expB
		}
		return a.Id < b.Id
	}
	if a.CreatedAt != b.CreatedAt {
		return a.CreatedAt < b.CreatedAt
	}
	if rankA == 0 && a.Source != b.Source {
		return a.Source < b.Source
	}
	return a.Id < b.Id
}

// AdtyFundBatchKindRemaining is the remaining quota of each lot category for one user.
// Bonus holds permanent recharge gift quota; ExpiringBonus holds time-limited gift quota (DEC-031).
type AdtyFundBatchKindRemaining struct {
	Principal     int64 `json:"principal"`
	Bonus         int64 `json:"bonus"`
	ExpiringBonus int64 `json:"expiring_bonus"`
	NextExpiresAt int64 `json:"next_expires_at,omitempty"`
	HasLots       bool  `json:"has_lots"`
}

// TotalBonus returns the combined remaining gift quota (permanent + expiring).
func (r AdtyFundBatchKindRemaining) TotalBonus() int64 {
	return r.Bonus + r.ExpiringBonus
}

// SumAdtyFundBatchRemainingByKind totals remaining principal, permanent bonus,
// and time-limited gift lots. It does not invent lots and does not include
// promised or not-yet-granted bonus.
func SumAdtyFundBatchRemainingByKind(userID int) (AdtyFundBatchKindRemaining, error) {
	sums, err := SumAdtyFundBatchRemainingByKindForUsers([]int{userID})
	if err != nil {
		return AdtyFundBatchKindRemaining{}, err
	}
	return sums[userID], nil
}

// SumAdtyFundBatchRemainingByKindForUsers totals remaining principal, permanent
// bonus, and expiring bonus lots per user.
func SumAdtyFundBatchRemainingByKindForUsers(userIDs []int) (map[int]AdtyFundBatchKindRemaining, error) {
	out := map[int]AdtyFundBatchKindRemaining{}
	if DB == nil || len(userIDs) == 0 {
		return out, nil
	}
	ids := uniquePositiveIDs(userIDs)
	if len(ids) == 0 {
		return out, nil
	}
	if err := adtyRequireFundBatchTable(DB); err != nil {
		return nil, err
	}
	var rows []AdtyFundBatch
	if err := DB.Model(&AdtyFundBatch{}).
		Where("user_id IN ? AND kind IN ?", ids, []string{
			AdtyFundBatchKindPrincipal,
			AdtyFundBatchKindBonus,
			AdtyFundBatchKindExpiringBonus,
		}).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	heldByBatch := map[int64]int64{}
	hasAllocTable, err := AdtyTableExists(DB, &AdtyFundAllocation{})
	if err != nil {
		return nil, err
	}
	if hasAllocTable {
		var allocRows []struct {
			BatchId int64
			Held    int64
		}
		if err := DB.Model(&AdtyFundAllocation{}).
			Select("batch_id, coalesce(sum(held - settled),0) as held").
			Where("user_id IN ? AND held > settled", ids).
			Group("batch_id").
			Scan(&allocRows).Error; err != nil {
			return nil, err
		}
		for _, alloc := range allocRows {
			if alloc.Held > 0 {
				heldByBatch[alloc.BatchId] = alloc.Held
			}
		}
	}
	loc, err := AdtyBusinessLocationStrict(DB)
	if err != nil {
		return nil, err
	}
	nowUnix := time.Now().In(loc).Unix()
	for i := range rows {
		row := rows[i]
		current := out[row.UserId]
		current.HasLots = true
		if row.Status == AdtyFundBatchStatusExpired || isAdtyFundBatchExpiredAt(&row, nowUnix, loc) {
			out[row.UserId] = current
			continue
		}
		avail := row.Remaining - heldByBatch[row.Id]
		if avail < 0 {
			avail = 0
		}
		switch {
		case row.Kind == AdtyFundBatchKindPrincipal:
			current.Principal += avail
		case row.IsExpiringGift():
			current.ExpiringBonus += avail
			if avail > 0 && row.ExpiresAt != nil && *row.ExpiresAt > 0 {
				if current.NextExpiresAt == 0 || *row.ExpiresAt < current.NextExpiresAt {
					current.NextExpiresAt = *row.ExpiresAt
				}
			}
		default:
			current.Bonus += avail
		}
		out[row.UserId] = current
	}
	return out, nil
}

func uniquePositiveIDs(ids []int) []int {
	seen := map[int]struct{}{}
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// FindAdtyBalanceLedgerByKeyTx aliases FindAdtyLedgerByIdemKeyTx.
func FindAdtyBalanceLedgerByKeyTx(tx *gorm.DB, key string) (*AdtyBalanceLedger, error) {
	return FindAdtyLedgerByIdemKeyTx(tx, key)
}

// RecordAdtyBalanceLedgerTx aliases InsertAdtyLedgerTx.
func RecordAdtyBalanceLedgerTx(tx *gorm.DB, entry *AdtyBalanceLedger) error {
	return InsertAdtyLedgerTx(tx, entry)
}

// loadLockedUserLogicalQuotaTx locks the user row and returns logical balance, raw quota, and pending quota.
func loadLockedUserLogicalQuotaTx(tx *gorm.DB, userID int) (logicalQuota, rawQuota, pendingQuota int64, err error) {
	var user User
	if err := lockForUpdate(tx).Select("id", "quota", "quota_pending").First(&user, userID).Error; err != nil {
		return 0, 0, 0, err
	}
	bal, err := userWalletBalance(user.Quota, user.QuotaPending)
	if err != nil {
		return 0, 0, 0, err
	}
	return int64(bal), int64(user.Quota), int64(user.QuotaPending), nil
}
