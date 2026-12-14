package controller

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestParseAdtyTeamPricingBodySupportsFallbackAndGroupOverrides(t *testing.T) {
	input, err := parseAdtyTeamPricingBody(adtyTeamPricingBody{
		DefaultPayRatio: "0.85",
		GroupPayRatios: map[string]string{
			"vip":      "0.75",
			"standard": "0",
		},
		ExpectedVersion: 4,
	}, 17, 23)
	require.NoError(t, err)
	require.Equal(t, int64(23), input.TeamID)
	require.Equal(t, 17, input.ActorID)
	require.Equal(t, int64(4), input.ExpectedVersion)
	require.NotNil(t, input.DefaultPayRatio)
	require.True(t, input.DefaultPayRatio.Equal(decimal.RequireFromString("0.85")))
	require.True(t, input.GroupPayRatios["vip"].Equal(decimal.RequireFromString("0.75")))
	require.True(t, input.GroupPayRatios["standard"].IsZero())
}

func TestParseAdtyTeamPricingBodyRejectsMalformedRatio(t *testing.T) {
	_, err := parseAdtyTeamPricingBody(adtyTeamPricingBody{
		DefaultPayRatio: "1e2",
	}, 1, 1)
	require.Error(t, err)
}
