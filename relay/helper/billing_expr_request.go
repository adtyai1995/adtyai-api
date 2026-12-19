package helper

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

func ResolveIncomingBillingExprRequestInput(c *gin.Context, info *relaycommon.RelayInfo, readsBody bool) (billingexpr.RequestInput, error) {
	if info != nil && info.BillingRequestInput != nil {
		input := cloneRequestInput(*info.BillingRequestInput)
		merged := cloneStringMap(info.RequestHeaders)
		maps.Copy(merged, input.Headers)
		input.Headers = merged
		if readsBody && len(input.Body) == 0 {
			bodyBytes, err := prepareIncomingBillingExprBody(c, info)
			if err != nil {
				return billingexpr.RequestInput{}, err
			}
			input.Body = bodyBytes
		}
		return input, nil
	}

	input := billingexpr.RequestInput{}
	if info != nil {
		input.Headers = cloneStringMap(info.RequestHeaders)
	}
	if !readsBody {
		return input, nil
	}

	bodyBytes, err := prepareIncomingBillingExprBody(c, info)
	if err != nil {
		return billingexpr.RequestInput{}, err
	}
	input.Body = bodyBytes
	return input, nil
}

func canonicalizeEscapedJSONBody(raw []byte) []byte {
	if bytes.IndexByte(raw, '\\') < 0 {
		return raw
	}
	var root any
	if err := common.Unmarshal(raw, &root); err != nil {
		return raw
	}
	encoded, err := common.Marshal(root)
	if err != nil {
		return raw
	}
	return encoded
}

func prepareIncomingBillingExprBody(c *gin.Context, info *relaycommon.RelayInfo) ([]byte, error) {
	bodyBytes, err := readIncomingBillingExprBody(c)
	if err != nil {
		return nil, err
	}
	if len(bodyBytes) > 0 && bytes.IndexByte(bodyBytes, '\\') >= 0 {
		bodyBytes = canonicalizeEscapedJSONBody(bodyBytes)
	}
	if info != nil && len(bodyBytes) > 0 && (bytes.IndexByte(bodyBytes, '_') >= 0 || bytes.IndexByte(bodyBytes, '\\') >= 0) {
		_, isGeminiReq := info.Request.(*dto.GeminiChatRequest)
		if isGeminiReq || info.RelayMode == relayconstant.RelayModeGemini {
			if normalized, ok := normalizeGeminiBillingBody(bodyBytes); ok {
				bodyBytes = normalized
			}
		}
	}
	if info != nil {
		bodyBytes, err = applyClientModelModifiersToBillingBody(c, bodyBytes, info)
		if err != nil {
			return nil, err
		}
	}
	return bodyBytes, nil
}

func isBillingPassThroughBody(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info != nil && info.ChannelMeta != nil {
		return info.ChannelSetting.PassThroughBodyEnabled
	}
	if c == nil {
		return false
	}
	if channelSetting, ok := common.GetContextKeyType[appdto.ChannelSettings](c, constant.ContextKeyChannelSetting); ok && channelSetting.PassThroughBodyEnabled {
		return true
	}
	channelType := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	if channelType == constant.ChannelTypeAdvancedCustom && c.Request != nil && c.Request.URL != nil {
		if otherSettings, ok := common.GetContextKeyType[appdto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting); ok {
			origin := ""
			if info != nil {
				origin = info.OriginModelName
			}
			route, matched := otherSettings.AdvancedCustom.MatchPathForModel(c.Request.URL.Path, origin)
			if matched && route.PassThroughBodyEnabled {
				return true
			}
		}
	}
	return false
}

func applyClientModelModifiersToBillingBody(c *gin.Context, raw []byte, info *relaycommon.RelayInfo) ([]byte, error) {
	if info == nil {
		return raw, nil
	}
	if isBillingPassThroughBody(c, info) {
		return raw, nil
	}
	origin := info.GetOriginModelName()
	if origin == "" {
		return raw, nil
	}
	opts := info.ConvOptions()
	parsed, err := parseRequestModelName(origin, opts)
	if err != nil {
		return nil, reasoning.AsClientError(err)
	}
	if !parsed.hasThinking && !parsed.hasTemperature && !parsed.hasTopP {
		return raw, nil
	}

	root := make(map[string]any)
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := common.Unmarshal(raw, &root); err != nil || root == nil {
			return raw, nil
		}
	}
	ensureMap := func(parent map[string]any, key string) map[string]any {
		if existing, ok := parent[key].(map[string]any); ok && existing != nil {
			return existing
		}
		m := make(map[string]any)
		parent[key] = m
		return m
	}

	_, isGeminiReq := info.Request.(*dto.GeminiChatRequest)
	_, isClaudeReq := info.Request.(*dto.ClaudeRequest)
	_, isResponsesReq := info.Request.(*dto.OpenAIResponsesRequest)
	_, isOpenAIReq := info.Request.(*dto.GeneralOpenAIRequest)

	switch {
	case isGeminiReq || info.RelayFormat == types.RelayFormatGemini || info.RelayMode == relayconstant.RelayModeGemini:
		gen := ensureMap(root, "generationConfig")
		if parsed.hasTemperature {
			gen["temperature"] = *parsed.temperature
		}
		if parsed.hasTopP {
			gen["topP"] = *parsed.topP
		}
		if parsed.hasThinking {
			var maxOut *uint
			if gemReq, ok := info.Request.(*dto.GeminiChatRequest); ok && gemReq != nil {
				maxOut = gemReq.GenerationConfig.MaxOutputTokens
			}
			rendered, renderErr := reasoning.RenderGemini(parsed.base, parsed.intent, maxOut, opts.Gemini.ThinkingAdapterBudgetTokensPercentage)
			if renderErr != nil {
				return nil, reasoning.AsClientError(renderErr)
			}
			delete(gen, "thinking_config")
			if rendered.Config != nil {
				tc := make(map[string]any)
				if rendered.Config.ThinkingBudget != nil {
					tc["thinkingBudget"] = *rendered.Config.ThinkingBudget
				}
				if rendered.Config.ThinkingLevel != "" {
					tc["thinkingLevel"] = rendered.Config.ThinkingLevel
				}
				if rendered.Config.IncludeThoughts != nil {
					tc["includeThoughts"] = *rendered.Config.IncludeThoughts
				}
				gen["thinkingConfig"] = tc
			} else {
				delete(gen, "thinkingConfig")
			}
		}
	case isClaudeReq || info.RelayFormat == types.RelayFormatClaude:
		if parsed.hasTemperature {
			root["temperature"] = *parsed.temperature
		}
		if parsed.hasTopP {
			root["top_p"] = *parsed.topP
		}
		if parsed.hasThinking {
			var maxTok *uint
			if claudeReq, ok := info.Request.(*dto.ClaudeRequest); ok && claudeReq != nil {
				maxTok = claudeReq.MaxTokens
			}
			rendered, renderErr := reasoning.RenderClaude(parsed.base, parsed.intent, maxTok, opts.Claude.ThinkingAdapterBudgetTokensPercentage)
			if renderErr != nil {
				return nil, reasoning.AsClientError(renderErr)
			}
			if rendered.Thinking != nil {
				th := map[string]any{"type": rendered.Thinking.Type}
				if rendered.Thinking.BudgetTokens != nil {
					th["budget_tokens"] = *rendered.Thinking.BudgetTokens
				}
				root["thinking"] = th
			} else {
				delete(root, "thinking")
			}
			if rendered.OutputEffort != "" {
				oc := ensureMap(root, "output_config")
				oc["effort"] = string(rendered.OutputEffort)
			} else if oc, ok := root["output_config"].(map[string]any); ok && oc != nil {
				delete(oc, "effort")
				if len(oc) == 0 {
					delete(root, "output_config")
				}
			}
		}
	case isResponsesReq || info.RelayFormat == types.RelayFormatOpenAIResponses:
		if parsed.hasTemperature {
			root["temperature"] = *parsed.temperature
		}
		if parsed.hasTopP {
			root["top_p"] = *parsed.topP
		}
		if parsed.hasThinking {
			effort := reasoning.EffectiveEffort(parsed.intent)
			if effort == "" && parsed.intent.BudgetTokens != nil {
				effort = reasoning.EffortFromBudget(*parsed.intent.BudgetTokens)
			}
			if effort != "" {
				rc := ensureMap(root, "reasoning")
				rc["effort"] = string(effort)
			} else if rc, ok := root["reasoning"].(map[string]any); ok && rc != nil {
				delete(rc, "effort")
				if len(rc) == 0 {
					delete(root, "reasoning")
				}
			}
		}
	case isOpenAIReq || info.RelayFormat == types.RelayFormatOpenAI:
		if parsed.hasTemperature {
			root["temperature"] = *parsed.temperature
		}
		if parsed.hasTopP {
			root["top_p"] = *parsed.topP
		}
		if parsed.hasThinking {
			if parsed.intent.BudgetTokens != nil {
				rc := ensureMap(root, "reasoning")
				rc["enabled"] = parsed.intent.Mode != reasoning.ModeDisabled
				rc["max_tokens"] = *parsed.intent.BudgetTokens
				delete(rc, "effort")
				if parsed.intent.Mode == reasoning.ModeDisabled {
					root["reasoning_effort"] = string(reasoning.EffortNone)
				} else {
					root["reasoning_effort"] = string(reasoning.EffortFromBudget(*parsed.intent.BudgetTokens))
				}
			} else {
				if rc, ok := root["reasoning"].(map[string]any); ok && rc != nil {
					delete(rc, "enabled")
					delete(rc, "effort")
					delete(rc, "max_tokens")
					if len(rc) == 0 {
						delete(root, "reasoning")
					}
				}
				if effort := reasoning.EffectiveEffort(parsed.intent); effort != "" {
					root["reasoning_effort"] = string(effort)
				} else {
					delete(root, "reasoning_effort")
				}
			}
		}
	default:
		return raw, nil
	}

	encoded, err := common.Marshal(root)
	if err != nil {
		return raw, nil
	}
	return encoded, nil
}

func promoteFoldedAlias(obj map[string]any, canonical, snake string) bool {
	if obj == nil {
		return false
	}
	changed := false
	// Match GeminiChatGenerationConfig.UnmarshalJSON priority: snake_case
	// overrides camelCase if both are present, and case-insensitive aliases
	// promote to canonical camelCase.
	for k, v := range obj {
		if k != canonical && strings.EqualFold(k, canonical) {
			if _, exists := obj[canonical]; !exists {
				obj[canonical] = v
				changed = true
			}
		}
	}
	for k, v := range obj {
		if strings.EqualFold(k, snake) {
			obj[canonical] = v
			changed = true
		}
	}
	return changed
}

func normalizeGeminiBillingBody(raw []byte) ([]byte, bool) {
	var root map[string]any
	if err := common.Unmarshal(raw, &root); err != nil || root == nil {
		return raw, false
	}
	changed := promoteFoldedAlias(root, "generationConfig", "generation_config")
	if gen, ok := root["generationConfig"].(map[string]any); ok && gen != nil {
		for _, pair := range [][2]string{
			{"thinkingConfig", "thinking_config"},
			{"imageConfig", "image_config"},
			{"maxOutputTokens", "max_output_tokens"},
			{"candidateCount", "candidate_count"},
			{"responseModalities", "response_modalities"},
			{"mediaResolution", "media_resolution"},
		} {
			if promoteFoldedAlias(gen, pair[0], pair[1]) {
				changed = true
			}
		}
		if tc, ok := gen["thinkingConfig"].(map[string]any); ok && tc != nil {
			for _, pair := range [][2]string{
				{"thinkingBudget", "thinking_budget"},
				{"thinkingLevel", "thinking_level"},
				{"includeThoughts", "include_thoughts"},
			} {
				if promoteFoldedAlias(tc, pair[0], pair[1]) {
					changed = true
				}
			}
		}
		if ic, ok := gen["imageConfig"].(map[string]any); ok && ic != nil {
			for _, pair := range [][2]string{
				{"imageSize", "image_size"},
				{"aspectRatio", "aspect_ratio"},
			} {
				if promoteFoldedAlias(ic, pair[0], pair[1]) {
					changed = true
				}
			}
		}
	}
	if !changed {
		return raw, false
	}
	encoded, err := common.Marshal(root)
	if err != nil {
		return raw, false
	}
	return encoded, true
}

// ResolveImageBillingRequestInput freezes only the validated scalar image
// parameters needed by pricing. Image files, prompts and base64 payloads are
// deliberately excluded, including for multipart edits.
func ResolveImageBillingRequestInput(c *gin.Context, info *relaycommon.RelayInfo, input billingexpr.RequestInput) (billingexpr.RequestInput, error) {
	request, ok := info.Request.(*dto.ImageRequest)
	if !ok {
		return input, nil
	}
	count, err := request.ImageCount(false)
	if err != nil {
		return input, err
	}
	body := map[string]any{"model": request.Model, "n": count, "size": request.Size, "quality": request.Quality}
	if request.ResponseFormat != "" {
		body["response_format"] = request.ResponseFormat
	}
	if request.Watermark != nil {
		body["watermark"] = *request.Watermark
	}
	addScalarRaw := func(key string, raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		if _, exists := body[key]; exists {
			return
		}
		var value any
		if err := common.Unmarshal(raw, &value); err != nil {
			return
		}
		switch value.(type) {
		case string, float64, bool:
			body[key] = value
		}
	}
	addScalarRaw("style", request.Style)
	addScalarRaw("background", request.Background)
	addScalarRaw("moderation", request.Moderation)
	addScalarRaw("output_format", request.OutputFormat)
	addScalarRaw("output_compression", request.OutputCompression)
	addScalarRaw("partial_images", request.PartialImages)
	addScalarRaw("input_fidelity", request.InputFidelity)
	addScalarRaw("complexity", request.Complexity)
	addScalarRaw("frame_count", request.FrameCount)
	addScalarRaw("frame_duration_ms", request.FrameDurationMs)
	addScalarRaw("watermark_enabled", request.WatermarkEnabled)
	// Freeze provider-specific scalar params (e.g. xAI grok-imagine's
	// resolution and aspect_ratio) so pricing expressions can branch on them.
	// Non-scalar extras are excluded to keep large payloads out of the
	// frozen body; known fields above are never overwritten.
	for key, raw := range request.Extra {
		if key == "" {
			continue
		}
		addScalarRaw(key, raw)
	}
	if request.BillingParameters != nil {
		body["parameters"] = request.BillingParameters
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return input, err
	}
	input.Body = encoded
	input.ImageCount = &count
	return input, nil
}

func BuildBillingExprRequestInputFromRequest(request dto.Request, headers map[string]string) (billingexpr.RequestInput, error) {
	input := billingexpr.RequestInput{
		Headers: cloneStringMap(headers),
	}
	if request == nil {
		return input, nil
	}

	bodyBytes, err := common.Marshal(request)
	if err != nil {
		return billingexpr.RequestInput{}, err
	}
	input.Body = bodyBytes
	return input, nil
}

func readIncomingBillingExprBody(c *gin.Context) ([]byte, error) {
	if c == nil || c.Request == nil || !isJSONContentType(c.Request.Header.Get("Content-Type")) {
		return nil, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	return storage.Bytes()
}

func cloneRequestInput(src billingexpr.RequestInput) billingexpr.RequestInput {
	input := src
	input.Headers = cloneStringMap(src.Headers)
	input.Usage = maps.Clone(src.Usage)
	if src.ImageCount != nil {
		count := *src.ImageCount
		input.ImageCount = &count
	}
	if len(src.Body) > 0 {
		input.Body = append([]byte(nil), src.Body...)
	}
	return input
}

func isJSONContentType(contentType string) bool {
	return common.IsJSONMediaType(common.NormalizedContentMediaType(contentType))
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return map[string]string{}
	}
	dst := make(map[string]string, len(src))
	for key, value := range src {
		if strings.TrimSpace(key) == "" {
			continue
		}
		dst[key] = value
	}
	return dst
}
