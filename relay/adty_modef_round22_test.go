package relay

import (
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R22_03_CanonicalMjUpstreamPath(t *testing.T) {
	path, err := canonicalMjUpstreamPath(relayconstant.RelayModeMidjourneyImagine, "")
	require.NoError(t, err)
	assert.Equal(t, "/mj/submit/imagine", path)

	path, err = canonicalMjUpstreamPath(relayconstant.RelayModeMidjourneyAction, "")
	require.NoError(t, err)
	assert.Equal(t, "/mj/submit/action", path)

	path, err = canonicalMjUpstreamPath(relayconstant.RelayModeSwapFace, "")
	require.NoError(t, err)
	assert.Equal(t, "/mj/insight-face/swap", path)

	path, err = canonicalMjUpstreamPath(relayconstant.RelayModeMidjourneyTaskImageSeed, "1730000000123")
	require.NoError(t, err)
	assert.Equal(t, "/mj/task/1730000000123/image-seed", path)

	for _, badID := range []string{"", ".", "..", "../admin", "a/b", "id?x=1", "id#frag", "%2e%2e"} {
		_, err := canonicalMjUpstreamPath(relayconstant.RelayModeMidjourneyTaskImageSeed, badID)
		assert.Error(t, err, "expected error for bad task id %q", badID)
	}
}
