package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// adtySiteInviteCommissionAfterRefundTx runs inside the top-up refund transaction.
// When converted commission funds are reclaimed back into the site margin wallet
// (refundClawedSiteCommissionToFundingWalletsTx), the caller commits first and
// triggers RefreshAdtySiteAutoTier outside the transaction via
// model.AdtyAfterTopUpRefundCommitted (see service/adty_init.go).
func adtySiteInviteCommissionAfterRefundTx(tx *gorm.DB, ext *model.PaymentOrder) error {
	return adtySiteInviteCommissionReversalTx(tx, ext, model.ReferralReversalSettledConsumeRefund, decimal.Zero)
}

// adtySiteInviteCommissionReversalTx shares the refund transaction machinery
// while allowing a verified external reversal to supply an explicit original
// commission amount instead of deriving a payment-order ratio.
func adtySiteInviteCommissionReversalTx(tx *gorm.DB, ext *model.PaymentOrder, cause model.ReferralReversalCause, wanted decimal.Decimal) error {
	if tx == nil || ext == nil || ext.SiteId <= 0 || strings.TrimSpace(ext.TradeNo) == "" {
		return nil
	}
	if cause != model.ReferralReversalVerifiedProvider && ext.RefundRatio().IsZero() && ext.FaceQuota() > 0 && ext.RefundQuota <= 0 {
		return nil
	}
	// R1-045 / R4-10 global lock order: lock inviter User BEFORE locking all
	// potentially affected AdtySiteInviteCommission rows in ascending id order
	// so auto-canceling a multi-commission pending withdrawal never locks an
	// earlier commission row after holding a later commission + withdrawal lock.
	var stubRaw model.ReferralCommission
	if err := tx.Select("id", "site_id", "affiliate_user_id").Where("program_kind = ? AND source_trade_no = ?", model.ReferralProgramSiteInvite, ext.TradeNo).Limit(1).Find(&stubRaw).Error; err != nil {
		return err
	}
	if stubRaw.Id == 0 {
		return nil
	}
	stub := stubRaw.ToAdtySiteInviteCommission()
	if stub.InviterId > 0 && stub.InviterId != ext.UserId {
		var inviter model.User
		if err := model.AdtyLockForUpdate(tx).Select("id").First(&inviter, stub.InviterId).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	if stub.SiteId > 0 && stub.InviterId > 0 {
		openWDs, err := listSiteInviteWithdrawalsByScopeTx(tx, stub.SiteId, stub.InviterId, model.AdtySiteInviteWithdrawPending, model.AdtySiteInviteWithdrawApproved)
		if err != nil {
			return err
		}
		siblingSet := map[int64]struct{}{}
		for _, w := range openWDs {
			touches := false
			for _, it := range w.Items {
				if it.CommissionId == stub.Id && it.Status == model.AdtySiteInviteWithdrawItemFrozen {
					touches = true
					break
				}
			}
			if !touches {
				continue
			}
			for _, it := range w.Items {
				if it.Status == model.AdtySiteInviteWithdrawItemFrozen && it.CommissionId > 0 {
					siblingSet[it.CommissionId] = struct{}{}
				}
			}
		}
		var preLocked []model.ReferralCommission
		q := model.AdtyLockForUpdate(tx).Where("program_kind = ?", model.ReferralProgramSiteInvite)
		if len(siblingSet) > 0 {
			siblingCommIDs := make([]int64, 0, len(siblingSet))
			for cid := range siblingSet {
				siblingCommIDs = append(siblingCommIDs, cid)
			}
			q = q.Where("id = ? OR (site_id = ? AND affiliate_user_id = ? AND frozen_usd > 0) OR id IN ?",
				stub.Id, stub.SiteId, stub.InviterId, siblingCommIDs)
		} else {
			q = q.Where("id = ? OR (site_id = ? AND affiliate_user_id = ? AND frozen_usd > 0)",
				stub.Id, stub.SiteId, stub.InviterId)
		}
		if err := q.Order("id ASC").Find(&preLocked).Error; err != nil {
			return err
		}
	}
	var rawRow model.ReferralCommission
	lookup := model.AdtyLockForUpdate(tx).Where("program_kind = ? AND source_trade_no = ?", model.ReferralProgramSiteInvite, ext.TradeNo).Limit(1).Find(&rawRow)
	if lookup.Error != nil || lookup.RowsAffected == 0 {
		return lookup.Error
	}
	if cause != model.ReferralReversalVerifiedProvider && (rawRow.Status == model.AdtySiteCommissionClawedBack || rawRow.Status == model.ReferralCommissionStatusVoid) {
		return nil
	}
	row := rawRow.ToAdtySiteInviteCommission()
	thisClaw := model.SiteInviteCommissionThisClaw(row.AmountUSD, row.ClawedUSD, ext.RefundQuota, ext.FaceQuota())
	var authorized, offset decimal.Decimal
	if cause == model.ReferralReversalVerifiedProvider {
		var err error
		cashRoom := decimal.Max(row.AmountUSD.Sub(row.ClawedUSD), decimal.Zero)
		if row.Status == model.ReferralCommissionStatusVoid || row.Status == model.AdtySiteCommissionClawedBack {
			cashRoom = decimal.Zero
		}
		authorized, err = consumeProviderReferralAllowanceTx(tx, &rawRow, wanted)
		if err != nil {
			return err
		}
		thisClaw = decimal.Min(authorized, cashRoom)
		offset = authorized.Sub(thisClaw)
	}
	if !thisClaw.IsPositive() {
		if authorized.IsPositive() {
			if _, _, err := applySiteInviteCrossBucketOffsetTx(tx, row.SiteId, row.InviterId, row.InviteeId, offset.Neg()); err != nil {
				return err
			}
			return recordProviderReferralReversalTx(tx, &rawRow, authorized, offset, decimal.Zero)
		}
		return nil
	}
	withdrawnLive, err := model.SiteInviteCommissionWithdrawnLive(tx, row.Id, row.WithdrawnUSD)
	if err != nil {
		return err
	}
	var releaseAmt, convertedAmt, withdrawnAmt, pendingAmt decimal.Decimal
	if cause == model.ReferralReversalVerifiedProvider {
		releaseAmt, convertedAmt, withdrawnAmt, pendingAmt, _ = model.SiteInviteCommissionReversalParts(row, withdrawnLive, thisClaw, cause)
	} else {
		releaseAmt, convertedAmt, withdrawnAmt, pendingAmt, _ = model.SiteInviteCommissionRefundParts(row, withdrawnLive, ext.RefundQuota, ext.FaceQuota())
	}
	parts := []decimal.Decimal{releaseAmt, convertedAmt, withdrawnAmt, pendingAmt}
	target := row.ClawedUSD.Add(parts[0]).Add(parts[1]).Add(parts[2]).Add(parts[3])
	deferred, err := releaseSiteInviteCommissionFreezeTx(tx, &row, releaseAmt)
	if err != nil {
		return err
	}
	row.PendingPayoutClawUSD = row.PendingPayoutClawUSD.Add(deferred)
	parts[0] = parts[0].Sub(deferred)
	if pendingAmt.IsPositive() {
		row.AppendCoverageCancellation(model.AdtyCommissionCoverageCancellation{
			SiteId:       row.SiteId,
			CommissionId: row.Id,
			ClawedAfter:  target,
			AmountUSD:    pendingAmt,
			CreatedAt:    time.Now().Unix(),
		})
	}
	// R7-006: Pre-lock earnings and margin in canonical order BEFORE any
	// operating-wallet debit in clawConvertedSiteCommissionTx or subsequent
	// gift-guarantee release in adtySiteBonusAfterRefundTx.
	if row.SiteId > 0 && (parts[0].IsPositive() || parts[1].IsPositive()) {
		if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin); err != nil {
			return err
		}
	}
	if parts[0].IsPositive() {
		if err := consumeSiteCommissionHoldTx(tx, &row, parts[0], true, "refund:"+target.String()); err != nil {
			return err
		}
		row.RecoveredUSD = row.RecoveredUSD.Add(parts[0])
	}
	shortfall := decimal.Zero
	if parts[1].IsPositive() {
		unpaid, err := clawConvertedSiteCommissionTx(tx, &row, parts[1], target)
		if err != nil {
			return err
		}
		shortfall = unpaid
		row.ConvertedClawedUSD = row.ConvertedClawedUSD.Add(parts[1])
	}
	if parts[2].IsPositive() {
		key := "commission-recovery:" + row.TradeNo + ":" + target.String()
		recRow := model.FromAdtyCommissionRecovery(model.AdtyCommissionRecovery{
			SiteId: row.SiteId, CommissionId: row.Id, TradeNo: row.TradeNo, AmountUSD: parts[2],
			Kind: "withdrawn", Status: "open", IdempotencyKey: key,
		})
		if err := tx.Create(&recRow).Error; err != nil {
			return err
		}
	}
	if shortfall.IsPositive() {
		key := "commission-recovery-converted:" + row.TradeNo + ":" + target.String()
		recRow := model.FromAdtyCommissionRecovery(model.AdtyCommissionRecovery{
			SiteId: row.SiteId, CommissionId: row.Id, TradeNo: row.TradeNo, AmountUSD: shortfall,
			Kind: "converted", Status: "open", IdempotencyKey: key,
		})
		if err := tx.Create(&recRow).Error; err != nil {
			return err
		}
	}
	row.ClawedUSD = target
	// R1-093: Both withdrawn external recoveries (parts[2]) and unrecoverable
	// converted shortfalls contribute to recovery_usd.
	row.RecoveryUSD = row.RecoveryUSD.Add(shortfall).Add(parts[2])
	updates := map[string]any{
		"pending_payout_claw_usd": row.PendingPayoutClawUSD, "clawed_usd": row.ClawedUSD, "recovered_usd": row.RecoveredUSD, "recovery_usd": row.RecoveryUSD,
		"earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
		"converted_clawed_usd": row.ConvertedClawedUSD, "coverage_cancellations": row.CoverageCancellations,
	}
	if !row.ClawedUSD.LessThan(row.AmountUSD) {
		row.Status = model.AdtySiteCommissionClawedBack
		updates["status"] = row.Status
	}
	if err := tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(updates).Error; err != nil {
		return err
	}
	if cause == model.ReferralReversalVerifiedProvider {
		if _, _, err := applySiteInviteCrossBucketOffsetTx(tx, row.SiteId, row.InviterId, row.InviteeId, offset.Neg()); err != nil {
			return err
		}
		if err := recordProviderReferralReversalTx(tx, &rawRow, authorized, offset, thisClaw); err != nil {
			return err
		}
	}
	if row.Status == model.AdtySiteCommissionClawedBack {
		return resolveClosedSiteCommissionShortfallAnomalyTx(tx, row.SiteId, row.Id, 0, "Commission fully clawed back on refund")
	}
	return nil
}

func splitDecimalByWeights(total decimal.Decimal, weights []decimal.Decimal) []decimal.Decimal {
	return model.SplitDecimalByWeights(total, weights)
}

func clawConvertedSiteCommissionTx(tx *gorm.DB, row *model.AdtySiteInviteCommission, amount, clawedAfter decimal.Decimal) (decimal.Decimal, error) {
	exact := amount.Mul(common.QuotaPerUnitDecimal())
	quota, err := common.WalletQuotaFromDecimalStrict(exact.Floor())
	if err != nil {
		return decimal.Zero, err
	}
	if quota == 0 {
		return amount, nil
	}
	var user model.User
	if err := model.AdtyLockForUpdate(tx).First(&user, row.InviterId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return amount, nil
		}
		return decimal.Zero, err
	}
	found, siteFound, err := reclaimConvertedCommissionFundBatchesTx(tx, row, int64(quota))
	if err != nil {
		return decimal.Zero, err
	}
	if found == 0 {
		return amount, nil
	}
	before, debited, err := model.AdtyDebitUserQuotaTx(tx, row.InviterId, found)
	if err != nil {
		return decimal.Zero, err
	}
	if debited != found {
		return decimal.Zero, model.ErrAdtyFundBatchShortfall
	}
	if debited > 0 {
		key := "sic-claw:" + strconv.FormatInt(row.Id, 10) + ":" + clawedAfter.String()
		if len(key) > 64 {
			return decimal.Zero, common.NewMessage("Invalid parameters")
		}
		if err := model.InsertAdtyLedgerTx(tx, &model.AdtyBalanceLedger{
			UserId: row.InviterId, DeltaQuota: -debited, BalanceBefore: before, BalanceAfter: before - debited,
			Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "site_invite", RefId: row.TradeNo,
			Reason: "site invite commission clawback", IdempotencyKey: &key,
		}); err != nil {
			return decimal.Zero, err
		}
		// R2-022 & R2-024: Return recovered funds to funding wallets (earnings/margin)
		// BEFORE debiting operating (canonical wallet lock order), and only debit
		// operating for batches actually belonging to row.SiteId (never site_id=0
		// batches converted after site close).
		if row.SiteId > 0 {
			debitedUSD := decimal.NewFromInt(debited).Div(common.QuotaPerUnitDecimal())
			if err := refundClawedSiteCommissionToFundingWalletsTx(tx, row, debitedUSD, clawedAfter); err != nil {
				return decimal.Zero, err
			}
			if siteFound > 0 {
				siteClosed, err := adtySiteIsClosedTx(tx, row.SiteId)
				if err != nil {
					return decimal.Zero, err
				}
				if !siteClosed {
					if err := adtyReduceOperatingPrincipalTx(tx, row.SiteId, row.InviterId, siteFound, "site_invite", row.TradeNo, "operating:"+key); err != nil {
						return decimal.Zero, err
					}
				}
			}
		}
	}
	debitedUSD := decimal.NewFromInt(debited).Div(common.QuotaPerUnitDecimal())
	shortfall := amount.Sub(debitedUSD)
	if shortfall.IsNegative() {
		return decimal.Zero, nil
	}
	return shortfall, nil
}

func refundClawedSiteCommissionToFundingWalletsTx(tx *gorm.DB, row *model.AdtySiteInviteCommission, amount, clawedAfter decimal.Decimal) error {
	if tx == nil || row == nil || row.SiteId <= 0 || !amount.IsPositive() {
		return nil
	}
	var deductLedgers []model.AdtySiteWalletLedger
	if err := tx.Select("wallet_kind", "delta", "margin_cycle_after").
		Where("site_id = ? AND type = ? AND ref_type = ? AND ref_id = ? AND delta < 0",
			row.SiteId, "commission_deduct", "site_invite", row.TradeNo).
		Find(&deductLedgers).Error; err != nil {
		return err
	}
	earningsSpent := decimal.Zero
	marginSpent := decimal.Zero
	marginSpentByCycle := map[int64]decimal.Decimal{}
	for _, r := range deductLedgers {
		spent := r.Delta.Neg()
		switch r.WalletKind {
		case model.AdtySiteWalletEarnings:
			earningsSpent = earningsSpent.Add(spent)
		case model.AdtySiteWalletMargin:
			marginSpent = marginSpent.Add(spent)
			if r.MarginCycleAfter != nil && strings.TrimSpace(*r.MarginCycleAfter) != "" {
				var snap adtyMarginCycleSnapshot
				if err := common.Unmarshal([]byte(*r.MarginCycleAfter), &snap); err == nil && snap.CycleNumber > 0 {
					marginSpentByCycle[snap.CycleNumber] = marginSpentByCycle[snap.CycleNumber].Add(spent)
				}
			}
		}
	}
	weights := []decimal.Decimal{earningsSpent, marginSpent}
	if !earningsSpent.IsPositive() && !marginSpent.IsPositive() {
		weights = []decimal.Decimal{amount, decimal.Zero}
	}
	parts := splitDecimalByWeights(amount, weights)
	if parts[1].IsPositive() && !parts[0].IsPositive() && row.SiteId > 0 {
		if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
	}
	kinds := []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin}
	codes := []string{"e", "m"}
	for i, part := range parts {
		if !part.IsPositive() {
			continue
		}
		idemKey := fmt.Sprintf("ccr:%d:%s:%s", row.Id, codes[i], clawedAfter.String())
		if len(idemKey) > 128 {
			idemKey = fmt.Sprintf("ccr:%d:%s:%s", row.Id, codes[i], common.Sha1([]byte(clawedAfter.String())))
		}
		change := AdtySiteWalletChange{
			Type:           "commission_clawback_return",
			RefType:        "site_invite",
			RefID:          row.TradeNo,
			Reason:         "site invite commission clawback return",
			IdempotencyKey: idemKey,
		}
		// R6-17 / R7-04: Release margin cycle_used_usd for funds deducted within
		// the active margin cycle, minus any release already applied by earlier
		// partial refunds on this same order and cycle.
		if kinds[i] == model.AdtySiteWalletMargin && len(marginSpentByCycle) > 0 {
			var marginWallet model.AdtySiteWallet
			lookup := model.AdtyLockForUpdate(tx).Select("id", "cycle_number").
				Where("site_id = ? AND kind = ?", row.SiteId, model.AdtySiteWalletMargin).
				Limit(1).Find(&marginWallet)
			if lookup.Error != nil {
				return lookup.Error
			}
			if lookup.RowsAffected > 0 && marginWallet.CycleNumber > 0 {
				if sameCycleSpent := marginSpentByCycle[marginWallet.CycleNumber]; sameCycleSpent.IsPositive() {
					var returnLedgers []model.AdtySiteWalletLedger
					if err := tx.Select("margin_cycle_before", "margin_cycle_after").
						Where("site_id = ? AND wallet_kind = ? AND type = ? AND ref_type = ? AND ref_id = ? AND delta > 0",
							row.SiteId, model.AdtySiteWalletMargin, "commission_clawback_return", "site_invite", row.TradeNo).
						Find(&returnLedgers).Error; err != nil {
						return err
					}
					alreadyReleased := decimal.Zero
					for _, ret := range returnLedgers {
						if ret.MarginCycleBefore == nil || ret.MarginCycleAfter == nil {
							continue
						}
						var beforeSnap, afterSnap adtyMarginCycleSnapshot
						if err := common.Unmarshal([]byte(*ret.MarginCycleBefore), &beforeSnap); err != nil {
							continue
						}
						if err := common.Unmarshal([]byte(*ret.MarginCycleAfter), &afterSnap); err != nil {
							continue
						}
						if beforeSnap.CycleNumber == marginWallet.CycleNumber && afterSnap.CycleNumber == marginWallet.CycleNumber {
							if released := beforeSnap.UsedUSD.Sub(afterSnap.UsedUSD); released.IsPositive() {
								alreadyReleased = alreadyReleased.Add(released)
							}
						}
					}
					if remaining := sameCycleSpent.Sub(alreadyReleased); remaining.IsPositive() {
						change.ReleaseCycleUsed = decimal.Min(part, remaining)
					}
				}
			}
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, kinds[i], part, change); err != nil {
			return err
		}
	}
	return nil
}

func reclaimConvertedCommissionFundBatchesTx(tx *gorm.DB, row *model.AdtySiteInviteCommission, wanted int64) (total int64, siteTotal int64, err error) {
	var batches []model.AdtyFundBatch
	if err := tx.Select("id", "source", "site_id").
		Where("user_id = ? AND (source LIKE ? OR source LIKE ?)", row.InviterId, fmt.Sprintf("site-comm-cvt:%d:%%", row.Id), fmt.Sprintf("site-comm-wd:%d:%%", row.Id)).
		Order("id").Find(&batches).Error; err != nil {
		return 0, 0, err
	}
	seen := map[string]struct{}{}
	left := wanted
	for _, b := range batches {
		if _, ok := seen[b.Source]; ok {
			continue
		}
		seen[b.Source] = struct{}{}
		got, err := model.ReclaimAdtyFundBatchesBySourceTx(tx, row.InviterId, b.Source, left, 0)
		if err != nil {
			return 0, 0, err
		}
		left -= got
		total += got
		if row.SiteId > 0 && b.SiteId != nil && *b.SiteId == row.SiteId {
			siteTotal += got
		}
		if left == 0 {
			return total, siteTotal, nil
		}
	}
	// Older balance transfers shared a lot across several commissions. Subtract
	// provable sibling clawbacks on the same withdrawal so the 2nd..Nth zero-spend
	// refunds are not masked behind the original combined lot size (R4-12 parity).
	var paidBalWDs []model.AdtyWithdrawal
	if err := tx.Select("id", "method", "items").
		Where("domain = ? AND site_id = ? AND user_id = ? AND status = ?",
			model.AdtyWithdrawalDomainSiteInvite, row.SiteId, row.InviterId, model.AdtySiteInviteWithdrawPaid).
		Find(&paidBalWDs).Error; err != nil {
		return 0, 0, err
	}
	for _, wd := range paidBalWDs {
		var matchedItems []model.AdtyWithdrawalItemEntry
		for _, it := range wd.Items {
			if it.CommissionId == row.Id && it.Status == model.AdtySiteInviteWithdrawItemPaid {
				matchedItems = append(matchedItems, it)
			}
		}
		for _, item := range matchedItems {
			source := fmt.Sprintf("site-invite-wd:%d", wd.Id)
			var lot model.AdtyFundBatch
			res := tx.Where("user_id = ? AND source = ? AND kind = ?", row.InviterId, source, model.AdtyFundBatchKindPrincipal).Limit(1).Find(&lot)
			if res.Error != nil {
				return 0, 0, res.Error
			}
			if res.RowsAffected == 0 || lot.Remaining <= 0 {
				continue
			}
			own, err := adtyCommissionAmountToQuota(item.AmountUSD)
			if err != nil {
				return 0, 0, err
			}
			var siblingItems []model.AdtyWithdrawalItemEntry
			for _, it := range wd.Items {
				if it.CommissionId > 0 && it.CommissionId != row.Id && it.Status == model.AdtySiteInviteWithdrawItemPaid {
					siblingItems = append(siblingItems, it)
				}
			}
			var siblingCommIDs []int64
			var allocThisByComm, allocOthersByComm, totalClawedByComm map[int64]int64
			if len(siblingItems) > 0 {
				hasLedgerTable, tblErr := model.AdtyTableExists(tx, &model.AdtyBalanceLedger{})
				if tblErr != nil {
					return 0, 0, tblErr
				}
				if hasLedgerTable {
					allocThisByComm = make(map[int64]int64, len(siblingItems))
					siblingCommIDs = make([]int64, 0, len(siblingItems))
					sibSet := make(map[int64]struct{}, len(siblingItems))
					for _, sib := range siblingItems {
						q, qErr := adtyCommissionAmountToQuota(sib.AmountUSD)
						if qErr != nil {
							return 0, 0, qErr
						}
						if _, exists := allocThisByComm[sib.CommissionId]; !exists {
							siblingCommIDs = append(siblingCommIDs, sib.CommissionId)
							sibSet[sib.CommissionId] = struct{}{}
						}
						allocThisByComm[sib.CommissionId] += q
					}
					allocOthersByComm = make(map[int64]int64, len(siblingCommIDs))
					for _, otherWD := range paidBalWDs {
						if otherWD.Id == wd.Id || otherWD.Method != "balance" {
							continue
						}
						for _, oi := range otherWD.Items {
							if oi.Status != model.AdtySiteInviteWithdrawItemPaid {
								continue
							}
							if _, ok := sibSet[oi.CommissionId]; !ok {
								continue
							}
							q, qErr := adtyCommissionAmountToQuota(oi.AmountUSD)
							if qErr != nil {
								return 0, 0, qErr
							}
							allocOthersByComm[oi.CommissionId] += q
						}
					}
					for _, cid := range siblingCommIDs {
						var directOrig int64
						if err := tx.Model(&model.AdtyFundBatch{}).
							Select("COALESCE(SUM(original), 0)").
							Where("user_id = ? AND source LIKE ?", row.InviterId, fmt.Sprintf("site-comm-cvt:%d:%%", cid)).
							Scan(&directOrig).Error; err != nil {
							return 0, 0, err
						}
						allocOthersByComm[cid] += directOrig
					}
					var siblingComms []model.ReferralCommission
					if err := tx.Select("id", "source_trade_no").Where("program_kind = ? AND id IN ?", model.ReferralProgramSiteInvite, siblingCommIDs).Find(&siblingComms).Error; err != nil {
						return 0, 0, err
					}
					commIDByTradeNo := make(map[string]int64, len(siblingComms))
					refTradeNos := make([]string, 0, len(siblingComms))
					for _, sc := range siblingComms {
						if sc.SourceTradeNo != "" {
							commIDByTradeNo[sc.SourceTradeNo] = int64(sc.Id)
							refTradeNos = append(refTradeNos, sc.SourceTradeNo)
						}
					}
					totalClawedByComm = make(map[int64]int64, len(refTradeNos))
					clawByRef, clawErr := adtyQueryCommissionClawbackByRefIDTx(tx, row.InviterId, "site_invite", refTradeNos)
					if clawErr != nil {
						return 0, 0, clawErr
					}
					for refID, clawTotal := range clawByRef {
						if cid, ok := commIDByTradeNo[refID]; ok {
							totalClawedByComm[cid] = clawTotal
						}
					}
				}
			}
			provable := adtyCommissionProvableMergedLotReclaim(
				lot.Original, lot.Remaining, own,
				siblingCommIDs, allocThisByComm, allocOthersByComm, totalClawedByComm,
			)
			if provable <= 0 {
				continue
			}
			got, err := model.ReclaimAdtyFundBatchesBySourceTx(tx, row.InviterId, source, min(provable, left), 0)
			if err != nil {
				return 0, 0, err
			}
			left -= got
			total += got
			if row.SiteId > 0 && lot.SiteId != nil && *lot.SiteId == row.SiteId {
				siteTotal += got
			}
			if left == 0 {
				break
			}
		}
		if left == 0 {
			break
		}
	}
	return total, siteTotal, nil
}

func adtySiteIsClosedTx(tx *gorm.DB, siteID int) (bool, error) {
	if tx == nil || siteID <= 0 {
		return true, nil
	}
	var site model.AdtySite
	res := tx.Select("id", "status").Where("id = ?", siteID).Limit(1).Find(&site)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		return true, nil
	}
	return site.Status == model.AdtySiteStatusClosed, nil
}

// consumeSiteCommissionHoldTx settles a frozen hold. release returns it to the
// original wallet. A deduction removes it from that wallet.
func consumeSiteCommissionHoldTx(tx *gorm.DB, row *model.AdtySiteInviteCommission, amount decimal.Decimal, release bool, idemBase string) error {
	return consumeSiteCommissionHoldWithTypeTx(tx, row, amount, release, "commission_deduct", idemBase)
}

func consumeSiteCommissionHoldWithTypeTx(tx *gorm.DB, row *model.AdtySiteInviteCommission, amount decimal.Decimal, release bool, deductType, idemBase string) error {
	if !amount.IsPositive() {
		return nil
	}
	if strings.TrimSpace(deductType) == "" {
		deductType = "commission_deduct"
	}
	holds := []decimal.Decimal{row.EarningsHoldUSD, row.MarginHoldUSD}
	parts := splitDecimalByWeights(amount, holds)
	settled := decimal.Zero
	for _, part := range parts {
		settled = settled.Add(part)
	}
	if settled.LessThan(amount) {
		return common.NewMessage("Not enough withdrawable commission")
	}
	if parts[1].IsPositive() && !parts[0].IsPositive() && row.SiteId > 0 {
		if err := preLockAdtySiteWalletsTx(tx, row.SiteId, model.AdtySiteWalletEarnings); err != nil {
			return err
		}
	}
	kinds := []string{model.AdtySiteWalletEarnings, model.AdtySiteWalletMargin}
	codes := []string{"e", "m"}
	prefix := "cd"
	if release {
		prefix = "cr"
	}
	changed := false
	for i, part := range parts {
		if !part.IsPositive() {
			continue
		}
		key := prefix + ":" + strconv.FormatInt(row.Id, 10) + ":" + codes[i] + ":" + idemBase
		if len(key) > 128 {
			return common.NewMessage("Invalid parameters")
		}
		var existing model.AdtySiteWalletLedger
		lookup := tx.Where("idempotency_key = ?", key).Limit(1).Find(&existing)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected > 0 {
			return model.ErrAdtyIdempotencyConflict
		}
		change := AdtySiteWalletChange{
			Type: "commission_release", RefType: "site_invite", RefID: row.TradeNo, IdempotencyKey: key, HoldDelta: part.Neg(),
		}
		delta := decimal.Zero
		if !release {
			change.Type = deductType
			delta = part.Neg()
		}
		if _, err := applyAdtySiteWalletChangeTx(tx, row.SiteId, kinds[i], delta, change); err != nil {
			return err
		}
		if i == 0 {
			row.EarningsHoldUSD = row.EarningsHoldUSD.Sub(part)
		} else {
			row.MarginHoldUSD = row.MarginHoldUSD.Sub(part)
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return tx.Model(&model.ReferralCommission{}).Where("id = ?", row.Id).Updates(map[string]any{
		"earnings_hold_usd": row.EarningsHoldUSD, "margin_hold_usd": row.MarginHoldUSD,
	}).Error
}

// refreshAdtySiteAutoTierAfterMarginChange re-evaluates automatic site tier
// outside a committed margin-wallet debit or refund transaction, logging errors
// without rolling back the already-committed business operation.
func refreshAdtySiteAutoTierAfterMarginChange(siteID int, reason string) {
	if siteID <= 0 || model.DB == nil {
		return
	}
	if _, err := RefreshAdtySiteAutoTier(siteID, time.Now().Unix()); err != nil {
		common.SysLog(common.LogText("site tier: refresh after %s site %d: %s", reason, siteID, err.Error()))
	}
}
