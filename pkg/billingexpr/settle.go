package billingexpr

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// snapshotQuotaPerUnitDecimal is the financial authority for converting
// expression output into internal quota. Official USD books always enforce the
// fixed 1 USD = 500,000 scale (DEC-001).
func snapshotQuotaPerUnitDecimal(snap *BillingSnapshot) decimal.Decimal {
	if snap != nil && snap.QuotaPerUnit != 0 && snap.QuotaPerUnit != float64(common.FixedQuotaPerUnit) {
		common.SysError(common.LogText("ignoring non-standard snapshot quota_per_unit=%v; enforcing fixed %d", snap.QuotaPerUnit, common.FixedQuotaPerUnit))
	}
	return common.QuotaPerUnitDecimal()
}

func groupRatioDecimal(snap *BillingSnapshot) (decimal.Decimal, error) {
	if snap == nil {
		return decimal.Zero, fmt.Errorf("billing snapshot is nil")
	}
	if raw := strings.TrimSpace(snap.GroupRatioDecimal); raw != "" {
		parsed, err := decimal.NewFromString(raw)
		if err != nil {
			return decimal.Zero, fmt.Errorf("invalid billing snapshot group_ratio_decimal %q: %w", raw, err)
		}
		if parsed.IsNegative() {
			return decimal.Zero, fmt.Errorf("billing snapshot group ratio must be non-negative")
		}
		return parsed, nil
	}
	if math.IsNaN(snap.GroupRatio) || math.IsInf(snap.GroupRatio, 0) || snap.GroupRatio < 0 {
		return decimal.Zero, fmt.Errorf("billing snapshot group ratio must be finite and non-negative")
	}
	return decimal.NewFromFloat(snap.GroupRatio), nil
}

// quotaConversionDecimal converts raw expression output to quota based on the
// expression version. Intermediate math stays in decimal; the caller rounds
// once when producing the billed integer amount.
func quotaConversionDecimal(exprOutput decimal.Decimal, snap *BillingSnapshot) decimal.Decimal {
	unit := snapshotQuotaPerUnitDecimal(snap)
	if snap != nil && snap.TaskUsageBilling {
		return exprOutput.Mul(unit)
	}
	return exprOutput.Mul(unit).Div(decimal.NewFromInt(1_000_000))
}

// ComputeTieredQuota runs the Expr from a frozen BillingSnapshot against
// actual token counts and returns the settlement result.
func ComputeTieredQuota(snap *BillingSnapshot, params TokenParams) (TieredResult, error) {
	return ComputeTieredQuotaWithRequest(snap, params, RequestInput{})
}

func ComputeTieredQuotaWithRequest(snap *BillingSnapshot, params TokenParams, request RequestInput) (TieredResult, error) {
	if snap == nil {
		return TieredResult{}, fmt.Errorf("billing snapshot is nil")
	}
	if snap.TaskUsageBilling && UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
		return TieredResult{}, fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	if snap.AcceptedAt > 0 {
		request.AcceptedUnix = snap.AcceptedAt
		request.AcceptedAt = time.Unix(snap.AcceptedAt, 0).UTC()
	}
	if snap.BusinessTimezone != "" {
		request.BusinessTimezone = snap.BusinessTimezone
	}
	if len(request.Headers) == 0 && len(snap.FrozenHeaders) > 0 {
		request.Headers = snap.FrozenHeaders
	}
	if len(request.Body) == 0 && len(request.FrozenParams) == 0 && len(snap.FrozenParams) > 0 {
		request.FrozenParams = snap.FrozenParams
	}
	_, trace, err := RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, params, request)
	if err != nil {
		return TieredResult{}, err
	}

	groupRatioDec, err := groupRatioDecimal(snap)
	if err != nil {
		return TieredResult{}, err
	}
	quotaBeforeGroupDec := quotaConversionDecimal(trace.CostDec, snap)
	if quotaBeforeGroupDec.IsNegative() {
		return TieredResult{}, fmt.Errorf("computed quota before group ratio must be non-negative")
	}
	afterGroupDec := quotaBeforeGroupDec.Mul(groupRatioDec)
	if afterGroupDec.IsNegative() {
		return TieredResult{}, fmt.Errorf("computed quota after group ratio must be non-negative")
	}
	afterGroup, clamp := common.QuotaFromDecimalChecked(afterGroupDec)
	if afterGroup < 0 {
		return TieredResult{}, fmt.Errorf("computed quota after group ratio must be non-negative")
	}
	if afterGroupDec.IsPositive() && afterGroup == 0 {
		afterGroup = 1
	}
	crossed := trace.MatchedTier != snap.EstimatedTier

	result := TieredResult{
		ImageCount:                trace.ImageCount,
		BillingUnit:               trace.BillingUnit,
		FixedPrice:                trace.FixedPrice,
		ActualQuotaBeforeGroup:    quotaBeforeGroupDec.InexactFloat64(),
		ActualQuotaBeforeGroupDec: quotaBeforeGroupDec,
		ActualQuotaAfterGroup:     afterGroup,
		MatchedTier:               trace.MatchedTier,
		RequestRules:              trace.RequestRules,
		CrossedTier:               crossed,
		Clamp:                     clamp,
	}
	if trace.BillingUnit == BillingUnitToken && UsedVarsByHash(snap.ExprString, snap.ExprHash)["img_cr"] {
		result.BillingTokens = &params
	}
	return result, nil
}
