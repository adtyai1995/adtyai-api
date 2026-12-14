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

	"github.com/samber/lo"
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

// taskUsageExtractMaxRetries bounds how many polling passes a transient
// extractUsageOnComplete failure may retry while upstream is already SUCCESS
// before finalizing as SUCCESS with the reserved quota held for manual review.
const taskUsageExtractMaxRetries = 3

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
			finishTime *= 1000
		}
		accepted := task.CreatedAt
		if accepted <= 0 {
			accepted = submitTime
		}
		if accepted <= 0 || accepted >= cutoff {
			return nil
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
		won = true
		return nil
	})
	if err != nil || !won {
		return false, err
	}
	model.FlushAdtyPostCommitTierRefresh(collector)
	model.RefreshBillingSettlement(settled)
	if settled != nil {
		projectBillingEarnings(settled.OperationKey)
	}
	if refundQuota > 0 {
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
		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FailReason = reason
		task.FinishTime = time.Now().Unix()
		won, err := task.UpdateWithStatus(oldStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("fail task without channel %s: %s", task.TaskID, err.Error()))
			continue
		}
		if !won {
			continue
		}
		if task.Quota != 0 {
			RefundTaskQuota(ctx, task, reason)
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
	if GetTaskAdaptorFunc == nil {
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
	adaptor := GetTaskAdaptorFunc(platform)
	defaultBatchAdaptor, defaultIsBatch := adaptor.(BatchTaskPollingAdaptor)
	defaultIsBatch = defaultIsBatch && defaultBatchAdaptor.FetchMode() == "batch"

	batchTaskChannelM := make(map[int][]string)
	singleTaskChannelM := make(map[int][]string)
	for channelID, taskIds := range taskChannelM {
		for _, id := range taskIds {
			isBatch := defaultIsBatch
			if task := taskM[id]; task.TaskPluginSnapshot() != nil {
				pinned := ResolveTaskPollingAdaptor(task, task.Platform)
				if pinned == nil {
					logger.LogWarn(ctx, common.LogText("task %s is waiting for its pinned plugin version", task.TaskID))
					continue
				}
				batch, ok := pinned.(BatchTaskPollingAdaptor)
				isBatch = ok && batch.FetchMode() == "batch"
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
	channelTasks := make(map[string]*model.Task, len(taskIds))
	for _, upstreamID := range taskIds {
		if task := taskM[upstreamID]; task != nil {
			if task.ChannelId != channelId {
				return fmt.Errorf("task does not belong to polling channel %d", channelId)
			}
			if task.BillingInitialPending || task.BillingPending || strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" ||
				task.PrivateData.PollRetryAt > time.Now().Unix() {
				continue
			}
			id := task.GetUpstreamTaskID()
			if _, exists := channelTasks[id]; id == "" || exists {
				return fmt.Errorf("ambiguous upstream task id in polling channel %d", channelId)
			}
			channelTasks[id] = task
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
	keyOrder := make([]string, 0, 1)
	tasksByKey := make(map[string][]*model.Task, 1)
	for _, task := range tasks {
		pollKey, keyErr := ResolveTaskChannelPollKey(ch, task.PrivateData.Key)
		if keyErr != nil {
			if err := recordPollFailure(ctx, adaptor, task, task.Status, pollClassAuth, 0, keyErr.Error()); err != nil {
				logger.LogError(ctx, common.LogText("Failed to record key resolution error for task %s: %s", task.TaskID, err.Error()))
			}
			continue
		}
		if _, exists := tasksByKey[pollKey]; !exists {
			keyOrder = append(keyOrder, pollKey)
		}
		tasksByKey[pollKey] = append(tasksByKey[pollKey], task)
	}
	var firstErr error
	for _, pollKey := range keyOrder {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		bucketTasks := tasksByKey[pollKey]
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
		if err := pollBatchTaskBucket(ctx, adaptor, channelId, baseURL, pollKey, proxy, bucketTasks, channelTasks); err != nil {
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
	channelTasks map[string]*model.Task,
) error {
	pollCtx, cancel := TaskPollContext(ctx)
	defer cancel()
	resp, err := adaptor.FetchBatchTasks(pollCtx, baseURL, pollKey, tasks, proxy)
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
	responseItems, err := adaptor.ParseBatchResult(pollCtx, tasks, resp, responseBody)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return pollCtx.Err()
	}
	if err != nil {
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassHookError, resp.StatusCode, err.Error())
	}
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return pollCtx.Err()
	}
	// Validate the complete batch before publishing any result.
	for upstreamID, item := range responseItems {
		if channelTasks[upstreamID] == nil || item == nil || (item.TaskInfo.TaskID != "" && item.TaskInfo.TaskID != upstreamID) {
			return fmt.Errorf("batch response contains an unknown or empty task result")
		}
	}
	for upstreamID, responseItem := range responseItems {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(pollCtx.Err(), context.Canceled) {
			return pollCtx.Err()
		}
		task := channelTasks[upstreamID]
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
		if parsedStatus == model.TaskStatusSuccess && strings.TrimSpace(responseItem.TaskInfo.UsageExtractError) != "" {
			deferred, deferErr := deferSuccessForUsageExtractRetry(ctx, task, snap.Status, &responseItem.TaskInfo)
			if deferErr != nil {
				common.SysLog(common.LogText("UpdateBatchTasks defer usage retry error for task %s: %s", task.TaskID, deferErr.Error()))
			}
			if deferred {
				continue
			}
			task.PrivateData.BillingReviewReason = strings.TrimSpace(responseItem.TaskInfo.UsageExtractError)
		}
		if isNonTerminalPollStatus(parsedStatus) {
			task.PrivateData.PollFailures = 0
			task.PrivateData.PollRetryAt, task.PrivateData.PollReviewReason = 0, ""
		}
		if len(responseItem.TaskInfo.PluginState) > 0 {
			task.PrivateData.PluginState = responseItem.TaskInfo.PluginState
		}
		task.Status = lo.If(parsedStatus != "", parsedStatus).Else(task.Status)
		task.FailReason = ""
		if parsedStatus == model.TaskStatusFailure {
			task.FailReason = responseItem.TaskInfo.Reason
		}
		task.SubmitTime = lo.If(responseItem.SubmitTime != 0, responseItem.SubmitTime).Else(task.SubmitTime)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		if responseItem.TaskInfo.Progress != "" {
			task.Progress = responseItem.TaskInfo.Progress
		}
		if batchPollMarksFailure(task.Status) {
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.TaskID, model.PublicTaskFailureReason(task.FailReason, task.PrivateData.Key)))
			task.Status = model.TaskStatusFailure
			task.Progress = "100%"
		}
		if responseItem.TaskInfo.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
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

		isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		terminalTransition := isDone && snap.Status != task.Status
		if terminalTransition {
			task.PrivateData.CompletionBilling = (*hosttypes.TaskInfo)(&responseItem.TaskInfo)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(pollCtx.Err(), context.Canceled) {
			return pollCtx.Err()
		}
		won, updateErr := task.UpdateWithStatus(snap.Status)
		if updateErr != nil {
			common.SysLog(common.LogText("UpdateBatchTasks task error: %s", updateErr.Error()))
			continue
		}
		if !won {
			logger.LogWarn(ctx, common.LogText("Batch task %s already transitioned by another process, skip billing", task.TaskID))
			continue
		}
		if terminalTransition {
			finalizeTerminalTask(pollCtx, adaptor, task, &responseItem.TaskInfo)
		}
	}
	return nil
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
	adaptor := GetTaskAdaptorFunc(platform)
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
	if task.BillingInitialPending || task.BillingPending || strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" ||
		task.PrivateData.PollRetryAt > time.Now().Unix() {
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
	// handle both vendor and new_api payloads in ParseTaskResult and run extractUsageOnComplete.
	var responseItems taskdto.TaskResponse[model.Task]
	if !isPluginTask && common.Unmarshal(responseBody, &responseItems) == nil && responseItems.IsSuccess() && responseItems.Data.Status != "" {
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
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
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return pollCtx.Err()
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
	if task.BillingInitialPending || task.BillingPending || strings.TrimSpace(task.PrivateData.BillingReviewReason) != "" {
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
	if parsedStatus == model.TaskStatusSuccess && strings.TrimSpace(taskResult.UsageExtractError) != "" {
		deferred, deferErr := deferSuccessForUsageExtractRetry(ctx, task, snap.Status, taskResult)
		if deferred || deferErr != nil {
			return deferErr
		}
		task.PrivateData.BillingReviewReason = strings.TrimSpace(taskResult.UsageExtractError)
	}

	task.Data = redactVideoResponseBody(responseBody)
	if len(taskResult.PluginState) > 0 {
		task.PrivateData.PluginState = taskResult.PluginState
	}
	if isNonTerminalPollStatus(parsedStatus) {
		task.PrivateData.PollFailures = 0
		task.PrivateData.PollRetryAt, task.PrivateData.PollReviewReason = 0, ""
	}

	now := time.Now().Unix()
	shouldFinalizeBilling := false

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
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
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
		shouldFinalizeBilling = true
	case model.TaskStatusFailure:
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		task.FailReason = taskResult.Reason
		logger.LogInfo(ctx, common.LogText("Task %s failed: %s", task.TaskID, task.PublicFailReason()))
		taskResult.Progress = taskcommon.ProgressComplete
		shouldFinalizeBilling = true
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return pollCtx.Err()
	}
	if isDone && snap.Status != task.Status {
		task.PrivateData.CompletionBilling = (*hosttypes.TaskInfo)(taskResult)
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, common.LogText("UpdateWithStatus failed for task %s: %s", task.TaskID, err.Error()))
			shouldFinalizeBilling = false
		} else if !won {
			logger.LogWarn(ctx, common.LogText("Task %s CAS lost or no-op update, skip billing", task.TaskID))
			shouldFinalizeBilling = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		if _, err := task.UpdateWithStatus(snap.Status); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update task %s: %s", task.TaskID, err.Error()))
		}
	} else {
		// No changes, skip update
		logger.LogDebug(ctx, "No update needed for task %s", task.TaskID)
	}

	if shouldFinalizeBilling {
		finalizeTerminalTask(pollCtx, adaptor, task, taskResult)
	}

	return nil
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
		if strings.TrimSpace(task.PrivateData.BillingReviewReason) == "" {
			task.PrivateData.BillingReviewReason = reviewReason
		}
		// R5-02: Only clear billing_pending once RecalculateTaskQuota actually
		// commits the settlement (preserving transient recovery retries on DB error).
		if !recalculateTaskQuotaResult(ctx, task, task.Quota, common.NewMessage("Kept the reserved task charge pending manual billing review")) {
			return true
		}
		common.SysError(common.LogText("task billing review: %s, task %s platform %s user %d keeps its reserved charge and is flagged for manual review",
			reviewReason, task.TaskID, task.Platform, task.UserId))
		if task.ID > 0 && model.DB != nil {
			if err := model.TaskWithoutBillingResolution(model.DB.WithContext(ctx).Model(&model.Task{})).Where("id = ?", task.ID).
				Updates(map[string]any{"private_data": task.PrivateData, "billing_pending": false}).Error; err != nil {
				common.SysError(common.LogText("task billing review: failed to persist BillingReviewReason for task %s: %s", task.TaskID, err.Error()))
			}
		}
		return true
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredSnapshot != nil {
		result, usageFacts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, taskResult.UsageFacts)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, err))
			RecalculateTaskQuota(ctx, task, task.Quota, common.NewMessage("Kept the reserved task charge after expression failure"))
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
	if actualQuota := adaptor.AdjustBillingOnComplete(ctx, task, taskResult); actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("Adjusted by the channel adaptor"))
		return true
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

// deferSuccessForUsageExtractRetry retries transient extractUsageOnComplete
// failures for a succeeded upstream task up to taskUsageExtractMaxRetries
// times without ever transitioning the task to FAILURE or refunding it.
func deferSuccessForUsageExtractRetry(ctx context.Context, task *model.Task, fromStatus model.TaskStatus, taskInfo *relaycommon.TaskInfo) (bool, error) {
	if task == nil || taskInfo == nil {
		return false, nil
	}
	reason := strings.TrimSpace(taskInfo.UsageExtractError)
	if reason == "" {
		return false, nil
	}
	if !taskInfo.UsageExtractRetryable || task.PrivateData.PollFailures >= taskUsageExtractMaxRetries {
		return false, nil
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	task.PrivateData.PollFailures++
	logger.LogWarn(ctx, common.LogText("task %s completion usage extraction failed transiently (failures=%d/%d), retrying without failing succeeded task: %s",
		task.TaskID, task.PrivateData.PollFailures, taskUsageExtractMaxRetries, reason))
	if _, err := task.UpdateWithStatus(fromStatus); err != nil {
		return true, err
	}
	return true, nil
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
	nonRefundablePollClass := class == pollClassAuth || class == pollClassTransient || class == pollClassTransport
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
	now := time.Now().Unix()
	task.Status = model.TaskStatusFailure
	task.Progress = taskcommon.ProgressComplete
	if task.FinishTime == 0 {
		task.FinishTime = now
	}
	task.FailReason = reason
	won, err := task.UpdateWithStatus(fromStatus)
	if err != nil {
		return err
	}
	if !won {
		return nil
	}
	finalizeTerminalTask(ctx, adaptor, task, relaycommon.FailTaskInfo(reason))
	return nil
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
