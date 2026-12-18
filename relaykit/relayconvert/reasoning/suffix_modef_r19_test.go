package reasoning

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_R19_01_ParseModelModifiersRejectsUnsafeValues(t *testing.T) {
	valid := ParseModelModifiers("gemini-2.5-pro@thinking:1024@effort:high")
	assert.Equal(t, "gemini-2.5-pro", valid.Base)
	assert.Len(t, valid.Modifiers, 2)

	validNeg := ParseModelModifiers("gemini-2.5-pro@thinking:-1")
	assert.Equal(t, "gemini-2.5-pro", validNeg.Base)
	assert.Len(t, validNeg.Modifiers, 1)

	unsafeCases := []string{
		"text-embedding-3-small@x:1/../text-embedding-3-large",
		"gemini-2.5-flash@x:a?alt=sse",
		"gemini-2.5-flash@x:a#frag",
		"gemini-2.5-flash@x:a&b=1",
		"gemini-2.5-flash@x:..",
		"gemini-2.5-flash@x:",
		"gemini-2.5-flash@x:a/b",
		"gemini-2.5-flash@x:a\\b",
		"gemini-2.5-flash@x:a%2fb",
	}
	for _, raw := range unsafeCases {
		spec := ParseModelModifiers(raw)
		assert.False(t, spec.HasModifiers(), "unsafe modifier value in %q must not be stripped", raw)
		assert.Equal(t, raw, spec.Base, "unsafe modifier value in %q must keep raw name intact", raw)
	}
}
