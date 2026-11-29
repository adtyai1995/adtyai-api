package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ownerTransfer = "owner_self_use_transfer"

var ErrAdtyOwnerWalletReview = common.NewMessage("Contact the platform to reconcile this historical site account")

// ReviewAdtyPooledSiteFinance is a no-op since site ownership handovers and
// adty_site_ownerships have been permanently retired.
func ReviewAdtyPooledSiteFinance(tx *gorm.DB, siteID int) error {
	return nil
}

// ownerEarningsWalletTx returns the available and frozen balances of wallet.
func ownerEarningsWalletTx(tx *gorm.DB, siteID, ownerID int, wallet *model.AdtySiteWallet) (decimal.Decimal, decimal.Decimal, error) {
	if wallet == nil {
		return decimal.Zero, decimal.Zero, nil
	}
	available := wallet.Balance.Sub(wallet.FrozenUSD).Sub(wallet.ExcessFrozenUSD)
	if available.IsNegative() {
		available = decimal.Zero
	}
	return available, wallet.FrozenUSD, nil
}
