package model

import (
	"cmp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"slices"
	"sort"
	"time"
)

// adtyLegacyBatchSource 是「没有订单来源的额度」那一条批次的固定 source。
// 每个用户只有一条（唯一索引 user_id + source + kind），补额度是往上加，
// 不是新插一行——否则第二次补建就会撞唯一索引。
const adtyLegacyBatchSource = "legacy"

// ensureAdtyLegacyBatchTx 把「没有批次背书」的额度补进那条 legacy 批次。
//
// topUp 是本次要补的额度。已经存在就加在 remaining/original 上（幂等：补过之后
// 再算一次 short 会是 0）；不存在才新建。
//
// 走 SAVEPOINT：并发下两个事务可能同时判断「还没有 legacy 批次」，唯一索引会让
// 其中一个失败。冲突时重读并补额度，不算错误——否则并发的第二笔扣费会整笔失败。
func ensureAdtyLegacyBatchTx(tx *gorm.DB, userID int, topUp int64) error {
	if tx == nil || userID <= 0 || topUp <= 0 {
		return nil
	}
	apply := func(db *gorm.DB) error {
		result := db.Model(&AdtyFundBatch{}).
			Where("user_id = ? AND source = ? AND kind = ?", userID, adtyLegacyBatchSource, "principal").
			Updates(map[string]any{
				"remaining": gorm.Expr("remaining + ?", topUp),
				"original":  gorm.Expr("original + ?", topUp),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			return nil
		}
		// 补建的是「没有批次背书的额度」，站点无从证明，留 NULL 而不是拿
		// 用户当前站点顶上。
		return db.Create(&AdtyFundBatch{
			UserId: userID, Kind: "principal", Source: adtyLegacyBatchSource,
			Original: topUp, Remaining: topUp,
		}).Error
	}
	err := tx.Transaction(apply)
	if err != nil && isAdtyUniqueViolation(err) {
		// 另一个事务刚建好这一行：补同样的额度，然后照常消费。
		return tx.Transaction(apply)
	}
	return err
}

// AdtyAfterPrincipalSpentTx runs in the charge transaction after non-legacy
// principal lots are reduced. Gift consumption does not call it.
//
// operationKey 是这笔消费的业务身份：结算路径传 operation key，直接扣费
// （没有 operation 可言）传空串。实现方用它在站点钱包流水上做幂等键——
// 同一笔 operation 重放不能把站长该付的钱扣两遍。
var AdtyAfterPrincipalSpentTx func(tx *gorm.DB, userID int, operationKey string, principalQuota int64) error

// adtyNotifyPrincipalSpentTx hands a charge's non-legacy principal portion to
// the site side. Every settle exit goes through it, so one settled operation
// debits the site operating wallet exactly once.
func adtyNotifyPrincipalSpentTx(tx *gorm.DB, userID int, operationKey string, principalSpent int64) error {
	if principalSpent <= 0 || AdtyAfterPrincipalSpentTx == nil {
		return nil
	}
	return AdtyAfterPrincipalSpentTx(tx, userID, operationKey, principalSpent)
}

// AdtyBonusSpend is one source's bonus lot reduction in a usage charge.
type AdtyBonusSpend struct {
	Source            string
	Quota             int64
	OriginalOperation string
}

// AdtyAfterBonusSpentTx runs after bonus lots are consumed by real API usage
// charges so the matching site gift-guarantee is spent (gift_spend) to cover
// platform API cost.
var AdtyAfterBonusSpentTx func(tx *gorm.DB, userID int, spends []AdtyBonusSpend) error

// AdtyAfterBonusReleasedTx runs when unspent permanent bonus lots are revoked
// by official adjustments, staff balance decreases, or quiet non-usage debits,
// releasing the site gift-guarantee freeze (gift_release, delta = 0) without
// debiting the site owner's wallet balance.
var AdtyAfterBonusReleasedTx func(tx *gorm.DB, userID int, releases []AdtyBonusSpend) error

// AdtyAfterBonusRefundedTx runs inside the settlement transaction when a
// settled non-expiring bonus share is reversed (e.g. failed task refund or
// downward Realtime WSS settlement), restoring prior gift_spend on the
// originating site's Earnings/Margin wallets (R3-004).
var AdtyAfterBonusRefundedTx func(tx *gorm.DB, userID int, operationKey string, refunds []AdtyBonusSpend) error

func adtyNotifyBonusSpentTx(tx *gorm.DB, userID int, operationID string, bonusBySource map[string]int64) error {
	if len(bonusBySource) == 0 || AdtyAfterBonusSpentTx == nil {
		return nil
	}
	sources := make([]string, 0, len(bonusBySource))
	for source := range bonusBySource {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	spends := make([]AdtyBonusSpend, 0, len(sources))
	for _, source := range sources {
		if quota := bonusBySource[source]; quota > 0 {
			spends = append(spends, AdtyBonusSpend{Source: source, Quota: quota, OriginalOperation: operationID})
		}
	}
	if len(spends) == 0 {
		return nil
	}
	return AdtyAfterBonusSpentTx(tx, userID, spends)
}

func adtyNotifyBonusReleasedTx(tx *gorm.DB, userID int, bonusBySource map[string]int64) error {
	if len(bonusBySource) == 0 || AdtyAfterBonusReleasedTx == nil {
		return nil
	}
	sources := make([]string, 0, len(bonusBySource))
	for source := range bonusBySource {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	releases := make([]AdtyBonusSpend, 0, len(sources))
	for _, source := range sources {
		if quota := bonusBySource[source]; quota > 0 {
			releases = append(releases, AdtyBonusSpend{Source: source, Quota: quota})
		}
	}
	if len(releases) == 0 {
		return nil
	}
	return AdtyAfterBonusReleasedTx(tx, userID, releases)
}

func adtyNotifyBonusRefundedTx(tx *gorm.DB, userID int, operationKey string, items []AdtyBonusSpend) error {
	if len(items) == 0 || AdtyAfterBonusRefundedTx == nil {
		return nil
	}
	slices.SortFunc(items, func(a, b AdtyBonusSpend) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.OriginalOperation, b.OriginalOperation))
	})
	refunds := make([]AdtyBonusSpend, 0, len(items))
	for _, item := range items {
		if item.Quota <= 0 {
			continue
		}
		if n := len(refunds); n > 0 && refunds[n-1].Source == item.Source && refunds[n-1].OriginalOperation == item.OriginalOperation {
			refunds[n-1].Quota += item.Quota
		} else {
			refunds = append(refunds, item)
		}
	}
	if len(refunds) == 0 {
		return nil
	}
	return AdtyAfterBonusRefundedTx(tx, userID, operationKey, refunds)
}

// ConsumeAdtyFundBatchesTx spends principal lots before bonus lots.
// A user with no lots gets one legacy principal lot for the pre-charge balance,
// then this charge consumes from that lot. If lots still cannot cover the debit,
// it returns ErrAdtyFundBatchShortfall so the surrounding wallet transaction
// can roll back.
func ConsumeAdtyFundBatchesTx(tx *gorm.DB, userID int, amount, balanceBefore int64) error {
	_, err := consumeAdtyFundBatchesTx(tx, userID, amount, balanceBefore, true, "")
	return err
}

// ConsumeAdtyFundBatchesQuietTx spends lots in FIFO order so remaining tracks
// a non-charge wallet debit. It does not fire the principal-spent hook; that
// hook is for usage charges, not official adjustments or staff approvals.
// It does fire the bonus-spent hook so an approved or official reduction that
// consumes top-up bonus lots can release the corresponding site gift guarantee.
func ConsumeAdtyFundBatchesQuietTx(tx *gorm.DB, userID int, amount, balanceBefore int64) error {
	_, err := consumeAdtyFundBatchesTx(tx, userID, amount, balanceBefore, false, "")
	return err
}

// ConsumeAdtyFundBatchesInOrderTx consumes up to amount in canonical batch order
// (principal -> expiring bonus by earliest expiry -> permanent bonus) and returns
// the backed quota consumed.
func ConsumeAdtyFundBatchesInOrderTx(tx *gorm.DB, userID int, amount, balanceBefore int64) (int64, error) {
	return consumeAdtyFundBatchesTx(tx, userID, amount, balanceBefore, true, "")
}

// RestoreAdtyFundBatchesInReverseOrderTx restores up to amount back onto a user's
// consumed fund batches in reverse consumption order (permanent bonus latest-first,
// expiring bonus latest-expiry-first, principal latest-first).
func RestoreAdtyFundBatchesInReverseOrderTx(tx *gorm.DB, userID int, amount int64) (int64, error) {
	if tx == nil || userID <= 0 || amount <= 0 {
		return 0, nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, err
	}
	var rows []AdtyFundBatch
	if err := lockForUpdate(tx).
		Where("user_id = ? AND remaining < original AND status <> ?", userID, AdtyFundBatchStatusExpired).
		Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	sortAdtyFundBatches(rows)
	restored := int64(0)
	left := amount
	for i := len(rows) - 1; i >= 0 && left > 0; i-- {
		capacity := rows[i].Original - rows[i].Remaining - rows[i].ExpiredQuota
		if capacity <= 0 {
			continue
		}
		giveBack := min(capacity, left)
		res := tx.Model(&AdtyFundBatch{}).
			Where("id = ? AND remaining = ?", rows[i].Id, rows[i].Remaining).
			Updates(map[string]any{
				"remaining": gorm.Expr("remaining + ?", giveBack),
				"status":    AdtyFundBatchStatusActive,
			})
		if res.Error != nil {
			return restored, res.Error
		}
		if res.RowsAffected != 1 {
			return restored, ErrAdtyFundBatchShortfall
		}
		restored += giveBack
		left -= giveBack
	}
	return restored, nil
}

// consumeAdtyFundBatchesTx returns how much of the debit was backed by lots that
// existed before any legacy top-up, not how much was debited. The difference is
// the drift: money that sat on the account with no lot behind it. Callers that
// only need the error discard it; settlement records it as fund_batch_gap.
//
// operationKey is passed through to the principal-spent hook so a settlement
// whose operation has no shares still debits the site operating wallet exactly
// once. Direct charges have no operation identity and pass "".
// adtyEffectiveLegacyBalanceTx adjusts balanceBefore for unscoped callers whose
// balanceBefore is raw users.quota (which still includes overdue unswept expiring
// gift quota and pending owner-refund holds that have not yet decremented
// users.quota). Scoped billing callers already run ownerScopedWallet and attach
// ownerLotScopeKey/ownerWalletPreAdjustedKey, so they are never double-subtracted (R14-024).
func adtyEffectiveLegacyBalanceTx(tx *gorm.DB, userID int, balanceBefore int64, rows []AdtyFundBatch, heldByBatch map[int64]int64, nowUnix int64) (int64, error) {
	if balanceBefore <= 0 || tx == nil {
		return max(0, balanceBefore), nil
	}
	if tx.Statement != nil && tx.Statement.Context != nil {
		if _, hasScope := tx.Statement.Context.Value(ownerLotScopeKey{}).(int); hasScope {
			return balanceBefore, nil
		}
		if preAdjusted, _ := tx.Statement.Context.Value(ownerWalletPreAdjustedKey{}).(bool); preAdjusted {
			return balanceBefore, nil
		}
	}
	var overdueUnheld int64
	for i := range rows {
		if rows[i].Status == AdtyFundBatchStatusExpired || rows[i].Remaining <= 0 {
			continue
		}
		if isAdtyFundBatchExpiredAt(&rows[i], nowUnix) {
			if unheld := rows[i].Remaining - heldByBatch[rows[i].Id]; unheld > 0 {
				overdueUnheld += unheld
			}
		}
	}
	return max(0, balanceBefore-overdueUnheld), nil
}

func consumeAdtyFundBatchesTx(tx *gorm.DB, userID int, amount, balanceBefore int64, notifyPrincipalSpent bool, operationKey string) (int64, error) {
	if tx == nil || userID <= 0 || amount <= 0 {
		return 0, nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, err
	}
	var rows []AdtyFundBatch
	if err := eligibleFundLots(tx, userID).Find(&rows).Error; err != nil {
		return 0, err
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return 0, err
	}
	nowUnix := time.Now().Unix()
	// 批次总量与「这次业务之前」的余额之间的差，是**没有批次背书的额度**：
	// 升级前的余额从来没有对应的行，退款（IncreaseUserQuota）也不会补行。
	// 这部分要落到那条唯一的 legacy 批次上，否则扣费一定失败。
	// R13-014 / R14-024: 必须排除已过期未清零的到期赠金以及已被并发请求在途占用的额度；
	// 对未走 ownerScopedWallet 的非作用域调用方，也必须从 effectiveBalanceBefore 中扣除
	// 未清零过期赠金与 owner-refund 冻结，防止把过期赠金或退款占用铸造成永久 legacy 本金。
	var lotTotal int64
	// realRemaining 记下**补建之前**每个批次真正有多少可扣额度。补建之后 remaining
	// 里有一部分是刚凭空写进去的，不能算进「批次背书了多少」。
	realRemaining := make(map[int64]int64, len(rows))
	for i := range rows {
		if rows[i].Status == AdtyFundBatchStatusExpired || isAdtyFundBatchExpiredAt(&rows[i], nowUnix) {
			continue
		}
		avail := rows[i].Remaining - heldByBatch[rows[i].Id]
		if avail <= 0 {
			continue
		}
		lotTotal += avail
		realRemaining[rows[i].Id] = avail
	}
	effectiveBalanceBefore, err := adtyEffectiveLegacyBalanceTx(tx, userID, balanceBefore, rows, heldByBatch, nowUnix)
	if err != nil {
		return 0, err
	}
	if short := effectiveBalanceBefore - lotTotal; short > 0 {
		// 补建是必须的：存量用户升级前的额度从来没有对应行，退款
		// （IncreaseUserQuota）也不会补行，不补建就一笔都扣不出去。
		//
		// 但**补建不等于「这批钱有批次背书」**。补出去的那部分正是账本漂移，
		// 必须由调用方作为 fund_batch_gap 记下来——否则「批次永远等于余额」，
		// 对账永远读到 0，这一列等于没加。所以返回值报的是补建前的真实覆盖，
		// 不是实际扣掉的额度。
		if err := ensureAdtyLegacyBatchTx(tx, userID, short); err != nil {
			return 0, err
		}
	}
	// 只消费还有剩余的批次；上面补过之后重新读，避免拿旧快照算。
	if err := eligibleFundLots(tx, userID).Where("remaining > 0").Find(&rows).Error; err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, adtyFundBatchShortfallError(amount)
	}
	sortAdtyFundBatches(rows)
	principalTaken := int64(0)
	var principalDeltas []AdtyPrincipalBatchDelta
	taken := int64(0)
	backed := int64(0)
	bonusBySource := map[string]int64{}
	for i := range rows {
		if amount == 0 {
			break
		}
		if rows[i].Status == AdtyFundBatchStatusExpired || isAdtyFundBatchExpiredAt(&rows[i], nowUnix) {
			continue
		}
		avail := rows[i].Remaining - heldByBatch[rows[i].Id]
		if avail <= 0 {
			continue
		}
		take := avail
		if take > amount {
			take = amount
		}
		// 本次从这一行扣走的额度里，有多少是补建之前就真在那儿的。
		// 逐行取 min 而不是「taken - short」：扣费是从真实批次先扣的，
		// 当本次扣费小于缺口时（比如余额 50、批次 20、只扣 10），
		// taken - short 会算成 -20，把一次完全有背书的扣费报成漂移。
		if real := realRemaining[rows[i].Id]; real > 0 {
			backed += take
			if take > real {
				backed -= take - real
			}
		}
		// 扣减交给 deductAdtyFundBatchTx 的同一套三件套（WHERE remaining >= ? +
		// gorm.Expr("remaining - ?") + RowsAffected 校验）：WHERE 挡「余额不足」，
		// Expr 挡「丢更新」——不把内存里读到的绝对值写回去。这里不再依赖
		// 「调用方已锁 users 行」这个未声明的约定，那只是当前的巧合，不是保证。
		if err := deductAdtyFundBatchTx(tx, rows[i].Id, take); err != nil {
			return backed, err
		}
		if rows[i].Kind == AdtyFundBatchKindPrincipal && rows[i].Source != adtyLegacyBatchSource {
			principalTaken += take
			siteID, err := adtyResolveFundBatchSiteIDTx(tx, &rows[i])
			if err != nil {
				return backed, err
			}
			principalDeltas = append(principalDeltas, AdtyPrincipalBatchDelta{
				BatchId: rows[i].Id, SiteId: siteID, Source: rows[i].Source, Quota: take,
			})
		}
		if !rows[i].IsExpiringGift() && rows[i].Kind == AdtyFundBatchKindBonus && rows[i].Source != "" && take > 0 {
			bonusBySource[rows[i].Source] += take
		}
		amount -= take
		taken += take
	}
	if amount > 0 {
		return backed, adtyFundBatchShortfallError(amount)
	}
	// R4-005: Invoke bonus hooks (earnings -> margin) BEFORE principal hooks
	// (operating) to preserve canonical adty_accounts (domain='site_owner') lock ordering.
	// Usage charges (notifyPrincipalSpent == true) realize gift_spend; quiet
	// non-usage reductions release the unspent guarantee freeze (gift_release).
	if notifyPrincipalSpent {
		if err := adtyNotifyBonusSpentTx(tx, userID, operationKey, bonusBySource); err != nil {
			return backed, err
		}
	} else {
		if err := adtyNotifyBonusReleasedTx(tx, userID, bonusBySource); err != nil {
			return backed, err
		}
	}
	if notifyPrincipalSpent && principalTaken > 0 {
		if err := adtyNotifyPrincipalSpentTx(tx, userID, operationKey, principalTaken); err != nil {
			return backed, err
		}
		if err := adtyNotifyPrincipalDeltaTx(tx, userID, operationKey, principalDeltas); err != nil {
			return backed, err
		}
	}
	_ = taken
	return backed, nil
}

// AdtyAfterPrincipalReducedTx debits the subsite operating wallet when a
// subsite customer's principal batch is reduced by a financial adjustment or
// staff balance decrease (R1-007 / A.11 / DEC-004 / R10-P2-04).
var AdtyAfterPrincipalReducedTx func(tx *gorm.DB, siteID, userID int, quota int64, refType, refID, idemKey string) error

// ReduceAdtyAdjustmentBatchTx debits only the approved, named lot. The enclosing
// wallet transaction rolls back if this lot cannot cover the complete reduction.
func ReduceAdtyAdjustmentBatchTx(tx *gorm.DB, userID, siteID int, source, kind string, amount int64) error {
	if amount <= 0 || source == "" || (kind != AdtyFundBatchKindPrincipal && kind != AdtyFundBatchKindBonus && kind != AdtyFundBatchKindExpiringBonus) {
		return common.NewMessage("A specific available fund batch is required")
	}
	var batch AdtyFundBatch
	q := lockForUpdate(tx).Where("user_id = ? AND source = ?", userID, source)
	if siteID == 0 {
		q = q.Where("(site_id = 0 OR site_id IS NULL)")
	} else {
		q = q.Where("site_id = ?", siteID)
	}
	switch kind {
	case AdtyFundBatchKindExpiringBonus:
		// Expiring gifts are created with kind='bonus' and gift_category='expiring_bonus' (R1-029).
		q = q.Where("((kind = ? AND gift_category = ?) OR kind = ?)", AdtyFundBatchKindBonus, AdtyGiftCategoryExpiring, AdtyFundBatchKindExpiringBonus)
	case AdtyFundBatchKindBonus:
		q = q.Where("kind = ? AND (gift_category IS NULL OR gift_category <> ?)", AdtyFundBatchKindBonus, AdtyGiftCategoryExpiring)
	default:
		q = q.Where("kind = ?", kind)
	}
	if err := q.First(&batch).Error; err != nil {
		return err
	}
	nowUnix := common.GetTimestamp()
	if batch.Status == AdtyFundBatchStatusExpired || batch.ExpiredAt > 0 ||
		(batch.ExpiresAt != nil && *batch.ExpiresAt > 0 && nowUnix >= *batch.ExpiresAt) {
		return ErrAdtyFundBatchShortfall
	}
	held, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return err
	}
	if batch.Remaining-held[batch.Id] < amount {
		return ErrAdtyFundBatchShortfall
	}
	if err := deductAdtyFundBatchTx(tx, batch.Id, amount); err != nil {
		return err
	}
	if batch.Kind == AdtyFundBatchKindBonus && !batch.IsExpiringGift() {
		return adtyNotifyBonusReleasedTx(tx, userID, map[string]int64{source: amount})
	}
	return nil
}

// ReclaimAdtyFundBatchesBySourceTx reduces remaining on the lots of one credit
// source. Principal and bonus are reduced independently and capped at each
// kind's remaining. It does not invent lots when none were recorded.
func ReclaimAdtyFundBatchesBySourceTx(tx *gorm.DB, userID int, source string, principal, bonus int64) (int64, error) {
	if tx == nil || userID <= 0 || source == "" || (principal <= 0 && bonus <= 0) {
		return 0, nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, err
	}
	var rows []AdtyFundBatch
	if err := tx.Where("user_id = ? AND source = ? AND remaining > 0", userID, source).Find(&rows).Error; err != nil {
		return 0, err
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return 0, err
	}
	taken := int64(0)
	for i := range rows {
		var want *int64
		switch rows[i].Kind {
		case AdtyFundBatchKindPrincipal:
			want = &principal
		case AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus:
			want = &bonus
		default:
			continue
		}
		if *want <= 0 {
			continue
		}
		// Never seize balance currently held by in-flight billing allocations (ISS-R1-0012).
		take := rows[i].Remaining - heldByBatch[rows[i].Id]
		if take <= 0 {
			continue
		}
		if take > *want {
			take = *want
		}
		// 同上：条件更新 + 原子减法 + RowsAffected 校验，缺一件就分别是
		// 「扣成负数」或「并发覆盖掉别人已提交的扣减」。
		if err := deductAdtyFundBatchTx(tx, rows[i].Id, take); err != nil {
			return taken, err
		}
		*want -= take
		taken += take
	}
	return taken, nil
}

type AdtyExternalReversalBatchShare struct {
	BatchID              int64
	Kind                 string
	SiteID               int
	Taken                int64
	Held                 int64
	Expired              int64
	PermanentBonusRevoke bool
}

// ReclaimAdtyExternalReversalLotsTx removes only free quota from the original
// payment's source batches and returns the exact sites whose principal backing
// must be reduced in this transaction. Release the returned permanent bonus
// guarantee shares after applying the original revenue reversals.
func ReclaimAdtyExternalReversalLotsTx(tx *gorm.DB, userID int, source string, principal, bonus int64) ([]AdtyExternalReversalBatchShare, error) {
	if tx == nil || userID <= 0 || strings.TrimSpace(source) == "" || principal < 0 || bonus < 0 {
		return nil, ErrAdtyExternalReversalInvalid
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return nil, err
	}
	var rows []AdtyFundBatch
	if err := AdtyLockForUpdate(tx).
		Where("owner_type = ? AND owner_id = ? AND user_id = ? AND source = ? AND kind IN ? AND remaining > 0",
			AdtyBalanceOwnerUser, int64(userID), userID, source,
			[]string{AdtyFundBatchKindPrincipal, AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus}).
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return nil, err
	}
	shares := make([]AdtyExternalReversalBatchShare, 0, len(rows))
	nowUnix := common.GetTimestamp()
	for i := range rows {
		batch := &rows[i]
		if isAdtyFundBatchExpiredAt(batch, nowUnix) {
			continue
		}
		want := &principal
		if batch.Kind != AdtyFundBatchKindPrincipal {
			want = &bonus
		}
		free := batch.Remaining - heldByBatch[batch.Id]
		if free < 0 {
			return nil, ErrBillingOperationConflict
		}
		take := min(*want, free)
		if take <= 0 {
			continue
		}
		if err := deductAdtyFundBatchTx(tx, batch.Id, take); err != nil {
			return nil, err
		}
		siteID, err := adtyResolveFundBatchSiteIDTx(tx, batch)
		if err != nil {
			return nil, err
		}
		shares = append(shares, AdtyExternalReversalBatchShare{BatchID: batch.Id, Kind: batch.Kind, SiteID: siteID,
			Taken: take, Held: heldByBatch[batch.Id], Expired: batch.ExpiredQuota,
			PermanentBonusRevoke: batch.Kind == AdtyFundBatchKindBonus && !batch.IsExpiringGift()})
		*want -= take
	}
	return shares, nil
}
