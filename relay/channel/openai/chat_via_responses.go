package openai

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func countResponsesOutputTools(info *relaycommon.RelayInfo, resp *dto.OpenAIResponsesResponse, rawBody []byte) {
	if info == nil || resp == nil {
		return
	}
	for _, output := range resp.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}
	info.ApplyVendorToolUsage(rawBody)

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	for i := range resp.Output {
		imageCounter.Observe(&resp.Output[i], &i)
	}
	imageCounter.Commit(info)
}

func OaiResponsesToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var responsesResp dto.OpenAIResponsesResponse
	body, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}

	if oaiErr, statusCode := ExtractEmbeddedOpenAIError(body, upstreamErrorFallbackStatus(resp)); oaiErr != nil {
		return nil, types.WithOpenAIError(*oaiErr, statusCode)
	}

	if err := common.Unmarshal(body, &responsesResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if failure := observeResponsesJSON(info, &responsesResp, body); failure != nil {
		return nil, failure
	}
	if info.EmptyTerminal {
		return nil, emptyConvertedTerminal()
	}
	info.ObserveResponseModel(responsesResp.Model)
	countResponsesOutputTools(info, &responsesResp, body)
	responseValue, usage, err := convertResponsesResponseForClient(c, info, &responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	if !helper.ClientRequestCanceled(c) {
		service.IOCopyBytesGracefully(c, resp, responseBody)
	}
	return usage, nil
}

func OaiResponsesToChatBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	collected, apiErr := collectBufferedResponsesStream(c, info, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	commitBufferedResponsesTools(info, collected, nil)

	if info.EmptyTerminal {
		return nil, emptyConvertedTerminal()
	}
	responseValue, usage, err := convertResponsesResponseForClient(c, info, collected.finalResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	writeBufferedJSONResponse(c, resp, responseBody)
	return usage, nil
}

// A cancelled or incomplete Responses turn cannot be represented by an
// empty successful Chat/Claude message. Do not submit that turn again.
func emptyConvertedTerminal() *types.NewAPIError {
	return types.NewOpenAIError(errors.New("upstream response ended without output"), types.ErrorCodeEmptyResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

// completeConvertedUsage fills missing prompt and/or completion tokens (and
// keeps any upstream BillingUsage synchronized) when a converted Chat/Responses
// payload omits usage altogether or reports only one side.
func completeConvertedUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, outputText string) (*dto.Usage, bool) {
	if usage == nil || (usage.PromptTokens <= 0 && usage.CompletionTokens <= 0 && usage.TotalTokens <= 0) {
		return service.ResponseText2Usage(c, outputText, info.UpstreamModelName, info.GetEstimatePromptTokens()), true
	}
	patchedPrompt := usage.PromptTokens <= 0
	patchedCompletion := usage.CompletionTokens <= 0 && outputText != ""
	if !patchedPrompt && !patchedCompletion {
		if usage.TotalTokens <= 0 {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			return usage, true
		}
		return usage, false
	}
	estimate := service.ResponseText2Usage(c, outputText, info.UpstreamModelName, info.GetEstimatePromptTokens())
	if patchedPrompt {
		usage.PromptTokens = estimate.PromptTokens
	}
	if patchedCompletion {
		usage.CompletionTokens = estimate.CompletionTokens
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	if usage.BillingUsage != nil {
		if patchedPrompt && usage.PromptTokens > 0 {
			usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(usage.BillingUsage, usage.PromptTokens)
		}
		if patchedCompletion && usage.CompletionTokens > 0 {
			usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
		}
	}
	return usage, true
}

func convertResponsesResponseForClient(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse) (any, *dto.Usage, error) {
	if responseID := helper.GetResponseID(c); responseID != "" {
		response.ID = responseID
	}

	usage := relayconvert.UsageFromResponsesUsage(response.Usage)
	if usage == nil || usage.TotalTokens == 0 || usage.PromptTokens <= 0 || usage.CompletionTokens <= 0 {
		text := relayconvert.ExtractOutputTextFromResponses(response)
		var modified bool
		usage, modified = completeConvertedUsage(c, info, usage, text)
		if modified {
			response.Usage = relayconvert.UsageFromChatUsage(usage)
		}
	}

	result, err := service.ConvertResponse(c, info, info.RelayFormat, response)
	if err != nil {
		return nil, nil, err
	}
	if result.Usage != nil && result.Usage.TotalTokens != 0 {
		if result.Usage.BillingUsage == nil && usage != nil && usage.BillingUsage != nil {
			result.Usage.BillingUsage = dto.CloneBillingUsage(usage.BillingUsage)
		}
		usage = result.Usage
	}
	return result.Value, usage, nil
}

func OaiResponsesToChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	responseId := helper.GetResponseID(c)
	createAt := time.Now().Unix()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAIResponses, info.RelayFormat, relayconvert.ResponseStreamOptions{
		ID:      responseId,
		Model:   info.UpstreamModelName,
		Created: createAt,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	streamErr := (*types.NewAPIError)(nil)
	// failedUsage records the usage reported by a response.failed / response.error event, if any.
	var failedUsage *dto.Usage
	var lastTerminalResp *dto.OpenAIResponsesResponse
	wroteToClient := false
	clientGone := false
	receivedEvent := false
	countedItemTools := false
	hasBillableToolCall := false
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	imageCommitted := false

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo == nil {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}

	hasWritten := func() bool {
		return wroteToClient || (info != nil && info.SendResponseCount > 0) || helper.HasWrittenStreamPayload(c)
	}

	clientCancelError := func() error {
		if info != nil && info.StreamStatus != nil && info.StreamStatus.EndError != nil {
			return info.StreamStatus.EndError
		}
		if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
			return c.Request.Context().Err()
		}
		return errors.New("client closed request")
	}

	// writeFailed stops the stream after any failed client write (including
	// non-context errors such as i/o timeout). Downstream write errors must not
	// become streamErr so already-delivered output settles normally.
	writeFailed := func(err error) bool {
		clientGone = true
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
		}
		logger.LogWarn(c, common.LogText("responses-to-chat client disconnected during stream: %v", err))
		return false
	}

	markWritten := func() {
		wroteToClient = true
		if info != nil {
			info.SendResponseCount++
		}
	}

	sendGeminiResponse := func(geminiResponse *dto.GeminiChatResponse) bool {
		if geminiResponse == nil {
			return true
		}
		geminiResponseStr, err := common.Marshal(geminiResponse)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		c.Render(-1, common.CustomEvent{Data: "data: " + string(geminiResponseStr)})
		if err := helper.FlushWriter(c); err != nil {
			return writeFailed(err)
		}
		helper.MarkStreamPayloadWritten(c)
		markWritten()
		return true
	}

	sendStreamResult := func(result relayconvert.ResponseResult) bool {
		switch value := result.Value.(type) {
		case dto.ChatCompletionsStreamResponse:
			if len(value.Choices) == 0 && value.Usage == nil {
				return true
			}
			if err := helper.ObjectData(c, &value); err != nil {
				return writeFailed(err)
			}
			markWritten()
			return true
		case *dto.ChatCompletionsStreamResponse:
			if value == nil || (len(value.Choices) == 0 && value.Usage == nil) {
				return true
			}
			if err := helper.ObjectData(c, value); err != nil {
				return writeFailed(err)
			}
			markWritten()
			return true
		case dto.ClaudeResponse:
			if err := helper.ClaudeData(c, value); err != nil {
				return writeFailed(err)
			}
			if value.Type != "ping" {
				markWritten()
			}
			return true
		case *dto.ClaudeResponse:
			if value == nil {
				return true
			}
			if err := helper.ClaudeData(c, *value); err != nil {
				return writeFailed(err)
			}
			if value.Type != "ping" {
				markWritten()
			}
			return true
		case dto.GeminiChatResponse:
			return sendGeminiResponse(&value)
		case *dto.GeminiChatResponse:
			return sendGeminiResponse(value)
		default:
			streamErr = types.NewOpenAIError(fmt.Errorf("unsupported converted stream response type %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamErr != nil {
			stopStream(sr, streamErr)
			return
		}

		raw := common.StringToByteSlice(data)
		if oaiErr, statusCode := extractEmbeddedOpenAIErrorRaw(raw); oaiErr != nil {
			if statusCode < 400 || statusCode > 599 {
				statusCode = responsesErrorTypeHTTPStatus(oaiErr.Type)
			}
			streamErr = types.WithOpenAIError(*oaiErr, statusCode)
			stopStream(sr, streamErr)
			return
		}

		var streamResp dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal responses stream event: %s", err.Error()))
			sr.Error(err)
			return
		}

		receivedEvent = true
		if streamResp.Response != nil {
			info.ObserveResponseModel(streamResp.Response.Model)
		}
		observeResponsesOutput(info, &streamResp, sr.ReceivedAt)
		service.ObserveResponsesOutcome(info, &streamResp, raw)
		switch streamResp.Type {
		case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			if streamResp.Response != nil {
				lastTerminalResp = streamResp.Response
			}
			if streamResp.Response != nil && !countedItemTools {
				for _, output := range streamResp.Response.Output {
					switch output.Type {
					case dto.BuildInCallWebSearchCall:
						info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
						hasBillableToolCall = true
					case dto.BuildInCallFileSearchCall:
						info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
						hasBillableToolCall = true
					case dto.BuildInCallFunctionCall:
						info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
						hasBillableToolCall = true
					}
				}
				countedItemTools = true
			}
			info.ApplyVendorToolUsage(common.StringToByteSlice(data))
			if !imageCommitted {
				if streamResp.Response != nil {
					for i := range streamResp.Response.Output {
						imageCounter.Observe(&streamResp.Response.Output[i], &i)
					}
				}
				imageCounter.Commit(info)
				imageCommitted = true
			}
		case dto.ResponsesOutputTypeItemDone:
			if streamResp.Item != nil {
				switch streamResp.Item.Type {
				case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
					info.CountBillableToolCall(streamResp.Item.Type, streamResp.Item.Name)
					countedItemTools = true
					hasBillableToolCall = true
				case dto.ResponsesOutputTypeImageGenerationCall:
					if !imageCommitted {
						imageCounter.Observe(streamResp.Item, streamResp.OutputIndex)
					}
				}
			}
		}

		if streamResp.Type == "error" || streamResp.Type == "response.error" || streamResp.Type == "response.failed" {
			if streamResp.Response != nil {
				failedUsage = streamResp.Response.Usage
			}
			streamErr = extractResponsesStreamError(&streamResp, raw)
			stopStream(sr, streamErr)
			return
		}

		results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResp)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		for _, result := range results {
			if !sendStreamResult(result) {
				stopStream(sr, streamErr)
				return
			}
		}
	})

	info.StreamStatus.RequireTerminal()

	isClientGone := clientGone || (info != nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone)

	hasBillableToolOrImage := func() bool {
		if imageCounter.Count() > 0 || hasBillableToolCall {
			return true
		}
		if info == nil || info.ResponsesUsageInfo == nil {
			return false
		}
		for _, tool := range info.ResponsesUsageInfo.BuiltInTools {
			if tool != nil && tool.CallCount > 0 {
				return true
			}
		}
		return false
	}

	if streamErr != nil {
		hasDeliveredBillableOutput := state.UsageText() != "" ||
			!info.TrafficFirstOutputTime.IsZero() ||
			hasBillableToolOrImage()
		if !hasWritten() || !hasDeliveredBillableOutput {
			if isClientGone && hasWritten() {
				if !imageCommitted {
					imageCounter.Commit(info)
					imageCommitted = true
				}
				usage, _ := completeConvertedUsage(c, info, state.Usage(), state.UsageText())
				state.SetUsage(usage)
				return usage, nil
			}
			return nil, streamErr
		}
		if !imageCommitted {
			imageCounter.Commit(info)
			imageCommitted = true
		}
		// The stream failed after billable output reached the client: bill the
		// delivered output (upstream usage when reported, otherwise the
		// estimate) and terminate the already-open SSE stream with a protocol
		// error frame instead of writing raw JSON via c.JSON.
		usage := relayconvert.UsageFromResponsesUsage(failedUsage)
		if usage == nil || usage.TotalTokens == 0 {
			usage = state.Usage()
		}
		if usage == nil || usage.TotalTokens == 0 {
			usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		} else if usage.CompletionTokens == 0 || usage.PromptTokens == 0 {
			// As in the native Responses accumulator, reported usage that
			// omits the output or the prompt is completed from the estimate of
			// the delivered output and the prompt.
			estimate := service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			patchedCompletion := usage.CompletionTokens == 0
			patchedPrompt := usage.PromptTokens == 0
			if patchedCompletion {
				usage.CompletionTokens = estimate.CompletionTokens
			}
			if patchedPrompt {
				usage.PromptTokens = estimate.PromptTokens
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
		if info.StreamStatus != nil {
			info.StreamStatus.MarkFailed(string(streamErr.GetErrorCode()), streamErr.ToOpenAIError().Type, streamErr.StatusCode, streamErr.Error())
		}
		service.RecordPostOutputViolationError(info, streamErr)
		logger.LogError(c, common.LogText("responses stream failed after output was delivered, billing the delivered output: %s", streamErr.Error()))
		if !isClientGone {
			streamErr.SetMessage(common.MessageWithRequestId(streamErr.Error(), c.GetString(common.RequestIdKey)))
			upstreamURLs := common.UpstreamAddresses(c)
			if info.RelayFormat == types.RelayFormatClaude {
				_ = helper.ClaudeData(c, dto.ClaudeResponse{
					Type:  "error",
					Error: streamErr.ToClaudeError(upstreamURLs...),
				})
			} else {
				_ = helper.ObjectData(c, gin.H{"error": streamErr.ToOpenAIError(upstreamURLs...)})
				helper.Done(c)
			}
		}
		return usage, nil
	}

	currentStreamUsage := func() *dto.Usage {
		usage := state.Usage()
		if (usage == nil || (usage.PromptTokens <= 0 && usage.CompletionTokens <= 0 && usage.TotalTokens <= 0)) &&
			lastTerminalResp != nil && lastTerminalResp.Usage != nil {
			return relayconvert.UsageFromResponsesUsage(lastTerminalResp.Usage)
		}
		return usage
	}

	outcome := info.StreamStatus.OutcomeSnapshot()
	if !isClientGone && info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !hasBillableToolOrImage() && state.UsageText() == "" &&
		!responsesHasHiddenReasoningOutput(lastTerminalResp, state.Usage(), string(outcome.Response), outcome.IncompleteReason) {
		switch outcome.Response {
		case relaycommon.ResponseOutcomeCancelled, relaycommon.ResponseOutcomeIncomplete:
			return nil, emptyConvertedTerminal()
		}
		return nil, helper.EmptyResponse()
	}
	resolveDeliveredUsage := func() *dto.Usage {
		if !imageCommitted {
			imageCounter.Commit(info)
			imageCommitted = true
		}
		usage, _ := completeConvertedUsage(c, info, currentStreamUsage(), state.UsageText())
		state.SetUsage(usage)
		return usage
	}

	if info != nil && info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		if info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone {
			if !hasWritten() {
				return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
			}
			return resolveDeliveredUsage(), nil
		}
		endErr := fmt.Errorf("responses-to-chat stream ended unexpectedly: %s", info.StreamStatus.Summary())
		if !hasWritten() {
			return nil, types.NewOpenAIError(endErr, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusBadGateway)
		logger.LogError(c, common.LogText("responses-to-chat stream ended unexpectedly after output was delivered, billing the delivered output: %s", endErr.Error()))
		if !isClientGone {
			protocolErr := types.NewOpenAIError(endErr, types.ErrorCodeBadResponse, http.StatusBadGateway)
			protocolErr.SetMessage(common.MessageWithRequestId(protocolErr.Error(), c.GetString(common.RequestIdKey)))
			upstreamURLs := common.UpstreamAddresses(c)
			if info.RelayFormat == types.RelayFormatClaude {
				_ = helper.ClaudeData(c, dto.ClaudeResponse{
					Type:  "error",
					Error: protocolErr.ToClaudeError(upstreamURLs...),
				})
			} else {
				_ = helper.ObjectData(c, gin.H{"error": protocolErr.ToOpenAIError(upstreamURLs...)})
			}
		}
		return resolveDeliveredUsage(), nil
	}

	if !hasWritten() {
		if isClientGone || helper.ClientRequestCanceled(c) {
			return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		if !receivedEvent {
			return nil, types.NewOpenAIError(errors.New("empty upstream responses stream"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
		}
	}

	if !imageCommitted {
		imageCounter.Commit(info)
		imageCommitted = true
	}

	usage, _ := completeConvertedUsage(c, info, currentStreamUsage(), state.UsageText())
	if usage != nil {
		state.SetUsage(usage)
	}
	if isClientGone {
		return usage, nil
	}

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil {
		info.ClaudeConvertInfo.Usage = usage
	}
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if hasWritten() {
			logger.LogError(c, common.LogText("responses-to-chat finalize stream failed after output was delivered, billing the delivered output: %s", err.Error()))
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
			}
			return usage, nil
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		if !sendStreamResult(result) {
			if hasWritten() {
				return usage, nil
			}
			if clientGone {
				return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
			}
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI && info.ShouldIncludeUsage && usage != nil {
		if err := helper.ObjectData(c, helper.GenerateFinalUsageResponse(responseId, createAt, info.UpstreamModelName, *usage)); err != nil {
			writeFailed(err)
			if hasWritten() {
				return usage, nil
			}
			return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		helper.Done(c)
	}
	return usage, nil
}
