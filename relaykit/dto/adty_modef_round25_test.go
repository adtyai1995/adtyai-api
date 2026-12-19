package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

func TestModeF_R25_08_PreTokenizedInputCountedInTokenCountMeta(t *testing.T) {
	var embSingle EmbeddingRequest
	if err := kitutil.Unmarshal([]byte(`{"model":"text-embedding-3-large","input":[101,102,103,104]}`), &embSingle); err != nil {
		t.Fatalf("unmarshal single token array: %v", err)
	}
	if got := embSingle.GetTokenCountMeta().PreTokenizedTokens; got != 4 {
		t.Fatalf("single embedding token array: got %d, want 4", got)
	}

	var embBatch EmbeddingRequest
	if err := kitutil.Unmarshal([]byte(`{"model":"text-embedding-3-large","input":[[1,2,3],[4,5]]}`), &embBatch); err != nil {
		t.Fatalf("unmarshal batch token arrays: %v", err)
	}
	if got := embBatch.GetTokenCountMeta().PreTokenizedTokens; got != 5 {
		t.Fatalf("batch embedding token arrays: got %d, want 5", got)
	}

	var comp GeneralOpenAIRequest
	if err := kitutil.Unmarshal([]byte(`{"model":"gpt-3.5-turbo-instruct","prompt":[[11,12],[13,14,15]]}`), &comp); err != nil {
		t.Fatalf("unmarshal completions token arrays: %v", err)
	}
	if got := comp.GetTokenCountMeta().PreTokenizedTokens; got != 5 {
		t.Fatalf("completions token arrays: got %d, want 5", got)
	}
}
