package claude

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"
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
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func maybeMarkClaudeRefusal(c *gin.Context, info *relaycommon.RelayInfo, stopReason string) {
	if c == nil {
		return
	}
	if strings.EqualFold(stopReason, "refusal") {
		info.PerformanceBusinessRejection = true
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "claude_stop_reason=refusal")
	}
}

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	return relayconvert.StreamResponseClaude2OpenAI(claudeResponse)
}

func ResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseClaude2OpenAI(claudeResponse)
}

type ClaudeResponseInfo = relayconvert.ClaudeResponseInfo

func cacheCreationTokensForOpenAIUsage(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	openAIUsage := relayconvert.UsageFromClaudeUsage(usage)
	if openAIUsage == nil {
		return 0
	}
	return openAIUsage.PromptTokens - usage.PromptTokens - usage.PromptTokensDetails.CachedTokens
}

func buildOpenAIStyleUsageFromClaudeUsage(usage *dto.Usage) dto.Usage {
	mapped := relayconvert.UsageFromClaudeUsage(usage)
	if mapped == nil {
		return dto.Usage{}
	}
	return *mapped
}

func buildMessageDeltaPatchUsage(claudeResponse *dto.ClaudeResponse, claudeInfo *ClaudeResponseInfo) *dto.ClaudeUsage {
	return relayconvert.BuildMessageDeltaPatchUsage(claudeResponse, claudeInfo)
}

func shouldSkipClaudeMessageDeltaUsagePatch(info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info == nil {
		return false
	}
	return info.ChannelSetting.PassThroughBodyEnabled
}

func patchClaudeMessageDeltaUsageData(data string, usage *dto.ClaudeUsage) string {
	return relayconvert.PatchClaudeMessageDeltaUsageData(data, usage)
}

func FormatClaudeResponseInfo(claudeResponse *dto.ClaudeResponse, oaiResponse *dto.ChatCompletionsStreamResponse, claudeInfo *ClaudeResponseInfo) bool {
	return relayconvert.FormatClaudeResponseInfo(claudeResponse, oaiResponse, claudeInfo)
}

func HandleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string) *types.NewAPIError {
	continueStream, _, apiErr := handleStreamResponseData(c, info, claudeInfo, data, time.Now())
	if apiErr != nil {
		return apiErr
	}
	if !continueStream {
		return types.NewError(claudeClientCancelError(c, info), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}
	return nil
}

func claudeClientCancelError(c *gin.Context, info *relaycommon.RelayInfo) error {
	if info != nil && info.StreamStatus != nil && info.StreamStatus.EndError != nil {
		return info.StreamStatus.EndError
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return c.Request.Context().Err()
	}
	return errors.New("client closed request")
}

func claudeFailure(response *dto.ClaudeResponse, raw []byte) *types.NewAPIError {
	failure := response.GetClaudeError()
	if failure == nil && response.Type != "error" {
		return nil
	}
	if code := gjson.GetBytes(raw, "error.code"); code.Exists() {
		e := dto.GetOpenAIError(response.Error)
		return types.WithOpenAIError(*e, http.StatusBadGateway)
	}
	if failure == nil {
		return types.NewOpenAIError(errors.New("upstream Claude error"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	return types.WithClaudeError(*failure, http.StatusInternalServerError)
}

func claudeStreamContent(response *dto.ClaudeResponse) bool {
	var block *dto.ClaudeMediaMessage
	switch response.Type {
	case "content_block_start":
		block = response.ContentBlock
	case "content_block_delta":
		block = response.Delta
	default:
		return false
	}
	if block == nil {
		return false
	}
	return claudeBlockContent(block)
}

func claudeHasHiddenThinkingOutput(stopReason string, outputTokens int) bool {
	return strings.EqualFold(strings.TrimSpace(stopReason), "max_tokens") && outputTokens > 0
}

// HasHiddenThinkingOutput reports whether a Claude stream terminated due to
// max_tokens after producing non-zero billed output tokens (for example,
// omitted/hidden thinking on Claude Opus 4.7+ that exhausted the token budget
// before emitting visible text).
func HasHiddenThinkingOutput(claudeInfo *ClaudeResponseInfo) bool {
	if claudeInfo == nil || claudeInfo.Usage == nil {
		return false
	}
	return claudeHasHiddenThinkingOutput(claudeInfo.StopReason, claudeInfo.Usage.CompletionTokens)
}

func claudeBlockContent(block *dto.ClaudeMediaMessage) bool {
	return strings.TrimSpace(block.GetText()) != "" ||
		(block.Thinking != nil && strings.TrimSpace(*block.Thinking) != "") ||
		((block.Type == "thinking" || block.Type == "signature_delta") && strings.TrimSpace(block.Signature) != "") ||
		(block.PartialJson != nil && *block.PartialJson != "") ||
		((block.Type == "tool_use" || block.Type == "server_tool_use") && block.Name != "") ||
		block.Source != nil && (block.Source.Data != nil || block.Source.Url != "") || block.Data != "" || block.Content != nil
}

// The second result confirms content delivery separately from metadata writes,
// which must still prevent retries after the response protocol has started.
func handleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string, receivedAt time.Time) (bool, bool, *types.NewAPIError) {
	previousWrites := info.SendResponseCount
	var claudeResponse dto.ClaudeResponse
	err := common.UnmarshalJsonStr(data, &claudeResponse)
	if err != nil {
		common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
		return false, false, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if failure := claudeFailure(&claudeResponse, common.StringToByteSlice(data)); failure != nil {
		return false, false, failure
	}
	if claudeResponse.Type == "message_start" && claudeResponse.Message != nil {
		info.ObserveResponseModel(claudeResponse.Message.Model)
	}
	if claudeResponse.StopReason != "" {
		if claudeInfo != nil {
			claudeInfo.StopReason = strings.TrimSpace(claudeResponse.StopReason)
		}
		maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
	}
	if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
		if claudeInfo != nil && strings.TrimSpace(*claudeResponse.Delta.StopReason) != "" {
			claudeInfo.StopReason = strings.TrimSpace(*claudeResponse.Delta.StopReason)
		}
		maybeMarkClaudeRefusal(c, info, *claudeResponse.Delta.StopReason)
	}
	if claudeStreamContent(&claudeResponse) {
		if claudeResponse.ContentBlock != nil && claudeResponse.ContentBlock.Type == "image" {
			info.ImageOutput = true
		}
		info.MarkTrafficOutput(receivedAt)
	}
	if claudeResponse.Type == "message_stop" {
		if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !HasHiddenThinkingOutput(claudeInfo) {
			return false, false, helper.EmptyResponse()
		}
		info.StreamStatus.MarkCompleted()
	}
	if info.RelayFormat == types.RelayFormatClaude {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)

		if claudeResponse.Type == "message_delta" {
			// 确保 message_delta 的 usage 包含完整的 input_tokens 和 cache 相关字段
			// 解决 AWS Bedrock 等上游返回的 message_delta 缺少这些字段的问题
			if !shouldSkipClaudeMessageDeltaUsagePatch(info) {
				data = patchClaudeMessageDeltaUsageData(data, buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo))
			}
		}
		countClaudeStreamBillableTools(info, &claudeResponse)
		if writeErr := helper.ClaudeChunkData(c, claudeResponse, data); writeErr != nil {
			logger.LogError(c, common.LogText("send_stream_response_failed: %s", writeErr.Error()))
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return false, false, nil
		}
		if claudeResponse.Type != "ping" && info != nil {
			info.SendResponseCount++
		}
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		state, err := claudeToChatStreamState(info)
		if err != nil {
			return false, false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		response, err := state.ConvertChunk(&claudeResponse)
		if err != nil {
			return false, false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}

		if !FormatClaudeResponseInfo(&claudeResponse, response, claudeInfo) {
			return true, false, nil
		}

		countClaudeStreamBillableTools(info, &claudeResponse)

		if response == nil {
			return true, false, nil
		}
		err = helper.ObjectData(c, response)
		if err != nil {
			logger.LogError(c, common.LogText("send_stream_response_failed: %s", err.Error()))
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			return false, false, nil
		}
		if info != nil {
			info.SendResponseCount++
		}
	} else if info.RelayFormat == types.RelayFormatGemini {
		state, err := claudeToGeminiStreamState(info)
		if err != nil {
			return false, false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		results, err := service.ConvertStreamResponseChunk(c, info, state, &claudeResponse)
		if err != nil {
			return false, false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		if !FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo) {
			return true, false, nil
		}
		countClaudeStreamBillableTools(info, &claudeResponse)
		if ok, sendErr := sendGeminiStreamResults(c, info, results); sendErr != nil {
			return false, false, sendErr
		} else if !ok {
			return false, false, nil
		}
	}
	return true, info.SendResponseCount > previousWrites && claudeStreamContent(&claudeResponse), nil
}

func claudeToChatStreamState(info *relaycommon.RelayInfo) (*relayconvert.ClaudeToChatStreamState, error) {
	if info != nil && info.ClaudeToChatStreamState != nil {
		state, ok := info.ClaudeToChatStreamState.(*relayconvert.ClaudeToChatStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Claude-to-Chat stream state %T", info.ClaudeToChatStreamState)
		}
		return state, nil
	}

	state := relayconvert.NewClaudeToChatStreamState()
	if info != nil {
		info.ClaudeToChatStreamState = state
	}
	return state, nil
}

func claudeToGeminiStreamState(info *relaycommon.RelayInfo) (*relayconvert.ResponseStreamState, error) {
	if info != nil && info.ChatToGeminiStreamState != nil {
		state, ok := info.ChatToGeminiStreamState.(*relayconvert.ResponseStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Claude-to-Gemini stream state %T", info.ChatToGeminiStreamState)
		}
		return state, nil
	}

	state, err := relayconvert.NewResponseStreamState(types.RelayFormatClaude, types.RelayFormatGemini, relayconvert.ResponseStreamOptions{})
	if err != nil {
		return nil, err
	}
	if info != nil {
		info.ChatToGeminiStreamState = state
	}
	return state, nil
}

func sendGeminiStreamResults(c *gin.Context, info *relaycommon.RelayInfo, results []relayconvert.ResponseResult) (bool, *types.NewAPIError) {
	for _, result := range results {
		geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
		if !ok {
			return false, types.NewError(fmt.Errorf("expected Gemini stream response, got %T", result.Value), types.ErrorCodeBadResponseBody)
		}
		if geminiResponse == nil {
			continue
		}
		data, err := common.Marshal(geminiResponse)
		if err != nil {
			return false, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		if err := helper.StringData(c, string(data)); err != nil {
			logger.LogError(c, common.LogText("send_stream_response_failed: %s", err.Error()))
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			return false, nil
		}
		if info != nil {
			info.SendResponseCount++
		}
	}
	return true, nil
}

func countClaudeStreamBillableTools(info *relaycommon.RelayInfo, claudeResponse *dto.ClaudeResponse) {
	if claudeResponse == nil {
		return
	}
	if claudeResponse.Type == "content_block_start" && claudeResponse.ContentBlock != nil {
		countClaudeContentBlockTools(info, claudeResponse.ContentBlock)
	}
	if claudeResponse.Type == "message_delta" && claudeResponse.Usage != nil {
		// message_delta usage is cumulative, so the last report wins.
		recordClaudeServerToolUse(info, claudeResponse.Usage.ServerToolUse)
	}
}

// countClaudeContentBlockTools counts the billable tool calls of one content
// block. On a channel whose upstream prices search itself
// (WebSearchBillingKey), every web_search_tool_result that carries results
// bills one search: usage.server_tool_use replaces that count when reported,
// and it stands when a stream ends before message_delta.
func countClaudeContentBlockTools(info *relaycommon.RelayInfo, block *dto.ClaudeMediaMessage) {
	switch block.Type {
	case "tool_use":
		info.CountBillableToolCall(dto.BuildInCallToolUse, block.Name)
	case "web_search_tool_result":
		if _, delivered := block.Content.([]any); delivered && info.WebSearchBillingKey != "" {
			info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
		}
	}
}

// recordClaudeServerToolUse bills the server tool requests Anthropic reports
// in usage.server_tool_use. Searches and fetches use the channel's own keys
// when its adaptor sets them; otherwise web_fetch, code_execution, and
// tool_search have no built-in price and bill only once an operator prices
// them.
func recordClaudeServerToolUse(info *relaycommon.RelayInfo, serverToolUse *dto.ClaudeServerToolUse) {
	if info == nil || serverToolUse == nil {
		return
	}
	for name, count := range map[string]int{
		cmp.Or(info.WebSearchBillingKey, dto.BuildInToolWebSearch): serverToolUse.WebSearchRequests,
		cmp.Or(info.WebFetchBillingKey, "web_fetch"):               serverToolUse.WebFetchRequests,
		"code_execution": serverToolUse.CodeExecutionRequests,
		"tool_search":    serverToolUse.ToolSearchRequests,
	} {
		if count > 0 {
			info.SetBillableToolCount(name, count)
		}
	}
}

func clampClaudeUsage(u *dto.ClaudeUsage) {
	if u == nil {
		return
	}
	u.InputTokens = max(u.InputTokens, 0)
	u.OutputTokens = max(u.OutputTokens, 0)
	u.CacheCreationInputTokens = max(u.CacheCreationInputTokens, 0)
	u.CacheReadInputTokens = max(u.CacheReadInputTokens, 0)
	if u.CacheCreation != nil {
		u.CacheCreation.Ephemeral5mInputTokens = max(u.CacheCreation.Ephemeral5mInputTokens, 0)
		u.CacheCreation.Ephemeral1hInputTokens = max(u.CacheCreation.Ephemeral1hInputTokens, 0)
	}
}

func clampClaudeDTOUsage(u *dto.Usage) {
	if u == nil {
		return
	}
	u.PromptTokens = max(u.PromptTokens, 0)
	u.CompletionTokens = max(u.CompletionTokens, 0)
	u.TotalTokens = max(u.TotalTokens, 0)
	u.PromptTokensDetails.CachedTokens = max(u.PromptTokensDetails.CachedTokens, 0)
	u.PromptTokensDetails.CachedCreationTokens = max(u.PromptTokensDetails.CachedCreationTokens, 0)
	u.ClaudeCacheCreation5mTokens = max(u.ClaudeCacheCreation5mTokens, 0)
	u.ClaudeCacheCreation1hTokens = max(u.ClaudeCacheCreation1hTokens, 0)
}

func HandleStreamFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	clampClaudeDTOUsage(claudeInfo.Usage)
	// Claude input_tokens excludes cache reads and writes, so a fully cached
	// prompt reports zero input; the prompt is uncounted only when the total
	// with cache is zero as well. Zero output is uncounted only when content
	// was streamed, so a refusal before any output keeps its zeros.
	missingInputUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage).PromptTokens <= 0
	missingOutputUsage := claudeInfo.Usage.CompletionTokens <= 0 && claudeInfo.ResponseText.Len() > 0
	if missingInputUsage || missingOutputUsage || !claudeInfo.Done {
		if common.DebugEnabled {
			common.SysLog(common.LogText("claude response usage is not complete, maybe upstream error"))
		}
		// 只补缺失字段，不整份覆盖——保留 message_start 已拿到的 cache 字段
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		// Each tool_use block costs about 40 output tokens beyond its name and JSON
		// input (measured on Claude Haiku 4.5 and Sonnet 5 agent turns).
		fallback.CompletionTokens += claudeInfo.ToolUseCount * 40
		if missingOutputUsage ||
			(!claudeInfo.Done && fallback.CompletionTokens > claudeInfo.Usage.CompletionTokens) {
			claudeInfo.Usage.CompletionTokens = fallback.CompletionTokens
		}
		if missingInputUsage {
			claudeInfo.Usage.PromptTokens = fallback.PromptTokens
		}
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
	}
	if claudeInfo.Usage != nil {
		claudeInfo.Usage.UsageSemantic = "anthropic"
	}
	relayconvert.FinalizeClaudeStreamBillingUsage(claudeInfo)
	if info.StreamStatus.ResponseFailed() {
		return
	}

	if info.RelayFormat == types.RelayFormatClaude {
		//
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if info.ShouldIncludeUsage {
			openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
			response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, info.UpstreamModelName, openAIUsage)
			err := helper.ObjectData(c, response)
			if err != nil {
				common.SysLog(common.LogText("send final response failed: %s", err.Error()))
			}
		}
		helper.Done(c)
	} else if info.RelayFormat == types.RelayFormatGemini {
		state, err := claudeToGeminiStreamState(info)
		if err != nil {
			common.SysLog(common.LogText("error creating Gemini stream state: %s", err.Error()))
			return
		}
		results, err := service.FinalizeStreamResponse(c, info, state)
		if err != nil {
			common.SysLog(common.LogText("error finalizing Gemini stream response: %s", err.Error()))
			return
		}
		if _, sendErr := sendGeminiStreamResults(c, info, results); sendErr != nil {
			common.SysLog(common.LogText("send final Gemini stream response failed: %s", sendErr.Error()))
		}
	}
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var err *types.NewAPIError
	deliveredContent := false
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var continueStream bool
		var delivered bool
		continueStream, delivered, err = handleStreamResponseData(c, info, claudeInfo, data, sr.ReceivedAt)
		deliveredContent = deliveredContent || delivered
		if err != nil {
			sr.Stop(err)
			return
		}
		if !continueStream {
			err = types.NewError(claudeClientCancelError(c, info), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
			sr.Stop(err)
		}
	})
	info.StreamStatus.RequireTerminal()
	if err != nil {
		if deliveredContent {
			service.RecordPostOutputViolationError(info, err)
			common.SysLog(common.LogText("Claude stream error after output written, billing delivered usage: %v", err))
			if !helper.ClientRequestCanceled(c) {
				helper.WriteStreamError(c, info.RelayFormat, err)
			}
			HandleStreamFinalResponse(c, info, claudeInfo)
			return claudeInfo.Usage, nil
		}
		return nil, err
	}
	if deliveredContent && info.StreamStatus.ResponseOutcome() == "" && !helper.ClientRequestCanceled(c) {
		info.StreamStatus.MarkFailed("missing_message_stop", "upstream_error", http.StatusBadGateway)
		helper.WriteStreamError(c, info.RelayFormat, types.NewOpenAIError(errors.New("missing message_stop"), types.ErrorCodeBadResponse, http.StatusBadGateway))
	}
	if !deliveredContent {
		if helper.ClientRequestCanceled(c) || (info != nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone) {
			return nil, types.NewError(claudeClientCancelError(c, info), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		if info.StreamStatus.ResponseOutcome() != string(relaycommon.ResponseOutcomeCompleted) {
			return nil, types.NewError(errors.New("empty upstream stream response"), types.ErrorCodeBadResponseBody)
		}
	}

	HandleStreamFinalResponse(c, info, claudeInfo)
	return claudeInfo.Usage, nil
}

func HandleClaudeResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, httpResp *http.Response, data []byte) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.Unmarshal(data, &claudeResponse)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if failure := claudeFailure(&claudeResponse, data); failure != nil {
		return failure
	}
	info.ObserveResponseModel(claudeResponse.Model)
	maybeMarkClaudeRefusal(c, info, claudeResponse.StopReason)
	hasOutput := false
	for i := range claudeResponse.Content {
		block := &claudeResponse.Content[i]
		if claudeBlockContent(block) {
			hasOutput = true
			if block.Type == "image" {
				info.ImageOutput = true
			}
		}
	}
	outputTokens := 0
	if claudeResponse.Usage != nil {
		outputTokens = claudeResponse.Usage.OutputTokens
	}
	if !hasOutput && !info.PerformanceBusinessRejection && !claudeHasHiddenThinkingOutput(claudeResponse.StopReason, outputTokens) {
		return helper.EmptyResponse()
	}
	if claudeInfo.Usage == nil {
		claudeInfo.Usage = &dto.Usage{}
	}
	if claudeResponse.Usage != nil {
		clampClaudeUsage(claudeResponse.Usage)
		claudeInfo.Usage.PromptTokens = claudeResponse.Usage.InputTokens
		claudeInfo.Usage.CompletionTokens = claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.TotalTokens = claudeResponse.Usage.InputTokens + claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
		claudeInfo.Usage.BillingUsage = dto.SanitizeBillingUsage(claudeResponse.Usage.BillingUsage)
		if claudeInfo.Usage.BillingUsage == nil {
			claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(claudeResponse.Usage)
		}
		claudeInfo.Usage.PromptTokensDetails.CachedTokens = claudeResponse.Usage.CacheReadInputTokens
		claudeInfo.Usage.PromptTokensDetails.CachedCreationTokens = claudeResponse.Usage.CacheCreationInputTokens
		claudeInfo.Usage.ClaudeCacheCreation5mTokens = claudeResponse.Usage.GetCacheCreation5mTokens()
		claudeInfo.Usage.ClaudeCacheCreation1hTokens = claudeResponse.Usage.GetCacheCreation1hTokens()
		claudeInfo.Usage.CompletionTokenDetails.ReasoningTokens = claudeResponse.Usage.GetThinkingTokens()
	}
	clampClaudeDTOUsage(claudeInfo.Usage)
	// R6-042 / S07-P1-04: Align non-stream fallback with HandleStreamFinalResponse:
	// separately estimate missing prompt tokens and missing completion tokens when
	// output content or tool_use blocks exist, preserving any reported cache fields.
	var textBuilder strings.Builder
	toolUseCount := 0
	for _, block := range claudeResponse.Content {
		if block.Text != nil && *block.Text != "" {
			textBuilder.WriteString(*block.Text)
		}
		if block.Thinking != nil && strings.TrimSpace(*block.Thinking) != "" {
			textBuilder.WriteString(*block.Thinking)
		}
		if block.Type == "tool_use" {
			toolUseCount++
		}
	}
	missingInputUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage).PromptTokens <= 0
	missingOutputUsage := claudeInfo.Usage.CompletionTokens <= 0 && (textBuilder.Len() > 0 || toolUseCount > 0)
	if missingInputUsage || missingOutputUsage {
		fallbackUsage := service.ResponseText2Usage(c, textBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		fallbackUsage.CompletionTokens += toolUseCount * 40
		if missingInputUsage {
			claudeInfo.Usage.PromptTokens = fallbackUsage.PromptTokens
		}
		if missingOutputUsage {
			claudeInfo.Usage.CompletionTokens = fallbackUsage.CompletionTokens
		}
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
		if claudeInfo.Usage.UsageSemantic == "" {
			claudeInfo.Usage.UsageSemantic = "anthropic"
		}
		if claudeInfo.Usage.BillingUsage != nil {
			if missingInputUsage {
				claudeInfo.Usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(claudeInfo.Usage.BillingUsage, claudeInfo.Usage.PromptTokens)
			}
			if missingOutputUsage {
				claudeInfo.Usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(claudeInfo.Usage.BillingUsage, claudeInfo.Usage.CompletionTokens)
			}
		}
	} else if claudeInfo.Usage.TotalTokens <= 0 {
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
	}
	var responseData []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		openaiResponse := ResponseClaude2OpenAI(&claudeResponse)
		openaiResponse.Usage = buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		responseData, err = common.Marshal(openaiResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatOpenAIResponses:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &claudeResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responsesResponse, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
		if !ok {
			return types.NewError(fmt.Errorf("expected OpenAI Responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody)
		}
		if responseID := helper.GetResponseID(c); responseID != "" {
			responsesResponse.ID = responseID
		}
		responseData, err = common.Marshal(responsesResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		responseData = data
	case types.RelayFormatGemini:
		{
			convertResult, convertErr := service.ConvertResponse(c, info, types.RelayFormatGemini, &claudeResponse)
			if convertErr != nil {
				return types.NewError(convertErr, types.ErrorCodeBadResponseBody)
			}
			geminiResponse, ok := convertResult.Value.(*dto.GeminiChatResponse)
			if !ok {
				return types.NewError(fmt.Errorf("expected Gemini generateContent response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody)
			}
			responseData, err = common.Marshal(geminiResponse)
			if err != nil {
				return types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		}
	}

	for i := range claudeResponse.Content {
		countClaudeContentBlockTools(info, &claudeResponse.Content[i])
	}
	if claudeResponse.Usage != nil {
		recordClaudeServerToolUse(info, claudeResponse.Usage.ServerToolUse)
	}

	service.IOCopyBytesGracefully(c, httpResp, responseData)
	return nil
}

func ClaudeHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeBadResponseBody)
	if apiErr != nil {
		return nil, apiErr
	}
	logger.LogDebug(c, "responseBody: %s", responseBody)
	handleErr := HandleClaudeResponseData(c, info, claudeInfo, resp, responseBody)
	if handleErr != nil {
		return nil, handleErr
	}
	return claudeInfo.Usage, nil
}
