package service

import (
	"cmp"
	"maps"
	"slices"
	"time"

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
	sales   []model.AdtySiteEarningEvent
	refunds map[spreadSaleRoot]decimal.Decimal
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
