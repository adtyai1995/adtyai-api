package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"strings"
)

// AdtyManualRefundPayout is the offline payment recorded by authorized staff.
type AdtyManualRefundPayout struct {
	Status   string
	Currency string
	Amount   decimal.Decimal
	PaidAt   int64
	Voucher  string
}

// RecordAdtyTopUpManualRefundPayout records the independent offline payout fact.
// A successful payout does not complete internal bookkeeping, and an internal
// shortfall does not change the authorized amount or mark payout done.
func RecordAdtyTopUpManualRefundPayout(tradeNo, refundID string, operatorID int, idemKey string, payout AdtyManualRefundPayout, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return RecordAdtyTopUpManualRefundPayoutForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, payout)
}

func RecordAdtyTopUpManualRefundPayoutForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string, payout AdtyManualRefundPayout) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepPayout, idemKey)
	if err != nil {
		return nil, err
	}
	status := strings.TrimSpace(payout.Status)
	switch status {
	case AdtyManualRefundPayoutSuccess, AdtyManualRefundPayoutUnknown, AdtyManualRefundPayoutFailed:
	default:
		return nil, common.NewMessage("Invalid payout status")
	}
	currency := strings.TrimSpace(payout.Currency)
	voucher := strings.TrimSpace(payout.Voucher)
	if len(voucher) > 255 || len(currency) > 16 || payout.Amount.IsNegative() {
		return nil, common.NewMessage("Invalid parameters")
	}
	maxDecimal20x8 := decimal.New(1, 12).Sub(decimal.New(1, -8))
	if !payout.Amount.IsZero() && (payout.Amount.GreaterThan(maxDecimal20x8) || !payout.Amount.Equal(payout.Amount.Truncate(8))) {
		return nil, common.NewMessage("Invalid parameters")
	}
	if status == AdtyManualRefundPayoutSuccess {
		if currency == "" || !payout.Amount.IsPositive() || payout.PaidAt <= 0 || voucher == "" {
			return nil, common.NewMessage("Invalid parameters")
		}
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
		// Idempotency & retry semantics (R1-049):
		// - Same idemKey: replay only when parameters match identically, else 409 conflict.
		// - Different idemKey: rejected if already succeeded; allowed as a new payout
		//   attempt when the prior payout outcome was failed or unknown.
		if row.PayoutRecordedAt > 0 {
			if row.PayoutIdemKey == idemKey {
				if row.PayoutStatus != status ||
					row.PayoutCurrency != currency ||
					!row.PayoutAmount.Equal(payout.Amount) ||
					row.PayoutAt != payout.PaidAt ||
					row.PayoutVoucher != voucher ||
					row.PayoutOperatorId != operatorID {
					return ErrAdtyIdempotencyConflict
				}
				occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
				if err != nil {
					return err
				}
				result = adtyManualRefundView(row, occ, nil)
				return nil
			}
			if row.PayoutStatus == AdtyManualRefundPayoutSuccess {
				return ErrAdtyIdempotencyConflict
			}
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if status == AdtyManualRefundPayoutSuccess && ext.PaidAmount.IsPositive() {
			candidate := *row
			candidate.PayoutStatus = status
			candidate.PayoutAmount = payout.Amount
			candidate.PayoutCurrency = currency
			candidateDelta := adtyManualRefundOrderCurrencyDelta(ext, candidate)
			if adtyManualRefundCumulativeOrderCurrencyAmount(ext, rows, row.RefundId, candidateDelta).GreaterThan(ext.PaidAmount) {
				return common.NewMessage("Refund amount exceeds the paid order amount")
			}
		}
		// S+H+U+X <= L must still hold before recording a non-failed payout (R1-004).
		if status != AdtyManualRefundPayoutFailed {
			if row.ReconcileOrphanId > 0 {
				if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
					return err
				}
			}
			occCheck, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			if occCheck.OccupiedQuota > occCheck.FaceQuota {
				return common.NewMessage("Refund amount exceeds the remaining principal")
			}
		}
		// 与申请、完成两处同一道闸：记录打款前必须自己确认这笔单有现金背书。
		// 补丁之前就已经 approved 的行到这里会直接落一个线下付款事实。
		// 幂等重放分支（PayoutRecordedAt > 0）在上面已经 return，不受影响。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		if ext.IsOwnerSelfUse() && status != AdtyManualRefundPayoutFailed {
			if _, err := confirmOwnerRefundBackingTx(tx, ext, row); err != nil {
				return err
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"payout_status":      status,
			"payout_currency":    currency,
			"payout_amount":      payout.Amount,
			"payout_at":          payout.PaidAt,
			"payout_recorded_at": now,
			"payout_voucher":     voucher,
			"payout_operator_id": operatorID,
			"payout_idem_key":    idemKey,
		}).Error; err != nil {
			return err
		}
		if voucher != "" {
			if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Update("refund_proof", voucher).Error; err != nil {
				return err
			}
		}
		row.PayoutStatus, row.PayoutCurrency, row.PayoutAmount = status, currency, payout.Amount
		row.PayoutAt, row.PayoutRecordedAt, row.PayoutVoucher = payout.PaidAt, now, voucher
		row.PayoutOperatorId, row.PayoutIdemKey = operatorID, idemKey
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// CompleteAdtyTopUpManualRefund marks the refund overall complete only after
// apply, approve, internal reclaim, bonus plan, commission plan, and a
// successful offline payout have been persisted. Gift reclaim and commission
// fund movement use completed S, including this refund in the same transaction.
func CompleteAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return CompleteAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func CompleteAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepComplete, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var userID int
	var deducted int64
	var committedTopUp *TopUp
	var committedExt *AdtyTopupOrder
	replay := false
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
		if row.Status == AdtyManualRefundStatusCompleted {
			if (row.CompleteIdemKey != "" && row.CompleteIdemKey != idemKey) || row.CompleteOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			var existing *AdtyBalanceLedger
			if ext.TeamId == 0 {
				existing, err = FindAdtyLedgerByIdemKeyTx(tx, row.CompleteIdemKey)
				if err != nil {
					return err
				}
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occ, existing)
			replay = true
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		// S+H+U+X <= L must still hold at completion time (R1-004).
		hasConfirmedOfflinePayout := row.PayoutRecordedAt > 0 && row.PayoutStatus == AdtyManualRefundPayoutSuccess
		if row.ReconcileOrphanId > 0 && !hasConfirmedOfflinePayout {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		occCheck, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if occCheck.OccupiedQuota > occCheck.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		// 申请阶段的那道闸挡不住「补丁之前就已经 approved」的单：它们仍在流程里，
		// 完成时会直接走到付款。这里必须复核一次，而且要在任何扣减/写账之前。
		// 幂等重放分支在上面已经 return，不会到这里，所以已完成的单不受影响。
		// 本校验不是完成阶段专属：申请、审批、记录打款、完成四个入口各有一份（ISS-R4-0053）。
		if err := adtyEnsureCreditedOrder(topUp, ext); err != nil {
			return err
		}
		var before, checkinQuota int64
		if ext.TeamId == 0 {
			// R2-022 / R3-08: Pre-read commission inviter_id (both subsite and main-site)
			// and lock [invitee, inviter] in strict ascending user_id order to prevent
			// AB-BA deadlocks with commission clawback and referral write transactions.
			var inviterID int
			if ext.SiteId > 0 {
				hasSiteInviteCommTable, err := AdtyTableExists(tx, &AdtySiteInviteCommission{})
				if err != nil {
					return err
				}
				if hasSiteInviteCommTable {
					var commStub AdtySiteInviteCommission
					if err := tx.Select("inviter_id").Where("trade_no = ?", ext.TradeNo).Limit(1).Find(&commStub).Error; err != nil {
						return err
					}
					inviterID = commStub.InviterId
				}
			} else if ext.SiteId == 0 {
				hasRefCommTable, err := AdtyTableExists(tx, &ReferralCommission{})
				if err != nil {
					return err
				}
				if hasRefCommTable {
					var refStub ReferralCommission
					if err := tx.Select("affiliate_user_id").Where("source_type = ? AND source_trade_no = ?", ReferralSourceTopup, ext.TradeNo).Limit(1).Find(&refStub).Error; err != nil {
						return err
					}
					inviterID = refStub.AffiliateUserId
				}
			}
			if inviterID > 0 && inviterID < topUp.UserId {
				var inviter User
				if err := AdtyLockForUpdate(tx).Select("id").First(&inviter, inviterID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			before, checkinQuota, err = lockUserQuotaForRefundTx(tx, topUp.UserId)
			if err != nil {
				return err
			}
			if inviterID > topUp.UserId {
				var inviter User
				if err := AdtyLockForUpdate(tx).Select("id").First(&inviter, inviterID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
		} else {
			var team AdtyTeam
			if err := AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
				return err
			}
			if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
				return err
			}
		}
		if row.ReclaimedAt == 0 {
			return common.NewMessage("Internal principal reclaim has not been recorded")
		}
		if row.BonusAt == 0 {
			return common.NewMessage("Gift reclaim has not been recorded")
		}
		if row.CommissionAt == 0 {
			return common.NewMessage("Commission handling has not been recorded")
		}
		if row.ReconcileOrphanId > 0 {
			if row.PayoutStatus == AdtyManualRefundPayoutUnknown {
				return common.NewMessage("Offline payout has not been confirmed")
			}
		} else if row.PayoutRecordedAt == 0 || row.PayoutStatus != AdtyManualRefundPayoutSuccess {
			return common.NewMessage("Offline payout has not been confirmed")
		}
		var ownerLot *AdtyFundBatch
		if ext.IsOwnerSelfUse() {
			var err error
			ownerLot, err = confirmOwnerRefundBackingTx(tx, ext, row)
			if err != nil {
				return err
			}
		}
		var planned, bonusTaken, bonusShortfall int64
		var ledger *AdtyBalanceLedger
		if ext.TeamId == 0 {
			if !ext.IsOwnerSelfUse() {
				if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
					return err
				}
			}
			if existing, err := FindAdtyLedgerByIdemKeyTx(tx, idemKey); err != nil {
				return err
			} else if existing != nil {
				return ErrAdtyIdempotencyConflict
			}
			planned, err = adtyPlannedBonusQuotaTx(tx, ext, rows, row.RefundId, row.RequestQuota, row.RequestUSD)
			if err != nil {
				return err
			}
			_, remainingBonus, err := adtyOrderLotRemainingTx(tx, topUp.UserId, tradeNo)
			if err != nil {
				return err
			}
			spendable := adtySpendableQuota(before, checkinQuota)
			bonusTaken = planned
			if remainingBonus < bonusTaken {
				bonusTaken = remainingBonus
			}
			if spendable < bonusTaken {
				bonusTaken = spendable
			}
			if bonusTaken < 0 {
				bonusTaken = 0
			}
			bonusShortfall = planned - bonusTaken
			if err := adtyDebitUserQuotaTx(tx, topUp.UserId, bonusTaken); err != nil {
				return err
			}
			if bonusTaken > 0 {
				if taken, err := ReclaimAdtyFundBatchesBySourceTx(tx, topUp.UserId, tradeNo, 0, bonusTaken); err != nil {
					return err
				} else if taken != bonusTaken {
					return common.NewMessage("Gift reclaim could not be applied to this order")
				}
			}
			ledger = adtyManualRefundLedger(topUp.UserId, bonusTaken, before, tradeNo,
				row.Reason+" [manual_bonus="+adtyQuotaUSDString(bonusTaken)+" refund_id="+refundID+"]",
				operatorID, idemKey)
			if err := InsertAdtyLedgerTx(tx, ledger); err != nil {
				return err
			}
		} else {
			for _, other := range rows {
				if other.RefundId != row.RefundId && other.CompleteIdemKey == idemKey {
					return ErrAdtyIdempotencyConflict
				}
			}
		}
		now := common.GetTimestamp()
		newRefundQuota := ext.RefundQuota + row.RequestQuota
		status := topUp.Status
		if newRefundQuota >= ext.FaceQuota() {
			status = TopUpStatusRefunded
		}
		if err := tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Update("status", status).Error; err != nil {
			return err
		}
		// R4-013 / R13-026: Accumulate adty_topup_orders.refund_amount in the order's
		// payment currency via the shared helper used by Apply and RecordPayout.
		refundAmountDelta := adtyManualRefundOrderCurrencyDelta(ext, *row)
		nextRefundAmount := ext.RefundAmount.Add(refundAmountDelta)
		if ext.PaidAmount.IsPositive() && nextRefundAmount.GreaterThan(ext.PaidAmount) {
			return common.NewMessage("Refund amount exceeds the paid order amount")
		}
		if err := tx.Model(&AdtyTopupOrder{}).Where("id = ?", ext.Id).Updates(map[string]any{
			"refunded_at":   now,
			"refund_reason": row.Reason,
			"refund_quota":  newRefundQuota,
			"refund_amount": nextRefundAmount,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(row).Updates(map[string]any{
			"status":                AdtyManualRefundStatusCompleted,
			"bonus_planned_quota":   planned,
			"bonus_deducted_quota":  bonusTaken,
			"bonus_shortfall_quota": bonusShortfall,
			"complete_operator_id":  operatorID,
			"completed_at":          now,
			"complete_idem_key":     idemKey,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusCompleted
		row.BonusPlannedQuota = planned
		row.BonusDeductedQuota, row.BonusShortfallQuota = bonusTaken, bonusShortfall
		row.CompleteOperatorId, row.CompletedAt, row.CompleteIdemKey = operatorID, now, idemKey
		topUp.Status = status
		ext.RefundedAt, ext.RefundReason = now, row.Reason
		ext.RefundQuota, ext.RefundAmount = newRefundQuota, nextRefundAmount
		ext.RefundDeductedQuota = row.DeductedPrincipalQuota + bonusTaken
		ext.RefundBonusQuota = bonusTaken
		if AdtyAfterTopUpRefundedTx != nil {
			if err := AdtyAfterTopUpRefundedTx(tx, topUp, ext); err != nil {
				return err
			}
		}
		if ext.IsOwnerSelfUse() && ownerLot != nil {
			if err := migrateClosedOwnerLotIfUnencumberedTx(tx, ext, ownerLot, row, operatorID, "complete"); err != nil {
				return err
			}
		}
		userID, deducted = topUp.UserId, bonusTaken
		committedTopUp, committedExt = topUp, ext
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, ledger)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !replay && deducted > 0 {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", userID, err.Error()))
			recordWalletCacheReview(userID, -deducted, "manual refund complete", err)
		}
	}
	if !replay && AdtyAfterTopUpRefundCommitted != nil && committedTopUp != nil {
		AdtyAfterTopUpRefundCommitted(committedTopUp, committedExt)
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// TerminateAdtyTopUpManualRefund formally ends a refund after payout failure
// (or before payout confirmation) and releases H/U. Team, owner self-use, and
// ordinary personal customer refunds all atomically reverse any internal
// principal reclaim and symmetric operating wallet movement (R1-006).
func TerminateAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey, note string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return TerminateAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey, note)
}

func TerminateAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey, note string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepTerminate, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var releasedUserID int
	trimmedNote := strings.TrimSpace(note)
	err = DB.Transaction(func(tx *gorm.DB) error {
		_, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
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
		if row.Status == AdtyManualRefundStatusTerminated {
			if (row.TerminateIdemKey != "" && row.TerminateIdemKey != idemKey) ||
				row.TerminateOperatorId != operatorID || row.TerminateNote != trimmedNote {
				return ErrAdtyIdempotencyConflict
			}
			// Older releases closed the refund without reversing the reclaim.
			if ext.TeamId > 0 && row.DeductedPrincipalQuota > 0 {
				if err := releaseAdtyTeamRefundTx(tx, ext, row, operatorID); err != nil {
					return err
				}
			} else if ext.TeamId == 0 && !ext.IsOwnerSelfUse() && row.ReclaimedAt > 0 && row.DeductedPrincipalQuota > 0 {
				restored, err := releaseCustomerManualRefundTx(tx, ext, row, operatorID)
				if err != nil {
					return err
				}
				if restored {
					releasedUserID = row.UserId
				}
			}
			occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occ, nil)
			return nil
		}
		if row.Status == AdtyManualRefundStatusCompleted {
			return common.NewMessage("This refund is already complete")
		}
		if row.PayoutStatus == AdtyManualRefundPayoutSuccess {
			return common.NewMessage("A confirmed offline payout cannot be terminated")
		}
		if row.PayoutStatus == AdtyManualRefundPayoutUnknown {
			return common.NewMessage("An unknown offline payout cannot be terminated before failure is confirmed")
		}
		if row.PayoutRecordedAt > 0 && row.PayoutStatus != AdtyManualRefundPayoutFailed {
			return common.NewMessage("This refund cannot be terminated")
		}
		if ext.TeamId > 0 && row.DeductedPrincipalQuota > 0 {
			if err := releaseAdtyTeamRefundTx(tx, ext, row, operatorID); err != nil {
				return err
			}
		} else if ext.IsOwnerSelfUse() && row.ApprovedAt > 0 {
			if err := releaseOwnerRefundTx(tx, ext, row, operatorID, idemKey); err != nil {
				return err
			}
			if row.ReclaimedAt > 0 {
				releasedUserID = row.UserId
			}
		} else if ext.IsOwnerSelfUse() {
			var owner User
			if err := lockForUpdate(tx).Select("id").First(&owner, ext.UserId).Error; err != nil {
				return err
			}
			var lot AdtyFundBatch
			lres := lockForUpdate(tx).
				Where("user_id = ? AND source = ? AND kind = ? AND site_id = ?", ext.UserId, ext.TradeNo, AdtyFundBatchKindPrincipal, ext.SiteId).
				Limit(1).Find(&lot)
			if lres.Error != nil {
				return lres.Error
			}
			if lres.RowsAffected > 0 {
				if err := migrateClosedOwnerLotIfUnencumberedTx(tx, ext, &lot, row, operatorID, "terminate"); err != nil {
					return err
				}
			}
		} else if ext.TeamId == 0 && !ext.IsOwnerSelfUse() && row.ReclaimedAt > 0 && row.DeductedPrincipalQuota > 0 {
			restored, err := releaseCustomerManualRefundTx(tx, ext, row, operatorID)
			if err != nil {
				return err
			}
			if restored {
				releasedUserID = row.UserId
			}
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"status":                AdtyManualRefundStatusTerminated,
			"terminate_operator_id": operatorID,
			"terminated_at":         now,
			"terminate_idem_key":    idemKey,
			"terminate_note":        trimmedNote,
		}).Error; err != nil {
			return err
		}
		row.Status = AdtyManualRefundStatusTerminated
		row.TerminateOperatorId, row.TerminatedAt, row.TerminateIdemKey = operatorID, now, idemKey
		row.TerminateNote = trimmedNote
		for i := range rows {
			if rows[i].RefundId == row.RefundId {
				rows[i] = *row
			}
		}
		occ, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		result = adtyManualRefundView(row, occ, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if releasedUserID > 0 {
		if err := invalidateUserCache(releasedUserID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", releasedUserID, err.Error()))
			recordWalletCacheReview(releasedUserID, 0, "manual refund terminate", err)
		}
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}
