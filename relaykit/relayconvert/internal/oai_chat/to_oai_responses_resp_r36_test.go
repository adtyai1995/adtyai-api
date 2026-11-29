package oaichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageFromChatUsagePreservesCacheCreationInputTokensAlone(t *testing.T) {
	usage := dto.Usage{PromptTokens: 12, TotalTokens: 12}
	usage.PromptTokensDetails.CacheCreationInputTokens = 9

	converted := UsageFromChatUsage(&usage)

	require.NotNil(t, converted.InputTokensDetails)
	assert.Equal(t, 9, converted.InputTokensDetails.CacheCreationInputTokens)
}

func TestChatToResponsesStreamContentPartAndOrder(t *testing.T) {
	// D2-13 (#8481): reasoning closes before message starts, message emits
	// content_part.added/done, and message closes before function_call starts.
	state := NewChatToResponsesStreamState("resp_1", "gpt-5")
	state.EmitSequenceNumber = true

	var eventTypes []string
	push := func(chunk *dto.ChatCompletionsStreamResponse) {
		evts, err := ChatCompletionsStreamChunkToResponsesEvents(chunk, state)
		require.NoError(t, err)
		for _, e := range evts {
			eventTypes = append(eventTypes, e.Type)
		}
	}

	reasoning := "think"
	text := "hello"
	idx0 := 0
	push(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ReasoningContent: &reasoning}}},
	})
	push(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Content: &text}}},
	})
	push(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
			ToolCalls: []dto.ToolCallResponse{{Index: &idx0, ID: "call_1", Function: dto.FunctionResponse{Name: "get_weather", Arguments: `{"city":"NYC"}`}}},
		}}},
	})
	for _, e := range FinalizeChatCompletionsStreamToResponses(state) {
		eventTypes = append(eventTypes, e.Type)
	}

	assert.Equal(t, []string{
		"response.created",
		"response.output_item.added",
		"response.reasoning_summary_part.added",
		"response.reasoning_summary_text.delta",
		"response.reasoning_summary_text.done",
		"response.reasoning_summary_part.done",
		"response.output_item.done",
		"response.output_item.added",
		"response.content_part.added",
		"response.output_text.delta",
		"response.output_text.done",
		"response.content_part.done",
		"response.output_item.done",
		"response.output_item.added",
		"response.function_call_arguments.delta",
		"response.function_call_arguments.done",
		"response.output_item.done",
		"response.completed",
	}, eventTypes)
}

func TestChatToResponsesReqSetsStrictFalseByDefault(t *testing.T) {
	// D2-13 (#8490): Chat function tools without explicit strict emit strict:false
	// so Responses API does not default to strict:true and reject non-strict schemas.
	strictTrue := true
	req := &dto.GeneralOpenAIRequest{
		Model:    "gpt-5",
		Messages: []dto.Message{{Role: "user", Content: "hi"}},
		Tools: []dto.ToolCallRequest{
			{Type: "function", Function: dto.FunctionRequest{Name: "relaxed_fn", Parameters: json.RawMessage(`{"type":"object"}`)}},
			{Type: "function", Function: dto.FunctionRequest{Name: "strict_fn", Parameters: json.RawMessage(`{"type":"object"}`), Strict: &strictTrue}},
		},
	}
	converted, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
	require.NoError(t, err)
	var tools []map[string]any
	require.NoError(t, kitutil.Unmarshal(converted.Tools, &tools))
	require.Len(t, tools, 2)
	assert.Equal(t, false, tools[0]["strict"])
	assert.Equal(t, true, tools[1]["strict"])
}
