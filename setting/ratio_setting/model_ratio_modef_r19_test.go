package ratio_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_R19_01_FormatMatchingModelNameRejectsTraversalAndInjection(t *testing.T) {
	assert.Equal(t, "gemini-2.5-flash-lite-thinking-*", FormatMatchingModelName("gemini-2.5-flash-lite-thinking-0"))
	assert.Equal(t, "gemini-2.5-flash-thinking-*", FormatMatchingModelName("gemini-2.5-flash-thinking-1024"))
	assert.Equal(t, "gemini-2.5-pro-thinking-*", FormatMatchingModelName("gemini-2.5-pro-thinking-2048"))
	assert.Equal(t, "gpt-4-gizmo-*", FormatMatchingModelName("gpt-4-gizmo-g-123"))
	assert.Equal(t, "gpt-4o-gizmo-*", FormatMatchingModelName("gpt-4o-gizmo-session"))

	malicious := []string{
		"gemini-2.5-flash-lite-thinking-0/../gemini-2.5-pro",
		"gemini-2.5-flash-thinking-0?alt=sse",
		"gemini-2.5-pro-thinking-0#frag",
		"gpt-4o-gizmo/../gpt-5",
		"gpt-4o-gizmo-foo/../gpt-5",
		"gpt-4-gizmo?foo=bar",
		"gpt-4o-gizmo-foo%2F..%2Fgpt-5",
	}
	for _, raw := range malicious {
		assert.Equal(t, raw, FormatMatchingModelName(raw), "malicious model %q must not collapse to cheap wildcard", raw)
	}
}
