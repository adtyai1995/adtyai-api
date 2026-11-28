package tokenkit

import "testing"

func TestImageTokensExtremeStripImages(t *testing.T) {
	// S06-P1-01: Extreme strip images under patch-budget models must not zero shrink
	// and collapse to 1 patch (e.g., 2 tokens).
	models := []string{"gpt-5-mini", "gpt-5-nano", "gpt-4.1-mini", "gpt-4.1-nano", "o4-mini", "gpt-5.4", "gpt-6-astra"}
	strips := []Image{
		{Width: 65535, Height: 30, Detail: "high"},
		{Width: 65535, Height: 1, Detail: "high"},
		{Width: 30, Height: 65535, Detail: "high"},
		{Width: 1, Height: 65535, Detail: "high"},
	}
	for _, model := range models {
		for _, img := range strips {
			got := ImageTokens(model, img)
			if got < 50 {
				t.Errorf("ImageTokens(%q, %dx%d) = %d, expected non-collapsed patch count (>= 50)", model, img.Width, img.Height, got)
			}
		}
	}

	// Specifically check non-maxSide patch-budget model (o4-mini, budget=1536):
	// 65535x30 needs ~1831 patches * 1.72 -> > 3000 tokens (never 2).
	if got := ImageTokens("o4-mini", Image{Width: 65535, Height: 30}); got < 1500 {
		t.Errorf("ImageTokens(o4-mini, 65535x30) = %d, want >= 1500", got)
	}
	if got := ImageTokens("o4-mini", Image{Width: 65535, Height: 1}); got < 1500 {
		t.Errorf("ImageTokens(o4-mini, 65535x1) = %d, want >= 1500", got)
	}
}

func TestImageTokensProvidersAndTiers(t *testing.T) {
	shot := Image{Width: 1920, Height: 1080}

	// Claude standard vs 4.7 high-res
	if got := ImageTokens("claude-haiku-4-5", shot); got != 1564 {
		t.Errorf("claude-haiku-4-5 1920x1080 = %d, want 1564", got)
	}
	if got := ImageTokens("claude-opus-4-7", shot); got != 2694 {
		t.Errorf("claude-opus-4-7 1920x1080 = %d, want 2694", got)
	}

	// Gemini 3 media resolution tiers
	geminiCases := []struct {
		detail string
		want   int
	}{
		{"", 1120},
		{"MEDIA_RESOLUTION_LOW", 280},
		{"MEDIA_RESOLUTION_MEDIUM", 560},
		{"MEDIA_RESOLUTION_HIGH", 1120},
		{"MEDIA_RESOLUTION_ULTRA_HIGH", 2240},
	}
	for _, tc := range geminiCases {
		if got := ImageTokens("gemini-3.0-flash", Image{Width: 1920, Height: 1080, Detail: tc.detail}); got != tc.want {
			t.Errorf("gemini-3.0-flash detail=%q = %d, want %d", tc.detail, got, tc.want)
		}
	}
	if ImageNeedsSize("gemini-3.0-flash", "") {
		t.Errorf("ImageNeedsSize(gemini-3.0-flash) = true, want false")
	}

	// Gemini 2.x tile rules
	if got := ImageTokens("gemini-2.5-flash", Image{Width: 384, Height: 384}); got != 258 {
		t.Errorf("gemini-2.5-flash 384x384 = %d, want 258", got)
	}
	if got := ImageTokens("gemini-2.5-flash", shot); got <= 258 {
		t.Errorf("gemini-2.5-flash 1920x1080 = %d, want > 258", got)
	}
	if !ImageNeedsSize("gemini-2.5-flash", "") {
		t.Errorf("ImageNeedsSize(gemini-2.5-flash) = false, want true")
	}

	// OpenAI word boundaries: veo3/doubao1 must NOT use OpenAI rules
	for _, nonOpenAI := range []string{"veo3", "doubao1", "audio3"} {
		if got := ImageTokens(nonOpenAI, shot); got != unknownFamilyImageTokens {
			t.Errorf("ImageTokens(%q) = %d, want unknownFamilyImageTokens (%d)", nonOpenAI, got, unknownFamilyImageTokens)
		}
	}

	// OpenAI o1/o3 tile low detail & gpt-5.6 low detail
	if got := ImageTokens("openai/o3", Image{Width: 1920, Height: 1080, Detail: "low"}); got != 75 {
		t.Errorf("openai/o3 low = %d, want 75", got)
	}
	if got := ImageTokens("gpt-5.6-sol", Image{Width: 1920, Height: 1080, Detail: "low"}); got != 173 {
		t.Errorf("gpt-5.6-sol low 1920x1080 = %d, want 173", got)
	}
	if ImageNeedsSize("gpt-4o", "low") {
		t.Errorf("ImageNeedsSize(gpt-4o, low) = true, want false")
	}
	if !ImageNeedsSize("gpt-4o", "high") {
		t.Errorf("ImageNeedsSize(gpt-4o, high) = false, want true")
	}
}
