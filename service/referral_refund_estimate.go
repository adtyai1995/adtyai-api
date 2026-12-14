package service

import (
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Refunds can span a team cutoff, a rate change and several settlement runs.
// Read pending events, the original postings and outstanding debt at one snapshot.
func pendingReferralCommission(siteID, inviterID, ownerID int, invitees []int, rate decimal.Decimal) (decimal.Decimal, error) {
	_, scale := referralEstimateRate(siteID, rate)
	var total decimal.Decimal
	opts := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if model.DB.Dialector.Name() != "postgres" {
		opts = nil
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		delivery, err := referralDeliveryTimeTx(tx)
		if err != nil {
			return err
		}
		beforeCutoff := beforeTeamReferralCutoff(tx, inviterID)
		if beforeCutoff.Error != nil {
			return beforeCutoff.Error
		}
		principal := tx.Table("adty_operating_principal_events AS e").Select("e.*, ? AS delivery_at", delivery).
			Where("e.event_type = ? AND e.site_id = ? AND e.settled = ?", model.AdtyPrincipalEventTypeConsume, siteID, false).Session(&gorm.Session{})
		for start := 0; start < len(invitees); start += adtyEstimateInChunkSize {
			chunk := invitees[start:min(start+adtyEstimateInChunkSize, len(invitees))]
			pending := tx.Table("(?) AS p", principal.Where("e.user_id IN ?", chunk)).Session(&gorm.Session{})
			spends := pending.Where("p.direction <> 'refund' AND p.delivery_at > 0").Where(beforeCutoff)
			if siteID == 0 {
				spends = spends.Where("p.user_id IN (?)", tx.Model(&model.User{}).Select("id").Where("site_id = 0 AND role < ?", common.RoleAdminUser)).
					Where("NOT EXISTS (?)", tx.Model(&model.ReferralAffiliate{}).Select("1").Where("site_id = 0 AND user_id = p.user_id AND site_owner_since > 0"))
			}
			spends = spends.Session(&gorm.Session{})
			var refunds []deliveredReferralEvent
			if err := pending.Where("p.direction = 'refund' AND p.delivery_at <> 0").Order("p.id").Find(&refunds).Error; err != nil {
				return err
			}
			byUser := make(map[int][]model.AdtyOperatingPrincipalEvent)
			// A known return may already have settled while its original spend
			// was waiting for delivery or for a different refund to be reconciled.
			var netSpends []int
			if err := spends.Where("COALESCE(p.metadata, '') <> ''").Distinct("p.user_id").Pluck("p.user_id", &netSpends).Error; err != nil {
				return err
			}
			for _, userID := range netSpends {
				byUser[userID] = nil
			}
			for _, event := range refunds {
				if event.DeliveryAt < 0 {
					posted, err := failedTaskRefundHasPosting(tx, event.AdtyOperatingPrincipalEvent)
					if err != nil {
						return err
					}
					if !posted {
						continue
					}
				}
				byUser[event.UserId] = append(byUser[event.UserId], event.AdtyOperatingPrincipalEvent)
			}
			// Keep the common spend-only path aggregated in SQL. Only relationships
			// with pending refunds need individual charges for allocation.
			totals := spends
			if len(byUser) > 0 {
				ids := make([]int, 0, len(byUser))
				for userID, events := range byUser {
					ids = append(ids, userID)
					var fresh []deliveredReferralEvent
					if err := spends.Where("p.user_id = ?", userID).Order("p.id").Find(&fresh).Error; err != nil {
						return err
					}
					pending := make([]model.AdtyOperatingPrincipalEvent, 0, len(fresh)+len(events))
					clocks := make(map[int64]int64, len(fresh))
					for _, row := range fresh {
						pending = append(pending, row.AdtyOperatingPrincipalEvent)
						clocks[row.Id] = row.DeliveryAt
					}
					for _, row := range refunds {
						if row.UserId == userID {
							clocks[row.Id] = absReferralDeliveryClock(row.DeliveryAt)
						}
					}
					batches, err := allocateReferralBatchesTx(tx, append(pending, events...), referralEstimateBases{}.reverse)
					if err != nil {
						return err
					}
					refund, err := estimatePostedReferralRefundTx(tx, siteID, inviterID, ownerID, userID, batches, rate, clocks)
					if err != nil {
						return err
					}
					byHour := make(map[int64]decimal.Decimal)
					for _, group := range batches.timeline {
						for _, charge := range group.spends {
							hour := clocks[charge.Id] / 3_600_000_000
							byHour[hour] = byHour[hour].Add(charge.AmountUSD)
						}
					}
					for hour, amount := range byHour {
						increment, err := estimateReferralChargeIncrementTx(tx, siteID, ownerID, userID, hour*3_600_000_000, amount, rate)
						if err != nil {
							return err
						}
						total = total.Add(increment)
					}
					total = total.Sub(refund)
				}
				totals = totals.Where("p.user_id NOT IN ?", ids)
			}
			var amounts []struct {
				UserId     int
				DeliveryAt int64
				AmountUSD  decimal.Decimal
			}
			if err := totals.Select("p.user_id, MIN(p.delivery_at) AS delivery_at, SUM(p.amount_usd) AS amount_usd").Group("p.user_id, (p.delivery_at / 3600000000)").Scan(&amounts).Error; err != nil {
				return err
			}
			for _, amount := range amounts {
				increment, err := estimateReferralChargeIncrementTx(tx, siteID, ownerID, amount.UserId, amount.DeliveryAt, amount.AmountUSD, rate)
				if err != nil {
					return err
				}
				total = total.Add(increment)
			}
		}
		if total.IsPositive() {
			var debt decimal.Decimal
			if siteID == 0 {
				debt, err = adtyMainReferralPendingNegativeTx(tx, ownerID, false)
			} else {
				debt, err = adtySiteInvitePendingNegativeTx(tx, siteID, ownerID, false)
			}
			total = total.Sub(debt)
		}
		return err
	}, opts)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.Max(decimal.Zero, total.Round(scale)), nil
}

// Match the posting's relationship, normalized rate, and delivery-hour base.
// Zero-rounded eligible postings remain part of that base. Keep this read-only:
// previews must not consume commission/refund allowance or mark events settled.
func estimateReferralChargeIncrementTx(tx *gorm.DB, siteID, ownerID, inviteeID int, deliveredAt int64, amount, rate decimal.Decimal) (decimal.Decimal, error) {
	prior, err := estimateReferralPriorBaseTx(tx, siteID, ownerID, inviteeID, deliveredAt, rate)
	if err != nil {
		return decimal.Zero, err
	}
	fraction, scale := referralEstimateRate(siteID, rate)
	return prior.Add(amount).Mul(fraction).Round(scale).Sub(prior.Mul(fraction).Round(scale)), nil
}

func estimateReferralPriorBaseTx(tx *gorm.DB, siteID, ownerID, inviteeID int, deliveredAt int64, rate decimal.Decimal) (decimal.Decimal, error) {
	slot := time.UnixMicro(deliveredAt).In(common.BusinessLocation).Format("2006-01-02T15")
	rate = rate.Round(6)
	query := tx.Model(&model.ReferralCommission{}).
		Where("invitee_user_id = ? AND rate = ? AND (status NOT IN ? OR offset_applied_usd > 0)", inviteeID, rate, []string{model.ReferralCommissionStatusVoid, model.ReferralCommissionStatusClawedBack})
	column := "base_amount"
	if siteID == 0 {
		column = "settlement_base_amount"
		query = query.Where("program_kind IN ('', ?) AND source_type = ? AND affiliate_id = ? AND (hour_slot = ? OR source_trade_no LIKE ?)", model.ReferralProgramMain, model.ReferralSourceConsume, ownerID, slot, fmt.Sprintf("consume:%s:u%d:%%", slot, inviteeID))
	} else {
		query = query.Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ? AND hour_slot = ?", model.ReferralProgramSiteInvite, siteID, ownerID, slot)
	}
	var rows []decimal.Decimal
	if err := query.Pluck(column, &rows).Error; err != nil {
		return decimal.Zero, err
	}
	var prior decimal.Decimal
	for _, row := range rows {
		prior = prior.Add(row)
	}
	return prior, nil
}

func absReferralDeliveryClock(clock int64) int64 {
	if clock < 0 {
		return -clock
	}
	return clock
}

func referralEstimateRate(siteID int, rate decimal.Decimal) (decimal.Decimal, int32) {
	if siteID == 0 {
		return rate.Round(6).Shift(-2), 6
	}
	return rate.Round(6), 8
}

// Track cumulative returned quota in memory. Repeated previews cannot consume
// refund allowance, and two partial returns round exactly like one full return.
type referralEstimateBases map[int64]referralSpendBasis

func (seen referralEstimateBases) reverse(tx *gorm.DB, refund model.AdtyOperatingPrincipalEvent, key string, quota int64) (string, decimal.Decimal, error) {
	spend, err := referralRefundSpendTx(tx, refund, key)
	if err != nil || spend == nil || !spend.Settled {
		// Eligible unsettled spends were already netted in allocateReferralBatchesTx.
		return "", decimal.Zero, err
	}
	basis, found := seen[spend.Id]
	if !found {
		basis, err = loadReferralSpendBasisTx(tx, *spend)
	}
	if err != nil {
		return "", decimal.Zero, err
	}
	delta, err := basis.reverse(*spend, model.ReferralReversalSettledConsumeRefund, quota)
	seen[spend.Id] = basis
	return basis.TradeNo, delta, err
}

func estimatePostedReferralRefundTx(tx *gorm.DB, siteID, inviterID, ownerID, inviteeID int, batches *allocatedReferralBatches, liveRate decimal.Decimal, clocks map[int64]int64) (decimal.Decimal, error) {
	legacy := slices.ContainsFunc(batches.timeline, func(g referralTimelineGroup) bool { return len(g.refunds.ids) > 0 })
	if !legacy && len(batches.exact.byTrade) == 0 {
		return decimal.Zero, nil
	}
	rows, err := referralRefundHistoryTx(tx, siteID, ownerID, inviteeID)
	if err != nil {
		return decimal.Zero, err
	}
	var exact decimal.Decimal
	for _, row := range rows {
		take, _ := refundableReferralCommission(row, batches.exact.byTrade[row.SourceTradeNo])
		exact = exact.Add(take)
	}
	scope, key := model.AdtyCommissionOffsetScopeMainReferral, fmt.Sprintf("mref:%d:%d", ownerID, inviteeID)
	if siteID != 0 {
		scope, key = model.AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%d:%d:%d", siteID, ownerID, inviteeID)
	}
	prior, err := readAdtyCommissionOffsetTotalNegativeTx(tx, scope, key, false)
	if err != nil {
		return decimal.Zero, err
	}
	_, scale := referralEstimateRate(siteID, liveRate)
	historicBalance := referralRefundCap(rows, siteID).Sub(prior)
	refunded := decimal.Min(exact, decimal.Max(decimal.Zero, historicBalance))
	var spent decimal.Decimal
	spentByHour := make(map[int64]decimal.Decimal)
	returnedByHour := make(map[int64]decimal.Decimal)
	for _, group := range batches.timeline {
		for _, spend := range group.spends {
			spent = spent.Add(spend.AmountUSD)
			hour := clocks[spend.Id] / 3_600_000_000
			spentByHour[hour] = spentByHour[hour].Add(spend.AmountUSD)
		}
		if len(group.refunds.ids) == 0 {
			continue
		}
		var earned decimal.Decimal
		for hour, amount := range spentByHour {
			increment, err := estimateReferralChargeIncrementTx(tx, siteID, ownerID, inviteeID, hour*3_600_000_000, amount, liveRate)
			if err != nil {
				return decimal.Zero, err
			}
			earned = earned.Add(increment)
		}
		available := historicBalance.Add(earned).Sub(refunded)
		if !available.IsPositive() {
			continue
		}
		var pendingRate decimal.Decimal
		if spent.IsPositive() {
			pendingRate = liveRate.Round(6)
		}
		rate, err := unlinkedReferralRefundRate(rows, pendingRate, group.refunds.ids)
		if err != nil {
			return decimal.Zero, err
		}
		fraction, _ := referralEstimateRate(siteID, rate)
		var refundClock int64
		for _, id := range group.refunds.ids {
			refundClock = max(refundClock, clocks[id])
		}
		hour := refundClock / 3_600_000_000
		priorBase, err := estimateReferralPriorBaseTx(tx, siteID, ownerID, inviteeID, refundClock, rate)
		if err != nil {
			return decimal.Zero, err
		}
		// Settlement computes an incremental posting on the same-rate base.
		// Independently rounding a small return can drop a unit already earned.
		base := priorBase.Add(spentByHour[hour]).Add(returnedByHour[hour])
		unlinked := decimal.Min(available, group.refunds.commission(base, fraction, scale).Neg())
		returnedByHour[hour] = returnedByHour[hour].Add(group.refunds.base)
		if !unlinked.IsPositive() {
			continue
		}
		if err := checkTeamRefundOriginsTx(tx, siteID, inviterID, inviteeID, &group.refunds, batches.exact.ids...); err != nil {
			return decimal.Zero, err
		}
		refunded = refunded.Add(unlinked)
	}
	return refunded, nil
}
