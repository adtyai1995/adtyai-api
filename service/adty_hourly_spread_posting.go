package service

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type spreadSaleRoot struct {
	userID int
	key    string
}

type hourlySpreadPosting struct {
	sales       []model.AdtySiteEarningEvent
	refunds     map[spreadSaleRoot]decimal.Decimal
	exactSale   *model.AdtySiteEarningEvent
	exactWanted decimal.Decimal
}

// The original site/event/wallet are locked by the enclosing adjustment.
// A durable receipt is created even for a zero-cash reversal so its carry
// cannot be added twice. Only the named sale's original maturity may change.
func applyOriginalSpreadRefundTx(tx *gorm.DB, wallet *model.AdtySiteWallet, original *model.AdtySiteEarningEvent, wanted decimal.Decimal, adjustmentID int64, allocationID ...int64) (decimal.Decimal, decimal.Decimal, error) {
	if wallet == nil || original == nil || wallet.SiteId != original.SiteId || wallet.Kind != model.AdtySiteWalletEarnings ||
		original.Quota <= 0 || !original.Projected || wanted.IsNegative() || adjustmentID <= 0 {
		return decimal.Zero, decimal.Zero, model.ErrBillingOperationConflict
	}
	if wanted.IsZero() {
		return decimal.Zero, decimal.Zero, nil
	}
	key := fmt.Sprintf("external-spread:%d:%s", adjustmentID, common.Sha1([]byte(original.OperationKey)))
	if len(allocationID) > 0 {
		key = fmt.Sprintf("%s:%d", key, allocationID[0])
	}
	reason := fmt.Sprintf("verified provider reversal spread %s from %s", wanted.String(), original.OperationKey)
	var receipts []model.AdtySiteWalletLedger
	if err := tx.Where("idempotency_key = ?", key).Limit(1).Find(&receipts).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if len(receipts) > 0 {
		row := receipts[0]
		if row.SiteId != wallet.SiteId || row.WalletKind != wallet.Kind || row.Reason != reason {
			return decimal.Zero, decimal.Zero, model.ErrAdtyIdempotencyConflict
		}
		deducted := row.Delta.Neg()
		return deducted, wanted.Sub(deducted), nil
	}
	var sale model.AdtySiteEarningEvent
	if err := tx.First(&sale, "operation_key = ?", original.OperationKey).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if sale.SiteId != wallet.SiteId || sale.UserId != original.UserId || sale.SiteOwnerUserId != original.SiteOwnerUserId ||
		!sale.Projected || sale.Quota <= 0 {
		return decimal.Zero, decimal.Zero, model.ErrBillingOperationConflict
	}
	if wanted.GreaterThan(sale.SpreadRefundableUSD) {
		// A historical zero is not proof of zero responsibility or recovery.
		return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
	}
	var transferred int64
	if err := tx.Model(&model.AdtySiteWalletLedger{}).
		Where("site_id = ? AND wallet_kind = ? AND type = ? AND delta < 0 AND created_at >= ?",
			wallet.SiteId, wallet.Kind, "earning_to_margin", sale.SettledAt).Count(&transferred).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if transferred > 0 {
		// Old transfer ledgers group maturity dates without a sale identity.
		// Keep that part for review rather than guessing which source moved.
		return decimal.Zero, decimal.Zero, errReferralRefundNeedsReview
	}
	var current model.AdtySiteWallet
	if err := tx.First(&current, wallet.Id).Error; err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	available := decimal.Max(current.Balance.Sub(current.FrozenUSD).Sub(current.ExcessFrozenUSD), decimal.Zero)
	deducted := decimal.Min(wanted, available)
	posting := hourlySpreadPosting{exactSale: &sale, exactWanted: wanted}
	if _, err := applyAdtySiteWalletChangeTx(tx, wallet.SiteId, wallet.Kind, deducted.Neg(), AdtySiteWalletChange{
		Type: "external_reversal", RefType: "financial_adjustment", RefID: fmt.Sprint(adjustmentID), Reason: reason,
		IdempotencyKey: key, hourlySpread: &posting,
	}); err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	carry := wanted.Sub(deducted)
	if carry.IsPositive() {
		if err := addSiteOwnerNegativeCarryTx(tx, model.AdtyCommissionOffsetScopeSiteEarning, fmt.Sprintf("site:%d", wallet.SiteId), carry); err != nil {
			return decimal.Zero, decimal.Zero, err
		}
	}
	if sale.PartnerAccounting.Data == nil {
		sale.PartnerAccounting.Data = &model.AdtyPartnerEventAccounting{Version: 1}
	}
	if sale.PartnerAccounting.Data.ExternalReversal == nil {
		sale.PartnerAccounting.Data.ExternalReversal = &model.AdtyEarningExternalReversal{}
	}
	external := sale.PartnerAccounting.Data.ExternalReversal
	external.SpreadReversedUSD = external.SpreadReversedUSD.Add(wanted).Round(8)
	if err := saveAdtyPartnerEventFactsTx(tx, &sale); err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	*original = sale
	return deducted, carry, nil
}

func (p *hourlySpreadPosting) record(ev model.AdtySiteEarningEvent, earning decimal.Decimal) {
	if earning.IsPositive() {
		ev.SpreadRefundableUSD = earning
		p.sales = append(p.sales, ev)
	} else if earning.IsNegative() {
		if p.refunds == nil {
			p.refunds = make(map[spreadSaleRoot]decimal.Decimal)
		}
		root := spreadSaleRoot{ev.UserId, ev.RootOperationKey}
		p.refunds[root] = p.refunds[root].Sub(earning)
	}
}

// Consume each refund and the corresponding sale's attributable spread once.
func (p *hourlySpreadPosting) match(sale *model.AdtySiteEarningEvent) decimal.Decimal {
	before := sale.SpreadRefundableUSD
	for _, key := range []string{sale.OperationKey, sale.RootOperationKey} {
		if key == "" {
			continue
		}
		root := spreadSaleRoot{sale.UserId, key}
		matched := decimal.Min(sale.SpreadRefundableUSD, p.refunds[root])
		if matched.IsPositive() {
			sale.SpreadRefundableUSD = sale.SpreadRefundableUSD.Sub(matched)
			p.refunds[root] = p.refunds[root].Sub(matched)
		}
	}
	return before.Sub(sale.SpreadRefundableUSD)
}

func (p *hourlySpreadPosting) priorSales(tx *gorm.DB, siteID int) ([]model.AdtySiteEarningEvent, error) {
	keySet := make(map[string]struct{})
	for root := range p.refunds {
		if root.key != "" {
			keySet[root.key] = struct{}{}
		}
	}
	keys := slices.Sorted(maps.Keys(keySet))
	sources := make(map[string]model.AdtySiteEarningEvent)
	for chunk := range slices.Chunk(keys, 500) {
		var rows []model.AdtySiteEarningEvent
		if err := tx.Select("operation_key", "root_operation_key", "site_id", "user_id", "spread_unlock_at", "spread_refundable_usd").
			Where("site_id = ? AND projected = ? AND (quota > 0 OR spread_refundable_usd > 0)", siteID, true).
			Where("root_operation_key IN ? OR operation_key IN ?", chunk, chunk).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, sale := range rows {
			sources[sale.OperationKey] = sale
		}
	}
	return slices.SortedFunc(maps.Values(sources), func(a, b model.AdtySiteEarningEvent) int {
		return cmp.Or(cmp.Compare(a.SpreadUnlockAt, b.SpreadUnlockAt), cmp.Compare(a.OperationKey, b.OperationKey))
	}), nil
}

// The wallet remains one net posting. If that net includes the return of an
// earlier immature sale, remove its old date before dating replacement sales.
func (p *hourlySpreadPosting) apply(tx *gorm.DB, wallet *model.AdtySiteWallet, current spreadSchedule, delta decimal.Decimal, posted time.Time) (model.AdtyJSONSlice[model.AdtySpreadMaturity], error) {
	if sale := p.exactSale; sale != nil {
		var original model.AdtySiteEarningEvent
		if err := tx.First(&original, "operation_key = ?", sale.OperationKey).Error; err != nil {
			return nil, err
		}
		traceable := decimal.Min(p.exactWanted, original.SpreadRefundableUSD)
		if err := tx.Model(&original).Update("spread_refundable_usd", original.SpreadRefundableUSD.Sub(traceable)).Error; err != nil {
			return nil, err
		}
		*sale = original
		if !delta.IsNegative() {
			return nil, nil
		}
		remaining := maps.Clone(current)
		moves := spreadSchedule{}
		take := decimal.Zero
		if original.SpreadUnlockAt > posted.Unix() {
			take = decimal.Min(delta.Abs(), traceable, remaining[original.SpreadUnlockAt])
			if take.IsPositive() {
				remaining[original.SpreadUnlockAt] = remaining[original.SpreadUnlockAt].Sub(take)
				moves[original.SpreadUnlockAt] = moves[original.SpreadUnlockAt].Sub(take)
			}
		}
		if fallback := delta.Abs().Sub(take); fallback.IsPositive() {
			// Mature or already-consumed original sales use mature funds first,
			// then the oldest remaining immature credits.
			free := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
			maturing, _ := siteSpreadMaturity(wallet, decimal.Max(free, decimal.Zero), posted.Unix())
			mature := decimal.Max(free.Sub(maturing), decimal.Zero)
			moves.add(takeSpreadMaturities(remaining.entries(), fallback.Sub(mature)), posted.Unix())
		}
		return moves.entries(), nil
	}
	sources, err := p.priorSales(tx, wallet.SiteId)
	if err != nil {
		return nil, err
	}
	remaining := maps.Clone(current)
	moves := spreadSchedule{}
	var priorRefunds, reversedLocks decimal.Decimal
	var updated []model.AdtySiteEarningEvent
	for i := range sources {
		sale := &sources[i]
		matched := p.match(sale)
		if matched.IsPositive() {
			updated = append(updated, *sale)
			at := sale.SpreadUnlockAt
			take := decimal.Min(remaining[at], matched)
			remaining[at] = remaining[at].Sub(take)
			moves[at] = moves[at].Sub(take)
			priorRefunds = priorRefunds.Add(matched)
			reversedLocks = reversedLocks.Add(take)
		}
	}

	// If a prior charge was legacy or its refundable credit is exhausted,
	// the excess takes the conservative path even if a new charge shares its root.
	for _, sale := range sources {
		for _, key := range []string{sale.OperationKey, sale.RootOperationKey} {
			if key != "" {
				root := spreadSaleRoot{sale.UserId, key}
				priorRefunds = priorRefunds.Add(p.refunds[root])
				delete(p.refunds, root)
			}
		}
	}
	// A refund of a sale in this same batch cancels that sale before posting.
	// All other refunds are charged against funds from earlier postings.
	for i := range p.sales {
		p.match(&p.sales[i])
	}
	for _, unmatched := range p.refunds {
		priorRefunds = priorRefunds.Add(unmatched)
	}
	free := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
	if fallback := priorRefunds.Sub(reversedLocks); fallback.IsPositive() {
		// Mature, spent and untraceable refunds use mature money first, then
		// the oldest outstanding credits. Newly posted sales come last.
		maturing, _ := siteSpreadMaturity(wallet, decimal.Max(free, decimal.Zero), posted.Unix())
		mature := decimal.Max(free.Sub(maturing), decimal.Zero)
		moves.add(takeSpreadMaturities(remaining.entries(), fallback.Sub(mature)), posted.Unix())
	}
	// Adding the prior refunds back to the effective wallet delta gives the
	// new credit after carry offsets. A shortfall can also absorb new sales.
	credit := decimal.Min(delta.Add(priorRefunds), free.Add(delta))
	unlock := posted.Add(siteSpreadWithdrawalDelay).Unix()
	for i := range p.sales {
		if !credit.IsPositive() {
			break
		}
		sale := &p.sales[i]
		take := decimal.Min(credit, sale.SpreadRefundableUSD)
		if take.IsPositive() {
			sale.SpreadRefundableUSD = take
			sale.SpreadUnlockAt = unlock
			updated = append(updated, *sale)
			moves[unlock] = moves[unlock].Add(take)
			credit = credit.Sub(take)
		}
	}
	if len(updated) > 0 {
		// All rows already exist and are serialized by the site lock. Keep the
		// projection's bulk-write behavior for large hourly batches.
		if err := tx.Select("OperationKey", "SiteId", "UserId", "SpreadUnlockAt", "SpreadRefundableUSD").
			Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "operation_key"}},
				DoUpdates: clause.AssignmentColumns([]string{"spread_unlock_at", "spread_refundable_usd"})}).
			CreateInBatches(&updated, 500).Error; err != nil {
			return nil, err
		}
	}
	return moves.entries(), nil
}
