package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createMultiKeyChannelForManagement(t *testing.T) int {
	t.Helper()
	channel := Channel{
		Name: "multi", Key: "k0\nk1", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-x",
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModeRandom},
	}
	require.NoError(t, DB.Create(&channel).Error)
	return channel.Id
}

// Two administrators (or replicas) manage the same multi-key channel. The in-process lock does not
// order replicas, and the save used to write the caller's old snapshot of the key list and key states
// over the row it had just locked: B's disable of key 1, prepared before A deleted key 0, put key 0
// back and enabled it again.
func TestMultiKeyManagementRefusesASnapshotThatAnotherRequestHasChanged(t *testing.T) {
	setupDataLayerTestDB(t, &Channel{}, &Ability{})
	id := createMultiKeyChannelForManagement(t)

	replicaA, err := GetChannelById(id, true)
	require.NoError(t, err)
	replicaB, err := GetChannelById(id, true)
	require.NoError(t, err)

	// A deletes key 0.
	replicaA.Key = "k1"
	replicaA.ChannelInfo.MultiKeySize = 1
	require.NoError(t, replicaA.SaveMultiKeyManagement())

	// B, still holding the two-key snapshot, disables key 1.
	replicaB.ChannelInfo.MultiKeyStatusList = map[int]int{1: 2}
	err = replicaB.SaveMultiKeyManagement()
	require.ErrorIs(t, err, ErrChannelChangedConcurrently, "an action based on an outdated snapshot must be refused")

	stored, err := GetChannelById(id, true)
	require.NoError(t, err)
	assert.Equal(t, "k1", stored.Key, "the deleted key must stay deleted")
	assert.Equal(t, 1, stored.ChannelInfo.MultiKeySize)
	assert.Empty(t, stored.ChannelInfo.MultiKeyStatusList, "the refused action leaves no trace")

	// After reloading, the same action goes through.
	retry, err := GetChannelById(id, true)
	require.NoError(t, err)
	retry.ChannelInfo.MultiKeyStatusList = map[int]int{0: 2}
	require.NoError(t, retry.SaveMultiKeyManagement())
}

// The rotation cursor is not part of what an administrator action decides, so a moved cursor must not
// make an otherwise current snapshot look stale.
func TestMultiKeyManagementIgnoresTheRotationCursor(t *testing.T) {
	setupDataLayerTestDB(t, &Channel{}, &Ability{})
	id := createMultiKeyChannelForManagement(t)

	snapshot, err := GetChannelById(id, true)
	require.NoError(t, err)

	moved, err := GetChannelById(id, true)
	require.NoError(t, err)
	moved.ChannelInfo.MultiKeyPollingIndex = 1
	require.NoError(t, moved.SaveMultiKeyManagement())

	snapshot.ChannelInfo.MultiKeyStatusList = map[int]int{0: 2}
	require.NoError(t, snapshot.SaveMultiKeyManagement())
}

// A channel that was not loaded with its keys has no snapshot to compare, so it cannot be saved.
func TestMultiKeyManagementNeedsALoadedSnapshot(t *testing.T) {
	setupDataLayerTestDB(t, &Channel{}, &Ability{})
	id := createMultiKeyChannelForManagement(t)
	withoutKeys, err := GetChannelById(id, false)
	require.NoError(t, err)
	withoutKeys.ChannelInfo.MultiKeyStatusList = map[int]int{0: 2}
	require.Error(t, withoutKeys.SaveMultiKeyManagement())
	constructed := &Channel{Id: id, ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
	require.Error(t, constructed.SaveMultiKeyManagement())
}
