package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/tokenkit"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// ResponsesUsageAccumulator owns the accounting facts for one Responses stream.
// HTTP SSE and WebSocket transports feed the same events into it, then settle
// Finish's usage through the normal text billing path, including interrupted
// streams. Observe and Finish must be called by the same stream owner.
type ResponsesUsageAccumulator struct {
	info           *relaycommon.RelayInfo
	usage          *dto.Usage
	outputText     strings.Builder
	imageCounter   relaycommon.ImageGenerationCallCounter
	imageCommitted bool
	started        bool
	finished       bool
}

func NewResponsesUsageAccumulator(info *relaycommon.RelayInfo) *ResponsesUsageAccumulator {
	return &ResponsesUsageAccumulator{info: info, usage: &dto.Usage{}}
}

// Observe feeds one decoded stream event. raw is the same event's wire bytes;
// the vendor tool-usage reader runs on it once, at the terminal event.
func (a *ResponsesUsageAccumulator) Observe(event *dto.ResponsesStreamResponse, raw []byte) {
	if a == nil || event == nil || a.finished {
		return
	}
	if event.Response != nil {
		a.info.ObserveResponseModel(event.Response.Model)
	}
	a.started = true
	ObserveResponsesOutcome(a.info, event, raw)
	switch event.Type {
	case "response.completed", "response.done", "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
		if event.Response != nil {
			ApplyResponsesUsage(a.usage, event.Response.Usage)
			if a.outputText.Len() == 0 {
				// Some upstreams carry the output only on the terminal event.
				a.outputText.WriteString(relayconvert.ExtractOutputTextFromResponses(event.Response))
			}
		}
		// Vendor counts are cumulative on the terminal event and replace the
		// web_search_call items counted from output_item.done.
		a.info.ApplyVendorToolUsage(raw)
		if a.imageCommitted {
			return
		}
		// Images that completed before any terminal, failed ones included,
		// were delivered and stay billable; Observe still skips unfinished
		// image items.
		if event.Response != nil {
			for i := range event.Response.Output {
				a.imageCounter.Observe(&event.Response.Output[i], &i)
			}
		}
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	case "response.output_text.delta", "response.function_call_arguments.delta",
		"response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		// Every delta kind here is generated output that upstream bills as
		// output tokens, so all of them feed the missing-usage estimate.
		a.outputText.WriteString(event.Delta)
	case dto.ResponsesOutputTypeItemDone:
		if event.Item == nil {
			return
		}
		switch event.Item.Type {
		case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
			a.info.CountBillableToolCall(event.Item.Type, event.Item.Name)
		case dto.ResponsesOutputTypeImageGenerationCall:
			if !a.imageCommitted {
				a.imageCounter.Observe(event.Item, event.OutputIndex)
			}
		}
	}
}

func (a *ResponsesUsageAccumulator) Finish() *dto.Usage {
	if a.finished {
		return a.usage
	}
	a.finished = true
	// A final image item can already have reached the client before the stream
	// disconnects, so completed tool usage is retained even without a terminal.
	if !a.imageCommitted {
		a.imageCounter.Commit(a.info)
		a.imageCommitted = true
	}
	patchedCompletion := false
	if a.usage.CompletionTokens == 0 {
		if output := a.outputText.String(); output != "" {
			a.usage.CompletionTokens = tokenkit.Count(a.info.GetUpstreamModelName(), output)
			patchedCompletion = a.usage.CompletionTokens > 0
		}
	}
	// Upstream bills the prompt as soon as it starts generating, so a stream
	// that produced any event but no usage still owes its input tokens unless
	// upstream reported an explicit failure.
	billsPrompt := a.usage.CompletionTokens != 0 || (a.started && !a.info.StreamStatus.ResponseFailed())
	patchedPrompt := false
	if a.usage.PromptTokens == 0 && billsPrompt {
		a.usage.PromptTokens = a.info.GetEstimatePromptTokens()
		patchedPrompt = a.usage.PromptTokens > 0
	}
	a.usage.TotalTokens = a.usage.PromptTokens + a.usage.CompletionTokens
	if a.usage.BillingUsage != nil {
		if patchedPrompt {
			a.usage.BillingUsage = dto.CloneBillingUsageWithEstimatedPrompt(a.usage.BillingUsage, a.usage.PromptTokens)
		}
		if patchedCompletion {
			a.usage.BillingUsage = dto.CloneBillingUsageWithEstimatedCompletion(a.usage.BillingUsage, a.usage.CompletionTokens)
		}
	}
	return a.usage
}

// ObserveResponsesFailure keeps the first-frame WebSocket rejection and the
// streaming outcome on the same upstream error and status. Status details
// are absent from the DTO but can carry the only reason for a failed turn.
func ObserveResponsesFailure(stream *relaycommon.StreamStatus, event *dto.ResponsesStreamResponse, raw ...[]byte) (types.OpenAIError, int) {
	var envelope gjson.Result
	var failure types.OpenAIError
	status := 0
	if len(raw) > 0 {
		envelope = gjson.ParseBytes(raw[0])
		if outer := envelope.Get("error"); outer.IsObject() {
			_ = common.UnmarshalJsonStr(outer.Raw, &failure)
		}
		for _, field := range []string{"status_code", "status", "error.status_code", "error.status",
			"status_details.error.status_code", "status_details.error.status", "response.error.status_code", "response.error.status", "response.status_details.error.status_code", "response.status_details.error.status"} {
			if n := envelope.Get(field).Int(); n >= 400 && n <= 599 {
				status = int(n)
				break
			}
		}
	}
	if event.Response != nil {
		if inner := event.Response.GetOpenAIError(); inner != nil {
			if inner.Code != nil {
				failure.Code = inner.Code
			}
			if inner.Type != "" {
				failure.Type = inner.Type
			}
			if inner.Message != "" {
				failure.Message = inner.Message
			}
			if inner.Param != "" {
				failure.Param = inner.Param
			}
		}
	}
	details := envelope.Get("response.status_details.error")
	if !details.IsObject() {
		details = envelope.Get("status_details.error")
	}
	if details.IsObject() {
		_ = common.UnmarshalJsonStr(details.Raw, &failure)
	}
	if failure.Message == "" {
		failure.Message = event.Message
	}
	if failure.Code == nil && event.Code != "" {
		failure.Code = event.Code
	}
	code := ""
	if failure.Code != nil {
		code = fmt.Sprint(failure.Code)
	}
	stream.MarkFailed(code, failure.Type, status, failure.Message)
	return failure, status
}

func responsesItemRefused(item *dto.ResponsesOutput) bool {
	for _, part := range item.Content {
		if part.Type == "refusal" {
			return true
		}
	}
	return false
}

func responsesRefused(event *dto.ResponsesStreamResponse) bool {
	switch event.Type {
	case "response.refusal.delta", "response.refusal.done":
		return true
	case "response.content_part.added", "response.content_part.done":
		if part, ok := event.Part.(map[string]any); ok && part["type"] == "refusal" {
			return true
		}
	}
	if event.Item != nil && responsesItemRefused(event.Item) {
		return true
	}
	if event.Response != nil {
		for i := range event.Response.Output {
			if responsesItemRefused(&event.Response.Output[i]) {
				return true
			}
		}
	}
	return false
}

// ObserveResponsesOutcome records the protocol outcome of one Responses event
// on the stream status for health classification. Only codes and types are
// kept; messages never leave the event.
func ObserveResponsesOutcome(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse, raw ...[]byte) {
	if info == nil || event == nil {
		return
	}
	if responsesRefused(event) || (event.Response != nil && event.Response.IncompleteDetails != nil && strings.EqualFold(strings.TrimSpace(event.Response.IncompleteDetails.Reason), "content_filter")) {
		info.PerformanceBusinessRejection = true
	}
	if info.StreamStatus == nil {
		return
	}
	var responseStatus string
	if event.Response != nil {
		_ = common.Unmarshal(event.Response.Status, &responseStatus)
	}
	switch {
	case event.Type == "error" || event.Type == "response.failed" || event.Type == "response.error" || responseStatus == "failed":
		ObserveResponsesFailure(info.StreamStatus, event, raw...)
	case event.Type == "response.incomplete" || responseStatus == "incomplete":
		reason := ""
		if event.Response != nil && event.Response.IncompleteDetails != nil {
			reason = event.Response.IncompleteDetails.Reason
		}
		info.StreamStatus.MarkIncomplete(reason)
	case event.Type == "response.cancelled" || event.Type == "response.canceled" || responseStatus == "cancelled" || responseStatus == "canceled":
		info.StreamStatus.MarkCancelled()
	case event.Type == "response.completed" || event.Type == "response.done" || responseStatus == "completed":
		info.StreamStatus.MarkCompleted()
	}
}

func ApplyResponsesUsage(dst *dto.Usage, src *dto.Usage) {
	if dst == nil || src == nil {
		return
	}
	incoming := relayconvert.NormalizeResponsesUsage(src)
	if src.InputTokensDetails != nil {
		inputDetails := src.InputTokensDetails.Clone()
		incoming.InputTokensDetails = &inputDetails
	}
	if src.OutputTokensDetails != nil {
		if src.OutputTokensDetails.TextTokens > 0 {
			incoming.CompletionTokenDetails.TextTokens = src.OutputTokensDetails.TextTokens
		}
		if src.OutputTokensDetails.AudioTokens > 0 {
			incoming.CompletionTokenDetails.AudioTokens = src.OutputTokensDetails.AudioTokens
		}
		if src.OutputTokensDetails.ImageTokens > 0 {
			incoming.CompletionTokenDetails.ImageTokens = src.OutputTokensDetails.ImageTokens
		}
		if src.OutputTokensDetails.ReasoningTokens > 0 {
			incoming.CompletionTokenDetails.ReasoningTokens = src.OutputTokensDetails.ReasoningTokens
		}
	}
	// Map top-level or details reasoning into details only; do not add it
	// into CompletionTokens / TotalTokens.
	rt := src.ReasoningTokens
	if rt == 0 && src.OutputTokensDetails != nil {
		rt = src.OutputTokensDetails.ReasoningTokens
	}
	if rt == 0 {
		rt = src.CompletionTokenDetails.ReasoningTokens
	}
	if rt != 0 {
		incoming.ReasoningTokens = rt
		if incoming.CompletionTokenDetails.ReasoningTokens == 0 {
			incoming.CompletionTokenDetails.ReasoningTokens = rt
		}
	}
	incoming.PromptCacheHitTokens = src.PromptCacheHitTokens
	dto.MergeUsageNonZero(dst, incoming)
	if rt != 0 && dst.ReasoningTokens == 0 {
		dst.ReasoningTokens = rt
	}
	outputDetails := dst.CompletionTokenDetails
	if outputDetails != (dto.OutputTokenDetails{}) {
		dst.OutputTokensDetails = &outputDetails
	}
}
