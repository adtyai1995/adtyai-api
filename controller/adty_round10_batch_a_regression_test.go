package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestRound10P2_06_ValidateChannelEnforcesActiveCatalogOnCreate(t *testing.T) {
	// Unknown (999), retired (18), and legacy video (50/51/52/54) MUST be rejected on create.
	for _, badType := range []int{0, 18, 50, 51, 52, 54, 999} {
		ch := &model.Channel{Type: badType, Group: "default"}
		require.Error(t, validateChannel(ch, true), "create must reject type=%d", badType)
	}
	// Active types pass type check (group validation runs separately; here verify IsActiveChannelType directly).
	require.True(t, constant.IsActiveChannelType(constant.ChannelTypeOpenAI))
	require.True(t, constant.IsActiveChannelType(constant.ChannelTypeVolcEngine))
	require.True(t, constant.IsActiveChannelType(constant.ChannelTypeZhipu))
	require.False(t, constant.IsActiveChannelType(constant.ChannelTypeKling))
	// Retained legacy video types are still supported on update.
	require.True(t, constant.IsSupportedChannelType(constant.ChannelTypeKling))
	require.False(t, constant.IsSupportedChannelType(18))
	require.False(t, constant.IsSupportedChannelType(999))
}
