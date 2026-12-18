package openai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func isResponsesEventStreamContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}

func responsesHasHiddenReasoningOutput(resp *dto.OpenAIResponsesResponse, usage *dto.Usage, status, incompleteReason string) bool {
	checkUsage := func(u *dto.Usage) bool {
		if u == nil {
			return false
		}
		if u.CompletionTokenDetails.ReasoningTokens > 0 || u.ReasoningTokens > 0 {
			return true
		}
		if u.OutputTokensDetails != nil && u.OutputTokensDetails.ReasoningTokens > 0 {
			return true
		}
		return status == "incomplete" &&
			strings.EqualFold(strings.TrimSpace(incompleteReason), "max_output_tokens") &&
			(u.CompletionTokens > 0 || u.OutputTokens > 0)
	}
	if checkUsage(usage) {
		return true
	}
	if resp != nil {
		if incompleteReason == "" && resp.IncompleteDetails != nil {
			incompleteReason = resp.IncompleteDetails.Reason
		}
		if checkUsage(resp.Usage) {
			return true
		}
	}
	return false
}

func observeResponsesJSON(info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse, raw []byte) *types.NewAPIError {
	var status string
	if len(response.Status) > 0 {
		_ = common.Unmarshal(response.Status, &status)
	}
	switch status {
	case "failed", "cancelled", "canceled", "incomplete":
		info.HTTPResponseStatus()
	case "in_progress", "queued":
		return helper.EmptyResponse()
	}
	event := &dto.ResponsesStreamResponse{Type: "response." + status, Response: response}
	service.ObserveResponsesOutcome(info, event, raw)
	incompleteReason := ""
	if response.IncompleteDetails != nil {
		incompleteReason = response.IncompleteDetails.Reason
	}
	if responsesHaveOutput(info, response.Output) || info.PerformanceBusinessRejection || responsesHasHiddenReasoningOutput(response, response.Usage, status, incompleteReason) {
		if status == "failed" {
			service.RecordPostOutputViolationError(info, extractResponsesStreamError(event, raw))
		}
		return nil
	}
	if status == "failed" {
		return extractResponsesStreamError(event, raw)
	}
	if status == "cancelled" || status == "canceled" || status == "incomplete" {
		info.EmptyTerminal = true
		return nil
	}
	return helper.EmptyResponse()
}

func responsesItemHasOutput(info *relaycommon.RelayInfo, item *dto.ResponsesOutput) bool {
	if item.Type == dto.ResponsesOutputTypeImageGenerationCall {
		switch item.Status {
		case "failed", "cancelled", "canceled", "incomplete", "partial", "in_progress":
			return false
		}
		if strings.TrimSpace(item.Result) == "" {
			return false
		}
		info.ImageOutput = true
		return true
	}
	if strings.TrimSpace(item.Result) != "" || strings.TrimSpace(item.Name) != "" || strings.TrimSpace(item.ArgumentsString()) != "" || strings.TrimSpace(item.EncryptedContent) != "" {
		return true
	}
	switch item.Type {
	case "web_search_call", "file_search_call", "code_interpreter_call", "computer_call", "mcp_call", "mcp_list_tools", "mcp_approval_request":
		return item.Status == "completed" || len(item.Action) > 0 || len(item.Results) > 0 || len(item.Outputs) > 0
	}
	for _, content := range item.Content {
		if content.Type != "refusal" && strings.TrimSpace(content.Text) != "" {
			return true
		}
	}
	for _, part := range item.Summary {
		if strings.TrimSpace(part.Text) != "" {
			return true
		}
	}
	return false
}

func responsesHaveOutput(info *relaycommon.RelayInfo, items []dto.ResponsesOutput) bool {
	found := false
	for i := range items {
		if responsesItemHasOutput(info, &items[i]) {
			found = true
		}
	}
	return found
}

func observeResponsesOutput(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse, at time.Time) {
	if info.PerformanceBusinessRejection || event.Type == "response.refusal.delta" || event.Type == "response.refusal.done" {
		return
	}
	if event.Item != nil && responsesItemHasOutput(info, event.Item) || event.Response != nil && responsesHaveOutput(info, event.Response.Output) {
		info.MarkTrafficOutput(at)
	}
	if !info.TrafficFirstOutputTime.IsZero() {
		return
	}
	if part, ok := event.Part.(map[string]any); ok && part["type"] != "refusal" {
		if text, _ := part["text"].(string); strings.TrimSpace(text) != "" {
			info.MarkTrafficOutput(at)
		}
	}
	if strings.TrimSpace(event.Delta) != "" || event.Text != nil && strings.TrimSpace(*event.Text) != "" || event.Arguments != nil && strings.TrimSpace(*event.Arguments) != "" || event.Input != nil && strings.TrimSpace(*event.Input) != "" {
		info.MarkTrafficOutput(at)
	}
}

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 && isResponsesEventStreamContentType(resp.Header.Get("Content-Type")) {
		return OaiResponsesBufferedStreamHandler(c, info, resp)
	}
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}
	if oaiErr, statusCode := ExtractEmbeddedOpenAIError(responseBody, upstreamErrorFallbackStatus(resp)); oaiErr != nil {
		return nil, types.WithOpenAIError(*oaiErr, statusCode)
	}
	err := common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if failure := observeResponsesJSON(info, &responsesResponse, responseBody); failure != nil {
		return nil, failure
	}
	info.ObserveResponseModel(responsesResponse.Model)
	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", responsesResponse.CreatedAt)
	responseBody = ensureResponsesUsageReasoningDetails(responseBody, "usage")

	// 写入新的 response body；若上游在非流式分离上下文下已完成而客户端已断开，仍需结算已产生的用量。
	if !helper.ClientRequestCanceled(c) {
		service.IOCopyBytesGracefully(c, resp, responseBody)
	}

	// compute usage
	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, responsesResponse.Usage)

	// Upstream may omit usage, or report only input tokens. The body has already
	// been delivered, so estimate the missing counts from it instead of settling
	// a zero bill, the same way ResponsesUsageAccumulator.Finish does for the
	// stream.
	if usage.CompletionTokens == 0 || usage.PromptTokens == 0 {
		text := relayconvert.ExtractOutputTextFromResponses(&responsesResponse)
		if text != "" || usage.PromptTokens == 0 {
			fallback := service.ResponseText2Usage(c, text, info.GetUpstreamModelName(), info.GetEstimatePromptTokens())
			patchedPrompt := usage.PromptTokens == 0
			patchedCompletion := usage.CompletionTokens == 0
			if patchedPrompt {
				usage.PromptTokens = fallback.PromptTokens
			}
			if patchedCompletion {
				usage.CompletionTokens = fallback.CompletionTokens
			}
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			if usage.BillingUsage != nil {
				if patchedPrompt {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(usage.BillingUsage, usage.PromptTokens)
				}
				if patchedCompletion {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
				}
			}
		}
	}

	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range responsesResponse.Output {
		imageCounter.Observe(&responsesResponse.Output[i], &i)
	}
	imageCounter.Commit(info)

	return usage, nil
}

type bufferedResponsesStreamResult struct {
	finalResponse     *dto.OpenAIResponsesResponse
	terminalRaw       []byte
	terminalEventType string
	hadOutput         bool
	countedItemTools  bool
	imageCounter      *relaycommon.ImageGenerationCallCounter
}

func bufferedResponsesIdleTimeout() time.Duration {
	if constant.StreamingTimeout > 0 {
		return time.Duration(constant.StreamingTimeout) * time.Second
	}
	return 300 * time.Second
}

// collectBufferedResponsesStream drains an upstream Responses SSE stream into a
// single terminal OpenAIResponsesResponse, shared by native non-streaming
// /v1/responses and cross-protocol Chat/Claude/Gemini-via-Responses handlers.
func collectBufferedResponsesStream(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*bufferedResponsesStreamResult, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	if info != nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
		info.StreamStatus.RequireTerminal()
	}

	idleTimeout := bufferedResponsesIdleTimeout()
	var idleTimedOut atomic.Bool
	idleTimer := time.AfterFunc(idleTimeout, func() {
		idleTimedOut.Store(true)
		_ = resp.Body.Close()
	})
	defer idleTimer.Stop()

	accumulator := relayconvert.NewResponsesBufferedAccumulator()
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError
	var terminalRaw []byte
	var terminalEventType string
	receivedValidEvent := false
	countedItemTools := false

	scanner := helper.NewEventScanner(resp)
	for scanner.Scan() {
		idleTimer.Reset(idleTimeout)
		data := scanner.Text()
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
			}
			break
		}

		raw := common.StringToByteSlice(data)
		if oaiErr, statusCode := extractEmbeddedOpenAIErrorRaw(raw); oaiErr != nil {
			if statusCode < 400 || statusCode > 599 {
				statusCode = responsesErrorTypeHTTPStatus(oaiErr.Type)
			}
			streamErr = types.WithOpenAIError(*oaiErr, statusCode)
			break
		}

		var streamResp dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal buffered responses stream event: %s", err.Error()))
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			break
		}
		receivedValidEvent = true
		if info != nil {
			info.SetFirstResponseTime()
			observeResponsesOutput(info, &streamResp, time.Now())
			info.ReceivedResponseCount++
		}
		if streamResp.Response != nil && info != nil {
			info.ObserveResponseModel(streamResp.Response.Model)
		}
		if info != nil {
			service.ObserveResponsesOutcome(info, &streamResp, raw)
		}
		accumulator.ProcessEvent(&streamResp)
		switch streamResp.Type {
		case dto.ResponsesOutputTypeItemDone:
			if streamResp.Item != nil {
				switch streamResp.Item.Type {
				case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
					if info != nil {
						info.CountBillableToolCall(streamResp.Item.Type, streamResp.Item.Name)
					}
					countedItemTools = true
				case dto.ResponsesOutputTypeImageGenerationCall:
					imageCounter.Observe(streamResp.Item, streamResp.OutputIndex)
				}
			}
		case "response.completed", "response.done", "response.incomplete", "response.cancelled", "response.canceled":
			terminalEventType = streamResp.Type
			terminalRaw = append([]byte(nil), data...)
			finalResponse = streamResp.Response
			if streamResp.Type == "response.incomplete" || streamResp.Type == "response.cancelled" || streamResp.Type == "response.canceled" {
				if finalResponse == nil {
					finalResponse = &dto.OpenAIResponsesResponse{
						ID:        helper.GetResponseID(c),
						Object:    "response",
						CreatedAt: dto.IntValue(time.Now().Unix()),
						Model:     info.GetUpstreamModelName(),
					}
				}
				if len(finalResponse.Status) == 0 {
					if streamResp.Type == "response.incomplete" {
						finalResponse.Status = []byte(`"incomplete"`)
					} else {
						finalResponse.Status = []byte(`"cancelled"`)
					}
				}
			}
		case "error", "response.failed", "response.error":
			streamErr = extractResponsesStreamError(&streamResp, raw)
		}
		if streamErr != nil || finalResponse != nil {
			if finalResponse != nil && info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
			}
			break
		}
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if idleTimedOut.Load() {
		timeoutErr := fmt.Errorf("upstream responses stream idle timeout after %s", idleTimeout)
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, timeoutErr)
		}
		return nil, types.NewOpenAIError(timeoutErr, types.ErrorCodeReadResponseBodyFailed, http.StatusGatewayTimeout)
	}
	if err := scanner.Err(); err != nil {
		if helper.ClientRequestCanceled(c) || errors.Is(err, context.Canceled) {
			return nil, types.NewError(err, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry(), types.ErrOptionWithHideErrMsg("client closed request"))
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	if !receivedValidEvent {
		return nil, types.NewOpenAIError(errors.New("empty upstream responses stream"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
	}

	if finalResponse == nil {
		err := errors.New("upstream responses stream ended without a terminal response")
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, err)
			info.StreamStatus.MarkFailed("missing_response_terminal", "upstream_error", http.StatusBadGateway)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	hadOutput := len(finalResponse.Output) > 0
	accumulator.SupplementResponseOutput(finalResponse)
	respOutcome := info.StreamStatus.ResponseOutcome()
	incompleteReason := ""
	if finalResponse.IncompleteDetails != nil {
		incompleteReason = finalResponse.IncompleteDetails.Reason
	}
	if !responsesHaveOutput(info, finalResponse.Output) && !info.PerformanceBusinessRejection && !responsesHasHiddenReasoningOutput(finalResponse, finalResponse.Usage, respOutcome, incompleteReason) {
		if respOutcome == "completed" {
			return nil, helper.EmptyResponse()
		}
		info.EmptyTerminal = true
	}

	return &bufferedResponsesStreamResult{
		finalResponse:     finalResponse,
		terminalRaw:       terminalRaw,
		terminalEventType: terminalEventType,
		hadOutput:         hadOutput,
		countedItemTools:  countedItemTools,
		imageCounter:      imageCounter,
	}, nil
}

func commitBufferedResponsesTools(info *relaycommon.RelayInfo, collected *bufferedResponsesStreamResult, fallbackRaw []byte) {
	if info == nil || collected == nil || collected.finalResponse == nil {
		return
	}
	if !collected.countedItemTools {
		for _, output := range collected.finalResponse.Output {
			switch output.Type {
			case dto.BuildInCallWebSearchCall:
				info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
			case dto.BuildInCallFileSearchCall:
				info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
			case dto.BuildInCallFunctionCall:
				info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
			}
		}
	}
	if len(collected.terminalRaw) > 0 {
		info.ApplyVendorToolUsage(collected.terminalRaw)
	} else if len(fallbackRaw) > 0 {
		info.ApplyVendorToolUsage(fallbackRaw)
	}
	for i := range collected.finalResponse.Output {
		collected.imageCounter.Observe(&collected.finalResponse.Output[i], &i)
	}
	collected.imageCounter.Commit(info)
}

func writeBufferedJSONResponse(c *gin.Context, resp *http.Response, responseBody []byte) {
	if helper.ClientRequestCanceled(c) {
		return
	}
	jsonResp := *resp
	if resp.Header != nil {
		jsonResp.Header = resp.Header.Clone()
	} else {
		jsonResp.Header = make(http.Header)
	}
	jsonResp.Header.Set("Content-Type", "application/json")
	jsonResp.Header.Del("Transfer-Encoding")
	jsonResp.Header.Del("Content-Length")
	service.IOCopyBytesGracefully(c, &jsonResp, responseBody)
}

// OaiResponsesBufferedStreamHandler drains an upstream Responses SSE stream for
// a non-streaming /v1/responses request, collects the terminal OpenAI Responses
// object and its billing usage, and writes a valid JSON response to the client.
// Because the scanner reads resp.Body directly without binding to
// c.Request.Context().Done(), it preserves detached non-stream draining when a
// client disconnects mid-flight.
func OaiResponsesBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	collected, apiErr := collectBufferedResponsesStream(c, info, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	finalResponse := collected.finalResponse

	usage := &dto.Usage{}
	service.ApplyResponsesUsage(usage, finalResponse.Usage)
	if usage.CompletionTokens == 0 || usage.PromptTokens == 0 {
		text := relayconvert.ExtractOutputTextFromResponses(finalResponse)
		if text != "" || usage.PromptTokens == 0 {
			fallback := service.ResponseText2Usage(c, text, info.GetUpstreamModelName(), info.GetEstimatePromptTokens())
			patchedPrompt := usage.PromptTokens == 0
			patchedCompletion := usage.CompletionTokens == 0
			if patchedPrompt {
				usage.PromptTokens = fallback.PromptTokens
			}
			if patchedCompletion {
				usage.CompletionTokens = fallback.CompletionTokens
			}
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			if usage.BillingUsage != nil {
				if patchedPrompt {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(usage.BillingUsage, usage.PromptTokens)
				}
				if patchedCompletion {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
				}
			}
		}
	}

	var responseBody []byte
	if len(collected.terminalRaw) > 0 {
		if rawResp := gjson.GetBytes(collected.terminalRaw, "response"); rawResp.IsObject() {
			responseBody = []byte(rawResp.Raw)
			if collected.terminalEventType == "response.incomplete" && !gjson.GetBytes(responseBody, "status").Exists() {
				if patched, err := sjson.SetBytes(responseBody, "status", "incomplete"); err == nil {
					responseBody = patched
				}
			} else if (collected.terminalEventType == "response.cancelled" || collected.terminalEventType == "response.canceled") && !gjson.GetBytes(responseBody, "status").Exists() {
				if patched, err := sjson.SetBytes(responseBody, "status", "cancelled"); err == nil {
					responseBody = patched
				}
			}
			if !collected.hadOutput && len(finalResponse.Output) > 0 {
				if outputJSON, err := common.Marshal(finalResponse.Output); err == nil {
					if patched, err := sjson.SetRawBytes(responseBody, "output", outputJSON); err == nil {
						responseBody = patched
					} else {
						responseBody = nil
					}
				} else {
					responseBody = nil
				}
			}
		}
	}
	if len(responseBody) == 0 {
		var err error
		responseBody, err = common.Marshal(finalResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
		}
	}

	responseBody = rewriteSGLangResponsesCreatedAt(info, responseBody, "created_at", finalResponse.CreatedAt)
	responseBody = ensureResponsesUsageReasoningDetails(responseBody, "usage")

	commitBufferedResponsesTools(info, collected, responseBody)
	writeBufferedJSONResponse(c, resp, responseBody)

	return usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := service.NewResponsesUsageAccumulator(info)
	var lastParseErr error
	var streamErr *types.NewAPIError
	var upstreamFailure *types.NewAPIError

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		raw := common.StringToByteSlice(data)
		if oaiErr, statusCode := extractEmbeddedOpenAIErrorRaw(raw); oaiErr != nil {
			if statusCode < 400 || statusCode > 599 {
				statusCode = responsesErrorTypeHTTPStatus(oaiErr.Type)
			}
			errObj := types.WithOpenAIError(*oaiErr, statusCode)
			if info != nil && info.StreamStatus != nil {
				code := ""
				if oaiErr.Code != nil {
					code = fmt.Sprint(oaiErr.Code)
				}
				info.StreamStatus.MarkFailed(code, oaiErr.Type, errObj.StatusCode, oaiErr.Message)
			}
			if info.TrafficFirstOutputTime.IsZero() {
				streamErr = errObj
				sr.Stop(streamErr)
				return
			}
			logger.LogError(c, common.LogText("upstream responses stream returned embedded error after payload written: %s", errObj.Error()))
			service.RecordPostOutputViolationError(info, errObj)
			sr.Error(errObj)
			helper.WriteStreamError(c, types.RelayFormatOpenAIResponses, errObj)
			sr.Stop(nil)
			return
		}

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			lastParseErr = err
			sr.Error(err)
			return
		}
		if streamResponse.Type == "error" || streamResponse.Type == "response.failed" || streamResponse.Type == "response.error" {
			extracted := extractResponsesStreamError(&streamResponse, raw)
			upstreamFailure = extracted
			if !helper.HasWrittenStreamPayload(c) && info.SendResponseCount == 0 {
				streamErr = extracted
				sr.Stop(streamErr)
				return
			}
		}
		if streamResponse.Response != nil {
			data = string(rewriteSGLangResponsesCreatedAt(info, []byte(data), "response.created_at", streamResponse.Response.CreatedAt))
			data = string(ensureResponsesUsageReasoningDetails([]byte(data), "response.usage"))
		}
		observeResponsesOutput(info, &streamResponse, sr.ReceivedAt)
		accumulator.Observe(&streamResponse, common.StringToByteSlice(data))
		if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && info.StreamStatus.ResponseOutcome() == "completed" && !responsesHasHiddenReasoningOutput(streamResponse.Response, nil, "completed", "") {
			streamErr = helper.EmptyResponse()
			sr.Stop(streamErr)
			return
		}
		if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			sr.Stop(err)
			return
		}
		if info != nil {
			info.SendResponseCount++
		}
		if (streamResponse.Type == "response.completed" || streamResponse.Type == "response.done") &&
			streamResponse.Response != nil && info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted) {
			sr.Done()
		}
	})

	common.SetContextKey(c, constant.ContextKeyResponseStreamStatus, info.StreamStatus)
	info.StreamStatus.RequireTerminal()
	if streamErr != nil {
		return nil, streamErr
	}
	if !helper.HasWrittenStreamPayload(c) && (info == nil || info.SendResponseCount == 0) {
		if helper.ClientRequestCanceled(c) || (info != nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone) {
			var cancelErr error
			if info != nil && info.StreamStatus != nil && info.StreamStatus.EndError != nil {
				cancelErr = info.StreamStatus.EndError
			} else if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
				cancelErr = c.Request.Context().Err()
			} else {
				cancelErr = fmt.Errorf("client closed request")
			}
			return nil, types.NewError(cancelErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		if info != nil && info.StreamStatus != nil && info.StreamStatus.EndError != nil {
			return nil, types.NewOpenAIError(info.StreamStatus.EndError, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if lastParseErr != nil {
			return nil, types.NewOpenAIError(lastParseErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		return nil, types.NewOpenAIError(fmt.Errorf("empty upstream stream response"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
	}
	outcome := info.StreamStatus.OutcomeSnapshot()
	if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && outcome.EndReason != relaycommon.StreamEndReasonClientGone {
		if outcome.Response == relaycommon.ResponseOutcomeCompleted {
			finalUsage := accumulator.Finish()
			if responsesHasHiddenReasoningOutput(nil, finalUsage, string(outcome.Response), outcome.IncompleteReason) {
				return finalUsage, nil
			}
			return nil, helper.EmptyResponse()
		}
		if outcome.Response == relaycommon.ResponseOutcomeCancelled || outcome.Response == relaycommon.ResponseOutcomeIncomplete {
			finalUsage := accumulator.Finish()
			if !responsesHasHiddenReasoningOutput(nil, finalUsage, string(outcome.Response), outcome.IncompleteReason) {
				info.EmptyTerminal = true
			}
			return finalUsage, nil
		}
		if outcome.Response == relaycommon.ResponseOutcomeFailed {
			info.StreamErrorSent = true
			if upstreamFailure != nil {
				return nil, upstreamFailure
			}
		}
		return nil, helper.EmptyResponse()
	}
	if outcome.Response == relaycommon.ResponseOutcomeUnknown && !helper.ClientRequestCanceled(c) {
		info.StreamStatus.MarkFailed("missing_response_terminal", "server_error", http.StatusBadGateway)
		helper.WriteStreamError(c, types.RelayFormatOpenAIResponses, types.NewOpenAIError(errors.New("missing response terminal"), types.ErrorCodeBadResponse, http.StatusBadGateway))
	}
	if upstreamFailure != nil {
		service.RecordPostOutputViolationError(info, upstreamFailure)
	}
	return accumulator.Finish(), nil
}

func responsesErrorTypeHTTPStatus(errType string) int {
	switch errType {
	case "invalid_request_error":
		return http.StatusBadRequest
	case "rate_limit_error":
		return http.StatusTooManyRequests
	case "authentication_error":
		return http.StatusUnauthorized
	default:
		return http.StatusBadGateway
	}
}

func extractResponsesStreamError(event *dto.ResponsesStreamResponse, raw []byte) *types.NewAPIError {
	oaiErr, statusCode := service.ObserveResponsesFailure(nil, event, raw)
	if statusCode == 0 {
		statusCode = parseEmbeddedHTTPStatus(oaiErr.Code, gjson.GetBytes(raw, "code").Value())
	}
	if strings.TrimSpace(oaiErr.Message) == "" {
		oaiErr.Message = "upstream responses stream failed"
	}
	if statusCode < 400 || statusCode > 599 {
		statusCode = responsesErrorTypeHTTPStatus(oaiErr.Type)
	}
	return types.WithOpenAIError(oaiErr, statusCode)
}

// ensureResponsesUsageReasoningDetails copies a top-level usage.reasoning_tokens
// value into usage.output_tokens_details without re-serializing the body.
func ensureResponsesUsageReasoningDetails(payload []byte, usagePath string) []byte {
	usage := gjson.GetBytes(payload, usagePath)
	if !usage.Exists() {
		return payload
	}
	rt := usage.Get("reasoning_tokens").Int()
	if rt == 0 {
		rt = usage.Get("output_tokens_details.reasoning_tokens").Int()
	}
	if rt == 0 {
		return payload
	}
	detailsPath := usagePath + ".output_tokens_details.reasoning_tokens"
	if gjson.GetBytes(payload, detailsPath).Int() != 0 {
		return payload
	}
	patched, err := sjson.SetBytes(payload, detailsPath, rt)
	if err != nil {
		return payload
	}
	return patched
}

func rewriteSGLangResponsesCreatedAt(info *relaycommon.RelayInfo, payload []byte, path string, createdAt dto.IntValue) []byte {
	if info.GetChannelType() != constant.ChannelTypeSGLang {
		return payload
	}
	if !gjson.GetBytes(payload, path).Exists() {
		return payload
	}
	patched, err := sjson.SetBytes(payload, path, int(createdAt))
	if err != nil {
		return payload
	}
	return patched
}
