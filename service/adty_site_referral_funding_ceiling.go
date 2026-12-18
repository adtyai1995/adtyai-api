package service

import (
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// Zero is an explicit lack of proof. In particular Realtime has no per-turn
// invitation reservation and a stream can debit an unlimited number of turns.
func siteInviteQuotaCeiling(c *gin.Context, info *relaycommon.RelayInfo, price *model.RequestPriceSnapshot) int64 {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost || info.IsChannelTest ||
		info.RelayFormat == types.RelayFormatOpenAIRealtime || info.RelayMode == relayconstant.RelayModeRealtime ||
		price == nil || price.BillingGroup == "" || price.BillingGroup == "auto" ||
		price.BillingGroup != info.UsingGroup || info.TokenGroup != info.UsingGroup {
		return 0
	}
	ratio, ok := price.BilledGroupRatioDecimal()
	if !ok || !ratio.IsPositive() || !ratio.Equal(info.PriceData.GroupRatioInfo.BilledGroupRatio()) {
		return 0
	}
	task := info.TaskRelayInfo != nil
	snap := info.TieredBillingSnapshot
	var beforeGroup decimal.Decimal
	if snap != nil {
		billed, valid := model.ParseSnapshotDecimal(snap.GroupRatioDecimal)
		if !valid || !ratio.Equal(billed) || snap.TaskUsageBilling != task || snap.BillingMode != model.BillingUnitTieredExpr || price.BillingUnit != model.BillingUnitTieredExpr {
			return 0
		}
		var request billingexpr.RequestInput
		var limits map[string]int
		if task {
			if billingexpr.UsesChatQuantities(snap.ExprString) {
				return 0
			}
			limits = siteInviteTaskUsageLimits(c, snap)
		} else if info.BillingRequestInput != nil {
			request = *info.BillingRequestInput
		}
		if !task && (info.RelayFormat == types.RelayFormatOpenAIAlphaSearch || info.RelayFormat == types.RelayFormatDeepSeekTools) {
			// Both raw handlers settle with a literal empty Usage.
			result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, request)
			if err != nil || result.Clamp != nil {
				return 0
			}
			beforeGroup = result.ActualQuotaBeforeGroupDec
		} else {
			beforeGroup, ok = billingexpr.QuotaCeilingBeforeGroup(snap, request, limits)
			if !ok {
				return 0
			}
		}
	} else {
		base, valid := price.ModelPriceDecimal()
		if !valid || !info.PriceData.UsePrice || price.BillingUnit != model.BillingUnitPerCall ||
			base.IsNegative() || !base.Equal(info.PriceData.BilledModelPrice()) {
			return 0
		}
		data := clonePriceData(info.PriceData)
		if task {
			// A submit hook can replace the entire legacy multiplier map.
			plugin := siteInviteTaskPlugin(c)
			if plugin == nil || plugin.Engine == nil || plugin.Engine.HasExport("extractUsageOnSubmit") {
				return 0
			}
			if slices.Contains(constant.TaskPricePatches, info.OriginModelName) {
				data.ReplaceOtherRatios(nil)
			}
		} else if info.RelayFormat == types.RelayFormatOpenAIImage {
			data.AddOtherRatio("n", dto.MaxImageN)
		} else if info.RelayFormat == types.RelayFormatOpenAIAudio && len(data.OtherRatios()) != 0 {
			return 0
		}
		beforeGroup = data.ApplyOtherRatiosToDecimal(base.Mul(common.QuotaPerUnitDecimal()))
	}
	total := beforeGroup.Mul(ratio)
	if !task {
		tools, proven := siteInviteToolCeiling(c, info, price)
		if !proven {
			return 0
		}
		total = total.Add(tools)
		if snap != nil {
			// TryTieredSettle can retain a rounded reservation and then add
			// tools. Verify this alternative against the independent bound.
			// A pre-consume multiplier is never an upper bound on usage.
			baseQuota, err := common.QuotaFromPositiveDecimalStrict(beforeGroup.Mul(ratio))
			if err != nil || snap.EstimatedQuotaAfterGroup > baseQuota {
				return 0
			}
			// A cheaper attempt may inherit an earlier wallet debit. It must
			// still fit the original promise, including this attempt's tools.
			retained := max(info.FinalPreConsumedQuota, snap.EstimatedQuotaAfterGroup)
			total = decimal.Max(total, decimal.NewFromInt(int64(retained)).Add(tools))
		}
	}
	quota, err := common.QuotaFromPositiveDecimalStrict(total)
	if err != nil {
		return 0
	}
	return int64(quota)
}

func siteInviteTaskPlugin(c *gin.Context) *jsplugin.LoadedPlugin {
	for _, key := range []string{jsplugin.ContextKeyPinnedPlugin, jsplugin.ContextKeyPinnedEndpoint, jsplugin.ContextKeyPinnedRoute} {
		if value, exists := c.Get(key); exists {
			switch pinned := value.(type) {
			case jsplugin.PinnedPlugin:
				return pinned.Plugin
			case jsplugin.PinnedEndpoint:
				return pinned.Plugin
			case jsplugin.PinnedRoute:
				return pinned.Plugin
			}
			return nil
		}
	}
	return nil
}

// Completion overlays validated facts from the pinned plugin and mapped model.
// The schema, rather than the spelling of a key like "seconds", owns its unit.
func siteInviteTaskUsageLimits(c *gin.Context, snap *billingexpr.BillingSnapshot) map[string]int {
	plugin := siteInviteTaskPlugin(c)
	if plugin == nil || plugin.Meta.Key != snap.PluginKey {
		return nil
	}
	schema, _ := plugin.Meta.UsageForModels(snap.UpstreamModelName, snap.ModelName)
	limits := make(map[string]int)
	for key, field := range schema {
		if field.Type != "number" {
			continue
		}
		switch field.Unit {
		case "second":
			limits[key] = relaycommon.MaxTaskDurationSeconds
		case "count":
			limits[key] = dto.MaxImageN
		case "token", "credit":
			limits[key] = common.MaxQuota
		}
	}
	return limits
}

// CheckSiteInviteResponsesUpgrade covers the last routing decision after
// admission. A live policy change must not add unbacked hosted tools.
func CheckSiteInviteResponsesUpgrade(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	session, ok := info.Billing.(*BillingSession)
	if !ok || session.inviteCeiling == 0 {
		return nil
	}
	upgraded := *info
	upgraded.RelayFormat = types.RelayFormatOpenAIResponses
	// Settlement restores the client mode, including the search-preview fallback.
	price := AdtyFrozenPriceSnapshot(c)
	if price == nil || !session.invitePromiseCovers(model.BillingOperation{
		SiteId: price.SiteId, SiteInviteQuotaCeiling: siteInviteQuotaCeiling(c, &upgraded, price),
	}) {
		return wrapDurableReserveError(model.ErrBillingOperationConflict)
	}
	return nil
}

func siteInviteToolCeiling(c *gin.Context, info *relaycommon.RelayInfo, price *model.RequestPriceSnapshot) (decimal.Decimal, bool) {
	if len(price.ToolPrices) == 0 {
		// The normal surcharge path would read live prices.
		return decimal.Zero, false
	}
	// Only one attempt settles. InitChannelMeta clears prior tool counts, so
	// take the maximum over possible routes, never their sum.
	probe := *info
	probe.ResponsesUsageInfo = nil
	summary := textQuotaSummary{ModelName: info.GetBillingModelName(), GroupRatio: info.PriceData.GroupRatioInfo.GroupRatio}
	switch info.RelayFormat {
	case types.RelayFormatOpenAIAlphaSearch, types.RelayFormatDeepSeekTools:
		if info.RelayFormat == types.RelayFormatOpenAIAlphaSearch {
			probe.SetBillableToolCount(dto.BuildInToolWebSearchPreview, 1)
		}
		return calculateTextToolCallSurcharge(c, &probe, &summary), true
	case types.RelayFormatOpenAI:
		switch info.RelayMode {
		case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions, relayconstant.RelayModeModerations, relayconstant.RelayModeEdits:
		default:
			return decimal.Zero, false
		}
	case types.RelayFormatClaude, types.RelayFormatGemini, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction,
		types.RelayFormatOpenAIImage, types.RelayFormatOpenAIAudio, types.RelayFormatEmbedding, types.RelayFormatRerank:
	default:
		return decimal.Zero, false
	}
	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	if channelType == 0 {
		channelType = info.GetChannelType()
	}
	policy := model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy
	routes := make(map[int]bool)
	addRoute := func(kind, id int) {
		upgraded := (info.RelayMode == relayconstant.RelayModeChatCompletions || info.RelayFormat == types.RelayFormatClaude) &&
			ShouldChatCompletionsUseResponsesPolicy(policy, id, kind, info.OriginModelName)
		routes[kind] = routes[kind] || upgraded || info.RelayFormat == types.RelayFormatOpenAIResponses
	}
	addRoute(channelType, common.GetContextKeyInt(c, constant.ContextKeyChannelId))
	if plan := (&RetryParam{Ctx: c}).requestChannelPlan(); plan != nil {
		for _, candidate := range plan.candidates {
			addRoute(candidate.Type, candidate.Id)
		}
	}
	var highest decimal.Decimal
	for kind, responses := range routes {
		probe.ResponsesUsageInfo = nil
		// Vendor counts can arrive without a client declaration. Use the
		// same per-key host limits and frozen price lookup as settlement.
		for key := range price.ToolPrices {
			count := siteInviteToolLimit(info, kind, responses, key)
			if count > 0 {
				probe.SetBillableToolCount(key, count)
			}
		}
		highest = decimal.Max(highest, calculateTextToolCallSurcharge(c, &probe, &summary))
		if strings.HasSuffix(summary.ModelName, "search-preview") && hasRecordedHostedSearchCall(&probe) {
			// The model-name fallback can cost more than a free vendor search.
			probe.SetBillableToolCount(dto.BuildInToolWebSearch, 0)
			probe.SetBillableToolCount(dto.BuildInToolWebSearchPreview, 0)
			highest = decimal.Max(highest, calculateTextToolCallSurcharge(c, &probe, &summary))
		}
	}
	return highest, true
}

func siteInviteToolLimit(info *relaycommon.RelayInfo, kind int, responses bool, key string) int {
	// The native OpenAI image, audio and rerank decoders have no tool
	// counters. Chat (including the embedding fallback) counts custom calls.
	native := kind == constant.ChannelTypeOpenAI || kind == constant.ChannelTypeOpenRouter || kind == constant.ChannelTypeZhipu || kind == constant.ChannelTypeAzure || kind == constant.ChannelTypeXai
	if native && !responses {
		switch info.RelayFormat {
		case types.RelayFormatOpenAIImage, types.RelayFormatOpenAIAudio, types.RelayFormatRerank:
			return 0
		}
	}
	if !operation_setting.IsBuiltInToolPriceKey(key) {
		return relaycommon.MaxBillableToolCallCount
	}
	// The executing adaptor owns vendor-specific counters. Shared and
	// cross-protocol adaptors can also record the protocol's hosted tools.
	switch key {
	case dto.BuildInToolGoogleSearch, relaycommon.GoogleSearchGroundedPromptTool:
		if native || kind == constant.ChannelTypeAnthropic {
			return 0
		}
		if key == relaycommon.GoogleSearchGroundedPromptTool {
			return 1
		}
	case "bing_web_search":
		if kind != 0 && (kind != constant.ChannelTypeAzure || !responses) {
			return 0
		}
	case "x_search_posts", "x_search_profiles":
		if kind != 0 && kind != constant.ChannelTypeXai {
			return 0
		}
	case "deepseek_search", "deepseek_fetch":
		if kind != 0 && kind != constant.ChannelTypeDeepSeek {
			return 0
		}
	case "search_strategy_turbo", "search_strategy_agent":
		if kind != 0 && kind != constant.ChannelTypeAli {
			return 0
		}
		if key == "search_strategy_turbo" {
			return 1
		}
	case dto.BuildInToolWebSearch, dto.BuildInToolWebSearchPreview, dto.BuildInToolFileSearch, dto.BuildInToolImageGeneration:
		if native && !responses &&
			!(kind == constant.ChannelTypeXai && key == dto.BuildInToolWebSearch) &&
			!(kind == constant.ChannelTypeZhipu && info.RelayFormat == types.RelayFormatClaude && key == dto.BuildInToolWebSearch) {
			return 0
		}
		if kind == constant.ChannelTypeGemini || kind == constant.ChannelTypeAnthropic && key != dto.BuildInToolWebSearch {
			return 0
		}
		if key == dto.BuildInToolImageGeneration {
			return dto.MaxImageN
		}
	default:
		if native {
			return 0
		}
	}
	return relaycommon.MaxBillableToolCallCount
}
