package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRound9P2_04_SubsiteBlocksMainSiteAdtyLogoAndMarkAssets(t *testing.T) {
	for _, p := range []string{
		"/adty-logo.png",
		"/adty-logo-dark.png",
		"/adty-logo-480.png",
		"/adty-logo-960.png",
		"/adty-mark.png",
	} {
		assert.True(t, isSubsiteBlockedBrandAssetPath(p), "expected subsite to block main brand asset %s", p)
	}
	assert.False(t, isSubsiteBlockedBrandAssetPath("/adty-world-dots.svg"), "neutral world dots SVG must remain allowed")
}
