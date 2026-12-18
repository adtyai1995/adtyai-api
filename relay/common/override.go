package common

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

var negativeIndexRegexp = regexp.MustCompile(`^-\d+$`)

// Param override rules are re-parsed for every request, so compiled patterns are
// shared by pattern text instead of being stored on the parsed operations.
var paramOverrideRegexCache sync.Map // map[string]*regexp.Regexp

func getParamOverrideRegex(pattern string) (*regexp.Regexp, error) {
	if cached, ok := paramOverrideRegexCache.Load(pattern); ok {
		return cached.(*regexp.Regexp), nil
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	actual, _ := paramOverrideRegexCache.LoadOrStore(pattern, compiled)
	return actual.(*regexp.Regexp), nil
}

const (
	paramOverrideContextRequestHeaders    = "request_headers"
	paramOverrideContextHeaderOverride    = "header_override"
	paramOverrideContextAuditRecorder     = "__param_override_audit_recorder"
	paramOverrideContextLiteralHeaderKeys = "__param_override_literal_header_keys"
)

// paramOverrideLiteralHeaderTracker tracks header_override keys whose values
// originated from untrusted client inputs (request headers or JSON body).
// Unexported fields marshal as {} in condition JSON while preventing
// ResolveHeaderOverride from expanding admin placeholders ({api_key}, {client_header:...})
// inside client-supplied values.
type paramOverrideLiteralHeaderTracker struct {
	keys map[string]struct{}
}

func newParamOverrideLiteralHeaderTracker(seed map[string]struct{}) *paramOverrideLiteralHeaderTracker {
	tracker := &paramOverrideLiteralHeaderTracker{keys: make(map[string]struct{}, len(seed))}
	for k := range seed {
		if normalized := normalizeHeaderContextKey(k); normalized != "" {
			tracker.keys[normalized] = struct{}{}
		}
	}
	return tracker
}

func getLiteralHeaderTracker(context map[string]any) *paramOverrideLiteralHeaderTracker {
	if context == nil {
		return nil
	}
	if tracker, ok := context[paramOverrideContextLiteralHeaderKeys].(*paramOverrideLiteralHeaderTracker); ok && tracker != nil {
		return tracker
	}
	tracker := newParamOverrideLiteralHeaderTracker(nil)
	context[paramOverrideContextLiteralHeaderKeys] = tracker
	return tracker
}

func (t *paramOverrideLiteralHeaderTracker) mark(key string) {
	if t == nil {
		return
	}
	if normalized := normalizeHeaderContextKey(key); normalized != "" {
		if t.keys == nil {
			t.keys = make(map[string]struct{})
		}
		t.keys[normalized] = struct{}{}
	}
}

func (t *paramOverrideLiteralHeaderTracker) unmark(key string) {
	if t == nil || len(t.keys) == 0 {
		return
	}
	if normalized := normalizeHeaderContextKey(key); normalized != "" {
		delete(t.keys, normalized)
	}
}

func (t *paramOverrideLiteralHeaderTracker) has(key string) bool {
	if t == nil || len(t.keys) == 0 {
		return false
	}
	_, ok := t.keys[normalizeHeaderContextKey(key)]
	return ok
}

func (t *paramOverrideLiteralHeaderTracker) clone() map[string]struct{} {
	if t == nil || len(t.keys) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(t.keys))
	for k := range t.keys {
		out[k] = struct{}{}
	}
	return out
}

var errSourceHeaderNotFound = errors.New("source header does not exist")

var paramOverrideSensitivePathPrefixes = []string{
	"model",
	"original_model",
	"upstream_model",
	"reasoning",
	"reasoning_effort",
	"output_config",
	"generationConfig.thinkingConfig",
	"generation_config.thinking_config",
	"service_tier",
	"inference_geo",
	"speed",
	"messages",
	"input",
	"instructions",
	"system",
	"contents",
	"systemInstruction",
	"system_instruction",
}

type paramOverrideAuditRecorder struct {
	lines []string
	seen  map[string]struct{}
}

type ConditionOperation struct {
	Path           string `json:"path"`             // JSON路径
	Mode           string `json:"mode"`             // full, prefix, suffix, contains, regex, gt, gte, lt, lte
	Value          any    `json:"value"`            // 匹配的值
	Invert         bool   `json:"invert"`           // 反选功能，true表示取反结果
	PassMissingKey bool   `json:"pass_missing_key"` // 未获取到json key时的行为
}

type ParamOperation struct {
	Path       string               `json:"path"`
	Mode       string               `json:"mode"` // delete, set, move, copy, prepend, append, trim_prefix, trim_suffix, ensure_prefix, ensure_suffix, trim_space, to_lower, to_upper, replace, regex_replace, return_error, prune_objects, set_header, delete_header, copy_header, move_header, pass_headers, sync_fields
	Value      any                  `json:"value"`
	KeepOrigin bool                 `json:"keep_origin"`
	From       string               `json:"from,omitempty"`
	To         string               `json:"to,omitempty"`
	Conditions []ConditionOperation `json:"conditions,omitempty"` // 条件列表
	Logic      string               `json:"logic,omitempty"`      // AND, OR (默认OR)
}

type ParamOverrideReturnError struct {
	Message    string
	StatusCode int
	Code       string
	Type       string
	SkipRetry  bool
}

func (e *ParamOverrideReturnError) Error() string {
	if e == nil {
		return "param override return error"
	}
	if e.Message == "" {
		return "param override return error"
	}
	return e.Message
}

// ParamOverrideRequestValueError reports a condition or operation that cannot
// use the request's field value or missing source, rather than an invalid rule.
// The request triggered it, so callers report a 400 instead of a channel error.
type ParamOverrideRequestValueError struct {
	Path string
	Err  error
}

func (e *ParamOverrideRequestValueError) Error() string {
	return fmt.Sprintf("request value invalid at path %s: %v", e.Path, e.Err)
}

func (e *ParamOverrideRequestValueError) Unwrap() error { return e.Err }

func AsParamOverrideReturnError(err error) (*ParamOverrideReturnError, bool) {
	if err == nil {
		return nil, false
	}
	var target *ParamOverrideReturnError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

func NewAPIErrorFromParamOverride(err *ParamOverrideReturnError) *types.NewAPIError {
	if err == nil {
		return types.NewError(
			errors.New("param override return error is nil"),
			types.ErrorCodeChannelParamOverrideInvalid,
			types.ErrOptionWithSkipRetry(),
		)
	}

	statusCode := err.StatusCode
	if statusCode < http.StatusContinue || statusCode > http.StatusNetworkAuthenticationRequired {
		statusCode = http.StatusBadRequest
	}

	errorCode := err.Code
	if strings.TrimSpace(errorCode) == "" {
		errorCode = string(types.ErrorCodeInvalidRequest)
	}

	errorType := err.Type
	if strings.TrimSpace(errorType) == "" {
		errorType = "invalid_request_error"
	}

	message := strings.TrimSpace(err.Message)
	if message == "" {
		message = "request blocked by param override"
	}

	opts := make([]types.NewAPIErrorOptions, 0, 1)
	if err.SkipRetry {
		opts = append(opts, types.ErrOptionWithSkipRetry())
	}

	return types.WithOpenAIError(types.OpenAIError{
		Message: message,
		Type:    errorType,
		Code:    errorCode,
	}, statusCode, opts...)
}

func ApplyParamOverride(jsonData []byte, paramOverride map[string]any, conditionContext map[string]any) ([]byte, error) {
	if len(paramOverride) == 0 {
		return jsonData, nil
	}
	auditRecorder := getParamOverrideAuditRecorder(conditionContext)

	operations, hasOperations, err := tryParseOperations(paramOverride)
	if err != nil {
		return nil, err
	}
	if hasOperations {
		legacyOverride := buildLegacyParamOverride(paramOverride)
		workingJSON := jsonData
		if len(legacyOverride) > 0 {
			workingJSON, err = applyOperationsLegacy(workingJSON, legacyOverride, auditRecorder)
			if err != nil {
				return nil, err
			}
		}

		// 使用新方法（基于 []byte，避免整包 string 拷贝）
		return applyOperations(workingJSON, operations, conditionContext)
	}

	// 直接使用旧方法
	return applyOperationsLegacy(jsonData, paramOverride, auditRecorder)
}

func buildLegacyParamOverride(paramOverride map[string]any) map[string]any {
	if len(paramOverride) == 0 {
		return nil
	}
	legacy := make(map[string]any, len(paramOverride))
	for key, value := range paramOverride {
		if strings.EqualFold(strings.TrimSpace(key), "operations") {
			continue
		}
		legacy[key] = value
	}
	return legacy
}

func ApplyParamOverrideWithRelayInfo(jsonData []byte, info *RelayInfo) ([]byte, error) {
	if info != nil {
		info.RuntimeHeadersOverride = nil
		info.RuntimeLiteralHeaderKeys = nil
		info.UseRuntimeHeadersOverride = false
		info.ParamOverrideAudit = nil
	}
	paramOverride := getParamOverrideMap(info)
	if len(paramOverride) == 0 {
		return jsonData, nil
	}

	overrideCtx := BuildParamOverrideContext(info)
	var recorder *paramOverrideAuditRecorder
	if shouldEnableParamOverrideAudit(paramOverride) {
		recorder = &paramOverrideAuditRecorder{}
		overrideCtx[paramOverrideContextAuditRecorder] = recorder
	}
	result, err := ApplyParamOverride(jsonData, paramOverride, overrideCtx)
	if err != nil {
		return nil, err
	}
	syncReasoningEffortAfterParamOverride(info, jsonData, result)
	syncRuntimeHeaderOverrideFromContext(info, overrideCtx)
	if info != nil {
		if recorder != nil {
			info.ParamOverrideAudit = recorder.lines
		} else {
			info.ParamOverrideAudit = nil
		}
	}
	return result, nil
}

func syncReasoningEffortAfterParamOverride(info *RelayInfo, before, after []byte) {
	if info == nil {
		return
	}
	_, existedBefore := extractReasoningEffortFromJSON(info.GetFinalRequestRelayFormat(), before)
	effort, existsAfter := extractReasoningEffortFromJSON(info.GetFinalRequestRelayFormat(), after)
	if existsAfter {
		info.SetReasoningEffort(effort)
		return
	}
	if existedBefore {
		info.SetReasoningEffort("")
	}
}

func extractReasoningEffortFromJSON(format types.RelayFormat, data []byte) (string, bool) {
	switch format {
	case types.RelayFormatOpenAI:
		if effort, exists := firstStringValue(data, "reasoning_effort"); exists && effort != "" {
			return effort, true
		}
		if enabled := gjson.GetBytes(data, "reasoning.enabled"); enabled.Exists() {
			if enabled.Type != gjson.True && enabled.Type != gjson.False {
				return "", true
			}
			if !enabled.Bool() {
				return string(kitreasoning.EffortNone), true
			}
			if effort, exists := firstStringValue(data, "reasoning.effort"); exists && effort != "" {
				return effort, true
			}
			if budget := gjson.GetBytes(data, "reasoning.max_tokens"); budget.Exists() {
				return reasoningEffortFromBudgetValue(budget)
			}
			return string(kitreasoning.EffortHigh), true
		}
		if effort, exists := firstStringValue(data, "reasoning.effort"); exists && effort != "" {
			return effort, true
		}
		if budget := gjson.GetBytes(data, "reasoning.max_tokens"); budget.Exists() {
			return reasoningEffortFromBudgetValue(budget)
		}
		return "", false
	case types.RelayFormatOpenAIResponses:
		return firstStringValue(data, "reasoning.effort")
	case types.RelayFormatClaude:
		if effort, exists := firstStringValue(data, "output_config.effort"); exists && effort != "" {
			return effort, true
		}
		thinkingType, hasThinkingType := firstStringValue(data, "thinking.type")
		if thinkingType == "disabled" {
			return string(kitreasoning.EffortNone), true
		}
		if budget := gjson.GetBytes(data, "thinking.budget_tokens"); budget.Exists() {
			return reasoningEffortFromBudgetValue(budget)
		}
		if thinkingType == "enabled" || thinkingType == "adaptive" {
			return string(kitreasoning.EffortHigh), true
		}
		return "", hasThinkingType
	case types.RelayFormatGemini:
		level, hasLevel := firstStringValue(data,
			"generationConfig.thinkingConfig.thinkingLevel",
			"generation_config.thinking_config.thinking_level",
		)
		if level != "" {
			return level, true
		}
		for _, path := range []string{
			"generationConfig.thinkingConfig.thinkingBudget",
			"generation_config.thinking_config.thinking_budget",
		} {
			if budget := gjson.GetBytes(data, path); budget.Exists() {
				return reasoningEffortFromBudgetValue(budget)
			}
		}
		return "", hasLevel
	default:
		return "", false
	}
}

func firstStringValue(data []byte, paths ...string) (string, bool) {
	for _, path := range paths {
		value := gjson.GetBytes(data, path)
		if !value.Exists() {
			continue
		}
		if value.Type != gjson.String {
			return "", true
		}
		return strings.TrimSpace(value.String()), true
	}
	return "", false
}

func reasoningEffortFromBudgetValue(value gjson.Result) (string, bool) {
	if value.Type != gjson.Number {
		return "", true
	}
	budget := value.Float()
	switch {
	case budget == 0:
		return string(kitreasoning.EffortNone), true
	case budget < 0:
		return string(kitreasoning.EffortHigh), true
	case budget <= 1024:
		return string(kitreasoning.EffortLow), true
	case budget <= 8192:
		return string(kitreasoning.EffortMedium), true
	default:
		return string(kitreasoning.EffortHigh), true
	}
}

func shouldEnableParamOverrideAudit(paramOverride map[string]any) bool {
	if common.DebugEnabled {
		return true
	}
	if len(paramOverride) == 0 {
		return false
	}
	if operations, ok, err := tryParseOperations(paramOverride); ok && err == nil {
		for _, operation := range operations {
			if shouldAuditParamPath(strings.TrimSpace(operation.Path)) ||
				shouldAuditParamPath(strings.TrimSpace(operation.From)) ||
				shouldAuditParamPath(strings.TrimSpace(operation.To)) {
				return true
			}
		}
		for key := range buildLegacyParamOverride(paramOverride) {
			if shouldAuditParamPath(strings.TrimSpace(key)) {
				return true
			}
		}
		return false
	}
	for key := range paramOverride {
		if shouldAuditParamPath(strings.TrimSpace(key)) {
			return true
		}
	}
	return false
}

func getParamOverrideAuditRecorder(context map[string]any) *paramOverrideAuditRecorder {
	if context == nil {
		return nil
	}
	recorder, _ := context[paramOverrideContextAuditRecorder].(*paramOverrideAuditRecorder)
	return recorder
}

func (r *paramOverrideAuditRecorder) recordOperation(mode, path, from, to string, value any) {
	if r == nil {
		return
	}
	line := buildParamOverrideAuditLine(mode, path, from, to, value)
	if line == "" {
		return
	}
	if _, exists := r.seen[line]; exists {
		return
	}
	if r.seen == nil {
		r.seen = make(map[string]struct{})
	}
	r.seen[line] = struct{}{}
	r.lines = append(r.lines, line)
}

func shouldAuditParamPath(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	if common.DebugEnabled {
		return true
	}
	for _, prefix := range paramOverrideSensitivePathPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+".") {
			return true
		}
	}
	return false
}

func shouldAuditOperation(mode, path, from, to string) bool {
	if common.DebugEnabled {
		return true
	}
	return slices.ContainsFunc([]string{path, from, to}, shouldAuditParamPath)
}

func formatParamOverrideAuditValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "<empty>"
	case string:
		return typed
	default:
		return common.GetJsonString(typed)
	}
}

func buildParamOverrideAuditLine(mode, path, from, to string, value any) string {
	mode = strings.TrimSpace(mode)
	path = strings.TrimSpace(path)
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)

	if !shouldAuditOperation(mode, path, from, to) {
		return ""
	}

	switch mode {
	case "set":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("set %s = %s", path, formatParamOverrideAuditValue(value))
	case "delete":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("delete %s", path)
	case "copy":
		if from == "" || to == "" {
			return ""
		}
		return fmt.Sprintf("copy %s -> %s", from, to)
	case "move":
		if from == "" || to == "" {
			return ""
		}
		return fmt.Sprintf("move %s -> %s", from, to)
	case "prepend":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("prepend %s with %s", path, formatParamOverrideAuditValue(value))
	case "append":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("append %s with %s", path, formatParamOverrideAuditValue(value))
	case "trim_prefix", "trim_suffix", "ensure_prefix", "ensure_suffix":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("%s %s with %s", mode, path, formatParamOverrideAuditValue(value))
	case "trim_space", "to_lower", "to_upper":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("%s %s", mode, path)
	case "replace", "regex_replace":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("%s %s from %s to %s", mode, path, from, to)
	case "set_header":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("set_header %s = [REDACTED]", path)
	case "delete_header":
		if path == "" {
			return ""
		}
		return fmt.Sprintf("delete_header %s", path)
	case "copy_header", "move_header":
		if from == "" || to == "" {
			return ""
		}
		return fmt.Sprintf("%s %s -> %s", mode, from, to)
	case "pass_headers":
		return fmt.Sprintf("pass_headers %s", formatParamOverrideAuditValue(value))
	case "sync_fields":
		if from == "" || to == "" {
			return ""
		}
		return fmt.Sprintf("sync_fields %s -> %s", from, to)
	case "return_error":
		return fmt.Sprintf("return_error %s", formatParamOverrideAuditValue(value))
	default:
		if path == "" {
			return mode
		}
		return fmt.Sprintf("%s %s", mode, path)
	}
}

func getParamOverrideMap(info *RelayInfo) map[string]any {
	if info == nil || info.ChannelMeta == nil {
		return nil
	}
	return info.ChannelMeta.ParamOverride
}

func getHeaderOverrideMap(info *RelayInfo) map[string]any {
	if info == nil || info.ChannelMeta == nil {
		return nil
	}
	return info.ChannelMeta.HeadersOverride
}

func normalizeHeaderOverrideKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, "re:"):
		return "re:" + strings.TrimSpace(trimmed[len("re:"):])
	case strings.HasPrefix(lower, "regex:"):
		return "regex:" + strings.TrimSpace(trimmed[len("regex:"):])
	default:
		return lower
	}
}

func sanitizeHeaderOverrideMap(source map[string]any) map[string]any {
	if len(source) == 0 {
		return map[string]any{}
	}
	target := make(map[string]any, len(source))
	for key, value := range source {
		normalizedKey := normalizeHeaderOverrideKey(key)
		if normalizedKey == "" || IsBlockedOverrideHeader(normalizedKey) {
			continue
		}
		normalizedValue := strings.TrimSpace(fmt.Sprintf("%v", value))
		if normalizedValue == "" {
			if isHeaderPassthroughRuleKeyForOverride(normalizedKey) {
				target[normalizedKey] = ""
			}
			continue
		}
		target[normalizedKey] = normalizedValue
	}
	return target
}

func isHeaderPassthroughRuleKeyForOverride(key string) bool {
	key = strings.TrimSpace(strings.ToLower(key))
	if key == "" {
		return false
	}
	if key == "*" {
		return true
	}
	return strings.HasPrefix(key, "re:") || strings.HasPrefix(key, "regex:")
}

func GetEffectiveHeaderOverride(info *RelayInfo) map[string]any {
	if info == nil {
		return map[string]any{}
	}
	if info.UseRuntimeHeadersOverride {
		return sanitizeHeaderOverrideMap(info.RuntimeHeadersOverride)
	}
	return sanitizeHeaderOverrideMap(getHeaderOverrideMap(info))
}

// BuildParamOverrideContext 提供 ApplyParamOverride 可用的上下文信息。
// 目前内置以下字段：
//   - upstream_model/model：始终为通道映射后的上游模型名。
//   - original_model：请求最初指定的模型名。
//   - user_id：已认证用户 ID。
//   - user_group：用户所属分组。
//   - token_group：令牌指定的分组；未指定时回退为用户分组。
//   - using_group：当前实际使用的分组，自动跨分组重试时可能变化。
//   - request_path：请求路径
//   - is_channel_test：是否为渠道测试请求（同 is_test）。
func BuildParamOverrideContext(info *RelayInfo) map[string]any {
	if info == nil {
		return nil
	}

	ctx := make(map[string]any)
	ctx["user_id"] = info.UserId
	ctx["user_group"] = info.UserGroup
	ctx["token_group"] = info.TokenGroup
	ctx["using_group"] = info.UsingGroup
	if info.ChannelMeta != nil && info.ChannelMeta.UpstreamModelName != "" {
		ctx["model"] = info.ChannelMeta.UpstreamModelName
		ctx["upstream_model"] = info.ChannelMeta.UpstreamModelName
	}
	if info.OriginModelName != "" {
		ctx["original_model"] = info.OriginModelName
		if _, exists := ctx["model"]; !exists {
			ctx["model"] = info.OriginModelName
		}
	}

	if info.RequestURLPath != "" {
		requestPath := info.RequestURLPath
		if requestPath != "" {
			ctx["request_path"] = requestPath
		}
	}

	ctx[paramOverrideContextRequestHeaders] = buildRequestHeadersContext(info.RequestHeaders)

	headerOverrideSource := GetEffectiveHeaderOverride(info)
	ctx[paramOverrideContextHeaderOverride] = sanitizeHeaderOverrideMap(headerOverrideSource)
	ctx[paramOverrideContextLiteralHeaderKeys] = newParamOverrideLiteralHeaderTracker(info.RuntimeLiteralHeaderKeys)

	ctx["retry_index"] = info.RetryIndex
	ctx["is_retry"] = info.RetryIndex > 0
	ctx["retry"] = map[string]any{
		"index":    info.RetryIndex,
		"is_retry": info.RetryIndex > 0,
	}

	if info.LastError != nil {
		code := string(info.LastError.GetErrorCode())
		errorType := string(info.LastError.GetErrorType())
		lastError := map[string]any{
			"status_code": info.LastError.StatusCode,
			"message":     info.LastError.Error(),
			"code":        code,
			"error_code":  code,
			"type":        errorType,
			"error_type":  errorType,
			"skip_retry":  types.IsSkipRetryError(info.LastError),
		}
		ctx["last_error"] = lastError
		ctx["last_error_status_code"] = info.LastError.StatusCode
		ctx["last_error_message"] = info.LastError.Error()
		ctx["last_error_code"] = code
		ctx["last_error_type"] = errorType
	}

	ctx["is_channel_test"] = info.IsChannelTest
	return ctx
}
