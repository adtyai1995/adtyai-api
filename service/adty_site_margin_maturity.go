package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

// A full refund must wait for the last outstanding spread credit.
func fullMarginRefundAvailableAt(margin *model.AdtySiteWallet, now int64) int64 {
	var latest int64
	for _, credit := range margin.SpreadMaturities {
		if credit.UnlockAt > now && credit.AmountUSD.IsPositive() {
			latest = max(latest, credit.UnlockAt)
		}
	}
	return latest
}

// The full refund may leave funds credited after the request in the wallet.
// Every still-maturing dollar must fit in that unreserved remainder.
func checkSiteMarginRefundMaturity(margin *model.AdtySiteWallet, remaining decimal.Decimal, now int64) error {
	maturing, _ := siteSpreadMaturity(margin, margin.Balance, now)
	if maturing.IsPositive() && maturing.GreaterThan(remaining) {
		return common.NewMessage("Transferred spread earnings must mature before the full margin balance can be withdrawn.")
	}
	return nil
}
