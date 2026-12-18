package gemini

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

func buildUsageFromGeminiMetadata(metadata *dto.GeminiUsageMetadata, fallbackPromptTokens int) dto.Usage {
	usage := relayconvert.UsageFromGeminiMetadata(metadata, fallbackPromptTokens)
	if usage == nil {
		return dto.Usage{}
	}
	return *usage
}

func attachEstimatedGeminiBillingUsage(usage *dto.Usage) *dto.Usage {
	if usage != nil && usage.BillingUsage == nil {
		usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
	}
	return usage
}

// patchGeminiZeroCompletionUsage estimates completion tokens locally when upstream
// usageMetadata was billable but reported zero completion tokens even though output
// content was actually received. Typical case: the client aborts a stream before the
// final chunk that carries candidatesTokenCount, leaving prompt-only metadata; without
// this patch the output side would settle at zero quota.
func patchGeminiZeroCompletionUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, responseText string, inlineOutput geminiInlineOutput) {
	if usage == nil || usage.CompletionTokens > 0 {
		return
	}
	if responseText == "" && !inlineOutput.hasOutput() {
		return
	}
	estimated := service.ResponseText2Usage(c, responseText, info.UpstreamModelName, usage.PromptTokens)
	usage.CompletionTokens = estimated.CompletionTokens
	usedInline := inlineOutput.fillZeroCompletion(info, usage)
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	// Settlement prefers BillingUsage, so fill the missing completion in the
	// original upstream dialect without discarding cache or modality details.
	if usage.BillingUsage != nil {
		usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(usage.BillingUsage, usage.CompletionTokens)
		if usedInline && usage.BillingUsage.GeminiUsageMetadata != nil {
			// Settlement sums every AUDIO entry, so the inline estimate replaces
			// any upstream AUDIO entry (or clears it when only images were estimated).
			metadata := usage.BillingUsage.GeminiUsageMetadata
			metadata.CandidatesTokensDetails = slices.DeleteFunc(metadata.CandidatesTokensDetails, func(detail dto.GeminiPromptTokensDetails) bool {
				return strings.EqualFold(strings.TrimSpace(detail.Modality), "AUDIO")
			})
			if audioTokens := usage.CompletionTokenDetails.AudioTokens; audioTokens > 0 {
				metadata.CandidatesTokensDetails = append(metadata.CandidatesTokensDetails, dto.GeminiPromptTokensDetails{Modality: "AUDIO", TokenCount: audioTokens})
			}
		}
	} else {
		usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
	}
}

func geminiResponseUsageText(response *dto.GeminiChatResponse) string {
	if response == nil {
		return ""
	}
	var text strings.Builder
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.Text != "" {
				text.WriteString(part.Text)
			}
			// Function calls are most of an agent turn's output.
			if part.FunctionCall != nil {
				text.WriteString(part.FunctionCall.FunctionName)
				args, _ := common.Marshal(part.FunctionCall.Arguments)
				text.Write(args)
			}
		}
	}
	return text.String()
}

// geminiGroundingCounter accumulates Google Search grounding across one
// upstream response (every stream frame and candidate). Gemini 3 bills each
// unique non-empty search query ("we ignore the empty web search queries when
// counting unique queries", ai.google.dev/gemini-api/docs/google-search);
// Gemini 2.5 and older bill once per grounded prompt, counted here when the
// response carries any search query. Both quantities are recorded and the
// tool price table decides which one costs money for a model. Image-search
// queries count like web-search queries; Google documents no separate rule.
// Google documents no response field holding the billed count, so the unique
// query set is the best available evidence, not a guaranteed match.
type geminiGroundingCounter struct {
	queries map[string]struct{}
}

func (g *geminiGroundingCounter) observe(response *dto.GeminiChatResponse) {
	for _, candidate := range response.Candidates {
		metadata := candidate.GroundingMetadata
		if metadata == nil {
			continue
		}
		for _, query := range slices.Concat(metadata.WebSearchQueries, metadata.ImageSearchQueries) {
			query = strings.TrimSpace(query)
			if query == "" {
				continue
			}
			if g.queries == nil {
				g.queries = make(map[string]struct{})
			}
			g.queries[query] = struct{}{}
		}
	}
}

func (g *geminiGroundingCounter) commit(info *relaycommon.RelayInfo) {
	if len(g.queries) == 0 {
		return
	}
	info.SetBillableToolCount(dto.BuildInToolGoogleSearch, len(g.queries))
	info.SetBillableToolCount(relaycommon.GoogleSearchGroundedPromptTool, 1)
}

func countGeminiBillableFunctionCalls(info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) {
	if info == nil || response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.FunctionCall == nil {
				continue
			}
			if part.FunctionCall.WillContinue != nil && *part.FunctionCall.WillContinue {
				continue
			}
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, part.FunctionCall.FunctionName)
		}
	}
}

func buildUsageFromGeminiResponse(c *gin.Context, info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) dto.Usage {
	metadata := response.GetUsageMetadata()
	if dto.HasGeminiUsageMetadataTokens(metadata) {
		usage := buildUsageFromGeminiMetadata(metadata, info.GetEstimatePromptTokens())
		if usage.CompletionTokens == 0 {
			var inlineOutput geminiInlineOutput
			inlineOutput.observe(response)
			patchGeminiZeroCompletionUsage(c, info, &usage, geminiResponseUsageText(response), inlineOutput)
		}
		return usage
	}
	var inlineOutput geminiInlineOutput
	inlineOutput.observe(response)
	usage := service.ResponseText2Usage(c, geminiResponseUsageText(response), info.UpstreamModelName, info.GetEstimatePromptTokens())
	if inlineOutput.fillZeroCompletion(info, usage) {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	attachEstimatedGeminiBillingUsage(usage)
	return *usage
}

const (
	// geminiInlineImageCompletionTokens is the completion estimate for one
	// inline image when upstream reports no completion tokens.
	geminiInlineImageCompletionTokens = 1400
	// geminiAudioTokensPerSecond is Gemini's audio token rate: "Audio tokens
	// correspond to 25 tokens per second of audio"
	// (ai.google.dev/gemini-api/docs/pricing).
	geminiAudioTokensPerSecond = 25
)

// geminiInlineOutput estimates the completion tokens of inline media when
// upstream usageMetadata does not report them. Each image counts
// geminiInlineImageCompletionTokens. PCM audio (audio/l16 or audio/pcm with a
// rate, as Gemini TTS returns) counts geminiAudioTokensPerSecond, with its
// length taken from the 16-bit sample count. Other audio has no measurable
// length here and other media is not image output, so both add nothing.
type geminiInlineOutput struct {
	images int
	audio  time.Duration
}

func (o *geminiInlineOutput) observe(response *dto.GeminiChatResponse) {
	if response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.InlineData == nil {
				continue
			}
			mediaType, params, err := mime.ParseMediaType(part.InlineData.MimeType)
			if err != nil {
				continue
			}
			if strings.HasPrefix(mediaType, "image/") {
				if strings.TrimSpace(part.InlineData.Data) != "" {
					o.images++
				}
				continue
			}
			o.audio += geminiPCMDuration(mediaType, params, part.InlineData.Data)
		}
	}
}

func (o geminiInlineOutput) audioTokensDecimal() decimal.Decimal {
	if o.audio <= 0 {
		return decimal.Zero
	}
	secs := int64(o.audio / time.Second)
	rem := int64(o.audio % time.Second)
	remTokens := (rem*geminiAudioTokensPerSecond + int64(time.Second) - 1) / int64(time.Second)
	return decimal.NewFromInt(secs).
		Mul(decimal.NewFromInt(geminiAudioTokensPerSecond)).
		Add(decimal.NewFromInt(remTokens))
}

func (o geminiInlineOutput) audioTokens() int {
	tokens, _ := common.QuotaFromDecimalChecked(o.audioTokensDecimal())
	return tokens
}

func (o geminiInlineOutput) hasOutput() bool {
	return o.images > 0 || o.audio > 0
}

func (o geminiInlineOutput) completionTokensChecked() (int, *common.QuotaClamp) {
	total := decimal.NewFromInt(int64(o.images)).
		Mul(decimal.NewFromInt(geminiInlineImageCompletionTokens)).
		Add(o.audioTokensDecimal())
	return common.QuotaFromDecimalChecked(total)
}

func (o geminiInlineOutput) completionTokens() int {
	tokens, _ := o.completionTokensChecked()
	return tokens
}

// fillZeroCompletion uses the inline estimate when usage has no completion
// tokens, recording the audio part as audio output so tiered expressions price
// it with ao. It reports whether the estimate was applied.
func (o geminiInlineOutput) fillZeroCompletion(info *relaycommon.RelayInfo, usage *dto.Usage) bool {
	completionTokens, clamp := o.completionTokensChecked()
	if clamp != nil && info != nil && info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
	if completionTokens == 0 || usage.CompletionTokens != 0 {
		return false
	}
	usage.CompletionTokens = completionTokens
	usage.CompletionTokenDetails.AudioTokens = min(o.audioTokens(), completionTokens)
	return true
}

// geminiPCMDuration returns the length of base64 16-bit PCM audio, or 0 when
// the mimeType is not PCM, its rate or channel count is implausible, or the
// data is not valid base64 holding whole 16-bit samples.
func geminiPCMDuration(mediaType string, params map[string]string, data string) time.Duration {
	if mediaType != "audio/l16" && mediaType != "audio/pcm" {
		return 0
	}
	rate, err := strconv.Atoi(params["rate"])
	if err != nil || rate < 8000 || rate > 192000 {
		return 0
	}
	channels := 1
	if value, ok := params["channels"]; ok {
		channels, err = strconv.Atoi(value)
		if err != nil || channels < 1 || channels > 8 {
			return 0
		}
	}
	pcmBytes, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(data)))
	if err != nil {
		return 0
	}
	bytesPerSecond := int64(rate * channels * 2)
	if pcmBytes%int64(channels*2) != 0 {
		return 0
	}
	return time.Duration(pcmBytes/bytesPerSecond)*time.Second +
		time.Duration(pcmBytes%bytesPerSecond)*time.Second/time.Duration(bytesPerSecond)
}

func responseGeminiChat2OpenAI(c *gin.Context, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseGeminiChat2OpenAI(helper.GetResponseID(c), common.GetTimestamp(), response)
}

func streamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	return relayconvert.StreamResponseGeminiChat2OpenAI(geminiResponse)
}

func handleStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	if err := openai.HandleStreamResponse(c, info, "", resp, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent); err != nil {
		return fmt.Errorf("failed to handle stream format: %w", err)
	}
	return nil
}

func handleFinalStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	openai.HandleFinalStreamResponse(c, info, "", resp, resp.Id, resp.Created, resp.Model, resp.GetSystemFingerprint(), resp.Usage, false)
	return nil
}

type geminiStreamOutcome struct {
	abnormalFinishReason    string
	lastFinishReason        string
	hasVisibleOutput        bool
	hasGroundingOutput      bool
	hasHiddenThinkingOutput bool
	errorSent               bool
}

func isGeminiNormalFinishReason(reason string) bool {
	switch reason {
	case "", "FINISH_REASON_UNSPECIFIED", "STOP", "MAX_TOKENS", "CONTINUATION":
		return true
	default:
		return false
	}
}

func isGeminiBusinessRejectionFinishReason(reason string) bool {
	switch reason {
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		return true
	default:
		return false
	}
}

func geminiHasHiddenThinkingOutput(response *dto.GeminiChatResponse) bool {
	if response == nil {
		return false
	}
	metadata := response.GetUsageMetadata()
	if metadata == nil || metadata.ThoughtsTokenCount <= 0 {
		return false
	}
	for _, candidate := range response.Candidates {
		if candidate.FinishReason != nil && *candidate.FinishReason == "MAX_TOKENS" {
			return true
		}
	}
	return false
}

// Observe all candidates, including those that returned partial text before
// a safety refusal or an upstream failure. Neither changes delivered usage.
func observeGeminiCandidates(info *relaycommon.RelayInfo, response *dto.GeminiChatResponse, terminals relaycommon.CandidateTerminals) {
	multi := len(response.Candidates) > 1 || info.RequestedCandidates() > 1
	httpMulti := terminals == nil && multi
	if httpMulti {
		terminals = make(relaycommon.CandidateTerminals)
	}
	for _, candidate := range response.Candidates {
		finished := candidate.FinishReason != nil && *candidate.FinishReason != "" && *candidate.FinishReason != "FINISH_REASON_UNSPECIFIED"
		if terminals != nil {
			single := dto.GeminiChatResponse{
				Candidates:       []dto.GeminiChatCandidate{candidate},
				UsageMetadata:    response.UsageMetadata,
				HasUsageMetadata: response.HasUsageMetadata,
			}
			terminals.Observe(candidate.Index, finished, geminiHasGeneratedOutput(&single) || geminiHasGroundingQueries(&single) || geminiHasHiddenThinkingOutput(&single))
		}
		for _, part := range candidate.Content.Parts {
			inline := part.InlineData
			file := part.FileData
			if inline != nil && strings.HasPrefix(strings.ToLower(inline.MimeType), "image/") && strings.TrimSpace(inline.Data) != "" ||
				file != nil && strings.HasPrefix(strings.ToLower(file.MimeType), "image/") && file.FileUri != "" {
				info.ImageOutput = true
			}
		}
		if !finished || isGeminiNormalFinishReason(*candidate.FinishReason) {
			continue
		}
		if isGeminiBusinessRejectionFinishReason(*candidate.FinishReason) {
			info.PerformanceBusinessRejection = true
		} else {
			info.HTTPResponseStatus().MarkFailed(string(types.ErrorCodeBadResponse), "upstream_error", 0)
		}
	}
	if httpMulti {
		info.HTTPResponseStatus()
		terminals.Finish(info)
		if len(terminals) != len(response.Candidates) {
			info.StreamStatus.MarkFailed("duplicate_candidate", "upstream_error", 0)
		}
	}
}

func geminiHasGeneratedOutput(response *dto.GeminiChatResponse) bool {
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if strings.TrimSpace(part.Text) != "" || part.InlineData != nil && strings.TrimSpace(part.InlineData.Data) != "" ||
				part.FileData != nil && part.FileData.FileUri != "" ||
				part.FunctionCall != nil && (part.FunctionCall.FunctionName != "" || part.FunctionCall.Arguments != nil || len(part.FunctionCall.PartialArgs) > 0) ||
				part.ExecutableCode != nil && part.ExecutableCode.Code != "" ||
				part.CodeExecutionResult != nil && part.CodeExecutionResult.Output != "" {
				return true
			}
		}
	}
	return false
}

func geminiAbnormalFinishReason(response *dto.GeminiChatResponse) string {
	if response == nil {
		return ""
	}
	for _, candidate := range response.Candidates {
		if candidate.FinishReason == nil || *candidate.FinishReason == "" || *candidate.FinishReason == "FINISH_REASON_UNSPECIFIED" {
			continue
		}
		if !isGeminiNormalFinishReason(*candidate.FinishReason) && !isGeminiBusinessRejectionFinishReason(*candidate.FinishReason) {
			return *candidate.FinishReason
		}
	}
	return ""
}

func geminiHasGroundingQueries(response *dto.GeminiChatResponse) bool {
	if response == nil {
		return false
	}
	for _, candidate := range response.Candidates {
		if candidate.GroundingMetadata == nil {
			continue
		}
		if len(candidate.GroundingMetadata.WebSearchQueries) > 0 ||
			len(candidate.GroundingMetadata.ImageSearchQueries) > 0 ||
			len(candidate.GroundingMetadata.RetrievalQueries) > 0 {
			return true
		}
	}
	return false
}

func geminiHasRenderablePart(response *dto.GeminiChatResponse) bool {
	if response == nil {
		return false
	}
	if geminiHasGroundingQueries(response) {
		return true
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.Text != "" ||
				part.FunctionCall != nil ||
				part.InlineData != nil ||
				part.ExecutableCode != nil ||
				part.CodeExecutionResult != nil {
				return true
			}
		}
	}
	return false
}

func geminiHasVisibleOutput(response *dto.GeminiChatResponse) bool {
	if response == nil {
		return false
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if (!part.Thought && part.Text != "") ||
				part.FunctionCall != nil ||
				part.InlineData != nil ||
				part.ExecutableCode != nil ||
				part.CodeExecutionResult != nil {
				return true
			}
		}
	}
	return false
}

func geminiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (*dto.Usage, *types.NewAPIError) {
	usage, _, err := geminiStreamHandlerWithOutcome(c, info, resp, callback)
	return usage, err
}

func geminiStreamHandlerWithOutcome(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (*dto.Usage, geminiStreamOutcome, *types.NewAPIError) {
	var usage = &dto.Usage{}
	var outcome geminiStreamOutcome
	terminals := make(relaycommon.CandidateTerminals)
	maxTokensCandidates := make(map[int64]struct{})
	var inlineOutput geminiInlineOutput
	var hasBillableUsageMetadata bool
	var streamErr error
	var protocolErr *types.NewAPIError
	var accumulatedUsageMetadata *dto.GeminiUsageMetadata
	var grounding geminiGroundingCounter
	receivedEvent := false
	responseText := strings.Builder{}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		receivedEvent = true
		var geminiResponse dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(data, &geminiResponse); err != nil {
			streamErr = fmt.Errorf("unmarshal Gemini stream response: %w", err)
			sr.Stop(streamErr)
			return
		}

		if strings.Contains(data, `"error"`) {
			if failure := geminiError(common.StringToByteSlice(data)); failure != nil {
				protocolErr = failure
				sr.Stop(failure)
				return
			}
		}
		observeGeminiCandidates(info, &geminiResponse, terminals)
		if info.TrafficFirstOutputTime.IsZero() && geminiHasGeneratedOutput(&geminiResponse) {
			info.MarkTrafficOutput(sr.ReceivedAt)
		}
		if !outcome.hasVisibleOutput && geminiHasVisibleOutput(&geminiResponse) {
			outcome.hasVisibleOutput = true
		}
		if !outcome.hasGroundingOutput && geminiHasGroundingQueries(&geminiResponse) {
			outcome.hasGroundingOutput = true
		}
		if len(geminiResponse.Candidates) == 0 && geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			info.PerformanceBusinessRejection = true
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
		}
		info.ObserveResponseModel(geminiResponse.ModelVersion)
		for _, candidate := range geminiResponse.Candidates {
			if candidate.FinishReason == nil || *candidate.FinishReason == "" || *candidate.FinishReason == "FINISH_REASON_UNSPECIFIED" {
				continue
			}
			outcome.lastFinishReason = *candidate.FinishReason
			if *candidate.FinishReason == "MAX_TOKENS" {
				maxTokensCandidates[candidate.Index] = struct{}{}
			}
			if !isGeminiNormalFinishReason(*candidate.FinishReason) && !isGeminiBusinessRejectionFinishReason(*candidate.FinishReason) {
				outcome.abnormalFinishReason = *candidate.FinishReason
				logger.LogWarn(c, fmt.Sprintf("Gemini abnormal finishReason=%s model=%s", *candidate.FinishReason, info.UpstreamModelName))
			}
		}

		// Commit on every frame so a client abort keeps the queries seen so far.
		grounding.observe(&geminiResponse)
		grounding.commit(info)
		countGeminiBillableFunctionCalls(info, &geminiResponse)

		// 统计图片和音频输出
		inlineOutput.observe(&geminiResponse)
		responseText.WriteString(geminiResponseUsageText(&geminiResponse))

		// 更新使用量统计
		if metadata := geminiResponse.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
			accumulatedUsageMetadata = dto.MergeGeminiUsageMetadataNonZero(accumulatedUsageMetadata, metadata)
			mappedUsage := buildUsageFromGeminiMetadata(accumulatedUsageMetadata, info.GetEstimatePromptTokens())
			*usage = mappedUsage
			hasBillableUsageMetadata = true
		}

		if !callback(data, &geminiResponse) {
			if isGeminiDownstreamStop(c, info) {
				sr.Stop(nil)
				return
			}
			streamErr = errors.New("Gemini stream callback stopped")
			sr.Stop(streamErr)
		}
	})
	if len(maxTokensCandidates) > 0 && accumulatedUsageMetadata != nil && accumulatedUsageMetadata.ThoughtsTokenCount > 0 {
		outcome.hasHiddenThinkingOutput = true
		for idx := range maxTokensCandidates {
			terminals.Observe(idx, true, true)
		}
	}
	terminals.Finish(info)
	if streamErr != nil && !isGeminiDownstreamStop(c, info) {
		info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponseBody), "upstream_error", http.StatusBadGateway)
		protocolErr = types.NewOpenAIError(errors.New("invalid upstream Gemini stream"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	if protocolErr != nil && (info.TrafficFirstOutputTime.IsZero() || !helper.HasWrittenStreamPayload(c) && info.SendResponseCount == 0) {
		return nil, outcome, protocolErr
	}
	if info.TrafficFirstOutputTime.IsZero() && !outcome.hasGroundingOutput && !info.PerformanceBusinessRejection && !outcome.hasHiddenThinkingOutput && streamErr == nil && receivedEvent && !isGeminiDownstreamStop(c, info) {
		return nil, outcome, helper.EmptyResponse()
	}

	if !hasBillableUsageMetadata {
		if info.ReceivedResponseCount > 0 {
			usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		} else {
			usage = &dto.Usage{}
		}
		if inlineOutput.fillZeroCompletion(info, usage) {
			usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
			common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
		}
		attachEstimatedGeminiBillingUsage(usage)
	} else {
		patchGeminiZeroCompletionUsage(c, info, usage, responseText.String(), inlineOutput)
	}

	if info.RelayFormat == types.RelayFormatGemini && protocolErr == nil && info.StreamStatus.ResponseFailed() && !info.PerformanceBusinessRejection {
		protocolErr = types.NewOpenAIError(errors.New("incomplete Gemini stream"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	if protocolErr != nil {
		if info.RelayFormat == types.RelayFormatOpenAIResponses {
			return usage, outcome, protocolErr
		}
		service.RecordPostOutputViolationError(info, protocolErr)
		helper.WriteStreamError(c, info.RelayFormat, protocolErr)
		outcome.errorSent = true
		return usage, outcome, nil
	}
	wroteToClient := (info != nil && info.SendResponseCount > 0) || helper.HasWrittenStreamPayload(c)
	if streamErr != nil {
		if wroteToClient {
			logger.LogWarn(c, common.LogText("Gemini stream error after output written, billing delivered usage: %v", streamErr))
			return usage, outcome, nil
		}
		return nil, outcome, types.NewOpenAIError(streamErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if !wroteToClient {
		if isGeminiDownstreamStop(c, info) {
			return nil, outcome, types.NewError(
				errors.New("client disconnected before first response frame"),
				types.ErrorCodeRequestCancelled,
				types.ErrOptionWithStatusCode(499),
				types.ErrOptionWithSkipRetry(),
			)
		}
		if !receivedEvent {
			return nil, outcome, types.NewOpenAIError(errors.New("empty upstream stream response"), types.ErrorCodeEmptyResponse, http.StatusInternalServerError)
		}
	}
	if info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() {
		logger.LogWarn(c, common.LogText("Gemini stream ended unexpectedly: %s", info.StreamStatus.Summary()))
	} else if !isGeminiDownstreamStop(c, info) && !outcome.hasVisibleOutput && info.ReceivedResponseCount > 0 {
		logger.LogWarn(c, fmt.Sprintf("Gemini stream finished with empty visible output: model=%s finishReason=%s received=%d", info.UpstreamModelName, outcome.lastFinishReason, info.ReceivedResponseCount))
	}

	return usage, outcome, nil
}

func isGeminiDownstreamStop(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return true
	}
	return info != nil && info.StreamStatus != nil &&
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone
}

func GeminiChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	id := helper.GetResponseID(c)
	createAt := common.GetTimestamp()
	finishReason := constant.FinishReasonStop
	toolCallIndexByChoice := make(map[int]map[string]int)
	nextToolCallIndexByChoice := make(map[int]int)
	pendingStop := false

	usage, outcome, err := geminiStreamHandlerWithOutcome(c, info, resp, func(data string, geminiResponse *dto.GeminiChatResponse) bool {
		if geminiAbnormalFinishReason(geminiResponse) != "" && !geminiHasVisibleOutput(geminiResponse) {
			return true
		}
		if info.SendResponseCount == 0 && !geminiHasRenderablePart(geminiResponse) &&
			!(len(geminiResponse.Candidates) > 0 && (info.PerformanceBusinessRejection || geminiHasHiddenThinkingOutput(geminiResponse))) {
			return true
		}
		response, isStop := streamResponseGeminiChat2OpenAI(geminiResponse)

		response.Id = id
		response.Created = createAt
		response.Model = info.UpstreamModelName
		if response.IsToolCall() {
			finishReason = constant.FinishReasonToolCalls
			if info.RelayFormat == types.RelayFormatClaude {
				for choiceIdx := range response.Choices {
					response.Choices[choiceIdx].FinishReason = nil
				}
			}
		}
		for choiceIdx := range response.Choices {
			choiceKey := response.Choices[choiceIdx].Index
			for toolIdx := range response.Choices[choiceIdx].Delta.ToolCalls {
				tool := &response.Choices[choiceIdx].Delta.ToolCalls[toolIdx]
				if tool.ID == "" {
					continue
				}
				m := toolCallIndexByChoice[choiceKey]
				if m == nil {
					m = make(map[string]int)
					toolCallIndexByChoice[choiceKey] = m
				}
				if idx, ok := m[tool.ID]; ok {
					tool.SetIndex(idx)
					continue
				}
				idx := nextToolCallIndexByChoice[choiceKey]
				nextToolCallIndexByChoice[choiceKey] = idx + 1
				m[tool.ID] = idx
				tool.SetIndex(idx)
			}
		}

		logger.LogDebug(c, "info.SendResponseCount = %d", info.SendResponseCount)
		if info.SendResponseCount == 0 {
			// send first response
			emptyResponse := helper.GenerateStartEmptyResponse(id, createAt, info.UpstreamModelName, nil)
			// Claude message_start is emitted from this first OpenAI chunk.
			// Carry upstream usage when the current Gemini frame provided it.
			emptyResponse.Usage = response.Usage
			if response.IsToolCall() {
				if len(emptyResponse.Choices) > 0 && len(response.Choices) > 0 {
					toolCalls := response.Choices[0].Delta.ToolCalls
					copiedToolCalls := make([]dto.ToolCallResponse, len(toolCalls))
					for idx := range toolCalls {
						copiedToolCalls[idx] = toolCalls[idx]
						copiedToolCalls[idx].Function.Arguments = ""
					}
					emptyResponse.Choices[0].Delta.ToolCalls = copiedToolCalls
				}
				finishReason = constant.FinishReasonToolCalls
				err := handleStream(c, info, emptyResponse)
				if err != nil {
					logger.LogError(c, err.Error())
					if info != nil && info.StreamStatus != nil {
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
					}
					return false
				}

				response.ClearToolCalls()
				if response.IsFinished() {
					response.Choices[0].FinishReason = nil
				}
			} else {
				err := handleStream(c, info, emptyResponse)
				if err != nil {
					logger.LogError(c, err.Error())
					if info != nil && info.StreamStatus != nil {
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
					}
					return false
				}
			}
		}

		err := handleStream(c, info, response)
		if err != nil {
			logger.LogError(c, err.Error())
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			return false
		}
		if isStop {
			if info.RelayFormat != types.RelayFormatClaude {
				pendingStop = true
			}
		}
		return true
	})

	if err != nil {
		return nil, err
	}

	if info.StreamStatus.ResponseFailed() && outcome.abnormalFinishReason == "" {
		if !outcome.errorSent {
			helper.WriteStreamError(c, info.RelayFormat, types.NewOpenAIError(errors.New("incomplete Gemini stream"), types.ErrorCodeBadResponse, http.StatusBadGateway))
		}
		return usage, nil
	}
	streamNormallyEnded := info.StreamStatus == nil || info.StreamStatus.IsNormalEnd()
	hasAcceptedNoVisibleOutput := info.PerformanceBusinessRejection || outcome.hasHiddenThinkingOutput
	if !isGeminiDownstreamStop(c, info) && info.SendResponseCount == 0 && !helper.HasWrittenStreamPayload(c) && (!streamNormallyEnded || (!outcome.hasVisibleOutput && !hasAcceptedNoVisibleOutput)) {
		var errMsg string
		errCode := types.ErrorCodeEmptyResponse
		if outcome.abnormalFinishReason != "" {
			errMsg = fmt.Sprintf("gemini stream stopped abnormally: finishReason=%s", outcome.abnormalFinishReason)
			errCode = types.ErrorCodeBadResponse
		} else if !streamNormallyEnded {
			errMsg = fmt.Sprintf("gemini stream ended unexpectedly: %s", info.StreamStatus.Summary())
			errCode = types.ErrorCodeBadResponse
		} else {
			errMsg = fmt.Sprintf("gemini stream finished with empty visible output: finishReason=%s", outcome.lastFinishReason)
		}
		return nil, types.NewOpenAIError(errors.New(errMsg), errCode, http.StatusInternalServerError)
	}
	if !isGeminiDownstreamStop(c, info) && (outcome.abnormalFinishReason != "" || (streamNormallyEnded && !outcome.hasVisibleOutput && !hasAcceptedNoVisibleOutput)) {
		var errMsg string
		errCode := types.ErrorCodeEmptyResponse
		if outcome.abnormalFinishReason != "" {
			errMsg = fmt.Sprintf("gemini stream stopped abnormally: finishReason=%s", outcome.abnormalFinishReason)
			errCode = types.ErrorCodeBadResponse
		} else {
			errMsg = fmt.Sprintf("gemini stream finished with empty visible output: finishReason=%s", outcome.lastFinishReason)
		}
		if info.SendResponseCount == 0 {
			return nil, types.NewOpenAIError(errors.New(errMsg), errCode, http.StatusInternalServerError)
		}
		if info.StreamStatus != nil && !info.StreamStatus.ResponseFailed() {
			info.StreamStatus.MarkFailed(string(errCode), "server_error", http.StatusInternalServerError)
		}
		if info.RelayFormat == types.RelayFormatClaude {
			_ = helper.ClaudeData(c, dto.ClaudeResponse{
				Type:  "error",
				Error: map[string]any{"type": "api_error", "message": errMsg},
			})
		} else {
			_ = helper.ObjectData(c, map[string]any{
				"error": map[string]any{"message": errMsg, "type": "server_error"},
			})
			helper.Done(c)
		}
		return usage, nil
	}

	if !isGeminiDownstreamStop(c, info) && info.SendResponseCount == 0 && !helper.HasWrittenStreamPayload(c) && hasAcceptedNoVisibleOutput {
		if info.PerformanceBusinessRejection {
			finishReason = constant.FinishReasonContentFilter
		} else if outcome.hasHiddenThinkingOutput {
			finishReason = constant.FinishReasonLength
		}
		emptyResponse := helper.GenerateStartEmptyResponse(id, createAt, info.UpstreamModelName, nil)
		if err := handleStream(c, info, emptyResponse); err != nil {
			logger.LogError(c, err.Error())
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
			}
			return usage, nil
		}
		if info.RelayFormat != types.RelayFormatClaude {
			pendingStop = true
		}
	}

	if pendingStop && info.RelayFormat != types.RelayFormatClaude {
		_ = handleStream(c, info, helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, finishReason))
	}

	response := helper.GenerateFinalUsageResponse(id, createAt, info.UpstreamModelName, *usage)
	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil && !info.ClaudeConvertInfo.Done {
		response = helper.GenerateStopResponse(id, createAt, info.UpstreamModelName, finishReason)
		response.Usage = usage
	}
	handleErr := handleFinalStream(c, info, response)
	if handleErr != nil {
		common.SysLog(common.LogText("send final response failed: %s", handleErr.Error()))
	}
	return usage, nil
}

// A successful HTTP transport can still carry a Gemini error envelope.
// Check it before any decoder estimates usage or converts an empty result.
func readGeminiResponseBody(c *gin.Context, resp *http.Response) ([]byte, *types.NewAPIError) {
	body, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeBadResponseBody)
	if apiErr != nil {
		return nil, apiErr
	}
	if failure := geminiError(body); failure != nil {
		return nil, failure
	}
	return body, nil
}

func geminiError(body []byte) *types.NewAPIError {
	failure, status := openai.ExtractEmbeddedOpenAIError(body, http.StatusBadGateway)
	if name := gjson.GetBytes(body, "error.status").Str; name != "" {
		if failure == nil {
			failure = &types.OpenAIError{}
			status = http.StatusBadGateway
		}
		failure.Type = name
	}
	if failure == nil {
		return nil
	}
	return types.WithOpenAIError(*failure, status)
}

func GeminiChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp != nil {
		defer service.CloseResponseBodyGracefully(resp)
	}
	responseBody, apiErr := readGeminiResponseBody(c, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	var err error
	logger.LogDebug(c, "Gemini response body: %s", responseBody)
	var geminiResponse dto.GeminiChatResponse
	err = common.Unmarshal(responseBody, &geminiResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	info.ObserveResponseModel(geminiResponse.ModelVersion)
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

			switch info.RelayFormat {
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(common.UpstreamAddresses(c)...),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(common.UpstreamAddresses(c)...),
				})
			}
			return &usage, nil
		}

		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
		newAPIError := types.NewOpenAIError(
			errors.New("empty response from Gemini API"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
		return nil, newAPIError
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
	fullTextResponse := responseGeminiChat2OpenAI(c, &geminiResponse)
	fullTextResponse.Model = info.UpstreamModelName
	usage := buildUsageFromGeminiResponse(c, info, &geminiResponse)

	fullTextResponse.Usage = usage

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		responseBody, err = common.Marshal(fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		convertResult, err := service.ConvertResponse(c, info, types.RelayFormatClaude, fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		break
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usage, nil
}

func GeminiEmbeddingHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, apiErr := readGeminiResponseBody(c, resp)
	if apiErr != nil {
		return nil, apiErr
	}

	var geminiResponse dto.GeminiBatchEmbeddingResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// convert to openai format response
	openAIResponse := dto.OpenAIEmbeddingResponse{
		Object: "list",
		Data:   make([]dto.OpenAIEmbeddingResponseItem, 0, len(geminiResponse.Embeddings)),
		Model:  info.UpstreamModelName,
	}

	if !validGeminiEmbeddings(geminiResponse.Embeddings) {
		return nil, helper.EmptyResponse()
	}
	for i, embedding := range geminiResponse.Embeddings {
		openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
			Object:    "embedding",
			Embedding: embedding.Values,
			Index:     i,
		})
	}

	// calculate usage
	// https://ai.google.dev/gemini-api/docs/pricing?hl=zh-cn#text-embedding-004
	// Google has not yet clarified how embedding models will be billed
	// refer to openai billing method to use input tokens billing
	// https://platform.openai.com/docs/guides/embeddings#what-are-embeddings
	var usage *dto.Usage
	if upstream := geminiResponse.UsageMetadata.GeminiUsageMetadata(); upstream != nil {
		upstreamUsage := buildUsageFromGeminiMetadata(upstream, info.GetEstimatePromptTokens())
		usage = &upstreamUsage
	} else {
		usage = service.ResponseText2Usage(c, "", info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	openAIResponse.Usage = *usage

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	service.IOCopyBytesGracefully(c, resp, jsonResponse)
	return usage, nil
}

func GeminiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp != nil {
		defer service.CloseResponseBodyGracefully(resp)
	}
	helper.StopStreamKeepAlive(c)
	responseBody, apiErr := readGeminiResponseBody(c, resp)
	if apiErr != nil {
		return nil, apiErr
	}

	var geminiResponse dto.GeminiImageResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if len(geminiResponse.Predictions) == 0 {
		return nil, types.NewOpenAIError(errors.New("no images generated"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// convert to openai format response
	openAIResponse := dto.ImageResponse{
		Created: common.GetTimestamp(),
		Data:    make([]dto.ImageData, 0, len(geminiResponse.Predictions)),
	}

	var filteredReasons []string
	var markdownImages []string
	for _, prediction := range geminiResponse.Predictions {
		if reason := strings.TrimSpace(prediction.RaiFilteredReason); reason != "" {
			if !slices.Contains(filteredReasons, reason) {
				filteredReasons = append(filteredReasons, reason)
			}
			continue // skip filtered image
		}
		if strings.TrimSpace(prediction.BytesBase64Encoded) == "" {
			continue // skip empty image
		}
		openAIResponse.Data = append(openAIResponse.Data, dto.ImageData{
			B64Json: prediction.BytesBase64Encoded,
		})
		mimeType := strings.TrimSpace(prediction.MimeType)
		if mimeType == "" {
			mimeType = "image/png"
		}
		markdownImages = append(markdownImages, fmt.Sprintf("![image](data:%s;base64,%s)", mimeType, prediction.BytesBase64Encoded))
	}

	if len(openAIResponse.Data) == 0 {
		errMsg := "no images generated"
		if len(filteredReasons) > 0 {
			errMsg = fmt.Sprintf("no images generated: %s", strings.Join(filteredReasons, "; "))
		}
		return nil, types.NewOpenAIError(errors.New(errMsg), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	// https://github.com/google-gemini/cookbook/blob/719a27d752aac33f39de18a8d3cb42a70874917e/quickstarts/Counting_Tokens.ipynb
	// each image has fixed 258 tokens
	const imageTokens = 258
	generatedImages := len(openAIResponse.Data)
	info.ImageOutput = true
	if info != nil {
		info.UpdateImageCount(int64(generatedImages))
	}

	usage := &dto.Usage{
		PromptTokens:     imageTokens * generatedImages, // each generated image has fixed 258 tokens
		CompletionTokens: 0,                             // image generation does not calculate completion tokens
		TotalTokens:      imageTokens * generatedImages,
	}

	if info != nil && info.IsStream && info.RelayFormat == types.RelayFormatOpenAI {
		helper.StopStreamKeepAlive(c)
		helper.SetEventStreamHeaders(c)
		info.SetFirstResponseTime()
		if len(markdownImages) > 0 {
			info.MarkTrafficOutput(time.Now())
		}

		responseID := helper.GetResponseID(c)
		created := common.GetTimestamp()
		content := strings.Join(markdownImages, "\n")
		contentChunk := dto.ChatCompletionsStreamResponse{
			Id:      responseID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   info.UpstreamModelName,
			Choices: []dto.ChatCompletionsStreamResponseChoice{
				{
					Index: 0,
					Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
						Role:    "assistant",
						Content: &content,
					},
				},
			},
		}
		if writeErr := helper.ObjectData(c, contentChunk); writeErr != nil {
			if info.StreamStatus == nil {
				info.StreamStatus = relaycommon.NewStreamStatus()
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			return usage, nil
		}
		info.SendResponseCount++

		finishReason := constant.FinishReasonStop
		stopChunk := dto.ChatCompletionsStreamResponse{
			Id:      responseID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   info.UpstreamModelName,
			Choices: []dto.ChatCompletionsStreamResponseChoice{
				{
					Index:        0,
					FinishReason: &finishReason,
				},
			},
		}
		if info.ShouldIncludeUsage {
			stopChunk.Usage = usage
		}
		if writeErr := helper.ObjectData(c, stopChunk); writeErr != nil {
			if info.StreamStatus == nil {
				info.StreamStatus = relaycommon.NewStreamStatus()
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			return usage, nil
		}
		info.SendResponseCount++

		helper.Done(c)
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		info.StreamStatus.MarkCompleted()
		return usage, nil
	}

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewError(jsonErr, types.ErrorCodeBadResponseBody)
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)

	return usage, nil
}

type GeminiModelsResponse struct {
	Models        []appdto.GeminiModel `json:"models"`
	NextPageToken string               `json:"nextPageToken"`
}

func FetchGeminiModels(baseURL, apiKey string, setting appdto.ChannelSettings) ([]string, error) {
	client, err := service.GetHttpClientWithProxySettings(setting.Proxy, setting)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP client: %v", common.SanitizeOutboundError(err, apiKey))
	}
	noRedirectClient := *client
	noRedirectClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	allModels := make([]string, 0)
	nextPageToken := ""
	maxPages := 100 // Safety limit to prevent infinite loops

	for range maxPages {
		reqURL := fmt.Sprintf("%s/v1beta/models", baseURL)
		if nextPageToken != "" {
			reqURL = fmt.Sprintf("%s?pageToken=%s", reqURL, url.QueryEscape(nextPageToken))
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		request, err := http.NewRequestWithContext(ctx, "GET", reqURL, nil)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("failed to create request: %v", common.SanitizeOutboundError(err, apiKey))
		}

		request.Header.Set("x-goog-api-key", apiKey)

		response, err := noRedirectClient.Do(request)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("request failed: %v", common.SanitizeOutboundError(err, apiKey))
		}

		if response.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			response.Body.Close()
			cancel()
			return nil, fmt.Errorf("upstream returned status %d", response.StatusCode)
		}

		body, err := io.ReadAll(io.LimitReader(response.Body, 10<<20))
		response.Body.Close()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("failed to read response: %v", err)
		}

		var modelsResponse GeminiModelsResponse
		if err = common.Unmarshal(body, &modelsResponse); err != nil {
			return nil, fmt.Errorf("failed to parse response: %v", err)
		}

		for _, model := range modelsResponse.Models {
			modelNameValue, ok := model.Name.(string)
			if !ok {
				continue
			}
			modelName := strings.TrimPrefix(modelNameValue, "models/")
			allModels = append(allModels, modelName)
		}

		nextPageToken = modelsResponse.NextPageToken
		if nextPageToken == "" {
			break
		}
	}

	return allModels, nil
}
