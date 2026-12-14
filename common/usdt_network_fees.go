package common

import (
	"errors"
	"strings"

	"github.com/shopspring/decimal"
)

// USDTNetworkFees maps a network to its fixed fee per withdrawal, in USDT.
type USDTNetworkFees map[string]string

// Validate stored schedules as well as API input before monetary arithmetic.
func (fees *USDTNetworkFees) UnmarshalJSON(data []byte) error {
	var raw map[string]string
	if err := Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		*fees = nil
		return nil
	}
	normalized, err := USDTNetworkFees(raw).Normalize()
	if err == nil {
		*fees = normalized
	}
	return err
}

func (fees USDTNetworkFees) Normalize() (USDTNetworkFees, error) {
	out := make(USDTNetworkFees, len(fees))
	for rawNetwork, rawFee := range fees {
		network := strings.ToUpper(strings.TrimSpace(rawNetwork))
		switch network {
		case "TRC20", "BEP20", "POLYGON", "XLAYER":
		default:
			return nil, errors.New("unsupported USDT network")
		}
		if _, exists := out[network]; exists {
			return nil, errors.New("duplicate USDT network")
		}
		if strings.TrimSpace(rawFee) == "" {
			out[network] = "0"
			continue
		}
		fee, err := ParseBoundedDecimalString(rawFee, 12, 8)
		if err != nil || fee.IsNegative() {
			return nil, errors.New("invalid USDT network fee")
		}
		out[network] = fee.String()
	}
	return out, nil
}

// ValidateChanges preserves readable legacy eight-decimal schedules while
// requiring newly introduced or changed fees to use the payout precision.
// Both schedules must already have passed Normalize.
func (fees USDTNetworkFees) ValidateChanges(current USDTNetworkFees) error {
	for network := range fees {
		fee := fees.Fee(network)
		if !fee.Equal(current.Fee(network)) && !fee.Equal(fee.Truncate(6)) {
			return errors.New("USDT network fee can have at most 6 decimal places")
		}
	}
	return nil
}

// Fee reads a validated fee schedule. An omitted chain has a zero fee.
func (fees USDTNetworkFees) Fee(network string) decimal.Decimal {
	raw := fees[network]
	if raw == "" {
		return decimal.Zero
	}
	return decimal.RequireFromString(raw)
}

func LegacyUSDTNetworkFees(networks []string, fee decimal.Decimal) USDTNetworkFees {
	out := make(USDTNetworkFees, len(networks))
	for _, network := range networks {
		out[network] = fee.String()
	}
	return out
}
