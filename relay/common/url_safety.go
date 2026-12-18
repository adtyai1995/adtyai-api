package common

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
)

// ValidateClientModelName rejects path-traversal, query/fragment injection,
// percent-encoding, whitespace, and control characters in client-supplied model
// names while preserving legitimate vendor/namespace prefixes (for example
// "meta-llama/llama-3.3-70b-instruct" or "claude-3-5-sonnet@20240620").
func ValidateClientModelName(model string) error {
	if model == "" {
		return errors.New("model name is empty")
	}
	if strings.HasPrefix(model, "/") || strings.HasSuffix(model, "/") {
		return errors.New("invalid model name")
	}
	if strings.Contains(model, "..") {
		return errors.New("invalid model name")
	}
	for _, r := range model {
		if r <= 0x20 || r == 0x7f {
			return errors.New("invalid model name")
		}
		switch r {
		case '\\', '?', '#', '&', '%':
			return errors.New("invalid model name")
		}
	}
	for _, seg := range strings.Split(model, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("invalid model name")
		}
	}
	return nil
}

// ValidateURLPathModelSegment enforces that model can safely occupy a single
// upstream URL path segment (such as Azure deployments, Gemini /models/{model},
// Vertex /publishers/.../models/{model}, or AdvancedCustom {model} path templates)
// without injecting path separators, traversal segments, query/fragment delimiters,
// or Gemini RPC action separators.
func ValidateURLPathModelSegment(model string) error {
	if model == "" || model == "." || model == ".." || strings.Contains(model, "..") {
		return errors.New("invalid upstream model name")
	}
	for _, r := range model {
		if r <= 0x20 || r == 0x7f {
			return errors.New("invalid upstream model name")
		}
		switch r {
		case '/', '\\', '?', '#', '&', '%', ':':
			return errors.New("invalid upstream model name")
		}
	}
	return nil
}

// IsAllowedGeminiRelayAction reports whether action is a supported Gemini
// native relay RPC method on /v1/models/* and /v1beta/models/*.
func IsAllowedGeminiRelayAction(action string) bool {
	switch action {
	case "generateContent", "streamGenerateContent", "embedContent", "batchEmbedContents", "predict":
		return true
	default:
		return false
	}
}

// ParseGeminiModelPath validates a /v1/models/* or /v1beta/models/* path and
// extracts its model name and (when requireAction is true) allowlisted RPC action.
func ParseGeminiModelPath(path, rawPath string, requireAction bool) (modelName string, action string, err error) {
	const modelsPrefix = "/models/"
	if rawPath != "" {
		if rawIdx := strings.Index(rawPath, modelsPrefix); rawIdx >= 0 {
			rawRest := strings.ToLower(rawPath[rawIdx+len(modelsPrefix):])
			if strings.Contains(rawRest, "%2f") || strings.Contains(rawRest, "%5c") || strings.Contains(rawRest, "%2e") ||
				strings.Contains(rawRest, "%3f") || strings.Contains(rawRest, "%23") || strings.Contains(rawRest, "%26") {
				return "", "", errors.New("invalid gemini request path")
			}
		}
	}
	idx := strings.Index(path, modelsPrefix)
	if idx < 0 {
		return "", "", errors.New("invalid gemini request path")
	}
	rest := path[idx+len(modelsPrefix):]
	if rest == "" || strings.Contains(rest, "..") {
		return "", "", errors.New("invalid gemini request path")
	}
	for _, r := range rest {
		if r <= 0x20 || r == 0x7f {
			return "", "", errors.New("invalid gemini request path")
		}
		switch r {
		case '/', '\\', '?', '#', '&', '%':
			return "", "", errors.New("invalid gemini request path")
		}
	}
	lastColon := strings.LastIndexByte(rest, ':')
	if lastColon < 0 {
		if requireAction {
			return "", "", errors.New("missing gemini action in request path")
		}
		if err := ValidateURLPathModelSegment(rest); err != nil {
			return "", "", errors.New("invalid gemini model name")
		}
		return rest, "", nil
	}
	modelName = rest[:lastColon]
	action = rest[lastColon+1:]
	if modelName == "" || action == "" {
		return "", "", errors.New("invalid gemini request path")
	}
	if requireAction && !IsAllowedGeminiRelayAction(action) {
		return "", "", fmt.Errorf("unsupported gemini action: %s", action)
	}
	// Allow trailing @key:value model modifiers (e.g. gemini-2.5-pro@thinking:1024),
	// while rejecting arbitrary colons inside the base model name.
	baseModel := kitreasoning.ParseModelModifiers(modelName).Base
	if err := ValidateURLPathModelSegment(baseModel); err != nil {
		return "", "", errors.New("invalid gemini model name")
	}
	return modelName, action, nil
}

// ApplyURLModelPlaceholder validates model and substitutes placeholder in a URL
// or relative path template, applying strict single-segment path validation when
// the placeholder appears in the path component and query escaping in the query.
func ApplyURLModelPlaceholder(template, placeholder, model string) (string, error) {
	if !strings.Contains(template, placeholder) {
		return template, nil
	}
	pathAndQuery, fragment, hasFragment := strings.Cut(template, "#")
	if hasFragment && strings.Contains(fragment, placeholder) {
		return "", errors.New("model placeholder is not allowed in URL fragment")
	}
	pathPart, queryPart, hasQuery := strings.Cut(pathAndQuery, "?")
	if strings.Contains(pathPart, placeholder) {
		if err := ValidateURLPathModelSegment(model); err != nil {
			return "", err
		}
		pathPart = strings.ReplaceAll(pathPart, placeholder, url.PathEscape(model))
	}
	if hasQuery && strings.Contains(queryPart, placeholder) {
		if err := ValidateClientModelName(model); err != nil {
			return "", err
		}
		queryPart = strings.ReplaceAll(queryPart, placeholder, url.QueryEscape(model))
	}
	out := pathPart
	if hasQuery {
		out += "?" + queryPart
	}
	if hasFragment {
		out += "#" + fragment
	}
	return out, nil
}
