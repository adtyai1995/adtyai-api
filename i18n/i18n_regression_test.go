package i18n

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSupportedRejectsUnsupportedLanguages(t *testing.T) {
	require.NoError(t, Init())
	assert.True(t, IsSupported("zh"))
	assert.True(t, IsSupported("zh-CN"))
	assert.True(t, IsSupported("en"))
	assert.True(t, IsSupported("en-US"))
	assert.False(t, IsSupported("fr"))
	assert.False(t, IsSupported("ja"))
	assert.False(t, IsSupported("de-DE"))
	assert.False(t, IsSupported(""))
}
