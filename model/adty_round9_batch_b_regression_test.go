package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound9P2_06_EditChannelByTagUpdatesOnlyLockedChannelIDs(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &Channel{}, &Ability{})
	oldTag := "oldtag"
	newTag := "newtag"
	prio := int64(99)
	weight := uint(50)

	// 1. Empty tag match returns nil without touching stray abilities matching oldTag.
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "gpt-4o", ChannelId: 501, Tag: &oldTag, Enabled: true, Priority: new(int64)}).Error)
	require.NoError(t, EditChannelByTag(oldTag, &newTag, nil, nil, nil, &prio, &weight, nil, nil))
	var stray Ability
	require.NoError(t, db.Where("channel_id = ?", 501).First(&stray).Error)
	require.NotNil(t, stray.Tag)
	assert.Equal(t, oldTag, *stray.Tag, "empty channelIDs must not mutate abilities by tag")

	// 2. Only channel 502 has tag="oldtag"; channel 501 has no matching channel row (or different tag).
	// EditChannelByTag MUST update abilities for channel 502 ONLY, leaving channel 501 untouched.
	require.NoError(t, db.Create(&Channel{Id: 502, Name: "c502", Tag: &oldTag, Group: "default", Models: "gpt-4o", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "gpt-4o", ChannelId: 502, Tag: &oldTag, Enabled: true, Priority: new(int64)}).Error)

	require.NoError(t, EditChannelByTag(oldTag, &newTag, nil, nil, nil, &prio, &weight, nil, nil))

	var ab502, ab501 Ability
	require.NoError(t, db.Where("channel_id = ?", 502).First(&ab502).Error)
	require.NoError(t, db.Where("channel_id = ?", 501).First(&ab501).Error)
	assert.Equal(t, newTag, *ab502.Tag)
	assert.Equal(t, prio, *ab502.Priority)
	assert.Equal(t, weight, ab502.Weight)
	assert.Equal(t, oldTag, *ab501.Tag, "unlocked channel's ability must remain untouched")
}
