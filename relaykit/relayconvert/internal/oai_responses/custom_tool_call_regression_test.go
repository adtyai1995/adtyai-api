package oairesponses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

func TestCustomToolCall_ResponsesToChat_NonStreamStreamAndBuffered(t *testing.T) {
	// 1. Non-stream Responses -> Chat
	resp := &dto.OpenAIResponsesResponse{
		ID:    "resp_1",
		Model: "gpt-5",
		Output: []dto.ResponsesOutput{
			{
				Type:   responsesOutputTypeCustomToolCall,
				ID:     "item_1",
				CallId: "call_sql_1",
				Name:   "sql_exec",
				Input:  json.RawMessage(`"SELECT * FROM users WHERE id = 1"`),
			},
		},
	}
	chatResp, _, err := ResponsesResponseToChatCompletionsResponse(resp, "chat_1")
	if err != nil {
		t.Fatalf("ResponsesResponseToChatCompletionsResponse failed: %v", err)
	}
	if len(chatResp.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %d", len(chatResp.Choices))
	}
	tcs := chatResp.Choices[0].Message.ParseToolCalls()
	if len(tcs) != 1 || tcs[0].Function.Name != "sql_exec" || tcs[0].Function.Arguments != "SELECT * FROM users WHERE id = 1" {
		t.Fatalf("unexpected non-stream custom_tool_call conversion: %#v", tcs)
	}

	// 2. Stream Responses -> Chat (delta + done with event.Input)
	state := NewResponsesToChatStreamState("gpt-5", false)
	outIdx := 0
	events := []*dto.ResponsesStreamResponse{
		{
			Type:        responsesEventOutputItemAdded,
			OutputIndex: &outIdx,
			Item: &dto.ResponsesOutput{
				Type:   responsesOutputTypeCustomToolCall,
				ID:     "item_1",
				CallId: "call_sql_2",
				Name:   "sql_exec",
			},
		},
		{
			Type:        responsesEventCustomToolInputDelta,
			OutputIndex: &outIdx,
			ItemID:      "item_1",
			Delta:       "SELECT 1",
		},
		{
			Type:        responsesEventCustomToolInputDone,
			OutputIndex: &outIdx,
			ItemID:      "item_1",
			Input:       kitutil.GetPointer("SELECT 1 + 1"),
		},
	}
	var streamedArgs strings.Builder
	for _, ev := range events {
		chunks, convErr := ResponsesStreamEventToChatChunks(ev, state)
		if convErr != nil {
			t.Fatalf("stream convert failed on %s: %v", ev.Type, convErr)
		}
		for _, ch := range chunks {
			for _, c := range ch.Choices {
				for _, tc := range c.Delta.ToolCalls {
					streamedArgs.WriteString(tc.Function.Arguments)
				}
			}
		}
	}
	if streamedArgs.String() != "SELECT 1 + 1" {
		t.Fatalf("expected streamed custom_tool_call args 'SELECT 1 + 1', got %q", streamedArgs.String())
	}

	// 3. ResponsesBufferedAccumulator preserves custom_tool_call Input field
	acc := NewResponsesBufferedAccumulator()
	for _, ev := range events {
		acc.ProcessEvent(ev)
	}
	built := acc.BuildOutput()
	if len(built) != 1 || built[0].Type != responsesOutputTypeCustomToolCall {
		t.Fatalf("expected 1 custom_tool_call output, got %#v", built)
	}
	if built[0].ArgumentsString() != "SELECT 1 + 1" || len(built[0].Input) == 0 {
		t.Fatalf("expected buffered custom_tool_call Input populated, got %#v", built[0])
	}
}

func TestCustomToolCall_ResponsesToClaude_NonStreamAndStreamValidJSON(t *testing.T) {
	// 1. Non-stream Responses -> Claude wraps raw string input into JSON object {"input": ...}
	rawInput := "line1\n\"quoted\"\\path"
	encodedInput, _ := json.Marshal(rawInput)
	resp := &dto.OpenAIResponsesResponse{
		ID:    "resp_c1",
		Model: "gpt-5",
		Output: []dto.ResponsesOutput{
			{
				Type:   responsesOutputTypeCustomToolCall,
				ID:     "item_c1",
				CallId: "call_c1",
				Name:   "patch_tool",
				Input:  encodedInput,
			},
		},
	}
	claudeResp, _, err := ResponsesResponseToClaudeMessagesResponse(resp)
	if err != nil {
		t.Fatalf("ResponsesResponseToClaudeMessagesResponse failed: %v", err)
	}
	if len(claudeResp.Content) != 1 || claudeResp.Content[0].Type != "tool_use" {
		t.Fatalf("expected 1 tool_use block, got %#v", claudeResp.Content)
	}
	inputMap, ok := claudeResp.Content[0].Input.(map[string]any)
	if !ok || inputMap["input"] != rawInput {
		t.Fatalf("expected Claude tool_use input wrapped as map{input:...}, got %#v", claudeResp.Content[0].Input)
	}

	// 2. Stream Responses -> Claude streams valid JSON {"input":"..."} fragments
	state := NewResponsesToClaudeStreamState("resp_c2", "gpt-5")
	outIdx := 0
	streamEvents := []*dto.ResponsesStreamResponse{
		{
			Type:        responsesEventOutputItemAdded,
			OutputIndex: &outIdx,
			Item: &dto.ResponsesOutput{
				Type:   responsesOutputTypeCustomToolCall,
				ID:     "item_c2",
				CallId: "call_c2",
				Name:   "patch_tool",
			},
		},
		{
			Type:        responsesEventCustomToolInputDelta,
			OutputIndex: &outIdx,
			ItemID:      "item_c2",
			Delta:       "line1\n",
		},
		{
			Type:        responsesEventCustomToolInputDone,
			OutputIndex: &outIdx,
			ItemID:      "item_c2",
			Input:       kitutil.GetPointer(rawInput),
		},
		{
			Type: responsesEventCompleted,
			Response: &dto.OpenAIResponsesResponse{
				ID:     "resp_c2",
				Model:  "gpt-5",
				Status: json.RawMessage(`"completed"`),
			},
		},
	}
	var partialJSON strings.Builder
	for _, ev := range streamEvents {
		chunks, _, convErr := state.ConvertChunk(ev, 10)
		if convErr != nil {
			t.Fatalf("Claude stream convert failed on %s: %v", ev.Type, convErr)
		}
		for _, ch := range chunks {
			if ch.Delta != nil && ch.Delta.Type == "input_json_delta" && ch.Delta.PartialJson != nil {
				partialJSON.WriteString(*ch.Delta.PartialJson)
			}
		}
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(partialJSON.String()), &decoded); err != nil {
		t.Fatalf("streamed Claude custom_tool_call partial_json is invalid JSON %q: %v", partialJSON.String(), err)
	}
	if decoded["input"] != rawInput {
		t.Fatalf("expected decoded input %q, got %q", rawInput, decoded["input"])
	}
	_ = kitutil.GetPointer(0)
}
