package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type TaskSubmitResult struct {
	UpstreamTaskID string
	TaskData       []byte
	ClientResponse any
	Platform       constant.TaskPlatform
	Quota          int
	Immediate      *relaycommon.TaskInfo
	PluginState    []byte
	//PerCallPrice   types.PriceData
}

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel 只提交一次），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if !exist {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	// 锁定到原始任务的渠道，不重放已发出的提交
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	// R7-07 / R8-05: Enforce current group/model channel authorization on remix/continuation
	// so callers cannot reuse a high-tier origin task channel under a cheaper or disallowed group.
	if info.OriginModelName != "" {
		if info.UsingGroup == "auto" {
			return service.TaskErrorWrapperLocal(errors.New("auto group has been retired; select a specific group"), "task_channel_forbidden", http.StatusForbidden)
		}
		if info.UsingGroup != "" {
			if !service.SelectedBillingGroupAllowed(c, info.UsingGroup, info.OriginModelName) || !model.IsChannelEnabledForGroupModel(info.UsingGroup, info.OriginModelName, ch.Id) {
				return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is not allowed for this group"), "task_channel_forbidden", http.StatusForbidden)
			}
		}
	}
	info.LockedChannel = ch
	// R14-009: Preserve the origin task's plugin binding on NewAPI/TaskPlugin locked
	// channels, and let controller/relay.go run SetupContextForSelectedChannel on attempt 0
	// instead of partially writing context keys here and skipping full channel setup.
	if c.GetString("expected_task_plugin_key") == "" {
		if ch.Type == constant.ChannelTypeNewAPI && originTask.Platform != "" && ch.GetSetting().BindsTaskPlugin(string(originTask.Platform)) {
			c.Set("expected_task_plugin_key", string(originTask.Platform))
		} else if ch.Type == constant.ChannelTypeTaskPlugin && ch.GetSetting().TaskPluginKey != "" {
			c.Set("expected_task_plugin_key", ch.GetSetting().TaskPluginKey)
		}
	}

	// R13-025: Expose origin task payload and prior usage facts to plugin hooks
	// (e.g., Sora remix tiered billing expressions evaluating u("seconds")/u("size")).
	originFacts := map[string]any{}
	if originTask.PrivateData.BillingContext != nil && originTask.PrivateData.BillingContext.TieredSnapshot != nil {
		for k, v := range originTask.PrivateData.BillingContext.TieredSnapshot.UsageFacts {
			originFacts[k] = v
		}
	}
	if originTask.PrivateData.CompletionBilling != nil {
		for k, v := range originTask.PrivateData.CompletionBilling.UsageFacts {
			originFacts[k] = v
		}
	}
	if len(originFacts) == 0 {
		originFacts = nil
	}
	hasOriginRef := false
	for i := range info.OriginTasks {
		if info.OriginTasks[i].TaskID == originTask.TaskID {
			if len(info.OriginTasks[i].UsageFacts) == 0 && len(originFacts) > 0 {
				info.OriginTasks[i].UsageFacts = originFacts
			}
			hasOriginRef = true
			break
		}
	}
	if !hasOriginRef {
		info.OriginTasks = append(info.OriginTasks, relaycommon.OriginTaskRef{
			TaskID:         originTask.TaskID,
			UpstreamTaskID: originTask.GetUpstreamTaskID(),
			Action:         originTask.Action,
			Status:         string(originTask.Status),
			Data:           append([]byte(nil), originTask.Data...),
			UsageFacts:     originFacts,
		})
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		originRatios := map[string]float64{}
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				originRatios[s] = f
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			originRatios["seconds"] = float64(seconds)
			originRatios["size"] = 1
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				originRatios["size"] = 1.666667
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
		if len(originRatios) > 0 {
			info.TaskOriginOtherRatios = originRatios
		}
	}

	return nil
}

// ApplyChannelPin copies plugin-declared origin-task facts from the prepare
// context onto RelayInfo and locks submissions to the resolved origin channel.
func ApplyChannelPin(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if info == nil {
		return nil
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	if tasks, ok := common.GetContextKeyType[[]*model.Task](c, constant.ContextKeyOriginTasks); ok {
		refs := make([]relaycommon.OriginTaskRef, 0, len(tasks))
		for _, task := range tasks {
			if task == nil {
				continue
			}
			refs = append(refs, relaycommon.OriginTaskRef{
				TaskID:         task.TaskID,
				UpstreamTaskID: task.GetUpstreamTaskID(),
				Action:         task.Action,
				Status:         string(task.Status),
				Data:           append([]byte(nil), task.Data...),
			})
		}
		info.OriginTasks = refs
	}
	pin, found, _ := service.GetChannelConstraints(c).ResolvedPin()
	if !found || (pin.Source != dto.PinSourceOriginTask && pin.RetryMode != dto.PinRetrySameChannel) {
		return nil
	}
	ch, err := model.CacheGetChannel(pin.ChannelId)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "origin_task_channel_disabled", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "origin_task_channel_disabled", http.StatusBadRequest)
	}
	info.LockedChannel = ch
	return nil
}

// ApplyOriginTaskAffinity is the compatibility name for ApplyChannelPin.
func ApplyOriginTaskAffinity(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	return ApplyChannelPin(c, info)
}

// TaskRetryPriceMismatch skips a candidate before submission. It is not an
// upstream failure and does not consume a submission attempt.
const TaskRetryPriceMismatch = "task_retry_price_mismatch"

// A matching estimate cannot prove that completion will use the same price.
// Check every referenced field, including branches not taken at reservation.
func taskRetryMeterCompatible(accepted *billingexpr.BillingSnapshot, candidate jsplugin.PinnedPlugin, upstream string, facts map[string]any) bool {
	original, ok := candidate.Generation.Get(accepted.PluginKey)
	if !ok || candidate.Plugin == nil {
		return false
	}
	from, _ := original.Meta.UsageForModels(accepted.UpstreamModelName, accepted.ModelName)
	to, _ := candidate.Plugin.Meta.UsageForModels(upstream, accepted.ModelName)
	for key := range billingexpr.UsedUsageKeys(accepted.ExprString) {
		a, hasA := from[key]
		b, hasB := to[key]
		if !hasA || !hasB || a.Type != b.Type || a.Unit != b.Unit || !slices.Equal(a.Enum, b.Enum) {
			return false
		}
		// Quantities can change, but a different request option must not
		// silently move the customer to another tariff.
		oldValue, hadValue := accepted.UsageFacts[key]
		newValue, hasValue := facts[key]
		if hadValue != hasValue || (a.Type != "number" && oldValue != newValue) {
			return false
		}
	}
	return true
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（重试时补足差额）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 共享控制器编排负责未落库退款、最终额度预留、落库和结算。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	info.InitChannelMeta(c)

	// 1. 确定 platform → 创建适配器 → 验证请求
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	platform, adaptor := getTaskAdaptorForRequest(c, platform)
	if adaptor == nil {
		code, message := TaskPlatformUnavailableError(platform)
		return nil, service.TaskErrorWrapperLocal(errors.New(message), code, http.StatusBadRequest)
	}
	// buildSubmitRequest runs during validation and the unreleased plugin
	// contract exposes this host-generated id to that hook.
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}
	adaptor.Init(info)
	// Plugin submit hooks run during ValidateRequestAndSetAction and cache the
	// upstream body. OriginModelName is already seeded on that line (protocol
	// resolved_task_model, legacy submit, or GenRelayInfo original_model), so
	// map before validation. The empty-name CoverTaskActionToModelName
	// synthesis happens after validate and cannot move; skip the late block
	// when early mapping ran so a chain is never applied twice.
	mappedBeforeValidate := info.OriginModelName != ""
	if mappedBeforeValidate {
		info.UpstreamModelName = info.OriginModelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}

	// 2. 确定模型名称
	modelName := info.OriginModelName
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	if !mappedBeforeValidate {
		info.OriginModelName = modelName
		info.UpstreamModelName = modelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}

	// 4. 换插件或映射只允许更换兼容的计量来源，客户成交条件在首次预扣时冻结。
	info.OriginModelName = modelName
	prevSnapshot := info.TieredBillingSnapshot
	prevPrice := info.PriceData
	var priceData types.PriceData
	var err error
	pluginKey := c.GetString("task_plugin_key")
	pinnedValue, _ := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinnedPlugin, _ := pinnedValue.(jsplugin.PinnedPlugin)
	if pinnedPlugin.Plugin != nil {
		pluginKey = pinnedPlugin.Plugin.Meta.Key
	}
	exprStr, overridden, exists := billing_setting.ResolveTaskBillingExpr(pluginKey, modelName, info.UpstreamModelName)
	useTiered := exists || billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr
	acceptedPrice := service.AdtyFrozenPriceSnapshot(c)
	if acceptedPrice != nil && (acceptedPrice.BillingGroup != info.UsingGroup || acceptedPrice.ModelName != info.GetBillingModelName()) {
		return nil, service.TaskErrorWrapperLocal(errors.New("task retry would change the billed group or model"), TaskRetryPriceMismatch, http.StatusBadRequest)
	}
	changedMeter := prevSnapshot != nil && (prevSnapshot.PluginKey != pluginKey || prevSnapshot.UpstreamModelName != info.UpstreamModelName)
	if prevSnapshot != nil {
		if !prevSnapshot.TaskUsageBilling || prevSnapshot.ModelName != modelName || (changedMeter && (!exists || exprStr != prevSnapshot.ExprString)) {
			return nil, service.TaskErrorWrapperLocal(errors.New("incompatible task retry pricing"), TaskRetryPriceMismatch, http.StatusBadRequest)
		}
		exprStr, useTiered, exists = prevSnapshot.ExprString, true, true
	} else if acceptedPrice != nil && useTiered {
		return nil, service.TaskErrorWrapperLocal(errors.New("task retry would change the billing unit"), TaskRetryPriceMismatch, http.StatusBadRequest)
	}
	if prevSnapshot == nil && exists && !billing_setting.TaskPriceExpr(exprStr, overridden, false) {
		return nil, service.TaskErrorWrapper(fmt.Errorf("task model %s pricing is not configured for plugin %s: expression cannot read chat request quantities", modelName, pluginKey), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
	}
	if useTiered {
		provider, supported := adaptor.(channel.TaskUsageFactsProvider)
		if billingexpr.UsesFixedPricing(exprStr) {
			return nil, service.TaskErrorWrapper(fmt.Errorf("fixed pricing is not supported for task usage expressions"), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		if billingexpr.UsesChatQuantities(exprStr) {
			return nil, service.TaskErrorWrapper(fmt.Errorf("task usage expressions cannot read chat request quantities such as token counts or image_count"), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		if !exists || !supported {
			return nil, service.TaskErrorWrapper(fmt.Errorf("task model %s has no usage expression or meter", modelName), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		sharedModel := pinnedPlugin.Generation.SharedModel(modelName) || pinnedPlugin.Generation.SharedModel(info.UpstreamModelName)
		if prevSnapshot == nil && pinnedPlugin.Plugin != nil {
			schema, _ := pinnedPlugin.Plugin.Meta.UsageForModels(info.UpstreamModelName, modelName)
			if sharedModel && !billing_setting.TaskExprCompatible(exprStr, schema) {
				return nil, service.TaskErrorWrapper(fmt.Errorf("task model %s pricing is not configured for plugin %s", modelName, pluginKey), "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
			}
		}
		var facts map[string]any
		if validatedProvider, ok := adaptor.(channel.TaskValidatedUsageFactsProvider); ok {
			facts, err = validatedProvider.ExtractUsageFactsValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			facts = provider.ExtractUsageFacts(c, info)
		}
		if changedMeter && !taskRetryMeterCompatible(prevSnapshot, pinnedPlugin, info.UpstreamModelName, facts) {
			return nil, service.TaskErrorWrapperLocal(errors.New("incompatible task retry usage"), TaskRetryPriceMismatch, http.StatusBadRequest)
		}
		exprHash := billingexpr.ExprHashString(exprStr)
		var input billingexpr.RequestInput
		if prevSnapshot != nil {
			input.Headers = prevSnapshot.FrozenHeaders
			input.FrozenParams = prevSnapshot.FrozenParams
		} else {
			usedVars := billingexpr.UsedVarsByHash(exprStr, exprHash)
			var inputErr error
			input, inputErr = helper.ResolveIncomingBillingExprRequestInput(c, info, usedVars["param"])
			if inputErr != nil {
				return nil, service.TaskErrorWrapperLocal(inputErr, "model_price_error", http.StatusBadRequest)
			}
			if usedVars["param"] && len(input.Body) == 0 && c != nil {
				if rawReq, ok := c.Get("task_request"); ok && rawReq != nil {
					if encoded, encErr := common.Marshal(rawReq); encErr == nil {
						input.Body = encoded
					}
				}
			}
		}
		input.Usage = facts
		localTime, err := service.FreezeAdtyBillingClock(&input, prevSnapshot, info.StartTime)
		if err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_price_error", http.StatusBadRequest)
		}
		cost, trace, runErr := billingexpr.RunExprByHashWithRequest(exprStr, exprHash, billingexpr.TokenParams{}, input)
		if runErr != nil || cost < 0 {
			if runErr == nil {
				runErr = fmt.Errorf("negative task expression result")
			}
			return nil, service.TaskErrorWrapper(runErr, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		frozenHeaders, frozenParams, freezeErr := billingexpr.FreezeRequestInputs(exprStr, exprHash, input)
		if freezeErr != nil {
			return nil, service.TaskErrorWrapper(freezeErr, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		groupRatioInfo := helper.HandleGroupRatio(c, info)
		beforeGroupDec := trace.CostDec.Mul(common.QuotaPerUnitDecimal())
		groupRatioDec := groupRatioInfo.BilledGroupRatio()
		quota, quotaErr := common.QuotaFromPositiveDecimalStrict(beforeGroupDec.Mul(groupRatioDec))
		if quotaErr != nil {
			return nil, service.TaskErrorWrapper(quotaErr, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		freeModel := quota == 0 && !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
		priceData = types.PriceData{Quota: quota, QuotaToPreConsume: quota, FreeModel: freeModel, GroupRatioInfo: groupRatioInfo}
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
			BillingMode:                      billing_setting.BillingModeTieredExpr,
			ModelName:                        modelName,
			PluginKey:                        pluginKey,
			UpstreamModelName:                info.UpstreamModelName,
			ExprString:                       exprStr,
			ExprHash:                         exprHash,
			GroupRatio:                       groupRatioInfo.GroupRatio,
			GroupRatioDecimal:                groupRatioDec.String(),
			EstimatedQuotaBeforeGroup:        beforeGroupDec.InexactFloat64(),
			EstimatedQuotaBeforeGroupDecimal: beforeGroupDec.String(),
			EstimatedQuotaAfterGroup:         quota,
			EstimatedTier:                    trace.MatchedTier,
			QuotaPerUnit:                     float64(common.FixedQuotaPerUnit),
			ExprVersion:                      billingexpr.ExprVersion(exprStr),
			TaskUsageBilling:                 true,
			UsageFacts:                       facts,
			FrozenHeaders:                    frozenHeaders,
			FrozenParams:                     frozenParams,
			AcceptedAt:                       input.AcceptedUnix,
			BusinessTimezone:                 input.BusinessTimezone,
			AcceptedLocal:                    localTime,
		}
	} else {
		priceData, err = helper.ModelPriceHelperPerCall(c, info)
		if err != nil {
			return nil, service.TaskErrorWrapper(err, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
	}
	// R14-008 / R2-60: Read immutable preset OtherRatios populated once by
	// ResolveOriginTask before the retry loop, instead of reading back mutated
	// ratios from info.PriceData which would compound across channel retries.
	presetRatios := info.TaskOriginOtherRatios
	info.PriceData = priceData

	// 5. 计费估算：让适配器根据用户请求提供 OtherRatios（时长、分辨率等）
	//    必须在 ModelPriceHelperPerCall 之后调用（它会重建 PriceData）。
	//    ResolveOriginTask 可能已在 remix 路径中预设了 OtherRatios，此处合并。
	if info.TieredBillingSnapshot == nil {
		for k, v := range presetRatios {
			info.PriceData.AddOtherRatio(k, v)
		}
		var estimatedRatios map[string]float64
		if validatedProvider, ok := adaptor.(channel.TaskValidatedBillingProvider); ok {
			estimatedRatios, err = validatedProvider.EstimateBillingValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			estimatedRatios = adaptor.EstimateBilling(c, info)
		}
		for k, v := range estimatedRatios {
			info.PriceData.AddOtherRatio(k, v)
		}
		if acceptedPrice != nil && (!prevPrice.BilledModelPrice().Equal(info.PriceData.BilledModelPrice()) ||
			!maps.Equal(prevPrice.OtherRatios(), info.PriceData.OtherRatios())) {
			info.PriceData = prevPrice
			return nil, service.TaskErrorWrapperLocal(errors.New("incompatible task retry multiplier"), TaskRetryPriceMismatch, http.StatusBadRequest)
		}
	}

	// 6. 将 OtherRatios 应用到基础额度（精确十进制 + 严格溢出拒单）
	if info.TieredBillingSnapshot == nil && !slices.Contains(constant.TaskPricePatches, modelName) {
		var baseDec decimal.Decimal
		if info.PriceData.UsePrice {
			baseDec = info.PriceData.BilledModelPrice().Mul(common.QuotaPerUnitDecimal()).Mul(info.PriceData.GroupRatioInfo.BilledGroupRatio())
		} else {
			baseDec = info.PriceData.BilledModelRatio().Div(decimal.NewFromInt(2)).Mul(common.QuotaPerUnitDecimal()).Mul(info.PriceData.GroupRatioInfo.BilledGroupRatio())
		}
		quota, quotaErr := common.QuotaFromPositiveDecimalStrict(info.PriceData.ApplyOtherRatiosToDecimal(baseDec))
		if quotaErr != nil {
			return nil, service.TaskErrorWrapper(quotaErr, "model_price_error", http.StatusBadRequest, common.UpstreamAddresses(c)...)
		}
		info.PriceData.Quota = quota
	}

	// 7. 按原成交条件为本次用量预留额度，提交前仍须校验已承诺的返佣上限。
	if service.AdtyTeamPriceBlocked(c) {
		taskErr := service.TaskErrorWrapperLocal(service.ErrAdtyTeamInvalid, "team_price_blocked", http.StatusForbidden)
		taskErr.NoRetry = true
		return nil, taskErr
	}
	if prevSnapshot != nil || info.Billing != nil {
		if snapErr := service.SyncBillingGroupSnapshotWithContext(c, info); snapErr != nil {
			return nil, service.TaskErrorFromAPIError(snapErr)
		}
	}
	if info.Billing != nil || !info.PriceData.FreeModel || info.QuotaClamp != nil {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, info.PriceData.Quota, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	} else {
		if apiErr := service.FreezeRequestBillingPayer(c, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	}

	// 8. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}

	// 9. 发送请求（R3-12: 提交脱离客户端取消，必须同步解绑预扣租约心跳避免早断连超 2 分钟误退款）
	if session, ok := info.Billing.(*service.BillingSession); ok {
		submitTTL := 120 * time.Second
		if common.RelayTimeout > 0 {
			if configured := time.Duration(common.RelayTimeout) * time.Second; configured > submitTTL {
				submitTTL = configured
			}
		}
		if constant.TaskPluginProtocolTimeoutSeconds > 0 {
			if pluginTimeout := time.Duration(constant.TaskPluginProtocolTimeoutSeconds) * time.Second; pluginTimeout > submitTTL {
				submitTTL = pluginTimeout
			}
		}
		session.DetachReservationHeartbeat(submitTTL + 2*time.Minute)
	}
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		taskErr := service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
		if IsAmbiguousTaskSubmitTransportError(err) {
			taskErr.NoRetry = true
			if c != nil {
				c.Set("task_submit_ambiguous", true)
			}
		}
		return nil, taskErr
	}
	if resp == nil {
		taskErr := service.TaskErrorWrapperLocal(errors.New("upstream returned an empty response"), "fail_to_fetch_task", http.StatusBadGateway)
		taskErr.NoRetry = true
		if c != nil {
			c.Set("task_submit_ambiguous", true)
		}
		return nil, taskErr
	}
	defer resp.Body.Close()
	// Any 2xx is a successful submission: task APIs commonly answer 201 Created
	// or 202 Accepted, and parseSubmitResponse receives the exact status code.
	if resp.StatusCode/100 != 2 {
		const maxTaskUpstreamErrorBytes = 4 << 10
		responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxTaskUpstreamErrorBytes))
		errText := strings.TrimSpace(string(responseBody))
		if errText == "" {
			errText = fmt.Sprintf("upstream returned status %d", resp.StatusCode)
		}
		safeErr := common.SanitizeOutboundError(errors.New(errText), info.ApiKey, info.ChannelSetting.Proxy)
		taskErr := service.TaskErrorWrapper(safeErr, "fail_to_fetch_task", resp.StatusCode, common.UpstreamAddresses(c)...)
		if operation_setting.IsAmbiguousTimeoutStatusCode(resp.StatusCode) {
			taskErr.NoRetry = true
			if c != nil {
				c.Set("task_submit_ambiguous", true)
				c.Set("task_submit_traffic_excluded", service.ExcludeTaskSubmitFailure(resp.StatusCode, responseBody))
			}
		}
		return nil, taskErr
	}

	// 10. Parse only. The controller presents the response after the durable
	// task barrier and billing settlement.
	// A 2xx envelope can still be a business rejection. Observe JSON as the
	// adaptor reads it, without consuming the stream or persisting its body.
	var envelope taskSubmitEnvelope
	if common.NormalizedContentMediaType(resp.Header.Get("Content-Type")) != "text/event-stream" {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.TeeReader(resp.Body, &envelope), resp.Body}
	}
	parsed, taskErr := adaptor.ParseResponse(c, resp, info)
	if taskErr != nil {
		taskErr.NoRetry = true
		if c != nil {
			c.Set("task_submit_ambiguous", true)
			c.Set("task_submit_traffic_excluded", service.ExcludeTaskSubmitFailure(resp.StatusCode, envelope))
		}
		return nil, taskErr
	}
	if parsed == nil {
		parseErr := service.TaskErrorWrapperLocal(errors.New("task adaptor returned an empty response"), "plugin_submit_response_invalid", http.StatusBadGateway)
		parseErr.NoRetry = true
		if c != nil {
			c.Set("task_submit_ambiguous", true)
		}
		return nil, parseErr
	}

	// 11. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusFailure {
		finalQuota = 0
	} else if parsed.Immediate != nil && strings.TrimSpace(parsed.Immediate.UsageExtractError) != "" {
		// Delivery succeeded, but its measured charge is unresolved. Keep the
		// reservation and let the durable task's review flag block earnings.
	} else if snap := info.TieredBillingSnapshot; snap != nil {
		if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusSuccess && len(parsed.Immediate.UsageFacts) > 0 {
			// Estimate the reservation increase without replacing the original
			// facts until the delivery transaction selects the winning result.
			settlement, _, err := service.EvaluateTaskCompletionUsage(snap, parsed.Immediate.UsageFacts)
			if err != nil {
				logger.LogWarn(c, common.LogText("task immediate usage settlement failed; retaining reserved quota: %v", err))
				parsed.Immediate.UsageExtractError = "completion usage billing evaluation failed"
			} else {
				finalQuota = settlement.ActualQuotaAfterGroup
				noteTaskQuotaClamp(info, settlement.Clamp)
			}
		}
	} else {
		if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, parsed.TaskData); len(adjustedRatios) > 0 {
			if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
				// 基于调整后的 ratios 重新计算 quota
				finalQuota = adjustedQuota
				info.PriceData.ReplaceOtherRatios(adjustedRatios)
				info.PriceData.Quota = finalQuota
			}
		}
	}

	// Keep the original estimate for a conflicting replay until insert.
	return &TaskSubmitResult{
		UpstreamTaskID: parsed.UpstreamTaskID,
		TaskData:       parsed.TaskData,
		ClientResponse: parsed.ClientResponse,
		Platform:       platform,
		Quota:          finalQuota,
		Immediate:      parsed.Immediate,
		PluginState:    parsed.PluginState,
	}, nil
}

// Match the error envelope budget used for non-2xx submissions. Reading
// larger inline media must still succeed without duplicating the payload.
type taskSubmitEnvelope []byte

func (e *taskSubmitEnvelope) Write(p []byte) (int, error) {
	const limit = 4 << 10
	*e = append(*e, p[:min(len(p), limit-len(*e))]...)
	return len(p), nil
}

// IsAmbiguousTaskSubmitTransportError reports whether an error from DoRequest
// occurred after the HTTP request may already have been sent to the upstream
// provider (e.g. response header timeout, EOF, or broken connection after write),
// as opposed to a pre-send dial/lookup failure.
func IsAmbiguousTaskSubmitTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, channel.ErrAmbiguousTaskSubmitTransport) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && strings.EqualFold(opErr.Op, "dial") {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host") || strings.Contains(msg, "dial tcp") {
		return false
	}
	return strings.Contains(msg, "awaiting headers") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "timeout")
}

// recalcQuotaFromRatios 根据 adjustedRatios 用精确十进制重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	var baseDec decimal.Decimal
	if info.PriceData.UsePrice {
		baseDec = info.PriceData.BilledModelPrice().Mul(common.QuotaPerUnitDecimal()).Mul(info.PriceData.GroupRatioInfo.BilledGroupRatio())
	} else {
		baseDec = info.PriceData.BilledModelRatio().Div(decimal.NewFromInt(2)).Mul(common.QuotaPerUnitDecimal()).Mul(info.PriceData.GroupRatioInfo.BilledGroupRatio())
	}
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	resultDec := priceData.ApplyOtherRatiosToDecimal(baseDec)
	quota, clamp := common.QuotaFromPositiveDecimalChecked(resultDec)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		return service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		logger.LogError(c, common.LogText("task fetch copy response body failed: %s", err.Error()))
	}
	return nil
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !originTask.ResultRetrievable() {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	isOpenAIVideoAPI := strings.HasPrefix(c.Request.RequestURI, "/v1/videos/")

	// Gemini/Vertex 支持实时查询：仅对未终态任务从上游拉取最新状态，避免过期 LRO 404 覆写终态
	if originTask.Status != model.TaskStatusSuccess && originTask.Status != model.TaskStatusFailure {
		if realtimeResp := tryRealtimeFetch(c.Request.Context(), originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
			respBody = realtimeResp
			return
		}
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo（优先按任务冻结插件获取）
	if isOpenAIVideoAPI {
		adaptor := GetTaskAdaptorForTask(originTask, originTask.Platform)
		if adaptor == nil {
			taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_supported"), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	// 通用 TaskDto 格式。API 令牌只看公开投影，不带回上游模型名和原始快照。
	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: PublicTaskModel2Dto(originTask),
	})
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(ctx context.Context, task *model.Task, isOpenAIVideoAPI bool) []byte {
	if task == nil || task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		return nil
	}
	ctx, cancel := service.TaskPollContext(ctx)
	defer cancel()
	if ctx.Err() != nil {
		return nil
	}
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini {
		return nil
	}

	baseURL := constant.GetChannelBaseURL(channelModel.Type)
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptorForTask(task, constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}
	key := task.PrivateData.Key
	if key == "" {
		nextKey, _, keyErr := channelModel.GetNextEnabledKey()
		if keyErr != nil || nextKey == "" {
			return nil
		}
		key = nextKey
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:     channelModel.Type,
		ChannelId:       channelModel.Id,
		ChannelBaseUrl:  baseURL,
		ApiKey:          key,
		ChannelSetting:  channelModel.GetSetting(),
		HeadersOverride: channelModel.GetHeaderOverride(),
	}})

	resp, err := adaptor.FetchTask(ctx, baseURL, key, task, proxy)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil || resp == nil || resp.Body == nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil
	}
	body, err := service.ReadTaskPollBody(resp)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(ctx, task, resp, body)
	if err != nil || ti == nil {
		return nil
	}

	snap := task.Snapshot()
	status := model.TaskStatus(ti.Status)
	finished := status == model.TaskStatusSuccess || status == model.TaskStatusFailure
	if finished && snap.Status != model.TaskStatusSuccess && snap.Status != model.TaskStatusFailure {
		// Finishing a task settles or refunds it. Reuse the already-fetched
		// terminal TaskInfo and response body directly so we do not issue a
		// duplicate upstream FetchTask HTTP round-trip. A terminal result
		// already received must survive a client disconnect.
		settlementCtx, settlementCancel := service.TaskPollContext(context.WithoutCancel(ctx))
		defer settlementCancel()
		_ = service.ApplyPolledTaskResult(settlementCtx, adaptor, task, resp.StatusCode, body, ti)
	} else if !finished && snap.Status != model.TaskStatusSuccess && snap.Status != model.TaskStatusFailure {
		if ctx.Err() != nil {
			return nil
		}
		// 仅更新未终态进度/状态，严禁经 else 分支写入终态或覆写已终态任务
		if ti.Status != "" {
			task.Status = status
		}
		if ti.Progress != "" {
			task.Progress = ti.Progress
		}
		if strings.HasPrefix(ti.Url, "data:") {
			// data: URI — kept in Data, not ResultURL
		} else if ti.Url != "" {
			task.PrivateData.ResultURL = ti.Url
		}

		if !snap.Equal(task.Snapshot()) {
			_, _ = task.UpdateWithStatus(snap.Status)
		}
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	// 非 OpenAI Video API: 构建自定义格式响应
	format := detectVideoFormat(body)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      publicTaskResultURL(task),
	}
	respBody, _ := common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

// PublicTaskModel2Dto is the API-token view of a task. It keeps the gateway
// task id and drops upstream model names, raw provider snapshots, and upstream URLs.
func PublicTaskModel2Dto(task *model.Task) *dto.TaskDto {
	view := TaskModel2Dto(task)
	props := task.Properties
	props.UpstreamModelName = ""
	view.Properties = props
	view.Data = nil
	view.FailReason = task.PublicFailReason()
	view.ResultURL = publicTaskResultURL(task)
	return view
}

func publicTaskResultURL(task *model.Task) string {
	if task == nil || task.Status != model.TaskStatusSuccess {
		return ""
	}
	raw := task.GetResultURL()
	if !isGatewayVideoResultURL(task, raw, task.TaskID) {
		if proxyURL := service.BuildTaskVideoProxyURL(task); proxyURL != "" {
			return proxyURL
		}
		return ""
	}
	return raw
}

func isGatewayVideoResultURL(task *model.Task, raw, taskID string) bool {
	if raw == "" || taskID == "" {
		return false
	}
	result, err := url.Parse(raw)
	if err != nil || !result.IsAbs() || result.Host == "" || result.User != nil || result.RawQuery != "" || result.Fragment != "" || result.Opaque != "" {
		return false
	}
	apiBase, err := service.ResolveTaskArtifactBaseURL(service.TaskArtifactSiteID(task))
	if err != nil || strings.TrimSpace(apiBase) == "" {
		return false
	}
	server, err := url.Parse(strings.TrimRight(strings.TrimSpace(apiBase), "/"))
	if err != nil || !server.IsAbs() || server.Host == "" || server.User != nil || server.Path != "" || server.RawQuery != "" || server.Fragment != "" || server.Opaque != "" {
		return false
	}
	expectedPath := "/v1/videos/" + taskID + "/content"
	return strings.EqualFold(result.Scheme, server.Scheme) && strings.EqualFold(result.Host, server.Host) && result.Path == expectedPath
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	return &dto.TaskDto{
		ID:        task.ID,
		CreatedAt: task.CreatedAt,
		UpdatedAt: task.UpdatedAt,
		TaskID:    task.TaskID,
		Platform:  string(task.Platform),
		UserId:    task.UserId,
		Group:     task.Group,
		// 二开：ChannelId 不给 API 调用方，后台列表由 controller/task.go 的 tasksToDto 补上（任务 7.1）
		Quota:      task.Quota,
		Action:     constant.NormalizeTaskAction(task.Action),
		Status:     string(task.Status),
		FailReason: task.FailReason,
		ResultURL:  task.GetResultURL(),
		SubmitTime: task.SubmitTime,
		StartTime:  task.StartTime,
		FinishTime: task.FinishTime,
		Progress:   task.Progress,
		Properties: task.Properties,
		Username:   task.Username,
		Data:       task.Data,
	}
}
