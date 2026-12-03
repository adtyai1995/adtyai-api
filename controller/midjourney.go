package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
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

	tasks := model.GetAllUnFinishTasks()
	if len(tasks) == 0 {
		return summary
	}
	summary.UnfinishedTasks = len(tasks)

	logger.LogInfo(ctx, common.LogText("unfinished tasks found: %v", len(tasks)))
	taskChannelM := make(map[int][]string)
	taskM := make(map[string]*model.Midjourney)
	nullTasks := make([]*model.Midjourney, 0)
	for _, task := range tasks {
		if task.MjId == "" {
			// 统计失败的未完成任务
			nullTasks = append(nullTasks, task)
			continue
		}
		taskM[task.MjId] = task
		taskChannelM[task.ChannelId] = append(taskChannelM[task.ChannelId], task.MjId)
	}
	if len(nullTasks) > 0 {
		summary.NullTasksFailed = len(nullTasks)
		service.FailMidjourneyTasksWithoutChannel(ctx, nullTasks, "mj_id is empty")
		logger.LogInfo(ctx, common.LogText("Fix null mj_id task success: %d", len(nullTasks)))
	}
	if len(taskChannelM) == 0 {
		return summary
	}

	totalChannels := len(taskChannelM)
	processedChannels := 0
	for channelId, taskIds := range taskChannelM {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedChannels, totalChannels)
		}
		processedChannels++
		summary.ChannelsScanned++
		logger.LogInfo(ctx, common.LogText("channel #%d has %d unfinished tasks", channelId, len(taskIds)))
		if len(taskIds) == 0 {
			continue
		}
		midjourneyChannel, missingInDB, err := service.ResolvePollingChannel(channelId)
		if err != nil {
			logger.LogError(ctx, common.LogText("ResolvePollingChannel: %v", err))
			if missingInDB {
				missing := make([]*model.Midjourney, 0, len(taskIds))
				for _, mjID := range taskIds {
					if task, ok := taskM[mjID]; ok {
						missing = append(missing, task)
					}
				}
				service.FailMidjourneyTasksWithoutChannel(ctx, missing, "Failed to get the channel information. Please contact the administrator")
			}
			continue
		}
		baseURL := strings.TrimRight(strings.TrimSpace(midjourneyChannel.GetBaseURL()), "/")
		if baseURL == "" {
			logger.LogError(ctx, common.LogText("channel #%d has empty base_url, skipping Midjourney poll", channelId))
			continue
		}
		requestUrl := fmt.Sprintf("%s/mj/task/list-by-condition", baseURL)

		keyOrder := make([]string, 0, 1)
		idsByKey := make(map[string][]string, 1)
		for _, mjID := range taskIds {
			taskKey := ""
			if task := taskM[mjID]; task != nil {
				taskKey = task.ChannelKey
			}
			pollKey, keyErr := service.ResolveTaskChannelPollKey(midjourneyChannel, taskKey)
			if keyErr != nil {
				logger.LogError(ctx, common.LogText("Midjourney poll key resolution failed for channel #%d task %s: %v", channelId, mjID, keyErr))
				continue
			}
			if _, exists := idsByKey[pollKey]; !exists {
				keyOrder = append(keyOrder, pollKey)
			}
			idsByKey[pollKey] = append(idsByKey[pollKey], mjID)
		}

		for _, pollKey := range keyOrder {
			if ctx != nil && ctx.Err() != nil {
				break
			}
			pollMidjourneyTaskBucket(ctx, midjourneyChannel, requestUrl, pollKey, idsByKey[pollKey], taskM)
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
	taskIds []string,
	taskM map[string]*model.Midjourney,
) {
	if len(taskIds) == 0 {
		return
	}
	body, err := common.Marshal(map[string]any{
		"ids": taskIds,
	})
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

	for _, responseItem := range responseItems {
		task := taskM[responseItem.MjId]
		if task == nil {
			logger.LogWarn(ctx, common.LogText("Midjourney task response ignored: unknown mj_id=%s", responseItem.MjId))
			continue
		}

		useTime := (time.Now().UnixNano() / int64(time.Millisecond)) - task.SubmitTime
		// 如果时间超过一小时，且响应结果仍未完成，则认为任务失败（R10-016）
		if task.SubmitTime > 0 && useTime > 3600000 && responseItem.Progress != "100%" && responseItem.Status != "SUCCESS" {
			responseItem.FailReason = "Upstream task timed out (over 1 hour)"
			responseItem.Status = "FAILURE"
		}
		if !checkMjTaskNeedUpdate(task, responseItem) {
			continue
		}
		preStatus := task.Status
		task.Code = 1
		task.Progress = responseItem.Progress
		task.PromptEn = responseItem.PromptEn
		task.State = responseItem.State
		if responseItem.SubmitTime > 0 {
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

		shouldReturnQuota := false
		if task.Status == "SUCCESS" {
			task.Progress = "100%"
		} else if task.Status == "FAILURE" || (task.Progress != "100%" && responseItem.FailReason != "") {
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.MjId, task.FailReason))
			task.Status = "FAILURE"
			task.Progress = "100%"
			if task.Quota != 0 {
				shouldReturnQuota = true
			}
		}
		won, err := task.UpdateWithStatus(preStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("UpdateMidjourneyTask task error: %s", err.Error()))
		} else if won && shouldReturnQuota {
			service.RefundMidjourneyQuota(ctx, task, "Composition failed")
		}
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
		if task.SubmitTime <= 0 || nowMs-task.SubmitTime < timeoutMs {
			continue
		}
		preStatus := task.Status
		task.Status = "FAILURE"
		task.Progress = "100%"
		task.FinishTime = nowMs
		task.FailReason = timeoutReason
		won, err := task.UpdateWithStatus(preStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutMidjourneyTasks CAS update error for task %s: %v", task.MjId, err))
			continue
		}
		if won && task.Quota != 0 {
			service.RefundMidjourneyQuota(ctx, task, timeoutReason)
		}
	}
}

func checkMjTaskNeedUpdate(oldTask *model.Midjourney, newTask dto.MidjourneyDto) bool {
	if oldTask.Code != 1 {
		return true
	}
	if oldTask.Progress != newTask.Progress {
		return true
	}
	if oldTask.PromptEn != newTask.PromptEn {
		return true
	}
	if oldTask.State != newTask.State {
		return true
	}
	if oldTask.SubmitTime != newTask.SubmitTime {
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
	if oldTask.Progress != "100%" && newTask.FailReason != "" {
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
	if task == nil {
		return ""
	}
	path, err := service.MidjourneyImagePath(task.MjId, time.Now())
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
