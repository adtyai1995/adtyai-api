package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelType2APITypeAndGetAdaptor(t *testing.T) {
	t.Run("xAI maps to APITypeXai and resolves to OpenAI adaptor", func(t *testing.T) {
		apiType, ok := common.ChannelType2APIType(constant.ChannelTypeXai)
		require.True(t, ok)
		assert.Equal(t, constant.APITypeXai, apiType)

		adaptor := GetAdaptor(apiType)
		require.NotNil(t, adaptor)
		_, isOpenAI := adaptor.(*openai.Adaptor)
		assert.True(t, isOpenAI, "APITypeXai should use openai.Adaptor")
	})

	t.Run("task-only channels return (-1, false) instead of falling back to OpenAI", func(t *testing.T) {
		for _, channelType := range []int{constant.ChannelTypeJimeng, constant.ChannelTypeTaskPlugin} {
			apiType, ok := common.ChannelType2APIType(channelType)
			assert.False(t, ok, "channelType=%d", channelType)
			assert.Equal(t, -1, apiType, "channelType=%d", channelType)
			assert.Nil(t, GetAdaptor(apiType))
		}
	})
}
