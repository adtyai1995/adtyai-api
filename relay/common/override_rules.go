package common

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
)

// ValidateParamOverride validates every operation, including rules whose conditions
// do not match the current request. Saving and executing use this same parser.
func ValidateParamOverride(paramOverride map[string]any) error {
	_, _, err := tryParseOperations(paramOverride)
	return err
}

func tryParseOperations(paramOverride map[string]any) ([]ParamOperation, bool, error) {
	// 检查是否包含 "operations" 字段
	opsValue, exists := paramOverride["operations"]
	if !exists {
		return nil, false, nil
	}

	var opMaps []map[string]any
	switch ops := opsValue.(type) {
	case []any:
		opMaps = make([]map[string]any, 0, len(ops))
		for i, op := range ops {
			opMap, ok := op.(map[string]any)
			if !ok {
				return nil, true, fmt.Errorf("operations[%d] must be an object", i)
			}
			opMaps = append(opMaps, opMap)
		}
	case []map[string]any:
		opMaps = ops
	default:
		return nil, true, fmt.Errorf("operations must be an array")
	}

	operations := make([]ParamOperation, 0, len(opMaps))
	for i, opMap := range opMaps {
		operation := ParamOperation{}
		for _, key := range []string{"path", "mode", "from", "to", "logic"} {
			if value, exists := opMap[key]; exists {
				if _, ok := value.(string); !ok {
					return nil, true, fmt.Errorf("operations[%d].%s must be a string", i, key)
				}
			}
		}
		if value, exists := opMap["keep_origin"]; exists {
			if _, ok := value.(bool); !ok {
				return nil, true, fmt.Errorf("operations[%d].keep_origin must be a boolean", i)
			}
		}

		// 断言必要字段
		if path, ok := opMap["path"].(string); ok {
			operation.Path = path
		}
		if mode, ok := opMap["mode"].(string); ok {
			operation.Mode = mode
		} else {
			return nil, true, fmt.Errorf("operations[%d].mode is required", i)
		}

		// 可选字段
		if value, exists := opMap["value"]; exists {
			operation.Value = value
		}
		if keepOrigin, ok := opMap["keep_origin"].(bool); ok {
			operation.KeepOrigin = keepOrigin
		}
		if from, ok := opMap["from"].(string); ok {
			operation.From = from
		}
		if to, ok := opMap["to"].(string); ok {
			operation.To = to
		}
		if logic, ok := opMap["logic"].(string); ok {
			operation.Logic = logic
		} else {
			operation.Logic = "OR" // 默认为OR
		}

		// 解析条件
		if conditions, exists := opMap["conditions"]; exists {
			parsedConditions, err := parseConditionOperations(conditions)
			if err != nil {
				return nil, true, fmt.Errorf("operations[%d].conditions: %w", i, err)
			}
			operation.Conditions = append(operation.Conditions, parsedConditions...)
		}

		if err := validateParamOperation(operation); err != nil {
			return nil, true, fmt.Errorf("operations[%d]: %w", i, err)
		}
		operations = append(operations, operation)
	}
	return operations, true, nil
}

func validateParamOperation(op ParamOperation) error {
	if op.Logic != "" && !strings.EqualFold(op.Logic, "AND") && !strings.EqualFold(op.Logic, "OR") {
		return fmt.Errorf("logic must be AND or OR")
	}
	if isPathBasedOperation(op.Mode) && op.Mode != "prune_objects" && strings.TrimSpace(op.Path) == "" {
		return fmt.Errorf("%s path is required", op.Mode)
	}
	switch op.Mode {
	case "delete", "set", "prepend", "append", "trim_space", "to_lower", "to_upper":
	case "move", "copy":
		if strings.TrimSpace(op.From) == "" || strings.TrimSpace(op.To) == "" {
			return fmt.Errorf("%s from/to is required", op.Mode)
		}
	case "trim_prefix", "trim_suffix", "ensure_prefix", "ensure_suffix":
		if op.Value == nil || (strings.HasPrefix(op.Mode, "ensure_") && fmt.Sprint(op.Value) == "") {
			return fmt.Errorf("%s value is required", op.Mode)
		}
	case "replace", "regex_replace":
		if op.From == "" {
			return fmt.Errorf("%s from is required", op.Mode)
		}
		if op.Mode == "regex_replace" {
			if _, err := getParamOverrideRegex(op.From); err != nil {
				return err
			}
		}
	case "return_error":
		_, err := parseParamOverrideReturnError(op.Value)
		return err
	case "prune_objects":
		opts, err := parsePruneObjectsOptions(op.Value)
		if err != nil {
			return err
		}
		if opts.logic != "" && !strings.EqualFold(opts.logic, "AND") && !strings.EqualFold(opts.logic, "OR") {
			return fmt.Errorf("prune_objects logic must be AND or OR")
		}
		return validateParamConditions(opts.conditions)
	case "set_header":
		return setHeaderOverrideInContext(map[string]any{}, op.Path, op.Value, false)
	case "delete_header":
		return deleteHeaderOverrideInContext(map[string]any{}, op.Path)
	case "copy_header", "move_header":
		from, to := strings.TrimSpace(op.From), strings.TrimSpace(op.To)
		if from == "" {
			from = strings.TrimSpace(op.Path)
		}
		if to == "" {
			to = strings.TrimSpace(op.Path)
		}
		if from == "" || to == "" {
			return fmt.Errorf("%s from/to is required", op.Mode)
		}
		if IsBlockedOverrideHeader(to) {
			return fmt.Errorf("header %q is not allowed in header override", to)
		}
	case "pass_headers":
		_, err := parseHeaderPassThroughNames(op.Value)
		return err
	case "sync_fields":
		for _, spec := range []string{op.From, op.To} {
			target, err := parseSyncTarget(spec)
			if err != nil {
				return err
			}
			if target.kind == "header" && IsBlockedOverrideHeader(target.key) {
				return fmt.Errorf("header %q is not allowed in header override", target.key)
			}
		}
	default:
		return fmt.Errorf("unknown operation: %s", op.Mode)
	}
	return nil
}

func validateParamConditions(conditions []ConditionOperation) error {
	for _, condition := range conditions {
		switch strings.ToLower(condition.Mode) {
		case "full", "prefix", "suffix", "contains":
		case "regex":
			pattern, ok := condition.Value.(string)
			if !ok {
				return fmt.Errorf("regex pattern must be a string")
			}
			if _, err := getParamOverrideRegex(pattern); err != nil {
				return err
			}
		case "gt", "gte", "lt", "lte":
			if _, ok := memoryValueToFloat64(condition.Value); !ok {
				return fmt.Errorf("numeric comparison value must be a number")
			}
		default:
			return fmt.Errorf("unsupported comparison mode: %s", condition.Mode)
		}
	}
	return nil
}

func checkConditions(data []byte, contextJSON string, conditions []ConditionOperation, logic string) (bool, error) {
	if len(conditions) == 0 {
		return true, nil // 没有条件，直接通过
	}
	results := make([]bool, len(conditions))
	for i := range conditions {
		result, err := checkSingleCondition(data, contextJSON, &conditions[i])
		if err != nil {
			return false, err
		}
		results[i] = result
	}

	if strings.ToUpper(logic) == "AND" {
		return lo.EveryBy(results, func(item bool) bool { return item }), nil
	}
	return lo.SomeBy(results, func(item bool) bool { return item }), nil
}

func checkSingleCondition(data []byte, contextJSON string, condition *ConditionOperation) (bool, error) {
	// 处理负数索引
	path := processNegativeIndex(data, condition.Path)
	value := gjson.GetBytes(data, path)
	if !value.Exists() && contextJSON != "" {
		value = gjson.Get(contextJSON, condition.Path)
	}
	if !value.Exists() {
		if condition.PassMissingKey {
			return true, nil
		}
		return false, nil
	}

	// 利用gjson的类型解析
	targetBytes, err := common.Marshal(condition.Value)
	if err != nil {
		return false, fmt.Errorf("failed to marshal condition value: %v", err)
	}
	targetValue := gjson.ParseBytes(targetBytes)

	result, err := condition.compareGjsonValues(value, targetValue)
	if err != nil {
		var valueErr *ParamOverrideRequestValueError
		if errors.As(err, &valueErr) {
			valueErr.Path = condition.Path
			return false, valueErr
		}
		return false, fmt.Errorf("comparison failed for path %s: %v", condition.Path, err)
	}

	if condition.Invert {
		result = !result
	}
	return result, nil
}

// splitUnescapedPathSegments splits a gjson/sjson dot-separated path into
// segments while keeping escaped dots (`\.`) intact inside a single segment.
func splitUnescapedPathSegments(path string) []string {
	if path == "" {
		return nil
	}
	segments := make([]string, 0, strings.Count(path, ".")+1)
	start := 0
	escaped := false
	for i := 0; i < len(path); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch path[i] {
		case '\\':
			escaped = true
		case '.':
			segments = append(segments, path[start:i])
			start = i + 1
		}
	}
	segments = append(segments, path[start:])
	return segments
}

func processNegativeIndex(data []byte, path string) string {
	if !strings.Contains(path, "-") {
		return path
	}
	segments := splitUnescapedPathSegments(path)
	if len(segments) == 0 {
		return path
	}

	changed := false
	resolved := make([]string, 0, len(segments))
	for _, segment := range segments {
		if len(resolved) > 0 && negativeIndexRegexp.MatchString(segment) {
			index, err := strconv.Atoi(segment)
			if err == nil && index < 0 {
				arrayPath := strings.Join(resolved, ".")
				array := gjson.GetBytes(data, arrayPath)
				if array.IsArray() {
					length := len(array.Array())
					actualIndex := length + index
					if actualIndex >= 0 && actualIndex < length {
						resolved = append(resolved, strconv.Itoa(actualIndex))
						changed = true
						continue
					}
				}
			}
		}
		resolved = append(resolved, segment)
	}
	if !changed {
		return path
	}
	return strings.Join(resolved, ".")
}

// compareGjsonValues 直接比较两个gjson.Result，支持所有比较模式
func (condition *ConditionOperation) compareGjsonValues(jsonValue, targetValue gjson.Result) (bool, error) {
	mode := strings.ToLower(condition.Mode)
	switch mode {
	case "full":
		return compareEqual(jsonValue, targetValue)
	case "prefix":
		return strings.HasPrefix(jsonValue.String(), targetValue.String()), nil
	case "suffix":
		return strings.HasSuffix(jsonValue.String(), targetValue.String()), nil
	case "contains":
		return strings.Contains(jsonValue.String(), targetValue.String()), nil
	case "regex":
		if targetValue.Type != gjson.String {
			return false, fmt.Errorf("regex pattern must be a string")
		}
		re, err := getParamOverrideRegex(targetValue.String())
		if err != nil {
			return false, fmt.Errorf("invalid regex pattern: %w", err)
		}
		return re.MatchString(jsonValue.String()), nil
	case "gt":
		return compareNumeric(jsonValue, targetValue, "gt")
	case "gte":
		return compareNumeric(jsonValue, targetValue, "gte")
	case "lt":
		return compareNumeric(jsonValue, targetValue, "lt")
	case "lte":
		return compareNumeric(jsonValue, targetValue, "lte")
	default:
		return false, fmt.Errorf("unsupported comparison mode: %s", mode)
	}
}

func compareEqual(jsonValue, targetValue gjson.Result) (bool, error) {
	// 对null值特殊处理：两个都是null返回true，一个是null另一个不是返回false
	if jsonValue.Type == gjson.Null || targetValue.Type == gjson.Null {
		return jsonValue.Type == gjson.Null && targetValue.Type == gjson.Null, nil
	}

	// 对布尔值特殊处理
	if (jsonValue.Type == gjson.True || jsonValue.Type == gjson.False) &&
		(targetValue.Type == gjson.True || targetValue.Type == gjson.False) {
		return jsonValue.Bool() == targetValue.Bool(), nil
	}

	// 如果类型不同，报错
	if jsonValue.Type != targetValue.Type {
		return false, &ParamOverrideRequestValueError{Err: fmt.Errorf("compare for different types, got %v and %v", jsonValue.Type, targetValue.Type)}
	}

	switch jsonValue.Type {
	case gjson.True, gjson.False:
		return jsonValue.Bool() == targetValue.Bool(), nil
	case gjson.Number:
		return jsonValue.Num == targetValue.Num, nil
	case gjson.String:
		return jsonValue.String() == targetValue.String(), nil
	default:
		return jsonValue.String() == targetValue.String(), nil
	}
}

func compareNumeric(jsonValue, targetValue gjson.Result, operator string) (bool, error) {
	// 只有数字类型才支持数值比较。规则值不是数字是配置错误，
	// 请求值不是数字是请求错误。
	if targetValue.Type != gjson.Number {
		return false, fmt.Errorf("numeric comparison requires both values to be numbers, got %v and %v", jsonValue.Type, targetValue.Type)
	}
	if jsonValue.Type != gjson.Number {
		return false, &ParamOverrideRequestValueError{Err: fmt.Errorf("numeric comparison requires both values to be numbers, got %v and %v", jsonValue.Type, targetValue.Type)}
	}

	jsonNum := jsonValue.Num
	targetNum := targetValue.Num

	switch operator {
	case "gt":
		return jsonNum > targetNum, nil
	case "gte":
		return jsonNum >= targetNum, nil
	case "lt":
		return jsonNum < targetNum, nil
	case "lte":
		return jsonNum <= targetNum, nil
	default:
		return false, fmt.Errorf("unsupported numeric operator: %s", operator)
	}
}

func parseParamOverrideReturnError(value any) (*ParamOverrideReturnError, error) {
	result := &ParamOverrideReturnError{
		StatusCode: http.StatusBadRequest,
		Code:       string(types.ErrorCodeInvalidRequest),
		Type:       "invalid_request_error",
		SkipRetry:  true,
	}

	switch raw := value.(type) {
	case nil:
		return nil, fmt.Errorf("return_error value is required")
	case string:
		result.Message = strings.TrimSpace(raw)
	case map[string]any:
		if message, ok := raw["message"].(string); ok {
			result.Message = strings.TrimSpace(message)
		}
		if result.Message == "" {
			if message, ok := raw["msg"].(string); ok {
				result.Message = strings.TrimSpace(message)
			}
		}

		if code, exists := raw["code"]; exists {
			codeStr := strings.TrimSpace(fmt.Sprintf("%v", code))
			if codeStr != "" {
				result.Code = codeStr
			}
		}
		if errType, ok := raw["type"].(string); ok {
			errType = strings.TrimSpace(errType)
			if errType != "" {
				result.Type = errType
			}
		}
		if skipRetry, ok := raw["skip_retry"].(bool); ok {
			result.SkipRetry = skipRetry
		}

		if statusCodeRaw, exists := raw["status_code"]; exists {
			statusCode, ok := parseOverrideInt(statusCodeRaw)
			if !ok {
				return nil, fmt.Errorf("return_error status_code must be an integer")
			}
			result.StatusCode = statusCode
		} else if statusRaw, exists := raw["status"]; exists {
			statusCode, ok := parseOverrideInt(statusRaw)
			if !ok {
				return nil, fmt.Errorf("return_error status must be an integer")
			}
			result.StatusCode = statusCode
		}
	default:
		return nil, fmt.Errorf("return_error value must be string or object")
	}

	if result.Message == "" {
		return nil, fmt.Errorf("return_error message is required")
	}
	if result.StatusCode < http.StatusContinue || result.StatusCode > http.StatusNetworkAuthenticationRequired {
		return nil, fmt.Errorf("return_error status code out of range: %d", result.StatusCode)
	}

	return result, nil
}

func parseOverrideInt(v any) (int, bool) {
	switch value := v.(type) {
	case int:
		return value, true
	case float64:
		if value != float64(int(value)) {
			return 0, false
		}
		return int(value), true
	default:
		return 0, false
	}
}

func parsePruneObjectsOptions(value any) (pruneObjectsOptions, error) {
	opts := pruneObjectsOptions{
		logic:     "AND",
		recursive: true,
	}

	switch raw := value.(type) {
	case nil:
		return opts, fmt.Errorf("prune_objects value is required")
	case string:
		v := strings.TrimSpace(raw)
		if v == "" {
			return opts, fmt.Errorf("prune_objects value is required")
		}
		opts.conditions = []ConditionOperation{
			{
				Path:  "type",
				Mode:  "full",
				Value: v,
			},
		}
	case map[string]any:
		if logic, ok := raw["logic"].(string); ok && strings.TrimSpace(logic) != "" {
			opts.logic = logic
		}
		if recursive, ok := raw["recursive"].(bool); ok {
			opts.recursive = recursive
		}

		if condRaw, exists := raw["conditions"]; exists {
			conditions, err := parseConditionOperations(condRaw)
			if err != nil {
				return opts, err
			}
			opts.conditions = append(opts.conditions, conditions...)
		}

		if whereRaw, exists := raw["where"]; exists {
			whereMap, ok := whereRaw.(map[string]any)
			if !ok {
				return opts, fmt.Errorf("prune_objects where must be object")
			}
			for key, val := range whereMap {
				key = strings.TrimSpace(key)
				if key == "" {
					continue
				}
				opts.conditions = append(opts.conditions, ConditionOperation{
					Path:  key,
					Mode:  "full",
					Value: val,
				})
			}
		}

		if matchType, exists := raw["type"]; exists {
			opts.conditions = append(opts.conditions, ConditionOperation{
				Path:  "type",
				Mode:  "full",
				Value: matchType,
			})
		}
	default:
		return opts, fmt.Errorf("prune_objects value must be string or object")
	}

	if len(opts.conditions) == 0 {
		return opts, fmt.Errorf("prune_objects conditions are required")
	}
	return opts, nil
}

func parseConditionOperations(raw any) ([]ConditionOperation, error) {
	switch typed := raw.(type) {
	case map[string]any:
		entries := lo.Entries(typed)
		conditions := lo.FilterMap(entries, func(item lo.Entry[string, any], _ int) (ConditionOperation, bool) {
			path := strings.TrimSpace(item.Key)
			if path == "" {
				return ConditionOperation{}, false
			}
			return ConditionOperation{
				Path:  path,
				Mode:  "full",
				Value: item.Value,
			}, true
		})
		if len(conditions) == 0 {
			return nil, fmt.Errorf("conditions object must contain at least one key")
		}
		return conditions, validateParamConditions(conditions)
	case []any:
		items := typed
		result := make([]ConditionOperation, 0, len(items))
		for _, item := range items {
			itemMap, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("condition must be object")
			}
			path, _ := itemMap["path"].(string)
			mode, _ := itemMap["mode"].(string)
			if strings.TrimSpace(path) == "" || strings.TrimSpace(mode) == "" {
				return nil, fmt.Errorf("condition path/mode is required")
			}
			condition := ConditionOperation{
				Path: path,
				Mode: mode,
			}
			for _, key := range []string{"invert", "pass_missing_key"} {
				if value, exists := itemMap[key]; exists {
					if _, ok := value.(bool); !ok {
						return nil, fmt.Errorf("condition %s must be a boolean", key)
					}
				}
			}
			if value, exists := itemMap["value"]; exists {
				condition.Value = value
			}
			if invert, ok := itemMap["invert"].(bool); ok {
				condition.Invert = invert
			}
			if passMissingKey, ok := itemMap["pass_missing_key"].(bool); ok {
				condition.PassMissingKey = passMissingKey
			}
			result = append(result, condition)
		}
		return result, validateParamConditions(result)
	default:
		return nil, fmt.Errorf("conditions must be an array or object")
	}
}
