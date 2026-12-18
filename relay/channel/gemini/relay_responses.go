package gemini

import (
	"errors"
	"fmt"
	"net/http"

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
)

func GeminiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, apiErr := readGeminiResponseBody(c, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	logger.LogDebug(c, "Gemini responses response body: %s", responseBody)

	var geminiResponse dto.GeminiChatResponse
	if err := common.Unmarshal(responseBody, &geminiResponse); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	info.ObserveResponseModel(gjson.GetBytes(responseBody, "modelVersion").Str)
	observeGeminiCandidates(info, &geminiResponse, nil)
	if len(geminiResponse.Candidates) == 0 {
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			newAPIError := types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
			service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))
			if !helper.ClientRequestCanceled(c) {
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...),
				})
			}
			return &usage, nil
		}
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
		return nil, types.NewOpenAIError(
			errors.New("empty response from Gemini API"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
	}
	if reason := geminiAbnormalFinishReason(&geminiResponse); reason != "" && !geminiHasVisibleOutput(&geminiResponse) {
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_abnormal_finish=%s", reason))
		return nil, types.NewOpenAIError(fmt.Errorf("gemini stopped abnormally: finishReason=%s", reason), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	if !geminiHasGeneratedOutput(&geminiResponse) && !geminiHasGroundingQueries(&geminiResponse) && !info.PerformanceBusinessRejection && !geminiHasHiddenThinkingOutput(&geminiResponse) {
		return nil, helper.EmptyResponse()
	}
	var grounding geminiGroundingCounter
	grounding.observe(&geminiResponse)
	grounding.commit(info)
	countGeminiBillableFunctionCalls(info, &geminiResponse)

	usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

	convertResult, err := service.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &geminiResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responsesResp, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if responseID := helper.GetResponseID(c); responseID != "" {
		responsesResp.ID = responseID
	}
	responsesResp.Model = info.UpstreamModelName
	responsesResp.Usage = relayconvert.UsageFromChatUsage(&usage)

	responseBody, err = common.Marshal(responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return &usage, nil
}

func GeminiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatGemini, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		Created:            created,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	hostedBridge := relayconvert.NewGeminiHostedStreamBridge()
	var streamErr *types.NewAPIError
	wroteToClient := false
	hasWritten := func() bool {
		return wroteToClient || helper.HasWrittenStreamPayload(c) || (info != nil && info.SendResponseCount > 0)
	}

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); err != nil {
			if info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			return false
		}
		wroteToClient = true
		if info != nil {
			info.SendResponseCount++
		}
		return true
	}
	failResponsesStream := func(err error) bool {
		if !hasWritten() {
			return false
		}
		failureResults, handled := state.FailResponsesStream("server_error", err.Error(), "")
		if !handled {
			return false
		}
		for _, result := range failureResults {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return true
			}
			if !sendEvent(event) {
				return true
			}
		}
		return true
	}
	sendChunk := func(chunk *dto.GeminiChatResponse) bool {
		results, err := service.ConvertStreamResponseChunk(c, info, state, chunk)
		if err != nil {
			if failResponsesStream(err) {
				return false
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		for _, result := range results {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("expected OAI responses stream event, got %T", result.Value), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return false
			}
			if !sendEvent(event) {
				return false
			}
		}
		return true
	}

	usage, outcome, streamAPIError := geminiStreamHandlerWithOutcome(c, info, resp, func(_ string, geminiResponse *dto.GeminiChatResponse) bool {
		if geminiAbnormalFinishReason(geminiResponse) != "" && !geminiHasVisibleOutput(geminiResponse) {
			return true
		}
		if !hasWritten() && !geminiHasRenderablePart(geminiResponse) &&
			!(len(geminiResponse.Candidates) > 0 && (info.PerformanceBusinessRejection || geminiHasHiddenThinkingOutput(geminiResponse))) {
			return true
		}
		hostedBridge.Observe(geminiResponse)
		return sendChunk(geminiResponse)
	})
	if streamAPIError != nil {
		if hasWritten() && !info.TrafficFirstOutputTime.IsZero() {
			service.RecordPostOutputViolationError(info, streamAPIError)
			logger.LogError(c, common.LogText("gemini responses stream error after output was delivered, billing delivered usage: %s", streamAPIError.Error()))
			_ = failResponsesStream(streamAPIError)
			if info != nil && info.StreamStatus != nil && !info.StreamStatus.ResponseFailed() {
				info.StreamStatus.MarkFailed(string(streamAPIError.GetErrorCode()), "server_error", streamAPIError.StatusCode)
			}
			return usage, nil
		}
		if streamErr != nil {
			return nil, streamErr
		}
		return nil, streamAPIError
	}
	if info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		if info.StreamStatus.EndReason != relaycommon.StreamEndReasonClientGone {
			err := fmt.Errorf("gemini stream ended unexpectedly: %s", info.StreamStatus.Summary())
			if !hasWritten() {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			}
			info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
			failResponsesStream(err)
		} else if !hasWritten() {
			cancelErr := info.StreamStatus.EndError
			if cancelErr == nil && c != nil && c.Request != nil {
				cancelErr = c.Request.Context().Err()
			}
			if cancelErr == nil {
				cancelErr = errors.New("client closed request")
			}
			return nil, types.NewError(cancelErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		return usage, nil
	}
	if !isGeminiDownstreamStop(c, info) && outcome.abnormalFinishReason != "" {
		err := fmt.Errorf("gemini stream stopped abnormally: finishReason=%s", outcome.abnormalFinishReason)
		if !hasWritten() {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if info.StreamStatus != nil {
			info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
		}
		failResponsesStream(err)
		return usage, nil
	}
	if !isGeminiDownstreamStop(c, info) && !outcome.hasVisibleOutput && !outcome.hasGroundingOutput && !info.PerformanceBusinessRejection && !outcome.hasHiddenThinkingOutput {
		err := fmt.Errorf("gemini stream finished with empty visible output: finishReason=%s", outcome.lastFinishReason)
		if !hasWritten() {
			return nil, types.NewOpenAIError(err, types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
		}
		if info.StreamStatus != nil && !info.StreamStatus.ResponseFailed() {
			info.StreamStatus.MarkFailed(string(types.ErrorCodeEmptyResponse), "server_error", http.StatusInternalServerError)
		}
		failResponsesStream(err)
		return usage, nil
	}
	if !isGeminiDownstreamStop(c, info) && !hasWritten() && (info.PerformanceBusinessRejection || outcome.hasHiddenThinkingOutput) {
		syntheticReason := "MAX_TOKENS"
		if info.PerformanceBusinessRejection {
			syntheticReason = "SAFETY"
		}
		if !sendChunk(&dto.GeminiChatResponse{
			Candidates: []dto.GeminiChatCandidate{{FinishReason: &syntheticReason}},
		}) {
			if streamErr != nil && !hasWritten() {
				return nil, streamErr
			}
			return usage, nil
		}
	}
	if streamErr != nil {
		if hasWritten() {
			logger.LogError(c, common.LogText("gemini responses stream failed after output was delivered, billing delivered usage: %s", streamErr.Error()))
			_ = failResponsesStream(streamErr)
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.MarkFailed(string(streamErr.GetErrorCode()), "server_error", streamErr.StatusCode)
			}
			return usage, nil
		}
		return nil, streamErr
	}
	hostedEvents, err := hostedBridge.Finalize(state)
	if err != nil {
		if hasWritten() {
			logger.LogError(c, common.LogText("gemini responses hosted bridge finalize failed after output was delivered, billing delivered usage: %s", err.Error()))
			_ = failResponsesStream(err)
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
			}
			return usage, nil
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, event := range hostedEvents {
		if !sendEvent(event) {
			if hasWritten() {
				if streamErr != nil {
					logger.LogError(c, common.LogText("gemini responses send hosted event failed after output was delivered, billing delivered usage: %s", streamErr.Error()))
				}
				return usage, nil
			}
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
	}

	if usage != nil {
		state.SetUsage(usage)
	}
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if hasWritten() {
			logger.LogError(c, common.LogText("gemini responses finalize stream failed after output was delivered, billing delivered usage: %s", err.Error()))
			_ = failResponsesStream(err)
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
			}
			return usage, nil
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			typeErr := fmt.Errorf("expected OAI responses stream event, got %T", result.Value)
			if hasWritten() {
				logger.LogError(c, common.LogText("gemini responses unexpected final event after output was delivered, billing delivered usage: %s", typeErr.Error()))
				_ = failResponsesStream(typeErr)
				if info != nil && info.StreamStatus != nil {
					info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusInternalServerError)
				}
				return usage, nil
			}
			return nil, types.NewOpenAIError(typeErr, types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if !sendEvent(event) {
			if hasWritten() {
				if streamErr != nil {
					logger.LogError(c, common.LogText("gemini responses send final event failed after output was delivered, billing delivered usage: %s", streamErr.Error()))
				}
				return usage, nil
			}
			if streamErr != nil {
				return nil, streamErr
			}
			return usage, nil
		}
	}
	return usage, nil
}
