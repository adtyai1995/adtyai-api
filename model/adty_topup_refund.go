package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// AdtyAfterTopUpRefundedTx 在退款事务里调用（P6 按比例作废或扣回佣金，P11 还站长加赠）。
// 调用时 order.RefundQuota 已经是这次退的本金额度 P，比例用 order.RefundRatio()。
var AdtyAfterTopUpRefundedTx func(tx *gorm.DB, order *PaymentOrder) error

// AdtyAfterTopUpRefundCommitted runs after a refund transaction commits.
var AdtyAfterTopUpRefundCommitted func(order *PaymentOrder)

// AdtyTopUpRefundResult 是一次退款的结果：扣回额度 R、赠金额度 G、退的本金额度 P、应退金额（支付币种）。
type AdtyTopUpRefundResult struct {
	Ledger                 *AdtyBalanceLedger               `json:"ledger"`
	DeductedQuota          int64                            `json:"deducted_quota"`
	BonusQuota             int64                            `json:"bonus_quota"`
	RefundQuota            int64                            `json:"refund_quota"`
	RefundAmount           decimal.Decimal                  `json:"refund_amount"`
	Currency               string                           `json:"currency"`
	Facts                  *AdtyRefundPageFacts             `json:"facts,omitempty"`
	Commission             *AdtySiteCommissionRefundPreview `json:"commission,omitempty"`
	CommissionIssuedUSD    string                           `json:"commission_issued_usd,omitempty"`
	CommissionWithdrawnUSD string                           `json:"commission_withdrawn_usd,omitempty"`
	CommissionClawbackUSD  string                           `json:"commission_clawback_usd,omitempty"`
}

// FaceQuota 是订单本金 F：面额 × QuotaPerUnit 向下取整（和入账算 CreditQuota 一样），不超过 CreditQuota。
func (order *PaymentOrder) FaceQuota() int64 {
	face, err := common.WalletQuotaFromDecimalStrict(order.FaceUSD.Mul(common.QuotaPerUnitDecimal()).Floor())
	if err != nil || face < 0 {
		return 0
	}
	return min(int64(face), order.CreditQuota)
}

// RefundRatio 是退掉的本金占本金的比例 P ÷ F（0 到 1）。本金为 0 时按全退算 1。
func (order *PaymentOrder) RefundRatio() decimal.Decimal {
	face := order.FaceQuota()
	if face <= 0 {
		return decimal.NewFromInt(1)
	}
	ratio := decimal.NewFromInt(order.RefundQuota).Div(decimal.NewFromInt(face))
	return decimal.Min(decimal.Max(ratio, decimal.Zero), decimal.NewFromInt(1))
}

// refundCurrency 是应退金额的币种：到账币种，没有时用下单币种。
func (order *PaymentOrder) refundCurrency() string {
	if order.PaidCurrency != "" {
		return order.PaidCurrency
	}
	return order.PayCurrency
}

// adtyRefundAmount 算应退金额 = 实付 × P ÷ F，向下取到支付币种的最小单位：人民币 2 位；
// USDT 按网关给的实付小数位（数据库是 decimal(20,8)，先去掉末尾的 0 再数），至少 2 位。
func adtyRefundAmount(order *PaymentOrder, refundQuota, faceQuota int64) decimal.Decimal {
	if refundQuota <= 0 || faceQuota <= 0 || !order.PaidAmount.IsPositive() {
		return decimal.Zero
	}
	places := int32(2)
	if !strings.EqualFold(order.refundCurrency(), "CNY") {
		trimmed := decimal.RequireFromString(order.PaidAmount.String())
		places = max(-trimmed.Exponent(), 2)
	}
	// 先乘后除，商按最小单位做整数除法，避免中间的除法舍入。
	numerator := order.PaidAmount.Mul(decimal.NewFromInt(refundQuota)).Shift(places)
	units, _ := numerator.QuoRem(decimal.NewFromInt(faceQuota), 0)
	return units.Shift(-places)
}

// adtyRefundFigures 按当前余额算退款：扣回 R、赠金 G、退的本金额度 P、应退金额。预览和退款必须用同一套。
func adtyRefundFigures(order *PaymentOrder, balance, checkinQuota int64) (deducted, bonus, refundQuota int64, amount decimal.Decimal) {
	face := order.FaceQuota()
	bonus = order.CreditQuota - face
	if bonus < 0 {
		bonus = 0
	}
	// A.8 待履约 or un-credited gift was not credited to the spendable wallet, so a refund
	// of the paid principal must not treat that promise as already-granted gift.
	if order.GiftFulfillmentStatus == AdtyGiftFulfillmentPending || order.GiftFulfillmentStatus == AdtyGiftFulfillmentPendingReview || order.GiftFulfillmentStatus == AdtyGiftFulfillmentCanceled {
		bonus = 0
	}
	spendable := balance - checkinQuota
	if spendable < 0 {
		spendable = 0
	}
	deducted = min(max(spendable, 0), order.CreditQuota)
	refundQuota = max(deducted-bonus, 0)
	return deducted, bonus, refundQuota, adtyRefundAmount(order, refundQuota, face)
}

// PreviewAdtyTopUpRefund 只算不写。退款请求必须带上这里的 refund_quota，事务里再算一遍对不上就拒绝。
func PreviewAdtyTopUpRefund(tradeNo string) (*AdtyTopUpRefundResult, error) {
	order, err := loadPaymentOrderReadOnly(DB, tradeNo)
	if err != nil {
		return nil, err
	}
	if order.Status != common.TopUpStatusSuccess {
		return nil, common.NewMessage("Only credited orders can be refunded")
	}
	effectiveGrantedBonus, err := adtyEffectiveGrantedBonusQuotaTx(DB, order)
	if err != nil {
		return nil, err
	}
	var priorBonusAccounted int64
	hasManualRefundTable, err := AdtyTableExists(DB, &AdtyManualRefund{})
	if err != nil {
		return nil, err
	}
	if hasManualRefundTable {
		var completed []AdtyManualRefund
		if err := DB.Select("request_quota", "bonus_deducted_quota", "bonus_shortfall_quota").
			Where("trade_no = ? AND status = ?", tradeNo, AdtyManualRefundStatusCompleted).
			Find(&completed).Error; err != nil {
			return nil, err
		}
		var priorReq int64
		for _, r := range completed {
			priorReq += r.RequestQuota
			priorBonusAccounted += r.BonusDeductedQuota + r.BonusShortfallQuota
		}
		if legacyRefundQuota := order.RefundQuota - priorReq; legacyRefundQuota > 0 && order.FaceQuota() > 0 {
			fullQuota := max(order.CreditQuota-order.FaceQuota(), int64(0))
			if order.BonusUSD.IsPositive() {
				if fullDec, convErr := common.WalletQuotaFromDecimalStrict(order.BonusUSD.Mul(common.QuotaPerUnitDecimal()).Floor()); convErr == nil && int64(fullDec) > fullQuota {
					fullQuota = int64(fullDec)
				}
			}
			priorShrunk := int64(0)
			basisQuota := effectiveGrantedBonus
			if order.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled && effectiveGrantedBonus < fullQuota {
				priorShrunk = fullQuota - effectiveGrantedBonus
				basisQuota = fullQuota
			} else if order.GiftFulfillmentStatus == "" && basisQuota <= 0 {
				basisQuota = fullQuota
			}
			if basisQuota > 0 {
				legacyTarget := decimal.NewFromInt(basisQuota).Mul(decimal.NewFromInt(min(legacyRefundQuota, order.FaceQuota()))).Div(decimal.NewFromInt(order.FaceQuota())).Floor().IntPart()
				priorBonusAccounted += max(legacyTarget-priorShrunk, int64(0))
			}
		}
	} else if order.RefundQuota > 0 && order.FaceQuota() > 0 {
		baseBonus := effectiveGrantedBonus
		if baseBonus <= 0 && order.GiftFulfillmentStatus == "" {
			baseBonus = max(order.CreditQuota-order.FaceQuota(), int64(0))
		}
		if baseBonus > 0 {
			priorBonusAccounted = decimal.NewFromInt(baseBonus).Mul(decimal.NewFromInt(min(order.RefundQuota, order.FaceQuota()))).Div(decimal.NewFromInt(order.FaceQuota())).Floor().IntPart()
		}
	}
	var balance int64
	var checkin int64
	if order.TeamId > 0 {
		var lot AdtyFundBatch
		if err := DB.Where("owner_type = ? AND owner_id = ? AND kind = 'topup' AND source = ?", AdtyBalanceOwnerTeam, order.TeamId, order.TradeNo).Limit(1).Find(&lot).Error; err != nil {
			return nil, err
		}
		balance = lot.Remaining
	} else {
		balance, checkin, err = readUserQuotaForRefund(DB, order.UserId)
		if err != nil {
			return nil, err
		}
	}
	deducted, bonus, refundQuota, amount := adtyRefundFigures(order, balance, checkin)
	if order.GiftFulfillmentStatus == AdtyGiftFulfillmentFulfilled || order.RefundQuota > 0 || priorBonusAccounted > 0 {
		baseBonus := effectiveGrantedBonus
		if baseBonus <= 0 && order.GiftFulfillmentStatus == "" {
			baseBonus = max(order.CreditQuota-order.FaceQuota(), int64(0))
		}
		remainingBonus := max(baseBonus-priorBonusAccounted, int64(0))
		bonus = remainingBonus
		spendable := max(balance-checkin, 0)
		maxDeduct := max(order.FaceQuota()-order.RefundQuota, 0) + remainingBonus
		deducted = min(spendable, maxDeduct)
		refundQuota = max(deducted-bonus, 0)
		amount = adtyRefundAmount(order, refundQuota, order.FaceQuota())
	}
	facts, err := LoadAdtyRefundPageFacts(tradeNo, decimal.Zero)
	if err != nil {
		return nil, err
	}
	if facts != nil && refundQuota > facts.RefundRemainingQuota {
		refundQuota = facts.RefundRemainingQuota
		deducted = min(deducted, refundQuota+bonus)
		amount = adtyRefundAmount(order, refundQuota, order.FaceQuota())
	}
	result := &AdtyTopUpRefundResult{
		DeductedQuota: deducted, BonusQuota: bonus, RefundQuota: refundQuota,
		RefundAmount: amount, Currency: order.refundCurrency(),
	}
	preview, err := LoadSiteInviteCommissionRefundPreview(DB, tradeNo, order.RefundQuota+refundQuota, order.FaceQuota())
	if err != nil {
		return nil, err
	}
	attachSiteInviteCommissionRefundPreview(result, preview)
	if facts != nil && preview != nil {
		facts.Commission = preview
	}
	result.Facts = facts
	return result, nil
}

func attachSiteInviteCommissionRefundPreview(result *AdtyTopUpRefundResult, preview *AdtySiteCommissionRefundPreview) {
	if result == nil || preview == nil {
		return
	}
	result.Commission = preview
	result.CommissionIssuedUSD = preview.IssuedUSD
	result.CommissionWithdrawnUSD = preview.WithdrawnUSD
	result.CommissionClawbackUSD = preview.ExpectedClawbackUSD
}

// RefundQuotaToUSD converts a requested principal quota into the USD amount
// used by the manual refund application.
func RefundQuotaToUSD(quota int64) (decimal.Decimal, error) {
	if quota <= 0 {
		return decimal.Zero, common.NewMessage("Refund amount must be positive")
	}
	return decimal.NewFromInt(quota).Div(common.QuotaPerUnitDecimal()), nil
}

// RefundAdtyTopUp files the same manual refund application as a refund_usd request.
func RefundAdtyTopUp(tradeNo, reason string, operatorID int, idemKey string, expectedQuota int64) (*AdtyManualRefundResult, error) {
	requestUSD, err := RefundQuotaToUSD(expectedQuota)
	if err != nil {
		return nil, err
	}
	return ApplyAdtyTopUpManualRefund(tradeNo, reason, operatorID, idemKey, requestUSD)
}
