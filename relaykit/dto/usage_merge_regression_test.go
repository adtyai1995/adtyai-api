package dto

import (
	"encoding/json"
	"testing"
)

func TestMergeGeminiUsageMetadataNonZero_PreservesThoughtsTokenCount(t *testing.T) {
	dst := &GeminiUsageMetadata{
		PromptTokenCount:     100,
		CandidatesTokenCount: 20,
		ThoughtsTokenCount:   45,
		TotalTokenCount:      165,
	}
	trailing := &GeminiUsageMetadata{
		PromptTokenCount:     100,
		CandidatesTokenCount: 55,
		ThoughtsTokenCount:   0,
		TotalTokenCount:      155,
	}

	merged := MergeGeminiUsageMetadataNonZero(dst, trailing)
	if merged == nil {
		t.Fatal("expected non-nil merged metadata")
	}
	if merged.CandidatesTokenCount != 55 {
		t.Fatalf("expected CandidatesTokenCount=55, got %d", merged.CandidatesTokenCount)
	}
	if merged.ThoughtsTokenCount != 45 {
		t.Fatalf("expected ThoughtsTokenCount=45 to be preserved, got %d", merged.ThoughtsTokenCount)
	}
}

func TestBillingUsage_ImageOnlyPromptDoesNotFallbackToTextTokens(t *testing.T) {
	u := &Usage{
		PromptTokens: 258,
		TotalTokens:  258,
		PromptTokensDetails: InputTokenDetails{
			ImageTokens: 258,
		},
	}
	bu := NewOpenAIChatBillingUsage(u)
	canonical, ok := bu.CanonicalUsage()
	if !ok || canonical == nil {
		t.Fatal("expected canonical usage")
	}
	if canonical.PromptTokensDetails.ImageTokens != 258 {
		t.Fatalf("expected ImageTokens=258, got %d", canonical.PromptTokensDetails.ImageTokens)
	}
	if canonical.PromptTokensDetails.TextTokens != 0 {
		t.Fatalf("expected TextTokens=0 for image-only prompt, got %d", canonical.PromptTokensDetails.TextTokens)
	}
}

func TestResponsesOutput_CustomToolCallInputAndMarshal(t *testing.T) {
	out := ResponsesOutput{
		Type:   "custom_tool_call",
		CallId: "call_1",
		Name:   "sql_runner",
		Input:  json.RawMessage(`"SELECT 1"`),
	}
	if got := out.ArgumentsString(); got != "SELECT 1" {
		t.Fatalf("expected ArgumentsString()='SELECT 1', got %q", got)
	}
	if got := out.InputString(); got != "SELECT 1" {
		t.Fatalf("expected InputString()='SELECT 1', got %q", got)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if decoded["input"] != "SELECT 1" {
		t.Fatalf("expected marshaled input='SELECT 1', got %#v", decoded["input"])
	}
	if _, hasArgs := decoded["arguments"]; hasArgs {
		t.Fatalf("custom_tool_call should not emit arguments field: %s", string(raw))
	}
}

func TestTokenCountMeta_MediaFileDocumentAndBatch(t *testing.T) {
	respReq := &OpenAIResponsesRequest{
		Model: "gpt-4.1",
		Input: json.RawMessage(`[{
			"role": "user",
			"content": [
				{"type": "input_image", "image_url": "https://example.com/a.png", "detail": "high"},
				{"type": "input_file", "file_data": "data:application/pdf;base64,JVBERi0=", "filename": "a.pdf"}
			]
		}]`),
	}
	meta := respReq.GetTokenCountMeta()
	if len(meta.Files) != 2 {
		t.Fatalf("expected 2 files in responses token count meta, got %d", len(meta.Files))
	}
	if meta.Files[0].Detail != "high" {
		t.Fatalf("expected input_image detail='high', got %q", meta.Files[0].Detail)
	}

	claudeReq := &ClaudeRequest{
		Model: "claude-sonnet-4-5",
		Messages: []ClaudeMessage{
			{
				Role: "user",
				Content: []any{
					map[string]any{
						"type": "document",
						"source": map[string]any{
							"type":       "base64",
							"media_type": "application/pdf",
							"data":       "JVBERi0=",
						},
					},
				},
			},
		},
	}
	claudeMeta := claudeReq.GetTokenCountMeta()
	if len(claudeMeta.Files) != 1 {
		t.Fatalf("expected 1 document file in claude token count meta, got %d", len(claudeMeta.Files))
	}

	geminiReq := &GeminiChatRequest{
		Tools: json.RawMessage("   [{\"functionDeclarations\":[]}]  "),
		Requests: []GeminiChatRequest{
			{
				Contents: []GeminiChatContent{
					{
						Role: "user",
						Parts: []GeminiPart{
							{Text: "hello batch"},
							{FileData: &GeminiFileData{MimeType: "application/pdf", FileUri: "https://example.com/doc.pdf"}},
						},
					},
				},
			},
		},
	}
	if len(geminiReq.GetTools()) != 1 {
		t.Fatalf("expected GetTools() to trim whitespace and parse 1 tool, got %d", len(geminiReq.GetTools()))
	}
	gMeta := geminiReq.GetTokenCountMeta()
	if len(gMeta.Files) != 1 {
		t.Fatalf("expected 1 file from gemini batch request, got %d", len(gMeta.Files))
	}
}

func TestMessage_GetFileSnakeCaseAndParseContentVideoUrl(t *testing.T) {
	media := MediaContent{
		Type: ContentTypeFile,
		File: map[string]any{
			"file_name": "report.pdf",
			"file_id":   "file_123",
		},
	}
	file := media.GetFile()
	if file == nil || file.FileName != "report.pdf" || file.FileId != "file_123" {
		t.Fatalf("unexpected GetFile result: %#v", file)
	}

	msg := Message{
		Role: "user",
		Content: []any{
			map[string]any{
				"type":      ContentTypeVideoUrl,
				"video_url": "https://example.com/v.mp4",
			},
		},
	}
	parts := msg.ParseContent()
	if len(parts) != 1 || parts[0].GetVideoUrl() == nil || parts[0].GetVideoUrl().Url != "https://example.com/v.mp4" {
		t.Fatalf("expected ParseContent to preserve string video_url, got %#v", parts)
	}
}
