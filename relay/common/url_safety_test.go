package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R19_01_ValidateClientModelName(t *testing.T) {
	valid := []string{
		"gpt-4o",
		"gpt-4o-mini",
		"meta-llama/llama-3.3-70b-instruct",
		"accounts/fireworks/models/llama-v3p1-70b-instruct",
		"claude-3-5-sonnet@20240620",
		"gemini-2.5-pro@thinking:1024",
		"deepseek/deepseek-r1:free",
	}
	for _, m := range valid {
		assert.NoError(t, ValidateClientModelName(m), "model=%q should be allowed", m)
	}

	invalid := []string{
		"",
		"/gpt-4o",
		"gpt-4o/",
		"foo//bar",
		"gpt-4o/../gpt-5",
		"text-embedding-3-small@x:1/../text-embedding-3-large",
		"gemini-2.5-flash?alt=sse",
		"gemini-2.5-flash#frag",
		"gemini-2.5-flash&foo=1",
		"gemini-2.5-flash%2f..%2fpro",
		"gpt-4o\\..\\gpt-5",
		"gpt-4o mini",
		"gpt-4o\nX-Injected: 1",
		"foo/./bar",
	}
	for _, m := range invalid {
		assert.Error(t, ValidateClientModelName(m), "model=%q must be rejected", m)
	}
}

func TestModeF_R19_01_ValidateURLPathModelSegment(t *testing.T) {
	valid := []string{
		"gemini-2.5-pro",
		"claude-3-5-sonnet@20240620",
		"gpt-4.1-mini",
		"text-embedding-3-small",
	}
	for _, m := range valid {
		assert.NoError(t, ValidateURLPathModelSegment(m), "segment=%q should be valid", m)
	}

	invalid := []string{
		"",
		".",
		"..",
		"a..b",
		"meta-llama/llama-3.3-70b",
		"gemini-2.5-flash:evilAction",
		"gemini-2.5-flash?alt=sse",
		"gemini-2.5-flash#frag",
		"gemini-2.5-flash%2fpro",
		"gemini-2.5-flash\\pro",
		"gemini 2.5",
	}
	for _, m := range invalid {
		assert.Error(t, ValidateURLPathModelSegment(m), "segment=%q must be rejected", m)
	}
}

func TestModeF_R19_02_ParseGeminiModelPath(t *testing.T) {
	model, action, err := ParseGeminiModelPath("/v1beta/models/gemini-2.5-pro:generateContent", "", true)
	require.NoError(t, err)
	assert.Equal(t, "gemini-2.5-pro", model)
	assert.Equal(t, "generateContent", action)

	model, action, err = ParseGeminiModelPath("/v1/models/gemini-2.5-pro@thinking:1024:streamGenerateContent", "", true)
	require.NoError(t, err)
	assert.Equal(t, "gemini-2.5-pro@thinking:1024", model)
	assert.Equal(t, "streamGenerateContent", action)

	model, action, err = ParseGeminiModelPath("/v1beta/models/imagen-3.0-generate-002:predict", "", true)
	require.NoError(t, err)
	assert.Equal(t, "imagen-3.0-generate-002", model)
	assert.Equal(t, "predict", action)

	badPaths := []struct {
		path    string
		rawPath string
	}{
		{"/v1beta/models/gemini-2.5-flash-lite:x/../gemini-2.5-pro:generateContent", ""},
		{"/v1/models/gemini-2.5-flash-lite:x/../gemini-2.5-pro:generateContent", ""},
		{"/v1beta/models/gemini-2.5-pro:countTokens", ""},
		{"/v1beta/models/gemini-2.5-pro:arbitraryAction", ""},
		{"/v1beta/models/gemini-2.5-pro:foo:generateContent", ""},
		{"/v1beta/models/gemini-2.5-pro", ""},
		{"/v1beta/models/gemini-2.5-pro:generateContent", "/v1beta/models/gemini-2.5-flash%2F..%2Fgemini-2.5-pro:generateContent"},
		{"/v1beta/models/gemini-2.5-pro:generateContent", "/v1beta/models/gemini-2.5-pro%2e%2e:generateContent"},
	}
	for _, tc := range badPaths {
		_, _, err := ParseGeminiModelPath(tc.path, tc.rawPath, true)
		assert.Error(t, err, "path=%q rawPath=%q must be rejected", tc.path, tc.rawPath)
	}
}

func TestModeF_R19_01_ApplyURLModelPlaceholder(t *testing.T) {
	got, err := ApplyURLModelPlaceholder("/v1/models/{model}:generateContent", "{model}", "gemini-2.5-pro")
	require.NoError(t, err)
	assert.Equal(t, "/v1/models/gemini-2.5-pro:generateContent", got)

	_, err = ApplyURLModelPlaceholder("/v1/models/{model}:generateContent", "{model}", "cheap/../expensive")
	assert.Error(t, err)

	got, err = ApplyURLModelPlaceholder("/v1/proxy?model={model}", "{model}", "meta-llama/llama-3.3-70b")
	require.NoError(t, err)
	assert.Equal(t, "/v1/proxy?model=meta-llama%2Fllama-3.3-70b", got)

	_, err = ApplyURLModelPlaceholder("/v1/proxy?model={model}", "{model}", "cheap&admin=1")
	assert.Error(t, err)
}
