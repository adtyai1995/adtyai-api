package jsplugin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
)

func (a *TaskAdaptor) FetchBatchTasks(pollCtx context.Context, baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error) {
	taskContexts := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		taskCtx, err := a.queryContext(task, key, baseURL, proxy)
		if err != nil {
			return nil, err
		}
		taskContexts = append(taskContexts, taskCtx)
	}
	ctx, err := a.batchQueryContext(key, baseURL, proxy, taskContexts)
	if err != nil {
		return nil, err
	}
	descriptor, err := a.requestDescriptor(pluginruntime.WithFetcher(pollCtx, a.hookFetcher(baseURL, proxy)), "buildBatchQueryRequest", ctx, taskContexts)
	if err != nil {
		return nil, err
	}
	return a.doFetchDescriptor(pollCtx, baseURL, key, proxy, descriptor)
}

func (a *TaskAdaptor) FetchTask(pollCtx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	if task != nil && task.PrivateData.Key != "" {
		key = task.PrivateData.Key
	}
	ctx, err := a.queryContext(task, key, baseURL, proxy)
	if err != nil {
		return nil, err
	}
	descriptor, err := a.requestDescriptor(pluginruntime.WithFetcher(pollCtx, a.hookFetcher(baseURL, proxy)), "buildQueryRequest", ctx)
	if err != nil {
		return nil, err
	}
	return a.doFetchDescriptor(pollCtx, baseURL, key, proxy, descriptor)
}

func pluginOutboundClient(baseURL, proxy, requestURL string, setting appdto.ChannelSettings) (*http.Client, error) {
	effectiveProxy := strings.TrimSpace(proxy)
	if effectiveProxy == "" {
		effectiveProxy = strings.TrimSpace(setting.Proxy)
	}
	if pluginruntime.RequestUsesChannelBase(requestURL, baseURL) {
		return service.GetHttpClientWithProxySettings(effectiveProxy, setting)
	}
	if err := service.ValidateSSRFProtectedFetchURL(requestURL); err != nil {
		return nil, err
	}
	if effectiveProxy != "" {
		return service.NewSSRFProtectedProxyHTTPClient(effectiveProxy, setting)
	}
	client := service.GetSSRFProtectedHTTPClient()
	if client == nil {
		return nil, errors.New("ssrf protected client is not initialized")
	}
	return client, nil
}

// hookFetcher sends a driver hook's utils.fetch requests to the hosts its
// request descriptors may use, through the channel's proxy like poll requests.
func (a *TaskAdaptor) hookFetcher(baseURL, proxy string) pluginruntime.Fetcher {
	return func(ctx context.Context, request pluginruntime.FetchRequest) (pluginruntime.FetchResponse, error) {
		if err := pluginruntime.ValidateRequestURL(request.URL, baseURL, a.plugin.Meta.AllowedHosts); err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		if err := pluginruntime.ValidateRequestHeaders(request.Headers); err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		client, err := pluginOutboundClient(baseURL, proxy, request.URL, a.channelSetting())
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		// A redirect reaches the plugin as it is; fetching its location is a
		// new request, checked and counted again.
		noRedirects := *client
		noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		req, err := http.NewRequestWithContext(ctx, request.Method, request.URL, nil)
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		for name, value := range request.Headers {
			req.Header.Set(name, value)
		}
		started := time.Now()
		resp, err := noRedirects.Do(req)
		if err != nil {
			logger.LogDebug(ctx, "task_plugin subsystem=fetch event=failed plugin=%q hook=%q method=%q host=%q reason=transport_error elapsed_ms=%d",
				a.plugin.Meta.Key, request.Hook, request.Method, req.URL.Host, time.Since(started).Milliseconds())
			return pluginruntime.FetchResponse{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, pluginruntime.MaxFetchBodyBytes+1))
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		if int64(len(body)) > pluginruntime.MaxFetchBodyBytes {
			return pluginruntime.FetchResponse{}, fmt.Errorf("plugin fetch response exceeds %d byte limit", pluginruntime.MaxFetchBodyBytes)
		}
		headers := make(map[string]string, len(resp.Header))
		for name, values := range resp.Header {
			if len(values) > 0 {
				headers[name] = values[0]
			}
		}
		logger.LogDebug(ctx, "task_plugin subsystem=fetch event=done plugin=%q hook=%q method=%q host=%q status=%d bytes=%d elapsed_ms=%d",
			a.plugin.Meta.Key, request.Hook, request.Method, req.URL.Host, resp.StatusCode, len(body), time.Since(started).Milliseconds())
		return pluginruntime.FetchResponse{Status: resp.StatusCode, Headers: headers, Body: body}, nil
	}
}

func (a *TaskAdaptor) doFetchDescriptor(pollCtx context.Context, baseURL, key, proxy string, descriptor requestDescriptor) (*http.Response, error) {
	if err := pluginruntime.ValidateRequestURL(descriptor.URL, baseURL, a.plugin.Meta.AllowedHosts); err != nil {
		return nil, err
	}
	var requestBody io.Reader
	if descriptor.Body != nil {
		if bodyText, ok := descriptor.Body.(string); ok {
			requestBody = strings.NewReader(bodyText)
		} else if descriptor.BodyText != nil {
			requestBody = bytes.NewReader(descriptor.BodyText)
		} else {
			encoded, marshalErr := common.Marshal(descriptor.Body)
			if marshalErr != nil {
				return nil, marshalErr
			}
			requestBody = bytes.NewReader(encoded)
		}
	}
	method := strings.ToUpper(strings.TrimSpace(descriptor.Method))
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(pollCtx, method, descriptor.URL, requestBody)
	if err != nil {
		return nil, err
	}
	if err := pluginruntime.ValidateRequestHeaders(descriptor.Headers); err != nil {
		return nil, err
	}
	for name, value := range descriptor.Headers {
		req.Header.Set(name, value)
	}
	if err := channel.ApplyHeaderOverride(a.headerOverrideInfo(key), nil, req); err != nil {
		return nil, err
	}
	usesChannelBase := pluginruntime.RequestUsesChannelBase(descriptor.URL, baseURL)
	client, err := pluginOutboundClient(baseURL, proxy, descriptor.URL, a.channelSetting())
	if err != nil {
		return nil, err
	}
	// Clients are cached across channels. Keep the redirect policy and its
	// credential state local to this query, while reusing the transport.
	queryClient := *client
	credentialsStripped := false
	var redirectPolicyErr error
	queryClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(next.URL.Scheme, "https") {
			redirectPolicyErr = fmt.Errorf("task query redirect cannot downgrade HTTPS")
			return redirectPolicyErr
		}
		if usesChannelBase && !pluginruntime.RequestUsesChannelBase(next.URL.String(), baseURL) {
			redirectPolicyErr = fmt.Errorf("task query redirect cannot leave the channel origin")
			return redirectPolicyErr
		}
		// Redirects use the same credential recipients as direct plugin
		// requests: the channel base host and the plugin's allowedHosts.
		if pluginruntime.ValidateRequestURL(next.URL.String(), baseURL, a.plugin.Meta.AllowedHosts) != nil {
			credentialsStripped = true
		}
		if credentialsStripped {
			// A 307/308 can replay credentials or private task data in the
			// body even after the credential headers have been removed.
			if next.Body != nil && next.Body != http.NoBody {
				redirectPolicyErr = fmt.Errorf("task query redirect cannot replay a body to an origin without credential authorization")
				return redirectPolicyErr
			}
			// Plugin and channel headers can use arbitrary credential names.
			// Keep only representation preferences, and do this on every
			// later hop: net/http copies headers from the initial request.
			for name := range next.Header {
				switch http.CanonicalHeaderKey(name) {
				case "Accept", "Accept-Language":
				default:
					delete(next.Header, name)
				}
			}
			next.Host = ""
			next.URL.User = nil
		} else {
			// net/http may have already removed standard credentials for a
			// different domain. Restore them only along an authorized chain;
			// crossing an untrusted origin can never restore credentials later.
			for _, name := range []string{"Authorization", "Www-Authenticate", "Cookie", "Cookie2", "Proxy-Authorization", "Proxy-Authenticate"} {
				if values, ok := req.Header[name]; ok {
					next.Header[name] = slices.Clone(values)
				}
			}
		}
		if client.CheckRedirect != nil {
			if err := client.CheckRedirect(next, via); err != nil {
				if err == http.ErrUseLastResponse {
					return err
				}
				// The shared SSRF policy includes the target URL in errors.
				// Keep its diagnostic reason without exposing signed URLs.
				redirectPolicyErr = errors.New(strings.ReplaceAll(err.Error(), next.URL.String(), next.URL.Scheme+"://"+next.URL.Host))
				return redirectPolicyErr
			}
			return nil
		}
		if len(via) >= 10 {
			return fmt.Errorf("stopped after 10 redirects")
		}
		return service.ValidateSSRFProtectedFetchURL(next.URL.String())
	}
	started := time.Now()
	resp, err := queryClient.Do(req)
	if err != nil {
		logger.LogDebug(
			pollCtx,
			"task_plugin subsystem=adaptor event=query_request_failed plugin=%q method=%q reason=transport_error elapsed_ms=%d",
			a.plugin.Meta.Key,
			method,
			time.Since(started).Milliseconds(),
		)
		if redirectPolicyErr != nil {
			// net/http wraps redirect errors with the Location URL, which
			// may contain credentials. Polling logs only the policy reason.
			return nil, redirectPolicyErr
		}
		return nil, err
	}
	logger.LogDebug(
		pollCtx,
		"task_plugin subsystem=adaptor event=query_response_received plugin=%q method=%q status=%d elapsed_ms=%d",
		a.plugin.Meta.Key,
		method,
		resp.StatusCode,
		time.Since(started).Milliseconds(),
	)
	return resp, nil
}

const (
	completionUsageExtractMaxTimeout   = 10 * time.Second
	batchCompletionUsageExtractReserve = 2 * time.Second
	singleCompletionUsageExtractMargin = 1 * time.Second
	completionUsageExtractMinBudget    = 50 * time.Millisecond
)

// completionUsageExtractTimeout computes a bounded child timeout for
// extractUsageOnComplete after upstream already reported SUCCESS, reserving a
// safety margin before pollCtx expires so a slow usage hook never exhausts the
// polling context or poisons other tasks in the same batch.
func completionUsageExtractTimeout(pollCtx context.Context, reserve time.Duration, allowProportional bool) (time.Duration, bool) {
	if pollCtx == nil {
		return completionUsageExtractMaxTimeout, true
	}
	if pollCtx.Err() != nil {
		return 0, false
	}
	deadline, hasDeadline := pollCtx.Deadline()
	if !hasDeadline {
		return completionUsageExtractMaxTimeout, true
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, false
	}
	available := remaining - reserve
	if allowProportional && remaining <= 2*reserve {
		available = remaining - remaining/5
	}
	if available < completionUsageExtractMinBudget {
		return 0, false
	}
	return min(completionUsageExtractMaxTimeout, available), true
}

func (a *TaskAdaptor) ParseBatchResult(pollCtx context.Context, tasks []*model.Task, resp *http.Response, body []byte) (map[string]*service.BatchTaskResult, error) {
	expected := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		if task == nil {
			return nil, fmt.Errorf("nil task in polling batch")
		}
		id := task.GetUpstreamTaskID()
		if _, exists := expected[id]; id == "" || exists {
			return nil, fmt.Errorf("ambiguous task id in polling batch")
		}
		expected[id] = struct{}{}
	}
	started := time.Now()
	input := any(string(body))
	var decoded any
	if common.Unmarshal(body, &decoded) == nil {
		input = decoded
	}
	key, baseURL, proxy := a.queryCredentials()
	taskContexts := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		taskCtx, err := a.queryContext(task, key, baseURL, proxy)
		if err != nil {
			return nil, err
		}
		taskContexts = append(taskContexts, taskCtx)
	}
	ctx, err := a.batchQueryContext(key, baseURL, proxy, taskContexts)
	if err != nil {
		return nil, err
	}
	var parsed []struct {
		TaskID     string `json:"taskId"`
		Action     string `json:"action"`
		Status     string `json:"status"`
		Progress   string `json:"progress"`
		Reason     string `json:"reason"`
		URL        string `json:"url"`
		SubmitTime int64  `json:"submitTime"`
		StartTime  int64  `json:"startTime"`
		FinishTime int64  `json:"finishTime"`
		Data       any    `json:"data"`
		State      any    `json:"state"`
	}
	if err = a.plugin.Engine.CallInto(pluginruntime.WithFetcher(pollCtx, a.hookFetcher(baseURL, proxy)), &parsed, "parseBatchResult", ctx, input, hookHTTPResponse(resp)); err != nil {
		reason := "hook_failed"
		var invalid *pluginruntime.ResultError
		if errors.As(err, &invalid) {
			reason = "invalid_result"
		}
		logger.LogDebug(pollCtx, "task_plugin subsystem=adaptor event=parse_batch_failed plugin=%q reason=%s body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, reason, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	seen := make(map[string]struct{}, len(parsed))
	for _, item := range parsed {
		if strings.TrimSpace(item.TaskID) == "" {
			continue
		}
		if _, ok := expected[item.TaskID]; !ok {
			return nil, fmt.Errorf("unknown task id in batch response")
		}
		if _, exists := seen[item.TaskID]; exists {
			return nil, fmt.Errorf("duplicate task id in batch response")
		}
		seen[item.TaskID] = struct{}{}
	}
	results := make(map[string]*service.BatchTaskResult, len(parsed))
	hasCompletionUsage := a.hasHook(pollCtx, "extractUsageOnComplete")
	for _, item := range parsed {
		if errors.Is(pollCtx.Err(), context.Canceled) {
			return nil, pollCtx.Err()
		}
		if strings.TrimSpace(item.TaskID) == "" {
			continue
		}
		info := relaycommon.TaskInfo{TaskID: item.TaskID, Status: item.Status, Progress: item.Progress, Reason: item.Reason, Url: item.URL}
		if item.State != nil {
			pluginState, marshalErr := common.Marshal(item.State)
			if marshalErr != nil || len(pluginState) > maxTaskPluginPersistedJSONBytes {
				logger.LogWarn(pollCtx, common.LogText("task plugin %s rejected invalid or oversized poll state", a.plugin.Meta.Key))
			} else {
				info.PluginState = pluginState
			}
		}
		if hasCompletionUsage && model.TaskStatus(info.Status) == model.TaskStatusSuccess {
			usageBody := item.Data
			if usageBody == nil {
				usageBody = jsonValue(item)
			}
			itemCtx := ctx
			for _, taskCtx := range taskContexts {
				if fmt.Sprint(taskCtx["taskId"]) == item.TaskID {
					itemCtx = taskCtx
					break
				}
			}
			// Isolate per-item extractUsageOnComplete failures and timeouts so one slow/bad
			// task never poisons other tasks in the batch or turns SUCCESS into recordPollFailure.
			budget, hasBudget := completionUsageExtractTimeout(pollCtx, batchCompletionUsageExtractReserve, false)
			if !hasBudget {
				if errors.Is(pollCtx.Err(), context.Canceled) {
					return nil, pollCtx.Err()
				}
				logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete skipped due to exhausted poll budget for task %s", a.plugin.Meta.Key, item.TaskID))
				info.UsageExtractError = fmt.Sprintf("extractUsageOnComplete failed: %v", context.DeadlineExceeded)
				info.UsageExtractRetryable = true
			} else {
				usageCtx, cancelUsage := context.WithTimeout(pollCtx, budget)
				facts, hookErr := a.plugin.Engine.Call(pluginruntime.WithFetcher(usageCtx, a.hookFetcher(baseURL, proxy)), "extractUsageOnComplete", itemCtx, jsonValue(&info), usageBody)
				cancelUsage()
				if hookErr != nil {
					if errors.Is(pollCtx.Err(), context.Canceled) {
						return nil, pollCtx.Err()
					}
					logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete failed for task %s: %v", a.plugin.Meta.Key, item.TaskID, hookErr))
					info.UsageExtractError = fmt.Sprintf("extractUsageOnComplete failed: %v", hookErr)
					info.UsageExtractRetryable = true
				} else {
					upstreamModel, _ := itemCtx["upstreamModel"].(string)
					originModel, _ := itemCtx["model"].(string)
					if usageErr := a.applyCompletionUsageFacts(&info, facts, upstreamModel, originModel); usageErr != nil {
						logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete invalid usage for task %s: %v", a.plugin.Meta.Key, item.TaskID, usageErr))
						info.UsageExtractError = fmt.Sprintf("extractUsageOnComplete invalid usage: %v", usageErr)
						info.UsageExtractRetryable = false
					}
				}
			}
		}
		results[item.TaskID] = &service.BatchTaskResult{TaskInfo: info, Action: item.Action, SubmitTime: item.SubmitTime, StartTime: item.StartTime, FinishTime: item.FinishTime, Data: item.Data}
	}
	logger.LogDebug(
		pollCtx,
		"task_plugin subsystem=adaptor event=parse_batch_complete plugin=%q body_bytes=%d results=%d completion_usage_hook=%t elapsed_ms=%d",
		a.plugin.Meta.Key,
		len(body),
		len(results),
		hasCompletionUsage,
		time.Since(started).Milliseconds(),
	)
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return nil, pollCtx.Err()
	}
	return results, nil
}

func (a *TaskAdaptor) ParseTaskResult(pollCtx context.Context, task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error) {
	started := time.Now()
	input := any(string(body))
	var decoded any
	if common.Unmarshal(body, &decoded) == nil {
		input = decoded
	}
	key, baseURL, proxy := a.queryCredentials()
	if task != nil && task.PrivateData.Key != "" {
		key = task.PrivateData.Key
	}
	ctx, err := a.queryContext(task, key, baseURL, proxy)
	if err != nil {
		return nil, err
	}
	value, err := a.plugin.Engine.Call(pluginruntime.WithFetcher(pollCtx, a.hookFetcher(baseURL, proxy)), "parseTaskResult", ctx, input, hookHTTPResponse(resp))
	if err != nil {
		logger.LogDebug(pollCtx, "task_plugin subsystem=adaptor event=parse_task_failed plugin=%q reason=hook_failed body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	var parsed taskResult
	if err = convert(value, &parsed); err != nil {
		logger.LogDebug(pollCtx, "task_plugin subsystem=adaptor event=parse_task_failed plugin=%q reason=invalid_result body_bytes=%d elapsed_ms=%d", a.plugin.Meta.Key, len(body), time.Since(started).Milliseconds())
		return nil, err
	}
	result := &relaycommon.TaskInfo{
		Code:             parsed.Code,
		TaskID:           parsed.TaskID,
		Status:           parsed.Status,
		Progress:         parsed.Progress,
		Reason:           parsed.Reason,
		Url:              parsed.URL,
		RemoteUrl:        parsed.RemoteURL,
		CompletionTokens: positiveInt(parsed.CompletionTokens),
		TotalTokens:      positiveInt(parsed.TotalTokens),
	}
	if pluginState, present := encodeReturnedPluginState(value); present {
		if len(pluginState) > maxTaskPluginPersistedJSONBytes {
			logger.LogWarn(pollCtx, common.LogText("task plugin %s rejected oversized poll state (%d bytes)", a.plugin.Meta.Key, len(pluginState)))
		} else {
			result.PluginState = pluginState
		}
	}
	// The raw polling response only exists at this boundary. Capture upstream
	// units here so the host settlement path can consume them from TaskInfo.
	// Once upstream reports SUCCESS, never surface usage-hook failures or
	// timeouts as a generic poll error (which would eventually mark a succeeded
	// task FAILURE and refund it); instead pass the failure detail on TaskInfo
	// for bounded retry / manual billing review in service/task_polling.go.
	if a.hasHook(pollCtx, "extractUsageOnComplete") && model.TaskStatus(result.Status) == model.TaskStatusSuccess {
		budget, hasBudget := completionUsageExtractTimeout(pollCtx, singleCompletionUsageExtractMargin, true)
		if !hasBudget {
			if errors.Is(pollCtx.Err(), context.Canceled) {
				return nil, pollCtx.Err()
			}
			logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete skipped due to exhausted poll budget", a.plugin.Meta.Key))
			result.UsageExtractError = fmt.Sprintf("extractUsageOnComplete failed: %v", context.DeadlineExceeded)
			result.UsageExtractRetryable = true
		} else {
			usageCtx, cancelUsage := context.WithTimeout(pollCtx, budget)
			facts, hookErr := a.plugin.Engine.Call(pluginruntime.WithFetcher(usageCtx, a.hookFetcher(baseURL, proxy)), "extractUsageOnComplete", ctx, jsonValue(result), input)
			cancelUsage()
			if hookErr != nil {
				if errors.Is(pollCtx.Err(), context.Canceled) {
					return nil, pollCtx.Err()
				}
				logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete failed: %v", a.plugin.Meta.Key, hookErr))
				result.UsageExtractError = fmt.Sprintf("extractUsageOnComplete failed: %v", hookErr)
				result.UsageExtractRetryable = true
			} else {
				upstreamModel, _ := ctx["upstreamModel"].(string)
				originModel, _ := ctx["model"].(string)
				if usageErr := a.applyCompletionUsageFacts(result, facts, upstreamModel, originModel); usageErr != nil {
					logger.LogWarn(pollCtx, common.LogText("task plugin %s extractUsageOnComplete invalid usage: %v", a.plugin.Meta.Key, usageErr))
					result.UsageExtractError = fmt.Sprintf("extractUsageOnComplete invalid usage: %v", usageErr)
					result.UsageExtractRetryable = false
				}
			}
		}
	}
	taskStatus := model.TaskStatus(result.Status)
	logger.LogDebug(
		pollCtx,
		"task_plugin subsystem=adaptor event=parse_task_complete plugin=%q terminal=%t body_bytes=%d elapsed_ms=%d",
		a.plugin.Meta.Key,
		taskStatus == model.TaskStatusSuccess || taskStatus == model.TaskStatusFailure,
		len(body),
		time.Since(started).Milliseconds(),
	)
	if errors.Is(pollCtx.Err(), context.Canceled) {
		return nil, pollCtx.Err()
	}
	return result, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	if task == nil {
		return nil, fmt.Errorf("task is required")
	}
	claimed := slices.ContainsFunc(a.plugin.Meta.Protocols, func(claim pluginruntime.ProtocolClaim) bool {
		return claim.Name == "openai_video"
	})
	if !claimed {
		return nil, fmt.Errorf("plugin does not claim openai_video")
	}
	view, err := service.BuildTaskPluginView(task)
	if err != nil {
		return nil, err
	}
	encodedView, err := common.Marshal(view)
	if err != nil {
		return nil, err
	}
	// Decoding into any leaves only encoding failures to CallPathInto, so they
	// keep the codec's message.
	var value any
	err = a.plugin.Engine.CallPathInto(context.Background(), &value, "protocols", []string{"openai_video", "render"}, map[string]any{"protocol": "openai_video", "operation": "retrieve"}, pluginruntime.RawJSON(encodedView))
	if err != nil {
		return nil, err
	}
	rendered, _ := value.(map[string]any)
	if rendered == nil {
		return nil, fmt.Errorf("plugin returned an invalid OpenAI video object")
	}
	// Keep provider extensions intact while the host owns the public task's
	// identity and lifecycle, including completion timestamps after settlement.
	host := task.ToOpenAIVideo()
	rendered["id"] = host.ID
	rendered["object"] = host.Object
	delete(rendered, "task_id")
	rendered["status"] = host.Status
	rendered["progress"] = host.Progress
	rendered["created_at"] = host.CreatedAt
	rendered["model"] = host.Model
	if host.CompletedAt != 0 {
		rendered["completed_at"] = host.CompletedAt
	} else {
		delete(rendered, "completed_at")
	}
	return common.Marshal(rendered)
}

func (a *TaskAdaptor) ListArtifacts(task *model.Task) ([]channel.TaskArtifact, error) {
	if !a.hasHook(context.Background(), "listArtifacts") {
		return nil, nil
	}
	ctx, err := taskArtifactContext(task)
	if err != nil {
		return nil, err
	}
	value, err := a.plugin.Engine.Call(context.Background(), "listArtifacts", ctx)
	if err != nil {
		return nil, fmt.Errorf("plugin artifact listing failed")
	}
	return validateTaskArtifacts(value)
}

func (a *TaskAdaptor) BuildContentRequest(ctx context.Context, task *model.Task, artifactKey string, clientRequest channel.TaskArtifactClientRequest) (*channel.TaskContentRequest, error) {
	if !a.hasHook(context.Background(), "buildContentRequest") {
		return nil, nil
	}
	if a.info == nil {
		return nil, fmt.Errorf("plugin adaptor is not initialized")
	}
	if !taskArtifactKeyPattern.MatchString(artifactKey) {
		return nil, fmt.Errorf("invalid artifact key")
	}
	hookContext, err := taskArtifactContext(task)
	if err != nil {
		return nil, err
	}
	hookContext["upstreamTaskId"] = task.GetUpstreamTaskID()
	hookContext["artifactKey"] = artifactKey
	hookContext["baseUrl"] = a.info.ChannelBaseUrl
	hookContext["clientRequest"] = jsonValue(clientRequest)
	if err = a.applyUpstreamCredentials(hookContext, a.info.ChannelType, a.info.ApiKey, a.info.ChannelSetting.Proxy); err != nil {
		return nil, err
	}
	fetchContext := pluginruntime.WithFetcher(ctx, a.hookFetcher(a.info.ChannelBaseUrl, a.info.ChannelSetting.Proxy))
	descriptor, err := a.requestDescriptor(fetchContext, "buildContentRequest", hookContext)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(strings.TrimSpace(descriptor.Method))
	if method == "" {
		method = strings.ToUpper(strings.TrimSpace(clientRequest.Method))
	}
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodPost {
		return nil, fmt.Errorf("plugin returned an unsupported artifact request method")
	}
	if descriptor.Credentialless {
		if method != http.MethodGet && method != http.MethodHead {
			return nil, fmt.Errorf("credentialless artifact requests must use GET or HEAD")
		}
		if len(descriptor.Headers) != 0 || descriptor.Body != nil {
			return nil, fmt.Errorf("credentialless artifact requests cannot contain headers or a body")
		}
		parsedURL, parseErr := url.Parse(descriptor.URL)
		if parseErr != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
			return nil, fmt.Errorf("credentialless artifact request URL must be absolute HTTP(S)")
		}
	} else if err = pluginruntime.ValidateRequestURL(descriptor.URL, a.info.ChannelBaseUrl, a.plugin.Meta.AllowedHosts); err != nil {
		return nil, err
	}
	var body []byte
	if descriptor.Body != nil {
		if text, ok := descriptor.Body.(string); ok {
			body = []byte(text)
		} else if descriptor.BodyText != nil {
			body = descriptor.BodyText
		} else {
			body, err = common.Marshal(descriptor.Body)
			if err != nil {
				return nil, fmt.Errorf("plugin returned an invalid artifact request body")
			}
		}
	}
	if err := pluginruntime.ValidateRequestHeaders(descriptor.Headers); err != nil {
		return nil, err
	}
	headers := descriptor.Headers
	if !descriptor.Credentialless {
		var overrides map[string]string
		if overrides, err = channel.ResolveHeaderOverride(a.headerOverrideInfo(a.info.ApiKey), nil); err != nil {
			return nil, err
		}
		if len(overrides) > 0 {
			headers = make(map[string]string, len(descriptor.Headers)+len(overrides))
			for name, value := range descriptor.Headers {
				headers[http.CanonicalHeaderKey(strings.TrimSpace(name))] = value
			}
			for name, value := range overrides {
				// A content request keeps the host of its URL.
				if name != "host" {
					headers[http.CanonicalHeaderKey(name)] = value
				}
			}
		}
	}
	responseType := strings.ToLower(strings.TrimSpace(descriptor.ResponseType))
	contentPath, err := normalizeContentPath(descriptor.ContentPath)
	if err != nil {
		return nil, err
	}
	switch responseType {
	case "", "binary", "bytes":
		responseType = ""
	case "json":
		if contentPath == "" {
			return nil, fmt.Errorf("plugin JSON artifact content request requires contentPath")
		}
	default:
		return nil, fmt.Errorf("plugin returned an unsupported artifact responseType")
	}
	return &channel.TaskContentRequest{
		URL:            descriptor.URL,
		Method:         method,
		Headers:        headers,
		Body:           body,
		Credentialless: descriptor.Credentialless,
		ResponseType:   responseType,
		ContentPath:    contentPath,
		MimeType:       strings.TrimSpace(descriptor.MimeType),
	}, nil
}

func normalizeContentPath(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v), nil
	case []any:
		if len(v) == 0 {
			return "", nil
		}
		if len(v) > 64 {
			return "", fmt.Errorf("plugin contentPath has too many segments")
		}
		var b strings.Builder
		for _, seg := range v {
			switch s := seg.(type) {
			case string:
				if s == "" || strings.ContainsAny(s, ".[]") {
					return "", fmt.Errorf("plugin contentPath has invalid segment")
				}
				if b.Len() > 0 {
					b.WriteByte('.')
				}
				b.WriteString(s)
			case float64:
				if math.IsNaN(s) || math.IsInf(s, 0) || s < 0 || s != math.Trunc(s) || s > float64(math.MaxInt32) {
					return "", fmt.Errorf("plugin contentPath has invalid array index")
				}
				fmt.Fprintf(&b, "[%d]", int(s))
			case int:
				if s < 0 {
					return "", fmt.Errorf("plugin contentPath has invalid array index")
				}
				fmt.Fprintf(&b, "[%d]", s)
			case int64:
				if s < 0 || s > math.MaxInt32 {
					return "", fmt.Errorf("plugin contentPath has invalid array index")
				}
				fmt.Fprintf(&b, "[%d]", s)
			default:
				return "", fmt.Errorf("plugin contentPath segment must be a string or non-negative integer")
			}
		}
		return b.String(), nil
	default:
		return "", fmt.Errorf("plugin contentPath must be a string or array")
	}
}

// headerOverrideInfo carries the channel's Request Header Override for a
// request built outside the client request, with {api_key} set to key.
func (a *TaskAdaptor) headerOverrideInfo(key string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ApiKey:          key,
		HeadersOverride: relaycommon.GetEffectiveHeaderOverride(a.info),
	}}
}

func taskArtifactContext(task *model.Task) (map[string]any, error) {
	if task == nil {
		return nil, fmt.Errorf("task is required")
	}
	var data any
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &data); err != nil {
			return nil, fmt.Errorf("task data is invalid")
		}
	}
	producerVersion := ""
	if task.PrivateData.Execution != nil && task.PrivateData.Execution.TaskPlugin != nil {
		producerVersion = task.PrivateData.Execution.TaskPlugin.Version
	}
	var state any
	if len(task.PrivateData.PluginState) > 0 {
		if err := common.Unmarshal(task.PrivateData.PluginState, &state); err != nil {
			return nil, fmt.Errorf("plugin state is invalid")
		}
	}
	return map[string]any{
		"taskId":          task.TaskID,
		"status":          string(task.Status),
		"action":          task.Action,
		"data":            data,
		"state":           state,
		"producerVersion": producerVersion,
	}, nil
}

func (a *TaskAdaptor) queryContext(task *model.Task, key, baseURL, proxy string) (map[string]any, error) {
	ctx := map[string]any{
		"taskId":        "",
		"publicTaskId":  "",
		"action":        "",
		"model":         "",
		"upstreamModel": "",
		"baseUrl":       baseURL,
		"data":          nil,
		"state":         nil,
	}
	if task != nil {
		originModel := task.Properties.OriginModelName
		upstreamModel := task.Properties.UpstreamModelName
		if upstreamModel == "" {
			upstreamModel = originModel
		}
		ctx["taskId"] = task.GetUpstreamTaskID()
		ctx["publicTaskId"] = task.TaskID
		ctx["action"] = constant.NormalizeTaskAction(task.Action)
		ctx["model"] = originModel
		ctx["upstreamModel"] = upstreamModel
		if len(task.Data) > 0 {
			var data any
			if err := common.Unmarshal(task.Data, &data); err != nil {
				return nil, fmt.Errorf("task data is invalid")
			}
			ctx["data"] = data
		}
		if len(task.PrivateData.PluginState) > 0 {
			var state any
			if err := common.Unmarshal(task.PrivateData.PluginState, &state); err != nil {
				return nil, fmt.Errorf("plugin state is invalid")
			}
			ctx["state"] = state
		}
		if task.PrivateData.Key != "" {
			key = task.PrivateData.Key
		}
	}
	if err := a.applyUpstreamCredentials(ctx, a.channelType(), key, proxy); err != nil {
		return nil, err
	}
	return ctx, nil
}

func (a *TaskAdaptor) batchQueryContext(key, baseURL, proxy string, tasks []map[string]any) (map[string]any, error) {
	ctx := map[string]any{"baseUrl": baseURL, "tasks": tasks}
	if err := a.applyUpstreamCredentials(ctx, a.channelType(), key, proxy); err != nil {
		return nil, err
	}
	return ctx, nil
}

func (a *TaskAdaptor) queryCredentials() (key, baseURL, proxy string) {
	if a.info == nil || !a.info.HasChannelMeta() {
		return "", "", ""
	}
	return a.info.ApiKey, a.info.ChannelBaseUrl, a.info.ChannelSetting.Proxy
}

// channelType is the executing channel's type when polling or content
// fetches run with channel metadata; zero otherwise, which is a vendor upstream.
func (a *TaskAdaptor) channelType() int {
	if a.info == nil || !a.info.HasChannelMeta() {
		return 0
	}
	return a.info.ChannelType
}

// channelSetting is the executing channel's settings when the adaptor runs
// with channel metadata; zero otherwise.
func (a *TaskAdaptor) channelSetting() appdto.ChannelSettings {
	if a.info == nil || !a.info.HasChannelMeta() {
		return appdto.ChannelSettings{}
	}
	return a.info.ChannelSetting
}

// applyUpstreamCredentials sets ctx.upstream together with the credentials
// every driver hook reads. A New API channel (type 60) is another gateway:
// the plugin must address its own prefixed native routes there, and the
// channel key is that gateway's token, so it is sent as a Bearer header for
// every auth type instead of running the plugin's vendor auth scheme.
func (a *TaskAdaptor) applyUpstreamCredentials(ctx map[string]any, channelType int, key, proxy string) error {
	if channelType == constant.ChannelTypeNewAPI {
		ctx["upstream"] = map[string]any{"kind": pluginruntime.UpstreamKindNewAPI}
		ctx["auth"] = map[string]any{"authHeader": "Bearer " + key}
		ctx["authHeader"] = "Bearer " + key
		ctx["apiKey"] = key
		return nil
	}
	ctx["upstream"] = map[string]any{"kind": pluginruntime.UpstreamKindVendor}
	auth, err := resolveAuth(a.plugin.Meta.Auth, key, proxy)
	if err != nil {
		return err
	}
	ctx["auth"] = auth
	ctx["authHeader"] = auth["authHeader"]
	if a.plugin.Meta.Auth.Type == "" || a.plugin.Meta.Auth.Type == "none" || a.plugin.Meta.Auth.Type == "api_key" {
		ctx["apiKey"] = key
	}
	return nil
}

func hookHTTPResponse(resp *http.Response) map[string]any {
	headers := map[string]string{}
	status := 0
	if resp != nil {
		status = resp.StatusCode
		for name, values := range resp.Header {
			if len(values) > 0 {
				headers[name] = values[0]
			}
		}
	}
	return map[string]any{"status": status, "headers": headers}
}

func encodeReturnedPluginState(value any) ([]byte, bool) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	state, exists := object["state"]
	if !exists || state == nil {
		return nil, false
	}
	data, err := common.Marshal(state)
	if err != nil {
		return nil, false
	}
	return data, true
}

func validateTaskArtifacts(value any) ([]channel.TaskArtifact, error) {
	encoded, err := common.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("plugin returned invalid artifacts")
	}
	if common.GetJsonType(encoded) != "array" {
		return nil, fmt.Errorf("plugin listArtifacts must return an array")
	}
	var items []map[string]any
	if err = common.Unmarshal(encoded, &items); err != nil {
		return nil, fmt.Errorf("plugin listArtifacts must return an array")
	}
	if len(items) > maxTaskArtifacts {
		return nil, fmt.Errorf("plugin returned too many artifacts")
	}
	artifacts := make([]channel.TaskArtifact, 0, len(items))
	keys := make(map[string]struct{}, len(items))
	for _, item := range items {
		for field := range item {
			if field != "key" && field != "type" && field != "mimeType" {
				return nil, fmt.Errorf("plugin artifact contains unsupported field %q", field)
			}
		}
		key, keyOK := item["key"].(string)
		artifactType, typeOK := item["type"].(string)
		if !keyOK || !taskArtifactKeyPattern.MatchString(key) {
			return nil, fmt.Errorf("plugin artifact has invalid key")
		}
		if _, exists := keys[key]; exists {
			return nil, fmt.Errorf("plugin artifact keys must be unique")
		}
		keys[key] = struct{}{}
		switch artifactType {
		case "video", "audio", "image", "file":
		default:
			if !typeOK {
				return nil, fmt.Errorf("plugin artifact has invalid type")
			}
			return nil, fmt.Errorf("plugin artifact has unsupported type")
		}
		mimeType := ""
		if rawMimeType, exists := item["mimeType"]; exists {
			var mimeTypeOK bool
			mimeType, mimeTypeOK = rawMimeType.(string)
			if !mimeTypeOK {
				return nil, fmt.Errorf("plugin artifact has invalid mimeType")
			}
		}
		artifacts = append(artifacts, channel.TaskArtifact{
			Key:      key,
			Type:     artifactType,
			MimeType: mimeType,
		})
	}
	return artifacts, nil
}
