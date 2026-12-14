package service

import (
	"crypto/sha256"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	adtyPriceFactorsContextKey    = "adty_price_factors"
	AdtyPriceSnapshotContextKey   = "adty_price_snapshot"
	adtyFrozenPriceDataContextKey = "adty_frozen_price_data"
)

func clonePriceData(price hosttypes.PriceData) hosttypes.PriceData {
	out := price
	if ratios := price.OtherRatios(); len(ratios) > 0 {
		out.ReplaceOtherRatios(ratios)
	} else {
		out.ReplaceOtherRatios(nil)
	}
	return out
}

// adtyPriceFactors holds the exact decimal ratios captured while applying the
// official G.2 formula, in group-ratio space (multipliers on the model base).
type adtyPriceFactors struct {
	RuleVersion        string
	BillingGroup       string
	GroupRatio         decimal.Decimal
	StoredK            decimal.Decimal
	RetailK            decimal.Decimal
	TeamPricingVersion int64
	TeamRuleVersion    int64
	TeamPriceSource    string
	MarkupRatio        decimal.Decimal
	CostFactor         decimal.Decimal
	SupplyPrice        decimal.Decimal
	SellPrice          decimal.Decimal
	TeamPayRatio       decimal.Decimal
	TeamID             int64
	TeamApplied        bool
	SupplyFloor        decimal.Decimal
	FloorApplied       bool
	SiteId             int
	SiteOwnerUserId    int
	MainSite           bool
}

func adtyRememberPriceFactors(c *gin.Context, factors adtyPriceFactors) {
	if c != nil {
		c.Set(adtyPriceFactorsContextKey, factors)
	}
}

func adtyPriceFactorsFromContext(c *gin.Context) (adtyPriceFactors, bool) {
	if c == nil {
		return adtyPriceFactors{}, false
	}
	value, ok := c.Get(adtyPriceFactorsContextKey)
	if !ok {
		return adtyPriceFactors{}, false
	}
	factors, ok := value.(adtyPriceFactors)
	return factors, ok
}

func adtyDefaultPriceFactors(group string, groupRatio decimal.Decimal) adtyPriceFactors {
	return adtyPriceFactors{
		BillingGroup: group,
		GroupRatio:   groupRatio,
		StoredK:      decimal.NewFromInt(1),
		MarkupRatio:  decimal.Zero,
		CostFactor:   decimal.NewFromInt(1),
		SupplyPrice:  groupRatio,
		SellPrice:    groupRatio,
		MainSite:     true,
	}
}

// AdtyFrozenPriceSnapshot returns the immutable G.2-11 snapshot recorded at
// accept / precharge, if the official field set is present.
func AdtyFrozenPriceSnapshot(c *gin.Context) *model.RequestPriceSnapshot {
	if c == nil {
		return nil
	}
	value, ok := c.Get(AdtyPriceSnapshotContextKey)
	if !ok {
		return nil
	}
	switch snap := value.(type) {
	case *model.RequestPriceSnapshot:
		if snap != nil && snap.HasOfficialFields() {
			return snap
		}
	case model.RequestPriceSnapshot:
		if snap.HasOfficialFields() {
			clone := snap
			return &clone
		}
	}
	return nil
}

// AdtyFreezeRequestPriceSnapshot records the official G.2-11 snapshot on the
// request context. It is a no-op when a complete snapshot is already present.
func AdtyFreezeRequestPriceSnapshot(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	if _, exists := c.Get(adtyFrozenPriceDataContextKey); !exists {
		c.Set(adtyFrozenPriceDataContextKey, clonePriceData(info.PriceData))
	}
	if existing := AdtyFrozenPriceSnapshot(c); existing != nil {
		if info.FrozenToolPrices == nil && existing.ToolPrices != nil {
			info.FrozenToolPrices = existing.ToolPrices
		}
		return
	}
	snap := buildRequestPriceSnapshot(c, info)
	if snap == nil || !snap.HasOfficialFields() {
		return
	}
	info.FrozenToolPrices = snap.ToolPrices
	c.Set(AdtyPriceSnapshotContextKey, snap)
}

// AdtyRefreshFrozenPriceSnapshotForGroup refreshes the frozen snapshot and
// PriceData when auto_group switches to a different billing group on retry,
// while strictly preserving the original accept-time timestamp (G.2).
func AdtyRefreshFrozenPriceSnapshotForGroup(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil {
		return
	}
	prev := AdtyFrozenPriceSnapshot(c)
	c.Set(adtyFrozenPriceDataContextKey, clonePriceData(info.PriceData))
	snap := buildRequestPriceSnapshot(c, info)
	if snap == nil || !snap.HasOfficialFields() {
		return
	}
	if prev != nil {
		if prev.AcceptedAt > 0 {
			snap.AcceptedAt = prev.AcceptedAt
		}
		if prev.AcceptedLocal != "" {
			snap.AcceptedLocal = prev.AcceptedLocal
		}
		if prev.BusinessTimezone != "" && snap.BusinessTimezone == "" {
			snap.BusinessTimezone = prev.BusinessTimezone
		}
		if prev.ToolPrices != nil {
			snap.ToolPrices = prev.ToolPrices
		}
	}
	info.FrozenToolPrices = snap.ToolPrices
	c.Set(AdtyPriceSnapshotContextKey, snap)
}

func buildRequestPriceSnapshot(c *gin.Context, info *relaycommon.RelayInfo) *model.RequestPriceSnapshot {
	price := info.PriceData
	factors, hasQuote := adtyPriceFactorsFromContext(c)
	if !hasQuote {
		group := info.UsingGroup
		groupRatio := price.GroupRatioInfo.BilledGroupRatio()
		if !price.GroupRatioInfo.HasBilledGroupRatio() && price.GroupRatioInfo.GroupRatio != 0 {
			groupRatio = decimal.NewFromFloat(price.GroupRatioInfo.GroupRatio)
		}
		factors = adtyDefaultPriceFactors(group, groupRatio)
	}
	if factors.BillingGroup == "" {
		factors.BillingGroup = info.UsingGroup
	}

	unit := model.BillingUnitPerToken
	base := price.BilledModelRatio()
	if price.UsePrice {
		unit = model.BillingUnitPerCall
		base = price.BilledModelPrice()
	}
	if info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.BillingMode == "tiered_expr" {
		unit = model.BillingUnitTieredExpr
	}

	finalRatio := price.GroupRatioInfo.BilledGroupRatio()
	if billed, found := AdtyBilledGroupRatioFromContext(c); found {
		finalRatio = billed
	} else if finalRatio.IsZero() && !factors.SellPrice.IsZero() {
		finalRatio = factors.SellPrice
	}

	acceptedAt := time.Now().Unix()
	if !info.StartTime.IsZero() {
		acceptedAt = info.StartTime.Unix()
	}

	modelName := info.GetBillingModelName()
	if modelName == "" {
		modelName = info.OriginModelName
	}
	basePrice := base.String()
	finalPrice := base.Mul(finalRatio).String()
	supplyCost := base.Mul(factors.SupplyPrice).String()
	sellPrice := base.Mul(factors.SellPrice).String()
	// A tiered_expr request is priced by its expression, not by a base ratio.
	// Freeze "no base price" instead of a zero: a zero would sit next to the
	// amount actually billed and contradict it (model.HasOfficialFields refuses
	// fabricated zeros, and the backfill never writes them either).
	if unit == model.BillingUnitTieredExpr && !base.IsPositive() {
		basePrice, finalPrice, supplyCost, sellPrice = "", "", "", ""
	}
	freeModel := price.FreeModel ||
		(price.UsePrice && base.IsZero() && price.HasBilledModelPrice()) ||
		(!price.UsePrice && base.IsZero() && price.HasBilledModelRatio())
	ruleVersion := factors.RuleVersion
	if ruleVersion == "" {
		ruleVersion = "platform"
	}
	if tiered := info.TieredBillingSnapshot; tiered != nil {
		ruleVersion += ":expr:" + tiered.ExprHash
		if tiered.AcceptedAt != 0 {
			acceptedAt = tiered.AcceptedAt
		}
	}
	snap := &model.RequestPriceSnapshot{
		SchemaVersion:    model.RequestPriceSnapshotVersion,
		ModelName:        modelName,
		ModelBasePrice:   basePrice,
		BillingGroup:     factors.BillingGroup,
		GroupRatio:       factors.GroupRatio.String(),
		SiteCostFactor:   factors.CostFactor.String(),
		SiteMarkupRatio:  factors.MarkupRatio.String(),
		FinalPrice:       finalPrice,
		Currency:         model.RequestPriceCurrencyUSD,
		BillingUnit:      unit,
		AcceptedAt:       acceptedAt,
		RuleVersion:      ruleVersion,
		SupplyCost:       supplyCost,
		SellPrice:        sellPrice,
		SiteId:           factors.SiteId,
		SiteOwnerUserId:  factors.SiteOwnerUserId,
		MainSite:         factors.MainSite || factors.SiteId == 0,
		FreeModel:        freeModel,
		BilledGroupRatio: finalRatio.String(),
		StoredMarkupK:    factors.StoredK.String(),
		ToolPrices:       operation_setting.SnapshotToolPricesForModel(modelName),
	}
	if tiered := info.TieredBillingSnapshot; tiered != nil {
		snap.BusinessTimezone = tiered.BusinessTimezone
		snap.AcceptedLocal = tiered.AcceptedLocal
	}
	if factors.RetailK.IsPositive() {
		snap.RetailMarkupK = factors.RetailK.String()
	}
	if hasQuote {
		snap.PayerKind = model.BillingPayerPersonal
	}
	if factors.TeamApplied {
		snap.PayerKind = model.BillingPayerTeam
		snap.PayerTeamID = factors.TeamID
		snap.TeamPricingVersion = factors.TeamPricingVersion
		snap.TeamRuleVersion = factors.TeamRuleVersion
		snap.TeamPriceSource = factors.TeamPriceSource
		snap.TeamApplied = true
		snap.TeamPayRatio = factors.TeamPayRatio.String()
	}
	if factors.FloorApplied && basePrice != "" {
		snap.SupplyPriceFloor = base.Mul(factors.SupplyFloor).String()
	}
	if price.UsePrice {
		snap.ModelPrice = basePrice
	} else if basePrice != "" && (price.HasBilledModelRatio() || price.ModelRatio != 0 || unit == model.BillingUnitPerToken) {
		snap.ModelRatio = basePrice
	}
	if completion := price.BilledCompletionRatio(); price.HasBilledCompletionRatio() || price.CompletionRatio != 0 {
		snap.CompletionRatio = completion.String()
	}
	if price.CacheRatio != 0 {
		snap.CacheRatio = decimal.NewFromFloat(price.CacheRatio).String()
	}
	if audio := price.BilledAudioRatio(); price.HasBilledAudioRatio() || price.AudioRatio != 0 {
		snap.AudioRatio = audio.String()
	}
	if audioCompletion := price.BilledAudioCompletionRatio(); price.HasBilledAudioCompletionRatio() || price.AudioCompletionRatio != 0 {
		snap.AudioCompletionRatio = audioCompletion.String()
	}
	// A model/base, supply or team change can also affect the effective price.
	// Fingerprint the frozen pricing inputs independently of request identity.
	terms := *snap
	terms.AcceptedAt = 0
	terms.AcceptedLocal = ""
	if encoded, err := common.Marshal(terms); err == nil {
		snap.RuleVersion = fmt.Sprintf("%s:%x", ruleVersion, sha256.Sum256(encoded))
	}

	return snap
}

// GroupRatioInfoFromSnapshot rebuilds the billed group ratio from the frozen
// decimal snapshot so retries do not re-read live prices.
func GroupRatioInfoFromSnapshot(snap *model.RequestPriceSnapshot) hosttypes.GroupRatioInfo {
	info := hosttypes.GroupRatioInfo{}
	if snap == nil {
		return info
	}
	if billed, ok := snap.BilledGroupRatioDecimal(); ok {
		info.GroupRatio = billed.InexactFloat64()
		info.SetBilledGroupRatio(billed)
	}
	info.SiteMarkup = snap.LegacyMarkupFloat()
	return info
}

func applySnapshotToBillingOperation(row *model.BillingOperation, snap *model.RequestPriceSnapshot) {
	if row == nil || snap == nil {
		return
	}
	encoded, err := model.EncodeRequestPriceSnapshot(snap)
	if err != nil || encoded == "" {
		return
	}
	row.PriceSnapshot = encoded
	if snap.SiteId > 0 {
		row.SiteId = snap.SiteId
		row.SiteOwnerUserId = snap.SiteOwnerUserId
	}
	if k := snap.LegacyMarkupFloat(); k != 0 {
		row.SiteMarkup = k
	}
	if d := snap.LegacyCostFactorFloat(); d != 0 {
		row.SiteCostFactor = d
	}
}

func applySnapshotToQuotaInfo(info QuotaInfo, snap *model.RequestPriceSnapshot) QuotaInfo {
	if snap == nil {
		return info
	}
	if billed, ok := snap.BilledGroupRatioDecimal(); ok {
		info = withBilledGroupRatio(info, billed)
	}
	if d, ok := snap.ModelRatioDecimal(); ok {
		info.ModelRatio = d.InexactFloat64()
		info.ModelRatioDecimal = d
		info.hasModelRatioDecimal = true
	}
	if d, ok := snap.ModelPriceDecimal(); ok && snap.BillingUnit == model.BillingUnitPerCall {
		info.ModelPrice = d.InexactFloat64()
		info.ModelPriceDecimal = d
		info.hasModelPriceDecimal = true
		info.UsePrice = true
	}
	if d, ok := snap.CompletionRatioDecimal(); ok {
		info.CompletionRatioDecimal = d
		info.hasCompletionRatioDecimal = true
	}
	if d, ok := snap.AudioRatioDecimal(); ok {
		info.AudioRatioDecimal = d
		info.hasAudioRatioDecimal = true
	}
	if d, ok := snap.AudioCompletionRatioDecimal(); ok {
		info.AudioCompletionRatioDecimal = d
		info.hasAudioCompletionRatioDecimal = true
	}
	return info
}

// AdtyReuseFrozenPriceData reports whether this call should return the already
// frozen PriceData. A snapshot for a different model on a reused context is
// not reused, so accept-time helpers can still price a new request.
func AdtyReuseFrozenPriceData(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c == nil || info == nil {
		return false
	}
	snap := AdtyFrozenPriceSnapshot(c)
	if snap == nil {
		return false
	}
	name := info.GetBillingModelName()
	if name == "" {
		name = info.OriginModelName
	}
	if snap.ModelName != "" && name != "" && snap.ModelName != name && snap.ModelName != info.OriginModelName {
		return false
	}
	if info.UsingGroup != "" && snap.BillingGroup != "" && snap.BillingGroup != info.UsingGroup {
		return false
	}
	if v, exists := c.Get(adtyFrozenPriceDataContextKey); exists {
		if frozenBase, ok := v.(hosttypes.PriceData); ok {
			info.PriceData = clonePriceData(frozenBase)
		}
	}
	return info.PriceData.ModelRatio != 0 || info.PriceData.ModelPrice != 0 || info.PriceData.UsePrice || info.PriceData.FreeModel || info.PriceData.QuotaToPreConsume != 0 || info.PriceData.Quota != 0 || info.TieredBillingSnapshot != nil
}
