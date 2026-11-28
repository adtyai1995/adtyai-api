package dto

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdvancedCustomValidateNormalizesInPlaceAndRegexCacheBounded(t *testing.T) {
	cfg := &AdvancedCustomConfig{
		Routes: []AdvancedCustomRoute{
			{
				IncomingPath: "  /v1/chat/completions  ",
				UpstreamPath: "  /v1/chat/completions  ",
				Converter:    "   ",
			},
		},
	}
	require.NoError(t, cfg.Validate())
	assert.Equal(t, "/v1/chat/completions", cfg.Routes[0].IncomingPath)
	assert.Equal(t, "/v1/chat/completions", cfg.Routes[0].UpstreamPath)
	assert.Equal(t, advancedCustomConverterNone, cfg.Routes[0].Converter)

	for i := range maxAdvancedCustomModelRegexCacheSize + 100 {
		re := compileAdvancedCustomModelRegex(fmt.Sprintf("^model-%d$", i))
		require.NotNil(t, re)
	}
	advancedCustomModelRegexCacheMu.RLock()
	cacheLen := len(advancedCustomModelRegexCache)
	advancedCustomModelRegexCacheMu.RUnlock()
	assert.LessOrEqual(t, cacheLen, maxAdvancedCustomModelRegexCacheSize)
}
