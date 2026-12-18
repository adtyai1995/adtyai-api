package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const siteSpreadWithdrawalDelay = 24 * time.Hour

type spreadSchedule map[int64]decimal.Decimal

func (s spreadSchedule) add(entries []model.AdtySpreadMaturity, now int64) {
	for _, entry := range entries {
		if entry.UnlockAt > now {
			s[entry.UnlockAt] = s[entry.UnlockAt].Add(entry.AmountUSD)
		}
	}
}

func (s spreadSchedule) entries() model.AdtyJSONSlice[model.AdtySpreadMaturity] {
	var entries model.AdtyJSONSlice[model.AdtySpreadMaturity]
	for at, amount := range s {
		if !amount.IsZero() {
			entries = append(entries, model.AdtySpreadMaturity{UnlockAt: at, AmountUSD: amount})
		}
	}
	slices.SortFunc(entries, func(a, b model.AdtySpreadMaturity) int {
		return cmp.Compare(a.UnlockAt, b.UnlockAt)
	})
	return entries
}

// The schedule is sorted by unlock time. Debt or an older encumbrance can
// absorb part of the next release before it becomes available to withdraw.
func siteSpreadMaturity(wallet *model.AdtySiteWallet, available decimal.Decimal, now int64) (maturing decimal.Decimal, nextUnlock int64) {
	var total decimal.Decimal
	for _, entry := range wallet.SpreadMaturities {
		if entry.UnlockAt > now {
			total = total.Add(entry.AmountUSD)
		}
	}
	maturing = decimal.Min(available, total)
	if maturing.IsPositive() {
		encumbered := total.Sub(maturing)
		for _, entry := range wallet.SpreadMaturities {
			if entry.UnlockAt > now {
				encumbered = encumbered.Sub(entry.AmountUSD)
				if encumbered.IsNegative() {
					return maturing, entry.UnlockAt
				}
			}
		}
	}
	return maturing, 0
}

// Entries are visited in the allocation order chosen by the caller. The sign
// of the source entries determines whether this consumes or restores them.
func takeSpreadMaturities(entries []model.AdtySpreadMaturity, amount decimal.Decimal) model.AdtyJSONSlice[model.AdtySpreadMaturity] {
	var changes model.AdtyJSONSlice[model.AdtySpreadMaturity]
	for _, entry := range entries {
		if !amount.IsPositive() {
			break
		}
		take := decimal.Min(amount, entry.AmountUSD.Abs())
		amount = amount.Sub(take)
		if entry.AmountUSD.IsPositive() {
			take = take.Neg()
		}
		entry.AmountUSD = take
		changes = append(changes, entry)
	}
	return changes
}

// Caller holds the wallet lock. Only actual new, net spread credits
// start a 24h period. Holds and reversals keep their source credit's date.
func updateSiteSpreadMaturity(tx *gorm.DB, wallet *model.AdtySiteWallet, delta decimal.Decimal, change AdtySiteWalletChange, posted time.Time) (schedule, changes model.AdtyJSONSlice[model.AdtySpreadMaturity], err error) {
	now := posted.Unix()
	current := spreadSchedule{}
	current.add(wallet.SpreadMaturities, now)
	freeDelta := delta.Sub(change.HoldDelta)
	switch {
	case change.hourlySpread != nil:
		changes, err = change.hourlySpread.apply(tx, wallet, current, delta, posted)
		if err != nil {
			return nil, nil, err
		}
	case change.Type == "earning_withdraw_freeze" || change.Type == "margin_refund_freeze":
		// External withdrawals exclusively reserve mature funds.
	case len(change.transferredSpreadDebits) > 0:
		// The earnings debit consumed the newest batches first. Preserve those
		// dates on the portion left after clearing any negative balance.
		// Existing holds can still be cancelled and release that money.
		changes = takeSpreadMaturities(change.transferredSpreadDebits, decimal.Min(delta, wallet.Balance.Add(delta)))
	case change.Type == "site_earning_settlement" && delta.IsPositive():
		freeAfter := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD).Add(delta)
		amount := decimal.Min(delta, freeAfter)
		if amount.IsPositive() {
			changes = append(changes, model.AdtySpreadMaturity{UnlockAt: posted.Add(siteSpreadWithdrawalDelay).Unix(), AmountUSD: amount})
		}
	case wallet.Kind == model.AdtySiteWalletMargin && delta.IsNegative() && freeDelta.IsZero():
		// A pre-existing hold may have been underfunded when spread was
		// transferred in. Settling it consumes any spread the balance can
		// no longer cover, even though the free balance did not change.
		maturing, _ := siteSpreadMaturity(wallet, wallet.Balance, now)
		balanceAfter := decimal.Max(wallet.Balance.Add(delta), decimal.Zero)
		changes = takeSpreadMaturities(current.entries(), maturing.Sub(balanceAfter))
	case freeDelta.IsNegative():
		use := freeDelta.Neg()
		entries := current.entries()
		if change.Type == "site_earning_settlement" || change.Type == "site_referral_earning" || change.Type == "site_close_negative_settle" || change.Type == "margin_root_debit" || change.Type == "external_reversal" {
			// Debits without a traced source (including a Root margin debit) use
			// mature funds, then the oldest remaining credits so a refund or a
			// debit cannot advance a newer unlock date or wipe the later ones.
			free := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
			maturing, _ := siteSpreadMaturity(wallet, decimal.Max(free, decimal.Zero), now)
			use = use.Sub(decimal.Max(free.Sub(maturing), decimal.Zero))
		} else {
			// Internal funding uses the newest eligible spread first.
			slices.Reverse(entries)
		}
		changes = takeSpreadMaturities(entries, use)
	case freeDelta.IsPositive() && (change.RefType == "topup" || change.RefType == "site_invite" || change.RefType == "voucher"):
		var previous []model.AdtySiteWalletLedger
		if err := tx.Select("spread_maturities").
			Where("wallet_id = ? AND ref_type = ? AND ref_id = ? AND created_at > ? AND spread_maturities IS NOT NULL",
				wallet.Id, change.RefType, change.RefID, posted.Add(-siteSpreadWithdrawalDelay).Unix()).
			Find(&previous).Error; err != nil {
			return nil, nil, err
		}
		reserved := spreadSchedule{}
		for _, row := range previous {
			reserved.add(row.SpreadMaturities, now)
		}
		entries := reserved.entries()
		slices.Reverse(entries)
		changes = takeSpreadMaturities(entries, freeDelta)
	}
	current.add(changes, now)
	return current.entries(), changes, nil
}
