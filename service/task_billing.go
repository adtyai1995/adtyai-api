package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// ProjectTaskPluginUsageFactsFunc is injected by relay so submission logging
// can use the exact request-pinned plugin without a service-to-relay dependency.
var ProjectTaskPluginUsageFactsFunc func(*jsplugin.LoadedPlugin, map[string]any, ...string) map[string]any

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo, task *model.Task) {
	tokenName := c.GetString("token_name")
	facts := make(map[string]any)
	if snap := info.TieredBillingSnapshot; snap != nil {
		facts = snap.UsageFacts
	} else {
		for key, value := range info.PriceData.OtherRatios() {
			facts[key] = value
		}
	}
	usageFacts := taskUsageFactsForLog(c, task, facts, info.UpstreamModelName, info.OriginModelName)
	logContent := []*common.Message{common.NewMessage("Action {{action}}", map[string]any{"action": info.Action})}
	// 支持任务仅按次计费
	if slices.Contains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = append(logContent, common.NewMessage("Billed per request"))
	} else {
		var contents []string
		for key, value := range usageFacts {
			if info.TieredBillingSnapshot == nil {
				if number, ok := value.(float64); ok && number != 1 {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, number))
				}
			} else {
				contents = append(contents, fmt.Sprintf("%s: %v", key, value))
			}
		}
		slices.Sort(contents)
		if len(contents) > 0 {
			logContent = append(logContent, common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": strings.Join(contents, ", ")}))
		}
	}
	other := model.NewLogOther()
	if _, ok := info.Billing.(*BillingSession); ok {
		other.SetAdmin("billing_operation_key", c.GetString(adtyBillingOperationContextKey))
	}
	other.SetPublic("is_task", true)
	other.SetAdmin("usage_facts_validated", true)
	other.SetPublic("request_path", c.Request.URL.Path)
	if taskDeliveredInline(c, task) {
		other.SetPublic("task_sync", true)
	}
	other.SetPublic("model_price", info.PriceData.ModelPrice)
	if info.PriceData.ModelRatio > 0 {
		other.SetPublic("model_ratio", info.PriceData.ModelRatio)
	}
	other.SetPublic("group_ratio", info.PriceData.GroupRatioInfo.GroupRatio)
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other.SetPublic("user_group_ratio", info.PriceData.GroupRatioInfo.GroupSpecialRatio)
	}
	if info.IsModelMapped {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", info.UpstreamModelName)
	}
	if snap := info.TieredBillingSnapshot; snap != nil {
		other.SetPublic("billing_mode", "tiered_expr")
		other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
		other.SetPublic("matched_tier", snap.EstimatedTier)
		if len(usageFacts) > 0 {
			other.SetPublic("usage_facts", usageFacts)
		}
		setTaskImageCount(other, usageFacts["image_count"])
	} else {
		setTaskImageCount(other, usageFacts["image_count"])
	}
	appendTaskLogInfo(task, other)
	attachQuotaSaturation(c, info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId,
		ModelName: info.OriginModelName,
		TokenName: tokenName,
		Quota:     info.PriceData.Quota,
		Content:   logContent,
		TokenId:   info.TokenId,
		Group:     info.UsingGroup,
		Other:     other,
	})
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, info.PriceData.Quota)
	model.UpdateChannelUsedQuota(info.ChannelId, info.PriceData.Quota)
}

// taskUsageFactsForLog never substitutes the currently active plugin for an
// unavailable historical version. Missing schema evidence omits the facts;
// it does not alter the snapshot used for settlement.
func taskUsageFactsForLog(ctx *gin.Context, task *model.Task, facts map[string]any, models ...string) map[string]any {
	if ctx != nil && ProjectTaskPluginUsageFactsFunc != nil {
		if value, exists := ctx.Get(jsplugin.ContextKeyPinnedPlugin); exists {
			if pinned, ok := value.(jsplugin.PinnedPlugin); ok && pinned.Plugin != nil {
				return ProjectTaskPluginUsageFactsFunc(pinned.Plugin, facts, models...)
			}
		}
	}
	snapshot := task.TaskPluginSnapshot()
	if snapshot == nil || snapshot.Key == "" || snapshot.Version == "" || len(facts) == 0 {
		return nil
	}
	adaptor := ResolveTaskPollingAdaptor(task, task.Platform)
	if projector, ok := adaptor.(interface {
		UsageFactsForLog(map[string]any, ...string) map[string]any
	}); ok {
		return projector.UsageFactsForLog(facts, models...)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task) *model.LogOther {
	other := model.NewLogOther()
	// 前端列表按 is_task 选择任务档位渲染分支,缺失会把差额/退款日志误判成普通 relay 动态计费
	other.SetPublic("is_task", true)
	other.SetAdmin("usage_facts_validated", true)
	if bc := task.PrivateData.BillingContext; bc != nil {
		other.SetPublic("model_price", bc.ModelPrice)
		if bc.ModelRatio > 0 {
			other.SetPublic("model_ratio", bc.ModelRatio)
		}
		other.SetPublic("group_ratio", bc.GroupRatio)
		adtyAppendTaskSiteAdminInfo(bc, other) // 二开：分站 k、d 的快照给收益记账（任务 11.5）
		if snap := bc.TieredSnapshot; snap != nil {
			usageFacts := taskUsageFactsForLog(nil, task, snap.UsageFacts, task.Properties.UpstreamModelName, taskModelName(task))
			other.SetPublic("billing_mode", "tiered_expr")
			other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
			other.SetPublic("matched_tier", snap.EstimatedTier)
			if len(usageFacts) > 0 {
				other.SetPublic("usage_facts", usageFacts)
			}
			setTaskImageCount(other, usageFacts["image_count"])
		} else if priceData := taskBillingContextPriceData(bc); priceData != nil {
			facts := make(map[string]any)
			for key, value := range priceData.OtherRatios() {
				facts[key] = value
			}
			usageFacts := taskUsageFactsForLog(nil, task, facts, task.Properties.UpstreamModelName, taskModelName(task))
			setTaskImageCount(other, usageFacts["image_count"])
		}
	}
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other.SetPublic("is_model_mapped", true)
		other.SetPublic("upstream_model_name", props.UpstreamModelName)
	}
	appendTaskLogInfo(task, other)
	return other
}

// setTaskImageCount publishes the billed image quantity of an image task as
// other.image_count, the same field the HTTP image relay writes, so the log
// detail shows one "billable image count" regardless of the serving path. The
// value is a host-validated count fact (at most dto.MaxImageN), never a quota.
func setTaskImageCount(other *model.LogOther, value any) {
	count, ok := value.(float64)
	if !ok || count < 0 || count > float64(dto.MaxImageN) {
		return
	}
	other.SetPublic("image_count", common.QuotaRound(count))
}

// taskDeliveredInline reports whether the submitting HTTP request itself
// returns the task deliverable: the upstream completed immediately, or the
// request came through the synchronous OpenAI Images protocol, where the host
// waits for an asynchronous upstream task before answering. The usage log
// presents such requests as synchronous instead of as asynchronous jobs.
func taskDeliveredInline(c *gin.Context, task *model.Task) bool {
	if task != nil && (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) {
		return true
	}
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	if !exists {
		return false
	}
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	return ok && pinned.Protocol == jsplugin.ProtocolOpenAIImage
}

func appendTaskLogInfo(task *model.Task, other *model.LogOther) {
	if task == nil || other == nil {
		return
	}
	if task.TaskID != "" {
		other.SetPublic("task_id", task.TaskID)
	}
	if task.PrivateData.ResultDiscarded {
		// The result was delivered inline and the upstream snapshot was not
		// persisted, so no artifact can be retrieved for this task.
		other.SetPublic("result_discarded", true)
	}
	if task.PrivateData.Execution != nil {
		AppendTaskPluginAuditInfo(other, task.PrivateData.Execution.TaskPlugin)
	}
	if task.PrivateData.UpstreamTaskID == "" && task.PrivateData.NodeName == "" {
		return
	}
	if task.PrivateData.UpstreamTaskID != "" {
		other.SetRoot("upstream_task_id", task.PrivateData.UpstreamTaskID)
	}
	if task.PrivateData.NodeName != "" {
		other.SetRoot("node_name", task.PrivateData.NodeName)
	}
}

func taskBillingContextPriceData(bc *model.TaskBillingContext) *types.PriceData {
	if bc == nil || len(bc.OtherRatios) == 0 {
		return nil
	}
	priceData := &types.PriceData{}
	if !priceData.ReplaceOtherRatios(bc.OtherRatios) {
		return nil
	}
	return priceData
}

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

// RefundTaskQuota 统一的任务失败退款逻辑。
// 当异步任务失败时，退还资金与令牌额度，并回减用户和渠道用量。
// 返回资金来源是否已成功退还；失败时保留 quota，供显式重试或人工对账。
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) bool {
	if task != nil && task.ID == 0 && task.Quota == 0 {
		return true
	}
	key, err := model.QueueTaskBillingOperation(task, 0, true)
	if err != nil {
		if errors.Is(err, model.ErrBillingOperationConflict) {
			common.SysError(common.LogText("billing recovery: permanent conflict queuing refund for task %s: %s", task.TaskID, err.Error()))
			flagTaskBillingManualReview(ctx, task, "billing refund conflict: "+err.Error())
		}
		return false
	}
	op, applied, err := model.ApplyBillingSettlement(key)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to refund the funding source, task %s: %s", task.TaskID, err.Error()))
		return false
	}
	task.Quota, task.BillingPending = op.AppliedQuota, false
	projectBillingEarnings(key)
	if !applied {
		return true
	}
	quota := op.ReservedQuota
	if quota == 0 {
		return true
	}

	// 3. 用户和渠道 used_quota 已由上方 model.ApplyBillingSettlement 事务原子回减。
	// 4. 记录日志
	other := taskBillingOther(task)
	other.SetAdmin("billing_operation_key", key)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("reason", task.PublicFailureReason(reason))
	other.SetAdmin("task_failure_reason_validated", true)
	other.SetAdmin("task_failure_addresses_validated", true)
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   model.LogTypeRefund,
		ChannelId: task.ChannelId,
		ModelName: taskModelName(task),
		Quota:     quota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
	})

	return true
}

// RecalculateTaskQuota 通用的异步差额结算。
// actualQuota 是任务完成后的实际应扣额度，与预扣额度 (task.Quota) 做差额结算。
// reason 写入日志内容（例如按 token 重算或 adaptor 调整）。
// clamps 可选：若计算 actualQuota 时发生额度饱和，将其记入日志 admin_info（仅管理员可见）。
func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason *common.Message, clamps ...*common.QuotaClamp) {
	recalculateTaskQuotaResult(ctx, task, actualQuota, reason, clamps...)
}

func recalculateTaskQuotaResult(ctx context.Context, task *model.Task, actualQuota int, reason *common.Message, clamps ...*common.QuotaClamp) bool {
	if actualQuota < 0 {
		return false
	}
	key, err := model.QueueTaskBillingOperation(task, actualQuota, false)
	if err != nil {
		if errors.Is(err, model.ErrBillingOperationConflict) {
			common.SysError(common.LogText("billing recovery: permanent conflict queuing settlement for task %s: %s", task.TaskID, err.Error()))
			flagTaskBillingManualReview(ctx, task, "billing settlement conflict: "+err.Error())
		}
		return false
	}
	op, applied, err := model.ApplyBillingSettlement(key)
	if err != nil {
		logger.LogError(ctx, common.LogText("failed to adjust funding for the difference, task %s: %s", task.TaskID, err.Error()))
		return false
	}
	preConsumedQuota := op.ReservedQuota
	quotaDelta := actualQuota - preConsumedQuota
	task.Quota, task.BillingPending = op.AppliedQuota, false
	task.PrivateData.TokenConsumedQuota = &op.TokenAppliedQuota
	projectBillingEarnings(key)
	if !applied || quotaDelta == 0 {
		return true
	}

	logger.LogInfo(ctx, common.LogText("task %s settles the difference: delta=%s (actual %s, pre-consumed %s, %s)",
		task.TaskID,
		logger.LogQuota(quotaDelta),
		logger.LogQuota(actualQuota),
		logger.LogQuota(preConsumedQuota),
		reason.Error(),
	))

	shortfall := op.Shortfall

	// 提交阶段已经累计过一次请求；结算阶段只调整最终用量。

	var logType int
	var logQuota int
	if quotaDelta > 0 {
		logType = model.LogTypeConsume
		logQuota = quotaDelta
	} else {
		logType = model.LogTypeRefund
		logQuota = -quotaDelta
	}
	other := taskBillingOther(task)
	other.SetAdmin("billing_operation_key", key)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("pre_consumed_quota", preConsumedQuota)
	other.SetPublic("actual_quota", actualQuota)
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	if shortfall > 0 {
		other.SetAdmin(adtyShortfallAdminKey, shortfall) // 二开：余额下限，收益钩子按实扣记
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   logType,
		Content:   []*common.Message{reason},
		ChannelId: task.ChannelId,
		ModelName: taskModelName(task),
		Quota:     logQuota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
		NodeName:  task.PrivateData.NodeName,
	})
	return true
}

// RecalculateTaskQuotaByTokens 根据实际 token 消耗重新计费（异步差额结算）。
// 当任务成功且返回了 totalTokens 时，根据模型倍率和分组倍率重新计算实际扣费额度，
// 与预扣费的差额进行补扣或退还。
func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, totalTokens int) bool {
	if totalTokens <= 0 {
		return false
	}

	// 提交时冻结的模型倍率（仅用于历史存量未完成任务）。单轨 billingexpr 模式下不再读旧倍率表。
	modelRatioDec, hasRatioSetting := decimal.Zero, false
	if bc := task.PrivateData.BillingContext; bc != nil {
		if snap := bc.PriceSnapshot; snap != nil {
			if d, ok := snap.ModelRatioDecimal(); ok && (d.IsPositive() || (d.IsZero() && (snap.FreeModel || snap.ModelRatio != ""))) {
				modelRatioDec, hasRatioSetting = d, true
			}
		}
		if !hasRatioSetting && bc.ModelRatio > 0 {
			if d, ok := safeDecimalFromFiniteFloat(bc.ModelRatio); ok && d.IsPositive() {
				modelRatioDec, hasRatioSetting = d, true
			}
		} else if !hasRatioSetting && bc.ModelRatio == 0 && !bc.PerCallBilling && bc.ModelPrice <= 0 && bc.PriceSnapshot != nil && (bc.PriceSnapshot.FreeModel || bc.PriceSnapshot.ModelRatio == "0") {
			modelRatioDec, hasRatioSetting = decimal.Zero, true
		}
	}
	modelRatio := modelRatioDec.InexactFloat64()
	// 只有配置了倍率(非固定价格)时才按 token 重新计费
	if !hasRatioSetting {
		return false
	}
	if modelRatioDec.IsZero() {
		if task.Quota > 0 {
			return recalculateTaskQuotaResult(ctx, task, 0, common.NewMessage("Free model ratio 0"))
		}
		return false
	}
	if !modelRatioDec.IsPositive() {
		return false
	}

	finalGroupRatioDec, ok := adtyTaskRecalcGroupRatioDecimal(task)
	if !ok {
		return false
	}
	finalGroupRatio := finalGroupRatioDec.InexactFloat64()

	// 计算 OtherRatios 乘积（视频折扣、时长等）
	otherMultiplierDec := decimal.NewFromInt(1)
	otherMultiplier := 1.0
	if priceData := taskBillingContextPriceData(task.PrivateData.BillingContext); priceData != nil {
		otherMultiplier = priceData.OtherRatioMultiplier()
		otherMultiplierDec = priceData.ApplyOtherRatiosToDecimal(decimal.NewFromInt(1))
	}

	// 计算实际应扣费额度: totalTokens * modelRatio * groupRatio * otherMultiplier（饱和转换，防止溢出成负数）
	actualQuota, clamp := common.QuotaFromDecimalChecked(
		decimal.NewFromInt(int64(totalTokens)).
			Mul(modelRatioDec).
			Mul(finalGroupRatioDec).
			Mul(otherMultiplierDec),
	)

	reason := common.NewMessage("Recalculated from tokens: tokens {{tokens}}, model ratio {{model_ratio}}, group ratio {{group_ratio}}, other multiplier {{other_multiplier}}", map[string]any{
		"tokens":           totalTokens,
		"model_ratio":      fmt.Sprintf("%.2f", modelRatio),
		"group_ratio":      fmt.Sprintf("%.2f", finalGroupRatio),
		"other_multiplier": fmt.Sprintf("%.4f", otherMultiplier),
	})
	return recalculateTaskQuotaResult(ctx, task, actualQuota, reason, clamp)
}

// EvaluateTaskCompletionUsage evaluates actual facts against the frozen task
// expression. It neither mutates the snapshot nor moves funds: synchronous
// submission and polling have different persistence and settlement barriers.
func EvaluateTaskCompletionUsage(snap *billingexpr.BillingSnapshot, facts map[string]any) (billingexpr.TieredResult, map[string]any, error) {
	if snap == nil {
		return billingexpr.TieredResult{}, nil, fmt.Errorf("task billing snapshot is missing")
	}
	usage := make(map[string]any, len(snap.UsageFacts)+len(facts))
	maps.Copy(usage, snap.UsageFacts)
	maps.Copy(usage, facts)
	result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: usage})
	if err == nil && (result.ActualQuotaBeforeGroup < 0 || math.IsNaN(result.ActualQuotaBeforeGroup)) {
		err = fmt.Errorf("task completion expression produced an invalid cost")
	}
	return result, usage, err
}
