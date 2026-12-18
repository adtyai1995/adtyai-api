package ratio_setting

import (
	"strings"

	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
)

const (
	USD2RMB = 7.3 // 暂定 1 USD = 7.3 RMB
	USD     = 500 // $0.002 = 1 -> $1 = 500
	RMB     = USD / USD2RMB
)

func isSafeWildcardModelName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == ':' || r == '@' || r == '+'
		if !ok {
			return false
		}
	}
	return true
}

func handleThinkingBudgetModel(name, prefix, wildcard string) string {
	if !isSafeWildcardModelName(name) || !strings.HasPrefix(name, prefix) {
		return name
	}
	marker := strings.Index(name, "-thinking-")
	if marker < len(prefix) || marker+len("-thinking-") >= len(name) {
		return name
	}
	return wildcard
}

// RoutingMatchModelName returns the name used for channel-ability and token-limit
// fallback matching: strip @ modifiers and legacy aliases first, then apply
// wildcard normalization.
func RoutingMatchModelName(name string) string {
	return FormatMatchingModelName(hostreasoning.BaseModelName(name))
}

// FormatMatchingModelName normalizes thinking-budget and gizmo wildcard model names.
func FormatMatchingModelName(name string) string {
	if !isSafeWildcardModelName(name) {
		return name
	}
	if strings.HasPrefix(name, "gemini-2.5-flash-lite") {
		name = handleThinkingBudgetModel(name, "gemini-2.5-flash-lite", "gemini-2.5-flash-lite-thinking-*")
	} else if strings.HasPrefix(name, "gemini-2.5-flash") {
		name = handleThinkingBudgetModel(name, "gemini-2.5-flash", "gemini-2.5-flash-thinking-*")
	} else if strings.HasPrefix(name, "gemini-2.5-pro") {
		name = handleThinkingBudgetModel(name, "gemini-2.5-pro", "gemini-2.5-pro-thinking-*")
	}

	if name == "gpt-4-gizmo" || strings.HasPrefix(name, "gpt-4-gizmo-") {
		name = "gpt-4-gizmo-*"
	}
	if name == "gpt-4o-gizmo" || strings.HasPrefix(name, "gpt-4o-gizmo-") {
		name = "gpt-4o-gizmo-*"
	}
	return name
}
