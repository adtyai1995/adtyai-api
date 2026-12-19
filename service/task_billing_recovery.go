package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const adtyDurableBillingContextKey = "adty_durable_billing"
const adtyBillingOperationContextKey = "adty_billing_operation_key"

var activeBillingReservations sync.Map
var billingRecoveryOnce sync.Once
var billingProcessLeaseOwner = common.NewRequestId()

// AttachTaskBillingReservation connects the pre-upstream reservation to the
// durable task barrier. InsertWithContext commits the task and settlement
// intent together, so death before SettleBilling cannot strand the charge.
func AttachTaskBillingReservation(info *relaycommon.RelayInfo, task *model.Task) {
	if info == nil || task == nil {
		return
	}
	if session, ok := info.Billing.(*BillingSession); ok && session.operationKey != "" {
		task.PrivateData.BillingOperationKey = session.operationKey
		quota := session.tokenConsumed
		task.PrivateData.TokenConsumedQuota = &quota
	}
}

func projectBillingEarnings(key string) {
	// R-49: Live API requests leave AdtySiteEarningEvent unprojected (Projected=false) so the
	// hourly settlement engine projects daily/line rows and posts one aggregated wallet ledger
	// per site per hour without per-request site wallet row contention.
	_ = key
}

func projectAdtySiteEarningEvent(ctx context.Context, key string) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Pre-read site_id unlocked and acquire AdtySite -> earnings wallet FOR UPDATE
		// before locking AdtySiteEarningEvent so lock order matches canonical global order.
		var peek []model.AdtySiteEarningEvent
		if err := tx.Select("operation_key", "site_id", "projected", "review_status").
			Where("operation_key = ?", key).Limit(1).Find(&peek).Error; err != nil {
			return err
		}
		if len(peek) == 0 || peek[0].Projected || peek[0].ReviewStatus == model.AdtyEarningNeedsReview {
			return nil
		}
		if peek[0].SiteId > 0 {
			var site model.AdtySite
			if err := model.AdtyLockForUpdate(tx).Where("id = ?", peek[0].SiteId).Limit(1).Find(&site).Error; err != nil {
				return err
			}
			if err := preLockAdtySiteWalletsTx(tx, peek[0].SiteId, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
		}
		var rows []model.AdtySiteEarningEvent
		if err := model.AdtyLockForUpdate(tx).Where("operation_key = ?", key).Limit(1).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 || rows[0].Projected || rows[0].ReviewStatus == model.AdtyEarningNeedsReview {
			return nil
		}
		if rows[0].SiteId > 0 && rows[0].SiteId != peek[0].SiteId {
			if err := preLockAdtySiteWalletsTx(tx, rows[0].SiteId, model.AdtySiteWalletEarnings); err != nil {
				return err
			}
		}
		event := rows[0]
		ready, err := adtyReadyEarningEventsTx(tx, event.SiteId, time.Now().Unix()+1, []string{event.OperationKey})
		if err != nil || len(ready) == 0 {
			return err
		}
		event = ready[0]
		return projectAdtySiteEarningEventWithCreditTx(tx, &event, true)
	})
}

func adtySiteSettlementPositiveHeldTx(tx *gorm.DB, siteID int) (bool, error) {
	if tx == nil || siteID <= 0 {
		return false, nil
	}
	var site model.AdtySite
	find := tx.Select("id", "status", "settle_hold_reason", "settle_holds").Where("id = ?", siteID).Limit(1).Find(&site)
	if find.Error != nil {
		return false, find.Error
	}
	if find.RowsAffected == 0 {
		return false, nil
	}
	var unresolved int64
	if err := tx.Model(&model.AdtySiteEarningEvent{}).
		Where("site_id = ? AND review_status = ?", siteID, model.AdtyEarningNeedsReview).
		Count(&unresolved).Error; err != nil {
		return false, err
	}
	held := site.HasAdtySettlementHold()
	if unresolved == 0 {
		held = site.HasAdtySettlementHoldExceptReview()
	}
	return site.Status == model.AdtySiteStatusPending || held || unresolved > 0, nil
}

func projectAdtySiteEarningEventTx(tx *gorm.DB, event *model.AdtySiteEarningEvent) error {
	_, _, _, _, err := projectAdtySiteEarningDailyAndLineTx(tx, event, "", time.Now().Unix())
	return err
}

func projectAdtySiteEarningEventWithCreditTx(tx *gorm.DB, event *model.AdtySiteEarningEvent, immediateCredit bool) error {
	if event == nil || event.Projected || event.ReviewStatus == model.AdtyEarningNeedsReview {
		return nil
	}
	if !immediateCredit {
		return projectAdtySiteEarningEventTx(tx, event)
	}
	revenue, platform, earning, err := adtyDurableEarningSplitTx(tx, event)
	if err != nil {
		return err
	}
	kind := model.AdtySiteEarningUsage
	if event.Quota < 0 {
		kind = model.AdtySiteEarningRefund
	}
	// Only an explicit finance disposition can exclude earnings. IP/device
	// heuristics remain metadata and cannot cancel a confirmed charge's spread.
	if model.AdtyEarningIsSkipped(event.ReviewStatus) {
		kind = model.AdtySiteEarningSkipped
	}
	if kind != model.AdtySiteEarningSkipped && !earning.IsNegative() {
		held, holdErr := adtySiteSettlementPositiveHeldTx(tx, event.SiteId)
		if holdErr != nil {
			return holdErr
		}
		if held {
			return nil
		}
	}
	nowUnix := time.Now().Unix()
	if err := upsertAdtySiteEarningTx(tx, event.Day+"+op", adtySiteEarningEntry{
		SiteId: event.SiteId, SiteOwnerUserId: event.SiteOwnerUserId, UserId: event.UserId, OperationKey: event.OperationKey,
		Kind: kind, Reason: event.RiskFlag, Quota: event.AccountedQuota(), Revenue: revenue, Platform: platform, Earning: earning,
		ImmediateCredit: kind != model.AdtySiteEarningSkipped, MarkAvailable: kind != model.AdtySiteEarningSkipped, SettledAt: nowUnix,
	}); err != nil {
		return err
	}
	if err := recordDurableAdtySiteEarningLineTx(tx, event, revenue, platform, earning); err != nil {
		return err
	}
	return tx.Model(&model.AdtySiteEarningEvent{}).Where("operation_key = ?", event.OperationKey).Updates(map[string]any{
		"projected":  true,
		"settled_at": nowUnix,
	}).Error
}

func adtyBatchLoadBillingOpsTx(tx *gorm.DB, events []model.AdtySiteEarningEvent) (map[string]model.BillingOperation, error) {
	opsByKey := make(map[string]model.BillingOperation, len(events))
	if tx == nil || len(events) == 0 {
		return opsByKey, nil
	}
	keys := make([]string, 0, len(events))
	seen := make(map[string]struct{}, len(events))
	for i := range events {
		k := strings.TrimSpace(events[i].OperationKey)
		if k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	const chunkSize = 500
	for start := 0; start < len(keys); start += chunkSize {
		end := min(start+chunkSize, len(keys))
		var ops []model.BillingOperation
		if err := tx.Where("operation_key IN ?", keys[start:end]).Find(&ops).Error; err != nil {
			return nil, err
		}
		for i := range ops {
			opsByKey[ops[i].OperationKey] = ops[i]
		}
	}
	return opsByKey, nil
}

func adtyDurableEarningSplitWithOp(event *model.AdtySiteEarningEvent, op *model.BillingOperation) (revenue, platform, earning decimal.Decimal, err error) {
	if op != nil && op.UserId == event.UserId && op.SiteId == event.SiteId {
		if snap := op.RequestPriceSnapshot(); snap != nil {
			group, groupOK := model.ParseSnapshotDecimal(snap.GroupRatio)
			cost, costOK := model.ParseSnapshotDecimal(snap.SiteCostFactor)
			billed, billedOK := snap.BilledGroupRatioDecimal()
			if !groupOK || !costOK || !billedOK || !group.IsPositive() || !cost.IsPositive() || !billed.IsPositive() {
				err = model.ErrBillingOperationConflict
				return
			}
			revenue = decimal.NewFromInt(event.AccountedQuota()).Div(common.QuotaPerUnitDecimal()).Round(8)
			platform = decimal.NewFromInt(event.AccountedQuota()).Mul(group).Mul(cost).DivRound(billed.Mul(common.QuotaPerUnitDecimal()), 8)
			earning = revenue.Sub(platform)
			return
		}
	}
	revenue, platform, earning = AdtySiteEarningSplit(event.AccountedQuota(), decimal.NewFromFloat(event.Markup), decimal.NewFromFloat(event.CostFactor))
	return
}

func adtyDurableEarningSplitTx(tx *gorm.DB, event *model.AdtySiteEarningEvent) (revenue, platform, earning decimal.Decimal, err error) {
	var operations []model.BillingOperation
	if err = tx.Where("operation_key = ? AND user_id = ? AND site_id = ?", event.OperationKey, event.UserId, event.SiteId).Limit(1).Find(&operations).Error; err != nil {
		return
	}
	var op *model.BillingOperation
	if len(operations) > 0 {
		op = &operations[0]
	}
	return adtyDurableEarningSplitWithOp(event, op)
}

// RecoverBillingOperations retries durable decisions and expires only unbound
// reservations whose heartbeat has stopped.
func RecoverBillingOperations(ctx context.Context, limit int) error {
	limit = min(max(limit, 1), 1000)
	cutoff := time.Now().Add(-2 * time.Minute).Unix()
	var abandoned []model.BillingOperation
	if err := model.DB.WithContext(ctx).Where("state = ? AND reference_id = 0 AND updated_at < ?", model.BillingReserved, cutoff).
		Order("updated_at").Limit(limit).Find(&abandoned).Error; err != nil {
		return err
	}
	for _, op := range abandoned {
		if err := model.QueueExpiredBillingRefund(op.OperationKey, cutoff); err != nil {
			return err
		}
	}
	// 只有到点的 op 才进队列：next_retry_at = 0 是存量行与新建行（立即可以试），
	// 失败过的按退避阶梯排到将来。排序也必须换到 next_retry_at 上——失败会整笔
	// 回滚，updated_at 不前进，只按它排的话永久失败的 op 永远占据队头。
	retryNow := time.Now().Unix()
	var pending []model.BillingOperation
	if err := model.DB.WithContext(ctx).Where("state IN ? AND (next_retry_at IS NULL OR next_retry_at <= ?)",
		[]string{model.BillingSettlePending, model.BillingRefundPending}, retryNow).
		Order("next_retry_at, updated_at, operation_key").Limit(limit).Find(&pending).Error; err != nil {
		return err
	}
	var first error
	for _, op := range pending {
		settled, applied, err := model.ApplyBillingSettlement(op.OperationKey)
		if err == nil && applied && settled.State == model.BillingSettled && settled.Kind == "request" && strings.HasPrefix(settled.OperationKey, "mj:") && settled.BillingContext != "" {
			mj, decodeErr := settled.UnboundMidjourney()
			if decodeErr != nil {
				if first == nil {
					first = decodeErr
				}
			} else {
				recordMidjourneyBillingLog(mj, settled, model.LogTypeConsume, "")
			}
		}
		if err == nil && applied && (settled.Kind == "mj_charge" || settled.Kind == "mj_refund") {
			var row model.Task
			if err := model.DB.WithContext(ctx).First(&row, settled.ReferenceId).Error; err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			if settled.State == model.BillingRefunded && settled.ReservedQuota > 0 {
				recordMidjourneyBillingLog(row.Midjourney(), settled, model.LogTypeRefund, row.FailReason)
			} else if settled.State == model.BillingSettled {
				recordMidjourneyBillingLog(row.Midjourney(), settled, model.LogTypeConsume, "")
			}
		}
		if err != nil {
			if first == nil {
				first = err
			}
			// A temporary site/account fund-write restriction under anomaly review
			// must postpone recovery without consuming retry budget or transitioning
			// already-accepted settlements/refunds into permanent BillingDead.
			if errors.Is(err, model.ErrAdtyFundWriteRestricted) {
				if deferErr := model.DeferBillingOperationRetry(op.OperationKey, err, retryNow+300); deferErr != nil {
					common.SysError(common.LogText("billing recovery: failed to defer restricted operation %s: %s", op.OperationKey, deferErr.Error()))
				}
				continue
			}
			// 失败必须回执：不记 attempts 的话，同一条 op 每 15 秒重新排到队头，
			// 攒够 limit 条就把「其他所有待结算 op」全部饿死（ISS-R4-0094）。
			dead, retryErr := model.RecordBillingOperationRetryFailure(op.OperationKey, err, retryNow)
			if retryErr != nil {
				common.SysError(common.LogText("billing recovery: failed to record the retry budget for %s: %s", op.OperationKey, retryErr.Error()))
			}
			if dead {
				common.SysError(common.LogText("billing recovery: operation %s moved to the dead letter after %d attempts and needs manual settlement, last error: %s",
					op.OperationKey, model.BillingOperationMaxAttempts, err.Error()))
				// R6-11: Settle pending task/MJ flags when their billing op enters dead letter
				// so dead tasks do not permanently fill LIMIT 100 and starve healthy tasks.
				if op.Kind == "task" && op.ReferenceId > 0 {
					var deadTask model.Task
					if findErr := model.DB.WithContext(ctx).First(&deadTask, op.ReferenceId).Error; findErr == nil {
						if strings.TrimSpace(deadTask.PrivateData.BillingReviewReason) == "" {
							deadTask.PrivateData.BillingReviewReason = "billing operation moved to dead letter: " + op.OperationKey
						}
						_ = model.TaskWithoutBillingResolution(model.DB.WithContext(ctx).Model(&model.Task{})).Where("id = ?", deadTask.ID).
							Updates(map[string]any{"billing_pending": false, "private_data": deadTask.PrivateData}).Error
					}
				} else if op.Kind == "mj_refund" && op.ReferenceId > 0 {
					_ = model.ClearMidjourneyBillingPending(ctx, op.ReferenceId)
				} else if op.Kind == "mj_charge" && op.ReferenceId > 0 {
					// Preserve the initial hold for review. Delivery polling continues,
					// but automatic refunds wait for a confirmed debit.
					_ = model.ClearMidjourneyBillingPending(ctx, op.ReferenceId)
				}
			}
		}
	}
	// A dead initial debit cannot enter ordinary polling. Attach the known
	// result without moving funds or publishing a second sample.
	ids, err := model.DeadPluginDeliveries(model.DB.WithContext(ctx), limit)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := recoverPluginDelivery(ctx, id); err != nil && first == nil {
			first = err
		}
	}
	var tasks []model.Task
	if err := model.DB.WithContext(ctx).Where("platform <> ? AND billing_pending = ? AND billing_initial_pending = ?", constant.TaskPlatformMidjourney, true, false).
		Where("status IN ?", []string{model.TaskStatusSuccess, model.TaskStatusFailure}).
		Where("NOT EXISTS (SELECT 1 FROM billing_operations bo WHERE bo.state IN (?, ?, ?) AND bo.kind = ? AND bo.reference_id = tasks.id)",
			model.BillingDead, model.BillingSettlePending, model.BillingRefundPending, "task").
		Order("id").Limit(limit).Find(&tasks).Error; err != nil {
		return err
	}
	for i := range tasks {
		task := &tasks[i]
		if task.Status == model.TaskStatusFailure {
			RefundTaskQuota(ctx, task, task.FailReason)
			continue
		}
		result := (*relaycommon.TaskInfo)(task.PrivateData.CompletionBilling)
		if reason := taskUsageBillingReviewReason(task, result); reason != "" {
			// The polling owner has a bounded window to persist the facts. A
			// crash leaves the reservation intact, with no hook safe to replay.
			if reason != interruptedTaskUsage || task.UpdatedAt < cutoff {
				flagTaskBillingManualReview(ctx, task, reason)
			}
			continue
		}
		if GetTaskAdaptorFunc == nil && GetTaskAdaptorForTaskFunc == nil {
			flagTaskBillingManualReview(ctx, task, "no task adaptor factory is registered for platform "+string(task.Platform))
			continue
		}
		adaptor := ResolveTaskPollingAdaptor(task, task.Platform)
		if adaptor == nil {
			flagTaskBillingManualReview(ctx, task, "no task adaptor for platform "+string(task.Platform))
			continue
		}
		info := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId: task.ChannelId,
			},
		}
		if ch, chErr := model.CacheGetChannel(task.ChannelId); chErr == nil && ch != nil {
			baseURL := ch.GetBaseURL()
			if baseURL == "" {
				baseURL = constant.GetChannelBaseURL(ch.Type)
			}
			info.ChannelMeta.ChannelType = ch.Type
			info.ChannelMeta.ChannelBaseUrl = baseURL
			info.ChannelMeta.ChannelSetting = ch.GetSetting()
			info.ChannelMeta.HeadersOverride = ch.GetHeaderOverride()
			if resolvedKey, keyErr := ResolveTaskChannelPollKey(ch, task.PrivateData.Key); keyErr == nil {
				info.ApiKey = resolvedKey
			}
		} else if task.PrivateData.Key != "" {
			info.ApiKey = task.PrivateData.Key
		}
		adaptor.Init(info)
		if result == nil {
			result = &relaycommon.TaskInfo{Status: string(task.Status)}
		}
		finalizeTerminalTask(ctx, adaptor, task, result)
	}
	completed, err := model.RecoverMidjourneySubmissions(ctx, limit)
	CompleteMidjourneyDeliveries(ctx, completed, "Composition failed")
	if err != nil && first == nil {
		first = err
	}
	mjs, err := model.ListPendingRecoveryMidjourneyTasks(ctx, limit)
	if err != nil {
		return err
	}
	for i := range mjs {
		task := &mjs[i]
		if task.BillingChargePending {
			if _, err := settleDurableMidjourney(task); err != nil {
				if first == nil {
					first = err
				}
				continue
			}
		}
		if task.Status == model.TaskStatusFailure {
			RefundMidjourneyQuota(ctx, task, task.FailReason)
		} else if task.BillingPending {
			if task.Status == model.TaskStatusSuccess && task.BillingSiteId > 0 && task.BillingOperationKey != "" && model.AdtyFinalizeSiteInviteFundingTx != nil {
				if err := FinalizeMidjourneySiteInviteFunding(ctx, task); err != nil && first == nil {
					first = err
				}
			} else if err := model.ClearMidjourneyBillingPending(ctx, int64(task.Id)); err != nil && first == nil {
				first = err
			}
		}
	}
	// R-49: Unprojected AdtySiteEarningEvent rows are batch-projected by the hourly settlement
	// engine (service/adty_hourly_settlement.go) rather than per-event in 15s billing recovery.
	if err := model.BackfillMissingAdtyBillingHolds(ctx, limit); err != nil && first == nil {
		first = err
	}
	return first
}

func recoverPluginDelivery(ctx context.Context, id int64) error {
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		task, ops, err := model.LockTaskBillingReviewTx(tx, model.TaskBillingTarget{TaskID: id})
		if err != nil {
			return err
		}
		if !task.BillingInitialPending || task.BillingResolution.Data != nil || task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
			return nil
		}
		for _, op := range ops {
			if op.Kind != "request" || op.ReferenceId != id || op.State != model.BillingDead {
				continue
			}
			source, err := model.FirstPluginDeliveryTx(tx, task)
			if err != nil || source == nil || extractingPluginUsage(source) {
				return err
			}
			return savePluginDeliveryForReviewTx(tx, task, source)
		}
		return nil
	})
}

// flagTaskBillingManualReview 收口「恢复链救不了」的任务：一条 SysError 留痕，
// 行上写复核原因并把 billing_pending 关掉。
//
// 为什么不能只是 continue：这两个分支既不推进也不写日志，任务每 15 秒被同一个
// 地方跳过（`billing_pending = true AND billing_initial_pending = false`），预扣
// 额度永久停在中间态且运营完全看不到（ISS-R4-0095）。
//
// 为什么不顺手退或补扣：没有 adaptor 就重算不出实际用量，退多少、补多少都是猜。
// 预扣额度保持原样，由 BillingReviewReason 交给人工判断——恢复链在这里只负责
// 「让这行停下来并被看见」，不替人做财务决定。
func flagTaskBillingManualReview(ctx context.Context, task *model.Task, reason string) {
	if task == nil {
		return
	}
	common.SysError(common.LogText("task billing recovery: %s, task %s platform %s user %d keeps its reserved charge and is flagged for manual review",
		reason, task.TaskID, task.Platform, task.UserId))
	task.PrivateData.BillingReviewReason = reason
	query := model.TaskWithoutBillingResolution(model.DB.WithContext(ctx).Model(&model.Task{})).Where("id = ? AND billing_pending = ?", task.ID, true)
	if reason == interruptedTaskUsage {
		// An in-flight poll may have published the facts after our scan.
		query = query.Where("updated_at = ?", task.UpdatedAt)
	}
	err := query.Updates(map[string]any{"billing_pending": false, "private_data": task.PrivateData}).Error
	if err != nil {
		// 写不进去就还是原来的死循环，所以这一条必须报出来，不能只返回。
		common.SysError(common.LogText("task billing recovery: failed to flag task %s for manual review: %s", task.TaskID, err.Error()))
		return
	}
	task.BillingPending = false
}

// StartBillingRecovery runs on every serving node, including non-master nodes,
// so long requests renew their reservations. Process death stops heartbeats;
// any node can then atomically recover the expired reservation.
func StartBillingRecovery() {
	billingRecoveryOnce.Do(func() {
		bgCtx := adtyBackgroundContext()
		GoAdtySafe("billing_recovery", func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			runOnce := func() {
				defer func() {
					if r := recover(); r != nil {
						common.SysError(common.LogText("billing recovery tick panicked: %v", r))
					}
				}()
				if bgCtx.Err() != nil || model.DB == nil {
					return
				}
				keys := []string{}
				activeBillingReservations.Range(func(key, _ any) bool { keys = append(keys, key.(string)); return true })
				if len(keys) > 0 {
					hbCtx, hbCancel := context.WithTimeout(bgCtx, 5*time.Second)
					if err := model.DB.WithContext(hbCtx).Model(&model.BillingOperation{}).
						Where("operation_key IN ? AND state = ? AND lease_owner = ?", keys, model.BillingReserved, billingProcessLeaseOwner).
						UpdateColumn("updated_at", time.Now().Unix()).Error; err != nil && hbCtx.Err() == nil {
						common.SysError(common.LogText("billing reservation heartbeat failed: %s", err.Error()))
					}
					hbCancel()
				}
				if bgCtx.Err() != nil {
					return
				}
				ctx, cancel := context.WithTimeout(bgCtx, 30*time.Second)
				if err := RecoverBillingOperations(ctx, 100); err != nil && bgCtx.Err() == nil {
					common.SysError(common.LogText("billing recovery remains pending: %s", err.Error()))
				}
				cancel()
			}
			runOnce()
			for {
				select {
				case <-bgCtx.Done():
					return
				case <-ticker.C:
					runOnce()
				}
			}
		})
	})
}
