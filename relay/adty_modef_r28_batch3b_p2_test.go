package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/ali"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeFR28_P2_09_TryRealtimeFetchRollsBackMutatedTaskWhenPersistFails(t *testing.T) {
	oldDB := model.DB
	dsn := "file:r28_p2_09_realtime?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	// Intentionally DO NOT migrate model.Task table so ApplyPolledTaskResult fails persistence!

	prev := system_setting.GetFetchSetting()
	t.Cleanup(func() {
		rawPorts, _ := common.Marshal(prev.AllowedPorts)
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": "true",
			"fetch_setting.allow_private_ip":       "false",
			"fetch_setting.allowed_ports":          string(rawPorts),
		})
	})
	_ = config.GlobalConfig.LoadFromDB(map[string]string{
		"fetch_setting.enable_ssrf_protection": "false",
		"fetch_setting.allow_private_ip":       "true",
		"fetch_setting.allowed_ports":          `["*"]`,
	})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"operations/123","done":true,"response":{"generateVideoResponse":{"generatedSamples":[{"video":{"uri":"https://cdn.example/video.mp4"}}]}}}`))
	}))
	defer upstream.Close()

	baseURL := upstream.URL
	require.NoError(t, db.Create(&model.Channel{
		Id:      961,
		Name:    "GeminiVideo961",
		Type:    constant.ChannelTypeGemini,
		Status:  common.ChannelStatusEnabled,
		Key:     "test-gemini-key",
		BaseURL: &baseURL,
	}).Error)

	task := &model.Task{
		ID:         1,
		TaskID:     "task_r28_p209",
		Platform:   constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)),
		ChannelId:  961,
		Status:     model.TaskStatusInProgress,
		Action:     constant.TaskActionTextToVideo,
		Properties: model.Properties{OriginModelName: "veo-2.0-generate-001"},
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "operations/123",
			Key:            "test-gemini-key",
		},
	}

	got := tryRealtimeFetch(context.Background(), task, false)
	assert.Nil(t, got, "unpersisted terminal poll result must not be returned as success")
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), task.Status, "in-memory task must roll back to snapshot when ApplyPolledTaskResult fails")
}

func TestModeFR28_P2_10_OpenAIMappedSuffixPrecedenceAndChatThinkingBudget(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("mapped model effort overrides origin model effort in openai.Adaptor", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		origReq := &dto.GeneralOpenAIRequest{
			Model:    "gpt-5-low",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		}
		outbound := &dto.GeneralOpenAIRequest{
			Model:    "gpt-5-low",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		}
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-5-low",
			Request:         origReq,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeOpenAI,
				UpstreamModelName: "gpt-5-high",
			},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, outbound))

		adaptor := &openai.Adaptor{}
		converted, err := adaptor.ConvertOpenAIRequest(c, info, outbound)
		require.NoError(t, err)
		chatReq, ok := converted.(*dto.GeneralOpenAIRequest)
		require.True(t, ok)
		assert.Equal(t, "gpt-5", chatReq.Model)
		assert.Equal(t, "high", chatReq.ReasoningEffort, "mapped-model suffix high must not be overwritten back to origin low")
		assert.Equal(t, "high", info.ReasoningEffort)
	})

	t.Run("@thinking:4096 on Chat sets portable effort without OpenRouter reasoning pollution and maps Ali Qwen budget", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

		origReq := &dto.GeneralOpenAIRequest{
			Model:    "qwen3-235b-a22b@thinking:4096",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		}
		outbound := &dto.GeneralOpenAIRequest{
			Model:    "qwen3-235b-a22b@thinking:4096",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		}
		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeChatCompletions,
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "qwen3-235b-a22b@thinking:4096",
			Request:         origReq,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeAli,
				UpstreamModelName: "qwen3-235b-a22b@thinking:4096",
			},
		}
		require.NoError(t, helper.ApplyReasoningModelSuffix(c, info, outbound))
		assert.Nil(t, outbound.Reasoning, "must not pollute non-OpenRouter Chat request with OpenRouter reasoning JSON")
		assert.Equal(t, "medium", outbound.ReasoningEffort)

		// OpenRouter still receives exact max_tokens:4096 via ReasoningConversion!
		orCopy := *outbound
		orInfo := *info
		orMeta := *info.ChannelMeta
		orMeta.ChannelType = constant.ChannelTypeOpenRouter
		orInfo.ChannelMeta = &orMeta
		oaiAdaptor := &openai.Adaptor{}
		orConverted, err := oaiAdaptor.ConvertOpenAIRequest(c, &orInfo, &orCopy)
		require.NoError(t, err)
		orReq := orConverted.(*dto.GeneralOpenAIRequest)
		var orReasoning map[string]any
		require.NoError(t, json.Unmarshal(orReq.Reasoning, &orReasoning))
		assert.Equal(t, float64(4096), orReasoning["max_tokens"])

		// Ali DashScope Chat receives native enable_thinking=true & thinking_budget=4096!
		aliAdaptor := &ali.Adaptor{}
		aliConverted, err := aliAdaptor.ConvertOpenAIRequest(c, info, outbound)
		require.NoError(t, err)
		aliReq := aliConverted.(*dto.GeneralOpenAIRequest)
		assert.Equal(t, "true", string(aliReq.EnableThinking))
		assert.Equal(t, "4096", string(aliReq.ThinkingBudget))
		assert.Empty(t, aliReq.ReasoningEffort)
	})
}
