package jsplugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if a.submit == nil {
		return "", fmt.Errorf("plugin submit request was not built")
	}
	return a.submit.URL, pluginruntime.ValidateRequestURL(a.submit.URL, info.ChannelBaseUrl, a.plugin.Meta.AllowedHosts)
}

func (a *TaskAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	if a.submit == nil {
		return fmt.Errorf("plugin submit request was not built")
	}
	if err := pluginruntime.ValidateRequestHeaders(a.submit.Headers); err != nil {
		return err
	}
	for name, value := range a.submit.Headers {
		req.Header.Set(name, value)
	}
	// The upstream Content-Type must carry the boundary used to encode the body.
	if a.submit.multipartContentType != "" {
		req.Header.Set("Content-Type", a.submit.multipartContentType)
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	descriptor, err := a.buildSubmit(c, info)
	if err != nil {
		return nil, err
	}
	if descriptor.BodyType == "multipart" {
		var form *multipart.Form
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		maxMultipartBytes := maxMultipartSubmitBytes()
		for _, part := range descriptor.Parts {
			if part.FileRef == "" {
				header := make(textproto.MIMEHeader)
				disposition := mime.FormatMediaType("form-data", map[string]string{"name": part.Name})
				if disposition == "" {
					return nil, fmt.Errorf("invalid multipart name")
				}
				header.Set("Content-Disposition", disposition)
				destination, createErr := writer.CreatePart(header)
				if createErr != nil {
					return nil, createErr
				}
				if _, err = io.WriteString(destination, fmt.Sprint(part.Value)); err != nil {
					return nil, err
				}
				if int64(body.Len()) > maxMultipartBytes {
					return nil, fmt.Errorf("multipart submit body exceeds the %d byte limit", maxMultipartBytes)
				}
				continue
			}
			// Text-only multipart output may originate from a JSON request.
			if form == nil {
				form, err = common.ParseMultipartFormReusable(c)
				if err != nil {
					return nil, err
				}
				defer form.RemoveAll()
			}
			field, index, validRef := pluginruntime.ParseFileReference(part.FileRef)
			files := form.File[field]
			if !validRef || index >= len(files) {
				return nil, fmt.Errorf("unknown file reference %q", part.FileRef)
			}
			remaining := maxMultipartBytes - int64(body.Len())
			if remaining < 0 || files[index].Size > remaining {
				return nil, fmt.Errorf("multipart submit body exceeds the %d byte limit", maxMultipartBytes)
			}
			file, openErr := files[index].Open()
			if openErr != nil {
				return nil, openErr
			}
			filename := part.Filename
			if filename == "" {
				filename = files[index].Filename
			}
			header := make(textproto.MIMEHeader)
			disposition := mime.FormatMediaType("form-data", map[string]string{"name": part.Name, "filename": filename})
			if disposition == "" {
				file.Close()
				return nil, fmt.Errorf("invalid multipart name or filename")
			}
			header.Set("Content-Disposition", disposition)
			header.Set("Content-Type", files[index].Header.Get("Content-Type"))
			destination, copyErr := writer.CreatePart(header)
			if copyErr == nil {
				var written int64
				written, copyErr = io.Copy(destination, io.LimitReader(file, remaining+1))
				if copyErr == nil && (written > remaining || int64(body.Len()) > maxMultipartBytes) {
					copyErr = fmt.Errorf("multipart submit body exceeds the %d byte limit", maxMultipartBytes)
				}
			}
			file.Close()
			if copyErr != nil {
				return nil, copyErr
			}
		}
		if err = writer.Close(); err != nil {
			return nil, err
		}
		if int64(body.Len()) > maxMultipartBytes {
			return nil, fmt.Errorf("multipart submit body exceeds the %d byte limit", maxMultipartBytes)
		}
		descriptor.multipartContentType = writer.FormDataContentType()
		return bytes.NewReader(body.Bytes()), nil
	}
	if descriptor.Body == nil {
		return nil, nil
	}
	if text, ok := descriptor.Body.(string); ok {
		return strings.NewReader(text), nil
	}
	value := descriptor.Body
	if descriptor.BodyText != nil {
		if !bytes.Contains(descriptor.BodyText, []byte(`"__fileRef":`)) {
			return bytes.NewReader(descriptor.BodyText), nil
		}
		// File placeholders resolve only in the decoded value, which writes
		// the members sorted; uploads carry no client JSON order to keep.
		if err := common.Unmarshal(descriptor.BodyText, &value); err != nil {
			return nil, err
		}
	}
	inlined, err := inlineJSONFilePlaceholders(c, value)
	if err != nil {
		return nil, err
	}
	body, err := common.Marshal(inlined)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(body), nil
}

func maxMultipartSubmitBytes() int64 {
	limitMB := constant.MaxRequestBodyMB
	if limitMB <= 0 {
		limitMB = 128
	}
	return int64(limitMB) << 20
}

func maxInlineFileBytes() int64 {
	limitMB := constant.MaxFileDownloadMB
	if limitMB <= 0 {
		limitMB = 64
	}
	return int64(limitMB) << 20
}

func inlineJSONFilePlaceholders(c *gin.Context, body any) (any, error) {
	cloned := jsonValue(body)
	var form *multipart.Form
	if c != nil && c.Request != nil && common.NormalizedContentMediaType(c.GetHeader("Content-Type")) == gin.MIMEMultipartPOSTForm {
		parsed, parseErr := common.ParseMultipartFormReusable(c)
		if parseErr != nil {
			return nil, parseErr
		}
		form = parsed
		defer form.RemoveAll()
	}
	limit := maxInlineFileBytes()
	var total int64
	return replaceJSONFilePlaceholders(cloned, form, limit, &total)
}

func replaceJSONFilePlaceholders(value any, form *multipart.Form, limit int64, total *int64) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		if _, isPlaceholder := typed["__fileRef"]; isPlaceholder {
			return encodeFilePlaceholder(typed, form, limit, total)
		}
		for key, item := range typed {
			replaced, err := replaceJSONFilePlaceholders(item, form, limit, total)
			if err != nil {
				return nil, err
			}
			typed[key] = replaced
		}
		return typed, nil
	case []any:
		for index, item := range typed {
			replaced, err := replaceJSONFilePlaceholders(item, form, limit, total)
			if err != nil {
				return nil, err
			}
			typed[index] = replaced
		}
		return typed, nil
	default:
		return value, nil
	}
}

func encodeFilePlaceholder(placeholder map[string]any, form *multipart.Form, limit int64, total *int64) (string, error) {
	for key := range placeholder {
		switch key {
		case "__fileRef", "encoding", "mimeType", "maxBytes":
		default:
			return "", fmt.Errorf("invalid file placeholder")
		}
	}
	ref, _ := placeholder["__fileRef"].(string)
	if strings.TrimSpace(ref) == "" {
		return "", fmt.Errorf("unknown file reference %q", ref)
	}
	encoding, _ := placeholder["encoding"].(string)
	if encoding != "base64" && encoding != "dataUrl" {
		return "", fmt.Errorf("file placeholder encoding must be \"base64\" or \"dataUrl\"")
	}
	if form == nil {
		return "", fmt.Errorf("unknown file reference %q", ref)
	}
	field, index, validRef := pluginruntime.ParseFileReference(ref)
	files := form.File[field]
	if !validRef || index >= len(files) {
		return "", fmt.Errorf("unknown file reference %q", ref)
	}
	header := files[index]
	maxBytes := limit
	if raw, exists := placeholder["maxBytes"]; exists {
		n, ok := usageNumber(raw)
		if !ok || n <= 0 || n != math.Trunc(n) {
			return "", fmt.Errorf("invalid file placeholder")
		}
		if int64(n) < maxBytes {
			maxBytes = int64(n)
		}
	}
	if header.Size > maxBytes {
		return "", fmt.Errorf("file %q exceeds the %d byte limit", ref, maxBytes)
	}
	file, openErr := header.Open()
	if openErr != nil {
		return "", openErr
	}
	data, readErr := io.ReadAll(io.LimitReader(file, maxBytes+1))
	file.Close()
	if readErr != nil {
		return "", readErr
	}
	if int64(len(data)) > maxBytes {
		return "", fmt.Errorf("file %q exceeds the %d byte limit", ref, maxBytes)
	}
	if *total+int64(len(data)) > limit {
		return "", fmt.Errorf("inlined files exceed the %d byte limit", limit)
	}
	*total += int64(len(data))
	encoded := base64.StdEncoding.EncodeToString(data)
	if encoding == "base64" {
		return encoded, nil
	}
	mimeType := "application/octet-stream"
	if override, ok := placeholder["mimeType"].(string); ok && strings.TrimSpace(override) != "" {
		mimeType = override
	} else if contentType := header.Header.Get("Content-Type"); contentType != "" {
		mimeType = contentType
	}
	return "data:" + mimeType + ";base64," + encoded, nil
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	wasStream := info.IsStream
	info.IsStream = false
	defer func() { info.IsStream = wasStream }()
	// A native route relays an SSE reply to the client as it arrives, so the
	// vendor's work and what the client receives no longer depend on the
	// client staying: from here the submission ignores the client leaving,
	// keeps reading to the end and settles.
	if a.submit != nil && a.submit.ResponseType == "sse" && relaysSubmitEvents(c) {
		if c.Request == nil {
			return nil, errors.New("client request is missing")
		}
		if err := c.Request.Context().Err(); err != nil {
			return nil, err
		}
		origReq := c.Request
		detached := origReq.WithContext(context.WithoutCancel(origReq.Context()))
		timeout := time.Duration(constant.TaskPluginProtocolTimeoutSeconds) * time.Second
		if timeout <= 0 {
			timeout = 10 * time.Minute
		}
		upstream, release := context.WithTimeout(detached.Context(), timeout)
		// DoTaskApiRequest reads the remaining deadline and binds its own detached
		// submitCtx via a single NewCancelReadCloser layer; release this temporary
		// deadline context on return to avoid double-wrapping resp.Body.
		defer release()
		c.Request = detached.WithContext(upstream)
		defer func() { c.Request = origReq }()
	}
	if a.submit != nil && strings.TrimSpace(a.submit.Method) != "" {
		originalMethod := c.Request.Method
		c.Request.Method = strings.ToUpper(a.submit.Method)
		defer func() { c.Request.Method = originalMethod }()
	}
	var resp *http.Response
	fullRequestURL, err := a.BuildRequestURL(info)
	if err == nil {
		if pluginruntime.RequestUsesChannelBase(fullRequestURL, info.ChannelBaseUrl) {
			resp, err = channel.DoTaskApiRequest(a, c, info, body)
		} else {
			var client *http.Client
			var cleanup func()
			client, cleanup, err = pluginOutboundClient(info.ChannelBaseUrl, info.ChannelSetting.Proxy, fullRequestURL, info.ChannelSetting)
			if err == nil {
				resp, err = channel.DoTaskApiRequestWithClient(a, c, info, body, client)
				if err != nil {
					if cleanup != nil {
						cleanup()
					}
				} else {
					wrapResponseBodyCleanup(resp, cleanup)
				}
			}
		}
	}
	return resp, err
}

// relaysSubmitEvents reports whether the submission came through a native
// route, whose client receives an SSE reply event by event.
func relaysSubmitEvents(c *gin.Context) bool {
	_, native := c.Get(pluginruntime.ContextKeyPinnedRoute)
	return native
}

// submitReplyLimit bounds the submit reply and each of its SSE events. A
// native route that declares retainResult: false delivers the reply once and
// never persists it, so it may be as large as a downloaded file.
func submitReplyLimit(c *gin.Context) int64 {
	if value, exists := c.Get(pluginruntime.ContextKeyPinnedRoute); exists {
		if pinned, ok := value.(pluginruntime.PinnedRoute); ok && pinned.Route.RetainResult != nil && !*pinned.Route.RetainResult {
			return max(maxInlineFileBytes(), maxTaskPluginPersistedJSONBytes)
		}
	}
	return maxTaskPluginPersistedJSONBytes
}

func (a *TaskAdaptor) ParseResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (submitted *channel.TaskSubmitResponse, taskErr *dto.TaskError) {
	started := time.Now()
	var responseBody any
	var err error
	streaming := a.submit != nil && a.submit.ResponseType == "sse"
	mediaType := common.NormalizedContentMediaType(resp.Header.Get("Content-Type"))
	eventStream := mediaType == "text/event-stream"
	acceptedStream := streaming || eventStream
	defer func() {
		switch {
		case taskErr == nil:
		case acceptedStream || (resp != nil && resp.StatusCode/100 == 2):
			// Upstream already answered with a 2xx response or event stream.
			// Retrying would risk submitting paid work again, and holding the
			// submission ambiguous prevents premature refund before review.
			taskErr.NoRetry = true
			if c != nil {
				c.Set("task_submit_ambiguous", true)
			}
		}
	}()
	if !streaming && eventStream {
		return nil, service.TaskErrorWrapperLocal(fmt.Errorf("unexpected SSE response for a JSON submission"), "plugin_submit_response_invalid", http.StatusBadGateway)
	}
	replyLimit := submitReplyLimit(c)
	if eventStream {
		// Every failure after accepting this stream is non-retryable: the
		// upstream may already have performed billable work.
		defer resp.Body.Close()
		var client *gin.Context
		if relaysSubmitEvents(c) {
			client = c
		}
		responseBody, err = a.readSubmitEvents(context.WithoutCancel(c.Request.Context()), resp, a.submitContext(c, info), submitEventStream{client: client, frameLimit: replyLimit})
	} else {
		var body []byte
		body, err = io.ReadAll(io.LimitReader(resp.Body, replyLimit+1))
		if err == nil && int64(len(body)) > replyLimit {
			err = fmt.Errorf("task submit response exceeds size limit")
		}
		responseBody = string(body)
		var decoded any
		if err == nil && common.Unmarshal(body, &decoded) == nil {
			responseBody = decoded
		}
	}
	if err != nil {
		failure := service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusBadGateway, common.UpstreamAddresses(c)...)
		// The upstream already answered. Retrying would submit the paid work again.
		failure.NoRetry = true
		return nil, failure
	}
	headers := make(map[string][]string, len(resp.Header))
	maps.Copy(headers, resp.Header)
	// R6-011: DoTaskApiRequest detached from client cancellation so upstream may
	// have already created a live job. Run post-submit plugin hooks under a
	// bounded non-canceled context so task ID and immediate usage are not dropped.
	hookCtx, cancelHook := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 15*time.Second)
	defer cancelHook()
	value, err := a.plugin.Engine.Call(hookCtx, "parseSubmitResponse", a.submitContext(c, info), map[string]any{"statusCode": resp.StatusCode, "headers": headers, "body": responseBody})
	if err != nil {
		logger.LogDebug(
			c,
			"task_plugin subsystem=adaptor event=parse_submit_failed plugin=%q stage=parse_submit_response reason=hook_failed status=%d elapsed_ms=%d",
			a.plugin.Meta.Key,
			resp.StatusCode,
			time.Since(started).Milliseconds(),
		)
		failure := service.TaskErrorWrapper(err, "plugin_submit_response_failed", http.StatusBadGateway, common.UpstreamAddresses(c)...)
		failure.NoRetry = true
		return nil, failure
	}
	if object, ok := value.(map[string]any); ok {
		if _, forbidden := object["clientResponse"]; forbidden {
			failure := service.TaskErrorWrapperLocal(fmt.Errorf("parseSubmitResponse must not return clientResponse"), "plugin_submit_response_invalid", http.StatusBadGateway)
			failure.NoRetry = true
			return nil, failure
		}
	}
	var parsed submitResponse
	if err = convert(value, &parsed); err != nil || strings.TrimSpace(parsed.TaskID) == "" {
		if err == nil {
			err = fmt.Errorf("plugin returned an empty taskId")
		}
		logger.LogDebug(
			c,
			"task_plugin subsystem=adaptor event=parse_submit_failed plugin=%q stage=parse_submit_response reason=invalid_result status=%d elapsed_ms=%d",
			a.plugin.Meta.Key,
			resp.StatusCode,
			time.Since(started).Milliseconds(),
		)
		failure := service.TaskErrorWrapper(err, "plugin_submit_response_invalid", http.StatusBadGateway, common.UpstreamAddresses(c)...)
		failure.NoRetry = true
		return nil, failure
	}
	// A route declaring retainResult: false discards taskData before DB insert
	// when the submission already finished with an immediate terminal result, so
	// allow inline payloads up to replyLimit while keeping retained/async tasks
	// strictly bounded to maxTaskPluginPersistedJSONBytes.
	taskDataLimit := maxTaskPluginPersistedJSONBytes
	immediateTerminal := parsed.Immediate != nil && (parsed.Immediate.Status == model.TaskStatusSuccess || parsed.Immediate.Status == model.TaskStatusFailure)
	if immediateTerminal && replyLimit > int64(taskDataLimit) {
		taskDataLimit = int(replyLimit)
	}
	var taskData []byte
	if parsed.TaskData != nil {
		taskData, err = common.Marshal(parsed.TaskData)
		if err != nil || len(taskData) > taskDataLimit {
			if err == nil {
				err = fmt.Errorf("task data exceeds size limit")
			}
			failure := service.TaskErrorWrapper(err, "plugin_submit_response_invalid", http.StatusBadGateway, common.UpstreamAddresses(c)...)
			failure.NoRetry = true
			return nil, failure
		}
	}
	pluginState, _ := encodeReturnedPluginState(value)
	if len(pluginState) > maxTaskPluginPersistedJSONBytes {
		logger.LogWarn(c, common.LogText("task plugin %s rejected oversized submit state (%d bytes)", a.plugin.Meta.Key, len(pluginState)))
		pluginState = nil
	}
	response := &channel.TaskSubmitResponse{
		UpstreamTaskID: parsed.TaskID,
		TaskData:       taskData,
		PluginState:    pluginState,
	}
	logger.LogDebug(c, "task_plugin subsystem=adaptor event=parse_submit_complete plugin=%q status=%d task_data_bytes=%d immediate=%t elapsed_ms=%d",
		a.plugin.Meta.Key, resp.StatusCode, len(taskData), parsed.Immediate != nil, time.Since(started).Milliseconds())
	if parsed.Immediate == nil {
		return response, nil
	}
	immediate := &relaycommon.TaskInfo{
		Code: parsed.Immediate.Code, TaskID: parsed.Immediate.TaskID,
		Status: parsed.Immediate.Status, Progress: parsed.Immediate.Progress,
		Reason: parsed.Immediate.Reason, Url: parsed.Immediate.URL, RemoteUrl: parsed.Immediate.RemoteURL,
		CompletionTokens: positiveInt(parsed.Immediate.CompletionTokens), TotalTokens: positiveInt(parsed.Immediate.TotalTokens),
	}
	if immediate.Status == model.TaskStatusSuccess && (a.factory == "doubao" || a.factory == "alibaba") && mediaURL(immediate.Url) == "" && !(a.factory == "alibaba" && validInline(immediate.Url)) {
		immediate = relaycommon.FailTaskInfo("image task succeeded without an image")
	}
	response.Immediate = immediate
	if immediate.Status != model.TaskStatusSuccess || !a.hasHook(hookCtx, "extractUsageOnComplete") {
		return response, nil
	}
	// Match the polling hook context without persisting a temporary task.
	task := &model.Task{TaskID: info.PublicTaskID, Action: info.Action, Data: taskData,
		Properties: model.Properties{OriginModelName: info.OriginModelName, UpstreamModelName: info.UpstreamModelName}}
	task.PrivateData.UpstreamTaskID = parsed.TaskID
	task.PrivateData.PluginState = pluginState
	ctx, err := a.queryContext(task, info.ApiKey, info.ChannelBaseUrl, info.ChannelSetting.Proxy)
	if err != nil {
		logger.LogWarn(c, common.LogText("task plugin %s completion context failed; retaining reserved quota: %v", a.plugin.Meta.Key, err))
		immediate.UsageExtractError = "extractUsageOnComplete context failed"
		return response, nil
	}
	facts, err := a.plugin.Engine.Call(hookCtx, "extractUsageOnComplete", ctx, jsonValue(immediate), parsed.TaskData)
	if err != nil {
		logger.LogWarn(c, common.LogText("task plugin %s completion usage failed; retaining reserved quota: %v", a.plugin.Meta.Key, err))
		immediate.UsageExtractError = "extractUsageOnComplete failed"
		return response, nil
	}
	if err := a.applyCompletionUsageFacts(immediate, facts, info.UpstreamModelName, info.OriginModelName); err != nil {
		logger.LogWarn(c, common.LogText("task plugin %s completion usage rejected; retaining reserved quota: %v", a.plugin.Meta.Key, err))
		immediate.UsageExtractError = "extractUsageOnComplete invalid usage"
	}
	return response, nil
}

// requestDescriptor runs a request-building hook. A plugin that preserves JSON
// order has its descriptor decoded from the JSON.stringify text of the result,
// with the body kept as that text (BodyText) for the upstream.
func (a *TaskAdaptor) requestDescriptor(ctx context.Context, hook string, args ...any) (requestDescriptor, error) {
	if !a.plugin.Meta.PreservesJSONOrder() {
		var descriptor requestDescriptor
		err := a.plugin.Engine.CallInto(ctx, &descriptor, hook, args...)
		return descriptor, err
	}
	var ordered orderedRequestDescriptor
	if err := a.plugin.Engine.CallJSONInto(ctx, &ordered, hook, args...); err != nil {
		return requestDescriptor{}, err
	}
	descriptor := requestDescriptor{
		ResponseType: ordered.ResponseType, ContentPath: ordered.ContentPath, MimeType: ordered.MimeType,
		URL: ordered.URL, Method: ordered.Method, Headers: ordered.Headers,
		Credentialless: ordered.Credentialless, Action: ordered.Action, Model: ordered.Model,
		RewriteModel: ordered.RewriteModel, BodyType: ordered.BodyType, Parts: ordered.Parts,
	}
	switch {
	case len(ordered.Body) == 0 || string(ordered.Body) == "null":
	case ordered.Body[0] == '"':
		// A string body is the plugin's own text, sent as it is.
		var text string
		if err := common.Unmarshal(ordered.Body, &text); err != nil {
			return requestDescriptor{}, err
		}
		descriptor.Body = text
	default:
		descriptor.Body, descriptor.BodyText = ordered.Body, ordered.Body
	}
	return descriptor, nil
}

func (a *TaskAdaptor) buildSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*requestDescriptor, error) {
	if a.submit != nil {
		return a.submit, nil
	}
	started := time.Now()
	// buildSubmitRequest runs before quota is reserved, so a failed fetch
	// costs nothing; requests that start vendor work stay the descriptor.
	fetchContext := c.Request.Context()
	if info.HasChannelMeta() {
		fetchContext = pluginruntime.WithFetcher(fetchContext, a.hookFetcher(info.ChannelBaseUrl, info.ChannelSetting.Proxy))
	}
	descriptor, err := a.requestDescriptor(fetchContext, "buildSubmitRequest", a.submitContext(c, info))
	if err != nil {
		reason := "hook_failed"
		var invalid *pluginruntime.ResultError
		if errors.As(err, &invalid) {
			reason = "invalid_descriptor"
		}
		logger.LogDebug(
			c,
			"task_plugin subsystem=adaptor event=build_submit_failed plugin=%q stage=build_submit_request reason=%s elapsed_ms=%d",
			a.plugin.Meta.Key,
			reason,
			time.Since(started).Milliseconds(),
		)
		return nil, err
	}
	if descriptor.ResponseType == "" {
		descriptor.ResponseType = "json"
	}
	allowed := a.plugin.Meta.SubmitResponseTypes
	if len(allowed) == 0 {
		allowed = []string{"json"}
	}
	if !slices.Contains(allowed, descriptor.ResponseType) {
		return nil, fmt.Errorf("plugin does not support submit response type %q", descriptor.ResponseType)
	}
	if strings.TrimSpace(descriptor.URL) == "" {
		logger.LogDebug(c, "task_plugin subsystem=adaptor event=build_submit_failed plugin=%q stage=validate_url reason=empty_url", a.plugin.Meta.Key)
		return nil, fmt.Errorf("plugin returned an empty submit URL")
	}
	if err = pluginruntime.ValidateRequestURL(descriptor.URL, info.ChannelBaseUrl, a.plugin.Meta.AllowedHosts); err != nil {
		logger.LogDebug(c, "task_plugin subsystem=adaptor event=build_submit_failed plugin=%q stage=validate_url reason=url_not_allowed", a.plugin.Meta.Key)
		return nil, err
	}
	if descriptor.Action != "" {
		info.Action = descriptor.Action
	}
	if descriptor.Model != "" {
		if _, pinnedEndpoint := c.Get(pluginruntime.ContextKeyPinnedEndpoint); pinnedEndpoint {
			resolvedModel := c.GetString("resolved_task_model")
			if resolvedModel == "" || descriptor.Model != resolvedModel {
				logger.LogDebug(
					c,
					"task_plugin subsystem=adaptor event=build_submit_failed plugin=%q stage=model_pin reason=model_mismatch",
					a.plugin.Meta.Key,
				)
				return nil, fmt.Errorf("plugin submit model does not match the pinned endpoint model")
			}
		}
		info.OriginModelName = descriptor.Model
	}
	if descriptor.RewriteModel != "" {
		info.UpstreamModelName = descriptor.RewriteModel
	}
	a.submit = &descriptor
	method := strings.ToUpper(strings.TrimSpace(descriptor.Method))
	if method == "" {
		method = http.MethodPost
	}
	logger.LogDebug(
		c,
		"task_plugin subsystem=adaptor event=build_submit_complete plugin=%q method=%q body_type=%q parts=%d model=%q action_present=%t rewrite_model=%t elapsed_ms=%d",
		a.plugin.Meta.Key,
		method,
		descriptor.BodyType,
		len(descriptor.Parts),
		info.OriginModelName,
		info.Action != "",
		descriptor.RewriteModel != "",
		time.Since(started).Milliseconds(),
	)
	return a.submit, nil
}

func (a *TaskAdaptor) submitContext(c *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	routeRequest := pluginruntime.RouteRequestContext{
		Params:      map[string]string{},
		Query:       map[string][]string{},
		RequestBody: map[string]any{},
	}
	requestHeaders := map[string]string{}
	files := make([]map[string]any, 0)
	if a.routeRequest != nil {
		routeRequest = *a.routeRequest
		requestHeaders = make(map[string]string, len(a.requestHeaders))
		maps.Copy(requestHeaders, a.requestHeaders)
		files = append(files, a.files...)
	}
	if c != nil {
		requestHeaders = map[string]string{}
		files = make([]map[string]any, 0)
		if prepared, exists := c.Get(pluginruntime.ContextKeyRouteRequest); exists {
			if canonical, ok := prepared.(pluginruntime.RouteRequestContext); ok {
				routeRequest = canonical
			}
		}
		if taskRequest, exists := c.Get("task_request"); exists {
			routeRequest.RequestBody = taskRequest
		}
		a.requestBodyText = nil
		if text, exists := c.Get(pluginruntime.ContextKeyRequestBodyText); exists && a.plugin.Meta.PreservesJSONOrder() {
			a.requestBodyText, _ = text.(json.RawMessage)
		}
		if c.Request != nil {
			if routeRequest.Path == "" {
				routeRequest.Path = c.Request.URL.Path
			}
			if routeRequest.Method == "" {
				routeRequest.Method = c.Request.Method
			}
			if len(routeRequest.Params) == 0 {
				routeRequest.Params = make(map[string]string, len(c.Params))
				for _, param := range c.Params {
					routeRequest.Params[param.Key] = param.Value
				}
			}
			if len(routeRequest.Query) == 0 {
				routeRequest.Query = make(map[string][]string, len(c.Request.URL.Query()))
				for key, values := range c.Request.URL.Query() {
					routeRequest.Query[key] = append([]string(nil), values...)
				}
			}
			for name, values := range c.Request.Header {
				name = http.CanonicalHeaderKey(name)
				if len(values) > 0 && !slices.Contains(gatewayCredentialHeaders, name) {
					requestHeaders[name] = values[0]
				}
			}
			requestHeaders["Content-Type"] = c.GetHeader("Content-Type")
			requestHeaders["Accept"] = c.GetHeader("Accept")
			if common.NormalizedContentMediaType(c.GetHeader("Content-Type")) == gin.MIMEMultipartPOSTForm {
				if form, err := common.ParseMultipartFormReusable(c); err == nil {
					defer form.RemoveAll()
					for field, headers := range form.File {
						for index, header := range headers {
							files = append(files, map[string]any{"ref": pluginruntime.FileReference(field, index), "field": field, "filename": header.Filename, "mimeType": header.Header.Get("Content-Type"), "size": header.Size})
						}
					}
				}
			}
		}
		snapshot := routeRequest
		a.routeRequest = &snapshot
		a.requestHeaders = make(map[string]string, len(requestHeaders))
		maps.Copy(a.requestHeaders, requestHeaders)
		a.files = append(a.files[:0], files...)
	}
	ctx := routeRequest.JSValue()
	// Hooks never write into the request body, so the same object normalizes
	// to the same value on every hook call of this request.
	requestBody := routeRequest.RequestBody
	source, isObject := requestBody.(map[string]any)
	if a.requestBodyText != nil {
		// Driver hooks read the request body, so the engine parses the text
		// in place for each of them, members in order.
		requestBody = pluginruntime.RawJSON(a.requestBodyText)
	} else if isObject && a.hookRequestSource != nil && reflect.ValueOf(source).UnsafePointer() == reflect.ValueOf(a.hookRequestSource).UnsafePointer() {
		requestBody = a.hookRequestBody
	} else {
		if !isPlainJSONValue(requestBody, 0) {
			requestBody = jsonValue(requestBody)
		}
		if isObject {
			a.hookRequestSource, a.hookRequestBody = source, requestBody
		}
	}
	ctx["requestBody"] = requestBody
	ctx["requestHeaders"] = requestHeaders
	ctx["files"] = files
	ctx["action"] = info.Action
	ctx["originTaskId"] = info.OriginTaskID
	if info.TaskRelayInfo != nil && len(info.OriginTasks) > 0 {
		originTasks := make([]map[string]any, 0, len(info.OriginTasks))
		for _, ref := range info.OriginTasks {
			var data any
			if len(ref.Data) > 0 {
				if err := common.Unmarshal(ref.Data, &data); err != nil {
					data = nil
				}
			}
			entry := map[string]any{
				"taskId":         ref.TaskID,
				"upstreamTaskId": ref.UpstreamTaskID,
				"action":         ref.Action,
				"status":         ref.Status,
				"data":           data,
			}
			if len(ref.UsageFacts) > 0 {
				entry["usageFacts"] = ref.UsageFacts
			}
			originTasks = append(originTasks, entry)
		}
		ctx["originTasks"] = originTasks
	}
	ctx["publicTaskId"] = info.PublicTaskID
	ctx["model"] = info.OriginModelName
	ctx["upstreamModel"] = info.UpstreamModelName
	ctx["baseUrl"] = info.ChannelBaseUrl
	if err := a.applyUpstreamCredentials(ctx, info.ChannelType, info.ApiKey, info.ChannelSetting.Proxy); err != nil {
		ctx["authError"] = err.Error()
	}
	return ctx
}
