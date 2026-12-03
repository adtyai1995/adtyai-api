package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type stubBatchPollAdaptor struct {
	seenKeys []string
	seenIDs  [][]string
}

func (s *stubBatchPollAdaptor) Init(*relaycommon.RelayInfo) {}
func (s *stubBatchPollAdaptor) FetchMode() string           { return "batch" }
func (s *stubBatchPollAdaptor) FetchTask(context.Context, string, string, *model.Task, string) (*http.Response, error) {
	return nil, nil
}
func (s *stubBatchPollAdaptor) ParseTaskResult(context.Context, *model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	return &relaycommon.TaskInfo{}, nil
}
func (s *stubBatchPollAdaptor) AdjustBillingOnComplete(context.Context, *model.Task, *relaycommon.TaskInfo) int {
	return 0
}
func (s *stubBatchPollAdaptor) FetchBatchTasks(_ context.Context, _, key string, tasks []*model.Task, _ string) (*http.Response, error) {
	s.seenKeys = append(s.seenKeys, key)
	ids := make([]string, 0, len(tasks))
	for _, tk := range tasks {
		ids = append(ids, tk.GetUpstreamTaskID())
	}
	s.seenIDs = append(s.seenIDs, ids)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{}`)),
		Header:     make(http.Header),
	}, nil
}
func (s *stubBatchPollAdaptor) ParseBatchResult(context.Context, []*model.Task, *http.Response, []byte) (map[string]*BatchTaskResult, error) {
	return map[string]*BatchTaskResult{}, nil
}

func TestModeF_R6_P1_03_InitTaskPersistsKeyAndMultiKeyPolling(t *testing.T) {
	// 1. model.InitTask must persist ApiKey for all task channel types (not only Gemini/Vertex/NewAPI).
	for _, chType := range []int{constant.ChannelTypeKling, constant.ChannelTypeMiniMax, constant.ChannelTypeTaskPlugin} {
		tk := model.InitTask(model.TaskInitParams{
			ChannelId:   10,
			ChannelType: chType,
			ApiKey:      "single-key-selected",
		})
		assert.Equal(t, "single-key-selected", tk.PrivateData.Key, "channelType=%d must persist submission key", chType)
	}

	// 2. ResolveTaskChannelPollKey never returns newline-joined multi-key string.
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Task{}))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	multiCh := &model.Channel{
		Id:     77,
		Type:   constant.ChannelTypeTaskPlugin,
		Status: common.ChannelStatusEnabled,
		Key:    "key-disabled\nkey-enabled",
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
			MultiKeyStatusList: map[int]int{
				0: common.ChannelStatusAutoDisabled,
				1: common.ChannelStatusEnabled,
			},
		},
	}
	require.NoError(t, db.Create(multiCh).Error)

	resolvedTaskKey, err := ResolveTaskChannelPollKey(multiCh, "key-from-task")
	require.NoError(t, err)
	assert.Equal(t, "key-from-task", resolvedTaskKey)

	resolvedFallback, err := ResolveTaskChannelPollKey(multiCh, "")
	require.NoError(t, err)
	assert.Equal(t, "key-enabled", resolvedFallback)
	assert.NotContains(t, resolvedFallback, "\n")

	// 3. updateBatchTasks partitions tasks by resolved single polling key.

	ch := &model.Channel{
		Id:     88,
		Type:   constant.ChannelTypeTaskPlugin,
		Status: common.ChannelStatusEnabled,
		Key:    "batch-key-1\nbatch-key-2",
		ChannelInfo: model.ChannelInfo{
			IsMultiKey: true,
		},
	}
	require.NoError(t, db.Create(ch).Error)

	t1 := &model.Task{TaskID: "bt-1", ChannelId: ch.Id, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{Key: "batch-key-1"}}
	t2 := &model.Task{TaskID: "bt-2", ChannelId: ch.Id, Status: model.TaskStatusInProgress, PrivateData: model.TaskPrivateData{Key: "batch-key-2"}}
	stub := &stubBatchPollAdaptor{}
	require.NoError(t, updateBatchTasks(context.Background(), stub, ch.Id, []string{"bt-1", "bt-2"}, map[string]*model.Task{
		"bt-1": t1,
		"bt-2": t2,
	}))
	assert.Equal(t, []string{"batch-key-1", "batch-key-2"}, stub.seenKeys)
	assert.Equal(t, [][]string{{"bt-1"}, {"bt-2"}}, stub.seenIDs)
}

func TestMissingPinnedPluginDoesNotCallCurrentVersion(t *testing.T) {
	oldPlatform, oldPinned := GetTaskAdaptorFunc, GetTaskAdaptorForTaskFunc
	t.Cleanup(func() { GetTaskAdaptorFunc, GetTaskAdaptorForTaskFunc = oldPlatform, oldPinned })
	current := &stubBatchPollAdaptor{}
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return current }
	GetTaskAdaptorForTaskFunc = func(*model.Task, constant.TaskPlatform) TaskPollingAdaptor { return nil }

	task := &model.Task{TaskID: "missing-pin", ID: 11, ChannelId: 7, Status: model.TaskStatusQueued,
		PrivateData: model.TaskPrivateData{Execution: &model.TaskExecutionSnapshot{
			TaskPlugin: &model.TaskPluginSnapshot{Key: "plugin", Version: "1"},
		}},
	}
	require.Nil(t, ResolveTaskPollingAdaptor(task, task.Platform))
	require.Same(t, current, ResolveTaskPollingAdaptor(&model.Task{}, task.Platform))

	ctx := context.Background()
	tasks := map[string]*model.Task{"11": task}
	ch := &model.Channel{Id: 7, Type: constant.ChannelTypeTaskPlugin, Key: "test"}
	require.ErrorContains(t, updateVideoSingleTask(ctx, current, ch, "11", tasks), "pinned task plugin")
	DispatchPlatformUpdate(ctx, task.Platform, map[int][]string{7: {"11"}}, tasks)
	require.Empty(t, current.seenIDs)
	require.Equal(t, model.TaskStatus(model.TaskStatusQueued), task.Status)
}
