package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	hosttypes "github.com/QuantumNous/new-api/types"

	"gorm.io/gorm"
)

// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(ctx context.Context, baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
	ParseTaskResult(ctx context.Context, task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务到达终态（成功/失败）时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(ctx context.Context, task *model.Task, taskResult *relaycommon.TaskInfo) int
}

type BatchTaskPollingAdaptor interface {
	TaskPollingAdaptor
	FetchMode() string
	FetchBatchTasks(ctx context.Context, baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error)
	ParseBatchResult(ctx context.Context, tasks []*model.Task, resp *http.Response, body []byte) (map[string]*BatchTaskResult, error)
}

const taskPollTimeout = 30 * time.Second
const taskPollMaxResponseBytes = 8 << 20

// TaskPollContext bounds the entire query, including plugin hooks and body reads.
func TaskPollContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, taskPollTimeout)
}

// ReadTaskPollBody rejects oversized responses rather than parsing truncated JSON.
func ReadTaskPollBody(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("empty task poll response")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, taskPollMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > taskPollMaxResponseBytes {
		return nil, fmt.Errorf("task poll response exceeds %d bytes", taskPollMaxResponseBytes)
	}
	return body, nil
}

const (
	pollClassOK           = "ok"
	pollClassOtherClient  = "other_client"
	pollClassNotFound     = "not_found"
	pollClassAuth         = "auth"
	pollClassTransient    = "transient"
	pollClassUnrecognized = "unrecognized"
	pollClassHookError    = "hook_error"
	pollClassTransport    = "transport_error"
)

type BatchTaskResult struct {
	TaskInfo   relaycommon.TaskInfo
	Action     string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Data       any
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// GetTaskAdaptorForTaskFunc 按任务提交时冻结的插件 (key, version) 获取适配器。
var GetTaskAdaptorForTaskFunc func(task *model.Task, platform constant.TaskPlatform) TaskPollingAdaptor

func ResolveTaskPollingAdaptor(task *model.Task, platform constant.TaskPlatform) TaskPollingAdaptor {
	if snapshot := task.TaskPluginSnapshot(); snapshot != nil {
		if GetTaskAdaptorForTaskFunc != nil {
			if adaptor := GetTaskAdaptorForTaskFunc(task, platform); adaptor != nil {
				return adaptor
			}
		}
		if snapshot.Version != "" {
			return nil
		}
	}
	if GetTaskAdaptorFunc != nil {
		return GetTaskAdaptorFunc(platform)
	}
	return nil
}

// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 在同一计费 family 锁和任务行锁内核验截止时间、终态并退回原付款方。
func sweepTimedOutTasks(ctx context.Context) {
	if ctx.Err() != nil || constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks, err := model.GetTaskTimeoutCandidates(ctx, cutoff, 100)
	if err != nil {
		logger.LogError(ctx, common.LogText("failed to select timed out tasks: %s", err.Error()))
		return
	}
	timedOutCount := 0
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		won, err := expireUnconfirmedTask(ctx, task.ID, cutoff)
		if err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutTasks error for task %s: %v", task.TaskID, err))
			continue
		}
		if won {
			timedOutCount++
		}
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

func expireUnconfirmedTask(ctx context.Context, taskID, cutoff int64) (bool, error) {
	var task *model.Task
	var settled *model.BillingOperation
	var collector *model.AdtyPostCommitTierRefreshCollector
	var refundQuota int
	var completedPeers []*model.Midjourney
	var inherited bool
	won := false
	reason := "Task timed out"
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		tx, collector = model.WithAdtyPostCommitTierRefresh(tx)
		var ops []model.BillingOperation
		var err error
		task, ops, err = model.LockTaskBillingReviewTx(tx, model.TaskBillingTarget{TaskID: taskID})
		if err != nil {
			return err
		}
		if task == nil || task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure || task.BillingResolution.Data != nil {
			return nil
		}
		submitTime, finishTime := task.SubmitTime, time.Now().Unix()
		if task.Platform == constant.TaskPlatformMidjourney {
			submitTime /= 1000
			finishTime = time.Now().UnixMilli()
		}
		accepted := task.CreatedAt
		if accepted <= 0 {
			accepted = submitTime
		}
		if accepted <= 0 || accepted >= cutoff {
			return nil
		}
		if task.Platform != constant.TaskPlatformMidjourney {
			source, err := model.FirstPluginDeliveryTx(tx, task)
			if err != nil {
				return err
			}
			if source != nil {
				if task.BillingInitialPending || extractingPluginUsage(source) {
					return nil
				}
				inherited = true
				return savePluginDeliveryTx(tx, task, source)
			}
		}
		fromStatus := task.Status
		isLegacy := submitTime > 0 && submitTime < model.TaskRefundLegacyCutoff
		if isLegacy {
			reason = "Legacy task timed out. Contact the administrator."
		} else if task.Quota > 0 || len(ops) > 0 {
			refundQuota = task.Quota
			task, settled, err = model.ApplyReviewedTaskBillingTx(tx, task, ops, model.TaskBillingResolutionRequest{Decision: "refund"})
			if err != nil {
				return err
			}
			fromStatus = model.TaskStatusFailure
		}
		write := model.TaskWithoutBillingResolution(tx.Model(task)).Where("status = ?", fromStatus).
			Updates(map[string]any{"status": model.TaskStatusFailure, "progress": "100%", "finish_time": finishTime, "fail_reason": reason,
				"quota": 0, "billing_pending": false, "billing_initial_pending": false})
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return model.ErrBillingOperationConflict
		}
		task.Status, task.FinishTime, task.FailReason = model.TaskStatusFailure, finishTime, reason
		if task.Platform == constant.TaskPlatformMidjourney && !isLegacy {
			completedPeers, err = model.FinishExpiredMidjourneyTx(tx, task)
			if err != nil {
				return err
			}
		}
		won = true
		return nil
	})
	if err == nil && inherited {
		finalizeTerminalTask(ctx, nil, task, task.PrivateData.CompletionBilling)
	}
	if err != nil || !won {
		return false, err
	}
	if !task.PrivateData.SubmitTrafficExcluded {
		RecordTerminalTaskTraffic(task, time.Time{})
	}
	CompleteMidjourneyDeliveries(ctx, completedPeers, reason)
	model.FlushAdtyPostCommitTierRefresh(collector)
	model.RefreshBillingSettlement(settled)
	if settled != nil {
		projectBillingEarnings(settled.OperationKey)
	}
	if refundQuota > 0 && task.Platform == constant.TaskPlatformMidjourney {
		recordMidjourneyBillingLog(task.Midjourney(), settled, model.LogTypeRefund, reason)
	} else if refundQuota > 0 {
		other := taskBillingOther(task)
		other.SetAdmin("billing_operation_key", settled.OperationKey)
		other.SetPublic("reason", reason)
		model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{UserId: task.UserId, LogType: model.LogTypeRefund, ChannelId: task.ChannelId,
			ModelName: taskModelName(task), Quota: refundQuota, TokenId: task.PrivateData.TokenId, Group: task.Group, Other: other})
	}
	return true, nil
}

// FailTasksWithoutChannel 把查不到渠道或没有上游任务号的任务收成失败，并退回预扣。
// 用状态条件更新，避免和已经完成的结算抢同一行。
func FailTasksWithoutChannel(ctx context.Context, tasks []*model.Task, reason string) {
	if reason == "" {
		reason = "Failed to get the channel information. Please contact the administrator"
	}
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		if task == nil {
			continue
		}
		if !TaskReadyForPolling(task) {
			continue
		}
		if err := failTaskFromPoll(ctx, nil, task, task.Status, reason); err != nil {
			logger.LogError(ctx, common.LogText("fail task without channel %s: %s", task.TaskID, err.Error()))
		}
	}
}

func tasksForPollingKeys(channelID int, ids []string, taskM map[string]*model.Task) []*model.Task {
	out := make([]*model.Task, 0, len(ids))
	for _, id := range ids {
		if task, ok := taskM[id]; ok && task != nil && task.ChannelId == channelID {
			out = append(out, task)
		}
	}
	return out
}

// TaskPollSummary is the result recorded on an async_task_poll system task row,
// summarizing one polling pass.
type TaskPollSummary struct {
	UnfinishedTasks  int `json:"unfinished_tasks"`
	PlatformsScanned int `json:"platforms_scanned"`
	NullTasksFailed  int `json:"null_tasks_failed"`
}

// RunTaskPollingOnce performs one async-task (Suno/video) polling pass
// synchronously. It honors ctx cancellation (the system-task runner cancels it
// when the lease is lost) and, when report is non-nil, reports progress as
// (processedPlatforms, totalPlatforms). Timeout refunds run even when the task
// adaptor factory is unavailable; only upstream polling requires the factory.
func RunTaskPollingOnce(ctx context.Context, report func(processed, total int)) TaskPollSummary {
	summary := TaskPollSummary{}
	if ctx == nil {
		ctx = context.Background()
	}

	common.SysLog(common.LogText("task progress polling started"))
	sweepTimedOutTasks(ctx)
	if GetTaskAdaptorFunc == nil && GetTaskAdaptorForTaskFunc == nil {
		return summary
	}
	allTasks, err := model.NextUnfinishedTaskPollPage(ctx, constant.TaskQueryLimit)
	if err != nil {
		logger.LogError(ctx, common.LogText("failed to select async task polling page: %s", err.Error()))
		return summary
	}
	summary.UnfinishedTasks = len(allTasks)
	platformTask := make(map[constant.TaskPlatform][]*model.Task)
	for _, t := range allTasks {
		platformTask[t.Platform] = append(platformTask[t.Platform], t)
	}

	totalPlatforms := len(platformTask)
	processedPlatforms := 0
	for platform, tasks := range platformTask {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedPlatforms, totalPlatforms)
		}
		processedPlatforms++
		if len(tasks) == 0 {
			continue
		}
		summary.PlatformsScanned++
		taskChannelM := make(map[int][]string)
		taskM := make(map[string]*model.Task)
		nullTasks := make([]*model.Task, 0)
		for _, task := range tasks {
			upstreamID := task.GetUpstreamTaskID()
			if upstreamID == "" {
				// 统计失败的未完成任务
				nullTasks = append(nullTasks, task)
				continue
			}
			// Index local rows by their primary key; neither provider IDs nor
			// historical public task IDs are globally unique.
			taskKey := strconv.FormatInt(task.ID, 10)
			taskM[taskKey] = task
			taskChannelM[task.ChannelId] = append(taskChannelM[task.ChannelId], taskKey)
		}
		if len(nullTasks) > 0 {
			summary.NullTasksFailed += len(nullTasks)
			FailTasksWithoutChannel(ctx, nullTasks, "task id is empty")
			logger.LogInfo(ctx, common.LogText("Fix null task_id task success: %d", len(nullTasks)))
		}
		if len(taskChannelM) == 0 {
			continue
		}

		DispatchPlatformUpdate(ctx, platform, taskChannelM, taskM)
	}
	if report != nil && ctx.Err() == nil {
		report(totalPlatforms, totalPlatforms)
	}
	common.SysLog(common.LogText("task progress polling finished"))
	return summary
}

// DispatchPlatformUpdate 按平台分发轮询更新，并按每个任务实际绑定的适配器 FetchMode 分区（R2-035）。
func DispatchPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	if platform == constant.TaskPlatformMidjourney {
		// MJ 轮询由其自身处理，这里预留入口
		return
	}
	var adaptor TaskPollingAdaptor
	if GetTaskAdaptorFunc != nil {
		adaptor = GetTaskAdaptorFunc(platform)
	}
	defaultBatchAdaptor, defaultIsBatch := adaptor.(BatchTaskPollingAdaptor)
	defaultIsBatch = defaultIsBatch && defaultBatchAdaptor.FetchMode() == "batch"

	batchTaskChannelM := make(map[int][]string)
	singleTaskChannelM := make(map[int][]string)
	for channelID, taskIds := range taskChannelM {
		for _, id := range taskIds {
			task := taskM[id]
			isBatch := defaultIsBatch
			if task.TaskPluginSnapshot() != nil {
				pinned := ResolveTaskPollingAdaptor(task, task.Platform)
				if pinned == nil {
					logger.LogWarn(ctx, common.LogText("task %s is waiting for its pinned plugin version", task.TaskID))
					continue
				}
				batch, ok := pinned.(BatchTaskPollingAdaptor)
				isBatch = ok && batch.FetchMode() == "batch"
			}
			if task != nil && taskAwaitingDelivery(task) {
				if handled, err := inheritCommittedDelivery(ctx, task); err != nil {
					logger.LogError(ctx, err.Error())
					continue
				} else if handled {
					continue
				}
			}
			if isBatch {
				batchTaskChannelM[channelID] = append(batchTaskChannelM[channelID], id)
			} else {
				singleTaskChannelM[channelID] = append(singleTaskChannelM[channelID], id)
			}
		}
	}
	if len(batchTaskChannelM) > 0 {
		var passBatch BatchTaskPollingAdaptor
		if defaultIsBatch {
			passBatch = defaultBatchAdaptor
		}
		if err := UpdateBatchTasks(ctx, passBatch, batchTaskChannelM, taskM); err != nil {
			common.SysLog(common.LogText("UpdateBatchTasks fail: %s", err))
		}
	}
	if len(singleTaskChannelM) > 0 {
		if err := UpdateVideoTasks(ctx, platform, singleTaskChannelM, taskM); err != nil {
			common.SysLog(common.LogText("UpdateVideoTasks fail: %s", err))
		}
	}
}

func taskPollingPluginGroupKey(task *model.Task) string {
	if task == nil || task.PrivateData.Execution == nil || task.PrivateData.Execution.TaskPlugin == nil {
		return ""
	}
	tp := task.PrivateData.Execution.TaskPlugin
	return fmt.Sprintf("%s@%s#%d", tp.Key, tp.Version, tp.Generation)
}

func UpdateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	for channelId, taskIds := range taskChannelM {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Partition tasks on the same channel by pinned (pluginKey, pluginVersion, generation)
		// so concurrent plugin upgrades never mix task versions in one batch poll.
		groupOrder := make([]string, 0, 1)
		grouped := make(map[string][]string, 1)
		for _, id := range taskIds {
			gk := taskPollingPluginGroupKey(taskM[id])
			if _, exists := grouped[gk]; !exists {
				groupOrder = append(groupOrder, gk)
			}
			grouped[gk] = append(grouped[gk], id)
		}
		for _, gk := range groupOrder {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := updateBatchTasks(ctx, adaptor, channelId, grouped[gk], taskM); err != nil {
				logger.LogError(ctx, common.LogText("channel #%d failed to update async tasks: %s", channelId, err.Error()))
			}
		}
	}
	return ctx.Err()
}

// ResolvePollingChannel looks up a channel for task polling and verifies
// cache-miss ErrRecordNotFound authoritatively against the database so a stale
// multi-node channel cache snapshot never falsely fails live tasks.
// missingInDB is true only when the database itself explicitly reports not found.
func ResolvePollingChannel(channelId int) (*model.Channel, bool, error) {
	ch, err := model.CacheGetChannel(channelId)
	if err == nil {
		return ch, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	if !common.MemoryCacheEnabled {
		return nil, true, err
	}
	if model.DB == nil {
		return nil, false, err
	}
	dbCh, dbErr := model.GetChannelById(channelId, true)
	if dbErr == nil && dbCh != nil {
		return dbCh, false, nil
	}
	if errors.Is(dbErr, gorm.ErrRecordNotFound) {
		return nil, true, dbErr
	}
	return nil, false, dbErr
}

// ResolveTaskChannelPollKey resolves a single concrete upstream API key for
// background task polling, artifact proxying, and billing recovery. It prefers
// the task's recorded submission key (PrivateData.Key) and falls back to an
// enabled single key from ch (never returning a raw newline-joined multi-key string).
func ResolveTaskChannelPollKey(ch *model.Channel, taskKey string) (string, error) {
	if trimmed := strings.TrimSpace(taskKey); trimmed != "" && !strings.ContainsAny(trimmed, "\r\n") {
		return trimmed, nil
	}
	if ch == nil {
		return "", nil
	}
	if !ch.ChannelInfo.IsMultiKey && !strings.ContainsAny(ch.Key, "\r\n") {
		return ch.Key, nil
	}
	if nextKey, _, err := ch.GetNextEnabledKey(); err == nil && strings.TrimSpace(nextKey) != "" {
		return strings.TrimSpace(nextKey), nil
	} else if ch.ChannelInfo.IsMultiKey {
		keys := ch.GetKeys()
		for idx, k := range keys {
			status := common.ChannelStatusEnabled
			if ch.ChannelInfo.MultiKeyStatusList != nil {
				if s, ok := ch.ChannelInfo.MultiKeyStatusList[idx]; ok {
					status = s
				}
			}
			if status == common.ChannelStatusEnabled && strings.TrimSpace(k) != "" {
				return strings.TrimSpace(k), nil
			}
		}
		if err != nil {
			return "", fmt.Errorf("no enabled key available for channel %d: %s", ch.Id, err.Error())
		}
		return "", fmt.Errorf("no enabled key available for channel %d", ch.Id)
	}
	for _, k := range ch.GetKeys() {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", fmt.Errorf("no enabled key available for channel %d", ch.Id)
}

// TaskReadyForPolling applies the same settlement and retry gates to the
// scheduled poller and to synchronous waits for asynchronous images.
func TaskReadyForPolling(task *model.Task) bool {
	return taskAwaitingDelivery(task) && task.PrivateData.PollRetryAt <= time.Now().Unix()
}

// TaskAwaitingDelivery reports whether task has completed initial billing
// settlement and is eligible for poll/realtime status transitions.
func TaskAwaitingDelivery(task *model.Task) bool {
	return task != nil && taskAwaitingDelivery(task)
}

// IsKnownPollStatus reports whether status is a valid persisted task poll state.
func IsKnownPollStatus(status model.TaskStatus) bool {
	return status != "" && status != model.TaskStatusUnknown && knownPollStatus(status)
}

// Backoff limits new requests, never the publication of an in-flight result.
func taskAwaitingDelivery(task *model.Task) bool {
	return task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure &&
		!task.BillingInitialPending && !task.BillingPending && task.BillingResolution.Data == nil &&
		strings.TrimSpace(task.PrivateData.BillingReviewReason) == ""
}

func updateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, common.LogText("channel #%d has %d unfinished tasks", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	ch, missingInDB, err := ResolvePollingChannel(channelId)
	if err != nil {
		common.SysLog(common.LogText("ResolvePollingChannel: %v", err))
		if missingInDB {
			failed := tasksForPollingKeys(channelId, taskIds, taskM)
			FailTasksWithoutChannel(ctx, failed, "Failed to get the channel information. Please contact the administrator")
		}
		return err
	}
	proxy := ch.GetSetting().Proxy
	baseURL := ch.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(ch.Type)
	}
	tasks := make([]*model.Task, 0, len(taskIds))
	for _, upstreamID := range taskIds {
		if task := taskM[upstreamID]; task != nil {
			if task.ChannelId != channelId {
				return fmt.Errorf("task does not belong to polling channel %d", channelId)
			}
			if !TaskReadyForPolling(task) {
				continue
			}
			if task.GetUpstreamTaskID() == "" {
				FailTasksWithoutChannel(ctx, []*model.Task{task}, "task id is empty")
				continue
			}
			tasks = append(tasks, task)
		}
	}
	if len(tasks) == 0 {
		return nil
	}
	if task := tasks[0]; task.TaskPluginSnapshot() != nil {
		pinned := ResolveTaskPollingAdaptor(task, task.Platform)
		if pinned == nil {
			return fmt.Errorf("pinned task plugin version unavailable for task %s", task.TaskID)
		}
		if pinnedBatch, ok := pinned.(BatchTaskPollingAdaptor); ok && pinnedBatch.FetchMode() == "batch" {
			adaptor = pinnedBatch
		} else {
			for _, taskID := range taskIds {
				if err := updateVideoSingleTask(ctx, pinned, ch, taskID, taskM); err != nil {
					logger.LogError(ctx, common.LogText("Failed to update pinned task %s: %s", taskID, err.Error()))
				}
			}
			return nil
		}
	}
	if adaptor == nil {
		return fmt.Errorf("batch task adaptor not found for channel %d", channelId)
	}
	// Upstream IDs are unique only within a user's concrete account and
	// pinned driver. Never let a response select a task in another bucket.
	type batchKey struct {
		user    int
		account string
	}
	keyOrder := make([]batchKey, 0, 1)
	tasksByKey := make(map[batchKey][]*model.Task, 1)
	for _, task := range tasks {
		pollKey, keyErr := ResolveTaskChannelPollKey(ch, task.PrivateData.Key)
		if keyErr != nil {
			if err := recordPollFailure(ctx, adaptor, task, task.Status, pollClassAuth, 0, keyErr.Error()); err != nil {
				logger.LogError(ctx, common.LogText("Failed to record key resolution error for task %s: %s", task.TaskID, err.Error()))
			}
			continue
		}
		key := batchKey{task.UserId, pollKey}
		if _, exists := tasksByKey[key]; !exists {
			keyOrder = append(keyOrder, key)
		}
		tasksByKey[key] = append(tasksByKey[key], task)
	}
	var firstErr error
	for _, key := range keyOrder {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pollKey := key.account
		bucketTasks := tasksByKey[key]
		bucketInfo := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:     ch.Type,
				ChannelId:       ch.Id,
				ChannelBaseUrl:  baseURL,
				ApiKey:          pollKey,
				ChannelSetting:  ch.GetSetting(),
				HeadersOverride: ch.GetHeaderOverride(),
			},
		}
		adaptor.Init(bucketInfo)
		if err := pollBatchTaskBucket(ctx, adaptor, channelId, baseURL, pollKey, proxy, bucketTasks); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func pollBatchTaskBucket(
	ctx context.Context,
	adaptor BatchTaskPollingAdaptor,
	channelId int,
	baseURL, pollKey, proxy string,
	tasks []*model.Task,
) error {
	channelTasks := make(map[string]*model.Task, len(tasks))
	unique := make([]*model.Task, 0, len(tasks))
	for _, task := range tasks {
		id := task.GetUpstreamTaskID()
		if channelTasks[id] == nil {
			channelTasks[id] = task
			unique = append(unique, task)
		}
	}
	pollCtx, cancel := TaskPollContext(ctx)
	defer cancel()
	resp, err := adaptor.FetchBatchTasks(pollCtx, baseURL, pollKey, unique, proxy)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		common.SysLog(common.LogText("Get Task Do req error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, err.Error())
	}
	if resp == nil || resp.Body == nil {
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, "empty task poll response")
	}
	responseBody, err := ReadTaskPollBody(resp)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		common.SysLog(common.LogText("Get batch task parse body error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, resp.StatusCode, err.Error())
	}
	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		for _, task := range tasks {
			if task != nil {
				logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
			}
		}
		return failTasksFromPoll(ctx, adaptor, tasks, "Upstream task not found")
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d http=%d", channelId, resp.StatusCode))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransient, resp.StatusCode, "")
	}
	responseItems, err := adaptor.ParseBatchResult(pollCtx, unique, resp, responseBody)
	if err != nil {
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassHookError, resp.StatusCode, err.Error())
	}
	// Validate the complete batch before publishing any result.
	for upstreamID, item := range responseItems {
		if channelTasks[upstreamID] == nil || item == nil || (item.TaskInfo.TaskID != "" && item.TaskInfo.TaskID != upstreamID) {
			return fmt.Errorf("batch response contains an unknown or empty task result")
		}
	}
	// Publish every parsed terminal result before any completion hook can
	// consume the batch's remaining time or block another delivery.
	var completed []pluginDelivery
	var firstErr error
	for _, task := range tasks {
		upstreamID := task.GetUpstreamTaskID()
		responseItem := responseItems[upstreamID]
		if responseItem == nil {
			continue
		}
		snap := task.Snapshot()
		httpClass := classifyPollHTTP(resp.StatusCode)
		parsedStatus := model.TaskStatus(responseItem.TaskInfo.Status)
		if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateBatchTasks task error: %s", err.Error()))
			}
			continue
		}
		if httpClass == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateBatchTasks task error: %s", err.Error()))
			}
			continue
		}
		if isNonTerminalPollStatus(parsedStatus) {
			if ctx.Err() != nil {
				continue
			}
			if handled, err := inheritCommittedDelivery(ctx, task); handled || err != nil {
				if err != nil && firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		// Publishing a terminal commits all matching local rows at once.
		if !isNonTerminalPollStatus(parsedStatus) && channelTasks[upstreamID] != task {
			continue
		}
		task.PrivateData.PollFailures = 0
		task.PrivateData.TrafficOutcomeExcluded = false
		task.PrivateData.PollRetryAt, task.PrivateData.PollReviewReason = 0, ""
		if len(responseItem.TaskInfo.PluginState) > 0 {
			task.PrivateData.PluginState = responseItem.TaskInfo.PluginState
		}
		task.Status = parsedStatus
		task.FailReason = ""
		if batchPollMarksFailure(task.Status) {
			task.FailReason = responseItem.TaskInfo.Reason
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.TaskID, model.PublicTaskFailureReason(task.FailReason, task.PrivateData.Key)))
		}
		if task.SubmitTime == 0 {
			task.SubmitTime = responseItem.SubmitTime
		}
		if responseItem.StartTime != 0 {
			task.StartTime = responseItem.StartTime
		}
		if responseItem.TaskInfo.Progress != "" {
			task.Progress = responseItem.TaskInfo.Progress
		}
		if responseItem.Data != nil {
			task.SetData(responseItem.Data)
		} else if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
			logger.LogWarn(ctx, common.LogText(
				"Batch task %s reached terminal status without data; preserving existing task data",
				task.TaskID,
			))
		}
		if responseItem.TaskInfo.Url != "" {
			task.PrivateData.ResultURL = responseItem.TaskInfo.Url
		}

		if isNonTerminalPollStatus(parsedStatus) {
			if _, err := task.UpdateWithStatus(snap.Status); err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		task.FinishTime = responseItem.FinishTime
		delivery, err := commitPolledTerminal(task, &responseItem.TaskInfo)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if len(delivery) != 0 {
			completed = append(completed, delivery)
		}
	}
	for _, delivery := range completed {
		if err := settlePolledTerminal(pollCtx, adaptor, delivery); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// batchPollMarksFailure is true only when the parsed status is already FAILURE.
// A non-empty progress note on NOT_START, QUEUED, or IN_PROGRESS must not
// finish the task or refund the pre-charge. SUCCESS stays irreversible.
func batchPollMarksFailure(status model.TaskStatus) bool {
	return status == model.TaskStatusFailure
}

// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, taskChannelM map[int][]string, taskM map[string]*model.Task) error {
	channelIDs := make([]int, 0, len(taskChannelM))
	for channelID := range taskChannelM {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelId := range channelIDs {
		taskIds := taskChannelM[channelId]
		if len(taskIds) == 0 {
			continue
		}
		taskIds = append([]string(nil), taskIds...)

		wg.Add(1)
		common.Go(func() {
			defer wg.Done()
			if err := updateVideoTasks(ctx, platform, channelId, taskIds, taskM); err != nil {
				logger.LogError(ctx, common.LogText("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, taskIds []string, taskM map[string]*model.Task) error {
	logger.LogInfo(ctx, common.LogText("Channel #%d pending video tasks: %d", channelId, len(taskIds)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(taskIds) == 0 {
		return nil
	}
	cacheGetChannel, missingInDB, err := ResolvePollingChannel(channelId)
	if err != nil {
		if missingInDB {
			failed := tasksForPollingKeys(channelId, taskIds, taskM)
			FailTasksWithoutChannel(ctx, failed, "Failed to get the channel information. Please contact the administrator")
		}
		return fmt.Errorf("ResolvePollingChannel failed: %w", err)
	}
	var adaptor TaskPollingAdaptor
	if GetTaskAdaptorFunc != nil {
		adaptor = GetTaskAdaptorFunc(platform)
	}
	if adaptor != nil {
		chBaseURL := cacheGetChannel.GetBaseURL()
		if chBaseURL == "" {
			chBaseURL = constant.GetChannelBaseURL(cacheGetChannel.Type)
		}
		initialKey, _ := ResolveTaskChannelPollKey(cacheGetChannel, "")
		info := &relaycommon.RelayInfo{}
		info.ChannelMeta = &relaycommon.ChannelMeta{
			ChannelType:     cacheGetChannel.Type,
			ChannelId:       cacheGetChannel.Id,
			ChannelBaseUrl:  chBaseURL,
			ChannelSetting:  cacheGetChannel.GetSetting(),
			HeadersOverride: cacheGetChannel.GetHeaderOverride(),
		}
		info.ApiKey = initialKey
		adaptor.Init(info)
	}
	disablePollingSleep := cacheGetChannel.GetOtherSettings().DisableTaskPollingSleep
	for i, taskId := range taskIds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, taskId, taskM); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update video task %s: %s", taskId, err.Error()))
		}
		if disablePollingSleep || i == len(taskIds)-1 {
			continue
		}

		// sleep 1 second between tasks for this channel only.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return nil
}

func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, taskId string, taskM map[string]*model.Task) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	baseURL := constant.GetChannelBaseURL(ch.Type)
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	proxy := ch.GetSetting().Proxy

	task := taskM[taskId]
	if task == nil || task.ChannelId != ch.Id {
		logger.LogError(ctx, common.LogText("Task %s not found in taskM", taskId))
		return fmt.Errorf("task %s not found", taskId)
	}
	if !TaskReadyForPolling(task) {
		return nil
	}
	key, keyErr := ResolveTaskChannelPollKey(ch, task.PrivateData.Key)
	if task.TaskPluginSnapshot() != nil {
		adaptor = ResolveTaskPollingAdaptor(task, task.Platform)
		if adaptor == nil {
			return fmt.Errorf("pinned task plugin version unavailable for task %s", task.TaskID)
		}
		adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:     ch.Type,
			ChannelId:       ch.Id,
			ChannelBaseUrl:  baseURL,
			ChannelSetting:  ch.GetSetting(),
			HeadersOverride: ch.GetHeaderOverride(),
			ApiKey:          key,
		}})
	}
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	snap := task.Snapshot()
	if keyErr != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassAuth, 0, keyErr.Error())
	}
	pollCtx, cancel := TaskPollContext(ctx)
	defer cancel()
	resp, err := adaptor.FetchTask(pollCtx, baseURL, key, task, proxy)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, 0, err.Error())
	}
	if resp == nil || resp.Body == nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, 0, "empty task poll response")
	}
	responseBody, err := ReadTaskPollBody(resp)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, resp.StatusCode, err.Error())
	}

	logger.LogDebug(ctx, "%s", common.LogText("task %s poll response http=%d bytes=%d", task.TaskID, resp.StatusCode, len(responseBody)))

	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
		return failTaskFromPoll(ctx, adaptor, task, snap.Status, "Upstream task not found")
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d task=%s http=%d", ch.Id, task.TaskID, resp.StatusCode))
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransient, resp.StatusCode, "")
	}

	taskResult := &relaycommon.TaskInfo{}
	isPluginTask := task.PrivateData.Execution != nil && task.PrivateData.Execution.TaskPlugin != nil
	// try parse as New API response format for non-plugin adaptors only; JS plugins
	// handle both vendor and new_api payloads and prepare their usage hook.
	var responseItems taskdto.TaskResponse[model.Task]
	if !isPluginTask && common.Unmarshal(responseBody, &responseItems) == nil && responseItems.IsSuccess() && responseItems.Data.Status != "" {
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
		taskResult.FinishTime = t.FinishTime
		taskResult.Reason = t.FailReason
	} else if taskResult, err = adaptor.ParseTaskResult(pollCtx, task, resp, responseBody); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(pollCtx.Err(), context.Canceled) {
			return pollCtx.Err()
		}
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassHookError, resp.StatusCode, err.Error())
	}
	return applyPolledTaskResult(ctx, pollCtx, adaptor, task, resp.StatusCode, responseBody, taskResult)
}

// ApplyPolledTaskResult persists a pre-fetched, pre-parsed upstream poll result
// onto task (with CAS status transition and terminal billing settlement/refund),
// allowing callers such as tryRealtimeFetch to reuse an already-fetched terminal
// response without issuing a duplicate upstream FetchTask round-trip.
func ApplyPolledTaskResult(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, statusCode int, responseBody []byte, taskResult *relaycommon.TaskInfo) error {
	if task == nil {
		return fmt.Errorf("empty task")
	}
	if !taskAwaitingDelivery(task) {
		return nil
	}
	pollCtx, cancel := TaskPollContext(ctx)
	defer cancel()
	return applyPolledTaskResult(ctx, pollCtx, adaptor, task, statusCode, responseBody, taskResult)
}

func applyPolledTaskResult(ctx context.Context, pollCtx context.Context, adaptor TaskPollingAdaptor, task *model.Task, statusCode int, responseBody []byte, taskResult *relaycommon.TaskInfo) error {
	if taskResult == nil {
		return fmt.Errorf("empty task poll result")
	}
	if taskResult.TaskID != "" && taskResult.TaskID != task.GetUpstreamTaskID() {
		return fmt.Errorf("task poll result identity does not match the requested task")
	}
	snap := task.Snapshot()

	parsedStatus := model.TaskStatus(taskResult.Status)
	if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, statusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}
	logger.LogDebug(ctx, "%s", common.LogText("task %s poll result status=%s", task.TaskID, parsedStatus))
	if classifyPollHTTP(statusCode) == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, statusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}
	if isNonTerminalPollStatus(parsedStatus) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if handled, err := inheritCommittedDelivery(ctx, task); handled || err != nil {
			return err
		}
	}
	task.Data = redactVideoResponseBody(responseBody)
	if len(taskResult.PluginState) > 0 {
		task.PrivateData.PluginState = taskResult.PluginState
	}
	task.PrivateData.PollFailures = 0
	task.PrivateData.TrafficOutcomeExcluded = false
	task.PrivateData.PollRetryAt, task.PrivateData.PollReviewReason = 0, ""
	now := time.Now().Unix()
	task.Status = parsedStatus
	switch parsedStatus {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
	case model.TaskStatusInProgress:
		task.Progress = taskcommon.ProgressInProgress
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.FailReason = ""
		if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = BuildTaskVideoProxyURL(task)
		} else if taskResult.Url != "" {
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.)
			task.PrivateData.ResultURL = taskResult.Url
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = BuildTaskVideoProxyURL(task)
		}
	case model.TaskStatusFailure:
		task.FailReason = taskResult.Reason
		logger.LogInfo(ctx, common.LogText("Task %s failed: %s", task.TaskID, task.PublicFailReason()))
	}
	if isNonTerminalPollStatus(parsedStatus) {
		if taskResult.Progress != "" {
			task.Progress = taskResult.Progress
		}
		if !snap.Equal(task.Snapshot()) {
			_, err := task.UpdateWithStatus(snap.Status)
			return err
		}
		return nil
	}
	task.FinishTime = taskResult.FinishTime
	delivery, err := commitPolledTerminal(task, taskResult)
	if err != nil || len(delivery) == 0 {
		return err
	}
	return settlePolledTerminal(pollCtx, adaptor, delivery)
}

// ExcludeTaskSubmitFailure classifies the original provider envelope before
// a plugin error is sanitized. Only the exclusion decision survives review.
func ExcludeTaskSubmitFailure(status int, body []byte) bool {
	code, typ := taskUpstreamError(body)
	return !taskTrafficFailure(status, code, typ)
}

// PersistPluginSubmission serializes retained submissions with polling and
// review. A replay keeps its own charge and public ID, including when the new
// response is only a queue acknowledgement or conflicts with the first result.
func PersistPluginSubmission(ctx context.Context, task *model.Task, info *relaycommon.RelayInfo, omit ...string) error {
	var peers pluginDelivery
	first := false
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := model.LockPluginDeliveryTx(tx, task); err != nil {
			return err
		}
		source, err := model.FirstPluginDeliveryTx(tx, task)
		if err != nil {
			return err
		}
		if source != nil {
			task.PrivateData.BillingReviewReason = ""
			task.Quota = info.PriceData.Quota
			if extractingPluginUsage(source) {
				// The result is durable but its measured cost is not. A
				// subsequent observation will inherit it without a new poll.
				task.Status, task.Progress, task.FinishTime, task.FailReason = model.TaskStatusSubmitted, taskcommon.ProgressSubmitted, 0, ""
				task.Data, task.PrivateData.ResultURL, task.PrivateData.CompletionBilling = nil, "", nil
			} else {
				copyPluginDelivery(task, source)
				if task.Status == model.TaskStatusFailure {
					task.Quota = 0
				}
			}
		} else {
			first = task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		}
		if task.Status == model.TaskStatusSuccess && task.PrivateData.BillingReviewReason == "" {
			if snap := info.TieredBillingSnapshot; snap != nil && task.PrivateData.CompletionBilling != nil && len(task.PrivateData.CompletionBilling.UsageFacts) > 0 {
				charge, facts, err := EvaluateTaskCompletionUsage(snap, task.PrivateData.CompletionBilling.UsageFacts)
				if err != nil {
					task.Quota = info.PriceData.Quota
					task.PrivateData.BillingReviewReason = "completion usage billing evaluation failed"
				} else {
					task.Quota = charge.ActualQuotaAfterGroup
					snap.UsageFacts, snap.EstimatedTier = facts, charge.MatchedTier
					if info.QuotaClamp == nil {
						info.QuotaClamp = charge.Clamp
					}
				}
			}
		}
		if task.PrivateData.ResultDiscarded {
			task.PrivateData.CompletionBilling = nil
		}
		if err := task.InsertTx(tx, omit...); err != nil {
			return err
		}
		if !first {
			return nil
		}
		peers, err = model.LockPluginPeersTx(tx, task)
		if err != nil {
			return err
		}
		return peers.save(tx, task)
	})
	if err != nil {
		return err
	}
	if first {
		RecordTerminalTaskTraffic(task, info.StartTime)
		for _, peer := range peers {
			finalizeTerminalTask(ctx, nil, peer, peer.PrivateData.CompletionBilling)
		}
	}
	return nil
}

// The raw response and query context cannot be reconstructed on recovery. A
// crash between delivery and the facts write must leave a reviewable charge.
const interruptedTaskUsage = model.InterruptedTaskUsage

// One delivery may settle several reservations with the same measured usage.
type pluginDelivery []*model.Task

// A late submission may have missed the publishing transaction. Check before
// sending another request and again when an in-flight poll returns progress.
func inheritCommittedDelivery(ctx context.Context, task *model.Task) (bool, error) {
	if task.GetUpstreamTaskID() == "" || task.ID == 0 {
		return false, nil
	}
	source, err := model.FirstPluginDeliveryTx(model.DB.WithContext(ctx), task)
	if err != nil || source == nil {
		return false, err
	}
	if extractingPluginUsage(source) {
		return true, nil
	}
	delivery, err := commitPolledTerminal(task, nil)
	if err != nil || len(delivery) == 0 {
		return true, err
	}
	return true, settlePolledTerminal(ctx, nil, delivery)
}

// A poll owns the delivery only after locking the persisted rows. The result
// may race a progress update, another poll, a timeout or a human decision.
// Publish every ready submission together, before any usage hook runs.
func commitPolledTerminal(task *model.Task, result *relaycommon.TaskInfo) (pluginDelivery, error) {
	var delivery pluginDelivery
	var first bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		current, peers, err := model.LockPluginPollRowsTx(tx, task)
		if err != nil {
			return err
		}
		if !taskAwaitingDelivery(current) {
			*task = *current
			return nil
		}
		source, err := model.FirstPluginDeliveryTx(tx, current)
		if err != nil {
			return err
		}
		first = source == nil
		if first && result == nil {
			return model.ErrBillingOperationConflict
		}
		if first {
			source = task
			if source.FinishTime == 0 {
				source.FinishTime = time.Now().Unix()
			}
			completion := *result
			completion.UsageExtractRetryable = false
			if source.Status == model.TaskStatusSuccess && completion.UsageExtractError == "" && completion.ExtractUsage != nil {
				completion.UsageExtractError = interruptedTaskUsage
			} else {
				completion.ExtractUsage = nil
			}
			source.PrivateData.CompletionBilling = &completion
		} else if extractingPluginUsage(source) {
			// A later submission will inherit the validated facts once published.
			*task = *current
			return nil
		}
		delivery = append(pluginDelivery{current}, peers...)
		return delivery.save(tx, source)
	})
	if err != nil || len(delivery) == 0 {
		return nil, err
	}
	*task = *delivery[0]
	delivery[0] = task
	if first {
		RecordTerminalTaskTraffic(task, time.Time{})
	}
	return delivery, nil
}

func extractingPluginUsage(source *model.Task) bool {
	result := source.PrivateData.CompletionBilling
	return source.BillingPending && result != nil && result.UsageExtractError == interruptedTaskUsage
}

func (delivery pluginDelivery) save(tx *gorm.DB, source *model.Task) error {
	for _, row := range delivery {
		if err := savePluginDeliveryTx(tx, row, source); err != nil {
			return err
		}
	}
	return nil
}

func savePluginDeliveryTx(tx *gorm.DB, row, source *model.Task) error {
	from := row.Status
	copyPluginDelivery(row, source)
	won, err := row.UpdateWithStatusTx(tx, from)
	if err == nil && !won {
		return model.ErrBillingOperationConflict
	}
	return err
}

func savePluginDeliveryForReviewTx(tx *gorm.DB, row, source *model.Task) error {
	from := row.Status
	copyPluginDelivery(row, source)
	won, err := row.UpdatePluginDeliveryUnderReviewTx(tx, from)
	if err == nil && !won {
		return model.ErrBillingOperationConflict
	}
	return err
}

// Copy delivery facts only. Each row retains its own public ID, payer, charge,
// group, price snapshot and pinned plugin. A host URL belongs to one public ID.
func copyPluginDelivery(row, source *model.Task) {
	row.Status, row.FailReason, row.Data = source.Status, source.FailReason, source.Data
	row.FinishTime, row.Progress = source.FinishTime, taskcommon.ProgressComplete
	row.PrivateData.PollFailures, row.PrivateData.PollRetryAt, row.PrivateData.PollReviewReason = 0, 0, ""
	result := source.PrivateData.CompletionBilling
	if result == nil {
		result = &hosttypes.TaskInfo{Status: string(source.Status), Reason: source.FailReason, UsageExtractError: source.PrivateData.BillingReviewReason}
	}
	if row.ID == source.ID {
		row.SubmitTime = source.SubmitTime
		if source.StartTime != 0 {
			row.StartTime = source.StartTime
		}
	}
	if len(result.PluginState) > 0 {
		row.PrivateData.PluginState = result.PluginState
	} else if row.ID != source.ID && len(source.PrivateData.PluginState) > 0 {
		row.PrivateData.PluginState = source.PrivateData.PluginState
	}
	row.PrivateData.ResultURL = source.PrivateData.ResultURL
	if row.ID != source.ID && strings.HasSuffix(source.PrivateData.ResultURL, "/v1/videos/"+source.TaskID+"/content") {
		row.PrivateData.ResultURL = BuildTaskVideoProxyURL(row)
	}
	row.PrivateData.CompletionBilling = result
	if result.ExtractUsage != nil {
		row.BillingPending = true
	} else if result.UsageExtractError != "" {
		row.PrivateData.BillingReviewReason = result.UsageExtractError
	}
}

func settlePolledTerminal(ctx context.Context, adaptor TaskPollingAdaptor, delivery pluginDelivery) error {
	result := delivery[0].PrivateData.CompletionBilling
	extract := result.ExtractUsage
	if extract != nil {
		result.ExtractUsage, result.UsageExtractError = nil, ""
		if err := extract(ctx, result); err != nil {
			result.UsageExtractError = err.Error()
		}
	}
	var firstErr error
	for _, task := range delivery {
		if extract != nil && result.UsageExtractError == "" {
			// A late hook cannot supersede recovery or an operator's decision.
			write := model.TaskWithoutBillingResolution(model.DB.Model(task)).
				Where("status = ? AND billing_pending = ?", model.TaskStatusSuccess, true).
				Update("private_data", task.PrivateData)
			if write.Error != nil || write.RowsAffected == 0 {
				if firstErr == nil {
					firstErr = write.Error
				}
				continue
			}
		}
		finalizeTerminalTask(ctx, adaptor, task, result)
	}
	return firstErr
}

// finalizeTerminalTask 终态统一收尾：先结算，失败时再兜底退款。
// 待结算恢复仍重入本函数，结算不能跳过。
func finalizeTerminalTask(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	// The terminal CAS has committed. Finish its accounting independently of
	// lease/client cancellation, while keeping completion hooks bounded.
	ctx, cancel := TaskPollContext(context.WithoutCancel(ctx))
	defer cancel()
	billingSettled := settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)
	if !billingSettled {
		if task.Status == model.TaskStatusFailure {
			RefundTaskQuota(ctx, task, task.FailReason)
		} else {
			RecalculateTaskQuota(ctx, task, task.Quota, common.NewMessage("Kept the reserved task charge"))
		}
	}
}

func redactVideoResponseBody(body []byte) []byte {
	var m map[string]any
	if err := common.Unmarshal(body, &m); err != nil {
		return body
	}
	resp, _ := m["response"].(map[string]any)
	if resp != nil {
		delete(resp, "bytesBase64Encoded")
		if v, ok := resp["video"].(string); ok {
			resp["video"] = truncateBase64(v)
		}
		if vs, ok := resp["videos"].([]any); ok {
			for i := range vs {
				if vm, ok := vs[i].(map[string]any); ok {
					delete(vm, "bytesBase64Encoded")
				}
			}
		}
	}
	if steps, ok := m["steps"].([]any); ok {
		for _, step := range steps {
			sm, _ := step.(map[string]any)
			parts, _ := sm["content"].([]any)
			for _, part := range parts {
				if pm, ok := part.(map[string]any); ok && pm["type"] == "video" {
					delete(pm, "data")
				}
			}
		}
	}
	b, err := common.Marshal(m)
	if err != nil {
		return body
	}
	return b
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

// settleTaskBillingOnComplete 任务完成时的统一计费调整。
// 返回 true 表示用量结算路径已接管最终计费；失败任务仅在返回 false 时补做全额退款。
// 优先级：1. tiered snapshot → 2. adaptor 调整 → 3. token 重算。
//
// 表达式求值失败会保留预扣额度，因此也视为已接管，避免错误全退。
func settleTaskBillingOnComplete(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) bool {
	// R3-031: Failed tasks must never be re-charged by any completion path;
	// return false so the caller issues a full refund.
	if task.Status == model.TaskStatusFailure {
		return false
	}
	if reviewReason := taskUsageBillingReviewReason(task, taskResult); reviewReason != "" {
		logger.LogWarn(ctx, common.LogText("task %s completion usage extraction failed, keeping the pre-consumed quota for manual review: %s", task.TaskID, reviewReason))
		flagTaskBillingManualReview(ctx, task, reviewReason)
		return true
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredSnapshot != nil {
		result, usageFacts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, taskResult.UsageFacts)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, err))
			flagTaskBillingManualReview(ctx, task, "completion usage billing evaluation failed")
			return true
		}
		if result.Clamp != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement quota was clamped: %+v", task.TaskID, result.Clamp))
		}
		bc.TieredSnapshot.UsageFacts = usageFacts
		bc.TieredSnapshot.EstimatedTier = result.MatchedTier
		RecalculateTaskQuota(ctx, task, result.ActualQuotaAfterGroup, common.NewMessage("Settled by the task usage expression"), result.Clamp)
		return true
	}
	// 按次计费的成功任务保持预扣；失败任务由调用方全额退款。
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		logger.LogInfo(ctx, common.LogText("task %s is billed per request, skipping difference settlement", task.TaskID))
		return false
	}
	// 优先让 adaptor 决定最终额度。
	if adaptor != nil {
		if actualQuota := adaptor.AdjustBillingOnComplete(ctx, task, taskResult); actualQuota > 0 {
			RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("Adjusted by the channel adaptor"))
			return true
		}
	}
	// 回退到 token 重算。
	tokens := taskResult.TotalTokens
	if tokens == 0 && taskResult.CompletionTokens > 0 {
		tokens = taskResult.CompletionTokens
	}
	if tokens > 0 {
		return RecalculateTaskQuotaByTokens(ctx, task, tokens)
	}
	return false
}

func taskUsageBillingReviewReason(task *model.Task, taskResult *relaycommon.TaskInfo) string {
	if taskResult != nil {
		if reason := strings.TrimSpace(taskResult.UsageExtractError); reason != "" {
			return reason
		}
	}
	if task != nil {
		if reason := strings.TrimSpace(task.PrivateData.BillingReviewReason); reason != "" {
			return reason
		}
	}
	return ""
}

func classifyPollHTTP(statusCode int) string {
	switch {
	case statusCode >= 200 && statusCode < 300:
		return pollClassOK
	case statusCode == http.StatusNotFound || statusCode == http.StatusGone:
		return pollClassNotFound
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return pollClassAuth
	case statusCode == http.StatusTooManyRequests || statusCode >= 500:
		return pollClassTransient
	case statusCode >= 400 && statusCode < 500:
		return pollClassOtherClient
	default:
		return pollClassTransient
	}
}

func knownPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress, model.TaskStatusSuccess, model.TaskStatusFailure:
		return true
	default:
		return false
	}
}

func isNonTerminalPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress:
		return true
	default:
		return false
	}
}

// unrecognizedPollDetail pairs the plugin's reason with a bounded copy of the
// upstream body so the WARN line is enough to diagnose a parser gap.
func unrecognizedPollDetail(reason string, body []byte) string {
	const maxBodyChars = 512
	redacted := string(redactVideoResponseBody(body))
	if len(redacted) > maxBodyChars {
		redacted = redacted[:maxBodyChars] + "…"
	}
	if strings.TrimSpace(reason) == "" {
		return "body=" + redacted
	}
	return reason + "; body=" + redacted
}

func recordPollFailure(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, class string, statusCode int, detail string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if handled, err := inheritCommittedDelivery(ctx, task); handled || err != nil {
		return err
	}
	task.PrivateData.PollFailures++
	// TASK_POLL_MAX_FAILURES <= 0 disables the consecutive-failure cutoff, matching
	// TASK_TIMEOUT_MINUTES semantics; the 72h sweep (TASK_TIMEOUT_MINUTES default
	// 4320) remains the only backstop.
	giveUp := constant.TaskPollMaxFailures > 0 && task.PrivateData.PollFailures >= constant.TaskPollMaxFailures
	// GAP-P1-18 / A.6.8: Upstream auth (401/403), transient (5xx/429), and
	// transport poll errors NEVER prove the already-submitted task failed;
	// never auto-fail and refund on these classes. Keep the task non-terminal,
	// back off its polling and record the reason for operators. The task stays
	// in the poll set, so an upstream recovery still completes it, and the 72h
	// timeout sweep remains the terminal backstop.
	if class == pollClassHookError {
		task.PrivateData.TrafficOutcomeExcluded = true
	}
	nonRefundablePollClass := class == pollClassAuth || class == pollClassTransient || class == pollClassTransport || class == pollClassHookError
	if giveUp || class == pollClassUnrecognized || class == pollClassHookError {
		// The redacted body is intentionally not persisted to Task.Data on these
		// paths, and the fail reason of a task that is given up is a fixed
		// sentence, so the WARN line is the only operator-visible copy of the
		// class, the status and what the plugin could not interpret.
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, class, task.PrivateData.PollFailures, statusCode, detail))
	}
	if giveUp {
		if nonRefundablePollClass {
			// Double the delay for each failure past the limit: 1 minute up to 1 hour.
			extra := min(task.PrivateData.PollFailures-constant.TaskPollMaxFailures, 6)
			task.PrivateData.PollRetryAt = time.Now().Add(min(time.Minute<<extra, time.Hour)).Unix()
			task.PrivateData.PollReviewReason = fmt.Sprintf("task poll %s reached max failures (%d, http=%d); requires manual verification", class, task.PrivateData.PollFailures, statusCode)
			if _, err := task.UpdateWithStatus(fromStatus); err != nil {
				return err
			}
			return nil
		}
		return failTaskFromPoll(ctx, adaptor, task, fromStatus, "Failed to query the upstream task status")
	}
	if _, err := task.UpdateWithStatus(fromStatus); err != nil {
		return err
	}
	return nil
}

func recordPollFailureForTasks(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, class string, statusCode int, detail string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if err := recordPollFailure(ctx, adaptor, task, task.Status, class, statusCode, detail); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func failTaskFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, reason string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fromStatus == model.TaskStatusSuccess || fromStatus == model.TaskStatusFailure {
		return nil
	}
	task.PrivateData.TrafficOutcomeExcluded = false
	task.Status, task.FailReason = model.TaskStatusFailure, reason
	delivery, err := commitPolledTerminal(task, relaycommon.FailTaskInfo(reason))
	if err != nil || len(delivery) == 0 {
		return err
	}
	return settlePolledTerminal(ctx, adaptor, delivery)
}

func failTasksFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, reason string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if err := failTaskFromPoll(ctx, adaptor, task, task.Status, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
