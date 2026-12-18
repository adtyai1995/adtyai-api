package claude

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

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

func ClaudeResponsesStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:                 responseID,
		Model:              info.UpstreamModelName,
		Created:            created,
		EmitSequenceNumber: true,
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	hostedBridge := relayconvert.NewClaudeHostedStreamBridge()

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   responseID,
		Created:      created,
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var streamErr *types.NewAPIError
	// streamFailed means a Responses-native terminal error was sent successfully.
	// In that case the scanner stops without a transport error and the partial
	// upstream usage remains billable.
	streamFailed := false

	var clientGone bool
	wroteToClient := false
	receivedEvent := false
	sendResponsesEvent := func(eventType string, payload dto.ResponsesStreamResponse) bool {
		payload.Type = eventType
		data, err := common.Marshal(payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventType}, string(data)); err != nil {
			clientGone = true
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			logger.LogWarn(c, common.LogText("Claude responses client disconnected during stream: %v", err))
			return false
		}
		wroteToClient = true
		if info != nil {
			info.SendResponseCount++
		}
		return true
	}
	sendResult := func(result relayconvert.ResponseResult) bool {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			streamErr = types.NewOpenAIError(
				fmt.Errorf("expected OpenAI Responses stream event, got %T", result.Value),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
			return false
		}
		return sendResponsesEvent(event.Type, event.Payload)
	}
	failResponsesStream := func(err error) bool {
		if !wroteToClient {
			return false
		}
		failureResults, handled := state.FailResponsesStream("server_error", err.Error(), "")
		if !handled {
			return false
		}
		for _, result := range failureResults {
			if !sendResult(result) {
				return true
			}
		}
		streamFailed = true
		return true
	}

	stopStream := func(sr *helper.StreamResult, err *types.NewAPIError) {
		// Avoid boxing a typed-nil *types.NewAPIError into a non-nil error interface (R10-012).
		if err == nil {
			sr.Stop(nil)
			return
		}
		sr.Stop(err)
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		receivedEvent = true
		var claudeResponse dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(data, &claudeResponse); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal Claude stream event: %s", err.Error()))
			if failResponsesStream(err) {
				// A nil streamErr here is intentional: the protocol-level failure
				// event was delivered, so only the scanner needs to stop.
				stopStream(sr, streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		if failure := claudeFailure(&claudeResponse, common.StringToByteSlice(data)); failure != nil {
			sr.Error(failure)
			if !info.TrafficFirstOutputTime.IsZero() && failResponsesStream(failure) {
				service.RecordPostOutputViolationError(info, failure)
				sr.Stop(nil)
				return
			}
			streamErr = failure
			sr.Stop(nil)
			return
		}

		if claudeResponse.StopReason != "" {
			claudeInfo.StopReason = strings.TrimSpace(claudeResponse.StopReason)
			maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
		}
		if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			if strings.TrimSpace(*claudeResponse.Delta.StopReason) != "" {
				claudeInfo.StopReason = strings.TrimSpace(*claudeResponse.Delta.StopReason)
			}
			maybeMarkClaudeRefusal(c, info, *claudeResponse.Delta.StopReason)
		}
		if claudeStreamContent(&claudeResponse) {
			if claudeResponse.ContentBlock != nil && claudeResponse.ContentBlock.Type == "image" {
				info.ImageOutput = true
			}
			info.MarkTrafficOutput(sr.ReceivedAt)
		}
		if claudeResponse.Type == "message_stop" {
			if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !HasHiddenThinkingOutput(claudeInfo) {
				streamErr = helper.EmptyResponse()
				sr.Stop(streamErr)
				return
			}
			info.StreamStatus.MarkCompleted()
		}
		if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
			info.ObserveResponseModel(claudeResponse.Message.Model)
		}
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
		countClaudeStreamBillableTools(info, &claudeResponse)
		hostedEvents, consumed, err := hostedBridge.Convert(&claudeResponse, state)
		if err != nil {
			if failResponsesStream(err) {
				stopStream(sr, streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		for _, event := range hostedEvents {
			if !sendResponsesEvent(event.Type, event.Payload) {
				stopStream(sr, streamErr)
				return
			}
		}
		if consumed {
			return
		}

		results, err := service.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if err != nil {
			if failResponsesStream(err) {
				stopStream(sr, streamErr)
				return
			}
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			stopStream(sr, streamErr)
			return
		}
		for _, result := range results {
			if !sendResult(result) {
				stopStream(sr, streamErr)
				return
			}
		}
	})
	if info != nil && info.StreamStatus != nil {
		info.StreamStatus.RequireTerminal()
	}
	hasWritten := func() bool {
		return wroteToClient || (info != nil && info.SendResponseCount > 0)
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
	if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !HasHiddenThinkingOutput(claudeInfo) && !clientGone {
		if streamErr != nil {
			return nil, streamErr
		}
		return nil, helper.EmptyResponse()
	}
	if (clientGone || streamErr != nil) && hasWritten() {
		if streamErr != nil {
			service.RecordPostOutputViolationError(info, streamErr)
		}
		HandleStreamFinalResponse(c, info, claudeInfo)
		return claudeInfo.Usage, nil
	}
	if clientGone {
		return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if streamFailed {
		// The failure event is already delivered, but the output streamed before
		// it reached the client and stays billable. Run the same estimate-and-
		// finalize path as a normal terminal so the missing output_tokens frame
		// is not billed as zero. It only rewrites usage, never the response.
		HandleStreamFinalResponse(c, info, claudeInfo)
		return claudeInfo.Usage, nil
	}
	if info != nil && info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		if info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone {
			if !hasWritten() {
				return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
			}
			HandleStreamFinalResponse(c, info, claudeInfo)
			return claudeInfo.Usage, nil
		}
		err := fmt.Errorf("claude stream ended unexpectedly: %s", info.StreamStatus.Summary())
		if !hasWritten() {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "server_error", http.StatusBadGateway)
		failResponsesStream(err)
		HandleStreamFinalResponse(c, info, claudeInfo)
		return claudeInfo.Usage, nil
	}
	if !hasWritten() && (!receivedEvent || (claudeInfo.ResponseText.Len() == 0 && !claudeInfo.Done && claudeInfo.ToolUseCount == 0)) {
		if helper.ClientRequestCanceled(c) {
			return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		return nil, types.NewOpenAIError(errors.New("empty upstream stream response"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	HandleStreamFinalResponse(c, info, claudeInfo)
	openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
	state.SetUsage(&openAIUsage)
	finalResults, err := service.FinalizeStreamResponse(c, info, state)
	if err != nil {
		if failResponsesStream(err) || hasWritten() {
			return claudeInfo.Usage, nil
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		if !sendResult(result) {
			if hasWritten() {
				return claudeInfo.Usage, nil
			}
			if clientGone {
				return nil, types.NewError(clientCancelError(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
			}
			return nil, streamErr
		}
	}
	return claudeInfo.Usage, nil
}
