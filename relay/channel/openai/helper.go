package openai

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type streamWriteError struct {
	err error
}

func (e *streamWriteError) Error() string {
	return e.err.Error()
}

func (e *streamWriteError) Unwrap() error {
	return e.err
}

func wrapStreamWriteError(err error) error {
	if err == nil {
		return nil
	}
	return &streamWriteError{err: err}
}

func isStreamWriteError(err error) bool {
	var writeErr *streamWriteError
	return errors.As(err, &writeErr)
}

// 辅助函数
func HandleStreamFormat(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if err := sendStreamData(c, info, data, forceFormat, thinkToContent); err != nil {
			return err
		}
		if data != "" && info != nil {
			info.SendResponseCount++
		}
		return nil
	case types.RelayFormatClaude:
		return handleClaudeFormat(c, data, info)
	case types.RelayFormatGemini:
		// The stateful relaykit path owns its chunk counter so multi-hop and
		// direct conversions observe the same stream state semantics.
		return handleGeminiFormat(c, data, info)
	}
	return nil
}

func handleClaudeFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		return err
	}

	if streamResponse.Usage != nil {
		info.EnsureClaudeConvertInfo().Usage = streamResponse.Usage
	}
	prevCount := 0
	if info != nil {
		prevCount = info.SendResponseCount
		info.SendResponseCount++
	}
	result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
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

func handleGeminiFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		logger.LogError(c, common.LogText("failed to unmarshal stream response: %s", err.Error()))
		return err
	}

	state, err := chatToGeminiStreamState(info, &streamResponse)
	if err != nil {
		return err
	}
	results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResponse)
	if err != nil {
		return err
	}
	return sendGeminiStreamResults(c, info, results)
}

func chatToGeminiStreamState(info *relaycommon.RelayInfo, streamResponse *dto.ChatCompletionsStreamResponse) (*relayconvert.ResponseStreamState, error) {
	if info != nil && info.ChatToGeminiStreamState != nil {
		state, ok := info.ChatToGeminiStreamState.(*relayconvert.ResponseStreamState)
		if !ok || state == nil {
			return nil, fmt.Errorf("invalid Chat-to-Gemini stream state %T", info.ChatToGeminiStreamState)
		}
		return state, nil
	}

	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatGemini, relayconvert.ResponseStreamOptions{
		ID:      streamResponse.Id,
		Model:   streamResponse.Model,
		Created: streamResponse.Created,
	})
	if err != nil {
		return nil, err
	}
	if info != nil {
		info.ChatToGeminiStreamState = state
	}
	return state, nil
}

func sendGeminiStreamResults(c *gin.Context, info *relaycommon.RelayInfo, results []relayconvert.ResponseResult) error {
	for _, result := range results {
		geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
		if !ok {
			return fmt.Errorf("expected Gemini stream response, got %T", result.Value)
		}
		if geminiResponse == nil {
			continue
		}
		data, err := common.Marshal(geminiResponse)
		if err != nil {
			logger.LogError(c, common.LogText("failed to marshal gemini response: %s", err.Error()))
			return err
		}
		if err := helper.StringData(c, string(data)); err != nil {
			return wrapStreamWriteError(err)
		}
		if info != nil {
			info.SendResponseCount++
		}
	}
	return nil
}

func ProcessStreamResponse(streamResponse dto.ChatCompletionsStreamResponse, responseTextBuilder *strings.Builder, toolCount *int) error {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Delta.GetContentString())
		responseTextBuilder.WriteString(choice.Delta.GetReasoningContent())
		if choice.Delta.ToolCalls != nil {
			if len(choice.Delta.ToolCalls) > *toolCount {
				*toolCount = len(choice.Delta.ToolCalls)
			}
			for _, tool := range choice.Delta.ToolCalls {
				responseTextBuilder.WriteString(tool.Function.Name)
				responseTextBuilder.WriteString(tool.Function.Arguments)
			}
		}
	}
	return nil
}

func usesChatCompletionsStreamWire(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	return info.RelayMode == relayconstant.RelayModeChatCompletions ||
		info.RelayFormat == types.RelayFormatClaude ||
		info.RelayFormat == types.RelayFormatGemini
}

func processTokenData(info *relaycommon.RelayInfo, data string, responseTextBuilder *strings.Builder, toolCount *int) error {
	if usesChatCompletionsStreamWire(info) {
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			return err
		}
		info.ObserveResponseModel(streamResponse.Model)
		return ProcessStreamResponse(streamResponse, responseTextBuilder, toolCount)
	}
	switch info.RelayMode {
	case relayconstant.RelayModeCompletions:
		var streamResponse dto.CompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			return err
		}
		processCompletionsStreamResponse(streamResponse, responseTextBuilder)
	}
	return nil
}

func processCompletionsStreamResponse(streamResponse dto.CompletionsStreamResponse, responseTextBuilder *strings.Builder) {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Text)
	}
}

func handleLastResponse(lastStreamData string, responseId *string, createAt *int64,
	systemFingerprint *string, model *string, usage **dto.Usage,
	containStreamUsage *bool) error {

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &lastStreamResponse); err != nil {
		return err
	}

	*responseId = lastStreamResponse.Id
	*createAt = lastStreamResponse.Created
	*systemFingerprint = lastStreamResponse.GetSystemFingerprint()
	*model = lastStreamResponse.Model

	if service.ValidUsage(lastStreamResponse.Usage) {
		*containStreamUsage = true
		*usage = dto.MergeUsageNonZero(*usage, lastStreamResponse.Usage)
	}

	return nil
}

func HandleFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, lastStreamData string,
	responseId string, createAt int64, model string, systemFingerprint string,
	usage *dto.Usage, containStreamUsage bool) {

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if info.ShouldIncludeUsage && !containStreamUsage {
			response := helper.GenerateFinalUsageResponse(responseId, createAt, model, *usage)
			response.SetSystemFingerprint(systemFingerprint)
			helper.ObjectData(c, response)
		}
		helper.Done(c)

	case types.RelayFormatClaude:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			return
		}

		info.EnsureClaudeConvertInfo().Usage = usage

		result, err := service.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error converting Claude stream response: %s", err.Error()))
			return
		}
		claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
		if !ok {
			common.SysLog(common.LogText("expected Claude stream responses, got %T", result.Value))
			return
		}
		for _, resp := range claudeResponses {
			_ = helper.ClaudeData(c, *resp)
		}
		// Some OpenAI-compatible upstreams never send a usage-bearing chunk
		// (e.g. they ignore stream_options.include_usage). In that case
		// StreamResponseOpenAI2Claude keeps the message open waiting for usage
		// and never emits message_delta/message_stop, so Claude-format clients
		// see an unterminated turn. Force-finalize here using the existing
		// ClaudeConvertInfo and already-written Usage. Do not mark Done before
		// Finalize succeeds; FinalizeStreamResponseOpenAI2Claude is a no-op if
		// the converter already finalized on a usage chunk.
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
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog(common.LogText("error unmarshalling stream response: %s", err.Error()))
			return
		}

		state, err := chatToGeminiStreamState(info, &streamResponse)
		if err != nil {
			common.SysLog(common.LogText("error creating Gemini stream state: %s", err.Error()))
			return
		}
		state.SetUsage(usage)

		results, err := service.ConvertStreamResponseChunk(c, info, state, &streamResponse)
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
