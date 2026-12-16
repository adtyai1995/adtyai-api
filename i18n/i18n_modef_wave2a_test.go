package i18n

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_P2_26_TemplateKeyWithNilDataFallsBackSafely(t *testing.T) {
	// Ensure a catalog template key containing placeholders never leaks raw "{{.X}}"
	// when translated without template data (data == nil).
	msg := Translate(LangEn, "Invalid billing expression for model {{model}}: {{error}}", nil)
	assert.NotContains(t, msg, "{{", "missing template data must not leak raw placeholder syntax")
	assert.Equal(t, fallbackTranslationEn, msg)
}
