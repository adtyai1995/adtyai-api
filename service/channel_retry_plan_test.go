package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelRetryPlan_RetriesOtherCandidatesThenAllThreeRounds(t *testing.T) {
	plan := NewChannelRetryPlan([]int{10, 20, 30}, 20)

	var attempted []int
	for {
		channelID, ok := plan.Next()
		if !ok {
			break
		}
		attempted = append(attempted, channelID)
	}

	assert.Equal(t, []int{10, 30, 10, 20, 30, 10, 20, 30}, attempted)
	assert.False(t, plan.HasNext())
}

func TestChannelRetryPlan_RetriesSingleCandidateInRoundsTwoAndThree(t *testing.T) {
	plan := NewChannelRetryPlan([]int{10}, 10)

	channelID, ok := plan.Next()
	require.True(t, ok)
	assert.Equal(t, 10, channelID, "the first retry round is empty, so this is the second round")
	channelID, ok = plan.Next()
	require.True(t, ok)
	assert.Equal(t, 10, channelID)
	assert.False(t, plan.HasNext())
}

func TestChannelRetryPlanCanKeepAsyncSubmissionToOnePass(t *testing.T) {
	plan := NewChannelRetryPlan([]int{10, 20, 30}, 20)
	plan.StartRounds(20, 1)

	var attempted []int
	for {
		channelID, ok := plan.Next()
		if !ok {
			break
		}
		attempted = append(attempted, channelID)
	}

	assert.Equal(t, []int{10, 30}, attempted)
	assert.False(t, plan.HasNext())
}

func TestChannelRetryPlanDoesNotRestoreSetupFailedCandidatesWhenRestarted(t *testing.T) {
	plan := NewChannelRetryPlan([]int{10, 20, 30}, 20)
	plan.SkipChannel(20)
	plan.StartRounds(10, 1)

	var attempted []int
	for {
		channelID, ok := plan.Next()
		if !ok {
			break
		}
		attempted = append(attempted, channelID)
	}

	assert.Equal(t, []int{30}, attempted, "rebuilding the task retry queue after a setup failure must not reintroduce the failed channel")
}
