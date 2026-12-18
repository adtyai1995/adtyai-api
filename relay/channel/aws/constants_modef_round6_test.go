package aws

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestModeF_R6_03_NovaAPACCrossRegionPrefixResolvesToAPAC(t *testing.T) {
	apPrefix := getAwsRegionPrefix("ap-northeast-1")
	assert.Equal(t, "ap", apPrefix)

	apacNovaModels := []string{
		"amazon.nova-micro-v1:0",
		"amazon.nova-lite-v1:0",
		"amazon.nova-pro-v1:0",
		"amazon.nova-canvas-v1:0",
		"amazon.nova-reel-v1:0",
		"amazon.nova-sonic-v1:0",
	}
	for _, id := range apacNovaModels {
		assert.True(t, awsModelCanCrossRegion(id, apPrefix), "APAC Nova model %s must match region prefix %q", id, apPrefix)
		assert.Equal(t, "apac."+id, awsModelCrossRegion(id, apPrefix))
	}

	// US-only Nova models must remain unsupported in AP regions.
	assert.False(t, awsModelCanCrossRegion("amazon.nova-premier-v1:0", apPrefix))
	assert.False(t, awsModelCanCrossRegion("amazon.nova-reel-v1:1", apPrefix))
}
