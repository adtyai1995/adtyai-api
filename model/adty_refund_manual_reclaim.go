package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ReclaimAdtyTopUpManualRefund records internal principal reclaim. Customer
// refunds record a shortage as 人工处理差额. Owner self-use refunds require the
// exact approved share in full and cannot record a shortage or use other lots.
func ReclaimAdtyTopUpManualRefund(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return ReclaimAdtyTopUpManualRefundForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func ReclaimAdtyTopUpManualRefundForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepReclaim, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
	var userID int
	var deducted int64
	replay := false
	err = DB.Transaction(func(tx *gorm.DB) error {
		topUp, ext, err := lockAdtyRefundOrderForActorTx(tx, tradeNo, actor)
		if err != nil {
			return err
		}
		if ext.TeamId > 0 {
			var err error
			result, replay, err = adtyReclaimTeamManualRefundTx(tx, ext, refundID, actor, idemKey)
			return err
		}
		before, checkinQuota, err := lockUserQuotaForRefundTx(tx, topUp.UserId)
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
		if row.ReclaimedAt > 0 {
			if (row.ReclaimIdemKey != "" && row.ReclaimIdemKey != idemKey) || row.ReclaimOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			existing, err := FindAdtyLedgerByIdemKeyTx(tx, row.ReclaimIdemKey)
			if err != nil {
				return err
			}
			result = adtyManualRefundView(row, occupancy, existing)
			replay = true
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		if existing, err := FindAdtyLedgerByIdemKeyTx(tx, idemKey); err != nil {
			return err
		} else if existing != nil {
			return ErrAdtyIdempotencyConflict
		}
		spendable := adtySpendableQuota(before, checkinQuota)
		remainingPrincipal, reclaimable := row.RequestQuota, row.RequestQuota
		if ext.IsOwnerSelfUse() {
			if err := reclaimOwnerRefundTx(tx, ext, row, spendable, operatorID); err != nil {
				return err
			}
		} else {
			if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
				return err
			}
			remainingPrincipal, _, err = adtyOrderLotRemainingTx(tx, topUp.UserId, tradeNo)
			if err != nil {
				return err
			}
			reclaimable = max(0, min(remainingPrincipal, spendable, row.RequestQuota))
			if taken, err := ReclaimAdtyFundBatchesBySourceTx(tx, topUp.UserId, tradeNo, reclaimable, 0); err != nil {
				return err
			} else if taken != reclaimable {
				return common.NewMessage("Internal principal reclaim could not be applied to this order")
			}
			// Ordinary personal subsite customer principal reclaim must debit the
			// subsite's operating wallet atomically in the same transaction (R1-005).
			if ext.SiteId > 0 && reclaimable > 0 {
				if err := moveCustomerRefundOperatingTx(tx, ext, row, reclaimable, operatorID, false); err != nil {
					return err
				}
			}
		}
		if err := adtyDebitUserQuotaTx(tx, topUp.UserId, reclaimable); err != nil {
			return err
		}
		consumed := max(0, row.RequestQuota-remainingPrincipal)
		shortfall := row.RequestQuota - reclaimable
		ledger := adtyManualRefundLedger(topUp.UserId, reclaimable, before, tradeNo,
			row.Reason+" [manual_usd="+row.RequestUSD.String()+" shortfall="+adtyQuotaUSDString(shortfall)+" refund_id="+refundID+"]",
			operatorID, idemKey)
		if err := InsertAdtyLedgerTx(tx, ledger); err != nil {
			return err
		}
		if err := adtySaveManualRefundReclaimTx(tx, row, operatorID, idemKey, remainingPrincipal, reclaimable, consumed, shortfall); err != nil {
			return err
		}
		userID, deducted = topUp.UserId, reclaimable
		result = adtyManualRefundView(row, occupancy, ledger)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !replay && deducted > 0 {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError(common.LogText("refund cache update failed user_id=%d: %s", userID, err.Error()))
			recordWalletCacheReview(userID, -deducted, "manual refund reclaim", err)
		}
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

func adtySaveManualRefundReclaimTx(tx *gorm.DB, row *AdtyManualRefund, operatorID int, idemKey string, reclaimablePrincipal, reclaimable, consumed, shortfall int64) error {
	now := common.GetTimestamp()
	shortfallUSD := decimal.NewFromInt(shortfall).Div(common.QuotaPerUnitDecimal())
	if err := tx.Model(row).Updates(map[string]any{
		"reclaim_operator_id":         operatorID,
		"reclaimed_at":                now,
		"reclaim_idem_key":            idemKey,
		"reclaimable_principal_quota": reclaimablePrincipal,
		"deducted_principal_quota":    reclaimable,
		"consumed_principal_quota":    consumed,
		"shortfall_quota":             shortfall,
		"shortfall_usd":               shortfallUSD,
	}).Error; err != nil {
		return err
	}
	row.ReclaimOperatorId, row.ReclaimedAt, row.ReclaimIdemKey = operatorID, now, idemKey
	row.ReclaimablePrincipalQuota, row.DeductedPrincipalQuota = reclaimablePrincipal, reclaimable
	row.ConsumedPrincipalQuota, row.ShortfallQuota = consumed, shortfall
	row.ShortfallUSD = shortfallUSD
	return nil
}

func adtyReclaimTeamManualRefundTx(tx *gorm.DB, ext *AdtyTopupOrder, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, bool, error) {
	operatorID := actor.OperatorID
	var team AdtyTeam
	if err := AdtyLockForUpdate(tx).First(&team, ext.TeamId).Error; err != nil {
		return nil, false, err
	}
	row, rows, err := lockAdtyManualRefundByIDTx(tx, ext.TradeNo, refundID)
	if err != nil {
		return nil, false, err
	}
	if err := adtyCheckManualRefundReconcileActor(row, ext, actor); err != nil {
		return nil, false, err
	}
	occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
	if err != nil {
		return nil, false, err
	}
	if row.ReclaimedAt > 0 {
		if (row.ReclaimIdemKey != "" && row.ReclaimIdemKey != idemKey) || row.ReclaimOperatorId != operatorID {
			return nil, false, ErrAdtyIdempotencyConflict
		}
		return adtyManualRefundView(row, occupancy, nil), true, nil
	}
	if err := adtyRequireApprovedManualRefund(row); err != nil {
		return nil, false, err
	}
	if err := RejectRestrictedAdtyFundWrite(tx, AdtyFundWrite{SiteID: ext.SiteId, AccountID: ext.UserId, OrderRef: ext.TradeNo}); err != nil {
		return nil, false, err
	}
	if row.ReconcileOrphanId > 0 {
		if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
			return nil, false, err
		}
	}
	if occupancy.OccupiedQuota > occupancy.FaceQuota {
		return nil, false, common.NewMessage("Refund amount exceeds the remaining principal")
	}
	teamKey := "manual_refund:" + idemKey
	var dup AdtyTeamLedger
	dupRes := tx.Where("idempotency_key = ?", teamKey).Limit(1).Find(&dup)
	if dupRes.Error != nil {
		return nil, false, dupRes.Error
	}
	if dupRes.RowsAffected > 0 {
		return nil, false, ErrAdtyIdempotencyConflict
	}
	reclaimablePrincipal, err := reclaimAdtyTeamLotTx(tx, &team, ext.TradeNo, row.RequestQuota)
	if err != nil {
		return nil, false, err
	}
	reclaimable := min(row.RequestQuota, reclaimablePrincipal)
	consumed := max(row.RequestQuota-reclaimablePrincipal, int64(0))
	shortfall := row.RequestQuota - reclaimable
	if reclaimable > 0 {
		res := tx.Model(&AdtyTeam{}).
			Where("id = ? AND shared_quota >= ?", team.Id, reclaimable).
			Update("shared_quota", gorm.Expr("shared_quota - ?", reclaimable))
		if res.Error != nil {
			return nil, false, res.Error
		}
		if res.RowsAffected != 1 {
			return nil, false, common.NewMessage("Team principal reclaim could not be applied to this order")
		}
		if err := tx.Create(&AdtyTeamLedger{
			TeamId:         team.Id,
			DeltaQuota:     -reclaimable,
			BalanceBefore:  team.SharedQuota,
			BalanceAfter:   team.SharedQuota - reclaimable,
			Type:           "manual_refund",
			RefId:          refundID,
			ActorUserId:    operatorID,
			IdempotencyKey: teamKey,
			CreatedAt:      common.GetTimestamp(),
		}).Error; err != nil {
			return nil, false, err
		}
	}
	if err := adtySaveManualRefundReclaimTx(tx, row, operatorID, idemKey, reclaimablePrincipal, reclaimable, consumed, shortfall); err != nil {
		return nil, false, err
	}
	return adtyManualRefundView(row, occupancy, nil), false, nil
}

func adtyEffectiveGrantedBonusQuotaTx(tx *gorm.DB, ext *AdtyTopupOrder) (int64, error) {
	if ext == nil || ext.TeamId > 0 || !ext.BonusUSD.IsPositive() {
		return 0, nil
	}
	fullDec, err := common.WalletQuotaFromDecimalStrict(ext.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	fullQuota := int64(fullDec)
	// Pending / pending_review / canceled / fulfilled deferred gift: always check actual
	// granted bonus batches so ungranted or shrunk-before-fulfill gift is never over-reclaimed (R1-048 / R5-002).
	switch ext.GiftFulfillmentStatus {
	case AdtyGiftFulfillmentPending, AdtyGiftFulfillmentPendingReview, AdtyGiftFulfillmentCanceled, AdtyGiftFulfillmentFulfilled:
		if tx != nil {
			hasFundBatchTable, err := AdtyTableExists(tx, &AdtyFundBatch{})
			if err != nil {
				return 0, err
			}
			if hasFundBatchTable {
				var granted int64
				if err := tx.Model(&AdtyFundBatch{}).
					Where("user_id = ? AND source = ? AND kind IN ?", ext.UserId, ext.TradeNo, []string{AdtyFundBatchKindBonus, AdtyFundBatchKindExpiringBonus}).
					Select("COALESCE(SUM(original), 0)").Scan(&granted).Error; err != nil {
					return 0, err
				}
				return min(fullQuota, max(granted, int64(0))), nil
			}
		}
		if ext.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled {
			return fullQuota, nil
		}
		return 0, nil
	}
	return fullQuota, nil
}

func adtyPlannedBonusQuotaTx(tx *gorm.DB, ext *AdtyTopupOrder, rows []AdtyManualRefund, refundID string, requestQuota int64, requestUSD decimal.Decimal) (int64, error) {
	if ext == nil || ext.TeamId > 0 || !ext.BonusUSD.IsPositive() {
		return 0, nil
	}
	effectiveBonusQuota, err := adtyEffectiveGrantedBonusQuotaTx(tx, ext)
	if err != nil {
		return 0, err
	}
	if effectiveBonusQuota <= 0 {
		return 0, nil
	}
	face := ext.FaceQuota()
	if face <= 0 {
		return 0, nil
	}
	fullDec, err := common.WalletQuotaFromDecimalStrict(ext.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	fullQuota := int64(fullDec)
	// R5-002: When a pending gift was shrunk by earlier partial refunds and later fulfilled
	// at a reduced amount, account for the already-canceled portion (priorShrunk) so subsequent
	// refunds never over-reclaim valid remaining gift or record phantom shortfall.
	priorShrunk := int64(0)
	basisQuota := effectiveBonusQuota
	if ext.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled && effectiveBonusQuota < fullQuota {
		priorShrunk = fullQuota - effectiveBonusQuota
		basisQuota = fullQuota
	}
	// Unified cumulative floor formula minus prior accounted gift across ALL
	// partial and final refunds (G.9.4 / R1-048), closing rounding dust on full refund.
	var priorReq int64
	var priorBonusAccounted int64
	for _, r := range rows {
		if r.RefundId == refundID || r.Status != AdtyManualRefundStatusCompleted {
			continue
		}
		priorReq += r.RequestQuota
		priorBonusAccounted += r.BonusDeductedQuota + r.BonusShortfallQuota
	}
	if legacyRefundQuota := ext.RefundQuota - priorReq; legacyRefundQuota > 0 {
		legacyTarget := decimal.NewFromInt(basisQuota).Mul(decimal.NewFromInt(min(legacyRefundQuota, face))).Div(decimal.NewFromInt(face)).Floor().IntPart()
		priorBonusAccounted += max(legacyTarget-priorShrunk, int64(0))
	}
	cumRefund := ext.RefundQuota + requestQuota
	var cumTarget int64
	if cumRefund >= face {
		cumTarget = basisQuota
	} else {
		cumTarget = decimal.NewFromInt(basisQuota).Mul(decimal.NewFromInt(max(cumRefund, int64(0)))).Div(decimal.NewFromInt(face)).Floor().IntPart()
	}
	planned := max(cumTarget-priorBonusAccounted-priorShrunk, int64(0))
	remainingGranted := max(effectiveBonusQuota-priorBonusAccounted, int64(0))
	return min(planned, remainingGranted), nil
}

// PlanAdtyTopUpManualRefundBonus records the official cumulative-ratio gift
// reclaim expected when this refund later completes. It does not debit gift
// early and does not treat H/U as completed S.
func PlanAdtyTopUpManualRefundBonus(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return PlanAdtyTopUpManualRefundBonusForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func PlanAdtyTopUpManualRefundBonusForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepBonus, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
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
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if row.BonusAt > 0 {
			if (row.BonusIdemKey != "" && row.BonusIdemKey != idemKey) || row.BonusOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		planned, err := adtyPlannedBonusQuotaTx(tx, ext, rows, row.RefundId, row.RequestQuota, row.RequestUSD)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"bonus_operator_id":   operatorID,
			"bonus_at":            now,
			"bonus_idem_key":      idemKey,
			"bonus_planned_quota": planned,
		}).Error; err != nil {
			return err
		}
		row.BonusOperatorId, row.BonusAt, row.BonusIdemKey, row.BonusPlannedQuota = operatorID, now, idemKey, planned
		result = adtyManualRefundView(row, occupancy, nil)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}

// PlanAdtyTopUpManualRefundCommission records the official itemized commission
// preview for S plus this refund. Fund movement happens only at completion.
func PlanAdtyTopUpManualRefundCommission(tradeNo, refundID string, operatorID int, idemKey string, ownerSiteID ...int) (*AdtyManualRefundResult, error) {
	return PlanAdtyTopUpManualRefundCommissionForActor(tradeNo, refundID, adtyRefundActorFromScope(operatorID, ownerSiteID), idemKey)
}

func PlanAdtyTopUpManualRefundCommissionForActor(tradeNo, refundID string, actor AdtyRefundActor, idemKey string) (*AdtyManualRefundResult, error) {
	operatorID := actor.OperatorID
	refundID, err := adtyNormalizeRefundID(refundID)
	if err != nil {
		return nil, err
	}
	idemKey, err = adtyNormalizeStepIdemKey(refundID, AdtyManualRefundStepCommission, idemKey)
	if err != nil {
		return nil, err
	}
	var result *AdtyManualRefundResult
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
		occupancy, err := adtyComputeManualRefundOccupancyTx(tx, ext, rows, 0)
		if err != nil {
			return err
		}
		if row.CommissionAt > 0 {
			if (row.CommissionIdemKey != "" && row.CommissionIdemKey != idemKey) || row.CommissionOperatorId != operatorID {
				return ErrAdtyIdempotencyConflict
			}
			result = adtyManualRefundView(row, occupancy, nil)
			return nil
		}
		if err := adtyRequireApprovedManualRefund(row); err != nil {
			return err
		}
		if row.ReconcileOrphanId > 0 {
			if _, err := adtyValidateReconcileOrphanTx(tx, ext, rows, row.RefundId, row.ReconcileOrphanId, row.RequestQuota); err != nil {
				return err
			}
		}
		if occupancy.OccupiedQuota > occupancy.FaceQuota {
			return common.NewMessage("Refund amount exceeds the remaining principal")
		}
		preview, err := LoadSiteInviteCommissionRefundPreview(tx, tradeNo, ext.RefundQuota+row.RequestQuota, ext.FaceQuota())
		if err != nil {
			return err
		}
		snapshot, err := common.Marshal(preview)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := tx.Model(row).Updates(map[string]any{
			"commission_operator_id": operatorID,
			"commission_at":          now,
			"commission_idem_key":    idemKey,
			"commission_snapshot":    string(snapshot),
		}).Error; err != nil {
			return err
		}
		row.CommissionOperatorId, row.CommissionAt, row.CommissionIdemKey = operatorID, now, idemKey
		row.CommissionSnapshot = string(snapshot)
		result = adtyManualRefundView(row, occupancy, nil)
		result.Commission = preview
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, attachAdtyManualRefundFacts(result, tradeNo, decimal.Zero)
}
