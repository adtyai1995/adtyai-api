package claudemessages

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

func TestClaudeToChat_SignatureDeltaDoesNotInjectNewlineAndJoinsMultiThinking(t *testing.T) {
	// Stream signature_delta must return nil (never inject a stray "\n" into reasoning)
	sig := "sig_abc"
	sigResp := StreamResponseClaude2OpenAI(&dto.ClaudeResponse{
		Type: "content_block_delta",
		Delta: &dto.ClaudeMediaMessage{
			Type:      "signature_delta",
			Signature: sig,
		},
	})
	if sigResp != nil {
		t.Fatalf("expected nil chunk for signature_delta, got %#v", sigResp)
	}

	// Non-stream multiple thinking blocks must be concatenated instead of overwriting
	resp := ResponseClaude2OpenAI(&dto.ClaudeResponse{
		Id:    "msg_1",
		Model: "claude-sonnet-4-5",
		Content: []dto.ClaudeMediaMessage{
			{Type: "thinking", Thinking: kitutil.GetPointer("first thought. ")},
			{Type: "thinking", Thinking: kitutil.GetPointer("second thought.")},
			{Type: "text", Text: kitutil.GetPointer("answer")},
		},
		StopReason: "end_turn",
	})
	if len(resp.Choices) != 1 {
		t.Fatalf("expected 1 choice, got %d", len(resp.Choices))
	}
	if got := resp.Choices[0].Message.GetReasoningContent(); got != "first thought. second thought." {
		t.Fatalf("expected concatenated thinking blocks, got %q", got)
	}
}
