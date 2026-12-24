package oaichat

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

func TestChatToClaudeStream_EmptyChoicesWithUsageDoesNotTerminateEarly(t *testing.T) {
	meta := &convmeta.Values{
		SendResponseCount:    1,
		EstimatePromptTokens: 10,
	}

	// Chunk 1: empty Choices carrying early usage only (must NOT emit message_stop or set Done)
	chunk1 := &dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-4o",
		Usage: &dto.Usage{PromptTokens: 25, CompletionTokens: 0, TotalTokens: 25},
	}
	res1 := StreamResponseOpenAI2Claude(chunk1, meta)
	for _, r := range res1 {
		if r.Type == "message_stop" {
			t.Fatalf("empty Choices chunk with usage must not emit message_stop prematurely: %#v", res1)
		}
	}
	if meta.EnsureClaudeConvertInfo().Done {
		t.Fatal("empty Choices chunk with usage must not set state.Done=true")
	}

	// Chunk 2: subsequent content still converts normally
	meta.SendResponseCount = 2
	hello := "hello"
	chunk2 := &dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-4o",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{Index: 0, Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Content: &hello}},
		},
	}
	res2 := StreamResponseOpenAI2Claude(chunk2, meta)
	foundTextDelta := false
	for _, r := range res2 {
		if r.Type == "content_block_delta" && r.Delta != nil && r.Delta.Text != nil && *r.Delta.Text == "hello" {
			foundTextDelta = true
		}
	}
	if !foundTextDelta {
		t.Fatalf("expected text delta 'hello' after usage-only chunk, got %#v", res2)
	}

	// Chunk 3: trailing usage-only chunk records completion tokens, still waits for Finalize
	meta.SendResponseCount = 3
	chunk3 := &dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-4o",
		Usage: &dto.Usage{PromptTokens: 25, CompletionTokens: 12, TotalTokens: 37},
	}
	res3 := StreamResponseOpenAI2Claude(chunk3, meta)
	for _, r := range res3 {
		if r.Type == "message_stop" {
			t.Fatalf("usage-only trailing chunk should let Finalize emit message_stop, got %#v", res3)
		}
	}

	// Finalize emits message_delta (with merged usage) + message_stop
	final := FinalizeStreamResponseOpenAI2Claude(meta)
	sawDelta, sawStop := false, false
	for _, r := range final {
		if r.Type == "message_delta" {
			sawDelta = true
			if r.Usage == nil || r.Usage.InputTokens != 25 || r.Usage.OutputTokens != 12 {
				t.Fatalf("expected finalized usage 25/12, got %#v", r.Usage)
			}
		}
		if r.Type == "message_stop" {
			sawStop = true
		}
	}
	if !sawDelta || !sawStop {
		t.Fatalf("expected Finalize to emit message_delta and message_stop, got %#v", final)
	}
}

func TestChatToClaudeStream_SameFrameReasoningContentAndToolCallsAreAllEmitted(t *testing.T) {
	meta := &convmeta.Values{
		SendResponseCount:    1,
		EstimatePromptTokens: 5,
	}
	reasoning := "let me think"
	content := "calling tool now"
	toolIdx := 0
	chunk := &dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_2",
		Model: "gpt-4o",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index: 0,
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					ReasoningContent: &reasoning,
					Content:          &content,
					ToolCalls: []dto.ToolCallResponse{
						{
							Index: &toolIdx,
							ID:    "call_1",
							Type:  "function",
							Function: dto.FunctionResponse{
								Name:      "get_weather",
								Arguments: `{"city":"Beijing"}`,
							},
						},
					},
				},
			},
		},
	}

	events := StreamResponseOpenAI2Claude(chunk, meta)
	sawThinking, sawText, sawTool := false, false, false
	for _, ev := range events {
		if ev.Type == "content_block_delta" && ev.Delta != nil {
			if ev.Delta.Type == "thinking_delta" && ev.Delta.Thinking != nil && *ev.Delta.Thinking == reasoning {
				sawThinking = true
			}
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != nil && *ev.Delta.Text == content {
				sawText = true
			}
		}
		if ev.Type == "content_block_start" && ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" && ev.ContentBlock.Name == "get_weather" {
			sawTool = true
		}
	}
	if !sawThinking || !sawText || !sawTool {
		t.Fatalf("expected thinking(%v), text(%v), and tool_use(%v) all emitted from same frame", sawThinking, sawText, sawTool)
	}
}

func TestChatToGeminiRequest_PreservesTrailingTextAfterMarkdownImageAndMapsReasoning(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		DecodeBase64FileData: func(dataURL string) (string, string, error) {
			trimmed := strings.TrimPrefix(dataURL, "data:")
			mimeType, data, _ := strings.Cut(trimmed, ";base64,")
			return mimeType, data, nil
		},
	})
	t.Cleanup(func() {
		relaymedia.SetMediaResolver(relaymedia.MediaResolver{})
	})
	req := dto.GeneralOpenAIRequest{
		Model: "gemini-2.5-pro",
		Messages: []dto.Message{
			{
				Role:             "assistant",
				ReasoningContent: kitutil.GetPointer("prior chain of thought"),
				Content:          "before ![img](data:image/png;base64,iVBORw0KGgo=) trailing tail text",
			},
		},
	}

	geminiReq, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("OpenAIChatRequestToGeminiGenerateContent failed: %v", err)
	}
	if len(geminiReq.Contents) != 1 {
		t.Fatalf("expected 1 content entry, got %d", len(geminiReq.Contents))
	}
	parts := geminiReq.Contents[0].Parts
	sawThought, sawBefore, sawImage, sawTail := false, false, false, false
	for _, p := range parts {
		if p.Thought && p.Text == "prior chain of thought" {
			sawThought = true
		}
		if !p.Thought && p.Text == "before " {
			sawBefore = true
		}
		if p.InlineData != nil && p.InlineData.MimeType == "image/png" && p.InlineData.Data == "iVBORw0KGgo=" {
			sawImage = true
		}
		if !p.Thought && p.Text == " trailing tail text" {
			sawTail = true
		}
	}
	if !sawThought || !sawBefore || !sawImage || !sawTail {
		t.Fatalf("expected thought(%v), before(%v), image(%v), and trailing text(%v) in parts: %#v", sawThought, sawBefore, sawImage, sawTail, parts)
	}
}

func TestUsageFromChatUsage_PreservesCacheAndDetails(t *testing.T) {
	in := &dto.Usage{
		PromptTokens:         100,
		CompletionTokens:     40,
		TotalTokens:          140,
		PromptCacheHitTokens: 60,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 60,
			ImageTokens:  20,
		},
		CompletionTokenDetails: dto.OutputTokenDetails{
			ReasoningTokens: 15,
		},
	}
	out := UsageFromChatUsage(in)
	if out == nil {
		t.Fatal("expected non-nil usage")
	}
	if out.InputTokens != 100 || out.OutputTokens != 40 || out.PromptCacheHitTokens != 60 {
		t.Fatalf("unexpected basic/cache fields: %#v", out)
	}
	if out.InputTokensDetails == nil || out.InputTokensDetails.CachedTokens != 60 || out.InputTokensDetails.ImageTokens != 20 {
		t.Fatalf("expected InputTokensDetails populated, got %#v", out.InputTokensDetails)
	}
	if out.OutputTokensDetails == nil || out.OutputTokensDetails.ReasoningTokens != 15 {
		t.Fatalf("expected OutputTokensDetails populated, got %#v", out.OutputTokensDetails)
	}
}

func TestChatToGeminiRetainsThoughtPartsAndUsage(t *testing.T) {
	thought, answer := "upstream thought", "answer"
	usage := dto.Usage{PromptTokens: 4, CompletionTokens: 7, TotalTokens: 11}
	usage.CompletionTokenDetails.ReasoningTokens = 5
	check := func(response *dto.GeminiChatResponse, text bool) {
		t.Helper()
		require.NotNil(t, response)
		require.Len(t, response.Candidates, 1)
		parts := response.Candidates[0].Content.Parts
		require.NotEmpty(t, parts)
		assert.True(t, parts[0].Thought)
		assert.Equal(t, thought, parts[0].Text)
		if text {
			require.Len(t, parts, 2)
			assert.Equal(t, answer, parts[1].Text)
			assert.False(t, parts[1].Thought)
		}
		assert.Equal(t, 5, response.UsageMetadata.ThoughtsTokenCount)
		assert.Equal(t, 2, response.UsageMetadata.CandidatesTokenCount)
		assert.Equal(t, 11, response.UsageMetadata.TotalTokenCount)
	}
	response := &dto.OpenAITextResponse{Usage: usage, Choices: []dto.OpenAITextResponseChoice{{Message: dto.Message{Content: answer, ReasoningContent: &thought}}}}
	check(ResponseOpenAI2Gemini(response, nil), true)
	chunk := &dto.ChatCompletionsStreamResponse{Usage: &usage, Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ReasoningContent: &thought}}}}
	check(StreamResponseOpenAI2Gemini(chunk, nil), false)
	state := NewChatToGeminiStreamState()
	frames, err := state.ConvertChunk(chunk, nil)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	check(frames[0], false)
}
