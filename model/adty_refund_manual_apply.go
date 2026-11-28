package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"strings"
)

func attachAdtyManualRefundFacts(result *AdtyManualRefundResult, tradeNo string, requestUSD decimal.Decimal) error {
	facts, err := LoadAdtyRefundPageFacts(tradeNo, requestUSD)
	if err != nil {
		return err
	}
	result.Facts = facts
	if facts != nil {
		result.Commission = facts.Commission
		if result.Occupancy == nil {
			result.Occupancy = facts.Occupancy
		}
	}
	return nil
}

func adtyManualRefundView(refund *AdtyManualRefund, occupancy *AdtyManualRefundOccupancy, ledger *AdtyBalanceLedger) *AdtyManualRefundResult {
	return &AdtyManualRefundResult{Refund: refund, Occupancy: occupancy, Ledger: ledger}
}

// adtyManualRefundOrderCurrencyDelta returns the amount in the order's payment
// currency that a manual refund row will add to adty_topup_orders.refund_amount
// upon completion. Same-currency confirmed offline payouts use PayoutAmount;
// cross-currency payouts, orphan reconciliations, and pending applications fall
// back to the pro-rata order-currency reference amount.
func adtyManualRefundOrderCurrencyDelta(ext *AdtyTopupOrder, row AdtyManualRefund) decimal.Decimal {
	if ext == nil || !ext.PaidAmount.IsPositive() {
		return decimal.Zero
	}
	if row.PayoutStatus == AdtyManualRefundPayoutSuccess && row.PayoutAmount.IsPositive() && strings.EqualFold(row.PayoutCurrency, ext.refundCurrency()) {
		return row.PayoutAmount
	}
	return adtyRefundAmount(ext, row.RequestQuota, ext.FaceQuota())
}

// adtyManualRefundCumulativeOrderCurrencyAmount sums completed refund_amount,
// extraDelta for the candidate refund being evaluated, and every other active
// (non-completed, non-terminated) sibling refund row in the order's payment
// currency so Apply and RecordPayout cannot accept combinations that fail at Complete.
func adtyManualRefundCumulativeOrderCurrencyAmount(ext *AdtyTopupOrder, rows []AdtyManualRefund, excludeRefundID string, extraDelta decimal.Decimal) decimal.Decimal {
	if ext == nil {
		return extraDelta
	}
	total := ext.RefundAmount.Add(extraDelta)
	for _, other := range rows {
		if other.RefundId == excludeRefundID ||
			other.Status == AdtyManualRefundStatusCompleted ||
			other.Status == AdtyManualRefundStatusTerminated {
			continue
		}
		total = total.Add(adtyManualRefundOrderCurrencyDelta(ext, other))
	}
	return total
}

func adtyNormalizeRefundID(refundID string) (string, error) {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" || len(refundID) > 64 {
		return "", common.NewMessage("Invalid idempotency key")
	}
	return refundID, nil
}

func adtyNormalizeStepIdemKey(refundID, step, idemKey string) (string, error) {
	idemKey = strings.TrimSpace(idemKey)
	if idemKey == "" {
		idemKey = refundID + ":" + step
	}
	if len(idemKey) > 64 {
		return "", common.NewMessage("Invalid idempotency key")
	}
	return idemKey, nil
}

func adtyOrderLotRemainingTx(tx *gorm.DB, userID int, tradeNo string) (principal, bonus int64, err error) {
	if err := adtyRequireFundBatchTable(tx); err != nil {
		return 0, 0, err
	}
	var lots []AdtyFundBatch
	if err := tx.Where("user_id = ? AND source = ?", userID, tradeNo).Find(&lots).Error; err != nil {
		return 0, 0, err
	}
	heldByBatch, err := outstandingAdtyFundAllocationByBatchTx(tx, userID)
	if err != nil {
		return 0, 0, err
	}
	for _, lot := range lots {
		avail := lot.Remaining - heldByBatch[lot.Id]
		if avail <= 0 {
			continue
		}
		switch lot.Kind {
		case AdtyFundBatchKindPrincipal:
			principal += avail
		case AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus:
			bonus += avail
		}
	}
	return principal, bonus, nil
}

// HasActiveManualRefundOccupancyTx reports whether the order has any manual
// refund row occupying H (in-progress) or U (unknown payout) quota.
func HasActiveManualRefundOccupancyTx(tx *gorm.DB, tradeNo string) (bool, error) {
	if tx == nil || tradeNo == "" {
		return false, nil
	}
	hasManualRefundTable, err := AdtyTableExists(tx, &AdtyManualRefund{})
	if err != nil {
		return false, err
	}
	if !hasManualRefundTable {
		return false, nil
	}
	var rows []AdtyManualRefund
	if err := AdtyLockForUpdate(tx).Where("trade_no = ?", tradeNo).Find(&rows).Error; err != nil {
		return false, err
	}
	held, unknown := adtySumManualRefundOccupancy(rows)
	return held > 0 || unknown > 0, nil
}

func adtySpendableQuota(before, checkinQuota int64) int64 {
	spendable := before - checkinQuota
	if spendable < 0 {
		return 0
	}
	return spendable
}

func adtyDebitUserQuotaTx(tx *gorm.DB, userID int, deducted int64) error {
	if deducted <= 0 {
		return nil
	}
	res := tx.Model(&User{}).
		Where("id = ? AND quota + quota_pending >= ?", userID, deducted).
		Update("quota", gorm.Expr("quota - ?", deducted))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return common.NewMessage("Insufficient user quota")
	}
	return clampCheckinQuotaDB(tx, userID)
}

func adtyManualRefundLedger(userID int, deducted, before int64, typRef, reason string, operatorID int, key string) *AdtyBalanceLedger {
	ledgerKey := key
	return &AdtyBalanceLedger{
		UserId: userID, DeltaQuota: -deducted, BalanceBefore: before, BalanceAfter: before - deducted,
		Type: AdtyLedgerTypeRefund, RefType: "topup", RefId: typRef,
		Reason: reason, OperatorId: operatorID, IdempotencyKey: &ledgerKey,
	}
}

func adtyEnsureCreditedOrder(topUp *TopUp, ext *AdtyTopupOrder) error {
	if topUp.Status != common.TopUpStatusSuccess && topUp.Status != TopUpStatusRefunded {
		return common.NewMessage("Only credited orders can be refunded")
	}
	// 人工退款的职责是「把收到过的钱退回去」，不是修正入账。
	// 兑换码订单和无实付金额的入账属于非现金权益入账，钱从未进入平台账户；
	// 外部现金充值的团队订单可按实付本金走人工退款并从团队共享余额回收。
	if ext == nil {
		return ErrAdtyRefundNotCashBacked
	}
	if ext.IsOwnerMargin() {
		return common.NewMessage("Margin top-up orders cannot be refunded through customer refund")
	}
	if ext.Provider == AdtyVoucherProvider {
		return ErrAdtyRefundNotCashBacked
	}
	if !ext.PayAmount.IsPositive() {
		// 没有收款金额的订单不能退现金，这条兜住遗漏的其它非现金来源。
		return ErrAdtyRefundNotCashBacked
	}
	return nil
}

// ErrAdtyRefundNotCashBacked 表示这笔订单不是用收到过的现金入账的（如兑换码等非现金入账），
// 因此不能走人工现金退款。
var ErrAdtyRefundNotCashBacked = common.NewMessage("This order was credited without a cash payment and cannot be refunded in cash")

func adtyRequireApprovedManualRefund(row *AdtyManualRefund) error {
	if row.Status == AdtyManualRefundStatusTerminated {
		return common.NewMessage("This refund has been terminated")
	}
	if row.Status == AdtyManualRefundStatusCompleted {
		return common.NewMessage("This refund is already complete")
	}
	if row.ApprovedAt == 0 {
		return common.NewMessage("This refund has not been approved")
	}
	return nil
}

// ApplyAdtyTopUpManualRefund files a manual refund application. The authorized
// amount occupies H and is capped by S+H+U+r ≤ L. It does not debit the wallet,
// reclaim gift, handle commission, or record an offline payout.
func ApplyAdtyTopUpManualRefund(tradeNo, reason string, operatorID int, refundID string, requestUSD decimal.Decimal, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApplyAdtyTopUpManualRefundForOrphan(tradeNo, reason, operatorID, refundID, requestUSD, 0, ownerSiteID...)
}

// ApplyAdtyTopUpManualRefundForOrphan files a manual refund application and,
// when reconcileOrphanID > 0 (platform operators only), binds it to a specific
// pending_review external-reversal orphan so internal bookkeeping can complete
// without double-counting that orphan's X offset or requiring a second payout (R8-009).
func ApplyAdtyTopUpManualRefundForOrphan(tradeNo, reason string, operatorID int, refundID string, requestUSD decimal.Decimal, reconcileOrphanID int64, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApplyAdtyTopUpManualRefundForActor(tradeNo, reason, adtyRefundActorFromScope(operatorID, ownerSiteID), refundID, requestUSD, reconcileOrphanID)
}

func ApplyAdtyTopUpManualRefundForActor(tradeNo, reason string, actor AdtyRefundActor, refundID string, requestUSD decimal.Decimal, reconcileOrphanID int64) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, common.NewMessage("A refund reason is required")
	}
	if reconcileOrphanID < 0 || (reconcileOrphanID > 0 && actor.OwnerSiteID != 0) {
		return nil, common.NewMessage("Invalid parameters")
	}
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		existing, err := adtyFindManualRefundByIDTx(tx, refundID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.TradeNo != tradeNo || !existing.RequestUSD.Equal(requestUSD) || existing.Reason != reason || existing.ApplyOperatorId != operatorID || existing.ReconcileOrphanId != reconcileOrphanID {
				return ErrAdtyIdempotencyConflict
			}
			rows, err := lockAdtyManualRefundsTx(tx, tradeNo)
			if err != nil {
				return err
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(existing, occ, nil)
			return nil
		}
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		rows, err := lockAdtyManualRefundsTx(tx, tradeNo)
		if err != nil {
			return err
		}
		var availOrphanCap int64
		if reconcileOrphanID > 0 {
			if actor.Role > 0 && actor.Role != common.RoleRootUser && ext.SiteId != 0 {
				return ErrUserQuotaPermission
			}
			availOrphanCap, err = adtyValidateReconcileOrphanTx(tx, ext, rows, refundID, reconcileOrphanID, 0)
			if err != nil {
				return err
			}
		}
		occupancy, err := adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, 0, reconcileOrphanID, availOrphanCap)
		if err != nil {
			return err
		}
		requestQuota, err := ManualRefundUSDQuota(ext.FaceUSD, decimal.NewFromInt(occupancy.OccupiedQuota).Div(common.QuotaPerUnitDecimal()), requestUSD)
		if err != nil {
			return err
		}
		if reconcileOrphanID > 0 && requestQuota > availOrphanCap {
			return common.NewMessage("Refund amount exceeds the verified external reversal amount")
		}
		afterOcc, err := adtyComputeManualRefundOccupancyWithExtraReconcileTx(tx, ext, rows, requestQuota, reconcileOrphanID, requestQuota)
		if err != nil {
			return err
		}
		if requestQuota > occupancy.RemainingQuota || afterOcc.OccupiedQuota > afterOcc.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		if ext.PaidAmount.IsPositive() {
			candidateDelta := adtyManualRefundOrderCurrencyDelta(ext, AdtyManualRefund{
				RequestQuota: requestQuota,
				RequestUSD:   requestUSD,
			})
			if adtyManualRefundCumulativeOrderCurrencyAmount(ext, rows, "", candidateDelta).GreaterThan(ext.PaidAmount) {
				return common.NewMessage("Refund amount exceeds the paid order amount")
			}
		}
		if ext.IsOwnerSelfUse() {
			balance, checkin, err := lockUserQuotaForRefundTx(tx, ext.UserId)
			if err != nil {
				return err
			}
			_, available, err := ownerRefundCapacity(tx, ext, adtySpendableQuota(balance, checkin))
			if err != nil {
				return err
			}
			if requestQuota > ownerRefundApplicationLimit(available, occupancy, rows) || !requestUSD.Mul(common.QuotaPerUnitDecimal()).Equal(decimal.NewFromInt(requestQuota)) {
				return ownerRefundQuotaError()
			}
		}
		now := common.GetTimestamp()
		row := &AdtyManualRefund{
			RefundId:          refundID,
			TradeNo:           tradeNo,
			UserId:            topUp.UserId,
			SiteId:            ext.SiteId,
			Status:            AdtyManualRefundStatusSubmitted,
			RequestUSD:        requestUSD,
			RequestQuota:      requestQuota,
			Reason:            reason,
			ForeignReference:  adtyRefundAmount(ext, requestQuota, ext.FaceQuota()),
			ReconcileOrphanId: reconcileOrphanID,
			ApplyOperatorId:   operatorID,
			AppliedAt:         now,
			ApplyIdemKey:      refundID,
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		result = adtyManualRefundView(row, afterOcc, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero); err != nil {
		return nil, err
	}
	return result, nil
}

// ApproveAdtyTopUpManualRefund authorizes a submitted refund. Occupancy stays in H/U.
func ApproveAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey, note string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ApproveAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, note)
}

func ApproveAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey, note string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepApprove, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		row, rows, err := lockAdtyManualRefundByIDTx(tx, tradeNo, refundID)
		if err != nil {
			return err
		}
		if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
			return err
		}
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		trimmedNote := strings.TrimSpace(note)
		if row.ApprovedAt > 0 {
			if (row.ApproveIdemKey != "" && row.ApproveIdemKey != idemKey) ||
				row.ApproveOperatorId != operatorID || row.ApproveNote != trimmedNote {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if row.Status != AdtyManualRefundStatusSubmitted {
			return common.NewMessage("This refund cannot be approved")
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		// S+H+U+X <= L must still hold at approval time (R1-004).
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		// 与申请、完成两处同一道闸：审批推进前必须自己确认这笔单有现金背书。
		// 补丁之前就已经 submitted 的行绕过了申请阶段的门，只能在这里拦。
		// 幂等重放分支在上面已经 return，已审批的单不受影响。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		if ext.IsOwnerSelfUse() {
			if err := reserveOwnerRefundTx(tx, ext, row); err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"status":              AdtyManualRefundStatusApproved,
			"approve_operator_id": operatorID,
			"approved_at":         now,
			"approve_idem_key":    idemKey,
			"approve_note":        trimmedNote,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusApproved
		row.ApproveOperatorId, row.ApprovedAt, row.ApproveIdemKey = operatorID, now, idemKey
		row.ApproveNote = trimmedNote
		result = adtyManualRefundView(row, occupancy, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}
