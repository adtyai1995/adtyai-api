package service

import (
	"database/sql"
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Refunds can span a team cutoff, a rate change and several settlement runs.
// Read pending events, the original postings and outstanding debt at one snapshot.
func pendingReferralCommission(siteID, inviterID, ownerID int, invitees []int, rate decimal.Decimal) (decimal.Decimal, error) {
	fraction, scale := referralEstimateRate(siteID, rate)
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
					var fresh []model.AdtyOperatingPrincipalEvent
					if err := spends.Where("p.user_id = ?", userID).Order("p.id").Find(&fresh).Error; err != nil {
						return err
					}
					batches, err := allocateReferralBatchesTx(tx, append(fresh, events...), referralEstimateBases{}.reverse)
					if err != nil {
						return err
					}
					refund, err := estimatePostedReferralRefundTx(tx, siteID, inviterID, ownerID, userID, batches, rate)
					if err != nil {
						return err
					}
					total = total.Add(batches.charges.base.Mul(fraction).Round(scale)).Sub(refund)
				}
				totals = totals.Where("p.user_id NOT IN ?", ids)
			}
			var amounts []decimal.Decimal
			if err := totals.Group("p.user_id").Pluck("SUM(p.amount_usd)", &amounts).Error; err != nil {
				return err
			}
			for _, amount := range amounts {
				total = total.Add(amount.Mul(fraction).Round(scale))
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
	if err != nil || !basis.Gross.IsPositive() {
		return "", decimal.Zero, err
	}
	delta, err := basis.refund(*spend, quota)
	seen[spend.Id] = basis
	return basis.TradeNo, delta, err
}

func estimatePostedReferralRefundTx(tx *gorm.DB, siteID, inviterID, ownerID, inviteeID int, batches *allocatedReferralBatches, liveRate decimal.Decimal) (decimal.Decimal, error) {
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
	liveFraction, scale := referralEstimateRate(siteID, liveRate)
	historicBalance := referralRefundCap(rows, siteID).Sub(prior)
	refunded := decimal.Min(exact, decimal.Max(decimal.Zero, historicBalance))
	var spent decimal.Decimal
	for _, group := range batches.timeline {
		if len(group.refunds.ids) == 0 {
			continue
		}
		for _, spend := range group.spends {
			spent = spent.Add(spend.AmountUSD)
		}
		earned := spent.Mul(liveFraction).Round(scale)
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
		// Settlement computes an incremental posting on the same-rate base.
		// Independently rounding a small return can drop a unit already earned.
		unlinked := decimal.Min(available, group.refunds.commission(spent, fraction, scale).Neg())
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
