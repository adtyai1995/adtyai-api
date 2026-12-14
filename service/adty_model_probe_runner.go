package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
)

func applyAdtyProbeChannelHeaders(req *http.Request, channel *model.Channel, key string) error {
	if channel != nil {
		info := &relaycommon.RelayInfo{IsChannelTest: true, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: key, HeadersOverride: channel.GetHeaderOverride()}}
		if err := relaycommon.ApplyHeaderOverride(info, nil, req); err != nil {
			return err
		}
	}
	// This host-owned marker must survive administrator authentication overrides.
	req.Header.Set(AdtyGroupProbeHeader, AdtyGroupProbeIdentity)
	return nil
}

func adtyProbeChannelHTTPClient(timeout time.Duration, channel *model.Channel) (*http.Client, func(), error) {
	client := adtyTranslationHTTPClient(timeout)
	if channel == nil || strings.TrimSpace(channel.GetSetting().Proxy) == "" {
		return client, func() {}, nil
	}
	proxyURL, _, err := common.ParseProxyURLRuntime(channel.GetSetting().Proxy)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid channel proxy configuration")
	}
	base, ok := client.Transport.(*ssrfProtectedRoundTripper)
	if !ok {
		return nil, nil, fmt.Errorf("probe protection unavailable")
	}
	// Use a separate transport per configured probe. Its idle connections are
	// closed after reading the response, so removed proxies retain no pooled
	// credentials. Target resolution/pinning and verified TLS stay mandatory.
	transport := &ssrfProtectedRoundTripper{
		resolver: base.resolver, dialContext: base.dialContext,
		getProtection: adtyAlwaysOnSSRFProtection, forceVerifiedTLS: true,
		proxy: http.ProxyURL(proxyURL), transports: make(map[string]*http.Transport),
	}
	client.Transport = transport
	return client, transport.CloseIdleConnections, nil
}

func deriveAdtyGeminiEndpoint(endpoint, upstreamModel, action string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return "", false
	}
	modelID := strings.TrimPrefix(strings.TrimSpace(upstreamModel), "models/")
	if modelID == "" {
		return "", false
	}
	basePath := strings.TrimSuffix(parsed.Path, "/")
	basePath = strings.TrimSuffix(basePath, "/chat/completions")
	basePath = strings.TrimSuffix(basePath, "/messages")
	basePath = strings.TrimSuffix(basePath, "/images/generations")
	basePath = strings.TrimSuffix(basePath, "/openai")
	basePath = strings.TrimSuffix(basePath, "/v1")
	basePath = strings.TrimSuffix(basePath, "/v1beta")
	parsed.Path = basePath + "/v1beta/models/" + url.PathEscape(modelID) + action
	parsed.RawQuery = ""
	return parsed.String(), true
}

func deriveAdtyVolcEngineImageEndpoint(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return endpoint
	}
	basePath := strings.TrimSuffix(parsed.Path, "/")
	basePath = strings.TrimSuffix(basePath, "/chat/completions")
	basePath = strings.TrimSuffix(basePath, "/messages")
	basePath = strings.TrimSuffix(basePath, "/images/generations")
	basePath = strings.TrimSuffix(basePath, "/api/v3")
	basePath = strings.TrimSuffix(basePath, "/v1")
	parsed.Path = basePath + "/api/v3/images/generations"
	parsed.RawQuery = ""
	return parsed.String()
}

func deriveAdtyOpenAIImageEndpoint(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		if strings.HasSuffix(endpoint, "/chat/completions") {
			return strings.TrimSuffix(endpoint, "/chat/completions") + "/images/generations"
		}
		return endpoint
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	switch {
	case strings.HasSuffix(path, "/images/generations"):
		// already images endpoint
	case strings.HasSuffix(path, "/chat/completions"):
		path = strings.TrimSuffix(path, "/chat/completions") + "/images/generations"
	case strings.HasSuffix(path, "/messages"):
		path = strings.TrimSuffix(path, "/messages") + "/images/generations"
	case path == "":
		path = "/v1/images/generations"
	default:
		path += "/images/generations"
	}
	parsed.Path = path
	parsed.RawQuery = ""
	return parsed.String()
}

func deriveAdtyOpenAIChatEndpoint(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || parsed.Host == "" {
		return endpoint
	}
	path := strings.TrimSuffix(parsed.Path, "/")
	switch {
	case strings.HasSuffix(path, "/chat/completions"):
		// already chat completions endpoint
	case strings.HasSuffix(path, "/images/generations"):
		path = strings.TrimSuffix(path, "/images/generations") + "/chat/completions"
	case strings.HasSuffix(path, "/messages"):
		path = strings.TrimSuffix(path, "/messages") + "/chat/completions"
	case path == "":
		path = "/v1/chat/completions"
	default:
		path += "/chat/completions"
	}
	parsed.Path = path
	parsed.RawQuery = ""
	return parsed.String()
}

func deriveAdtyModelProbeTarget(channel *model.Channel, upstreamModel, protocol, endpoint string) (probeProtocol, probeEndpoint string, payload map[string]any) {
	embedding := isAdtyEmbeddingModel(upstreamModel)

	if (channel != nil && channel.Type == constant.ChannelTypeGemini) || protocol == adtyProbeProtocolGemini {
		action := ":generateContent"
		if embedding {
			action = ":embedContent"
			payload = map[string]any{
				"content": map[string]any{
					"parts": []map[string]string{{"text": "hi"}},
				},
			}
		} else {
			payload = map[string]any{
				"contents": []map[string]any{
					{
						"role":  "user",
						"parts": []map[string]string{{"text": "hi"}},
					},
				},
				"generationConfig": map[string]any{
					"maxOutputTokens": 1,
				},
			}
		}
		if geminiURL, ok := deriveAdtyGeminiEndpoint(endpoint, upstreamModel, action); ok {
			return adtyProbeProtocolGemini, geminiURL, payload
		}
	}

	if protocol == adtyTranslationProtocolAnthropic {
		return adtyTranslationProtocolAnthropic, endpoint, map[string]any{
			"model":      upstreamModel,
			"max_tokens": 1,
			"messages":   []map[string]string{{"role": "user", "content": "hi"}},
		}
	}

	if embedding {
		embEndpoint := endpoint
		if strings.HasSuffix(embEndpoint, "/chat/completions") {
			embEndpoint = strings.TrimSuffix(embEndpoint, "/chat/completions") + "/embeddings"
		}
		return adtyTranslationProtocolOpenAI, embEndpoint, map[string]any{
			"model": upstreamModel,
			"input": "hi",
		}
	}

	return adtyTranslationProtocolOpenAI, endpoint, map[string]any{
		"model":      upstreamModel,
		"max_tokens": 1,
		"stream":     false,
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	}
}

func formatAdtyProbeHTTPMessage(statusCode int, errCode, errType string) string {
	detail := strings.TrimSpace(errCode)
	if detail == "" {
		detail = strings.TrimSpace(errType)
	}
	if detail != "" {
		detail = adtyTruncateRunes(detail, 80)
		return fmt.Sprintf("HTTP %d: %s", statusCode, detail)
	}
	return fmt.Sprintf("HTTP %d", statusCode)
}

func parseAdtyProbeErrorPayload(raw []byte) (errCode, errType, errMsg string) {
	var parsedErr struct {
		Error struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = common.Unmarshal(raw, &parsedErr)

	errCode = strings.TrimSpace(common.Interface2String(parsedErr.Error.Code))
	errType = strings.TrimSpace(parsedErr.Error.Type)
	if errType == "" {
		errType = strings.TrimSpace(parsedErr.Error.Status)
	}
	errMsg = strings.TrimSpace(parsedErr.Error.Message)
	return errCode, errType, errMsg
}

func formatAdtyImageProbeError(statusCode int, raw []byte) string {
	errCode, errType, errMsg := parseAdtyProbeErrorPayload(raw)
	if isAdtyModelMissingMessage(errCode, errType, errMsg) {
		return fmt.Sprintf("HTTP %d: model not found", statusCode)
	}
	return formatAdtyProbeHTTPMessage(statusCode, errCode, errType)
}

func dispatchAdtyModelProbeCtx(ctx context.Context, channel *model.Channel, upstreamModel, protocol, endpoint, key string, timeout time.Duration) (status int, pingMs float64, message string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = time.Duration(console_setting.DefaultModelProbeTimeoutSeconds) * time.Second
	}

	probeProtocol, probeEndpoint, payload := deriveAdtyModelProbeTarget(channel, upstreamModel, protocol, endpoint)
	body, err := common.Marshal(payload)
	if err != nil {
		return model.AdtyModelProbeStatusDown, 0, "failed to encode probe payload"
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, probeEndpoint, bytes.NewReader(body))
	if err != nil {
		return model.AdtyModelProbeStatusDown, 0, "failed to build probe request"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(AdtyGroupProbeHeader, AdtyGroupProbeIdentity)
	switch probeProtocol {
	case adtyTranslationProtocolAnthropic:
		req.Header.Set("anthropic-version", adtyTranslationAnthropicVer)
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
	case "gemini":
		if key != "" {
			req.Header.Set("x-goog-api-key", key)
		}
	default:
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	if err := applyAdtyProbeChannelHeaders(req, channel, key); err != nil {
		return model.AdtyModelProbeStatusDown, 0, "invalid channel authentication configuration"
	}
	client, closeClient, err := adtyProbeChannelHTTPClient(timeout, channel)
	if err != nil {
		return model.AdtyModelProbeStatusDown, 0, "invalid channel proxy configuration"
	}
	defer closeClient()
	start := time.Now()
	resp, err := client.Do(req)
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return model.AdtyModelProbeStatusDown, elapsedMs, "timeout"
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, classifyAdtyProbeNetworkError(err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, adtyModelProbeMaxErrorBodyBytes))
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return model.AdtyModelProbeStatusUp, elapsedMs, ""
	}

	errCode, errType, errMsg := parseAdtyProbeErrorPayload(raw)

	probeRes := AdtyGroupProbeResult{
		StatusCode: resp.StatusCode,
		ErrorCode:  errCode,
		ErrorType:  errType,
		Err:        fmt.Errorf("probe HTTP %d", resp.StatusCode),
	}
	outcome, _ := ClassifyAdtyGroupProbeOutcome(probeRes)
	switch outcome {
	case model.AdtyGroupHealthSuccess:
		return model.AdtyModelProbeStatusUp, elapsedMs, ""
	case model.AdtyGroupHealthCustomer:
		if isAdtyModelMissingMessage(errCode, errType, errMsg) {
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: model not found", resp.StatusCode)
		}
		if isAdtyNonChatModel(upstreamModel) || isAdtyMaxTokensParamMismatch(errMsg) {
			return model.AdtyModelProbeStatusUp, elapsedMs, ""
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyProbeHTTPMessage(resp.StatusCode, errCode, errType)
	default:
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyProbeHTTPMessage(resp.StatusCode, errCode, errType)
	}
}

func classifyAdtyProbeNetworkError(err error) string {
	if err == nil {
		return "network error"
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "x509") || strings.Contains(lower, "tls") || strings.Contains(lower, "certificate"):
		return "tls error"
	case strings.Contains(lower, "no such host") || strings.Contains(lower, "lookup "):
		return "dns error"
	case strings.Contains(lower, "connection refused"):
		return "connection refused"
	default:
		return "network error"
	}
}

// effectiveAdtyImageProbeTimeout keeps the console probe timeout. That setting
// is already limited to 5–60 seconds, so an image probe must not raise it.
func effectiveAdtyImageProbeTimeout(timeout time.Duration) time.Duration {
	return timeout
}

func buildAdtyOpenAIImagePayload(upstreamModel string) map[string]any {
	lower := strings.ToLower(strings.TrimSpace(upstreamModel))
	switch {
	case strings.Contains(lower, "gpt-image"):
		return map[string]any{
			"model":   upstreamModel,
			"prompt":  "a single white dot",
			"n":       1,
			"size":    "1024x1024",
			"quality": "low",
		}
	case strings.Contains(lower, "dall-e-3"):
		return map[string]any{
			"model":   upstreamModel,
			"prompt":  "a single white dot",
			"n":       1,
			"size":    "1024x1024",
			"quality": "standard",
		}
	case strings.Contains(lower, "dall-e-2"):
		return map[string]any{
			"model":  upstreamModel,
			"prompt": "a single white dot",
			"n":      1,
			"size":   "256x256",
		}
	default:
		return map[string]any{
			"model":  upstreamModel,
			"prompt": "a single white dot",
			"n":      1,
		}
	}
}

func adtyTextContainsImage(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return false
	}
	if strings.Contains(strings.ToLower(trimmed), "data:image/") {
		return true
	}
	return adtyMarkdownImageURLRegex.MatchString(trimmed)
}

func adtyImageAnyEntryHasImage(item any) bool {
	switch v := item.(type) {
	case string:
		return strings.TrimSpace(v) != ""
	case map[string]any:
		for _, field := range []string{"url", "b64_json", "b64", "data"} {
			if s, ok := v[field].(string); ok && strings.TrimSpace(s) != "" {
				return true
			}
		}
		if rawImgURL, exists := v["image_url"]; exists && rawImgURL != nil {
			switch iv := rawImgURL.(type) {
			case string:
				if strings.TrimSpace(iv) != "" {
					return true
				}
			case map[string]any:
				if s, ok := iv["url"].(string); ok && strings.TrimSpace(s) != "" {
					return true
				}
			}
		}
		for _, inlineKey := range []string{"inlineData", "inline_data"} {
			if m, ok := v[inlineKey].(map[string]any); ok {
				if s, ok := m["data"].(string); ok && strings.TrimSpace(s) != "" {
					return true
				}
			}
		}
		for _, fileKey := range []string{"fileData", "file_data"} {
			if m, ok := v[fileKey].(map[string]any); ok {
				if s, ok := m["fileUri"].(string); ok && strings.TrimSpace(s) != "" {
					return true
				}
				if s, ok := m["file_uri"].(string); ok && strings.TrimSpace(s) != "" {
					return true
				}
			}
		}
	}
	return false
}

func verifyAdtyOpenAIImagePayload(raw []byte) bool {
	var decoded struct {
		Data   common.RawMessage `json:"data"`
		Images common.RawMessage `json:"images"`
		Output common.RawMessage `json:"output"`
	}
	if err := common.Unmarshal(raw, &decoded); err != nil {
		return false
	}
	if dataRaw := bytes.TrimSpace(decoded.Data); len(dataRaw) > 0 {
		switch dataRaw[0] {
		case '[':
			var items []any
			if err := common.Unmarshal(dataRaw, &items); err == nil {
				for _, item := range items {
					if adtyImageAnyEntryHasImage(item) {
						return true
					}
				}
			}
		case '{':
			var item map[string]any
			if err := common.Unmarshal(dataRaw, &item); err == nil && adtyImageAnyEntryHasImage(item) {
				return true
			}
		}
	}
	if outputRaw := bytes.TrimSpace(decoded.Output); len(outputRaw) > 0 && outputRaw[0] == '{' {
		var output struct {
			Results []struct {
				URL     string `json:"url"`
				B64JSON string `json:"b64_json"`
			} `json:"results"`
		}
		if err := common.Unmarshal(outputRaw, &output); err == nil {
			for _, item := range output.Results {
				if strings.TrimSpace(item.URL) != "" || strings.TrimSpace(item.B64JSON) != "" {
					return true
				}
			}
		}
	}
	if imagesRaw := bytes.TrimSpace(decoded.Images); len(imagesRaw) > 0 && imagesRaw[0] == '[' {
		var images []any
		if err := common.Unmarshal(imagesRaw, &images); err == nil {
			for _, item := range images {
				if adtyImageAnyEntryHasImage(item) {
					return true
				}
			}
		}
	}
	return false
}

// verifyAdtyImageResponsePayload strictly checks that an HTTP 2xx image probe response
// actually contains generated image data rather than an empty/text-only payload.
func verifyAdtyImageResponsePayload(kind string, raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	switch kind {
	case "gemini-imagen":
		var decoded struct {
			Predictions []struct {
				BytesBase64Encoded string `json:"bytesBase64Encoded"`
				RaiFilteredReason  string `json:"raiFilteredReason"`
			} `json:"predictions"`
		}
		if err := common.Unmarshal(raw, &decoded); err != nil {
			return false
		}
		for _, p := range decoded.Predictions {
			if strings.TrimSpace(p.BytesBase64Encoded) != "" && strings.TrimSpace(p.RaiFilteredReason) == "" {
				return true
			}
		}
		return false

	case "gemini-native":
		var decoded struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						InlineData *struct {
							Data string `json:"data"`
						} `json:"inlineData"`
						InlineDataSnake *struct {
							Data string `json:"data"`
						} `json:"inline_data"`
						FileData *struct {
							FileUri string `json:"fileUri"`
						} `json:"fileData"`
						FileDataSnake *struct {
							FileUri string `json:"file_uri"`
						} `json:"file_data"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := common.Unmarshal(raw, &decoded); err != nil {
			return false
		}
		for _, cand := range decoded.Candidates {
			for _, part := range cand.Content.Parts {
				if part.InlineData != nil && strings.TrimSpace(part.InlineData.Data) != "" {
					return true
				}
				if part.InlineDataSnake != nil && strings.TrimSpace(part.InlineDataSnake.Data) != "" {
					return true
				}
				if part.FileData != nil && strings.TrimSpace(part.FileData.FileUri) != "" {
					return true
				}
				if part.FileDataSnake != nil && strings.TrimSpace(part.FileDataSnake.FileUri) != "" {
					return true
				}
			}
		}
		return false

	case "chat":
		if verifyAdtyOpenAIImagePayload(raw) {
			return true
		}
		var decoded struct {
			Choices []struct {
				Message struct {
					Content any    `json:"content"`
					Images  []any  `json:"images"`
					URL     string `json:"url"`
					B64JSON string `json:"b64_json"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := common.Unmarshal(raw, &decoded); err != nil {
			return false
		}
		for _, ch := range decoded.Choices {
			if strings.TrimSpace(ch.Message.URL) != "" || strings.TrimSpace(ch.Message.B64JSON) != "" {
				return true
			}
			for _, img := range ch.Message.Images {
				if adtyImageAnyEntryHasImage(img) {
					return true
				}
			}
			switch content := ch.Message.Content.(type) {
			case string:
				if adtyTextContainsImage(content) {
					return true
				}
			case []any:
				for _, part := range content {
					if adtyImageAnyEntryHasImage(part) {
						return true
					}
					if m, ok := part.(map[string]any); ok {
						if txt, ok := m["text"].(string); ok && adtyTextContainsImage(txt) {
							return true
						}
					}
				}
			}
		}
		return false

	default:
		return verifyAdtyOpenAIImagePayload(raw)
	}
}

func doAdtyImageProbeHTTP(reqCtx context.Context, channel *model.Channel, authKind, targetURL, key string, payload map[string]any, clientTimeout time.Duration) (statusCode int, raw []byte, elapsedMs float64, errMsg string) {
	body, err := common.Marshal(payload)
	if err != nil {
		return 0, nil, 0, "failed to encode probe payload"
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, 0, "failed to build probe request"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(AdtyGroupProbeHeader, AdtyGroupProbeIdentity)
	if authKind == "gemini" {
		if key != "" {
			req.Header.Set("x-goog-api-key", key)
		}
	} else if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	if err := applyAdtyProbeChannelHeaders(req, channel, key); err != nil {
		return 0, nil, 0, "invalid channel authentication configuration"
	}
	client, closeClient, err := adtyProbeChannelHTTPClient(clientTimeout, channel)
	if err != nil {
		return 0, nil, 0, "invalid channel proxy configuration"
	}
	defer closeClient()
	start := time.Now()
	resp, err := client.Do(req)
	elapsedMs = float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return 0, nil, elapsedMs, "timeout"
		}
		return 0, nil, elapsedMs, classifyAdtyProbeNetworkError(err)
	}
	defer resp.Body.Close()

	raw, _ = io.ReadAll(io.LimitReader(resp.Body, adtyImageProbeMaxBodyBytes))
	return resp.StatusCode, raw, elapsedMs, ""
}

func dispatchAdtyImageProbeCtx(ctx context.Context, channel *model.Channel, upstreamModel, protocol, endpoint, key string, timeout time.Duration) (status int, pingMs float64, message string) {
	if ctx == nil {
		ctx = context.Background()
	}
	imgTimeout := effectiveAdtyImageProbeTimeout(timeout)
	reqCtx, cancel := context.WithTimeout(ctx, imgTimeout)
	defer cancel()

	lowerModel := strings.ToLower(strings.TrimSpace(upstreamModel))
	isGemini := (channel != nil && channel.Type == constant.ChannelTypeGemini) || protocol == adtyProbeProtocolGemini

	// 1. Gemini Imagen (:predict)
	if isGemini && strings.Contains(lowerModel, "imagen") {
		targetURL, ok := deriveAdtyGeminiEndpoint(endpoint, upstreamModel, ":predict")
		if !ok {
			return model.AdtyModelProbeStatusDown, 0, "invalid gemini endpoint"
		}
		payload := map[string]any{
			"instances": []map[string]any{
				{"prompt": "a white dot"},
			},
			"parameters": map[string]any{
				"sampleCount": 1,
			},
		}
		statusCode, raw, elapsedMs, errMsg := doAdtyImageProbeHTTP(reqCtx, channel, adtyProbeProtocolGemini, targetURL, key, payload, imgTimeout)
		if errMsg != "" {
			return model.AdtyModelProbeStatusDown, elapsedMs, errMsg
		}
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			if verifyAdtyImageResponsePayload("gemini-imagen", raw) {
				return model.AdtyModelProbeStatusUp, elapsedMs, ""
			}
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no image returned", statusCode)
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyImageProbeError(statusCode, raw)
	}

	// 2. Gemini Native Image (:generateContent with IMAGE modality)
	if isGemini {
		targetURL, ok := deriveAdtyGeminiEndpoint(endpoint, upstreamModel, ":generateContent")
		if !ok {
			return model.AdtyModelProbeStatusDown, 0, "invalid gemini endpoint"
		}
		payload := map[string]any{
			"contents": []map[string]any{
				{
					"role":  "user",
					"parts": []map[string]string{{"text": "Generate a tiny plain white square image."}},
				},
			},
			"generationConfig": map[string]any{
				"responseModalities": []string{"IMAGE", "TEXT"},
			},
		}
		statusCode, raw, elapsedMs, errMsg := doAdtyImageProbeHTTP(reqCtx, channel, adtyProbeProtocolGemini, targetURL, key, payload, imgTimeout)
		if errMsg != "" {
			return model.AdtyModelProbeStatusDown, elapsedMs, errMsg
		}
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			if verifyAdtyImageResponsePayload("gemini-native", raw) {
				return model.AdtyModelProbeStatusUp, elapsedMs, ""
			}
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no image returned", statusCode)
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyImageProbeError(statusCode, raw)
	}

	// 3. Volcengine / Ark (/api/v3/images/generations)
	if channel != nil && channel.Type == constant.ChannelTypeVolcEngine {
		targetURL := deriveAdtyVolcEngineImageEndpoint(endpoint)
		payload := map[string]any{
			"model":  upstreamModel,
			"prompt": "a single white dot",
			"n":      1,
		}
		statusCode, raw, elapsedMs, errMsg := doAdtyImageProbeHTTP(reqCtx, channel, "openai", targetURL, key, payload, imgTimeout)
		if errMsg != "" {
			return model.AdtyModelProbeStatusDown, elapsedMs, errMsg
		}
		if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
			if verifyAdtyImageResponsePayload("openai", raw) {
				return model.AdtyModelProbeStatusUp, elapsedMs, ""
			}
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no image returned", statusCode)
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyImageProbeError(statusCode, raw)
	}

	// 4. OpenAI-compatible Image API (+ chat-completions fallback for chat-style image models)
	imagesURL := deriveAdtyOpenAIImageEndpoint(endpoint)
	payload := buildAdtyOpenAIImagePayload(upstreamModel)
	statusCode, raw, elapsedMs, errMsg := doAdtyImageProbeHTTP(reqCtx, channel, "openai", imagesURL, key, payload, imgTimeout)
	if errMsg != "" {
		return model.AdtyModelProbeStatusDown, elapsedMs, errMsg
	}

	chatStyle := isAdtyChatStyleImageModel(upstreamModel)
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		if verifyAdtyImageResponsePayload("openai", raw) {
			return model.AdtyModelProbeStatusUp, elapsedMs, ""
		}
		if !chatStyle {
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no image returned", statusCode)
		}
	} else if !chatStyle || (statusCode != http.StatusBadRequest && statusCode != http.StatusNotFound && statusCode != http.StatusMethodNotAllowed && statusCode != http.StatusUnprocessableEntity) {
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyImageProbeError(statusCode, raw)
	}

	// Chat-style image model fallback via /chat/completions
	chatURL := deriveAdtyOpenAIChatEndpoint(endpoint)
	chatPayload := map[string]any{
		"model":    upstreamModel,
		"stream":   false,
		"messages": []map[string]string{{"role": "user", "content": "Generate a tiny white square image."}},
	}
	fbStatusCode, fbRaw, fbElapsedMs, fbErrMsg := doAdtyImageProbeHTTP(reqCtx, channel, "openai", chatURL, key, chatPayload, imgTimeout)
	if fbErrMsg != "" {
		return model.AdtyModelProbeStatusDown, fbElapsedMs, fbErrMsg
	}
	if fbStatusCode >= http.StatusOK && fbStatusCode < http.StatusMultipleChoices {
		if verifyAdtyImageResponsePayload("chat", fbRaw) {
			return model.AdtyModelProbeStatusUp, fbElapsedMs, ""
		}
		return model.AdtyModelProbeStatusDown, fbElapsedMs, fmt.Sprintf("HTTP %d: no image returned", fbStatusCode)
	}
	return model.AdtyModelProbeStatusDown, fbElapsedMs, formatAdtyImageProbeError(fbStatusCode, fbRaw)
}
