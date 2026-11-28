package dto

import (
	"reflect"
	"strings"
)

// MergeUsageNonZero overlays usage snapshots: a later non-zero field
// overwrites the current value, while a later zero value never erases an
// earlier positive count. Compatible BillingUsage snapshots follow the same
// rule within their provider-native payload.
func MergeUsageNonZero(current *Usage, incoming *Usage) *Usage {
	if current == nil {
		current = &Usage{}
	}
	if incoming == nil {
		return current
	}

	if incoming.PromptTokens > 0 {
		current.PromptTokens = incoming.PromptTokens
	}
	if incoming.CompletionTokens > 0 {
		current.CompletionTokens = incoming.CompletionTokens
	}
	if incoming.TotalTokens > 0 {
		current.TotalTokens = incoming.TotalTokens
	}
	if incoming.PromptCacheHitTokens > 0 {
		current.PromptCacheHitTokens = incoming.PromptCacheHitTokens
	}
	if incoming.InputTokens > 0 {
		current.InputTokens = incoming.InputTokens
	}
	if incoming.OutputTokens > 0 {
		current.OutputTokens = incoming.OutputTokens
	}
	if incoming.ClaudeCacheCreation5mTokens > 0 {
		current.ClaudeCacheCreation5mTokens = incoming.ClaudeCacheCreation5mTokens
	}
	if incoming.ClaudeCacheCreation1hTokens > 0 {
		current.ClaudeCacheCreation1hTokens = incoming.ClaudeCacheCreation1hTokens
	}
	if incoming.ReasoningTokens > 0 {
		current.ReasoningTokens = incoming.ReasoningTokens
	}

	mergeInputTokenDetails(&current.PromptTokensDetails, incoming.PromptTokensDetails)
	if incoming.InputTokensDetails != nil {
		details := *incoming.InputTokensDetails
		if details.CachedTokens > 0 ||
			details.CachedCreationTokens > 0 ||
			details.CacheWriteTokens > 0 ||
			details.CacheCreationInputTokens > 0 ||
			details.TextTokens > 0 ||
			details.AudioTokens > 0 ||
			details.ImageTokens > 0 || details.CachedTokensDetails != nil ||
			details.CacheWriteTokensDetails != nil {
			if current.InputTokensDetails == nil {
				current.InputTokensDetails = &InputTokenDetails{}
			}
			mergeInputTokenDetails(current.InputTokensDetails, details)
		}
	}

	mergeOutputTokenDetails(&current.CompletionTokenDetails, incoming.CompletionTokenDetails)
	if incoming.OutputTokensDetails != nil {
		details := *incoming.OutputTokensDetails
		if details.TextTokens > 0 ||
			details.AudioTokens > 0 ||
			details.ImageTokens > 0 ||
			details.ReasoningTokens > 0 {
			if current.OutputTokensDetails == nil {
				current.OutputTokensDetails = &OutputTokenDetails{}
			}
			mergeOutputTokenDetails(current.OutputTokensDetails, details)
		}
	}

	if incoming.UsageSemantic != "" {
		current.UsageSemantic = incoming.UsageSemantic
	}
	if incoming.UsageSource != "" {
		current.UsageSource = incoming.UsageSource
	}
	if incoming.BillingUsage != nil {
		current.BillingUsage = MergeBillingUsageNonZero(current.BillingUsage, incoming.BillingUsage)
	}
	if incoming.Cost != nil && !reflect.ValueOf(incoming.Cost).IsZero() {
		current.Cost = incoming.Cost
	}
	if total := current.PromptTokens + current.CompletionTokens; total > current.TotalTokens {
		current.TotalTokens = total
	}
	if total := current.InputTokens + current.OutputTokens; total > current.TotalTokens {
		current.TotalTokens = total
	}

	return current
}

// MergeBillingUsageNonZero preserves non-zero provider-native fields across
// partial stream snapshots. A snapshot from a different billing dialect
// remains authoritative and replaces the previous payload.
func MergeBillingUsageNonZero(current *BillingUsage, incoming *BillingUsage) *BillingUsage {
	sanitizedCurrent := SanitizeBillingUsage(current)
	sanitizedIncoming := SanitizeBillingUsage(incoming)
	if sanitizedIncoming == nil {
		return sanitizedCurrent
	}
	if sanitizedCurrent == nil || !sameBillingUsageDialect(sanitizedCurrent, sanitizedIncoming) {
		replaced := CloneBillingUsage(sanitizedIncoming)
		if sanitizedCurrent != nil && replaced != nil {
			// Replacement carries the incoming payload; Estimated carries the
			// history of any local synthesis on either side.
			replaced.Estimated = sanitizedCurrent.Estimated || sanitizedIncoming.Estimated
		}
		return replaced
	}

	merged := CloneBillingUsage(sanitizedCurrent)
	if sanitizedIncoming.Source != "" {
		merged.Source = sanitizedIncoming.Source
	}
	if sanitizedIncoming.Semantic != "" {
		merged.Semantic = sanitizedIncoming.Semantic
	}
	merged.Estimated = sanitizedCurrent.Estimated || sanitizedIncoming.Estimated

	switch {
	case sanitizedCurrent.OpenAIUsage != nil && sanitizedIncoming.OpenAIUsage != nil:
		merged.OpenAIUsage = MergeUsageNonZero(
			cloneOpenAIUsage(sanitizedCurrent.OpenAIUsage),
			cloneOpenAIUsage(sanitizedIncoming.OpenAIUsage),
		)
	case sanitizedCurrent.ClaudeUsage != nil && sanitizedIncoming.ClaudeUsage != nil:
		merged.ClaudeUsage = MergeClaudeUsageNonZero(sanitizedCurrent.ClaudeUsage, sanitizedIncoming.ClaudeUsage)
	case sanitizedCurrent.GeminiUsageMetadata != nil && sanitizedIncoming.GeminiUsageMetadata != nil:
		merged.GeminiUsageMetadata = MergeGeminiUsageMetadataNonZero(sanitizedCurrent.GeminiUsageMetadata, sanitizedIncoming.GeminiUsageMetadata)
	}

	return SanitizeBillingUsage(merged)
}

func sameBillingUsageDialect(current *BillingUsage, incoming *BillingUsage) bool {
	if current.Source != "" && incoming.Source != "" && !strings.EqualFold(current.Source, incoming.Source) {
		return false
	}
	if current.Semantic != "" && incoming.Semantic != "" && !strings.EqualFold(current.Semantic, incoming.Semantic) {
		return false
	}
	return current.OpenAIUsage != nil && incoming.OpenAIUsage != nil ||
		current.ClaudeUsage != nil && incoming.ClaudeUsage != nil ||
		current.GeminiUsageMetadata != nil && incoming.GeminiUsageMetadata != nil
}

func MergeClaudeUsageNonZero(current *ClaudeUsage, incoming *ClaudeUsage) *ClaudeUsage {
	merged := cloneClaudeUsage(current)
	if merged == nil {
		merged = &ClaudeUsage{}
	}
	if incoming == nil {
		if current != nil {
			merged.BillingUsage = SanitizeBillingUsage(current.BillingUsage)
		}
		return merged
	}
	if incoming.InputTokens > 0 {
		merged.InputTokens = incoming.InputTokens
	}
	if incoming.CacheCreationInputTokens > 0 {
		merged.CacheCreationInputTokens = incoming.CacheCreationInputTokens
	}
	if incoming.CacheReadInputTokens > 0 {
		merged.CacheReadInputTokens = incoming.CacheReadInputTokens
	}
	if incoming.OutputTokens > 0 {
		merged.OutputTokens = incoming.OutputTokens
	}
	if incoming.ClaudeCacheCreation5mTokens > 0 {
		merged.ClaudeCacheCreation5mTokens = incoming.ClaudeCacheCreation5mTokens
	}
	if incoming.ClaudeCacheCreation1hTokens > 0 {
		merged.ClaudeCacheCreation1hTokens = incoming.ClaudeCacheCreation1hTokens
	}
	if incoming.CacheCreation != nil {
		cacheCreation := *incoming.CacheCreation
		merged.CacheCreation = &cacheCreation
		// Flat legacy fields are the same information as the sub-object.
		// Sync them as a whole overwrite, including explicit zeros, so a
		// later correction cannot leave a stale high-watermark behind.
		merged.ClaudeCacheCreation5mTokens = cacheCreation.Ephemeral5mInputTokens
		merged.ClaudeCacheCreation1hTokens = cacheCreation.Ephemeral1hInputTokens
	}
	if incoming.ServerToolUse != nil {
		if merged.ServerToolUse == nil {
			merged.ServerToolUse = &ClaudeServerToolUse{}
		}
		if incoming.ServerToolUse.WebSearchRequests > 0 {
			merged.ServerToolUse.WebSearchRequests = incoming.ServerToolUse.WebSearchRequests
		}
		if incoming.ServerToolUse.WebFetchRequests > 0 {
			merged.ServerToolUse.WebFetchRequests = incoming.ServerToolUse.WebFetchRequests
		}
		if incoming.ServerToolUse.CodeExecutionRequests > 0 {
			merged.ServerToolUse.CodeExecutionRequests = incoming.ServerToolUse.CodeExecutionRequests
		}
		if incoming.ServerToolUse.ToolSearchRequests > 0 {
			merged.ServerToolUse.ToolSearchRequests = incoming.ServerToolUse.ToolSearchRequests
		}
	}
	if incoming.OutputTokensDetails != nil {
		if merged.OutputTokensDetails == nil {
			merged.OutputTokensDetails = &ClaudeOutputTokensDetails{}
		}
		if incoming.OutputTokensDetails.ThinkingTokens > 0 {
			merged.OutputTokensDetails.ThinkingTokens = incoming.OutputTokensDetails.ThinkingTokens
		}
	}
	// cloneClaudeUsage strips BillingUsage so a nested Claude snapshot cannot
	// recurse. Restore and merge the client-visible sidecar here after
	// sanitizing so a malformed/zero/negative trailing chunk cannot wipe out
	// an earlier valid BillingUsage.
	if current != nil {
		merged.BillingUsage = SanitizeBillingUsage(current.BillingUsage)
	}
	if incoming.BillingUsage != nil {
		merged.BillingUsage = SanitizeBillingUsage(MergeBillingUsageNonZero(merged.BillingUsage, SanitizeBillingUsage(incoming.BillingUsage)))
	}
	return merged
}

// MergeGeminiUsageMetadataNonZero overlays Gemini's cumulative usage
// snapshots: a later non-zero field overwrites the current value without
// dropping fields omitted by a later chunk.
func MergeGeminiUsageMetadataNonZero(current *GeminiUsageMetadata, incoming *GeminiUsageMetadata) *GeminiUsageMetadata {
	if current == nil && incoming == nil {
		return nil
	}
	if current == nil {
		metadata := cloneGeminiUsageMetadata(*incoming)
		clampGeminiUsageMetadataCounters(&metadata)
		metadata.BillingUsage = SanitizeBillingUsage(incoming.BillingUsage)
		return &metadata
	}

	merged := cloneGeminiUsageMetadata(*current)
	clampGeminiUsageMetadataCounters(&merged)
	merged.BillingUsage = SanitizeBillingUsage(current.BillingUsage)
	if incoming == nil {
		return &merged
	}
	if incoming.PromptTokenCount > 0 {
		merged.PromptTokenCount = incoming.PromptTokenCount
	}
	if incoming.ToolUsePromptTokenCount > 0 {
		merged.ToolUsePromptTokenCount = incoming.ToolUsePromptTokenCount
	}
	if incoming.CandidatesTokenCount > 0 {
		merged.CandidatesTokenCount = incoming.CandidatesTokenCount
	}
	if incoming.ThoughtsTokenCount > 0 {
		merged.ThoughtsTokenCount = incoming.ThoughtsTokenCount
	}
	if incoming.TotalTokenCount > 0 {
		merged.TotalTokenCount = incoming.TotalTokenCount
	}
	if incoming.CachedContentTokenCount > 0 {
		merged.CachedContentTokenCount = incoming.CachedContentTokenCount
	}
	merged.PromptTokensDetails = mergeGeminiTokenDetails(merged.PromptTokensDetails, incoming.PromptTokensDetails)
	merged.ToolUsePromptTokensDetails = mergeGeminiTokenDetails(merged.ToolUsePromptTokensDetails, incoming.ToolUsePromptTokensDetails)
	merged.CandidatesTokensDetails = mergeGeminiTokenDetails(merged.CandidatesTokensDetails, incoming.CandidatesTokensDetails)
	clampGeminiUsageMetadataCounters(&merged)
	if incoming.BillingUsage != nil {
		merged.BillingUsage = SanitizeBillingUsage(MergeBillingUsageNonZero(merged.BillingUsage, SanitizeBillingUsage(incoming.BillingUsage)))
	}
	if total := merged.PromptTokenCount + merged.ToolUsePromptTokenCount + merged.CandidatesTokenCount + merged.ThoughtsTokenCount; total > merged.TotalTokenCount {
		merged.TotalTokenCount = total
	}
	return &merged
}

func normalizeGeminiModality(modality string) string {
	return strings.ToUpper(strings.TrimSpace(modality))
}

// mergeGeminiTokenDetails overlays per-modality counts the same way as the
// scalar counts: every stream frame carries a cumulative snapshot, so a
// modality the incoming frame reports replaces all earlier entries for it,
// and a modality it omits keeps its earlier value. Duplicate entries inside
// one snapshot are kept as-is; settlement sums them.
func mergeGeminiTokenDetails(current []GeminiPromptTokensDetails, incoming []GeminiPromptTokensDetails) []GeminiPromptTokensDetails {
	reported := make(map[string]bool, len(incoming))
	for _, detail := range incoming {
		if detail.TokenCount > 0 {
			reported[normalizeGeminiModality(detail.Modality)] = true
		}
	}
	merged := make([]GeminiPromptTokensDetails, 0, len(current)+len(incoming))
	for _, detail := range current {
		if !reported[normalizeGeminiModality(detail.Modality)] {
			merged = append(merged, detail)
		}
	}
	for _, detail := range incoming {
		if detail.TokenCount > 0 {
			merged = append(merged, detail)
		}
	}
	return merged
}

func mergeInputTokenDetails(current *InputTokenDetails, incoming InputTokenDetails) {
	if incoming.CachedTokensDetails != nil {
		// Unlike legacy scalar counters, these optional fields explicitly report
		// zero. Merge only present modalities and detach the resulting snapshot.
		merged := current.Clone()
		if merged.CachedTokensDetails == nil {
			merged.CachedTokensDetails = &CachedTokenDetails{}
		}
		details := incoming.Clone().CachedTokensDetails
		if details.TextTokens != nil {
			merged.CachedTokensDetails.TextTokens = details.TextTokens
		}
		if details.ImageTokens != nil {
			merged.CachedTokensDetails.ImageTokens = details.ImageTokens
		}
		if details.AudioTokens != nil {
			merged.CachedTokensDetails.AudioTokens = details.AudioTokens
		}
		current.CachedTokensDetails = merged.CachedTokensDetails
	}
	if incoming.CachedTokens > 0 {
		current.CachedTokens = incoming.CachedTokens
	}
	if incoming.CachedCreationTokens > 0 {
		current.CachedCreationTokens = incoming.CachedCreationTokens
	}
	if incoming.CacheWriteTokens > 0 {
		current.CacheWriteTokens = incoming.CacheWriteTokens
	}
	if incoming.CacheCreationInputTokens > 0 {
		current.CacheCreationInputTokens = incoming.CacheCreationInputTokens
	}
	if incoming.CacheWriteTokensDetails != nil {
		// A detached copy; like the scalar counts, a later zero keeps the
		// earlier value.
		var merged CacheWriteTokenDetails
		if current.CacheWriteTokensDetails != nil {
			merged = *current.CacheWriteTokensDetails
		}
		if incoming.CacheWriteTokensDetails.TTL30mTokens > 0 {
			merged.TTL30mTokens = incoming.CacheWriteTokensDetails.TTL30mTokens
		}
		if incoming.CacheWriteTokensDetails.TTL12hTokens > 0 {
			merged.TTL12hTokens = incoming.CacheWriteTokensDetails.TTL12hTokens
		}
		current.CacheWriteTokensDetails = &merged
	}
	if incoming.TextTokens > 0 {
		current.TextTokens = incoming.TextTokens
	}
	if incoming.AudioTokens > 0 {
		current.AudioTokens = incoming.AudioTokens
	}
	if incoming.ImageTokens > 0 {
		current.ImageTokens = incoming.ImageTokens
	}
}

func mergeOutputTokenDetails(current *OutputTokenDetails, incoming OutputTokenDetails) {
	if incoming.TextTokens > 0 {
		current.TextTokens = incoming.TextTokens
	}
	if incoming.AudioTokens > 0 {
		current.AudioTokens = incoming.AudioTokens
	}
	if incoming.ImageTokens > 0 {
		current.ImageTokens = incoming.ImageTokens
	}
	if incoming.ReasoningTokens > 0 {
		current.ReasoningTokens = incoming.ReasoningTokens
	}
}
