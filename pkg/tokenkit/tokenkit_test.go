package tokenkit

import (
	"strings"
	"testing"
)

func TestModelFamilyWordBoundariesAndPrefixes(t *testing.T) {
	tests := []struct {
		model string
		want  Family
	}{
		{"gpt-4-turbo", FamilyOpenAI},
		{"openai/gpt-4-turbo", FamilyOpenAI},
		{"o1", FamilyOpenAI},
		{"o1-mini", FamilyOpenAI},
		{"openai/o3-mini", FamilyOpenAI},
		{"ft:o4-mini-2025-04-16", FamilyOpenAI},
		{"chatgpt-4o-latest", FamilyOpenAI},
		// Must not falsely match o1/o3/o4 inside unrelated words.
		{"veo3", FamilyUnknown},
		{"veo3-fast", FamilyUnknown},
		{"doubao1", FamilyUnknown},
		{"doubao1.5-pro", FamilyUnknown},
		{"audio3", FamilyUnknown},
		{"video1-turbo", FamilyUnknown},
		{"hero4", FamilyUnknown},
		// Claude tiers
		{"claude-3-5-sonnet-20241022", FamilyClaude},
		{"claude-sonnet-4-6", FamilyClaude},
		{"us.anthropic.claude-opus-4-7-v1:0", FamilyClaude47},
		{"claude-sonnet-5", FamilyClaude47},
		{"claude-latest", FamilyClaude47},
		// Gemini
		{"gemini-2.5-flash", FamilyGemini},
		{"google/gemini-3.0-pro", FamilyGemini},
	}

	for _, tc := range tests {
		if got := ModelFamily(tc.model); got != tc.want {
			t.Errorf("ModelFamily(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

func TestUsesCl100kStripsVendorPrefix(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{"gpt-4", true},
		{"gpt-4-turbo", true},
		{"openai/gpt-4-turbo", true},
		{"openrouter/openai/gpt-4-0613", true},
		{"ft:gpt-4-0613", true},
		{"openai/ft:gpt-3.5-turbo", true},
		{"azure/gpt-35-turbo", true},
		{"openai/gpt-4o", false},
		{"openai/gpt-4.1", false},
		{"openai/gpt-5", false},
		{"openai/o3", false},
	}
	for _, tc := range tests {
		if got := usesCl100k(tc.model); got != tc.want {
			t.Errorf("usesCl100k(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestEstimateFamilyLongRunsDoNotCollapse(t *testing.T) {
	// P0-08: 100,000 continuous Latin letters, digits, Base64, or Hex must scale linearly.
	longLetters := strings.Repeat("a", 100_000)
	longDigits := strings.Repeat("9", 100_000)
	longBase64 := strings.Repeat("QWxhZGRpbjpvcGVuIHNlc2FtZQ", 3846) // ~100k chars
	longHex := strings.Repeat("deadbeef01234567", 6250)              // 100k chars

	for _, fam := range []Family{FamilyOpenAI, FamilyClaude, FamilyClaude47, FamilyGemini, FamilyUnknown} {
		if got := EstimateFamily(fam, longLetters); got < 15_000 {
			t.Errorf("EstimateFamily(%q, 100k letters) = %d, want >= 15000", fam, got)
		}
		if got := EstimateFamily(fam, longDigits); got < 30_000 {
			t.Errorf("EstimateFamily(%q, 100k digits) = %d, want >= 30000", fam, got)
		}
		if got := EstimateFamily(fam, longBase64); got < 15_000 {
			t.Errorf("EstimateFamily(%q, 100k base64) = %d, want >= 15000", fam, got)
		}
		if got := EstimateFamily(fam, longHex); got < 15_000 {
			t.Errorf("EstimateFamily(%q, 100k hex) = %d, want >= 15000", fam, got)
		}
	}
}

func TestEstimateOrdinaryWordsRemainCalibrated(t *testing.T) {
	// Ordinary 4-6 letter English words stay single word units.
	sentence := "The quick brown fox jumps over the lazy dog"
	// 9 short words (3-5 chars) + 8 spaces.
	for _, fam := range []Family{FamilyOpenAI, FamilyClaude, FamilyClaude47, FamilyGemini} {
		w := familyWeights[fam]
		want := int(9*w.Word + 8*w.Space)
		got := EstimateFamily(fam, sentence)
		if got < want || got > want+1 {
			t.Errorf("EstimateFamily(%q, ordinary sentence) = %d, want around %d", fam, got, want)
		}
	}

	if got := Estimate("claude-sonnet-4-5", ""); got != 0 {
		t.Errorf("Estimate empty = %d, want 0", got)
	}
	if got := Count("gpt-4o", ""); got != 0 {
		t.Errorf("Count empty = %d, want 0", got)
	}
	if got := Estimate("claude-opus-4-7", "读取 main.go 并解释 init 函数"); got <= 0 {
		t.Errorf("Estimate claude4.7 CJK/mixed = %d, want > 0", got)
	}
	if got := Estimate("gemini-2.5-flash", "hello@world.com https://example.com?a=1&b=2 ∑🚀"); got <= 0 {
		t.Errorf("Estimate gemini mixed = %d, want > 0", got)
	}
}

func TestCountOpenAIUsesMatchingCodec(t *testing.T) {
	text := "Hello world, testing tiktoken with vendor prefix!"
	direct := Count("gpt-4-turbo", text)
	prefixed := Count("openai/gpt-4-turbo", text)
	if direct <= 0 || direct != prefixed {
		t.Errorf("Count(gpt-4-turbo)=%d != Count(openai/gpt-4-turbo)=%d", direct, prefixed)
	}
	if got := Count("veo3", strings.Repeat("abcdef", 1000)); got <= 0 {
		t.Errorf("Count(veo3) = %d, want > 0", got)
	}
}
