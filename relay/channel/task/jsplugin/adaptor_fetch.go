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
	"sync"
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

type cleanupReadCloser struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (r *cleanupReadCloser) Close() error {
	var err error
	if r.ReadCloser != nil {
		err = r.ReadCloser.Close()
	}
	r.once.Do(func() {
		if r.onClose != nil {
			r.onClose()
		}
	})
	return err
}

func wrapResponseBodyCleanup(resp *http.Response, cleanup func()) {
	if cleanup == nil {
		return
	}
	if resp == nil || resp.Body == nil {
		cleanup()
		return
	}
	resp.Body = &cleanupReadCloser{ReadCloser: resp.Body, onClose: cleanup}
}

func pluginOutboundClient(baseURL, proxy, requestURL string, setting appdto.ChannelSettings) (*http.Client, func(), error) {
	effectiveProxy := strings.TrimSpace(proxy)
	if effectiveProxy == "" {
		effectiveProxy = strings.TrimSpace(setting.Proxy)
	}
	if pluginruntime.RequestUsesChannelBase(requestURL, baseURL) {
		client, err := service.GetHttpClientWithProxySettings(effectiveProxy, setting)
		return client, nil, err
	}
	if err := service.ValidateSSRFProtectedFetchURL(requestURL); err != nil {
		return nil, nil, err
	}
	if effectiveProxy != "" {
		client, err := service.NewSSRFProtectedProxyHTTPClient(effectiveProxy, setting)
		if err != nil {
			return nil, nil, err
		}
		return client, client.CloseIdleConnections, nil
	}
	client := service.GetSSRFProtectedHTTPClient()
	if client == nil {
		return nil, nil, errors.New("ssrf protected client is not initialized")
	}
	return client, nil, nil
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
		client, cleanup, err := pluginOutboundClient(baseURL, proxy, request.URL, a.channelSetting())
		if err != nil {
			return pluginruntime.FetchResponse{}, err
		}
		if cleanup != nil {
			defer cleanup()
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
	client, cleanup, err := pluginOutboundClient(baseURL, proxy, descriptor.URL, a.channelSetting())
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
		if usesChannelBase && client.CheckRedirect != nil {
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
			redirectPolicyErr = fmt.Errorf("stopped after 10 redirects")
			return redirectPolicyErr
		}
		if err := service.ValidateSSRFProtectedFetchURL(next.URL.String()); err != nil {
			redirectPolicyErr = errors.New(strings.ReplaceAll(err.Error(), next.URL.String(), next.URL.Scheme+"://"+next.URL.Host))
			return redirectPolicyErr
		}
		return nil
	}
	started := time.Now()
	resp, err := queryClient.Do(req)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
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
	wrapResponseBodyCleanup(resp, cleanup)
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

// Keep the original TaskQueryContext (including the previous state) and raw
// usage body in memory until the task's terminal CAS has committed. The host
// persists only validated facts or a fixed review reason, never a JS exception.
func (a *TaskAdaptor) completionUsageHook(query map[string]any, body any, batch bool) func(context.Context, *relaycommon.TaskInfo) error {
	return func(ctx context.Context, result *relaycommon.TaskInfo) error {
		reserve := singleCompletionUsageExtractMargin
		if batch {
			reserve = batchCompletionUsageExtractReserve
		}
		budget, ok := completionUsageExtractTimeout(ctx, reserve, !batch)
		if !ok {
			return errors.New("extractUsageOnComplete timed out")
		}
		usageCtx, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		facts, err := a.plugin.Engine.Call(usageCtx, "extractUsageOnComplete", query, jsonValue(result), body)
		if err != nil {
			return errors.New("extractUsageOnComplete failed")
		}
		upstreamModel, _ := query["upstreamModel"].(string)
		originModel, _ := query["model"].(string)
		if err := a.applyCompletionUsageFacts(result, facts, upstreamModel, originModel); err != nil {
			return errors.New("extractUsageOnComplete invalid usage")
		}
		return nil
	}
}

func (a *TaskAdaptor) ParseBatchResult(pollCtx context.Context, tasks []*model.Task, resp *http.Response, body []byte) (map[string]*service.BatchTaskResult, error) {
	expected := make(map[string]int, len(tasks))
	for i, task := range tasks {
		if task == nil {
			return nil, fmt.Errorf("nil task in polling batch")
		}
		id := task.GetUpstreamTaskID()
		if _, exists := expected[id]; id == "" || exists {
			return nil, fmt.Errorf("ambiguous task id in polling batch")
		}
		expected[id] = i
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
	counts := make(map[string]int, len(parsed))
	for _, item := range parsed {
		if strings.TrimSpace(item.TaskID) == "" {
			continue
		}
		if _, ok := expected[item.TaskID]; !ok {
			return nil, fmt.Errorf("unknown task id in batch response")
		}
		counts[item.TaskID]++
	}
	results := make(map[string]*service.BatchTaskResult, len(parsed))
	hasCompletionUsage := a.hasHook(pollCtx, "extractUsageOnComplete")
	for _, item := range parsed {
		if strings.TrimSpace(item.TaskID) == "" {
			continue
		}
		if counts[item.TaskID] > 1 {
			// Do not choose between conflicting responses or discard valid
			// deliveries for other IDs in this account's batch.
			results[item.TaskID] = &service.BatchTaskResult{TaskInfo: relaycommon.TaskInfo{
				TaskID: item.TaskID, Status: string(model.TaskStatusUnknown), Reason: "duplicate task id in batch response",
			}}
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
		if info.Status == model.TaskStatusSuccess && !a.delivered(tasks[expected[item.TaskID]], item.Data, &info) {
			info.Status, info.Reason = model.TaskStatusFailure, "task succeeded without the requested media"
			info.Url = ""
		}
		if hasCompletionUsage && info.Status == model.TaskStatusSuccess {
			usageBody := item.Data
			if usageBody == nil {
				usageBody = jsonValue(item)
			}
			info.ExtractUsage = a.completionUsageHook(taskContexts[expected[item.TaskID]], usageBody, true)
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
	data, _ := input.(map[string]any)
	if task != nil && data != nil {
		if err = a.selectFactoryOutput(data, task.GetUpstreamTaskID(), task.Action); err != nil {
			return nil, err
		}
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
		FinishTime:       parsed.FinishTime,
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
	if result.Status == model.TaskStatusSuccess && !a.delivered(task, input, result) {
		return relaycommon.FailTaskInfo("task succeeded without the requested media"), nil
	}
	if result.Status == model.TaskStatusSuccess && a.hasHook(pollCtx, "extractUsageOnComplete") {
		result.ExtractUsage = a.completionUsageHook(ctx, input, false)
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
	if uri := a.StorageURI(task); uri != "" {
		rendered["video_url"] = uri
	}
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
	ctx, err := a.taskArtifactContext(task)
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
	hookContext, err := a.taskArtifactContext(task)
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
		if a.factory == "alibaba" && strings.HasPrefix(artifactKey, "image-") && mediaURL(descriptor.URL) == "" && validInline(descriptor.URL) {
			inline := descriptor.URL
			if !strings.HasPrefix(inline, "data:") {
				inline = "data:application/octet-stream;base64," + inline
			}
			return &channel.TaskContentRequest{URL: inline, Method: method, Credentialless: true}, nil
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

func (a *TaskAdaptor) taskArtifactContext(task *model.Task) (map[string]any, error) {
	if task == nil {
		return nil, fmt.Errorf("task is required")
	}
	var data any
	if len(task.Data) > 0 {
		if err := common.Unmarshal(task.Data, &data); err != nil {
			return nil, fmt.Errorf("task data is invalid")
		}
	}
	if obj, ok := data.(map[string]any); ok {
		if err := a.selectFactoryOutput(obj, task.GetUpstreamTaskID(), task.Action); err != nil {
			return nil, err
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
	if a.factory == "vertex-ai" {
		body, _ := data.(map[string]any)
		selection, _ := state.(map[string]any)
		selectStoredVertexVideo(body, selection)
	}
	ctx := map[string]any{
		"taskId":          task.TaskID,
		"status":          string(task.Status),
		"action":          task.Action,
		"data":            data,
		"state":           state,
		"producerVersion": producerVersion,
	}
	if a.factory == "kling" {
		ctx["upstreamTaskId"] = task.GetUpstreamTaskID()
	}
	return ctx, nil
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
