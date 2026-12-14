package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"golang.org/x/net/http/httpguts"
)

func applyAdtyProbeChannelHeaders(req *http.Request, channel *model.Channel, key string) error {
	if channel != nil {
		var overrides map[string]any
		if channel.HeaderOverride != nil && *channel.HeaderOverride != "" {
			if err := common.UnmarshalJsonStr(*channel.HeaderOverride, &overrides); err != nil {
				return err
			}
		}
		if channel.Type == constant.ChannelTypeOpenAI && channel.OpenAIOrganization != nil && *channel.OpenAIOrganization != "" {
			req.Header.Set("OpenAI-Organization", *channel.OpenAIOrganization)
		}
		info := &relaycommon.RelayInfo{IsChannelTest: true, ChannelMeta: &relaycommon.ChannelMeta{ApiKey: key, HeadersOverride: overrides}}
		if err := relaycommon.ApplyHeaderOverride(info, nil, req); err != nil {
			return err
		}
	}
	// This host-owned marker must survive administrator authentication overrides.
	req.Header.Set(AdtyGroupProbeHeader, AdtyGroupProbeIdentity)
	for name, values := range req.Header {
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(values[0]) {
			return model.ErrMonitorConflict
		}
	}
	return nil
}

// Each inference gets a single-use transport. Do not mutate the translation
// client's connection pool or let its 30s response-header timeout cut short
// a longer probe. DNS pinning and verified TLS remain mandatory.
func adtyProbeChannelHTTPClient(timeout time.Duration, channel *model.Channel, req *http.Request) (*http.Client, func(), error) {
	client := adtyTranslationHTTPClient(timeout)
	var settings struct {
		Proxy string `json:"proxy"`
	}
	if channel.Setting != nil && *channel.Setting != "" {
		if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
			return nil, nil, err
		}
	}
	base, ok := client.Transport.(*ssrfProtectedRoundTripper)
	if !ok {
		if strings.TrimSpace(settings.Proxy) != "" {
			return nil, nil, fmt.Errorf("probe protection unavailable")
		}
		return client, func() {}, nil
	}
	var proxy *url.URL
	var err error
	if strings.TrimSpace(settings.Proxy) != "" {
		proxy, _, err = common.ParseProxyURLRuntime(settings.Proxy)
	} else if base.proxy != nil {
		proxy, err = base.proxy(req)
	} else {
		proxy, err = http.ProxyFromEnvironment(req)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("invalid channel proxy configuration")
	}
	rt := &ssrfProtectedRoundTripper{resolver: base.resolver, dialContext: base.dialContext, getProtection: adtyAlwaysOnSSRFProtection, forceVerifiedTLS: true, proxy: http.ProxyURL(proxy)}
	client.Transport = rt
	tr := rt.transportFor(proxy)
	if proxy != nil && req.URL.Scheme == "https" && net.ParseIP(req.URL.Hostname()) == nil {
		switch proxy.Scheme {
		case "http", "https":
			tr = rt.pinnedHTTPSTransportFor(proxy)
		case "socks5", "socks5h":
			// The shared SOCKS path creates a new transport after pinning. Pin on
			// this request's transport instead so its configured deadline survives.
			tr.TLSClientConfig.ServerName = req.URL.Hostname()
			client.Transport = probeSOCKSTransport{rt, tr}
		}
	}
	tr.DisableKeepAlives = true
	tr.ResponseHeaderTimeout = 0 // The client deadline covers headers and body.
	return client, rt.CloseIdleConnections, nil
}

type probeSOCKSTransport struct {
	protected *ssrfProtectedRoundTripper
	transport *http.Transport
}

func (t probeSOCKSTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	protection, _, err := adtyAlwaysOnSSRFProtection()
	if err != nil {
		return nil, err
	}
	if err := protection.ValidateURLSyntax(req.URL.String()); err != nil {
		return nil, err
	}
	port := req.URL.Port()
	if port == "" {
		port = "443"
	}
	addr, err := t.protected.resolvePinnedTarget(req.Context(), protection, req.URL.Hostname(), port)
	if err != nil {
		return nil, err
	}
	pinned := req.Clone(req.Context())
	pinned.Host = req.URL.Host
	pinned.URL.Host = addr
	return t.transport.RoundTrip(pinned)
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
	version := model_setting.GetGeminiVersionSetting(upstreamModel)
	parsed.Path = basePath + "/" + version + "/models/" + modelID + action
	parsed.RawPath = basePath + "/" + version + "/models/" + url.PathEscape(modelID) + action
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

	if channel != nil && channel.Type == constant.ChannelTypeVolcEngine && strings.HasPrefix(upstreamModel, "bot") && strings.HasSuffix(endpoint, "/api/v3/chat/completions") {
		endpoint = strings.TrimSuffix(endpoint, "/chat/completions") + "/bots/chat/completions"
	}
	limitField := "max_tokens"
	if dto.GetOpenAIChatCapabilities(upstreamModel, "").UseMaxCompletionTokens {
		limitField = "max_completion_tokens"
	}
	return adtyTranslationProtocolOpenAI, endpoint, map[string]any{
		"model": upstreamModel, limitField: 1, "stream": false,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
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

func formatAdtyProbeError(statusCode int, raw []byte) string {
	errCode, errType, errMsg := parseAdtyProbeErrorPayload(raw)
	if isAdtyModelMissingMessage(errCode, errType, errMsg) {
		return fmt.Sprintf("HTTP %d: model not found", statusCode)
	}
	return formatAdtyProbeHTTPMessage(statusCode, errCode, errType)
}

const probeSkipped = -1

type preparedAdtyProbe struct {
	target    probeTarget
	channel   *model.Channel
	request   *http.Request
	client    *http.Client
	close     func()
	protocol  string
	imageKind string
	embedding bool
	limit     int64
}

// Build the exact request, including channel overrides and transport, before
// authorizing any member of a manual batch. The timeout starts at dispatch.
func prepareAdtyModelProbe(target probeTarget, channel *model.Channel, upstreamModel, protocol, endpoint, key string, timeout time.Duration) (*preparedAdtyProbe, error) {
	if timeout <= 0 {
		timeout = time.Duration(console_setting.DefaultModelProbeTimeoutSeconds) * time.Second
	}

	var probeProtocol, probeEndpoint, imageKind string
	var payload map[string]any
	limit := int64(adtyModelProbeMaxBodyBytes)
	if target.isImage {
		timeout = effectiveAdtyImageProbeTimeout(timeout)
		limit = adtyImageProbeMaxBodyBytes
		probeProtocol, probeEndpoint, imageKind, payload = deriveImageProbeTarget(channel, upstreamModel, protocol, endpoint)
		if probeEndpoint == "" {
			return nil, model.ErrMonitorConflict
		}
	} else {
		probeProtocol, probeEndpoint, payload = deriveAdtyModelProbeTarget(channel, upstreamModel, protocol, endpoint)
	}
	if channel.Type == constant.ChannelTypeCustom {
		// The template already specifies the full route for every media type.
		probeEndpoint = endpoint
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return nil, model.ErrMonitorConflict
	}

	req, err := http.NewRequest(http.MethodPost, probeEndpoint, bytes.NewReader(body))
	if err != nil {
		return nil, model.ErrMonitorConflict
	}
	// A static channel idempotency header must never turn a paid POST into
	// a replayable request on a stale HTTP/1 connection or HTTP/2 stream.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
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
		return nil, model.ErrMonitorConflict
	}
	client, closeClient, err := adtyProbeChannelHTTPClient(timeout, channel, req)
	if err != nil {
		return nil, model.ErrMonitorConflict
	}
	return &preparedAdtyProbe{
		target: target, channel: channel, request: req, client: client, close: closeClient,
		protocol: probeProtocol, imageKind: imageKind, embedding: isAdtyEmbeddingModel(upstreamModel), limit: limit,
	}, nil
}

// A skipped request never reached the HTTP client. Any other outcome may
// have incurred upstream cost, even if publication later fails.
func (p *preparedAdtyProbe) dispatch(ctx context.Context) (status int, pingMs float64, message string, failure error) {
	defer p.close()
	reqCtx, cancel := context.WithTimeout(ctx, p.client.Timeout)
	defer cancel()
	reserved, err := p.target.reserve(reqCtx, p.channel)
	if err != nil || !reserved {
		return probeSkipped, 0, "", err
	}
	if err := reqCtx.Err(); err != nil {
		return probeSkipped, 0, "", err
	}
	start := time.Now()
	resp, err := p.client.Do(p.request.WithContext(reqCtx))
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(reqCtx.Err(), context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return model.AdtyModelProbeStatusDown, elapsedMs, "timeout", nil
		}
		return model.AdtyModelProbeStatusDown, elapsedMs, classifyAdtyProbeNetworkError(err), nil
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, p.limit+1))
	elapsedMs = float64(time.Since(start)) / float64(time.Millisecond)
	if err != nil || int64(len(raw)) > p.limit {
		return model.AdtyModelProbeStatusDown, elapsedMs, "invalid probe response", nil
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return model.AdtyModelProbeStatusDown, elapsedMs, formatAdtyProbeError(resp.StatusCode, raw), nil
	}
	if p.target.isImage {
		if !verifyAdtyImageResponsePayload(p.imageKind, raw) {
			return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no image returned", resp.StatusCode), nil
		}
	} else if !validModelProbeResult(p.protocol, p.embedding, raw) {
		return model.AdtyModelProbeStatusDown, elapsedMs, fmt.Sprintf("HTTP %d: no model output", resp.StatusCode), nil
	}
	return model.AdtyModelProbeStatusUp, elapsedMs, "", nil
}

func validModelProbeResult(protocol string, embedding bool, raw []byte) bool {
	var result struct {
		Error   any `json:"error"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
			Finish string `json:"finish_reason"`
		} `json:"choices"`
		Data []struct {
			Embedding []*float64 `json:"embedding"`
		} `json:"data"`
		Embedding struct {
			Values []*float64 `json:"values"`
		} `json:"embedding"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
			Finish string `json:"finishReason"`
		} `json:"candidates"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if common.Unmarshal(raw, &result) != nil || result.Error != nil {
		return false
	}
	switch protocol {
	case adtyProbeProtocolGemini:
		if embedding {
			return validProbeVector(result.Embedding.Values)
		}
		for _, c := range result.Candidates {
			if c.Finish != "" && c.Finish != "STOP" && c.Finish != "MAX_TOKENS" {
				continue
			}
			for _, part := range c.Content.Parts {
				if !part.Thought && strings.TrimSpace(part.Text) != "" {
					return true
				}
			}
		}
	case adtyTranslationProtocolAnthropic:
		if result.StopReason != "" && result.StopReason != "end_turn" && result.StopReason != "max_tokens" && result.StopReason != "stop_sequence" {
			return false
		}
		for _, part := range result.Content {
			if (part.Type == "" || part.Type == "text") && strings.TrimSpace(part.Text) != "" {
				return true
			}
		}
	default:
		if embedding {
			return len(result.Data) > 0 && validProbeVector(result.Data[0].Embedding)
		}
		for _, c := range result.Choices {
			if (c.Finish == "" || c.Finish == "stop" || c.Finish == "length") && strings.TrimSpace(c.Message.Refusal) == "" && strings.TrimSpace(c.Message.Content) != "" {
				return true
			}
		}
	}
	return false
}

func validProbeVector(values []*float64) bool {
	if len(values) == 0 {
		return false
	}
	for _, v := range values {
		if v == nil {
			return false
		}
	}
	return true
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

func probeImageBytes(raw string) bool {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	// Bound decoded memory before validating the actual pixels.
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (16<<20)/cfg.Height {
		return false
	}
	_, _, err = image.Decode(bytes.NewReader(data))
	return err == nil
}

func probeImageURL(value string) bool {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "data:image/") {
		header, data, ok := strings.Cut(value, ",")
		return ok && strings.HasSuffix(header, ";base64") && probeImageBytes(data)
	}
	u, err := url.Parse(value)
	return err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http")
}

func adtyTextContainsImage(s string) bool {
	if strings.HasPrefix(strings.TrimSpace(s), "data:image/") {
		return probeImageURL(s)
	}
	for _, match := range adtyMarkdownImageURLRegex.FindAllStringSubmatch(s, -1) {
		if probeImageURL(match[1]) {
			return true
		}
	}
	return false
}

func completedProbeOutput(m map[string]any) bool {
	if m["error"] != nil || m["refusal"] != nil && m["refusal"] != "" {
		return false
	}
	for _, field := range []string{"status", "task_status", "state"} {
		if v, ok := m[field]; ok {
			status, ok := v.(string)
			if !ok {
				return false
			}
			switch strings.ToLower(strings.TrimSpace(status)) {
			case "success", "succeeded", "completed", "finished", "done":
			default:
				return false
			}
		}
	}
	return true
}

func adtyImageAnyEntryHasImage(item any) bool {
	if s, ok := item.(string); ok {
		return probeImageURL(s)
	}
	m, ok := item.(map[string]any)
	if !ok || !completedProbeOutput(m) {
		return false
	}
	if s, ok := m["url"].(string); ok && probeImageURL(s) {
		return true
	}
	for _, k := range []string{"b64_json", "b64"} {
		if s, ok := m[k].(string); ok && probeImageBytes(s) {
			return true
		}
	}
	switch img := m["image_url"].(type) {
	case string:
		return probeImageURL(img)
	case map[string]any:
		s, _ := img["url"].(string)
		return probeImageURL(s)
	}
	return false
}

func probeHasImage(data any) bool {
	if list, ok := data.([]any); ok {
		return slices.ContainsFunc(list, adtyImageAnyEntryHasImage)
	}
	return adtyImageAnyEntryHasImage(data)
}

// Validate the output of the chosen protocol only. A text response, pending
// task, filtered candidate or non-image attachment is not an image sample.
func verifyAdtyImageResponsePayload(kind string, raw []byte) bool {
	var body map[string]any
	if common.Unmarshal(raw, &body) != nil || !completedProbeOutput(body) {
		return false
	}
	switch kind {
	case "gemini-imagen":
		predictions, _ := body["predictions"].([]any)
		for _, item := range predictions {
			p, _ := item.(map[string]any)
			reason, _ := p["raiFilteredReason"].(string)
			data, _ := p["bytesBase64Encoded"].(string)
			if reason == "" && probeImageBytes(data) {
				return true
			}
		}
	case "gemini-native":
		candidates, _ := body["candidates"].([]any)
		for _, item := range candidates {
			candidate, _ := item.(map[string]any)
			if finish := candidate["finishReason"]; finish != nil && finish != "STOP" && finish != "MAX_TOKENS" {
				continue
			}
			content, _ := candidate["content"].(map[string]any)
			parts, _ := content["parts"].([]any)
			for _, part := range parts {
				p, _ := part.(map[string]any)
				for _, key := range []string{"inlineData", "inline_data", "fileData", "file_data"} {
					v, ok := p[key].(map[string]any)
					if !ok {
						continue
					}
					mime, _ := v["mimeType"].(string)
					if mime == "" {
						mime, _ = v["mime_type"].(string)
					}
					if mime != "" && !strings.HasPrefix(mime, "image/") {
						continue
					}
					if key == "inlineData" || key == "inline_data" {
						data, _ := v["data"].(string)
						if probeImageBytes(data) {
							return true
						}
					} else {
						uri, _ := v["fileUri"].(string)
						if uri == "" {
							uri, _ = v["file_uri"].(string)
						}
						if mime != "" && (probeImageURL(uri) || strings.HasPrefix(uri, "gs://") && len(uri) > 5) {
							return true
						}
					}
				}
			}
		}
	case "chat":
		choices, _ := body["choices"].([]any)
		for _, item := range choices {
			choice, _ := item.(map[string]any)
			if finish := choice["finish_reason"]; finish != nil && finish != "stop" && finish != "length" {
				continue
			}
			msg, _ := choice["message"].(map[string]any)
			if !completedProbeOutput(msg) {
				continue
			}
			if adtyImageAnyEntryHasImage(msg) || probeHasImage(msg["images"]) {
				return true
			}
			switch content := msg["content"].(type) {
			case string:
				if adtyTextContainsImage(content) {
					return true
				}
			case []any:
				for _, part := range content {
					m, _ := part.(map[string]any)
					text, _ := m["text"].(string)
					if adtyImageAnyEntryHasImage(part) || adtyTextContainsImage(text) {
						return true
					}
				}
			}
		}
	case "openai":
		output, _ := body["output"].(map[string]any)
		return probeHasImage(body["data"]) || probeHasImage(body["images"]) || completedProbeOutput(output) && probeHasImage(output["results"])
	}
	return false
}

func deriveImageProbeTarget(channel *model.Channel, upstreamModel, protocol, endpoint string) (auth, url, kind string, payload map[string]any) {
	if (channel != nil && channel.Type == constant.ChannelTypeGemini) || protocol == adtyProbeProtocolGemini {
		if strings.Contains(strings.ToLower(upstreamModel), "imagen") {
			url, _ := deriveAdtyGeminiEndpoint(endpoint, upstreamModel, ":predict")
			return adtyProbeProtocolGemini, url, "gemini-imagen", map[string]any{
				"instances":  []map[string]any{{"prompt": "a white dot"}},
				"parameters": map[string]any{"sampleCount": 1},
			}
		}
		url, _ := deriveAdtyGeminiEndpoint(endpoint, upstreamModel, ":generateContent")
		return adtyProbeProtocolGemini, url, "gemini-native", map[string]any{
			"contents":         []map[string]any{{"role": "user", "parts": []map[string]string{{"text": "Generate a tiny plain white square image."}}}},
			"generationConfig": map[string]any{"responseModalities": []string{"IMAGE", "TEXT"}},
		}
	}
	if channel != nil && channel.Type == constant.ChannelTypeVolcEngine {
		return adtyTranslationProtocolOpenAI, deriveAdtyVolcEngineImageEndpoint(endpoint), "openai", map[string]any{
			"model": upstreamModel, "prompt": "a single white dot", "n": 1,
		}
	}
	if isAdtyChatStyleImageModel(upstreamModel) && !strings.HasSuffix(strings.TrimSuffix(endpoint, "/"), "/images/generations") {
		return adtyTranslationProtocolOpenAI, deriveAdtyOpenAIChatEndpoint(endpoint), "chat", map[string]any{
			"model": upstreamModel, "stream": false,
			"messages": []map[string]string{{"role": "user", "content": "Generate a tiny white square image."}},
		}
	}
	return adtyTranslationProtocolOpenAI, deriveAdtyOpenAIImageEndpoint(endpoint), "openai", buildAdtyOpenAIImagePayload(upstreamModel)
}
