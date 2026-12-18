package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func TestModeF_R24_06_GeminiEmbeddingGetTokenCountMetaIncludesMedia(t *testing.T) {
	rawSingle := `{
		"model": "models/gemini-embedding-2-preview",
		"content": {
			"parts": [
				{"inlineData": {"mimeType": "image/png", "data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}},
				{"inline_data": {"mime_type": "audio/mpeg", "data": "SUQz"}},
				{"fileData": {"mimeType": "video/mp4", "fileUri": "gs://demo-bucket/clip.mp4"}},
				{"file_data": {"mime_type": "application/pdf", "file_uri": "https://generativelanguage.googleapis.com/v1beta/files/doc1"}}
			]
		}
	}`
	var req GeminiEmbeddingRequest
	if err := kitutil.Unmarshal([]byte(rawSingle), &req); err != nil {
		t.Fatalf("unmarshal single embedding request failed: %v", err)
	}
	meta := req.GetTokenCountMeta()
	if meta == nil {
		t.Fatal("expected non-nil TokenCountMeta")
	}
	if len(meta.Files) != 4 {
		t.Fatalf("expected 4 media files, got %d", len(meta.Files))
	}
	wantTypes := []types.FileType{types.FileTypeImage, types.FileTypeAudio, types.FileTypeVideo, types.FileTypeFile}
	for i, want := range wantTypes {
		if meta.Files[i].FileType != want {
			t.Fatalf("file[%d]: got type %q, want %q", i, meta.Files[i].FileType, want)
		}
		if meta.Files[i].Source == nil {
			t.Fatalf("file[%d]: expected non-nil Source", i)
		}
	}

	rawBatch := `{
		"requests": [
			{"model": "models/gemini-embedding-2-preview", "content": {"parts": [{"text": "hello"}]}},
			{"model": "models/gemini-embedding-2-preview", "content": {"parts": [{"inlineData": {"mimeType": "image/jpeg", "data": "/9j/4AAQSkZJRg=="}}]}},
			{"model": "models/gemini-embedding-2-preview", "content": {"parts": [{"fileData": {"mimeType": "application/pdf", "fileUri": "gs://demo-bucket/a.pdf"}}]}}
		]
	}`
	var batchReq GeminiBatchEmbeddingRequest
	if err := kitutil.Unmarshal([]byte(rawBatch), &batchReq); err != nil {
		t.Fatalf("unmarshal batch embedding request failed: %v", err)
	}
	batchMeta := batchReq.GetTokenCountMeta()
	if batchMeta == nil {
		t.Fatal("expected non-nil batch TokenCountMeta")
	}
	if batchMeta.CombineText != "hello" {
		t.Fatalf("unexpected batch CombineText: %q", batchMeta.CombineText)
	}
	if len(batchMeta.Files) != 2 {
		t.Fatalf("expected 2 batch media files, got %d", len(batchMeta.Files))
	}
	if batchMeta.Files[0].FileType != types.FileTypeImage || batchMeta.Files[1].FileType != types.FileTypeFile {
		t.Fatalf("unexpected batch file types: %q, %q", batchMeta.Files[0].FileType, batchMeta.Files[1].FileType)
	}
}
