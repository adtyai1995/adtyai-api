package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var mjModeFlagPattern = regexp.MustCompile(`(?i)(?:--|—|–|―|−)\s*(?:fast|relax|turbo)`)

func sanitizeMidjourneyPromptModeFlags(prompt string) string {
	for {
		next := mjModeFlagPattern.ReplaceAllString(prompt, " ")
		if next == prompt {
			return next
		}
		prompt = next
	}
}

func CovertMjpActionToModelName(mjAction string) string {
	modelName := "mj_" + strings.ToLower(mjAction)
	if mjAction == constant.MjActionSwapFace {
		modelName = "swap_face"
	}
	return modelName
}

// PrepareMidjourneyTaskBilling freezes the payer before a billable upstream call.
// When called on a live request context, it also atomically reserves wallet and token quota.
func PrepareMidjourneyTaskBilling(relayInfo *relaycommon.RelayInfo, task *model.Midjourney, quota int, shouldBill bool, contexts ...*gin.Context) (bool, error) {
	if task == nil {
		return false, errors.New("Midjourney task is nil")
	}
	if task.BillingOperationKey != "" {
		ReleaseMidjourneyTaskBilling(task)
	}
	task.Quota = 0
	task.TokenId = 0
	task.BillingChannelId = 0
	task.BillingChargePending, task.BillingPending = false, false
	task.BillingOperationKey, task.BillingTokenQuota = "", 0
	task.BillingPayerKind, task.BillingPayerTeamId = "", 0
	// R3-010: Enforce fail-closed subsite/team price block and fund-write restrictions
	// on Midjourney requests identically to standard relay billing.
	if len(contexts) > 0 && contexts[0] != nil && AdtyTeamPriceBlocked(contexts[0]) {
		return false, ErrAdtyTeamInvalid
	}
	// Interactive actions can be free and still create a monitored job.
	var snap *model.RequestPriceSnapshot
	if len(contexts) > 0 {
		snap = AdtyFrozenPriceSnapshot(contexts[0])
		if snap != nil {
			if encoded, err := model.EncodeRequestPriceSnapshot(snap); err == nil {
				task.BillingPriceSnapshot = encoded
			}
		}
	}
	if !shouldBill {
		return false, nil
	}
	if relayInfo == nil {
		return false, errors.New("relay info is nil")
	}
	if quota < 0 {
		return false, errors.New("quota cannot be negative")
	}
	if model.DB != nil && task.UserId > 0 {
		var reqCtx *gin.Context
		if len(contexts) > 0 {
			reqCtx = contexts[0]
		}
		if err := rejectRestrictedBillingFundWrite(reqCtx, 0, "", task.UserId); err != nil {
			return false, err
		}
	}

	task.Quota = quota
	task.BillingChargePending = true
	task.BillingOperationKey = "mj:" + common.NewRequestId()
	if !relayInfo.IsPlayground {
		task.TokenId = relayInfo.TokenId
	}
	payer, err := model.CaptureBillingPayer(task.UserId, task.TokenId)
	if err != nil {
		return false, err
	}
	task.BillingPayerKind, task.BillingPayerTeamId = payer.PayerKind, payer.PayerTeamId
	if len(contexts) > 0 && contexts[0] != nil {
		contexts[0].Set(adtyDurableBillingContextKey, true)
		contexts[0].Set(adtyBillingOperationContextKey, task.BillingOperationKey)
		if k, d, ok := AdtySiteMarkupFromContext(contexts[0]); ok {
			task.BillingSiteId = contexts[0].GetInt(AdtySiteIdContextKey)
			task.BillingSiteOwnerUserId = contexts[0].GetInt(AdtySiteOwnerContextKey)
			task.BillingSiteMarkup, task.BillingSiteCostFactor = k, d
		}
		if snap != nil {
			if task.BillingSiteId == 0 && snap.SiteId > 0 {
				task.BillingSiteId = snap.SiteId
				task.BillingSiteOwnerUserId = snap.SiteOwnerUserId
			}
			if task.BillingSiteMarkup == 0 {
				task.BillingSiteMarkup = snap.LegacyMarkupFloat()
			}
			if task.BillingSiteCostFactor == 0 {
				task.BillingSiteCostFactor = snap.LegacyCostFactorFloat()
			}
		}
	}
	task.BillingChannelId = task.ChannelId
	if relayInfo.ChannelMeta != nil && relayInfo.ChannelId > 0 {
		task.BillingChannelId = relayInfo.ChannelId
	}
	if len(contexts) > 0 && contexts[0] != nil && model.DB != nil {
		if err := reserveMidjourneyTaskBilling(relayInfo, task, quota, contexts[0]); err != nil {
			return false, err
		}
	}
	return true, nil
}

func reserveMidjourneyTaskBilling(relayInfo *relaycommon.RelayInfo, task *model.Midjourney, quota int, contexts ...*gin.Context) error {
	spec := model.BillingOperation{
		TaskDeliveryRequired:   true,
		OperationKey:           task.BillingOperationKey,
		UserId:                 task.UserId,
		TokenId:                task.TokenId,
		TokenUnlimited:         relayInfo != nil && relayInfo.TokenUnlimited,
		SiteId:                 task.BillingSiteId,
		SiteMarkup:             task.BillingSiteMarkup,
		SiteCostFactor:         task.BillingSiteCostFactor,
		SiteInviteQuotaCeiling: int64(max(quota, 0)),
		PriceSnapshot:          task.BillingPriceSnapshot,
		EarningRootKey:         task.BillingOperationKey,
		LeaseOwner:             billingProcessLeaseOwner,
	}
	row, err := model.ReserveBillingOperationChecked(spec, quota, true)
	if err != nil {
		task.Quota = 0
		task.BillingChargePending = false
		task.BillingOperationKey = ""
		return err
	}
	if len(contexts) > 0 && contexts[0] != nil {
		contexts[0].Set(usageBillingContextKey, row)
	}
	activeBillingReservations.Store(task.BillingOperationKey, struct{}{})
	task.BillingTokenQuota = row.TokenReservedQuota
	return nil
}

// ReleaseMidjourneyTaskBilling refunds a pre-reserved Midjourney billing operation when upstream submission fails or is rejected.
func ReleaseMidjourneyTaskBilling(task *model.Midjourney) {
	if task == nil || task.BillingOperationKey == "" || model.DB == nil {
		return
	}
	key := task.BillingOperationKey
	activeBillingReservations.Delete(key)
	op, err := model.GetBillingOperation(key)
	if err != nil || op == nil || op.State != model.BillingReserved {
		return
	}
	if err := model.QueueBillingSettlement(key, 0, true); err != nil {
		common.SysError(common.LogText("queue midjourney billing release failed: %s", err.Error()))
		return
	}
	if _, _, err := model.ApplyBillingSettlement(key); err != nil {
		common.SysError(common.LogText("apply midjourney billing release failed: %s", err.Error()))
	}
	task.BillingChargePending = false
	task.BillingTokenQuota = 0
}

// SettleAmbiguousMidjourneyTaskBilling transitions an accepted/ambiguous
// Midjourney billing reservation out of BillingReserved so expired-lease cleanup
// cannot auto-refund a live upstream job (R6-010).
func SettleAmbiguousMidjourneyTaskBilling(task *model.Midjourney, quota int) {
	if task == nil || task.BillingOperationKey == "" || model.DB == nil || quota <= 0 {
		return
	}
	key := task.BillingOperationKey
	activeBillingReservations.Delete(key)
	op, err := model.GetBillingOperation(key)
	if err != nil || op == nil || op.State != model.BillingReserved {
		return
	}
	if err := task.QueueUnboundSettlement(quota); err != nil {
		common.SysError(common.LogText("queue ambiguous midjourney billing settlement failed: %s", err.Error()))
		return
	}
	settled, applied, err := model.ApplyBillingSettlement(key)
	if err != nil {
		common.SysError(common.LogText("apply ambiguous midjourney billing settlement failed: %s", err.Error()))
		return
	}
	if applied && settled.State == model.BillingSettled {
		recordMidjourneyBillingLog(task, settled, model.LogTypeConsume, "")
	}
	projectBillingEarnings(key)
}

// SettleMidjourneyTaskBilling charges a persisted legacy task and records the applied stages.
func SettleMidjourneyTaskBilling(relayInfo *relaycommon.RelayInfo, task *model.Midjourney, prepared bool) (bool, error) {
	if !prepared {
		return false, nil
	}
	if relayInfo == nil {
		return false, errors.New("relay info is nil")
	}
	if task == nil || task.Id == 0 {
		return false, errors.New("Midjourney task must be persisted before billing")
	}

	return settleDurableMidjourney(task)
}

func settleDurableMidjourney(task *model.Midjourney) (bool, error) {
	if task != nil && task.BillingOperationKey != "" {
		activeBillingReservations.Delete(task.BillingOperationKey)
	}
	key, err := model.QueueMidjourneyBillingOperation(task, false)
	if err != nil {
		if errors.Is(err, model.ErrBillingOperationConflict) && task != nil && task.Id > 0 {
			// R7-22: Keep billing_charge_pending = true to block auto-refund,
			// but stamp a conflict marker so RecoverBillingOperations does not starve
			// healthy tasks on every tick.
			common.SysError(common.LogText("billing recovery: permanent conflict queuing Midjourney charge id=%d: %s", task.Id, err.Error()))
			_ = model.UpdateMidjourneyBillingConflict(task.Id, "billing_conflict: "+err.Error())
		}
		return false, err
	}
	op, applied, err := model.ApplyBillingSettlement(key)
	if err != nil {
		return false, err
	}
	// R9-05: Repair legacy/anomalous rows whose BillingOperation already reached a
	// terminal state under kind="request" (e.g. SettleAmbiguous or expired refund)
	// so billing_charge_pending / recovery LIMIT 100 can never be stuck forever.
	if op != nil && task != nil && task.Id > 0 {
		switch op.State {
		case model.BillingSettled:
			if op.Kind != "mj_charge" && (task.BillingChargePending || task.BillingPending) {
				_ = model.RepairMidjourneyBillingState(task.Id, op.AppliedQuota, op.TokenId, op.TokenAppliedQuota)
			}
		case model.BillingRefunded, model.BillingCanceled:
			conflictReason := "billing_conflict: reservation already " + op.State
			common.SysError(common.LogText("billing recovery: Midjourney id=%d has terminal non-settled op %s (%s)", task.Id, key, op.State))
			_ = model.UpdateMidjourneyBillingConflict(task.Id, conflictReason)
			return false, model.ErrBillingOperationConflict
		}
	}
	task.Quota, task.BillingTokenQuota = op.AppliedQuota, op.TokenAppliedQuota
	task.BillingChargePending = false
	task.BillingPending = task.Status == model.TaskStatusFailure && (task.Quota > 0 || task.BillingTokenQuota > 0)
	if !task.BillingPending && task.Status == model.TaskStatusSuccess && task.BillingSiteId > 0 && task.BillingOperationKey != "" {
		if snap := op.SiteInviteFunding.Data; snap != nil && snap.Reason == "" && !snap.Posted &&
			(snap.EarningsUSD.IsPositive() || snap.MarginUSD.IsPositive()) {
			task.BillingPending = true
		}
	}
	projectBillingEarnings(key)
	return applied && op.State == model.BillingSettled, nil
}

// ApplyMidjourneyUpdate gives the winning transition sole responsibility
// for recording the outcome and refunding the original payer. A stale poll
// must not change the in-memory state used by the timeout sweep either.
func ApplyMidjourneyUpdate(ctx context.Context, current *model.Midjourney, next model.Midjourney, refundReason string) error {
	won, peers, err := next.UpdateDelivery(current.Status)
	if err != nil || !won {
		return err
	}
	*current = next
	CompleteMidjourneyDeliveries(ctx, append(peers, current), refundReason)
	return nil
}

// CompleteMidjourneyDeliveries runs after commit. Only the first row owns the
// sample. Failed charges still in flight keep their durable refund intent.
func CompleteMidjourneyDeliveries(ctx context.Context, completed []*model.Midjourney, reason string) {
	for _, task := range completed {
		RecordMidjourneyTraffic(task)
		if task.Status == model.TaskStatusFailure && !task.BillingChargePending && (task.Quota > 0 || task.BillingTokenQuota > 0) {
			RefundMidjourneyQuota(ctx, task, reason)
		} else if task.Status == model.TaskStatusSuccess && !task.BillingChargePending && task.BillingSiteId > 0 && task.BillingOperationKey != "" {
			if err := FinalizeMidjourneySiteInviteFunding(ctx, task); err != nil {
				logger.LogWarn(ctx, common.LogText("failed to finalize Midjourney site invite funding, task %s: %s", task.MjId, err.Error()))
			}
		}
	}
}

// FinalizeMidjourneySiteInviteFunding reconciles any unposted cutover site-invite
// funding hold once a Midjourney task reaches terminal SUCCESS, releasing unused
// owner wallet holds (including 100% voucher/bonus-paid tasks) under canonical lock order.
func FinalizeMidjourneySiteInviteFunding(ctx context.Context, task *model.Midjourney) error {
	if task == nil || task.Id <= 0 || task.BillingSiteId <= 0 || task.BillingOperationKey == "" || model.AdtyFinalizeSiteInviteFundingTx == nil {
		return nil
	}
	cleared := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedTask, ops, err := model.LockTaskBillingReviewTx(tx, model.TaskBillingTarget{
			TaskID:       int64(task.Id),
			OperationKey: task.BillingOperationKey,
		})
		if err != nil {
			return err
		}
		if lockedTask == nil || lockedTask.Status != model.TaskStatusSuccess ||
			lockedTask.BillingInitialPending || strings.TrimSpace(lockedTask.PrivateData.BillingReviewReason) != "" {
			return nil
		}
		var rootOp *model.BillingOperation
		for i := range ops {
			if ops[i].OperationKey == task.BillingOperationKey {
				rootOp = &ops[i]
				break
			}
		}
		if rootOp != nil && (rootOp.State == model.BillingReserved || rootOp.State == model.BillingSettlePending || rootOp.State == model.BillingDead) {
			return nil
		}
		if lockedTask.BillingPending {
			if err := tx.Model(lockedTask).Update("billing_pending", false).Error; err != nil {
				return err
			}
			lockedTask.BillingPending = false
		}
		cleared = true
		if rootOp == nil || rootOp.State != model.BillingSettled {
			return nil
		}
		snap := rootOp.SiteInviteFunding.Data
		if snap == nil || snap.Reason != "" || snap.Posted ||
			(!snap.EarningsUSD.IsPositive() && !snap.MarginUSD.IsPositive()) {
			return nil
		}
		return model.AdtyFinalizeSiteInviteFundingTx(tx, rootOp)
	})
	if err != nil {
		return err
	}
	if cleared {
		task.BillingPending = false
	}
	return nil
}

// FailMidjourneyTasksWithoutChannel 在渠道消失或没有 mj_id 时把任务收成失败并退预扣。
func FailMidjourneyTasksWithoutChannel(ctx context.Context, tasks []*model.Midjourney, reason string) {
	if reason == "" {
		reason = "Failed to get the channel information. Please contact the administrator"
	}
	for _, task := range tasks {
		if task == nil {
			continue
		}
		next := *task
		next.Status, next.Progress = model.TaskStatusFailure, "100%"
		next.FailReason, next.FinishTime = reason, time.Now().UnixMilli()
		if err := ApplyMidjourneyUpdate(ctx, task, next, reason); err != nil {
			logger.LogError(ctx, common.LogText("UpdateMidjourneyTask task error: %s", err.Error()))
		}
	}
}

// RefundMidjourneyQuota reverses every accounting element recorded for a billed legacy task.
func RefundMidjourneyQuota(ctx context.Context, task *model.Midjourney, reason string) bool {
	key, err := model.QueueMidjourneyBillingOperation(task, true)
	if err != nil {
		if errors.Is(err, model.ErrBillingOperationConflict) && task != nil && task.Id > 0 {
			// R7-22: Clear billing_pending on permanent refund queue conflict while
			// preserving billing_charge_pending so recovery never starves healthy tasks.
			common.SysError(common.LogText("billing recovery: permanent conflict queuing Midjourney refund id=%d: %s", task.Id, err.Error()))
			_ = model.UpdateMidjourneyBillingConflict(task.Id, "billing_conflict: "+err.Error())
		}
		return false
	}
	op, applied, err := model.ApplyBillingSettlement(key)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to refund Midjourney user quota, task %s: %s", task.MjId, err.Error()))
		return false
	}
	task.Quota, task.BillingTokenQuota = op.AppliedQuota, op.TokenAppliedQuota
	task.BillingChargePending, task.BillingPending = false, false
	projectBillingEarnings(key)
	if !applied || op.ReservedQuota == 0 {
		return true
	}
	recordMidjourneyBillingLog(task, op, model.LogTypeRefund, reason)
	return true
}

func recordMidjourneyBillingLog(task *model.Midjourney, op *model.BillingOperation, logType int, reason string) {
	group, name := "", CovertMjpActionToModelName(task.Action)
	snapshot := op.RequestPriceSnapshot()
	if snapshot == nil {
		snapshot = model.DecodeRequestPriceSnapshot(task.BillingPriceSnapshot)
	}
	if snapshot != nil {
		group = snapshot.BillingGroup
		if snapshot.ModelName != "" {
			name = snapshot.ModelName
		}
	}
	other := model.NewLogOther()
	other.SetAdmin("billing_operation_key", op.OperationKey)
	other.SetPublic("task_id", task.MjId)
	quota := op.AppliedQuota
	if logType == model.LogTypeRefund {
		quota = op.ReservedQuota
		other.SetPublic("reason", reason)
	}
	if task.BillingSiteId > 0 && adtyEarningFactorsUsable(task.BillingSiteMarkup, task.BillingSiteCostFactor) {
		other.SetAdmin("site_id", task.BillingSiteId)
		other.SetAdmin("site_owner_user_id", task.BillingSiteOwnerUserId)
		other.SetAdmin("site_markup", task.BillingSiteMarkup)
		other.SetAdmin("site_cost_factor", task.BillingSiteCostFactor)
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId: task.UserId, LogType: logType, Group: group, ChannelId: task.GetBillingChannelId(),
		ModelName: name, Quota: quota, TokenId: op.TokenId, Other: other,
	})
}

func GetMjRequestModel(relayMode int, midjRequest *dto.MidjourneyRequest) (string, *dto.MidjourneyResponse, bool) {
	action := ""
	if relayMode == relayconstant.RelayModeMidjourneyAction {
		// plus request
		err := CoverPlusActionToNormalAction(midjRequest)
		if err != nil {
			return "", err, false
		}
		action = midjRequest.Action
	} else {
		switch relayMode {
		case relayconstant.RelayModeMidjourneyImagine:
			action = constant.MjActionImagine
		case relayconstant.RelayModeMidjourneyVideo:
			action = constant.MjActionVideo
		case relayconstant.RelayModeMidjourneyEdits:
			action = constant.MjActionEdits
		case relayconstant.RelayModeMidjourneyDescribe:
			action = constant.MjActionDescribe
		case relayconstant.RelayModeMidjourneyBlend:
			action = constant.MjActionBlend
		case relayconstant.RelayModeMidjourneyShorten:
			action = constant.MjActionShorten
		case relayconstant.RelayModeMidjourneyChange:
			action = midjRequest.Action
		case relayconstant.RelayModeMidjourneyModal:
			action = constant.MjActionModal
		case relayconstant.RelayModeSwapFace:
			action = constant.MjActionSwapFace
		case relayconstant.RelayModeMidjourneyUpload:
			action = constant.MjActionUpload
		case relayconstant.RelayModeMidjourneySimpleChange:
			params := ConvertSimpleChangeParams(midjRequest.Content)
			if params == nil {
				return "", MidjourneyErrorWrapper(constant.MjRequestError, "invalid_request"), false
			}
			action = params.Action
		case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition, relayconstant.RelayModeMidjourneyNotify:
			return "", nil, true
		default:
			return "", MidjourneyErrorWrapper(constant.MjRequestError, "unknown_relay_action"), false
		}
	}
	modelName := CovertMjpActionToModelName(action)
	return modelName, nil, true
}

func CoverPlusActionToNormalAction(midjRequest *dto.MidjourneyRequest) *dto.MidjourneyResponse {
	// "customId": "MJ::JOB::upsample::2::3dbbd469-36af-4a0f-8f02-df6c579e7011"
	customId := midjRequest.CustomId
	if customId == "" {
		return MidjourneyErrorWrapper(constant.MjRequestError, "custom_id_is_required")
	}
	splits := strings.Split(customId, "::")
	if len(splits) < 2 {
		return MidjourneyErrorWrapper(constant.MjRequestError, "unknown_action")
	}
	var action string
	if splits[1] == "JOB" {
		if len(splits) < 3 {
			return MidjourneyErrorWrapper(constant.MjRequestError, "unknown_action")
		}
		action = splits[2]
	} else {
		action = splits[1]
	}

	if action == "" {
		return MidjourneyErrorWrapper(constant.MjRequestError, "unknown_action")
	}
	if strings.Contains(action, "upsample") {
		if len(splits) < 4 {
			return MidjourneyErrorWrapper(constant.MjRequestError, "index_parse_failed")
		}
		index, err := strconv.Atoi(splits[3])
		if err != nil {
			return MidjourneyErrorWrapper(constant.MjRequestError, "index_parse_failed")
		}
		midjRequest.Index = index
		midjRequest.Action = constant.MjActionUpscale
	} else if strings.Contains(action, "variation") {
		midjRequest.Index = 1
		if action == "variation" {
			if len(splits) < 4 {
				return MidjourneyErrorWrapper(constant.MjRequestError, "index_parse_failed")
			}
			index, err := strconv.Atoi(splits[3])
			if err != nil {
				return MidjourneyErrorWrapper(constant.MjRequestError, "index_parse_failed")
			}
			midjRequest.Index = index
			midjRequest.Action = constant.MjActionVariation
		} else if action == "low_variation" {
			midjRequest.Action = constant.MjActionLowVariation
		} else if action == "high_variation" {
			midjRequest.Action = constant.MjActionHighVariation
		}
	} else if strings.Contains(action, "pan") {
		midjRequest.Action = constant.MjActionPan
		midjRequest.Index = 1
	} else if strings.Contains(action, "reroll") {
		midjRequest.Action = constant.MjActionReRoll
		midjRequest.Index = 1
	} else if action == "Outpaint" {
		midjRequest.Action = constant.MjActionZoom
		midjRequest.Index = 1
	} else if action == "CustomZoom" {
		midjRequest.Action = constant.MjActionCustomZoom
		midjRequest.Index = 1
	} else if action == "Inpaint" {
		midjRequest.Action = constant.MjActionInPaint
		midjRequest.Index = 1
	} else {
		return MidjourneyErrorWrapper(constant.MjRequestError, "unknown_action:"+customId)
	}
	return nil
}

func ConvertSimpleChangeParams(content string) *dto.MidjourneyRequest {
	split := strings.Split(content, " ")
	if len(split) != 2 {
		return nil
	}

	action := strings.ToLower(split[1])
	if len(action) == 0 {
		return nil
	}
	changeParams := &dto.MidjourneyRequest{}
	changeParams.TaskId = split[0]

	if action == "r" {
		changeParams.Action = "REROLL"
		return changeParams
	}
	if len(action) != 2 {
		return nil
	}
	if action[0] == 'u' {
		changeParams.Action = "UPSCALE"
	} else if action[0] == 'v' {
		changeParams.Action = "VARIATION"
	} else {
		return nil
	}

	index, err := strconv.Atoi(action[1:2])
	if err != nil || index < 1 || index > 4 {
		return nil
	}
	changeParams.Index = index
	return changeParams
}

// A gateway timeout with an accepted job ID can still be reconciled by
// polling or by a later replay. Its HTTP status is not a delivery result.
func MidjourneyTimeoutWithJob(response *dto.MidjourneyResponseWithStatusCode) bool {
	return operation_setting.IsAmbiguousTimeoutStatusCode(response.StatusCode) &&
		model.AcceptedMidjourneyCode(response.Response.Code) && strings.TrimSpace(response.Response.Result) != ""
}

// RecordMidjourneyPolicyResponse distinguishes accepted tasks from errors inside
// HTTP 200 responses. Submissions are single-attempt: an ambiguous transport
// failure must never create a duplicate task on another channel.
func RecordMidjourneyPolicyResponse(c *gin.Context, response *dto.MidjourneyResponseWithStatusCode, requestErr error) bool {
	if response == nil {
		response = MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "empty_response", http.StatusBadGateway)
	}
	accepted := requestErr == nil && response.StatusCode == http.StatusOK && model.AcceptedMidjourneyCode(response.Response.Code)
	if accepted {
		properties, _ := response.Response.Properties.(map[string]any)
		if properties["status"] != "FAILURE" {
			return true
		}
	}
	// Code 24 rejects the customer's prompt. Accepted jobs are observed only
	// after the winning terminal write, including immediate failures.
	if !accepted && !MidjourneyTimeoutWithJob(response) && response.Response.Code != 24 && !errors.Is(requestErr, context.Canceled) && trafficFailure(response.StatusCode, "", "") {
		RecordUnavailableTraffic(c, common.GetContextKeyString(c, constant.ContextKeyUsingGroup), common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
	}
	state := RequestPolicy(c)
	event := PolicyEvent{ChannelID: c.GetInt("channel_id"), Status: response.StatusCode, ErrorCode: strconv.Itoa(response.Response.Code), ErrorSource: "upstream", Decision: PolicyDecision{Action: "failure", Reason: "upstream_failure", Source: "upstream"}}
	state.AddEvent(event)
	event.Decision, event.Health = PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}, "unchanged"
	if accepted {
		event.Decision.Reason = "task_accepted"
	}
	state.AddEvent(event)
	return false
}

func applyMidjourneyHeaderOverride(c *gin.Context, req *http.Request, apiKey string) error {
	if c == nil || req == nil {
		return nil
	}
	rawOverride := common.GetContextKeyStringMap(c, constant.ContextKeyChannelHeaderOverride)
	if len(rawOverride) == 0 {
		if strMap, ok := common.GetContextKeyType[map[string]string](c, constant.ContextKeyChannelHeaderOverride); ok && len(strMap) > 0 {
			rawOverride = make(map[string]any, len(strMap))
			for k, v := range strMap {
				rawOverride[k] = v
			}
		}
	}
	if len(rawOverride) == 0 {
		return nil
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiKey:          apiKey,
			HeadersOverride: rawOverride,
		},
	}
	return relaycommon.ApplyHeaderOverride(info, c, req)
}

// ErrMidjourneyAmbiguousSubmitTransport marks a sanitized Midjourney outbound
// error whose raw transport failure occurred after the request may already have
// been sent upstream (e.g. post-send EOF, reset, or timeout), as opposed to a
// pre-send dial or DNS failure.
var ErrMidjourneyAmbiguousSubmitTransport = errors.New("ambiguous midjourney submit transport error")

func isRawMidjourneyAmbiguousTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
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

func DoMidjourneyHttpRequest(c *gin.Context, timeout time.Duration, fullRequestURL string) (*dto.MidjourneyResponseWithStatusCode, []byte, error) {
	var nullBytes []byte
	if c != nil && c.Request != nil {
		if err := c.Request.Context().Err(); err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "request_cancelled", 499), nullBytes, err
		}
	}
	//var requestBody io.Reader
	//requestBody = c.Request.Body
	// read request body to json, delete accountFilter and notifyHook
	var mapResult map[string]any
	var requestBodyReader io.Reader
	// if get request, no need to read request body
	if c.Request.Method != http.MethodGet {
		err := common.DecodeJson(c.Request.Body, &mapResult)
		if err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "read_request_body_failed", http.StatusInternalServerError), nullBytes, err
		}
		if !setting.GetMjAccountFilterEnabled() {
			delete(mapResult, "accountFilter")
		}
		if !setting.GetMjNotifyEnabled() {
			delete(mapResult, "notifyHook")
		}
		if setting.GetMjModeClearEnabled() {
			for k := range mapResult {
				if strings.EqualFold(k, "mode") {
					delete(mapResult, k)
				}
			}
			if prompt, ok := mapResult["prompt"].(string); ok {
				mapResult["prompt"] = sanitizeMidjourneyPromptModeFlags(prompt)
			}
		}
		reqBody, err := common.Marshal(mapResult)
		if err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "marshal_request_body_failed", http.StatusInternalServerError), nullBytes, err
		}
		requestBodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequest(c.Request.Method, fullRequestURL, requestBodyReader)
	if err != nil {
		return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "create_request_failed", http.StatusInternalServerError), nullBytes, sanitizeOutboundError(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	// 使用带有超时的 context 创建新的请求
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	req.Header.Set("Accept", c.Request.Header.Get("Accept"))
	channelKey := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
	if channelKey != "" {
		auth := strings.TrimPrefix(channelKey, "Bearer ")
		req.Header.Set("mj-api-secret", auth)
	}
	if err := applyMidjourneyHeaderOverride(c, req, channelKey); err != nil {
		cancel()
		return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "channel_header_override_invalid", http.StatusInternalServerError), nullBytes, err
	}
	defer cancel()
	httpClient := GetHttpClient()
	if settings, ok := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting); ok {
		var clientErr error
		httpClient, clientErr = GetHttpClientWithProxySettings(settings.Proxy, settings)
		if clientErr != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "do_request_failed", http.StatusInternalServerError), nullBytes, sanitizeOutboundError(clientErr)
		}
	}
	if c != nil && c.Request != nil {
		if err := c.Request.Context().Err(); err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "request_cancelled", 499), nullBytes, err
		}
	}
	noRedirectClient := *httpClient
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		sanitized := sanitizeOutboundError(err)
		common.SysLog(common.LogText("do request failed: %s", sanitized.Error()))
		if isRawMidjourneyAmbiguousTransportError(err) {
			sanitized = fmt.Errorf("%w: %s", ErrMidjourneyAmbiguousSubmitTransport, sanitized.Error())
		}
		return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "do_request_failed", http.StatusInternalServerError), nullBytes, sanitized
	}
	defer CloseResponseBodyGracefully(resp)
	statusCode := resp.StatusCode
	//if statusCode != 200  {
	//	return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "bad_response_status_code", statusCode), nullBytes, nil
	//}
	if req != nil && req.Body != nil {
		err = req.Body.Close()
		if err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "close_request_body_failed", statusCode), nullBytes, err
		}
	}
	if c != nil && c.Request != nil && c.Request.Body != nil {
		err = c.Request.Body.Close()
		if err != nil {
			return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "close_request_body_failed", statusCode), nullBytes, err
		}
	}
	var midjResponse dto.MidjourneyResponse
	var midjourneyUploadsResponse dto.MidjourneyUploadResponse
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "read_response_body_failed", statusCode), nullBytes, err
	}
	logger.LogDebug(c, "midjourney response body: %s", responseBody)
	if len(responseBody) == 0 {
		return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "empty_response_body", statusCode), responseBody, errors.New("empty response body")
	} else {
		err = common.Unmarshal(responseBody, &midjResponse)
		if err != nil {
			err2 := common.Unmarshal(responseBody, &midjourneyUploadsResponse)
			if err2 != nil || !strings.HasSuffix(c.Request.URL.Path, "/submit/upload-discord-images") {
				return MidjourneyErrorWithStatusCodeWrapper(constant.MjErrorUnknown, "unmarshal_response_body_failed", statusCode), responseBody, err
			}
			midjResponse.Code, midjResponse.Description = midjourneyUploadsResponse.Code, midjourneyUploadsResponse.Description
		}
	}
	//for k, v := range resp.Header {
	//	c.Writer.Header().Set(k, v[0])
	//}
	return &dto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   midjResponse,
		UploadURLs: midjourneyUploadsResponse.Result,
	}, responseBody, nil
}
