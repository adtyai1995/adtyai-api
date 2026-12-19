package router

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_R25_03_IsSelfDocsRedirectBlocksIDNLoop(t *testing.T) {
	for _, target := range []string{
		"https://sub。example.com/docs/",
		"https://sub．example.com/docs/guide",
		"https://sub.example.com。/docs/",
		"https://ｓｕｂ.example.com/docs/",
		"https://sub%E3%80%82example.com/docs/",
		"https://sub.example.com../docs/",
	} {
		assert.True(t, isSelfDocsRedirect(target, "sub.example.com"), "target=%q must be blocked as self-redirect", target)
	}
	assert.False(t, isSelfDocsRedirect("https://docs.other.org/docs/", "sub.example.com"))
}
