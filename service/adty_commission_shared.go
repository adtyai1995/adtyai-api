package service

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Shared internal helpers for main-site referral and subsite customer invite
// commission clawback lower-bound calculation and withdrawal destination validation.
// Business isolation rules (separate holds, rates, and ledgers) remain owned by
// referral_*.go and adty_site_*.go respectively.

func adtyCommissionAmountToQuota(amount decimal.Decimal) (int64, error) {
	q, err := common.WalletQuotaFromDecimalStrict(amount.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil {
		return 0, err
	}
	return int64(q), nil
}

// adtyQueryCommissionClawbackByRefIDTx returns total negative balance-ledger clawback
// quota grouped by ref_id for one user and ref_type.
func adtyQueryCommissionClawbackByRefIDTx(tx *gorm.DB, userID int, refType string, refIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(refIDs))
	if len(refIDs) == 0 {
		return out, nil
	}
	type clawSumRow struct {
		RefId string
		Total int64
	}
	var clawRows []clawSumRow
	if err := tx.Model(&model.AdtyBalanceLedger{}).
		Select("ref_id, COALESCE(SUM(-delta_quota), 0) AS total").
		Where("user_id = ? AND type = ? AND ref_type = ? AND ref_id IN ? AND delta_quota < 0",
			userID, model.AdtyLedgerTypeCommissionTransfer, refType, refIDs).
		Group("ref_id").
		Scan(&clawRows).Error; err != nil {
		return nil, err
	}
	for _, cr := range clawRows {
		out[cr.RefId] = cr.Total
	}
	return out, nil
}

// adtyCommissionProvableMergedLotReclaim computes the R4-12 mathematically provable
// reclaimable quota from a legacy combined balance-transfer fund lot:
//
//	siblingClawed  = sum_c min(max(totalClawed[c] - allocInOthers[c], 0), allocInThis[c])
//	otherProtected = max(lotOriginal - ownQuota - siblingClawed, 0)
//	provable       = max(lotRemaining - otherProtected, 0)
func adtyCommissionProvableMergedLotReclaim[ID comparable](
	lotOriginal, lotRemaining, ownQuota int64,
	siblingIDs []ID,
	allocThisByComm, allocOthersByComm, totalClawedByComm map[ID]int64,
) int64 {
	var siblingClawed int64
	for _, cid := range siblingIDs {
		provableFromThis := min(max(totalClawedByComm[cid]-allocOthersByComm[cid], 0), allocThisByComm[cid])
		siblingClawed += provableFromThis
	}
	otherProtected := max(lotOriginal-ownQuota-siblingClawed, 0)
	provable := lotRemaining - otherProtected
	if provable <= 0 {
		return 0
	}
	return provable
}

func adtyCanonicalReferralQR(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if name, ok := extractReferralAssetName(trimmed); ok {
		return "/api/referral-assets/" + name
	}
	return trimmed
}

func validateAdtyCommissionUSDTWithdraw(rawNetwork, rawAccountNo string, enabledNetworks []string) (network, accountNo string, err error) {
	network = strings.ToUpper(strings.TrimSpace(rawNetwork))
	accountNo = strings.TrimSpace(rawAccountNo)
	if !slices.Contains(enabledNetworks, network) {
		return "", "", common.NewMessage("This USDT network is not enabled")
	}
	if !ValidateUSDTAddress(network, accountNo) {
		return "", "", common.NewMessage("The address does not match the {{network}} network", map[string]any{"network": network})
	}
	return network, accountNo, nil
}

func validateAdtyCommissionAlipayWithdrawTx(tx *gorm.DB, userID int, rawName, rawAccountNo, rawQR string) (name, accountNo, canonicalQR string, err error) {
	name = strings.TrimSpace(rawName)
	accountNo = strings.TrimSpace(rawAccountNo)
	if name == "" || accountNo == "" {
		return "", "", "", common.NewMessage("Enter the payee real name and Alipay account")
	}
	if utf8.RuneCountInString(name) > 64 || utf8.RuneCountInString(accountNo) > 128 {
		return "", "", "", common.NewMessage("Invalid parameters")
	}
	if trimmedQR := strings.TrimSpace(rawQR); trimmedQR != "" {
		if !validReferralQR(trimmedQR) {
			return "", "", "", common.NewMessage("Invalid payment QR code")
		}
		var ok bool
		canonicalQR, ok = IsOwnedReferralAssetTx(tx, userID, model.ReferralAssetPurposeWithdrawalQR, trimmedQR)
		if !ok {
			return "", "", "", common.NewMessage("Invalid payment QR code")
		}
	}
	return name, accountNo, canonicalQR, nil
}
