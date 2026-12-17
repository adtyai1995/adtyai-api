package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ErrAdtyFundAllocationMissing is returned when a settlement or release cannot
// find the pre-charge share it is supposed to act on.
var ErrAdtyFundAllocationMissing = errors.New("adty fund allocation is missing")

// ErrAdtyFundAllocationTableMissing 表示这次部署的前置结构没建：分摊表本身不存在。
//
// 它和 `ErrAdtyFundAllocationMissing` 不是一回事：后者是「表在，但这一笔找不到分摊」，
// 是数据问题；这一条是「表根本不在」，是部署不完整（A.12.1 的必备结构没迁移）。
// 两者要分开，因为后果完全不同——缺表的库里**每一笔**退款都没有分摊可释放，
// 整段部署窗口都不可对账，那必须在启动时被点名，而不是逐笔在日志里发现。
var ErrAdtyFundAllocationTableMissing = errors.New("adty_fund_allocations table is missing")

// AdtyFundAllocationTableReady 报告退款释放所依赖的分摊表在不在。
//
// 判据只有「表在不在」一件事：不猜迁移版本、不看列、不看有没有数据——那些宽判据
// 会在正常的库上误报（`ISS-R4-0062` 的启动告警就是这么变成噪声的）。缺表这件事
// 本身已经足够精确：退款路径遇到缺表只能放行，所以它不会自己冒出来。
func AdtyFundAllocationTableReady(db *gorm.DB) error {
	if db == nil {
		// 没有库连接时退款根本不会发生，这里不制造假警。
		return nil
	}
	hasTable, err := AdtyTableExists(db, &AdtyFundAllocation{})
	if err != nil {
		return err
	}
	if !hasTable {
		return ErrAdtyFundAllocationTableMissing
	}
	return nil
}

// AdtyFundAllocation is the per-request share of one fund batch. A.12.1 requires
// every batch to keep its 冻结/预扣 relation, and A.12.2.6 requires cancellations,
// pre-charge releases and refunds to return funds "按原分摊" instead of a
// merged balance. One batch can back many requests, so the operation identity is
// part of the key: without it a release cannot tell which share to give back.
//
// Capacity authority stays with adty_fund_batches.remaining: this step only
// records which batch each pre-charge draws from, following the A.12.2 order
// (principal first, then bonus, FIFO inside each kind). Settlement is what turns
// a share into real consumption, and that step is what starts subtracting from
// remaining. Because of that, shares are never subtracted from capacity here —
// doing so before settlement exists would make outstanding shares eat a user's
// usable quota forever.
type AdtyFundAllocation struct {
	Id          int64  `json:"id" gorm:"primaryKey"`
	OwnerType   string `json:"-" gorm:"type:varchar(16);not null;default:'user';uniqueIndex:ux_adty_fund_allocation_share,priority:1"`
	OwnerId     int64  `json:"-" gorm:"not null;default:0;index:idx_adty_fund_alloc_owner_root,priority:1"`
	UserId      int    `json:"user_id" gorm:"index;not null"`
	BatchId     int64  `json:"batch_id" gorm:"not null;uniqueIndex:ux_adty_fund_allocation_share,priority:2"`
	OperationId string `json:"operation_id" gorm:"type:varchar(191);not null;uniqueIndex:ux_adty_fund_allocation_share,priority:3;index"`
	Seq         int    `json:"seq" gorm:"not null;uniqueIndex:ux_adty_fund_allocation_share,priority:4"`
	RootKey     string `json:"-" gorm:"type:varchar(191);index:idx_adty_fund_alloc_owner_root,priority:2"`
	Kind        string `json:"kind" gorm:"type:varchar(16)"` // mirrors the batch kind at allocation time
	Source      string `json:"source" gorm:"type:varchar(64)"`
	Held        int64  `json:"held" gorm:"not null;default:0"`    // pre-charged, not yet settled (or team quota)
	Settled     int64  `json:"settled" gorm:"not null;default:0"` // turned into real consumption (or team returned)
	Reserved    bool   `json:"-" gorm:"not null;default:false"`
	// External attribution changes only revenue accounting. A later actual
	// refund still restores the full wallet amount, matching this same share.
	ExternalAttributedQuota    int64 `json:"-" gorm:"not null;default:0"`
	ExternalRefundOverlapQuota int64 `json:"-" gorm:"not null;default:0"`
	CreatedAt                  int64 `json:"created_at" gorm:"autoCreateTime;index"`
	UpdatedAt                  int64 `json:"updated_at" gorm:"autoUpdateTime"`
}

func (AdtyFundAllocation) TableName() string { return "adty_fund_allocations" }

func (a *AdtyFundAllocation) BeforeCreate(*gorm.DB) error {
	if a.OwnerType == "" {
		a.OwnerType = AdtyBalanceOwnerUser
	}
	if a.OwnerType == AdtyBalanceOwnerUser && a.OwnerId == 0 && a.UserId > 0 {
		a.OwnerId = int64(a.UserId)
	}
	return nil
}

func isAdtyBonusBatchKind(kind string) bool {
	return kind == AdtyFundBatchKindBonus || kind == AdtyFundBatchKindExpiringBonus
}

// AllocateAdtyFundAllocationsTx records the pre-charge shares for one operation.
// amount is the cumulative quota this operation should have reserved: a repeated
// call only records the difference, so the top-up path can call it again with a
// larger target without double-claiming a batch.
//
// It spends principal before bonus and follows the A.12.2 FIFO order, so a later
// settlement can turn exactly these shares into real consumption and a release
// can hand them back without guessing.
//
// A user without lots gets no shares: those accounts still settle through the
// legacy path in ConsumeAdtyFundBatchesTx, which invents a lot on first spend.
// balanceBefore 是「这次业务开始消耗之前」的钱包余额。它用来判断账面缺多少额度：
// 预扣阶段补建 legacy 批次，才不会让每一笔「老用户 + 没有批次」的预扣都打一条
// ERROR（结算时本来就会补、会扣，那条 ERROR 是误报）。
func AllocateAdtyFundAllocationsTx(tx *gorm.DB, userID int, operationID string, amount, balanceBefore int64) error {
	return allocateAdtyFundAllocationsTx(tx, userID, operationID, amount, balanceBefore, true)
}

// allocateAdtyFundAllocationsTx 是 AllocateAdtyFundAllocationsTx 的实现。
//
// allowLegacyTopUp 区分两个调用面上「同一件事」的两种含义：
//   - 预扣（true）：批次不够时补建 legacy 批次，让老用户能继续消费，
//     否则每一笔「有余额没批次」的预扣都会打一条 ERROR；
//   - 结算（false）：**不许凭空造额度**。结算时批次不够就是账面漂移，
//     它必须被 `fund_batch_gap` 记录下来，而不是被补建成「账正好平」。
//
// 如果结算也允许补建，「余额 50M、批次只 20M」的漂移会被一次结算直接抹平
// （补建 50M 覆盖全额），`fund_batch_gap` 从此恒为 0——那正是 `6b66c7b`
// 那条窄边界要守住的东西。
func allocateAdtyFundAllocationsTx(tx *gorm.DB, userID int, operationID string, amount, balanceBefore int64, allowLegacyTopUp bool) error {
	if tx == nil || userID <= 0 || operationID == "" || amount <= 0 {
		return nil
	}
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return err
	}
	// 同一 operation 可能多次预扣（发送前补扣、阶梯价上调）。amount 是累计应预扣
	// 总额，这里只补差额，重复调用不会重复登记。
	var taken struct {
		Held int64
	}
	if err := tx.Model(&AdtyFundAllocation{}).
		Select("coalesce(sum(held),0) as held").
		Where("operation_id = ? AND user_id = ?", operationID, userID).
		Scan(&taken).Error; err != nil {
		return err
	}
	// **只减 `held`，不要再减 `settled`。**
	//
	// `held` 是这条 operation 累计登记的额度；`settled` 是其中已经转成实扣的
	// **子集**——结算时 `held` 会收窄到与 `settled` 相等（`:389-393`），而
	// 占用统计用的是 `held - settled`（`:258`、`:286`）。所以 `sum(held)` 已经
	// 包含 settled，再减一遍等于把同一笔算两次：差额恒为负 → 下面 `return nil`
	// → **同一 operation 的第二次预扣永远不登记分摊**。
	//
	// `63e169d` 引入的。它要的是「按差额补记」（`ISS-R4-0033`），而这一行让补记
	// 只对首次预扣有效。
	amount -= taken.Held
	if amount <= 0 {
		return nil
	}
	var batches []AdtyFundBatch
	if err := eligibleFundLots(tx, userID).Find(&batches).Error; err != nil {
		return err
	}
	if len(batches) == 0 {
		if site, _ := tx.Statement.Context.Value(ownerLotScopeKey{}).(int); site > 0 {
			return ErrBillingWalletInsufficient
		}
		// 一条批次都没有的账户（升级前就有额度、退款也不补行）在预扣阶段不登记。
		// **不要为了「顺手」在这里补建或登记**：那要等退款路径先能释放占用，
		// 否则会把这些账户也拖进「退款后占用残留」的池子里。他们现在由结算路径的
		// 补建兜住，是能正常消费的。
		return nil
	}
	// 同一批次上别人还占着的额度必须先扣掉，否则两个并发预扣会把同一笔
	// remaining 各登记一次；结算时条件更新只允许一个成功，另一个整事务回滚，
	// 那个请求已经调过上游、却再也结不了账。
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return err
	}
	var maxSeq struct{ Seq int }
	if err := tx.Model(&AdtyFundAllocation{}).
		Select("coalesce(max(seq),0) as seq").
		Where("operation_id = ? AND user_id = ?", operationID, userID).
		Scan(&maxSeq).Error; err != nil {
		return err
	}
	pickAdtyFundBatchOrder(batches)
	remaining := amount
	seq := maxSeq.Seq
	for _, batch := range batches {
		if remaining <= 0 {
			break
		}
		// Principal lots are spent before bonus lots (A.12.2 step 1 and 4).
		if batch.Kind != "principal" {
			continue
		}
		available := batch.Remaining - heldByBatch[batch.Id]
		if available <= 0 {
			continue
		}
		take := min(available, remaining)
		seq++
		if err := tx.Create(&AdtyFundAllocation{
			UserId:      userID,
			BatchId:     batch.Id,
			OperationId: operationID,
			Seq:         seq,
			Kind:        batch.Kind,
			Source:      batch.Source,
			Held:        take,
		}).Error; err != nil {
			if isAdtyUniqueViolation(err) {
				return ErrAdtyFundAllocationMissing
			}
			return err
		}
		remaining -= take
	}
	nowUnix := time.Now().Unix()
	for _, batch := range batches {
		if remaining <= 0 {
			break
		}
		if !isAdtyBonusBatchKind(batch.Kind) {
			continue
		}
		if batch.Status == AdtyFundBatchStatusExpired {
			continue
		}
		if isAdtyFundBatchExpiredAt(&batch, nowUnix) {
			continue
		}
		available := batch.Remaining - heldByBatch[batch.Id]
		if available <= 0 {
			continue
		}
		take := min(available, remaining)
		seq++
		if err := tx.Create(&AdtyFundAllocation{
			UserId:      userID,
			BatchId:     batch.Id,
			OperationId: operationID,
			Seq:         seq,
			Kind:        batch.Kind,
			Source:      batch.Source,
			Held:        take,
		}).Error; err != nil {
			if isAdtyUniqueViolation(err) {
				return ErrAdtyFundAllocationMissing
			}
			return err
		}
		remaining -= take
	}
	if site, _ := tx.Statement.Context.Value(ownerLotScopeKey{}).(int); site > 0 && remaining > 0 {
		return ErrBillingWalletInsufficient
	}
	if allowLegacyTopUp && remaining > 0 && balanceBefore > 0 {
		// 批次不足以背书这次预扣。存量用户可能有一部分额度从来没有对应批次
		// （升级前就在账上，退款也不会补行），所以先把缺的那块补进唯一的
		// legacy 批次，再按新批次登记一次分摊。
		//
		// 为什么在预扣就补、而不是留到结算：留到结算也能算对，但每次「花完 →
		// 退款 → 再消费」都会在预扣阶段打一条 ERROR。生产上那条会被当成资金
		// 异常去查，而真正的缺口反而叫不出声。
		var lotTotal int64
		for i := range batches {
			if batches[i].Status == AdtyFundBatchStatusExpired {
				continue
			}
			if isAdtyFundBatchExpiredAt(&batches[i], nowUnix) {
				continue
			}
			lotTotal += batches[i].Remaining
		}
		// **只在批次总额为 0 时补**，而不是「只要有差额就补」。
		//
		// 这个边界是整个 drift 机制的前提：如果每次预扣都把 remaining 补齐到
		// 余额，批次表就永远等于余额，`fund_batch_gap` 永远是 0，对账失去意义。
		// 「有批次但少于余额」正是账本漂移的形状，它应当被**记录**，不是被悄悄修好。
		//
		// 覆盖：
		//   1. 唯一那条 legacy 批次已经被花光（退款回额度不会补批次）。
		// 不覆盖：
		//   2. 从来没有批次的老用户 —— 他们在上面的 `len(batches) == 0` 就返回了，
		//      走不到这里；那类账户靠**结算路径**的补建兜住，不是靠这一处。
		//
		// 这么写是因为原来那句「覆盖两种正当情形」把边界说大了一圈，而它正是
		// 讨论 drift 的前提。
		effectiveBalanceBefore, err := adtyEffectiveLegacyBalanceTx(tx, userID, balanceBefore, batches, heldByBatch, nowUnix)
		if err != nil {
			return err
		}
		if lotTotal == 0 && effectiveBalanceBefore > 0 {
			if err := ensureAdtyLegacyBatchTx(tx, userID, effectiveBalanceBefore); err != nil {
				return err
			}
			var fresh []AdtyFundBatch
			if err := eligibleFundLots(tx, userID).Where("remaining > 0").Find(&fresh).Error; err != nil {
				return err
			}
			pickAdtyFundBatchOrder(fresh)
			var maxSeq struct{ Seq int }
			if err := tx.Model(&AdtyFundAllocation{}).
				Select("coalesce(max(seq),0) as seq").
				Where("operation_id = ? AND user_id = ?", operationID, userID).
				Scan(&maxSeq).Error; err != nil {
				return err
			}
			seq := maxSeq.Seq
			for _, batch := range fresh {
				if remaining <= 0 {
					break
				}
				if batch.Kind != "principal" {
					continue
				}
				take := min(batch.Remaining, remaining)
				if take <= 0 {
					continue
				}
				seq++
				if err := tx.Create(&AdtyFundAllocation{
					UserId: userID, BatchId: batch.Id, OperationId: operationID, Seq: seq,
					Kind: batch.Kind, Source: batch.Source, Held: take,
				}).Error; err != nil {
					if isAdtyUniqueViolation(err) {
						return ErrAdtyFundAllocationMissing
					}
					return err
				}
				remaining -= take
			}
		}
	}
	if remaining > 0 {
		// 仍然不够：这里的余额确实没有可依据的来源（例如 balanceBefore 也为 0）。
		// 不拒绝预扣——users.quota 才是准入权威——但要留一条可查的痕迹。
		common.SysError(common.LogText("adty fund allocation short by %d quota for user=%d operation=%s: batches cannot back the whole reservation", remaining, userID, operationID))
	}
	return nil
}

// SumAdtyFundAllocationHeld returns the quota a user still has held in
// pre-charge shares, split by batch kind. It exists for the reconciliation check
// that compares share totals against the live balance.
func SumAdtyFundAllocationHeld(userID int) (principal, bonus int64, err error) {
	if DB == nil || userID <= 0 {
		return 0, 0, nil
	}
	if err := adtyRequireFundBatchTable(DB); err != nil {
		return 0, 0, err
	}
	var rows []struct {
		Kind string
		Held int64
	}
	if err := DB.Model(&AdtyFundAllocation{}).
		Select("kind, coalesce(sum(held - settled),0) as held").
		Where("user_id = ? AND held > settled", userID).
		Group("kind").
		Scan(&rows).Error; err != nil {
		return 0, 0, err
	}
	for _, row := range rows {
		if row.Kind == "principal" {
			principal = row.Held
		} else if isAdtyBonusBatchKind(row.Kind) {
			bonus += row.Held
		}
	}
	return principal, bonus, nil
}

// outstandingAdtyFundAllocationByBatchTx 汇总每个批次上仍被占用（已登记未结算）的额度。
// 预扣时要从批次的可用量里扣掉它，否则同一笔 remaining 会被两个并发预扣各登记一次。
func outstandingAdtyFundAllocationByBatchTx(tx *gorm.DB, userID int) (map[int64]int64, error) {
	out := map[int64]int64{}
	if tx == nil || userID <= 0 {
		return out, nil
	}
	hasTable, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return nil, err
	}
	if !hasTable {
		return out, nil
	}
	var rows []struct {
		BatchId int64
		Held    int64
	}
	if err := tx.Model(&AdtyFundAllocation{}).
		Select("batch_id, coalesce(sum(held - settled),0) as held").
		Where("user_id = ? AND held > settled", userID).
		Group("batch_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.BatchId] = row.Held
	}
	return out, nil
}

// pickAdtyFundBatchOrder shares the canonical principal / expiring / permanent order.
func pickAdtyFundBatchOrder(rows []AdtyFundBatch) {
	sortAdtyFundBatches(rows)
}

// SettleAdtyFundAllocationsTx 把一次结算落到批次与分摊上。
//
// applied 是这次业务最终真正消耗的额度（= 预扣 base + 补扣 charged，全额退款时为 0）。
// 返回值 backed 是**批次真正支撑得起的那部分**；applied-backed 就是这笔业务的账本缺口，
// 调用方把它落进 billing_operations.fund_batch_gap 供按用户聚合对账。
//
// 规则：
//   - 已登记的分摊按 seq 顺序把 held 转成 settled，对应金额从批次 remaining 扣掉；
//   - applied 小于已登记额度时，剩下的部分只是释放（批次没被扣过，不需要回补）；
//   - applied 大于已登记额度时（升级前的旧 operation、或补扣没登记成功），
//     差额按 FIFO 现场补记一条已结算分摊再扣，保证 remaining 与 quota 同步。
//
// 扣批次用条件更新 + RowsAffected 校验：并发下扣不够就整事务回滚，
// 不做静默重试——那会把「这次没扣成」伪装成「扣到别的地方去了」。
func SettleAdtyFundAllocationsTx(tx *gorm.DB, userID int, operationID string, applied int64, balanceBefore int64) (int64, error) {
	if tx == nil || userID <= 0 {
		return 0, nil
	}
	if applied < 0 {
		return 0, ErrAdtyFundAllocationMissing
	}
	var shares []AdtyFundAllocation
	if operationID != "" {
		if err := lockForUpdate(tx).
			Where("user_id = ? AND operation_id = ?", userID, operationID).
			Order("seq ASC").Find(&shares).Error; err != nil {
			return 0, err
		}
	}
	if len(shares) == 0 {
		// 没有分摊：升级前的 operation 与 legacy 直接扣费仍然走原路径，
		// 保留「首次消费时为旧余额补建 legacy 批次」的行为。
		//
		// 但这条路径**必须报出真实的 backed**，不能直接 return applied。
		// 直接 return applied 会让 `fund_batch_gap` 恒等于 0，而这里恰恰是
		// 最需要观测漂移的一类账户（没有分摊的 legacy 用户）——那一列的全部
		// 意义就被这条 return 抵消掉了。
		if applied == 0 {
			return 0, nil
		}
		backed, err := consumeAdtyFundBatchesTx(tx, userID, applied, balanceBefore, true, operationID)
		if err != nil {
			return 0, err
		}
		return backed, nil
	}

	// principalSpent 累计这次结算真正从**非 legacy 本金批次**里扣掉的额度。
	// 它就是站长该付给平台的那部分成本：结算结束后一次性交给
	// AdtyAfterPrincipalSpentTx 去扣站点运营钱包。
	//
	// 为什么不在 deductAdtyFundBatchTx 里触发：那个函数是「减一个批次」的
	// 通用动作，退款侧的调用点也用它；放在那里会让退款再扣一次运营钱包。
	// 这里只有「消费」语义（applied > 0 的分摊转实扣），退款走的是 take<=0
	// 的释放分支，一分都不会计进 principalSpent。
	principalSpent := int64(0)
	var principalDeltas []AdtyPrincipalBatchDelta
	bonusBySource := map[string]int64{}
	left := applied
	for i := range shares {
		held := shares[i].Held - shares[i].Settled
		if held <= 0 {
			continue
		}
		take := min(held, left)
		if take <= 0 {
			// 本次没用到这部分：只释放未结算占有，保留已结算部分维持 held >= settled 不变量（R1-031）。
			if err := tx.Model(&AdtyFundAllocation{}).
				Where("id = ? AND held = ?", shares[i].Id, shares[i].Held).
				Updates(map[string]any{"held": shares[i].Settled}).Error; err != nil {
				return 0, err
			}
			continue
		}
		if err := deductAdtyFundBatchTx(tx, shares[i].BatchId, take); err != nil {
			return 0, err
		}
		if shares[i].Kind == "principal" && shares[i].Source != "legacy" {
			principalSpent += take
			var batch AdtyFundBatch
			if err := tx.Select("id", "site_id", "source").Where("id = ?", shares[i].BatchId).Limit(1).Find(&batch).Error; err != nil {
				return 0, err
			}
			if batch.Id > 0 {
				siteID, err := adtyResolveFundBatchSiteIDTx(tx, &batch)
				if err != nil {
					return 0, err
				}
				principalDeltas = append(principalDeltas, AdtyPrincipalBatchDelta{
					BatchId: batch.Id, SiteId: siteID, Source: batch.Source, Quota: take,
				})
			}
		}
		if isAdtyBonusBatchKind(shares[i].Kind) && shares[i].Source != "" {
			var batch AdtyFundBatch
			if err := tx.First(&batch, shares[i].BatchId).Error; err != nil {
				return 0, err
			}
			if !batch.IsExpiringGift() {
				bonusBySource[shares[i].Source] += take
			}
		}
		// 只消费了一部分时，把这份分摊收窄到累计已结算额度，held 与 settled 相等（R1-031），
		// 未用到的部分随之释放（批次没有扣过它，不需要回补）。
		newSettled := shares[i].Settled + take
		if err := tx.Model(&AdtyFundAllocation{}).
			Where("id = ? AND held = ?", shares[i].Id, shares[i].Held).
			Updates(map[string]any{"held": newSettled, "settled": newSettled}).Error; err != nil {
			return 0, err
		}
		left -= take
	}
	if left <= 0 {
		// Lock order (R2-022 / R3-004): earnings/margin gift_spend before operating principal.
		if err := adtyNotifyBonusSpentTx(tx, userID, operationID, bonusBySource); err != nil {
			return 0, err
		}
		if err := adtyNotifyPrincipalSpentTx(tx, userID, operationID, principalSpent); err != nil {
			return 0, err
		}
		if err := adtyNotifyPrincipalDeltaTx(tx, userID, operationID, principalDeltas); err != nil {
			return 0, err
		}
		return applied, nil
	}
	// 已登记额度不够覆盖实际消耗：补记一条已结算分摊，再按 FIFO 扣批次。
	//
	// **结算路径不许补建 legacy 批次**（allowLegacyTopUp=false）：这里差额的
	// 含义是「账面本来就没这么多背书」，它要落进 fund_batch_gap，不能被一次
	// 补建抹成「账正好平」。补建只属于预扣——那是为了让老用户**能消费**。
	if err := allocateAdtyFundAllocationsTx(tx, userID, operationID, applied, balanceBefore, false); err != nil {
		return 0, err
	}
	if err := tx.Where("user_id = ? AND operation_id = ? AND settled = 0", userID, operationID).
		Order("seq ASC").Find(&shares).Error; err != nil {
		return 0, err
	}
	for i := range shares {
		if left <= 0 {
			break
		}
		held := shares[i].Held - shares[i].Settled
		if held <= 0 {
			continue
		}
		take := min(held, left)
		if err := deductAdtyFundBatchTx(tx, shares[i].BatchId, take); err != nil {
			return 0, err
		}
		if shares[i].Kind == "principal" && shares[i].Source != "legacy" {
			principalSpent += take
			var batch AdtyFundBatch
			if err := tx.Select("id", "site_id", "source").Where("id = ?", shares[i].BatchId).Limit(1).Find(&batch).Error; err != nil {
				return 0, err
			}
			if batch.Id > 0 {
				siteID, err := adtyResolveFundBatchSiteIDTx(tx, &batch)
				if err != nil {
					return 0, err
				}
				principalDeltas = append(principalDeltas, AdtyPrincipalBatchDelta{
					BatchId: batch.Id, SiteId: siteID, Source: batch.Source, Quota: take,
				})
			}
		}
		if isAdtyBonusBatchKind(shares[i].Kind) && shares[i].Source != "" {
			var batch AdtyFundBatch
			if err := tx.First(&batch, shares[i].BatchId).Error; err != nil {
				return 0, err
			}
			if !batch.IsExpiringGift() {
				bonusBySource[shares[i].Source] += take
			}
		}
		newSettled := shares[i].Settled + take
		if err := tx.Model(&AdtyFundAllocation{}).
			Where("id = ? AND held = ?", shares[i].Id, shares[i].Held).
			Updates(map[string]any{"held": newSettled, "settled": newSettled}).Error; err != nil {
			return 0, err
		}
		left -= take
	}
	backed := applied - left
	if left > 0 {
		// 批次总量不足以覆盖本次消耗。这是**账面不全**，不是代码写错：升级前的
		// 余额可能有一部分从来没有对应批次。此时若让整笔结算失败，配额扣减也会
		// 跟着回滚——用户已经用完上游，却一分钱不扣，那比账面对不上更糟。
		// 所以扣掉能扣的部分，差额由调用方落库（fund_batch_gap），日志只作补充。
		common.SysError(common.LogText("adty fund settlement short by %d quota for user=%d operation=%s: batches could not back the whole charge", left, userID, operationID))
	}
	// 收尾校验只覆盖「已经被批次支撑的那部分」：剩余占用必须正好等于 backed。
	// 不等说明前面某处漏记或重复释放，那是代码问题，必须让事务回滚。
	var total struct{ Held int64 }
	if err := tx.Model(&AdtyFundAllocation{}).
		Select("coalesce(sum(held),0) as held").
		Where("user_id = ? AND operation_id = ?", userID, operationID).
		Scan(&total).Error; err != nil {
		return 0, err
	}
	if total.Held != backed {
		return 0, adtyFundBatchShortfallError(total.Held - backed)
	}
	// Lock order (R2-022 / R3-004): earnings/margin gift_spend before operating principal.
	if err := adtyNotifyBonusSpentTx(tx, userID, operationID, bonusBySource); err != nil {
		return 0, err
	}
	if err := adtyNotifyPrincipalSpentTx(tx, userID, operationID, principalSpent); err != nil {
		return 0, err
	}
	if err := adtyNotifyPrincipalDeltaTx(tx, userID, operationID, principalDeltas); err != nil {
		return 0, err
	}
	return backed, nil
}

// deductAdtyFundBatchTx 扣一个批次的 remaining。扣不动就报错，让调用方整事务回滚。
func deductAdtyFundBatchTx(tx *gorm.DB, batchID, amount int64) error {
	if amount <= 0 {
		return nil
	}
	result := tx.Model(&AdtyFundBatch{}).
		Where("id = ? AND remaining >= ?", batchID, amount).
		Update("remaining", gorm.Expr("remaining - ?", amount))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAdtyFundBatchShortfall
	}
	return nil
}

// ReleaseAdtyFundAllocationsTx 释放一次未成交业务的预扣分摊。
//
// 只动分摊行，不动批次：这些额度从来没有从 remaining 里扣走过，所以没有需要
// 回补的东西。A.12.2.6 说的「预扣释放按原分摊返还」，返还的是那一份占用关系。
func ReleaseAdtyFundAllocationsTx(tx *gorm.DB, userID int, operationID string) error {
	if tx == nil || userID <= 0 || operationID == "" {
		return nil
	}
	// 表不存在 = 从来没有登记过任何占用，所以没东西可释放。
	//
	// 这一条不能省成「报错」：退款路径和它同事务，报错会把退款一起回滚，
	// 用户的钱就退不回去了。钱正确优先于账本完整——而这里两者其实一致，
	// 因为登记和释放用的是同一张表，登记不进去的时候也就没有占用。
	//
	// 真实场景是迁移没跑全的库（以及各自 AutoMigrate 的测试夹具）。
	//
	// **必须留痕**：放行钱不等于这件事没发生。表不存在意味着「这次退款没有
	// 分摊记录可释放」，事后对账看不到任何痕迹。
	//
	// 但这一行**不是**可聚合的账：`common.SysError` 只是往进程日志写一行文本
	// （`common/sys_log.go`），重启就没、轮转就没，也不能按用户/时段聚合。
	// 往业务表写行这条路走不通——缺表的库里 `billing_operations` 与分摊表在同一次
	// 迁移里，一样不存在，写它会失败并把退款一起回滚，那正是这条分支要避免的事。
	// 所以真正的留痕提前到了启动期：`service.CheckAdtyStartupSchema` 缺表即点名，
	// 让运维知道「从这次启动起，退款没有分摊可释放，整段窗口退款不可对账」。
	// 这里这行只作补充证据：日志要是还在，它能指出**哪一笔**退款受影响。
	hasAllocTable, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return err
	}
	if !hasAllocTable {
		common.SysError(common.LogText(
			"refund released without allocation table: user=%d operation=%s", userID, operationID))
		return nil
	}
	return tx.Model(&AdtyFundAllocation{}).
		Where("user_id = ? AND operation_id = ? AND held > settled", userID, operationID).
		Update("held", gorm.Expr("settled")).Error
}

// AdtyAfterPrincipalRefundedTx runs inside the settlement transaction when a
// settled charge is adjusted downward or refunded, crediting each subsite's
// exact reversed non-legacy principal share back to its operating wallet.
var AdtyAfterPrincipalRefundedTx func(tx *gorm.DB, userID int, operationKey string, bySite map[int]int64) error

func adtyNotifyPrincipalRefundedTx(tx *gorm.DB, userID int, operationKey string, bySite map[int]int64) error {
	if len(bySite) == 0 || AdtyAfterPrincipalRefundedTx == nil {
		return nil
	}
	return AdtyAfterPrincipalRefundedTx(tx, userID, operationKey, bySite)
}

func adtyResolveFundBatchSiteIDTx(tx *gorm.DB, batch *AdtyFundBatch) (int, error) {
	if batch == nil {
		return 0, nil
	}
	if batch.SiteId != nil {
		if *batch.SiteId > 0 {
			return *batch.SiteId, nil
		}
		return 0, nil
	}
	if batch.Source == "" {
		return 0, nil
	}
	hasOrderTable, err := AdtyTableExists(tx, &PaymentOrder{})
	if err != nil {
		return 0, err
	}
	if !hasOrderTable {
		return 0, nil
	}
	var orders []PaymentOrder
	if err := tx.Select("site_id").Where("trade_no = ? AND site_id > 0", batch.Source).Limit(1).Find(&orders).Error; err != nil {
		return 0, err
	}
	if len(orders) > 0 && orders[0].SiteId > 0 {
		hasSiteTable, siteTblErr := AdtyTableExists(tx, &AdtySite{})
		if siteTblErr != nil {
			return 0, siteTblErr
		}
		if hasSiteTable {
			var status string
			if err := tx.Model(&AdtySite{}).Select("status").Where("id = ?", orders[0].SiteId).Limit(1).Scan(&status).Error; err != nil {
				return 0, err
			}
			if status == AdtySiteStatusClosed {
				return 0, nil
			}
		}
		return orders[0].SiteId, nil
	}
	return 0, nil
}

// AdtyReversedFundShare records one settled allocation slice reversed by a
// refund or downward adjustment so downstream partner accounting can exclude
// platform-free credits symmetrically on refunds (P0-02).
type AdtyReversedFundShare struct {
	AllocationID         int64
	OriginalOperation    string
	BatchId              int64
	Kind                 string
	Source               string
	Quota                int64
	ExternalOverlapQuota int64
}

type AdtyExternalAttributedShare struct {
	AllocationID    int64
	BatchID         int64
	OperationID     string
	OwnerType       string
	OwnerID         int64
	Kind            string
	Source          string
	Quota           int64
	ConsumedQuota   int64
	InFlightQuota   int64
	AttributedQuota int64
}

// AttributeAdtyExternalReversalSourcesTx attributes only consumed allocations
// backed by the original top-up lots. It leaves Held/Settled untouched, so this
// accounting fact cannot fabricate a customer usage refund. The caller must
// commit the corresponding original revenue reversals in the same transaction;
// only completed accounting may exclude a later genuine refund's overlap.
func AttributeAdtyExternalReversalSourcesTx(tx *gorm.DB, ownerType string, ownerID int64, userID int, tradeNo string, requested int64) ([]AdtyExternalAttributedShare, int64, int64, error) {
	return adtyExternalReversalSourcesTx(tx, ownerType, ownerID, userID, tradeNo, "", requested, true)
}

func AttributeAdtyExternalReversalSourcesByKindTx(tx *gorm.DB, ownerType string, ownerID int64, userID int, tradeNo, kind string, requested int64) ([]AdtyExternalAttributedShare, int64, int64, error) {
	if kind == "" {
		return nil, 0, 0, ErrAdtyExternalReversalInvalid
	}
	return adtyExternalReversalSourcesTx(tx, ownerType, ownerID, userID, tradeNo, kind, requested, true)
}

// RecordAdtyExternalReversalAttributionTx records a source match on one
// allocation after the corresponding revenue responsibility has been applied.
// It deliberately addresses a stable allocation identity so processing several
// source shares cannot repeatedly consume the first FIFO row.
func RecordAdtyExternalReversalAttributionTx(tx *gorm.DB, allocationID, requested int64) error {
	if tx == nil || allocationID <= 0 || requested <= 0 {
		return ErrAdtyExternalReversalInvalid
	}
	var row AdtyFundAllocation
	if err := AdtyLockForUpdate(tx).First(&row, allocationID).Error; err != nil {
		return err
	}
	consumed := row.Settled
	if row.OwnerType == AdtyBalanceOwnerTeam {
		consumed = row.Held - row.Settled
		if row.Reserved {
			consumed = 0
		}
	}
	room := consumed - (row.ExternalAttributedQuota - row.ExternalRefundOverlapQuota)
	if consumed < 0 || row.ExternalAttributedQuota < 0 || row.ExternalRefundOverlapQuota < 0 ||
		row.ExternalRefundOverlapQuota > row.ExternalAttributedQuota || room < requested {
		return ErrBillingOperationConflict
	}
	result := tx.Model(&AdtyFundAllocation{}).
		Where("id = ? AND external_attributed_quota = ? AND external_refund_overlap_quota = ?", row.Id, row.ExternalAttributedQuota, row.ExternalRefundOverlapQuota).
		Update("external_attributed_quota", row.ExternalAttributedQuota+requested)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrBillingOperationConflict
	}
	return nil
}

// PlanAdtyExternalReversalSourcesTx locates the original consumed and reserved
// shares without changing refund-overlap accounting. Incomplete revenue
// evidence can be retained for review without suppressing later refunds.
func PlanAdtyExternalReversalSourcesTx(tx *gorm.DB, ownerType string, ownerID int64, userID int, tradeNo string, requested int64) ([]AdtyExternalAttributedShare, int64, int64, error) {
	return adtyExternalReversalSourcesTx(tx, ownerType, ownerID, userID, tradeNo, "", requested, false)
}

func PlanAdtyExternalReversalSourcesByKindTx(tx *gorm.DB, ownerType string, ownerID int64, userID int, tradeNo, kind string, requested int64) ([]AdtyExternalAttributedShare, int64, int64, error) {
	if kind == "" {
		return nil, 0, 0, ErrAdtyExternalReversalInvalid
	}
	return adtyExternalReversalSourcesTx(tx, ownerType, ownerID, userID, tradeNo, kind, requested, false)
}

func adtyExternalReversalSourcesTx(tx *gorm.DB, ownerType string, ownerID int64, userID int, tradeNo, kind string, requested int64, apply bool) ([]AdtyExternalAttributedShare, int64, int64, error) {
	if tx == nil || ownerID <= 0 || (ownerType != AdtyBalanceOwnerUser && ownerType != AdtyBalanceOwnerTeam) || tradeNo == "" || requested < 0 {
		return nil, 0, 0, ErrAdtyExternalReversalInvalid
	}
	var batches []AdtyFundBatch
	batchQuery := tx.Where("owner_type = ? AND owner_id = ? AND user_id = ? AND source = ?",
		ownerType, ownerID, userID, tradeNo)
	if kind != "" {
		batchQuery = batchQuery.Where("kind = ?", kind)
	}
	if err := batchQuery.Order("id ASC").Find(&batches).Error; err != nil {
		return nil, 0, 0, err
	}
	batchIDs := make([]int64, 0, len(batches))
	byID := make(map[int64]AdtyFundBatch, len(batches))
	for _, batch := range batches {
		batchIDs = append(batchIDs, batch.Id)
		byID[batch.Id] = batch
	}
	if len(batchIDs) == 0 || requested == 0 {
		return nil, 0, 0, nil
	}
	var rows []AdtyFundAllocation
	if err := AdtyLockForUpdate(tx).Where("owner_type = ? AND owner_id = ? AND user_id = ? AND batch_id IN ?",
		ownerType, ownerID, userID, batchIDs).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, 0, 0, err
	}
	left := requested
	var consumedTotal, inFlightTotal int64
	shares := make([]AdtyExternalAttributedShare, 0)
	for i := range rows {
		row := &rows[i]
		consumed := row.Settled
		inFlight := row.Held - row.Settled
		if ownerType == AdtyBalanceOwnerTeam {
			consumed = row.Held - row.Settled
			if row.Reserved {
				consumed, inFlight = 0, row.Held-row.Settled
			} else {
				inFlight = 0
			}
		}
		if consumed < 0 || inFlight < 0 || row.ExternalAttributedQuota < 0 || row.ExternalRefundOverlapQuota < 0 ||
			row.ExternalRefundOverlapQuota > row.ExternalAttributedQuota || row.ExternalAttributedQuota-row.ExternalRefundOverlapQuota > consumed {
			return nil, 0, 0, ErrBillingOperationConflict
		}
		consumedTotal += consumed
		inFlightTotal += inFlight
		// A real return already shrank the consumed balance. Its matched
		// external portion no longer occupies that remaining balance.
		room := consumed - (row.ExternalAttributedQuota - row.ExternalRefundOverlapQuota)
		take := min(left, room)
		if take <= 0 {
			continue
		}
		if apply {
			result := tx.Model(&AdtyFundAllocation{}).
				Where("id = ? AND external_attributed_quota = ? AND external_refund_overlap_quota = ?", row.Id, row.ExternalAttributedQuota, row.ExternalRefundOverlapQuota).
				Update("external_attributed_quota", row.ExternalAttributedQuota+take)
			if result.Error != nil {
				return nil, 0, 0, result.Error
			}
			if result.RowsAffected != 1 {
				return nil, 0, 0, ErrBillingOperationConflict
			}
		}
		batch := byID[row.BatchId]
		shares = append(shares, AdtyExternalAttributedShare{AllocationID: row.Id, BatchID: row.BatchId,
			OperationID: row.OperationId, OwnerType: ownerType, OwnerID: ownerID, Kind: batch.Kind,
			Source: batch.Source, Quota: row.Held, ConsumedQuota: consumed, InFlightQuota: inFlight, AttributedQuota: take})
		left -= take
		if left == 0 {
			break
		}
	}
	consumedAttributed := min(requested-left, consumedTotal)
	return shares, consumedAttributed, min(max(requested-consumedAttributed, 0), inFlightTotal), nil
}

// Callers serialize the owner and this allocation with the actual refund. The
// result is passed to every revenue projection, never consumed once per track.
func consumeExternalRefundOverlapTx(tx *gorm.DB, share AdtyFundAllocation, actualQuota int64) (int64, error) {
	if share.ExternalAttributedQuota == 0 && share.ExternalRefundOverlapQuota == 0 {
		return 0, nil
	}
	consumed := share.Settled
	if share.OwnerType == AdtyBalanceOwnerTeam {
		consumed = share.Held - share.Settled
		if share.Reserved {
			consumed = 0
		}
	}
	remaining := share.ExternalAttributedQuota - share.ExternalRefundOverlapQuota
	if share.ExternalAttributedQuota < 0 || share.ExternalRefundOverlapQuota < 0 || remaining < 0 || remaining > consumed || actualQuota <= 0 || actualQuota > consumed {
		return 0, ErrBillingOperationConflict
	}
	matched := min(actualQuota, remaining)
	if matched == 0 {
		return 0, nil
	}
	result := tx.Model(&AdtyFundAllocation{}).
		Where("id = ? AND external_attributed_quota = ? AND external_refund_overlap_quota = ?", share.Id, share.ExternalAttributedQuota, share.ExternalRefundOverlapQuota).
		Update("external_refund_overlap_quota", share.ExternalRefundOverlapQuota+matched)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, ErrBillingOperationConflict
	}
	return matched, nil
}

// ReverseSettledAdtyFundAllocationsTx reverses up to refundQuota of already-settled
// shares on sourceOperationID (in reverse allocation order, bonus before principal),
// restores the corresponding AdtyFundBatch.Remaining, and credits the reversed
// non-legacy principal portion back to each originating subsite's operating wallet.
func ReverseSettledAdtyFundAllocationsTx(tx *gorm.DB, userID int, sourceOperationID, reverseOperationID string, refundQuota int64) error {
	if tx == nil || userID <= 0 || refundQuota <= 0 || sourceOperationID == "" {
		return nil
	}
	_, _, err := reverseSettledAdtyFundSourcesTx(tx, userID, []string{sourceOperationID}, reverseOperationID, refundQuota)
	return err
}

func reverseSettledAdtyFundSourcesTx(tx *gorm.DB, userID int, sources []string, reverseOperationID string, refundQuota int64) ([]AdtyReversedFundShare, int64, error) {
	hasAllocTable, err := AdtyTableExists(tx, &AdtyFundAllocation{})
	if err != nil {
		return nil, 0, err
	}
	hasBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
	if err != nil {
		return nil, 0, err
	}
	if !hasAllocTable || !hasBatchTable {
		return nil, 0, nil
	}
	nowUnix := time.Now().Unix()
	var shares []AdtyFundAllocation
	if err := lockForUpdate(tx).
		Where("user_id = ? AND operation_id IN ? AND settled > 0", userID, sources).
		Order("id DESC, seq DESC").
		Find(&shares).Error; err != nil {
		return nil, 0, err
	}
	left := refundQuota
	principalBySite := map[int]int64{}
	var principalDeltas []AdtyPrincipalBatchDelta
	var bonusRefunds []AdtyBonusSpend
	reversedShares := make([]AdtyReversedFundShare, 0, len(shares))
	var skippedExpiredQuota int64
	for i := range shares {
		if left <= 0 {
			break
		}
		giveBack := min(shares[i].Settled, left)
		if giveBack <= 0 {
			continue
		}
		externalOverlap, err := consumeExternalRefundOverlapTx(tx, shares[i], giveBack)
		if err != nil {
			return nil, 0, err
		}
		var batches []AdtyFundBatch
		if err := lockForUpdate(tx).Where("id = ?", shares[i].BatchId).Limit(1).Find(&batches).Error; err != nil {
			return nil, 0, err
		}
		var batch *AdtyFundBatch
		if len(batches) > 0 {
			batch = &batches[0]
		}
		expiredExpiringGift := batch != nil && batch.IsExpiringGift() &&
			(batch.Status == AdtyFundBatchStatusExpired || isAdtyFundBatchExpiredAt(batch, nowUnix))
		if expiredExpiringGift {
			// S03-P1-02: Never resurrect expired time-limited gift balances on refund.
			skippedExpiredQuota += giveBack
		} else if batch != nil {
			res := tx.Model(&AdtyFundBatch{}).
				Where("id = ? AND remaining + ? <= original - expired_quota", batch.Id, giveBack).
				Update("remaining", gorm.Expr("remaining + ?", giveBack))
			if res.Error != nil {
				return nil, 0, res.Error
			}
			if res.RowsAffected != 1 {
				return nil, 0, ErrBillingOperationConflict
			}
		}
		newSettled := shares[i].Settled - giveBack
		newHeld := max(shares[i].Held-giveBack, 0)
		if err := tx.Model(&AdtyFundAllocation{}).
			Where("id = ? AND settled = ?", shares[i].Id, shares[i].Settled).
			Updates(map[string]any{"held": newHeld, "settled": newSettled}).Error; err != nil {
			return nil, 0, err
		}
		reversedShares = append(reversedShares, AdtyReversedFundShare{
			AllocationID:         shares[i].Id,
			OriginalOperation:    shares[i].OperationId,
			BatchId:              shares[i].BatchId,
			Kind:                 shares[i].Kind,
			Source:               shares[i].Source,
			Quota:                giveBack,
			ExternalOverlapQuota: externalOverlap,
		})
		if !expiredExpiringGift && shares[i].Kind == "principal" && shares[i].Source != "legacy" && batch != nil {
			siteID, err := adtyResolveFundBatchSiteIDTx(tx, batch)
			if err != nil {
				return nil, 0, err
			}
			if siteID > 0 {
				principalBySite[siteID] += giveBack
			}
			principalDeltas = append(principalDeltas, AdtyPrincipalBatchDelta{
				AllocationID: shares[i].Id, ExternalOverlapQuota: externalOverlap,
				BatchId: batch.Id, SiteId: siteID, Source: batch.Source, Quota: -giveBack,
				OriginalOperation: shares[i].OperationId,
			})
		} else if !expiredExpiringGift && isAdtyBonusBatchKind(shares[i].Kind) && shares[i].Source != "" && batch != nil && !batch.IsExpiringGift() {
			bonusRefunds = append(bonusRefunds, AdtyBonusSpend{Source: shares[i].Source, Quota: giveBack, OriginalOperation: shares[i].OperationId})
		}
		left -= giveBack
	}
	// Lock order (R2-022 / R3-004): restore earnings/margin gift_spend before operating principal.
	if err := adtyNotifyBonusRefundedTx(tx, userID, reverseOperationID, bonusRefunds); err != nil {
		return nil, 0, err
	}
	if err := adtyNotifyPrincipalRefundedTx(tx, userID, reverseOperationID, principalBySite); err != nil {
		return nil, 0, err
	}
	if err := adtyNotifyPrincipalDeltaTx(tx, userID, reverseOperationID, principalDeltas); err != nil {
		return nil, 0, err
	}
	return reversedShares, skippedExpiredQuota, nil
}
