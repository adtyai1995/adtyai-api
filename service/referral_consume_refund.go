package service

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type referralRefundSources struct {
	Sources map[string]int64 `json:"sources"` // original charge -> returned paid quota
}

// Stored on the spend, in the transaction posting the commission. Gross is
// this event's share of the rounded hourly posting, including debt offsets.
type referralSpendBasis struct {
	TradeNo  string          `json:"trade,omitempty"`
	Gross    decimal.Decimal `json:"gross"`
	Quota    int64           `json:"quota"`
	Returned int64           `json:"returned,omitempty"`
}

type referralConsumeBatch struct {
	ids             []int64
	base            decimal.Decimal
	latest          int64
	byTrade         map[string]decimal.Decimal
	tradeNo         string
	existing        bool
	prior, fraction decimal.Decimal
	scale           int32
}

func (b *referralConsumeBatch) add(e model.AdtyOperatingPrincipalEvent) {
	b.ids = append(b.ids, e.Id)
	b.base = b.base.Add(e.AmountUSD)
	b.latest = max(b.latest, e.CreatedAt)
}

func (b *referralConsumeBatch) commission(prior, fraction decimal.Decimal, scale int32) decimal.Decimal {
	b.prior, b.fraction, b.scale = prior, fraction, scale
	return prior.Add(b.base).Mul(fraction).Round(scale).Sub(prior.Mul(fraction).Round(scale))
}

func saveReferralBasisTx(tx *gorm.DB, id int64, basis referralSpendBasis) error {
	data, err := common.Marshal(basis)
	if err != nil {
		return err
	}
	return tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id = ?", id).Update("metadata", string(data)).Error
}

// Match the original posting within the locked relationship. Administrative
// voids and later refunds cannot consume another order's refund allowance.
func (b *referralConsumeBatch) reversePostedCommissionsTx(tx *gorm.DB, rows []model.ReferralCommission) (decimal.Decimal, error) {
	var total decimal.Decimal
	for _, row := range rows {
		want := b.byTrade[row.SourceTradeNo]
		if !want.IsPositive() {
			continue
		}
		allowance := row.RefundableCommissionUSD
		if allowance == nil {
			// Pre-upgrade rows carry only their current economic balance.
			available := row.OffsetAppliedUSD
			if row.Status != model.ReferralCommissionStatusVoid && row.Status != model.ReferralCommissionStatusClawedBack {
				available = available.Add(row.CommissionAmount.Sub(row.ClawedUSD))
			}
			allowance = &available
		}
		if row.Status == model.ReferralCommissionStatusVoid {
			want = decimal.Min(want, row.OffsetAppliedUSD)
		}
		take := decimal.Min(want, *allowance)
		if take.IsPositive() {
			if err := tx.Model(&row).Update("refundable_commission_usd", allowance.Sub(take)).Error; err != nil {
				return decimal.Zero, err
			}
			total = total.Add(take)
		}
	}
	return total.Neg(), nil
}

func settleReferralBatchesTx(tx *gorm.DB, events []model.AdtyOperatingPrincipalEvent, slot string, post func(*referralConsumeBatch) error) error {
	fresh := make(map[string]*model.AdtyOperatingPrincipalEvent)
	for i := range events {
		if events[i].Direction == "spend" {
			fresh[events[i].OperationKey] = &events[i]
		}
	}
	exact := referralConsumeBatch{byTrade: make(map[string]decimal.Decimal)}
	var legacy, charges referralConsumeBatch
	for _, e := range events {
		if e.Direction != "refund" {
			continue
		}
		sources, err := referralRefundOriginsTx(tx, e)
		if err != nil {
			return err
		}
		if len(sources) == 0 {
			legacy.add(e)
			continue
		}
		remaining := -e.Quota
		for _, key := range slices.Sorted(maps.Keys(sources)) {
			q := sources[key]
			if q <= 0 || q > remaining {
				return fmt.Errorf("refund event %d has inconsistent allocation quantities", e.Id)
			}
			remaining -= q
			if spend := fresh[key]; spend != nil {
				if spend.Quota < q {
					return fmt.Errorf("refund event %d exceeds unsettled charge %d", e.Id, spend.Id)
				}
				// Only the retained principal earns commission at delivery.
				spend.AmountUSD = spend.AmountUSD.Mul(decimal.NewFromInt(spend.Quota-q)).DivRound(decimal.NewFromInt(spend.Quota), 8)
				spend.Quota -= q
				continue
			}
			trade, delta, err := reverseReferralSpendTx(tx, e, key, q)
			if err != nil {
				return err
			}
			if delta.IsPositive() {
				exact.byTrade[trade] = exact.byTrade[trade].Add(delta)
			}
		}
		if remaining != 0 {
			return fmt.Errorf("refund event %d is missing %d quota of allocation history", e.Id, remaining)
		}
		exact.add(e)
	}
	for _, e := range events {
		if e.Direction != "refund" {
			charges.add(e)
		}
	}
	for _, batch := range []*referralConsumeBatch{&exact, &legacy, &charges} {
		if len(batch.ids) == 0 {
			continue
		}
		if !batch.base.IsZero() && (batch.byTrade == nil || len(batch.byTrade) > 0) {
			if err := post(batch); err != nil {
				return err
			}
		}
		updates := map[string]any{"settled": true, "hour_slot": slot}
		if batch == &charges && !charges.existing && charges.fraction.IsZero() {
			updates["metadata"] = `{"gross":"0"}`
		}
		for i := 0; i < len(batch.ids); i += 1000 {
			if err := tx.Model(&model.AdtyOperatingPrincipalEvent{}).Where("id IN ?", batch.ids[i:min(i+1000, len(batch.ids))]).
				Updates(updates).Error; err != nil {
				return err
			}
		}
	}
	if charges.existing || charges.fraction.IsZero() {
		return nil
	}
	prior := charges.prior
	for _, e := range events {
		if e.Direction != "spend" {
			continue
		}
		next := prior.Add(e.AmountUSD)
		gross := next.Mul(charges.fraction).Round(charges.scale).Sub(prior.Mul(charges.fraction).Round(charges.scale))
		if err := saveReferralBasisTx(tx, e.Id, referralSpendBasis{TradeNo: charges.tradeNo, Quota: e.Quota, Gross: gross}); err != nil {
			return err
		}
		prior = next
	}
	return nil
}

func referralRefundOriginsTx(tx *gorm.DB, e model.AdtyOperatingPrincipalEvent) (map[string]int64, error) {
	if e.Metadata != "" {
		var details referralRefundSources
		if err := common.UnmarshalJsonStr(e.Metadata, &details); err != nil {
			return nil, err
		}
		if len(details.Sources) > 0 {
			return details.Sources, nil
		}
	}
	// Pre-upgrade task or stream. Recover a unique paid charge in the same
	// billing family; a shared top-up alone does not identify the charge.
	hasOps, err := model.AdtyTableExists(tx, &model.BillingOperation{})
	if err != nil || !hasOps || e.Quota >= 0 {
		return nil, err
	}
	var keys []string
	err = tx.Table("adty_operating_principal_events AS s").
		Joins("JOIN billing_operations AS a ON a.operation_key = s.operation_key AND a.user_id = s.user_id").
		Joins("JOIN billing_operations AS r ON r.user_id = a.user_id AND r.operation_key = ?", e.OperationKey).
		Where("s.event_type = ? AND s.direction = 'spend' AND s.user_id = ? AND s.site_id = ?", model.AdtyPrincipalEventTypeConsume, e.UserId, e.SiteId).
		Where("(r.reference_id > 0 AND r.reference_id = a.reference_id) OR a.operation_key = r.earning_root_key OR (a.earning_root_key <> '' AND (a.earning_root_key = r.operation_key OR a.earning_root_key = r.earning_root_key))").
		Limit(2).Pluck("s.operation_key", &keys).Error
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	if len(keys) != 1 {
		return nil, fmt.Errorf("refund event %d needs reconciliation: multiple possible original charges", e.Id)
	}
	return map[string]int64{keys[0]: -e.Quota}, nil
}

func reverseReferralSpendTx(tx *gorm.DB, refund model.AdtyOperatingPrincipalEvent, key string, quota int64) (string, decimal.Decimal, error) {
	if strings.HasPrefix(key, "violation:") {
		return "", decimal.Zero, nil // moderation fees never earned commission
	}
	var spend model.AdtyOperatingPrincipalEvent
	res := model.AdtyLockForUpdate(tx).Where("event_type = ? AND operation_key = ? AND direction = 'spend' AND user_id = ? AND site_id = ?", model.AdtyPrincipalEventTypeConsume, key, refund.UserId, refund.SiteId).Take(&spend)
	if res.Error != nil {
		return "", decimal.Zero, fmt.Errorf("refund event %d original charge %s: %w", refund.Id, key, res.Error)
	}
	if !spend.Settled {
		return "", decimal.Zero, fmt.Errorf("refund event %d awaiting original charge %d", refund.Id, spend.Id)
	}
	if spend.Metadata == failedTaskCommission {
		return "", decimal.Zero, nil
	}
	var basis referralSpendBasis
	var err error
	if spend.Metadata == "" {
		basis, err = historicalReferralBasisTx(tx, spend)
	} else {
		err = common.UnmarshalJsonStr(spend.Metadata, &basis)
	}
	if err != nil || !basis.Gross.IsPositive() {
		return "", decimal.Zero, err
	}
	if basis.Quota <= 0 || basis.Returned < 0 || quota > basis.Quota-basis.Returned {
		return "", decimal.Zero, fmt.Errorf("refund event %d exceeds commission basis of charge %d", refund.Id, spend.Id)
	}
	scale := int32(8)
	if spend.SiteId == 0 {
		scale = 6
	}
	total := func(q int64) decimal.Decimal {
		return basis.Gross.Mul(decimal.NewFromInt(q)).DivRound(decimal.NewFromInt(basis.Quota), scale)
	}
	delta := total(basis.Returned + quota).Sub(total(basis.Returned))
	basis.Returned += quota
	return basis.TradeNo, delta, saveReferralBasisTx(tx, spend.Id, basis)
}

// Old postings encode their sorted event IDs in the trade number. Accept an
// exact batch match and leave ambiguous split batches pending for review.
func historicalReferralBasisTx(tx *gorm.DB, spend model.AdtyOperatingPrincipalEvent) (referralSpendBasis, error) {
	basis := referralSpendBasis{Quota: spend.Quota}
	scope := tx.Model(&model.ReferralCommission{}).Where("site_id = ? AND invitee_user_id = ? AND hour_slot = ?", spend.SiteId, spend.UserId, spend.HourSlot)
	if spend.SiteId == 0 {
		scope = scope.Where("program_kind IN ('', ?) AND source_type = ?", model.ReferralProgramMain, model.ReferralSourceConsume)
	} else {
		scope = scope.Where("program_kind = ?", model.ReferralProgramSiteInvite)
	}
	var rows []model.ReferralCommission
	if err := scope.Order("id ASC").Find(&rows).Error; err != nil || len(rows) == 0 {
		return basis, err
	}
	var group []model.AdtyOperatingPrincipalEvent
	if err := tx.Where("event_type = ? AND site_id = ? AND user_id = ? AND settled = ? AND hour_slot = ?", model.AdtyPrincipalEventTypeConsume, spend.SiteId, spend.UserId, true, spend.HourSlot).Order("id ASC").Find(&group).Error; err != nil {
		return basis, err
	}
	for _, candidates := range [][]model.AdtyOperatingPrincipalEvent{{spend}, group} {
		var batch referralConsumeBatch
		before := decimal.Zero
		mixed := false
		for _, e := range candidates {
			batch.add(e)
			mixed = mixed || e.AmountUSD.IsNegative()
			if e.Id < spend.Id {
				before = before.Add(e.AmountUSD)
			}
		}
		hash := adtyHourlyInt64BatchHash(batch.ids)
		trade := fmt.Sprintf("consume:%s:u%d:%s", spend.HourSlot, spend.UserId, hash)
		if spend.SiteId > 0 {
			trade = adtySiteInviteConsumeTradeNo(spend.HourSlot, spend.SiteId, spend.UserId, hash)
		}
		for _, row := range rows {
			if row.SourceTradeNo != trade || !row.BaseAmount.Equal(batch.base) {
				continue
			}
			if mixed {
				return basis, fmt.Errorf("original charge %d needs reconciliation: historical posting includes unallocated refunds", spend.Id)
			}
			basis.TradeNo = trade
			if row.Status == model.ReferralCommissionStatusVoid && !row.OffsetAppliedUSD.IsPositive() {
				return basis, nil
			}
			fraction, scale := row.Rate, int32(8)
			if spend.SiteId == 0 {
				fraction, scale = fraction.Shift(-2), 6
			}
			for _, prior := range rows {
				if prior.Id >= row.Id {
					break
				}
				if prior.Rate.Equal(row.Rate) {
					before = before.Add(prior.BaseAmount)
				}
			}
			basis.Gross = before.Add(spend.AmountUSD).Mul(fraction).Round(scale).Sub(before.Mul(fraction).Round(scale))
			return basis, nil
		}
	}
	return basis, fmt.Errorf("original charge %d needs reconciliation: no matching commission batch", spend.Id)
}
