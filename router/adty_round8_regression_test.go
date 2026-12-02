package router

import (
	"embed"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed web-router.go
var round8TestEmbedFS embed.FS

func TestRound8P2_01_InternalPrerenderJSONBlockedFromEmbedFSAndSubsite(t *testing.T) {
	blocked := []string{
		"/adty-home.json",
		"/adty-site-home.json",
		"/adty-home-styles.json",
	}
	efs := common.EmbedFolder(round8TestEmbedFS, ".")
	for _, p := range blocked {
		assert.True(t, isSubsiteBlockedBrandAssetPath(p), "expected subsite block for %s", p)
		assert.False(t, efs.Exists("/", p), "expected embedFileSystem.Exists=false for %s", p)
		_, err := efs.Open(p)
		require.ErrorIs(t, err, os.ErrNotExist, "expected os.ErrNotExist for %s", p)
	}
}
