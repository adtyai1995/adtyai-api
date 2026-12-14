package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelValidateRoutingConfigurationRequiresSourceAndCost(t *testing.T) {
	tests := []struct {
		name    string
		channel Channel
		wantErr bool
	}{
		{
			name:    "missing source",
			channel: Channel{SupplyCostMultiplier: floatPointer(0.75)},
			wantErr: true,
		},
		{
			name:    "unknown source",
			channel: Channel{ChannelSource: "guessed", SupplyCostMultiplier: floatPointer(0.75)},
			wantErr: true,
		},
		{
			name:    "missing cost",
			channel: Channel{ChannelSource: ChannelSourceOfficialPool},
			wantErr: true,
		},
		{
			name:    "negative cost",
			channel: Channel{ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: floatPointer(-0.01)},
			wantErr: true,
		},
		{
			name:    "non-finite cost",
			channel: Channel{ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: floatPointer(math.Inf(1))},
			wantErr: true,
		},
		{
			name:    "more than three decimal places",
			channel: Channel{ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: floatPointer(0.0001)},
			wantErr: true,
		},
		{
			name:    "explicit zero is valid",
			channel: Channel{ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: floatPointer(0)},
		},
		{
			name:    "official pool with explicit cost",
			channel: Channel{ChannelSource: ChannelSourceOfficialPool, SupplyCostMultiplier: floatPointer(0.75)},
		},
		{
			name:    "upstream relay with explicit cost",
			channel: Channel{ChannelSource: ChannelSourceUpstreamRelay, SupplyCostMultiplier: floatPointer(1.125)},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.channel.ValidateRoutingConfiguration()
			if test.wantErr {
				require.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}

func floatPointer(value float64) *float64 {
	return &value
}
