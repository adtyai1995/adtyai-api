package model

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// ValidateRoutingConfiguration requires an explicit source and procurement
// multiplier. Historical channels may keep either field unset until an
// administrator supplies the real values; they are not eligible for routing.
func (channel *Channel) ValidateRoutingConfiguration() error {
	if channel.ChannelSource != ChannelSourceOfficialPool && channel.ChannelSource != ChannelSourceUpstreamRelay {
		return common.NewMessage("Select a valid channel source.")
	}
	if channel.SupplyCostMultiplier == nil {
		return common.NewMessage("Supply cost multiplier is required.")
	}
	cost := *channel.SupplyCostMultiplier
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 || decimal.NewFromFloat(cost).Exponent() < -3 {
		return common.NewMessage("Enter a non-negative multiplier with up to three decimal places.")
	}
	return nil
}
