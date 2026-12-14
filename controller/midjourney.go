package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
)

// midjourneyPollSummary is the result recorded on a midjourney_poll system task
// row, summarizing one polling pass.
type midjourneyPollSummary struct {
	UnfinishedTasks int `json:"unfinished_tasks"`
	ChannelsScanned int `json:"channels_scanned"`
	NullTasksFailed int `json:"null_tasks_failed"`
}

// runMidjourneyTaskUpdateOnce performs one Midjourney polling pass synchronously.
// It honors ctx cancellation (the system-task runner cancels it when the lease
// is lost) and, when report is non-nil, reports progress as (processedChannels,
// totalChannels) so the system task surfaces a percentage.
func runMidjourneyTaskUpdateOnce(ctx context.Context, report func(processed, total int)) midjourneyPollSummary {
	summary := midjourneyPollSummary{}
	if ctx == nil {
		ctx = context.Background()
	}

	tasks, err := model.NextUnfinishedMidjourneyPollPage(ctx, 1000)
	if err != nil {
		logger.LogError(ctx, common.LogText("Failed to read Midjourney polling page: %v", err))
		return summary
	}
	if len(tasks) == 0 {
		return summary
	}
	summary.UnfinishedTasks = len(tasks)

	logger.LogInfo(ctx, common.LogText("unfinished tasks found: %v", len(tasks)))
	tasksByChannel := make(map[int][]*model.Midjourney)
	nullTasks := make([]*model.Midjourney, 0)
	for _, task := range tasks {
		// Older releases persisted uncharged refusals even when the provider
		// returned an ID. They cannot receive another job's poll result.
		if task.Code != 0 && !model.AcceptedMidjourneyCode(task.Code) {
			next := *task
			next.Status, next.Progress, next.FinishTime = model.TaskStatusFailure, "100%", time.Now().UnixMilli()
			if err := service.ApplyMidjourneyUpdate(ctx, task, next, task.FailReason); err != nil {
				logger.LogError(ctx, common.LogText("UpdateMidjourneyTask task error: %s", err.Error()))
			}
			continue
		}
		if task.MjId == "" {
			// 统计失败的未完成任务
			nullTasks = append(nullTasks, task)
			continue
		}
		tasksByChannel[task.ChannelId] = append(tasksByChannel[task.ChannelId], task)
	}
	if len(nullTasks) > 0 {
		summary.NullTasksFailed = len(nullTasks)
		service.FailMidjourneyTasksWithoutChannel(ctx, nullTasks, "mj_id is empty")
		logger.LogInfo(ctx, common.LogText("Fix null mj_id task success: %d", len(nullTasks)))
	}
	if len(tasksByChannel) == 0 {
		return summary
	}

	totalChannels := len(tasksByChannel)
	processedChannels := 0
	for channelId, channelTasks := range tasksByChannel {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedChannels, totalChannels)
		}
		processedChannels++
		summary.ChannelsScanned++
		logger.LogInfo(ctx, common.LogText("channel #%d has %d unfinished tasks", channelId, len(channelTasks)))
		midjourneyChannel, missingInDB, err := service.ResolvePollingChannel(channelId)
		if err != nil {
			logger.LogError(ctx, common.LogText("ResolvePollingChannel: %v", err))
			if missingInDB {
				service.FailMidjourneyTasksWithoutChannel(ctx, channelTasks, "Failed to get the channel information. Please contact the administrator")
			}
			continue
		}
		baseURL := strings.TrimRight(strings.TrimSpace(midjourneyChannel.GetBaseURL()), "/")
		if baseURL == "" {
			logger.LogError(ctx, common.LogText("channel #%d has empty base_url, skipping Midjourney poll", channelId))
			continue
		}
		requestUrl := fmt.Sprintf("%s/mj/task/list-by-condition", baseURL)

		// Resolve the submission key before grouping by upstream ID. The same
		// channel can have multiple accounts with overlapping ID spaces.
		keyOrder := make([]string, 0, 1)
		rowsByKey := make(map[string][]string)
		rows := make(map[string]*model.Midjourney, len(channelTasks))
		for _, task := range channelTasks {
			pollKey, keyErr := service.ResolveTaskChannelPollKey(midjourneyChannel, task.ChannelKey)
			if keyErr != nil {
				logger.LogError(ctx, common.LogText("Midjourney poll key resolution failed for channel #%d task %s: %v", channelId, task.MjId, keyErr))
				continue
			}
			if _, exists := rowsByKey[pollKey]; !exists {
				keyOrder = append(keyOrder, pollKey)
			}
			rowID := strconv.Itoa(task.Id)
			rows[rowID] = task
			rowsByKey[pollKey] = append(rowsByKey[pollKey], rowID)
		}

		for _, pollKey := range keyOrder {
			if ctx != nil && ctx.Err() != nil {
				break
			}
			pollMidjourneyTaskBucket(ctx, midjourneyChannel, requestUrl, pollKey, rowsByKey[pollKey], rows)
		}
	}
	sweepTimedOutMidjourneyTasks(ctx, tasks)
	if report != nil && (ctx == nil || ctx.Err() == nil) {
		report(totalChannels, totalChannels)
	}
	return summary
}

func pollMidjourneyTaskBucket(
	ctx context.Context,
	midjourneyChannel *model.Channel,
	requestUrl, pollKey string,
	rowIDs []string,
	rows map[string]*model.Midjourney,
) {
	requested := make(map[string][]*model.Midjourney, len(rowIDs))
	ids := make([]string, 0, len(rowIDs))
	for _, rowID := range rowIDs {
		task := rows[rowID]
		if task == nil || task.ChannelId != midjourneyChannel.Id {
			continue
		}
		if _, exists := requested[task.MjId]; !exists {
			ids = append(ids, task.MjId)
		}
		requested[task.MjId] = append(requested[task.MjId], task)
	}
	if len(ids) == 0 {
		return
	}
	body, err := common.Marshal(map[string]any{"ids": ids})
	if err != nil {
		logger.LogError(ctx, common.LogText("Get Task marshal body error: %v", err))
		return
	}
	timeout := time.Second * 15
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, "POST", requestUrl, bytes.NewBuffer(body))
	if err != nil {
		logger.LogError(ctx, common.LogText("Get Task error: %v", service.SanitizeOutboundError(err)))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if pollKey != "" {
		req.Header.Set("mj-api-secret", strings.TrimPrefix(pollKey, "Bearer "))
	}
	if headersOverride := midjourneyChannel.GetHeaderOverride(); len(headersOverride) > 0 {
		overrideInfo := &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ApiKey:          pollKey,
				HeadersOverride: headersOverride,
			},
		}
		if err := relaycommon.ApplyHeaderOverride(overrideInfo, nil, req); err != nil {
			logger.LogError(ctx, common.LogText("Get Task header override error: %v", service.SanitizeOutboundError(err)))
			return
		}
	}
	chSettings := midjourneyChannel.GetSetting()
	httpClient, clientErr := service.GetHttpClientWithProxySettings(chSettings.Proxy, chSettings)
	if clientErr != nil {
		logger.LogError(ctx, common.LogText("Get Task http client error: %v", service.SanitizeOutboundError(clientErr)))
		return
	}
	noRedirectClient := *httpClient
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		logger.LogError(ctx, common.LogText("Get Task Do req error: %v", service.SanitizeOutboundError(err)))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logger.LogError(ctx, common.LogText("Get Task status code: %d", resp.StatusCode))
		return
	}
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		logger.LogError(ctx, common.LogText("Get Mjp Task parse body error: %v", err))
		return
	}
	var responseItems []dto.MidjourneyDto
	err = common.Unmarshal(responseBody, &responseItems)
	if err != nil {
		preview := string(responseBody)
		if len(preview) > 512 {
			preview = preview[:512] + "..."
		}
		logger.LogError(ctx, common.LogText("Get Mjp Task parse body error2: %v, body: %s", err, preview))
		return
	}

	if len(responseItems) == 0 {
		return
	}
	identities, err := model.MidjourneyPollIdentities(midjourneyChannel.Id, pollKey, ids)
	if err != nil {
		logger.LogError(ctx, common.LogText("Failed to read Midjourney polling page: %v", err))
		return
	}
	for _, responseItem := range responseItems {
		matches := requested[responseItem.MjId]
		if len(matches) == 0 {
			logger.LogWarn(ctx, common.LogText("Midjourney task response ignored: unknown mj_id=%s", responseItem.MjId))
			continue
		}
		for _, task := range matches {
			if task.MatchesPoll(identities, responseItem.Action) {
				applyMidjourneyPollResult(ctx, task, responseItem)
			}
		}
	}
}

func applyMidjourneyPollResult(ctx context.Context, current *model.Midjourney, responseItem dto.MidjourneyDto) {
	// 慢速队列（relax）的任务可能超过一小时才出图：任务只由上游结果或 72 小时清扫
	// （sweepTimedOutMidjourneyTasks）终结，轮询本身不按时长判失败（规则 02 §6）。
	if current.Status == model.TaskStatusSuccess || current.Status == model.TaskStatusFailure || !checkMjTaskNeedUpdate(current, responseItem) {
		return
	}
	// Keep the submission code and local acceptance time through every poll.
	task := *current
	task.Progress = responseItem.Progress
	task.PromptEn = responseItem.PromptEn
	task.State = responseItem.State
	if task.SubmitTime == 0 && responseItem.SubmitTime > 0 {
		task.SubmitTime = responseItem.SubmitTime
	}
	task.StartTime = responseItem.StartTime
	task.FinishTime = responseItem.FinishTime
	task.ImageUrl = responseItem.ImageUrl
	task.Status = responseItem.Status
	task.FailReason = responseItem.FailReason
	if responseItem.Properties != nil {
		propertiesStr, _ := common.Marshal(responseItem.Properties)
		task.Properties = string(propertiesStr)
	}
	if responseItem.Buttons != nil {
		buttonStr, _ := common.Marshal(responseItem.Buttons)
		task.Buttons = string(buttonStr)
	}
	// 映射 VideoUrl
	task.VideoUrl = responseItem.VideoUrl

	// 映射 VideoUrls - 将数组序列化为 JSON 字符串
	if responseItem.VideoUrls != nil && len(responseItem.VideoUrls) > 0 {
		videoUrlsStr, err := common.Marshal(responseItem.VideoUrls)
		if err != nil {
			logger.LogError(ctx, common.LogText("failed to serialize VideoUrls: %v", err))
			task.VideoUrls = "[]" // 失败时设置为空数组
		} else {
			task.VideoUrls = string(videoUrlsStr)
		}
	} else {
		task.VideoUrls = "" // 空值时清空字段
	}

	// A progress note or 100% alone is not terminal. Keep polling until
	// the upstream confirms success or failure, or the task times out.
	switch task.Status {
	case model.TaskStatusSuccess, model.TaskStatusFailure:
		if task.Status == model.TaskStatusSuccess && !task.HasDelivery() {
			return
		}
		if task.FinishTime <= 0 {
			task.FinishTime = time.Now().UnixMilli()
		}
		task.Progress = "100%"
		if task.Status == model.TaskStatusFailure {
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.MjId, task.FailReason))
		}
	default:
		if task.Progress == "100%" {
			task.Progress = current.Progress
		}
	}
	if err := service.ApplyMidjourneyUpdate(ctx, current, task, "Composition failed"); err != nil {
		logger.LogError(ctx, common.LogText("UpdateMidjourneyTask task error: %s", err.Error()))
	}
}

// sweepTimedOutMidjourneyTasks CAS-fails unfinished Midjourney LRO tasks whose
// SubmitTime has exceeded constant.TaskTimeoutMinutes (default 72h), covering
// tasks evicted by upstream or stranded on failing/misconfigured channels.
func sweepTimedOutMidjourneyTasks(ctx context.Context, tasks []*model.Midjourney) {
	if (ctx != nil && ctx.Err() != nil) || constant.TaskTimeoutMinutes <= 0 || len(tasks) == 0 {
		return
	}
	timeoutMs := int64(constant.TaskTimeoutMinutes) * 60 * 1000
	nowMs := time.Now().UnixMilli()
	const timeoutReason = "Task timed out"
	for _, task := range tasks {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		if task == nil || task.MjId == "" || task.Status == "SUCCESS" || task.Status == "FAILURE" || task.Progress == "100%" {
			continue
		}
		if task.BillingChargePending || task.SubmitTime <= 0 || nowMs-task.SubmitTime < timeoutMs {
			continue
		}
		next := *task
		next.Status, next.Progress = model.TaskStatusFailure, "100%"
		next.FinishTime, next.FailReason = nowMs, timeoutReason
		next.LocalTimeout = true
		if err := service.ApplyMidjourneyUpdate(ctx, task, next, timeoutReason); err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutMidjourneyTasks CAS update error for task %s: %v", task.MjId, err))
		}
	}
}

func checkMjTaskNeedUpdate(oldTask *model.Midjourney, newTask dto.MidjourneyDto) bool {
	if oldTask.Progress != newTask.Progress {
		return true
	}
	if oldTask.PromptEn != newTask.PromptEn {
		return true
	}
	if oldTask.State != newTask.State {
		return true
	}
	if oldTask.SubmitTime == 0 && newTask.SubmitTime > 0 {
		return true
	}
	if oldTask.StartTime != newTask.StartTime {
		return true
	}
	if oldTask.FinishTime != newTask.FinishTime {
		return true
	}
	if oldTask.ImageUrl != newTask.ImageUrl {
		return true
	}
	if oldTask.Status != newTask.Status {
		return true
	}
	if oldTask.FailReason != newTask.FailReason {
		return true
	}
	// 检查 VideoUrl 是否需要更新
	if oldTask.VideoUrl != newTask.VideoUrl {
		return true
	}
	// 检查 VideoUrls 是否需要更新
	if newTask.VideoUrls != nil && len(newTask.VideoUrls) > 0 {
		newVideoUrlsStr, _ := common.Marshal(newTask.VideoUrls)
		if oldTask.VideoUrls != string(newVideoUrlsStr) {
			return true
		}
	} else if oldTask.VideoUrls != "" {
		// 如果新数据没有 VideoUrls 但旧数据有，需要更新（清空）
		return true
	}

	return false
}

func signedMidjourneyImageURL(c *gin.Context, task *model.Midjourney) string {
	if task == nil || strings.TrimSpace(task.ImageUrl) == "" {
		return ""
	}
	path, err := service.MidjourneyImagePath(task.Id, task.MjId, time.Now())
	if err != nil {
		return ""
	}
	apiBase := service.AdtySiteAPIBaseURLForUser(task.UserId, service.AdtySiteForRequest(c))
	if apiBase == "" {
		return ""
	}
	return apiBase + path
}

func GetAllMidjourney(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	// 解析其他查询参数
	queryParams := model.TaskQueryParams{
		ChannelID:      c.Query("channel_id"),
		MjID:           c.Query("mj_id"),
		StartTimestamp: c.Query("start_timestamp"),
		EndTimestamp:   c.Query("end_timestamp"),
	}

	items := model.GetAllTasks(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.CountAllTasks(queryParams)

	if setting.GetMjForwardUrlEnabled() {
		for i, midjourney := range items {
			midjourney.ImageUrl = signedMidjourneyImageURL(c, midjourney)
			items[i] = midjourney
		}
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

func GetUserMidjourney(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	userId := c.GetInt("id")

	queryParams := model.TaskQueryParams{
		MjID:           c.Query("mj_id"),
		StartTimestamp: c.Query("start_timestamp"),
		EndTimestamp:   c.Query("end_timestamp"),
	}

	items := model.GetAllUserTask(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.CountAllUserTask(userId, queryParams)

	if setting.GetMjForwardUrlEnabled() {
		for i, midjourney := range items {
			midjourney.ImageUrl = signedMidjourneyImageURL(c, midjourney)
			items[i] = midjourney
		}
	}
	for i := range items {
		items[i].ChannelId = 0 // 二开：渠道不给客户（任务 7.1）
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}
