package helper

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	// Fallback billing expressions used only when SelfUseModeEnabled or
	// AcceptUnsetRatioModel allows an unconfigured model (equivalent to legacy
	// 37.5 ratio = $75/1M tokens, or $18.75 per call).
	unsetFallbackTokenExpr   = `tier("unset", p * 75 + c * 75)`
	unsetFallbackPerCallExpr = `tier("unset", fixed(18.75))`
)

func modelPriceNotConfiguredError(c *gin.Context, modelName string, userId int) error {
	key := i18n.MsgRelayModelPriceNotConfigured
	if model.IsAdmin(userId) {
		key = i18n.MsgRelayModelPriceNotConfiguredAdmin
	}
	return errors.New(i18n.T(c, key, map[string]any{"Model": modelName}))
}

// HandleGroupRatio checks for "auto_group" in the context and updates the group ratio and relayInfo.UsingGroup if present
func HandleGroupRatio(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) hosttypes.GroupRatioInfo {
	groupRatioInfo := hosttypes.GroupRatioInfo{
		GroupRatio:        1.0, // default ratio
		GroupSpecialRatio: -1,
	}

	// check auto group
	autoGroup, exists := ctx.Get("auto_group")
	if exists {
		logger.LogDebug(ctx, "final group: %s", autoGroup)
		relayInfo.UsingGroup = autoGroup.(string)
	}
	// Retry/resume on the same billing group must reuse the accept-time
	// snapshot and must not re-read live prices. When auto_group switches to a
	// different group, recompute the new group's ratio/site/team price while
	// preserving accept-time semantics (G.2 / R1-002).
	if snap := service.AdtyFrozenPriceSnapshot(ctx); snap != nil && (snap.BillingGroup == "" || snap.BillingGroup == relayInfo.UsingGroup) {
		return service.GroupRatioInfoFromSnapshot(snap)
	}

	groupRatioInfo.GroupRatio = ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
	groupRatioInfo.SetBilledGroupRatio(ratio_setting.GetGroupRatioDecimal(relayInfo.UsingGroup))
	// 二开：分站客户乘上站长倍率 k（任务 11.4）；渠道测试不乘，也不记站长收益
	if !relayInfo.IsChannelTest {
		billedDec, storedKDec := service.AdtyApplySiteMarkupDecimal(ctx, relayInfo.UserId, relayInfo.UsingGroup, groupRatioInfo.BilledGroupRatio(), relayInfo.OriginModelName)
		groupRatioInfo.GroupRatio = billedDec.InexactFloat64()
		groupRatioInfo.SiteMarkup = storedKDec.InexactFloat64()
		groupRatioInfo.SetBilledGroupRatio(billedDec)
	}

	return groupRatioInfo
}

// RefreshPriceDataForSelectedGroup refreshes pre-consume estimates and the
// frozen price snapshot when auto_group switches to a different billing group
// during retry (G.2 / R1-002), while keeping original acceptance timestamps.
func RefreshPriceDataForSelectedGroup(c *gin.Context, info *relaycommon.RelayInfo) error {
	if c == nil || info == nil {
		return nil
	}
	if info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.BillingMode == billing_setting.BillingModeTieredExpr {
		// Tiered billing refreshes group-dependent estimates, FreeModel, and the
		// frozen snapshot together inside PrepareTieredBillingForSelectedGroup so
		// neither Gin context nor billing_operations ever observes a stale FreeModel.
		return nil
	}
	ratioDec := info.PriceData.GroupRatioInfo.BilledGroupRatio()
	if info.PriceData.UsePrice {
		base := info.PriceData.BilledModelPrice()
		quotaDec := base.Mul(common.QuotaPerUnitDecimal()).Mul(ratioDec)
		if info.RelayFormat != types.RelayFormatTask {
			quotaDec = info.PriceData.ApplyOtherRatiosToDecimal(quotaDec)
		}
		quota, err := common.QuotaFromDecimalStrict(quotaDec)
		if err != nil {
			return err
		}
		info.PriceData.FreeModel = !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume && (ratioDec.IsZero() || base.IsZero())
		if info.PriceData.FreeModel {
			quota = 0
		}
		info.PriceData.Quota = quota
		info.PriceData.QuotaToPreConsume = quota
	}
	service.AdtyRefreshFrozenPriceSnapshotForGroup(c, info)
	return nil
}

// ModelPriceHelper resolves single-track billingexpr pricing for chat, audio,
// embedding, realtime, image, and Responses relays.
func ModelPriceHelper(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, _ *types.TokenCountMeta) (hosttypes.PriceData, error) {
	if info != nil {
		if matched := resolveBillingModelName(info.GetOriginModelName()); matched != "" && matched != info.OriginModelName {
			info.BillingModelName = matched
		}
		if service.AdtyReuseFrozenPriceData(c, info) {
			return info.PriceData, nil
		}
	}
	billingModelName := info.GetBillingModelName()
	groupRatioInfo := HandleGroupRatio(c, info)

	exprStr, exists := billing_setting.GetBillingExpr(billingModelName)
	if !exists {
		if !operation_setting.GetSelfUseModeEnabled() && (info == nil || !info.UserSetting.AcceptUnsetRatioModel) {
			return hosttypes.PriceData{}, modelPriceNotConfiguredError(c, billingModelName, info.UserId)
		}
		exprStr = unsetFallbackTokenExpr
	}
	return modelPriceHelperTiered(c, info, billingModelName, exprStr, promptTokens, groupRatioInfo)
}

// ModelPriceHelperPerCall resolves single-track billingexpr pricing for per-call
// routes (Midjourney and non-usage-schema tasks), supporting fixed(...) and
// request-conditional expressions natively.
func ModelPriceHelperPerCall(c *gin.Context, info *relaycommon.RelayInfo) (hosttypes.PriceData, error) {
	if info != nil {
		if matched := resolveBillingModelName(info.GetOriginModelName()); matched != "" && matched != info.OriginModelName {
			info.BillingModelName = matched
		}
	}
	if service.AdtyReuseFrozenPriceData(c, info) {
		return info.PriceData, nil
	}
	groupRatioInfo := HandleGroupRatio(c, info)
	billingModelName := info.GetBillingModelName()

	exprStr, exists := billing_setting.GetBillingExpr(billingModelName)
	if !exists {
		if !operation_setting.GetSelfUseModeEnabled() && (info == nil || !info.UserSetting.AcceptUnsetRatioModel) {
			return hosttypes.PriceData{}, modelPriceNotConfiguredError(c, billingModelName, info.UserId)
		}
		exprStr = unsetFallbackPerCallExpr
	}

	exprHash := billingexpr.ExprHashString(exprStr)
	usedVars := billingexpr.UsedVarsByHash(exprStr, exprHash)
	if usedVars["u"] {
		return hosttypes.PriceData{}, errors.New(i18n.T(c, i18n.MsgRelayTaskUsagePriceUnsupported, map[string]any{"Model": billingModelName}))
	}

	_, isImageRequest := info.Request.(*dto.ImageRequest)
	requestInput, err := ResolveIncomingBillingExprRequestInput(c, info, usedVars["param"] && !isImageRequest)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	if usedVars["image_count"] || (isImageRequest && usedVars["param"]) {
		requestInput, err = ResolveImageBillingRequestInput(c, info, requestInput)
		if err != nil {
			return hosttypes.PriceData{}, err
		}
	}
	if _, err := service.FreezeAdtyBillingClock(&requestInput, info.TieredBillingSnapshot, info.StartTime); err != nil {
		return hosttypes.PriceData{}, err
	}

	params := billingexpr.TokenParams{}
	// Non-fixed token expressions on per-call routes fall back to 250k prompt tokens
	// (matching the legacy modelRatio/2 USD per-call baseline).
	if !billingexpr.UsesFixedPricingByHash(exprStr, exprHash) {
		params = billingexpr.TokenParams{P: 250_000, Len: 250_000}
	}
	_, trace, err := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, params, requestInput)
	if err != nil {
		return hosttypes.PriceData{}, fmt.Errorf("model %s billing expr run failed: %w", billingModelName, err)
	}
	modelPriceDec := trace.CostDec.Div(decimal.NewFromInt(1_000_000))
	if modelPriceDec.IsNegative() {
		return hosttypes.PriceData{}, fmt.Errorf("model %s billing expr produced a negative price", billingModelName)
	}

	quota, err := common.QuotaFromDecimalStrict(modelPriceDec.Mul(common.QuotaPerUnitDecimal()).Mul(groupRatioInfo.BilledGroupRatio()))
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	freeModel := false
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		if groupRatioInfo.BilledGroupRatio().IsZero() || modelPriceDec.IsZero() {
			quota = 0
			freeModel = true
		}
	}

	priceData := hosttypes.PriceData{
		FreeModel:         freeModel,
		ModelPrice:        modelPriceDec.InexactFloat64(),
		UsePrice:          true,
		Quota:             quota,
		QuotaToPreConsume: quota,
		GroupRatioInfo:    groupRatioInfo,
	}
	priceData.SetBilledModelPrice(modelPriceDec)
	if info != nil {
		info.PriceData = priceData
		service.AdtyFreezeRequestPriceSnapshot(c, info)
	}
	return priceData, nil
}

func HasModelBillingConfig(modelName string) bool {
	return billing_setting.HasBillingExpr(modelName)
}

// HasPriceOrRatioEntry reports whether name has a configured or built-in
// billing expression after wildcard normalization.
func HasPriceOrRatioEntry(name string) bool {
	return billing_setting.HasBillingExpr(name)
}

func resolveBillingModelName(origin string) string {
	var candidates []string
	if !reasoning.ParseModelModifiers(origin).HasModifiers() {
		candidates = append(candidates, origin)
	}
	candidates = append(candidates, hostreasoning.CanonicalBillingModelNames(origin)...)
	base := hostreasoning.BaseModelName(origin)
	// DeepSeek thinking tails (-none/-low/-max) bill at the base model's price,
	// with or without @ modifiers after them.
	if deepSeekBase, _, _, ok := reasoning.ParseDeepSeekV4ThinkingSuffix(base); ok && !model_setting.ShouldPreserveThinkingSuffix(base) {
		candidates = append(candidates, deepSeekBase)
	}
	candidates = append(candidates, base)

	seen := make(map[string]struct{}, len(candidates))
	matched := ""
	for _, name := range candidates {
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		if HasPriceOrRatioEntry(name) {
			matched = name
			break
		}
	}
	if matched == "" {
		matched = base
	}
	return matched
}

func modelPriceHelperTiered(c *gin.Context, info *relaycommon.RelayInfo, billingModelName, exprStr string, promptTokens int, groupRatioInfo hosttypes.GroupRatioInfo) (hosttypes.PriceData, error) {
	exprHash := billingexpr.ExprHashString(exprStr)
	usedVars := billingexpr.UsedVarsByHash(exprStr, exprHash)
	if usedVars["u"] {
		return hosttypes.PriceData{}, errors.New(i18n.T(c, i18n.MsgRelayTaskUsagePriceUnsupported, map[string]any{"Model": billingModelName}))
	}
	fixedPricing := billingexpr.UsesFixedPricingByHash(exprStr, exprHash)
	value, _ := c.Get(jsplugin.ContextKeyRelayEndpoint)
	if endpoint, ok := value.(jsplugin.PinnedEndpoint); ok && !fixedPricing {
		for _, candidate := range endpoint.Candidates {
			pluginKey := candidate.Plugin.Meta.Key
			if _, overridden := billing_setting.GetPluginBillingExpr(pluginKey, endpoint.Model); overridden {
				continue
			}
			if _, overridden := billing_setting.GetPluginBillingExpr(pluginKey, endpoint.MappedModel); endpoint.MappedModel != "" && overridden {
				continue
			}
			taskBillingModel := endpoint.Model
			if billing_setting.GetBillingMode(taskBillingModel) != billing_setting.BillingModeTieredExpr {
				taskBillingModel = endpoint.MappedModel
			}
			// Task expressions return USD; ordinary expressions return USD *
			// 1M. Even a constant without u() cannot safely serve both contracts.
			if taskBillingModel == billingModelName {
				return hosttypes.PriceData{}, errors.New(i18n.T(c, i18n.MsgRelaySharedTaskPriceNeedsOverride, map[string]any{"Model": billingModelName, "Plugin": pluginKey}))
			}
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAIRealtime {
		if fixedPricing {
			return hosttypes.PriceData{}, fmt.Errorf("fixed pricing is not supported for Realtime requests")
		}
		hasTokenVar := usedVars["p"] || usedVars["c"] || usedVars["cr"] || usedVars["cc"] ||
			usedVars["cc1h"] || usedVars["cc12h"] || usedVars["ai"] || usedVars["ao"] ||
			usedVars["img"] || usedVars["img_cr"]
		if !hasTokenVar {
			return hosttypes.PriceData{}, fmt.Errorf("constant usage-independent pricing is not supported for Realtime requests")
		}
	}

	preConsumeMultiplier, err := operation_setting.InputPreConsumeMultiplier()
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	_, isImageRequest := info.Request.(*dto.ImageRequest)
	requestInput, err := ResolveIncomingBillingExprRequestInput(c, info, usedVars["param"] && !isImageRequest)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	if usedVars["image_count"] || (isImageRequest && usedVars["param"]) {
		requestInput, err = ResolveImageBillingRequestInput(c, info, requestInput)
		if err != nil {
			return hosttypes.PriceData{}, err
		}
	}
	localTime, err := service.FreezeAdtyBillingClock(&requestInput, info.TieredBillingSnapshot, info.StartTime)
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	_, trace, err := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, billingexpr.TokenParams{
		P:   float64(promptTokens),
		C:   0,
		Len: float64(promptTokens),
	}, requestInput)
	if err != nil {
		return hosttypes.PriceData{}, fmt.Errorf("model %s tiered expr run failed: %w", billingModelName, err)
	}

	// Expression coefficients are $/1M tokens prices; convert to quota the same way per-call billing does.
	quotaBeforeGroupDec := trace.CostDec.Div(decimal.NewFromInt(1_000_000)).Mul(common.QuotaPerUnitDecimal())
	// Scale the reservation, preserving the expression's context-length tier
	// and leaving actual settlement and fixed request prices unchanged.
	if trace.BillingUnit != billingexpr.BillingUnitRequest {
		quotaBeforeGroupDec = quotaBeforeGroupDec.Mul(decimal.NewFromFloat(preConsumeMultiplier))
	}
	quotaBeforeGroup := quotaBeforeGroupDec.InexactFloat64()
	billedGroupRatio := groupRatioInfo.BilledGroupRatio()
	preConsumedQuota, err := common.QuotaFromDecimalStrict(quotaBeforeGroupDec.Mul(billedGroupRatio))
	if err != nil {
		return hosttypes.PriceData{}, err
	}

	freeModel := false
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		if billedGroupRatio.IsZero() || (trace.BillingUnit == billingexpr.BillingUnitRequest && trace.CostDec.IsZero()) {
			preConsumedQuota = 0
			freeModel = true
		}
	}

	snapshot := &billingexpr.BillingSnapshot{
		EstimatedImageCount:              trace.ImageCount,
		BillingMode:                      billing_setting.BillingModeTieredExpr,
		ModelName:                        billingModelName,
		ExprString:                       exprStr,
		ExprHash:                         exprHash,
		GroupRatio:                       groupRatioInfo.GroupRatio,
		GroupRatioDecimal:                billedGroupRatio.String(),
		EstimatedPromptTokens:            promptTokens,
		EstimatedCompletionTokens:        0,
		PreConsumeMultiplier:             preConsumeMultiplier,
		EstimatedQuotaBeforeGroup:        quotaBeforeGroup,
		EstimatedQuotaBeforeGroupDecimal: quotaBeforeGroupDec.String(),
		EstimatedQuotaAfterGroup:         preConsumedQuota,
		EstimatedTier:                    trace.MatchedTier,
		EstimatedBillingUnit:             trace.BillingUnit,
		EstimatedFixedPrice:              trace.FixedPrice,
		QuotaPerUnit:                     float64(common.FixedQuotaPerUnit),
		ExprVersion:                      billingexpr.ExprVersion(exprStr),
		AcceptedAt:                       requestInput.AcceptedUnix,
		BusinessTimezone:                 requestInput.BusinessTimezone,
		AcceptedLocal:                    localTime,
	}
	info.TieredBillingSnapshot = snapshot
	info.BillingRequestInput = &requestInput

	priceData := hosttypes.PriceData{
		FreeModel:         freeModel,
		GroupRatioInfo:    groupRatioInfo,
		QuotaToPreConsume: preConsumedQuota,
	}

	logger.LogDebug(c, "model_price_helper_tiered result: model=%s preConsume=%d quotaBeforeGroup=%.2f groupRatio=%.2f tier=%s", billingModelName, preConsumedQuota, quotaBeforeGroup, groupRatioInfo.GroupRatio, trace.MatchedTier)

	info.PriceData = priceData
	service.AdtyFreezeRequestPriceSnapshot(c, info)
	return priceData, nil
}
