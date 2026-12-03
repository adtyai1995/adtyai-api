package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestBatchPollMarksFailureOnlyForFailureStatus(t *testing.T) {
	require.False(t, batchPollMarksFailure(model.TaskStatusInProgress))
	require.False(t, batchPollMarksFailure(model.TaskStatusNotStart))
	require.False(t, batchPollMarksFailure(model.TaskStatusQueued))
	require.False(t, batchPollMarksFailure(model.TaskStatusSubmitted))
	require.False(t, batchPollMarksFailure(model.TaskStatusSuccess))
	require.True(t, batchPollMarksFailure(model.TaskStatusFailure))
}
