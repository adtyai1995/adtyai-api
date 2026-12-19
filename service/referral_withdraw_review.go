package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// lockFrozenWithdrawalsForCommissionsTx 按提现 id 锁住仍占用这些佣金的待处理或已审核提现。
// 退款在锁账户之前调用，和打款/驳回一样走「先佣金、再提现、再账户」。
func lockFrozenWithdrawalsForCommissionsTx(tx *gorm.DB, commissionIDs []int) error {
	if tx == nil || len(commissionIDs) == 0 {
		return nil
	}
	commSet := make(map[int]struct{}, len(commissionIDs))
	for _, cid := range commissionIDs {
		if cid > 0 {
			commSet[cid] = struct{}{}
		}
	}
	var affiliateIDs []int
	_ = tx.Model(&model.ReferralCommission{}).
		Where("id IN ? AND affiliate_id > 0", commissionIDs).
		Distinct("affiliate_id").
		Pluck("affiliate_id", &affiliateIDs).Error
	q := tx.Model(&model.AdtyWithdrawal{}).
		Select("id", "items").
		Where("domain = ? AND status IN ?", model.AdtyWithdrawalDomainMainReferral, []string{model.ReferralWithdrawalStatusPending, model.ReferralWithdrawalStatusApproved})
	if len(affiliateIDs) > 0 {
		q = q.Where("affiliate_id IN ?", affiliateIDs)
	}
	var candidates []model.AdtyWithdrawal
	if err := q.Order("id ASC").Find(&candidates).Error; err != nil {
		return err
	}
	var ids []int64
	for _, w := range candidates {
		for _, it := range w.Items {
			if it.Status == model.ReferralWithdrawalItemStatusFrozen {
				if _, ok := commSet[int(it.CommissionId)]; ok {
					ids = append(ids, w.Id)
					break
				}
			}
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		var row model.AdtyWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id = ? AND domain = ?", id, model.AdtyWithdrawalDomainMainReferral).First(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// shrinkFrozenWithdrawalOccupancyTx 按这次实际从冻结余额冲回的金额，缩减待审核提现明细与提现单占用；
// 已审核待打款（approved）提现保留原金额与冻结额，只登记待核验冲回额，在打款或驳回时结算（R1-11）。
// 返回本次已直接从冻结余额缩减的金额，供调用方在重锁账户后扣减。
func shrinkFrozenWithdrawalOccupancyTx(tx *gorm.DB, commissionId int, amount decimal.Decimal, cause model.ReferralReversalCause) (decimal.Decimal, error) {
	if tx == nil || commissionId <= 0 || !amount.IsPositive() {
		return decimal.Zero, nil
	}
	openWithdrawals, err := listMainReferralWithdrawalsByCommissionTx(tx, commissionId, model.ReferralWithdrawalStatusPending, model.ReferralWithdrawalStatusApproved)
	if err != nil {
		return decimal.Zero, err
	}
	var pendingIDs, approvedIDs []int64
	for _, w := range openWithdrawals {
		hasFrozen := false
		for _, it := range w.Items {
			if int(it.CommissionId) == commissionId && it.Status == model.ReferralWithdrawalItemStatusFrozen {
				hasFrozen = true
				break
			}
		}
		if !hasFrozen {
			continue
		}
		switch w.Status {
		case model.ReferralWithdrawalStatusPending:
			pendingIDs = append(pendingIDs, w.Id)
		case model.ReferralWithdrawalStatusApproved:
			approvedIDs = append(approvedIDs, w.Id)
		}
	}
	remaining := amount
	deductedNow := decimal.Zero
	reducedBy := map[int]decimal.Decimal{}
	// Phase 1: shrink or cancel pending withdrawals first before deferring clawback onto approved withdrawals.
	for _, wid := range pendingIDs {
		if !remaining.IsPositive() {
			break
		}
		raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, wid, true)
		if err != nil {
			return decimal.Zero, err
		}
		if raw.Status != model.ReferralWithdrawalStatusPending {
			continue
		}
		items := raw.CloneItems()
		changed := false
		syncNeeded := false
		for i := range items {
			if !remaining.IsPositive() {
				break
			}
			if int(items[i].CommissionId) != commissionId || items[i].Status != model.ReferralWithdrawalItemStatusFrozen {
				continue
			}
			have := normalizeReferralMoney(items[i].AmountUSD)
			if !have.IsPositive() {
				continue
			}
			take := decimal.Min(have, remaining)
			left := normalizeReferralMoney(have.Sub(take))
			if !left.IsPositive() {
				items[i].Status = model.ReferralWithdrawalItemStatusReleased
				items[i].AmountUSD = decimal.Zero
				items[i].PendingClawbackAmount = decimal.Zero
				items[i].ProviderClawbackUSD = decimal.Zero
				syncNeeded = true
			} else {
				items[i].AmountUSD = left
			}
			changed = true
			reducedBy[int(wid)] = reducedBy[int(wid)].Add(take)
			deductedNow = deductedNow.Add(take)
			remaining = remaining.Sub(take)
		}
		if changed {
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", wid).Update("items", items).Error; err != nil {
				return decimal.Zero, err
			}
			if syncNeeded {
				if err := syncCommissionStatusTx(tx, commissionId); err != nil {
					return decimal.Zero, err
				}
			}
		}
	}
	// Phase 2: record any remaining shortfall on approved withdrawals awaiting payout.
	for _, wid := range approvedIDs {
		if !remaining.IsPositive() {
			break
		}
		raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, wid, true)
		if err != nil {
			return decimal.Zero, err
		}
		if raw.Status != model.ReferralWithdrawalStatusApproved {
			continue
		}
		items := raw.CloneItems()
		changed := false
		for i := range items {
			if !remaining.IsPositive() {
				break
			}
			if int(items[i].CommissionId) != commissionId || items[i].Status != model.ReferralWithdrawalItemStatusFrozen {
				continue
			}
			have := normalizeReferralMoney(items[i].AmountUSD)
			alreadyPending := normalizeReferralMoney(items[i].PendingClawbackAmount)
			availToMark := have.Sub(alreadyPending)
			if !availToMark.IsPositive() {
				continue
			}
			mark := decimal.Min(availToMark, remaining)
			items[i].PendingClawbackAmount = normalizeReferralMoney(alreadyPending.Add(mark))
			if cause == model.ReferralReversalVerifiedProvider {
				items[i].ProviderClawbackUSD = items[i].ProviderClawbackUSD.Add(mark)
			}
			changed = true
			remaining = remaining.Sub(mark)
		}
		if changed {
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", wid).Update("items", items).Error; err != nil {
				return decimal.Zero, err
			}
		}
	}
	for withdrawalId, reduced := range reducedBy {
		if err := reduceOrReleaseWithdrawalAfterClawbackTx(tx, withdrawalId, reduced); err != nil {
			return decimal.Zero, err
		}
	}
	return deductedNow, nil
}

func reduceOrReleaseWithdrawalAfterClawbackTx(tx *gorm.DB, withdrawalId int, reduced decimal.Decimal) error {
	if tx == nil || withdrawalId <= 0 || !reduced.IsPositive() {
		return nil
	}
	raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), true)
	if err != nil {
		return err
	}
	withdrawal := raw.ToReferralWithdrawal()
	if withdrawal.Status != model.ReferralWithdrawalStatusPending {
		return nil
	}
	occupied := withdrawalFrozenItemTotal(raw)
	amount := normalizeReferralMoney(withdrawal.Amount).Sub(reduced)
	if amount.IsNegative() {
		amount = decimal.Zero
	}
	if occupied.LessThan(amount) {
		amount = occupied
	}
	updates := withdrawalAmountUpdates(&withdrawal, amount)
	netAfter := amount.Sub(withdrawal.FeeAmount)
	payoutZero := false
	if withdrawal.AccountType == model.ReferralWithdrawToAlipay {
		cnyStr, _ := updates["payout_amount"].(string)
		if cnyStr == "" {
			cnyStr = withdrawal.CNYAmount
		}
		cnyDec, parseErr := decimal.NewFromString(strings.TrimSpace(cnyStr))
		payoutZero = parseErr != nil || !cnyDec.IsPositive()
	} else if withdrawal.AccountType == model.ReferralWithdrawToUSDT {
		payoutZero = !netAfter.Round(6).IsPositive()
	}
	shouldCancel := !amount.IsPositive() ||
		(withdrawal.AccountType != model.ReferralWithdrawToBalance &&
			(!netAfter.IsPositive() || payoutZero))
	if shouldCancel {
		now := time.Now().Unix()
		updates["status"] = model.ReferralWithdrawalStatusCanceled
		updates["canceled_at"] = now
		updates["reject_reason"] = "commission refunded"
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
			return err
		}
		if err := (&ReferralService{}).releaseWithdrawalItemsTx(tx, withdrawal.Id); err != nil {
			return err
		}
		if amount.IsPositive() {
			account, err := lockReferralAccountTx(tx, withdrawal.AffiliateId)
			if err != nil {
				return err
			}
			releaseAmt := decimal.Min(amount, normalizeReferralMoney(account.FrozenAmount))
			if releaseAmt.IsPositive() {
				if err := AdjustAccountTx(tx, account, decimal.Zero, releaseAmt, releaseAmt.Neg(), decimal.Zero, model.ReferralCommissionLedger{
					WithdrawalId: withdrawal.Id, Type: "withdraw_release", RefType: "withdrawal", RefId: fmt.Sprint(withdrawal.Id),
					ExternalRefId: fmt.Sprintf("release:%d", withdrawal.Id), Remark: "commission refunded",
				}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error
}

func referralWithdrawalHasPositivePayout(w *model.ReferralWithdrawal) bool {
	if w == nil || !normalizeReferralMoney(w.NetAmount).IsPositive() {
		return false
	}
	switch w.AccountType {
	case model.ReferralWithdrawToAlipay:
		cny, err := decimal.NewFromString(strings.TrimSpace(w.CNYAmount))
		return err == nil && cny.IsPositive()
	case model.ReferralWithdrawToUSDT:
		return normalizeReferralMoney(w.NetAmount).Round(6).IsPositive()
	default:
		return true
	}
}

func withdrawalAmountUpdates(withdrawal *model.ReferralWithdrawal, amount decimal.Decimal) map[string]any {
	if amount.IsNegative() {
		amount = decimal.Zero
	}
	amount = normalizeReferralMoney(amount)
	net := normalizeReferralMoney(amount.Sub(withdrawal.FeeAmount))
	if net.IsNegative() {
		net = decimal.Zero
	}
	updates := map[string]any{"amount_usd": amount, "net_usd": net}
	if rate, err := decimal.NewFromString(strings.TrimSpace(withdrawal.CNYRate)); err == nil && rate.IsPositive() {
		updates["payout_amount"] = amount.Mul(rate).Round(2).StringFixed(2)
	}
	return updates
}

func withdrawalFrozenItemTotal(raw *model.AdtyWithdrawal) decimal.Decimal {
	if raw == nil {
		return decimal.Zero
	}
	total := decimal.Zero
	for _, item := range raw.Items {
		if item.Status == model.ReferralWithdrawalItemStatusFrozen {
			total = total.Add(normalizeReferralMoney(item.AmountUSD))
		}
	}
	if total.IsNegative() {
		return decimal.Zero
	}
	return total
}

// withdrawalMovableFrozenTx 是打款或驳回时还可以从这笔提现搬动的冻结额：
// 取当前冻结明细、提现单金额和账户实有冻结里的最小正数。
func withdrawalMovableFrozenTx(raw *model.AdtyWithdrawal, account *model.ReferralCommissionAccount) decimal.Decimal {
	if raw == nil {
		return decimal.Zero
	}
	occupied := withdrawalFrozenItemTotal(raw)
	amount := normalizeReferralMoney(raw.AmountUSD)
	if !occupied.IsPositive() {
		amount = decimal.Zero
	} else if occupied.LessThan(amount) {
		amount = occupied
	}
	if account != nil {
		frozen := normalizeReferralMoney(account.FrozenAmount)
		if !frozen.IsPositive() {
			amount = decimal.Zero
		} else if frozen.LessThan(amount) {
			amount = frozen
		}
	}
	if amount.IsNegative() {
		return decimal.Zero
	}
	return amount
}

// lockWithdrawalCommissionRowsTx 先按佣金 id 锁住这笔提现占用的佣金。
func checkMainReferralWithdrawalCommissionsFundWriteTx(tx *gorm.DB, raw *model.AdtyWithdrawal) error {
	if tx == nil || raw == nil || len(raw.Items) == 0 {
		return nil
	}
	seen := make(map[int]struct{}, len(raw.Items))
	ids := make([]int, 0, len(raw.Items))
	for _, it := range raw.Items {
		cid := int(it.CommissionId)
		if cid <= 0 {
			continue
		}
		if _, ok := seen[cid]; ok {
			continue
		}
		seen[cid] = struct{}{}
		ids = append(ids, cid)
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	var comms []model.ReferralCommission
	if err := tx.Where("id IN ?", ids).Order("id ASC").Find(&comms).Error; err != nil {
		return err
	}
	for i := range comms {
		if err := checkReferralCommissionFundWriteTx(tx, &comms[i]); err != nil {
			return err
		}
	}
	return nil
}

// lockMainReferralWithdrawalPrincipalTx enforces Lock Order #6 by locking
// User -> ReferralAffiliate BEFORE ReferralCommission(id ASC) -> AdtyWithdrawal -> AdtyAccount.
func lockMainReferralWithdrawalPrincipalTx(tx *gorm.DB, userID, affiliateID int) error {
	if tx == nil {
		return nil
	}
	if userID > 0 {
		var u model.User
		if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", userID).First(&u).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if affiliateID > 0 {
		var aff model.ReferralAffiliate
		if err := model.AdtyLockForUpdate(tx).Select("id").Where("id = ?", affiliateID).First(&aff).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	} else if userID > 0 {
		var aff model.ReferralAffiliate
		if err := model.AdtyLockForUpdate(tx).Select("id").Where("site_id = 0 AND user_id = ?", userID).First(&aff).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	return nil
}

// 退款扣回是先锁佣金，再锁相关提现，再锁账户；打款或驳回保持同一顺序，避免互相锁死。
func lockWithdrawalCommissionRowsTx(tx *gorm.DB, withdrawalId int) error {
	var raw model.AdtyWithdrawal
	res := tx.Select("id", "items").Where("id = ? AND domain = ?", withdrawalId, model.AdtyWithdrawalDomainMainReferral).Limit(1).Find(&raw)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 || len(raw.Items) == 0 {
		return nil
	}
	seen := map[int]struct{}{}
	ids := make([]int, 0, len(raw.Items))
	for _, it := range raw.Items {
		cid := int(it.CommissionId)
		if cid <= 0 {
			continue
		}
		if _, ok := seen[cid]; ok {
			continue
		}
		seen[cid] = struct{}{}
		ids = append(ids, cid)
	}
	slices.Sort(ids)
	for _, id := range ids {
		var row model.ReferralCommission
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", id).First(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// releaseWithdrawalTx 驳回或撤回：仍冻结在这笔提现里的金额回到可提现，明细释放。
// 账户搬动按当前冻结占用和账户实有冻结取小，不按已经冲回过的原申请额再搬一次。
func (s *ReferralService) releaseWithdrawalTx(tx *gorm.DB, withdrawal *model.ReferralWithdrawal, status string, actor int, reason string, now int64) error {
	if err := lockWithdrawalCommissionRowsTx(tx, withdrawal.Id); err != nil {
		return err
	}
	raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawal.Id), true)
	if err != nil {
		return err
	}
	*withdrawal = raw.ToReferralWithdrawal()
	account, err := lockReferralAccountTx(tx, withdrawal.AffiliateId)
	if err != nil {
		return err
	}
	amount := withdrawalMovableFrozenTx(raw, account)
	var pendingClawItems []model.ReferralWithdrawalItem
	var pendingClawWeights []decimal.Decimal
	pendingClawbackTotal := decimal.Zero
	for _, item := range raw.ToReferralWithdrawalItems() {
		if item.Status != model.ReferralWithdrawalItemStatusFrozen {
			continue
		}
		pendingClaw := normalizeReferralMoney(item.PendingClawbackAmount)
		if !pendingClaw.IsPositive() {
			continue
		}
		pendingClawItems = append(pendingClawItems, item)
		pendingClawWeights = append(pendingClawWeights, pendingClaw)
		pendingClawbackTotal = pendingClawbackTotal.Add(pendingClaw)
	}
	updates := map[string]any{"status": status, "reject_reason": truncateText(reason, 1000)}
	if status == model.ReferralWithdrawalStatusCanceled {
		updates["canceled_at"], updates["canceled_by"] = now, actor
	} else {
		updates["rejected_at"], updates["rejected_by"] = now, actor
	}
	if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
		return err
	}
	if err := s.releaseWithdrawalItemsTx(tx, withdrawal.Id); err != nil {
		return err
	}
	if !amount.IsPositive() {
		return nil
	}
	clawAmt := decimal.Min(amount, pendingClawbackTotal)
	releaseAmt := amount.Sub(clawAmt)
	if releaseAmt.IsPositive() {
		if err := AdjustAccountTx(tx, account, decimal.Zero, releaseAmt, releaseAmt.Neg(), decimal.Zero, model.ReferralCommissionLedger{
			WithdrawalId: withdrawal.Id, Type: "withdraw_release", RefType: "withdrawal", RefId: fmt.Sprint(withdrawal.Id),
			ExternalRefId: fmt.Sprintf("release:%d", withdrawal.Id), Remark: status,
		}); err != nil {
			return err
		}
	}
	if clawAmt.IsPositive() {
		freshAccount, lockErr := lockReferralAccountTx(tx, withdrawal.AffiliateId)
		if lockErr != nil {
			return lockErr
		}
		deduct := decimal.Min(clawAmt, normalizeReferralMoney(freshAccount.FrozenAmount))
		if deduct.IsPositive() && len(pendingClawItems) > 0 {
			shares := splitDecimalByWeights(deduct, pendingClawWeights)
			for idx, item := range pendingClawItems {
				share := shares[idx]
				if !share.IsPositive() {
					continue
				}
				if item.CommissionId > 0 {
					var comm model.ReferralCommission
					if err := tx.Where("id = ?", item.CommissionId).First(&comm).Error; err != nil {
						return err
					}
					if err := checkReferralCommissionFundWriteTx(tx, &comm); err != nil {
						return err
					}
					nextBook := decimal.Max(normalizeReferralMoney(comm.CommissionAmount).Sub(share), decimal.Zero)
					updates := map[string]any{"commission_amount": normalizeReferralMoney(nextBook)}
					if facts := comm.ExternalReversal.Data; facts != nil && item.ProviderClawbackUSD.IsPositive() {
						provider := decimal.Min(item.ProviderClawbackUSD, item.PendingClawbackAmount)
						parts := splitDecimalByWeights(share, []decimal.Decimal{provider, item.PendingClawbackAmount.Sub(provider)})
						bookReduced := decimal.Min(normalizeReferralMoney(parts[0]), comm.CommissionAmount.Sub(nextBook))
						facts.BookReducedUSD = facts.BookReducedUSD.Add(bookReduced)
						updates["external_reversal"] = comm.ExternalReversal
					}
					if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", comm.Id).Updates(updates).Error; err != nil {
						return err
					}
					if err := syncCommissionStatusTx(tx, comm.Id); err != nil {
						return err
					}
				}
				freshAccount, lockErr = lockReferralAccountTx(tx, withdrawal.AffiliateId)
				if lockErr != nil {
					return lockErr
				}
				if err := AdjustAccountTx(tx, freshAccount, decimal.Zero, decimal.Zero, share.Neg(), decimal.Zero, model.ReferralCommissionLedger{
					CommissionId: item.CommissionId, WithdrawalId: withdrawal.Id, Type: "withdraw_reject_clawback", RefType: "withdrawal", RefId: fmt.Sprint(withdrawal.Id),
					ExternalRefId: fmt.Sprintf("withdraw-reject-claw:%d:%d", withdrawal.Id, item.Id), Remark: "pending refund clawback settled on withdrawal release",
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ReviewWithdrawal 审核通过或驳回（驳回会解冻并发邮件）。
func (s *ReferralService) ReviewWithdrawal(withdrawalId, adminId int, approve bool, reason, ip, ua string) error {
	return s.ReviewWithdrawalForActor(withdrawalId, adminId, 0, false, approve, reason, ip, ua)
}

func (s *ReferralService) ReviewWithdrawalForActor(withdrawalId, adminId, actorRole int, denyAdminTarget, approve bool, reason, ip, ua string) error {
	now := time.Now().Unix()
	var notifyUser int
	var withdrawalCopy model.ReferralWithdrawal
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		peekRaw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), false)
		if err != nil {
			return err
		}
		// R3-08: Lock target user BEFORE referral affiliate/commission/withdrawal/account rows.
		if err := CheckReferralAdminTargetUserTx(tx, peekRaw.UserId, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if err := lockMainReferralWithdrawalPrincipalTx(tx, peekRaw.UserId, peekRaw.AffiliateId); err != nil {
			return err
		}
		if err := lockWithdrawalCommissionRowsTx(tx, int(peekRaw.Id)); err != nil {
			return err
		}
		raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), true)
		if err != nil {
			return err
		}
		withdrawal := raw.ToReferralWithdrawal()
		if withdrawal.UserId != peekRaw.UserId {
			return common.NewMessage("Withdrawal state changed concurrently, please retry")
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: withdrawal.UserId}); err != nil {
			return err
		}
		if err := checkMainReferralWithdrawalCommissionsFundWriteTx(tx, raw); err != nil {
			return err
		}
		if approve {
			if withdrawal.Status != model.ReferralWithdrawalStatusPending {
				return common.NewMessage("Only pending withdrawals can be reviewed")
			}
			if !referralWithdrawalHasPositivePayout(&withdrawal) {
				return common.NewMessage("Withdrawal net amount is no longer positive; reject or cancel instead")
			}
			// R7-P0-02: Lock AdtyAccount -> AdtyCommissionOffset (Lock Order #6) and verify
			// remaining unfrozen available collateral still covers cross-bucket PendingNegativeUSD.
			account, err := lockReferralAccountTx(tx, withdrawal.AffiliateId)
			if err != nil {
				return err
			}
			pendingNeg, err := adtyMainReferralPendingNegativeTx(tx, withdrawal.AffiliateId, true)
			if err != nil {
				return err
			}
			if pendingNeg.IsPositive() && normalizeReferralMoney(account.AvailableAmount).LessThan(pendingNeg) {
				return common.NewMessage("Outstanding negative balance must be cleared before withdrawal payout")
			}
			if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(map[string]any{
				"status": model.ReferralWithdrawalStatusApproved, "approved_at": now, "reviewed_by": adminId,
			}).Error; err != nil {
				return err
			}
			return recordReferralAuditTx(tx, "withdrawal_approve", withdrawal.UserId, withdrawal.AffiliateId, adminId, reason, ip, ua, nil, map[string]any{"id": withdrawal.Id})
		}
		if withdrawal.Status != model.ReferralWithdrawalStatusPending && withdrawal.Status != model.ReferralWithdrawalStatusApproved {
			return common.NewMessage("Only pending or approved withdrawals can be rejected")
		}
		if err := s.releaseWithdrawalTx(tx, &withdrawal, model.ReferralWithdrawalStatusRejected, adminId, reason, now); err != nil {
			return err
		}
		notifyUser = withdrawal.UserId
		withdrawalCopy = withdrawal
		return recordReferralAuditTx(tx, "withdrawal_reject", withdrawal.UserId, withdrawal.AffiliateId, adminId, reason, ip, ua, nil, map[string]any{"id": withdrawal.Id})
	})
	if err == nil && notifyUser > 0 {
		sendReferralWithdrawalEmail(notifyUser, &withdrawalCopy, false, reason)
	}
	return err
}

// MarkWithdrawalPaid 标记已打款：冻结转已提现，明细标 withdrawn，佣金推到 paid；USDT 要填交易哈希。
func (s *ReferralService) MarkWithdrawalPaid(withdrawalId, adminId int, txnNo, proofURL, note, ip, ua string) error {
	return s.MarkWithdrawalPaidForActor(withdrawalId, adminId, 0, false, txnNo, proofURL, note, ip, ua)
}

func (s *ReferralService) MarkWithdrawalPaidForActor(withdrawalId, adminId, actorRole int, denyAdminTarget bool, txnNo, proofURL, note, ip, ua string) error {
	now := time.Now().Unix()
	var withdrawalCopy model.ReferralWithdrawal
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		peekRaw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), false)
		if err != nil {
			return err
		}
		peek := peekRaw.ToReferralWithdrawal()
		cleanTxn := strings.TrimSpace(txnNo)
		if peek.AccountType == model.ReferralWithdrawToUSDT && cleanTxn == "" {
			return common.NewMessage("Enter the transaction hash")
		}
		cleanProof := strings.TrimSpace(proofURL)
		if cleanProof != "" {
			if !strings.HasPrefix(cleanProof, "/api/referral-assets/") {
				return common.NewMessage("Invalid parameters")
			}
			canonicalProof, ok := IsOwnedReferralAssetTx(tx, 0, model.ReferralAssetPurposePaymentProof, cleanProof)
			if !ok {
				return common.NewMessage("Invalid parameters")
			}
			cleanProof = canonicalProof
		}
		if peek.AccountType == model.ReferralWithdrawToAlipay && cleanTxn == "" && cleanProof == "" {
			return common.NewMessage("Enter the transfer number or upload payment proof")
		}
		// R3-08: Lock target user BEFORE referral affiliate/commission/withdrawal/account rows.
		if err := CheckReferralAdminTargetUserTx(tx, peek.UserId, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if err := lockMainReferralWithdrawalPrincipalTx(tx, peek.UserId, peek.AffiliateId); err != nil {
			return err
		}
		if err := lockWithdrawalCommissionRowsTx(tx, peek.Id); err != nil {
			return err
		}
		raw, err := findAdtyWithdrawalTx(tx, model.AdtyWithdrawalDomainMainReferral, int64(withdrawalId), true)
		if err != nil {
			return err
		}
		withdrawal := raw.ToReferralWithdrawal()
		if withdrawal.UserId != peek.UserId {
			return common.NewMessage("Withdrawal state changed concurrently, please retry")
		}
		if withdrawal.Status != model.ReferralWithdrawalStatusApproved {
			return common.NewMessage("This withdrawal cannot be marked as paid")
		}
		if !referralWithdrawalHasPositivePayout(&withdrawal) {
			return common.NewMessage("Withdrawal net amount is no longer positive; reject or cancel instead")
		}
		account, err := lockReferralAccountTx(tx, withdrawal.AffiliateId)
		if err != nil {
			return err
		}
		if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: withdrawal.UserId}); err != nil {
			return err
		}
		if err := checkMainReferralWithdrawalCommissionsFundWriteTx(tx, raw); err != nil {
			return err
		}
		// R7-P0-02: Re-verify unfrozen available collateral covers PendingNegativeUSD under Lock Order #6.
		pendingNeg, err := adtyMainReferralPendingNegativeTx(tx, withdrawal.AffiliateId, true)
		if err != nil {
			return err
		}
		if pendingNeg.IsPositive() && normalizeReferralMoney(account.AvailableAmount).LessThan(pendingNeg) {
			return common.NewMessage("Outstanding negative balance must be cleared before withdrawal payout")
		}
		var receiptKey *string
		if withdrawal.AccountType == model.ReferralWithdrawToUSDT || withdrawal.AccountType == model.ReferralWithdrawToAlipay {
			reference := cleanTxn
			if reference == "" {
				reference = cleanProof
			}
			if reference != "" {
				rk := adtyWithdrawalReceiptKey(withdrawal.AccountType, withdrawal.AccountNetwork, reference)
				if err := checkAdtyWithdrawalReceiptUniqueTx(tx, withdrawal.AccountType, withdrawal.AccountNetwork, reference, raw.Id); err != nil {
					return err
				}
				receiptKey = &rk
			}
		}
		for _, item := range raw.ToReferralWithdrawalItems() {
			if item.Status != model.ReferralWithdrawalItemStatusFrozen {
				continue
			}
			pendingClaw := normalizeReferralMoney(item.PendingClawbackAmount)
			if !pendingClaw.IsPositive() || item.CommissionId <= 0 {
				continue
			}
			var comm model.ReferralCommission
			if err := tx.Where("id = ?", item.CommissionId).First(&comm).Error; err != nil {
				return err
			}
			extRecovered, _, err := referralCommissionRecoveriesByKindTx(tx, comm.Id)
			if err != nil {
				return err
			}
			if err := recordReferralCommissionRecoveryByKindTx(tx, &comm, adtyReferralCommissionRecoveryKind, extRecovered.Add(pendingClaw), comm.SourceTradeNo); err != nil {
				return err
			}
		}
		amount := withdrawalMovableFrozenTx(raw, account)
		updates := map[string]any{
			"status": model.ReferralWithdrawalStatusPaid, "paid_at": now, "tx_id": cleanTxn,
			"payment_proof_url": cleanProof, "admin_note": truncateText(note, 1000), "paid_by": adminId,
		}
		if receiptKey != nil {
			updates["receipt_key"] = receiptKey
		}
		if err := tx.Model(&model.AdtyWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
			if isAdtyUniqueConflictError(err) {
				return common.NewMessage("This payout reference was already used for another withdrawal")
			}
			return err
		}
		if err := s.markWithdrawalItemsPaidTx(tx, withdrawal.Id); err != nil {
			return err
		}
		if amount.IsPositive() {
			if err := AdjustAccountTx(tx, account, decimal.Zero, decimal.Zero, amount.Neg(), amount, model.ReferralCommissionLedger{
				WithdrawalId: withdrawal.Id, Type: "withdraw_paid", RefType: "withdrawal", RefId: fmt.Sprint(withdrawal.Id),
				ExternalRefId: fmt.Sprintf("paid:%d", withdrawal.Id), Remark: cleanTxn, Operator: fmt.Sprint(adminId),
			}); err != nil {
				return err
			}
		}
		withdrawalCopy = withdrawal
		withdrawalCopy.PaymentTxnNo = cleanTxn
		withdrawalCopy.PaymentProofURL = cleanProof
		return recordReferralAuditTx(tx, "withdrawal_pay", withdrawal.UserId, withdrawal.AffiliateId, adminId, note, ip, ua, nil, map[string]any{"id": withdrawal.Id, "txn": cleanTxn, "proof_url": cleanProof})
	})
	if err == nil {
		sendReferralWithdrawalEmail(withdrawalCopy.UserId, &withdrawalCopy, true, "")
	}
	return err
}
