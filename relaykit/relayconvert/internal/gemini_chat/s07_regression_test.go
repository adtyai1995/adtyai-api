package geminichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func TestGeminiToChat_StreamSeparatesReasoningAndContent(t *testing.T) {
	resp := &dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Index: 0,
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "step 1; ", Thought: true},
						{Text: "step 2", Thought: true},
						{Text: "Final answer"},
					},
				},
			},
		},
	}

	chunk, _ := StreamResponseGeminiChat2OpenAI(resp)
	if chunk == nil || len(chunk.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %#v", chunk)
	}
	delta := chunk.Choices[0].Delta
	if got := delta.GetReasoningContent(); got != "step 1; step 2" {
		t.Fatalf("expected reasoning 'step 1; step 2', got %q", got)
	}
	if got := delta.GetContentString(); got != "Final answer" {
		t.Fatalf("expected content 'Final answer', got %q", got)
	}
}

func TestGeminiToChat_NonStreamIsolatesIsToolCallPerCandidateAndJoinsThoughts(t *testing.T) {
	stop := "STOP"
	resp := &dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Index:        0,
				FinishReason: &stop,
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "think A ", Thought: true},
						{Text: "think B", Thought: true},
						{FunctionCall: &dto.FunctionCall{ID: "fc_1", FunctionName: "lookup", Arguments: map[string]any{"q": "go"}}},
					},
				},
			},
			{
				Index:        1,
				FinishReason: &stop,
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "plain text reply"},
					},
				},
			},
		},
	}

	chatResp := ResponseGeminiChat2OpenAI("id_1", 1000, resp)
	if len(chatResp.Choices) != 2 {
		t.Fatalf("expected 2 choices, got %d", len(chatResp.Choices))
	}
	if chatResp.Choices[0].FinishReason != types.FinishReasonToolCalls {
		t.Fatalf("candidate 0 expected finish_reason=tool_calls, got %q", chatResp.Choices[0].FinishReason)
	}
	if got := chatResp.Choices[0].Message.GetReasoningContent(); got != "think A think B" {
		t.Fatalf("candidate 0 expected concatenated thoughts 'think A think B', got %q", got)
	}
	if chatResp.Choices[1].FinishReason != types.FinishReasonStop {
		t.Fatalf("candidate 1 expected finish_reason=stop (not polluted by candidate 0 tool call), got %q", chatResp.Choices[1].FinishReason)
	}
}

func TestUsageFromGeminiMetadata_CaseInsensitiveModalityAndNonNegativeCompletion(t *testing.T) {
	meta := &dto.GeminiUsageMetadata{
		PromptTokenCount:     120,
		CandidatesTokenCount: 0,
		TotalTokenCount:      100, // intentionally < PromptTokenCount to test max(..., 0) guard
		PromptTokensDetails: []dto.GeminiPromptTokensDetails{
			{Modality: "image", TokenCount: 120},
		},
	}
	usage := UsageFromGeminiMetadata(meta, 0)
	if usage == nil {
		t.Fatal("expected non-nil usage")
	}
	if usage.CompletionTokens != 0 {
		t.Fatalf("expected non-negative CompletionTokens=0, got %d", usage.CompletionTokens)
	}
	if usage.PromptTokensDetails.ImageTokens != 120 {
		t.Fatalf("expected case-insensitive ImageTokens=120, got %d", usage.PromptTokensDetails.ImageTokens)
	}
	if usage.PromptTokensDetails.TextTokens != 0 {
		t.Fatalf("expected image-only prompt TextTokens=0, got %d", usage.PromptTokensDetails.TextTokens)
	}
}

func TestGeminiRequestToOpenAIChat_PreservesFunctionResponseParts(t *testing.T) {
	req := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{
			{
				Role: "user",
				Parts: []dto.GeminiPart{
					{
						FunctionResponse: &dto.GeminiFunctionResponse{
							ID:       json.RawMessage(`"call_1"`),
							Name:     "read_img",
							Response: map[string]any{"ok": true},
							Parts:    json.RawMessage(`[{"text":"caption text"},{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo="}}]`),
						},
					},
				},
			},
		},
	}

	oaiReq, err := GeminiGenerateContentRequestToOpenAIChat(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("GeminiGenerateContentRequestToOpenAIChat failed: %v", err)
	}
	if len(oaiReq.Messages) != 1 || oaiReq.Messages[0].Role != "tool" {
		t.Fatalf("expected 1 tool message, got %#v", oaiReq.Messages)
	}
	parts := oaiReq.Messages[0].ParseContent()
	if len(parts) < 3 {
		t.Fatalf("expected structured response + text part + image part, got %#v", parts)
	}
}
