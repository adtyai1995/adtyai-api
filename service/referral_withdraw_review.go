package service

import (
	"crypto/sha256"
	"fmt"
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
	var ids []int
	if err := tx.Model(&model.ReferralWithdrawalItem{}).
		Where("commission_id IN ? AND status = ?", commissionIDs, model.ReferralWithdrawalItemStatusFrozen).
		Order("withdrawal_id").
		Pluck("withdrawal_id", &ids).Error; err != nil {
		return err
	}
	seen := map[int]struct{}{}
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		var row model.ReferralWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", id).First(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// shrinkFrozenWithdrawalOccupancyTx 按这次实际从冻结余额冲回的金额，缩减待审核提现明细与提现单占用；
// 已审核待打款（approved）提现保留原金额与冻结额，只登记待核验冲回额，在打款或驳回时结算（R1-11）。
// 返回本次已直接从冻结余额缩减的金额，供调用方在重锁账户后扣减。
func shrinkFrozenWithdrawalOccupancyTx(tx *gorm.DB, commissionId int, amount decimal.Decimal) (decimal.Decimal, error) {
	if tx == nil || commissionId <= 0 || !amount.IsPositive() {
		return decimal.Zero, nil
	}
	var items []model.ReferralWithdrawalItem
	if err := model.AdtyLockForUpdate(tx).
		Where("commission_id = ? AND status = ?", commissionId, model.ReferralWithdrawalItemStatusFrozen).
		Order("id").Find(&items).Error; err != nil {
		return decimal.Zero, err
	}
	withdrawalStatus := map[int]string{}
	for _, item := range items {
		if _, seen := withdrawalStatus[item.WithdrawalId]; seen {
			continue
		}
		var w model.ReferralWithdrawal
		if err := tx.Select("id", "status").Where("id = ?", item.WithdrawalId).First(&w).Error; err != nil {
			return decimal.Zero, err
		}
		withdrawalStatus[item.WithdrawalId] = w.Status
	}
	var pendingItems, approvedItems []model.ReferralWithdrawalItem
	for _, item := range items {
		switch withdrawalStatus[item.WithdrawalId] {
		case model.ReferralWithdrawalStatusPending:
			pendingItems = append(pendingItems, item)
		case model.ReferralWithdrawalStatusApproved:
			approvedItems = append(approvedItems, item)
		}
	}
	remaining := amount
	deductedNow := decimal.Zero
	reducedBy := map[int]decimal.Decimal{}
	// Phase 1: shrink or cancel pending withdrawals first before deferring clawback onto approved withdrawals.
	for i := range pendingItems {
		if !remaining.IsPositive() {
			break
		}
		have := normalizeReferralMoney(pendingItems[i].AllocatedAmount)
		if !have.IsPositive() {
			continue
		}
		take := decimal.Min(have, remaining)
		left := normalizeReferralMoney(have.Sub(take))
		updates := map[string]any{"allocated_amount": left}
		if !left.IsPositive() {
			updates["status"] = model.ReferralWithdrawalItemStatusReleased
			updates["allocated_amount"] = decimal.Zero
			updates["pending_clawback_amount"] = decimal.Zero
		}
		if err := tx.Model(&model.ReferralWithdrawalItem{}).Where("id = ?", pendingItems[i].Id).Updates(updates).Error; err != nil {
			return decimal.Zero, err
		}
		if pendingItems[i].CommissionId > 0 && !left.IsPositive() {
			if err := syncCommissionStatusTx(tx, pendingItems[i].CommissionId); err != nil {
				return decimal.Zero, err
			}
		}
		reducedBy[pendingItems[i].WithdrawalId] = reducedBy[pendingItems[i].WithdrawalId].Add(take)
		deductedNow = deductedNow.Add(take)
		remaining = remaining.Sub(take)
	}
	// Phase 2: record any remaining shortfall on approved withdrawals awaiting payout.
	for i := range approvedItems {
		if !remaining.IsPositive() {
			break
		}
		have := normalizeReferralMoney(approvedItems[i].AllocatedAmount)
		alreadyPending := normalizeReferralMoney(approvedItems[i].PendingClawbackAmount)
		availToMark := have.Sub(alreadyPending)
		if !availToMark.IsPositive() {
			continue
		}
		mark := decimal.Min(availToMark, remaining)
		if err := tx.Model(&model.ReferralWithdrawalItem{}).Where("id = ?", approvedItems[i].Id).
			Update("pending_clawback_amount", normalizeReferralMoney(alreadyPending.Add(mark))).Error; err != nil {
			return decimal.Zero, err
		}
		remaining = remaining.Sub(mark)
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
	var withdrawal model.ReferralWithdrawal
	if err := model.AdtyLockForUpdate(tx).Where("id = ?", withdrawalId).First(&withdrawal).Error; err != nil {
		return err
	}
	if withdrawal.Status != model.ReferralWithdrawalStatusPending {
		return nil
	}
	occupied, err := withdrawalFrozenItemTotalTx(tx, withdrawalId)
	if err != nil {
		return err
	}
	amount := normalizeReferralMoney(withdrawal.Amount).Sub(reduced)
	if amount.IsNegative() {
		amount = decimal.Zero
	}
	if occupied.LessThan(amount) {
		amount = occupied
	}
	updates := withdrawalAmountUpdates(&withdrawal, amount)
	netAfter := amount.Sub(normalizeReferralMoney(withdrawal.FeeAmount))
	payoutZero := false
	if withdrawal.AccountType == model.ReferralWithdrawToAlipay {
		cnyStr, _ := updates["cny_amount"].(string)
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
		if err := tx.Model(&model.ReferralWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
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
	return tx.Model(&model.ReferralWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error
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
	net := normalizeReferralMoney(amount.Sub(normalizeReferralMoney(withdrawal.FeeAmount)))
	if net.IsNegative() {
		net = decimal.Zero
	}
	updates := map[string]any{"amount": amount, "net_amount": net}
	if rate, err := decimal.NewFromString(strings.TrimSpace(withdrawal.CNYRate)); err == nil && rate.IsPositive() {
		updates["cny_amount"] = amount.Mul(rate).Round(2).StringFixed(2)
	}
	return updates
}

func withdrawalFrozenItemTotalTx(tx *gorm.DB, withdrawalId int) (decimal.Decimal, error) {
	var items []model.ReferralWithdrawalItem
	if err := tx.Where("withdrawal_id = ? AND status = ?", withdrawalId, model.ReferralWithdrawalItemStatusFrozen).Find(&items).Error; err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for _, item := range items {
		total = total.Add(normalizeReferralMoney(item.AllocatedAmount))
	}
	if total.IsNegative() {
		return decimal.Zero, nil
	}
	return total, nil
}

// withdrawalMovableFrozenTx 是打款或驳回时还可以从这笔提现搬动的冻结额：
// 取当前冻结明细、提现单金额和账户实有冻结里的最小正数。
func withdrawalMovableFrozenTx(tx *gorm.DB, withdrawal *model.ReferralWithdrawal, account *model.ReferralCommissionAccount) (decimal.Decimal, error) {
	if withdrawal == nil {
		return decimal.Zero, nil
	}
	occupied, err := withdrawalFrozenItemTotalTx(tx, withdrawal.Id)
	if err != nil {
		return decimal.Zero, err
	}
	amount := normalizeReferralMoney(withdrawal.Amount)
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
		return decimal.Zero, nil
	}
	return amount, nil
}

// lockWithdrawalCommissionRowsTx 先按佣金 id 锁住这笔提现占用的佣金。
// 退款扣回是先锁佣金，再锁相关提现，再锁账户；打款或驳回保持同一顺序，避免互相锁死。
func lockWithdrawalCommissionRowsTx(tx *gorm.DB, withdrawalId int) error {
	var ids []int
	if err := tx.Model(&model.ReferralWithdrawalItem{}).
		Where("withdrawal_id = ? AND commission_id > 0", withdrawalId).
		Order("commission_id").
		Pluck("commission_id", &ids).Error; err != nil {
		return err
	}
	seen := map[int]struct{}{}
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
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
	if err := model.AdtyLockForUpdate(tx).Where("id = ?", withdrawal.Id).First(withdrawal).Error; err != nil {
		return err
	}
	account, err := lockReferralAccountTx(tx, withdrawal.AffiliateId)
	if err != nil {
		return err
	}
	amount, err := withdrawalMovableFrozenTx(tx, withdrawal, account)
	if err != nil {
		return err
	}
	var frozenItems []model.ReferralWithdrawalItem
	if err := tx.Where("withdrawal_id = ? AND status = ?", withdrawal.Id, model.ReferralWithdrawalItemStatusFrozen).Order("id ASC").Find(&frozenItems).Error; err != nil {
		return err
	}
	var pendingClawItems []model.ReferralWithdrawalItem
	var pendingClawWeights []decimal.Decimal
	pendingClawbackTotal := decimal.Zero
	for _, item := range frozenItems {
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
	if err := tx.Model(&model.ReferralWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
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
					nextBook := decimal.Max(normalizeReferralMoney(comm.CommissionAmount).Sub(share), decimal.Zero)
					if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", comm.Id).Update("commission_amount", normalizeReferralMoney(nextBook)).Error; err != nil {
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
		var peek model.ReferralWithdrawal
		if err := tx.Where("id = ?", withdrawalId).First(&peek).Error; err != nil {
			return err
		}
		// R3-08: Lock target user BEFORE referral commission/withdrawal/account rows.
		if err := CheckReferralAdminTargetUserTx(tx, peek.UserId, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if err := lockWithdrawalCommissionRowsTx(tx, peek.Id); err != nil {
			return err
		}
		var withdrawal model.ReferralWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", withdrawalId).First(&withdrawal).Error; err != nil {
			return err
		}
		if withdrawal.UserId != peek.UserId {
			return common.NewMessage("Withdrawal state changed concurrently, please retry")
		}
		if approve {
			if err := model.RejectRestrictedAdtyFundWrite(tx, model.AdtyFundWrite{SiteID: 0, AccountID: withdrawal.UserId}); err != nil {
				return err
			}
			if withdrawal.Status != model.ReferralWithdrawalStatusPending {
				return common.NewMessage("Only pending withdrawals can be reviewed")
			}
			if !referralWithdrawalHasPositivePayout(&withdrawal) {
				return common.NewMessage("Withdrawal net amount is no longer positive; reject or cancel instead")
			}
			if err := tx.Model(&model.ReferralWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(map[string]any{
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
		var peek model.ReferralWithdrawal
		if err := tx.Where("id = ?", withdrawalId).First(&peek).Error; err != nil {
			return err
		}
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
		// R3-08: Lock target user BEFORE referral commission/withdrawal/account rows.
		if err := CheckReferralAdminTargetUserTx(tx, peek.UserId, adminId, actorRole, denyAdminTarget); err != nil {
			return err
		}
		if err := lockWithdrawalCommissionRowsTx(tx, peek.Id); err != nil {
			return err
		}
		var withdrawal model.ReferralWithdrawal
		if err := model.AdtyLockForUpdate(tx).Where("id = ?", withdrawalId).First(&withdrawal).Error; err != nil {
			return err
		}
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
		var receiptKey *string
		if withdrawal.AccountType == model.ReferralWithdrawToUSDT || withdrawal.AccountType == model.ReferralWithdrawToAlipay {
			reference := cleanTxn
			if reference == "" {
				reference = cleanProof
			}
			if reference != "" {
				rk := fmt.Sprintf("%x", sha256.Sum256([]byte(withdrawal.AccountType+"|"+withdrawal.AccountNetwork+"|"+reference)))
				var dupCount int64
				if err := tx.Model(&model.ReferralWithdrawal{}).Where("receipt_key = ? AND id <> ?", rk, withdrawal.Id).Count(&dupCount).Error; err != nil {
					return err
				}
				if dupCount > 0 {
					return common.NewMessage("This payout reference was already used for another withdrawal")
				}
				receiptKey = &rk
			}
		}
		var frozenItems []model.ReferralWithdrawalItem
		if err := tx.Where("withdrawal_id = ? AND status = ?", withdrawal.Id, model.ReferralWithdrawalItemStatusFrozen).Find(&frozenItems).Error; err != nil {
			return err
		}
		for _, item := range frozenItems {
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
		amount, err := withdrawalMovableFrozenTx(tx, &withdrawal, account)
		if err != nil {
			return err
		}
		updates := map[string]any{
			"status": model.ReferralWithdrawalStatusPaid, "paid_at": now, "payment_txn_no": cleanTxn,
			"payment_proof_url": cleanProof, "admin_note": truncateText(note, 1000), "paid_by": adminId,
		}
		if receiptKey != nil {
			updates["receipt_key"] = receiptKey
		}
		if err := tx.Model(&model.ReferralWithdrawal{}).Where("id = ?", withdrawal.Id).Updates(updates).Error; err != nil {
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
