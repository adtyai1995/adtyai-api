package openai

import (
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/tidwall/gjson"
)

// azureResponsesToolUsage bills Azure Responses web search by the Bing request
// count the service reports (tool_usage.web_search.num_requests, $14 per 1,000
// transactions) under its own key, and silences the web_search_call items:
// Azure documents "Use tool_usage.web_search.num_requests" rather than
// counting web_search_call. gjson truncates fractional values and reads
// non-numbers as zero; SetBillableToolCount ignores negatives and settlement
// applies MaxBillableToolCallCount.
func azureResponsesToolUsage(raw []byte) map[string]int {
	count := gjson.GetBytes(raw, "tool_usage.web_search.num_requests")
	if !count.Exists() {
		count = gjson.GetBytes(raw, "response.tool_usage.web_search.num_requests")
	}
	if !count.Exists() {
		return nil
	}
	return map[string]int{
		"bing_web_search":               int(count.Int()),
		dto.BuildInToolWebSearch:        0,
		dto.BuildInToolWebSearchPreview: 0,
	}
}

// xaiToolUsage parses xAI's server_side_tool_usage / usage.server_side_tool_usage_details
// (present on both Chat Completions and Responses API responses) into billable
// built-in tool counts matching setting/operation_setting/tools.go keys.
func xaiToolUsage(raw []byte) map[string]int {
	if len(raw) == 0 {
		return nil
	}
	var obj gjson.Result
	for _, path := range []string{
		"server_side_tool_usage",
		"response.server_side_tool_usage",
		"usage.server_side_tool_usage",
		"response.usage.server_side_tool_usage",
		"usage.server_side_tool_usage_details",
		"response.usage.server_side_tool_usage_details",
	} {
		candidate := gjson.GetBytes(raw, path)
		if candidate.Exists() && candidate.IsObject() {
			obj = candidate
			break
		}
	}
	if !obj.Exists() {
		return nil
	}
	counts := make(map[string]int)
	addCount := func(tool string, n int64) {
		if n <= 0 {
			return
		}
		counts[tool] += int(n)
	}
	obj.ForEach(func(k, v gjson.Result) bool {
		n := v.Int()
		if n <= 0 {
			return true
		}
		switch strings.ToLower(strings.TrimSpace(k.String())) {
		case "server_side_tool_web_search", "web_search", "web_search_calls":
			addCount(dto.BuildInToolWebSearch, n)
		case "server_side_tool_x_search", "x_search", "x_search_calls", "x_search_posts", "server_side_tool_x_search_posts":
			addCount("x_search_posts", n)
		case "x_search_profiles", "server_side_tool_x_search_profiles":
			addCount("x_search_profiles", n)
		}
		return true
	})
	if len(counts) == 0 {
		return nil
	}
	// When xAI reports authoritative web_search server-side tool usage, silence
	// web_search_preview so Responses output_item.done does not double-count.
	if _, hasWeb := counts[dto.BuildInToolWebSearch]; hasWeb {
		counts[dto.BuildInToolWebSearchPreview] = 0
	}
	return counts
}
