package openai

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/tokenkit"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func clampNonNegativeUsage(usage *dto.Usage) bool {
	if usage == nil {
		return false
	}
	changed := false
	clamp := func(v *int) {
		if *v < 0 {
			*v = 0
			changed = true
		}
	}
	clampInput := func(d *dto.InputTokenDetails) {
		if d == nil {
			return
		}
		clamp(&d.CachedTokens)
		clamp(&d.CachedCreationTokens)
		clamp(&d.CacheWriteTokens)
		clamp(&d.CacheCreationInputTokens)
		clamp(&d.TextTokens)
		clamp(&d.AudioTokens)
		clamp(&d.ImageTokens)
		if d.CacheWriteTokensDetails != nil {
			clamp(&d.CacheWriteTokensDetails.TTL30mTokens)
			clamp(&d.CacheWriteTokensDetails.TTL12hTokens)
		}
	}
	clampOutput := func(d *dto.OutputTokenDetails) {
		if d == nil {
			return
		}
		clamp(&d.TextTokens)
		clamp(&d.AudioTokens)
		clamp(&d.ImageTokens)
		clamp(&d.ReasoningTokens)
	}
	clamp(&usage.PromptTokens)
	clamp(&usage.CompletionTokens)
	clamp(&usage.TotalTokens)
	clamp(&usage.PromptCacheHitTokens)
	clamp(&usage.InputTokens)
	clamp(&usage.OutputTokens)
	clamp(&usage.ReasoningTokens)
	clamp(&usage.ClaudeCacheCreation5mTokens)
	clamp(&usage.ClaudeCacheCreation1hTokens)
	clampInput(&usage.PromptTokensDetails)
	clampOutput(&usage.CompletionTokenDetails)
	clampInput(usage.InputTokensDetails)
	clampOutput(usage.OutputTokensDetails)
	if usage.BillingUsage != nil {
		sanitized := dto.SanitizeBillingUsage(usage.BillingUsage)
		if sanitized == nil {
			changed = true
		}
		usage.BillingUsage = sanitized
	}
	return changed
}

func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	return sendStreamResponse(c, info, data, nil, forceFormat, thinkToContent)
}

// HandleStreamResponse formats and emits one OpenAI stream chunk while avoiding
// redundant JSON unmarshaling when the caller already holds a parsed response
// struct. Pass rawData for verbatim OpenAI passthrough when forceFormat and
// thinkToContent are disabled.
func HandleStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, rawData string, parsed *dto.ChatCompletionsStreamResponse, forceFormat bool, thinkToContent bool) error {
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if rawData == "" && parsed == nil {
			return nil
		}
		if err := sendStreamResponse(c, info, rawData, parsed, forceFormat, thinkToContent); err != nil {
			return err
		}
		if info != nil {
			info.SendResponseCount++
		}
		return nil
	case types.RelayFormatClaude:
		return handleClaudeFormatParsed(c, rawData, parsed, info)
	case types.RelayFormatGemini:
		return handleGeminiFormatParsed(c, rawData, parsed, info)
	}
	return nil
}

// HandleFinalStreamResponse emits closing events for a parsed final stream
// chunk without an extra marshal->unmarshal round trip.
func HandleFinalStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, rawData string, parsed *dto.ChatCompletionsStreamResponse,
	responseId string, createAt int64, model string, systemFingerprint string,
	usage *dto.Usage, containStreamUsage bool) {
	if info.RelayFormat == types.RelayFormatOpenAI {
		HandleFinalResponse(c, info, rawData, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)
		return
	}
	streamResponse := parsed
	if streamResponse == nil {
		if rawData == "" {
			return
		}
		var decoded dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(rawData), &decoded); err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			return
		}
		streamResponse = &decoded
	}
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		info.EnsureClaudeConvertInfo().Usage = dto.MergeUsageNonZero(info.EnsureClaudeConvertInfo().Usage, usage)
		prevCount := 0
		if info != nil {
			prevCount = info.SendResponseCount
			info.SendResponseCount++
		}
		result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, streamResponse)
		if err != nil {
			if info != nil {
				info.SendResponseCount = prevCount
			}
			common.SysLog(common.LogText("error converting Claude stream response: %s", err.Error()))
			return
		}
		claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
		if !ok {
			if info != nil {
				info.SendResponseCount = prevCount
			}
			common.SysLog(common.LogText("expected Claude stream responses, got %T", result.Value))
			return
		}
		wrote := false
		for _, resp := range claudeResponses {
			if resp == nil {
				continue
			}
			if err := helper.ClaudeData(c, *resp); err == nil && resp.Type != "ping" {
				wrote = true
			}
		}
		if info != nil && (!wrote || !helper.HasWrittenStreamPayload(c)) {
			info.SendResponseCount = prevCount
		}
		state, serr := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatClaude, relayconvert.ResponseStreamOptions{
			ID:      streamResponse.Id,
			Model:   streamResponse.Model,
			Created: streamResponse.Created,
		})
		if serr != nil {
			common.SysLog(common.LogText("error creating Claude stream state: %s", serr.Error()))
			return
		}
		state.SetUsage(usage)
		finalResults, ferr := service.FinalizeStreamResponse(c, info, state)
		if ferr != nil {
			common.SysLog(common.LogText("error finalizing Claude stream response: %s", ferr.Error()))
			return
		}
		for _, resp := range finalResults {
			if cr, ok := resp.Value.(*dto.ClaudeResponse); ok && cr != nil {
				_ = helper.ClaudeData(c, *cr)
			}
		}
	case types.RelayFormatGemini:
		state, err := chatToGeminiStreamState(info, streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error creating Gemini stream state: %s", err.Error()))
			return
		}
		state.SetUsage(usage)
		results, err := service.ConvertStreamResponseChunk(c, info, state, streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error converting final Gemini stream response: %s", err.Error()))
			return
		}
		if err := sendGeminiStreamResults(c, info, results); err != nil {
			common.SysLog(common.LogText("error sending final Gemini stream response: %s", err.Error()))
			return
		}
		results, err = service.FinalizeStreamResponse(c, info, state)
		if err != nil {
			common.SysLog(common.LogText("error finalizing Gemini stream response: %s", err.Error()))
			return
		}
		if err := sendGeminiStreamResults(c, info, results); err != nil {
			common.SysLog(common.LogText("error sending finalized Gemini stream response: %s", err.Error()))
		}
	}
}

func handleClaudeFormatParsed(c *gin.Context, rawData string, parsed *dto.ChatCompletionsStreamResponse, info *relaycommon.RelayInfo) error {
	streamResponse := parsed
	if streamResponse == nil {
		var decoded dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(rawData), &decoded); err != nil {
			return err
		}
		streamResponse = &decoded
	}
	prevCount := 0
	if info != nil {
		prevCount = info.SendResponseCount
		info.SendResponseCount++
	}
	result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, streamResponse)
	if err != nil {
		if info != nil {
			info.SendResponseCount = prevCount
		}
		return err
	}
	claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
	if !ok {
		if info != nil {
			info.SendResponseCount = prevCount
		}
		return fmt.Errorf("expected Claude stream responses, got %T", result.Value)
	}
	wrote := false
	for _, resp := range claudeResponses {
		if resp == nil {
			continue
		}
		if err := helper.ClaudeData(c, *resp); err != nil {
			if info != nil && (!wrote || !helper.HasWrittenStreamPayload(c)) {
				info.SendResponseCount = prevCount
			}
			return wrapStreamWriteError(err)
		}
		if resp.Type != "ping" {
			wrote = true
		}
	}
	if info != nil && (!wrote || !helper.HasWrittenStreamPayload(c)) {
		info.SendResponseCount = prevCount
	}
	return nil
}

func handleGeminiFormatParsed(c *gin.Context, rawData string, parsed *dto.ChatCompletionsStreamResponse, info *relaycommon.RelayInfo) error {
	streamResponse := parsed
	if streamResponse == nil {
		var decoded dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(rawData), &decoded); err != nil {
			logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
			return err
		}
		streamResponse = &decoded
	}
	state, err := chatToGeminiStreamState(info, streamResponse)
	if err != nil {
		return err
	}
	results, err := service.ConvertStreamResponseChunk(c, info, state, streamResponse)
	if err != nil {
		return err
	}
	return sendGeminiStreamResults(c, info, results)
}

func sendStreamResponse(c *gin.Context, info *relaycommon.RelayInfo, data string, parsed *dto.ChatCompletionsStreamResponse, forceFormat bool, thinkToContent bool) error {
	if data == "" && parsed == nil {
		return nil
	}

	if !forceFormat && !thinkToContent {
		if data != "" {
			return wrapStreamWriteError(helper.StringData(c, data))
		}
		return wrapStreamWriteError(helper.ObjectData(c, *parsed))
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if parsed != nil {
		if thinkToContent {
			lastStreamResponse = *parsed.Copy()
		} else {
			return wrapStreamWriteError(helper.ObjectData(c, *parsed))
		}
	} else {
		if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
			return err
		}
		if !thinkToContent {
			return wrapStreamWriteError(helper.ObjectData(c, lastStreamResponse))
		}
	}

	for i := range lastStreamResponse.Choices {
		choice := &lastStreamResponse.Choices[i]
		reasoning := choice.Delta.GetReasoningContent()
		content := choice.Delta.GetContentString()
		var converted strings.Builder
		if reasoning != "" {
			if info.ThinkingOpenByChoice == nil {
				info.ThinkingOpenByChoice = make(map[int]bool)
			}
			if !info.ThinkingOpenByChoice[choice.Index] {
				converted.WriteString("<think>\n")
			}
			converted.WriteString(reasoning)
			info.ThinkingOpenByChoice[choice.Index] = true
		}
		finished := choice.FinishReason != nil && *choice.FinishReason != ""
		if info.ThinkingOpenByChoice[choice.Index] && (content != "" || len(choice.Delta.ToolCalls) > 0 || finished) {
			converted.WriteString("\n</think>\n")
			delete(info.ThinkingOpenByChoice, choice.Index)
		}
		converted.WriteString(content)
		if converted.Len() > 0 {
			choice.Delta.SetContentString(converted.String())
		}
		choice.Delta.ReasoningContent = nil
		choice.Delta.Reasoning = nil
	}

	return wrapStreamWriteError(helper.ObjectData(c, lastStreamResponse))
}

func parseEmbeddedHTTPStatus(candidates ...any) int {
	for _, candidate := range candidates {
		switch v := candidate.(type) {
		case int:
			if v >= 400 && v <= 599 {
				return v
			}
		case int64:
			if v >= 400 && v <= 599 {
				return int(v)
			}
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v && v >= 400 && v <= 599 {
				return int(v)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n >= 400 && n <= 599 {
				return n
			}
		}
	}
	return 0
}

func hasNonEmptyErrorCode(code any) bool {
	if code == nil {
		return false
	}
	if s, ok := code.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return true
}

func upstreamErrorFallbackStatus(resp *http.Response) int {
	if resp != nil && resp.StatusCode >= http.StatusBadRequest && resp.StatusCode <= 599 {
		return resp.StatusCode
	}
	return http.StatusBadGateway
}

func extractEmbeddedOpenAIErrorRaw(raw []byte) (*types.OpenAIError, int) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !bytes.Contains(trimmed, []byte(`"error"`)) {
		return nil, 0
	}
	var payload struct {
		Status     any `json:"status"`
		StatusCode any `json:"status_code"`
		Code       any `json:"code"`
		Error      any `json:"error"`
	}
	if err := common.Unmarshal(trimmed, &payload); err != nil || payload.Error == nil {
		return nil, 0
	}
	if s, ok := payload.Error.(string); ok && strings.TrimSpace(s) == "" {
		return nil, 0
	}
	oaiErr := dto.GetOpenAIError(payload.Error)
	if oaiErr == nil || (strings.TrimSpace(oaiErr.Type) == "" && strings.TrimSpace(oaiErr.Message) == "" && !hasNonEmptyErrorCode(oaiErr.Code)) {
		return nil, 0
	}
	var statusCode int
	if errMap, ok := payload.Error.(map[string]any); ok {
		statusCode = parseEmbeddedHTTPStatus(errMap["status_code"], errMap["status"], errMap["code"], payload.StatusCode, payload.Status, payload.Code)
	} else {
		statusCode = parseEmbeddedHTTPStatus(oaiErr.Code, payload.StatusCode, payload.Status, payload.Code)
	}
	return oaiErr, statusCode
}

// ExtractEmbeddedOpenAIError inspects a JSON payload (such as an HTTP 200 body
// or SSE data frame) for a non-empty embedded OpenAI "error" field and resolves
// the HTTP status code from any embedded 4xx/5xx status/code or fallbackStatus
// (defaulting to 502 Bad Gateway).
func ExtractEmbeddedOpenAIError(raw []byte, fallbackStatus int) (*types.OpenAIError, int) {
	oaiErr, statusCode := extractEmbeddedOpenAIErrorRaw(raw)
	if oaiErr == nil {
		return nil, 0
	}
	if statusCode == 0 {
		if fallbackStatus >= 400 && fallbackStatus <= 599 {
			statusCode = fallbackStatus
		} else {
			statusCode = http.StatusBadGateway
		}
	}
	return oaiErr, statusCode
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid response or response body"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var lastStreamData string
	var lastParsedFrame *dto.ChatCompletionsStreamResponse
	var secondLastStreamData string // 保留倒数第二个stream data；部分兼容网关把完整usage放在倒数第二个事件
	var lastUsageFrame string       // 记录最近携带非零 usage 的事件，供后置厂商缓存字段提取
	var receivedValidFrame bool
	terminals := make(relaycommon.CandidateTerminals)
	lengthFinishedCandidates := make(map[int64]struct{})
	seenStreamToolCalls := make(map[string]struct{})
	var streamFunctionCallNames []string
	var streamErr *types.NewAPIError
	var embeddedErrStopped bool

	// OpenAI format forwards every frame the moment it is read. The one
	// exception is a usage-only chunk (usage present, choices empty) when the
	// client's own stream_options did not ask for usage: the gateway requested
	// that chunk itself (ForceStreamOption), so it is billed but not delivered.
	// Frames that carry choices are always delivered, including a terminal
	// finish_reason/tool_calls frame with piggybacked usage. Claude/Gemini
	// conversions keep the lag-by-one path because HandleFinalResponse needs
	// the unsent terminal frame for their closing events.
	directForward := info.RelayFormat == types.RelayFormatOpenAI

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if !directForward && lastStreamData != "" {
			if err := HandleStreamResponse(c, info, lastStreamData, lastParsedFrame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
				common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
				if isStreamWriteError(err) || helper.ClientRequestCanceled(c) {
					if info != nil && info.StreamStatus != nil {
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
					}
					sr.Stop(err)
					return
				}
				sr.Error(err)
			}
		}
		if len(data) > 0 {
			if oaiErr, statusCode := ExtractEmbeddedOpenAIError(common.StringToByteSlice(data), http.StatusBadGateway); oaiErr != nil {
				if info.TrafficFirstOutputTime.IsZero() || !helper.HasWrittenStreamPayload(c) && info.SendResponseCount == 0 {
					streamErr = types.WithOpenAIError(*oaiErr, statusCode)
					sr.Stop(streamErr)
					return
				}
				embeddedErr := types.WithOpenAIError(*oaiErr, statusCode)
				logger.LogError(c, common.LogText("upstream stream returned embedded error after payload written: %s", embeddedErr.Error()))
				service.RecordPostOutputViolationError(info, embeddedErr)
				sr.Error(embeddedErr)
				helper.WriteStreamError(c, info.RelayFormat, embeddedErr)
				embeddedErrStopped = true
				sr.Stop(nil)
				return
			}
		}
		if len(data) == 0 {
			return
		}
		if lastStreamData != "" {
			secondLastStreamData = lastStreamData
		}

		chatCompletionsWire := usesChatCompletionsStreamWire(info)
		lastStreamData = data
		var parsedFrame *dto.ChatCompletionsStreamResponse
		var parseErr error
		if chatCompletionsWire {
			var decoded dto.ChatCompletionsStreamResponse
			parseErr = common.UnmarshalJsonStr(data, &decoded)
			if parseErr == nil {
				parsedFrame = &decoded
			}
		} else {
			var decoded dto.ChatCompletionsStreamResponse
			if err := common.UnmarshalJsonStr(data, &decoded); err == nil {
				parsedFrame = &decoded
			}
		}
		lastParsedFrame = parsedFrame

		if parsedFrame != nil {
			observeChatChunk(info, terminals, parsedFrame, data, sr.ReceivedAt)
			for _, choice := range parsedFrame.Choices {
				if choice.FinishReason != nil && *choice.FinishReason == constant.FinishReasonLength {
					lengthFinishedCandidates[int64(choice.Index)] = struct{}{}
				}
			}
		}
		if frameUsage := observeStreamChoices(parsedFrame, seenStreamToolCalls, &streamFunctionCallNames); frameUsage != nil {
			usage = dto.MergeUsageNonZero(usage, frameUsage)
			if service.ValidUsage(frameUsage) || service.ValidUsage(usage) {
				containStreamUsage = true
				lastUsageFrame = data
			}
		}
		if chatCompletionsWire {
			if parseErr != nil {
				logger.LogError(c, common.LogText("error processing stream token data: %s", parseErr.Error()))
				sr.Error(parseErr)
			} else {
				info.ObserveResponseModel(parsedFrame.Model)
				_ = ProcessStreamResponse(*parsedFrame, &responseTextBuilder, &toolCount)
				receivedValidFrame = true
			}
		} else {
			previousLength := responseTextBuilder.Len()
			if err := processTokenData(info, data, &responseTextBuilder, &toolCount); err != nil {
				logger.LogError(c, common.LogText("error processing stream token data: %s", err.Error()))
				sr.Error(err)
			} else {
				receivedValidFrame = true
				if strings.TrimSpace(responseTextBuilder.String()[previousLength:]) != "" {
					info.MarkTrafficOutput(sr.ReceivedAt)
				}
			}
		}
		if !directForward {
			return
		}
		if !info.ShouldIncludeUsage && parsedFrame != nil && parsedFrame.Usage != nil && len(parsedFrame.Choices) == 0 {
			return
		}
		if err := HandleStreamResponse(c, info, data, parsedFrame, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
			common.SysLog(common.LogText("error handling stream format: %s", err.Error()))
			if isStreamWriteError(err) || helper.ClientRequestCanceled(c) {
				if info != nil && info.StreamStatus != nil {
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
				}
				sr.Stop(err)
				return
			}
			sr.Error(err)
		}
	})

	if streamErr != nil {
		return nil, streamErr
	}

	hasHiddenReasoning := len(lengthFinishedCandidates) > 0 && chatUsageHasReasoningTokens(usage)
	if hasHiddenReasoning {
		for idx := range lengthFinishedCandidates {
			terminals.Observe(idx, true, true)
		}
	}

	terminals.Finish(info)

	if !helper.HasWrittenStreamPayload(c) && (info == nil || info.SendResponseCount == 0) &&
		(helper.ClientRequestCanceled(c) || (info != nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone)) {
		var cancelErr error
		if info != nil && info.StreamStatus != nil && info.StreamStatus.EndError != nil {
			cancelErr = info.StreamStatus.EndError
		} else if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
			cancelErr = c.Request.Context().Err()
		} else {
			cancelErr = errors.New("client closed request")
		}
		return nil, types.NewError(cancelErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}

	if lastStreamData == "" || (!receivedValidFrame && info.SendResponseCount == 0) {
		return nil, types.NewOpenAIError(errors.New("empty upstream stream response"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
	}

	if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !hasHiddenReasoning && !helper.ClientRequestCanceled(c) {
		return nil, helper.EmptyResponse()
	}
	// 处理最后的响应
	if lastParsedFrame != nil {
		responseId = lastParsedFrame.Id
		createAt = lastParsedFrame.Created
		systemFingerprint = lastParsedFrame.GetSystemFingerprint()
		model = lastParsedFrame.Model
		if service.ValidUsage(lastParsedFrame.Usage) {
			containStreamUsage = true
			usage = dto.MergeUsageNonZero(usage, lastParsedFrame.Usage)
		}
	} else if err := handleLastResponse(lastStreamData, &responseId, &createAt, &systemFingerprint, &model, &usage,
		&containStreamUsage); err != nil {
		logger.LogError(c, common.LogText("error handling last response: %s, lastStreamData: [%s]", err.Error(), lastStreamData))
	}

	// 部分兼容网关把完整的累计usage附在倒数第二个事件上，随后发送一个空的最后事件。
	// 仅当此前流式帧与最后事件都未获取到有效usage时，回退到倒数第二个事件的完整快照。
	usageFrame := lastUsageFrame
	if usageFrame == "" {
		usageFrame = lastStreamData
	}
	if !containStreamUsage && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.Unmarshal([]byte(secondLastStreamData), &streamResp)
		if err == nil && streamResp.Usage != nil &&
			streamResp.Usage.PromptTokens > 0 &&
			(streamResp.Usage.CompletionTokens > 0 || streamResp.Usage.TotalTokens > 0) {
			usage = dto.MergeUsageNonZero(usage, streamResp.Usage)
			containStreamUsage = true
			usageFrame = secondLastStreamData

			if common.DebugEnabled {
				logger.LogDebug(c, "usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens)
			}
		}
	}

	clampNonNegativeUsage(usage)
	if !containStreamUsage || (usage.PromptTokens <= 0 && usage.CompletionTokens <= 0) {
		if containStreamUsage && usage.TotalTokens > 0 {
			usage.PromptTokens = usage.TotalTokens
		} else {
			usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			usage.CompletionTokens += toolCount * 7
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
	} else {
		missingPrompt := usage.PromptTokens <= 0
		missingCompletion := usage.CompletionTokens <= 0 && (responseTextBuilder.Len() > 0 || toolCount > 0)
		if missingPrompt || missingCompletion {
			fallback := service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			fallback.CompletionTokens += toolCount * 7
			if missingPrompt {
				usage.PromptTokens = fallback.PromptTokens
			}
			if missingCompletion {
				usage.CompletionTokens = fallback.CompletionTokens
			}
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			if usage.BillingUsage != nil {
				if missingPrompt && usage.PromptTokens > 0 {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(usage.BillingUsage, usage.PromptTokens)
				}
				if missingCompletion && usage.CompletionTokens > 0 {
					usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
				}
			}
		} else if usage.TotalTokens <= 0 {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		}
	}

	info.ApplyVendorToolUsage(common.StringToByteSlice(usageFrame))
	applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageFrame))
	clampNonNegativeUsage(usage)

	for _, name := range streamFunctionCallNames {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
	}

	if !embeddedErrStopped && !info.PerformanceBusinessRejection && (info.StreamStatus.ResponseFailed() || info.StreamStatus.HasErrors() || !info.StreamStatus.IsNormalEnd()) {
		if !helper.ClientRequestCanceled(c) {
			helper.WriteStreamError(c, info.RelayFormat, types.NewOpenAIError(errors.New("incomplete upstream stream"), types.ErrorCodeBadResponse, http.StatusBadGateway))
		}
	} else if !embeddedErrStopped {
		HandleFinalStreamResponse(c, info, lastStreamData, lastParsedFrame, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)
	}

	return usage, nil
}

// The chat DTO omits refusal. Inspect only assistant message/delta fields
// in the original frame, never arbitrary text or tool arguments.
func chatHasRefusal(data []byte, field string) bool {
	if !bytes.Contains(data, []byte(`"refusal"`)) {
		return false
	}
	refused := false
	gjson.GetBytes(data, "choices").ForEach(func(_, choice gjson.Result) bool {
		refused = strings.TrimSpace(choice.Get(field).Str) != ""
		return !refused
	})
	return refused
}

func observeChatChunk(info *relaycommon.RelayInfo, terminals relaycommon.CandidateTerminals, chunk *dto.ChatCompletionsStreamResponse, data string, at time.Time) {
	if chatHasRefusal(common.StringToByteSlice(data), "delta.refusal") {
		info.PerformanceBusinessRejection = true
	}
	// Audio, image and legacy function_call fields are not in the shared delta DTO.
	var rawChoices []gjson.Result
	if info.RelayMode == relayconstant.RelayModeCompletions || strings.Contains(data, `"audio"`) || strings.Contains(data, `"function_call"`) || strings.Contains(data, `"images"`) || strings.Contains(data, `"custom"`) {
		rawChoices = gjson.Get(data, "choices").Array()
	}
	for i, choice := range chunk.Choices {
		if choice.FinishReason != nil && *choice.FinishReason == constant.FinishReasonContentFilter {
			info.PerformanceBusinessRejection = true
		}
		output := strings.TrimSpace(choice.Delta.GetContentString()) != "" || strings.TrimSpace(choice.Delta.GetReasoningContent()) != ""
		for _, tool := range choice.Delta.ToolCalls {
			if strings.TrimSpace(tool.Function.Name) != "" || strings.TrimSpace(tool.Function.Arguments) != "" {
				output = true
				break
			}
		}
		if i < len(rawChoices) {
			raw := rawChoices[i]
			output = chatMessageHasOutput(info, raw.Get("delta")) || output || strings.TrimSpace(raw.Get("text").Str) != ""
		}
		terminals.Observe(int64(choice.Index), choice.FinishReason != nil && *choice.FinishReason != "", output)
		if output && !info.PerformanceBusinessRejection {
			info.MarkTrafficOutput(at)
		}
	}
}

func chatMessageHasOutput(info *relaycommon.RelayInfo, msg gjson.Result) bool {
	for _, field := range []string{"images", "content"} {
		parts := msg.Get(field)
		if !parts.IsArray() {
			continue
		}
		for _, part := range parts.Array() {
			if strings.TrimSpace(part.Get("image_url.url").Str) != "" || strings.TrimSpace(part.Get("b64_json").Str) != "" {
				info.ImageOutput = true
				return true
			}
			if strings.TrimSpace(part.Get("text").Str) != "" || strings.TrimSpace(part.Get("data").Str) != "" {
				return true
			}
		}
	}
	for _, key := range []string{"content", "reasoning_content", "reasoning", "audio.data", "audio.transcript", "function_call.name", "function_call.arguments"} {
		if strings.TrimSpace(msg.Get(key).Str) != "" {
			return true
		}
	}
	for _, tool := range msg.Get("tool_calls").Array() {
		if tool.Get("function.name").Str != "" || tool.Get("custom.name").Str != "" {
			return true
		}
	}
	return false
}

func chatUsageHasReasoningTokens(usage *dto.Usage) bool {
	if usage == nil {
		return false
	}
	if usage.CompletionTokenDetails.ReasoningTokens > 0 || usage.ReasoningTokens > 0 {
		return true
	}
	return usage.OutputTokensDetails != nil && usage.OutputTokensDetails.ReasoningTokens > 0
}

func observeChatResponse(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAITextResponse, body []byte) *types.NewAPIError {
	switch info.RelayMode {
	case relayconstant.RelayModeEmbeddings:
		for _, item := range gjson.GetBytes(body, "data").Array() {
			vector := item.Get("embedding")
			if strings.TrimSpace(vector.Str) != "" || vector.Get("0").Type == gjson.Number {
				return nil
			}
		}
		return helper.EmptyResponse()
	case relayconstant.RelayModeModerations:
		if !gjson.GetBytes(body, "results.0").IsObject() {
			return helper.EmptyResponse()
		}
		return nil
	}
	if chatHasRefusal(body, "message.refusal") {
		info.PerformanceBusinessRejection = true
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_message=refusal")
	}
	choices := gjson.GetBytes(body, "choices").Array()
	terminals := make(relaycommon.CandidateTerminals)
	multi := len(choices) > 1 || info.RequestedCandidates() > 1
	hasOutput := false
	for i, choice := range response.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
		}
		if i >= len(choices) {
			return helper.EmptyResponse()
		}
		raw := choices[i]
		valid := chatMessageHasOutput(info, raw.Get("message")) ||
			strings.TrimSpace(raw.Get("text").Str) != "" ||
			(choice.FinishReason == constant.FinishReasonLength && chatUsageHasReasoningTokens(&response.Usage))
		hasOutput = hasOutput || valid
		terminals.Observe(int64(choice.Index), !multi || choice.FinishReason != "", valid)
	}
	if info.PerformanceBusinessRejection {
		return nil
	}
	if !hasOutput {
		return helper.EmptyResponse()
	}
	if multi || len(terminals) != len(choices) {
		info.HTTPResponseStatus()
		terminals.Finish(info)
		if len(terminals) != len(choices) {
			info.StreamStatus.MarkFailed("duplicate_candidate", "upstream_error", 0)
		}
	}
	return nil
}

// observeStreamChoices collects billable function calls and usage from one chunk.
func observeStreamChoices(streamResponse *dto.ChatCompletionsStreamResponse, seen map[string]struct{}, names *[]string) *dto.Usage {
	if streamResponse == nil {
		return nil
	}
	for _, choice := range streamResponse.Choices {
		for i, tc := range choice.Delta.ToolCalls {
			name := strings.TrimSpace(tc.Function.Name)
			if name == "" {
				continue
			}
			toolIdx := i
			if tc.Index != nil {
				toolIdx = *tc.Index
			}
			fallbackKey := fmt.Sprintf("index\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			activeKey := fmt.Sprintf("active\x00%d\x00%d\x00%s", choice.Index, toolIdx, name)
			callID := strings.TrimSpace(tc.ID)
			if callID != "" {
				idKey := fmt.Sprintf("id\x00%d\x00%s", choice.Index, callID)
				if _, ok := seen[idKey]; ok {
					continue
				}
				seen[idKey] = struct{}{}
				seen[activeKey] = struct{}{}
				if _, delayedID := seen[fallbackKey]; delayedID {
					delete(seen, fallbackKey)
					continue
				}
			} else {
				if _, ok := seen[fallbackKey]; ok {
					continue
				}
				if _, ok := seen[activeKey]; ok {
					continue
				}
				seen[fallbackKey] = struct{}{}
				seen[activeKey] = struct{}{}
			}
			*names = append(*names, name)
		}
	}
	return streamResponse.Usage
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}
	var err error
	logger.LogDebug(c, "upstream response body: %s", responseBody)
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, common.LogText("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	if oaiErr, statusCode := ExtractEmbeddedOpenAIError(responseBody, upstreamErrorFallbackStatus(resp)); oaiErr != nil {
		return nil, types.WithOpenAIError(*oaiErr, statusCode)
	}

	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	info.ObserveResponseModel(simpleResponse.Model)
	if err := observeChatResponse(c, info, &simpleResponse, responseBody); err != nil {
		return nil, err
	}

	for _, choice := range simpleResponse.Choices {
		for _, tc := range choice.Message.ParseToolCalls() {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, tc.Function.Name)
		}
	}
	info.ApplyVendorToolUsage(responseBody)

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := clampNonNegativeUsage(&simpleResponse.Usage)
	if simpleResponse.Usage.PromptTokens <= 0 || simpleResponse.Usage.CompletionTokens <= 0 {
		missingPrompt := simpleResponse.Usage.PromptTokens <= 0
		estimatedCompletion := false
		completionTokens := max(simpleResponse.Usage.CompletionTokens, 0)
		if completionTokens <= 0 {
			toolCount := 0
			for _, choice := range simpleResponse.Choices {
				var textBuilder strings.Builder
				textBuilder.WriteString(choice.Message.StringContent())
				textBuilder.WriteString(choice.Message.GetReasoningContent())
				for _, tc := range choice.Message.ParseToolCalls() {
					toolCount++
					textBuilder.WriteString(tc.Function.Name)
					textBuilder.WriteString(tc.Function.Arguments)
				}
				if textBuilder.Len() > 0 {
					completionTokens += tokenkit.Count(info.UpstreamModelName, textBuilder.String())
				}
			}
			completionTokens += toolCount * 7
			estimatedCompletion = completionTokens > 0
		}
		if missingPrompt || estimatedCompletion {
			// 仅补齐缺失字段，不整份覆盖已有 PromptTokensDetails/CompletionTokenDetails/BillingUsage
			if missingPrompt {
				simpleResponse.Usage.PromptTokens = info.GetEstimatePromptTokens()
			}
			if estimatedCompletion {
				simpleResponse.Usage.CompletionTokens = completionTokens
			}
			simpleResponse.Usage.TotalTokens = simpleResponse.Usage.PromptTokens + simpleResponse.Usage.CompletionTokens
			if simpleResponse.Usage.BillingUsage != nil {
				if missingPrompt && simpleResponse.Usage.PromptTokens > 0 {
					simpleResponse.Usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(simpleResponse.Usage.BillingUsage, simpleResponse.Usage.PromptTokens)
				}
				if estimatedCompletion {
					simpleResponse.Usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(simpleResponse.Usage.BillingUsage, completionTokens)
				}
			}
			if missingPrompt {
				usageModified = true
			}
		} else if simpleResponse.Usage.TotalTokens <= 0 {
			simpleResponse.Usage.TotalTokens = simpleResponse.Usage.PromptTokens + simpleResponse.Usage.CompletionTokens
			usageModified = true
		}
	} else if simpleResponse.Usage.TotalTokens <= 0 {
		simpleResponse.Usage.TotalTokens = simpleResponse.Usage.PromptTokens + simpleResponse.Usage.CompletionTokens
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)
	if clampNonNegativeUsage(&simpleResponse.Usage) {
		usageModified = true
	}

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			var bodyMap map[string]any
			err = common.Unmarshal(responseBody, &bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			if bodyMap == nil {
				return nil, types.NewOpenAIError(errors.New("upstream returned non-object json response"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			bodyMap["usage"] = simpleResponse.Usage
			responseBody, err = common.Marshal(bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			}
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			break
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}
