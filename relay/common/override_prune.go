package common

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type pruneObjectsOptions struct {
	conditions []ConditionOperation
	logic      string
	recursive  bool
}

func pruneObjects(data []byte, path string, context map[string]any, contextJSON string, value any) ([]byte, error) {
	options, err := parsePruneObjectsOptions(value)
	if err != nil {
		return nil, err
	}

	if path == "" {
		var root any
		if err := common.Unmarshal(data, &root); err != nil {
			return nil, err
		}
		cleaned, _, err := pruneObjectsNode(root, options, context, contextJSON, true)
		if err != nil {
			return nil, err
		}
		return common.Marshal(cleaned)
	}

	target := gjson.GetBytes(data, path)
	if !target.Exists() {
		return data, nil
	}

	var targetNode any
	if target.Type == gjson.JSON {
		if err := common.UnmarshalJsonStr(target.Raw, &targetNode); err != nil {
			return nil, err
		}
	} else {
		targetNode = target.Value()
	}

	cleaned, _, err := pruneObjectsNode(targetNode, options, context, contextJSON, true)
	if err != nil {
		return nil, err
	}
	cleanedBytes, err := common.Marshal(cleaned)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(data, path, cleanedBytes)
}

func pruneObjectsNode(node any, options pruneObjectsOptions, context map[string]any, contextJSON string, isRoot bool) (any, bool, error) {
	switch value := node.(type) {
	case []any:
		result := make([]any, 0, len(value))
		for _, item := range value {
			next, drop, err := pruneObjectsNode(item, options, context, contextJSON, false)
			if err != nil {
				return nil, false, err
			}
			if drop {
				continue
			}
			result = append(result, next)
		}
		return result, false, nil
	case map[string]any:
		shouldDrop, err := shouldPruneObject(value, options, context, contextJSON)
		if err != nil {
			return nil, false, err
		}
		if shouldDrop && !isRoot {
			return nil, true, nil
		}
		if !options.recursive {
			return value, false, nil
		}
		for key, child := range value {
			next, drop, err := pruneObjectsNode(child, options, context, contextJSON, false)
			if err != nil {
				return nil, false, err
			}
			if drop {
				delete(value, key)
				continue
			}
			value[key] = next
		}
		return value, false, nil
	default:
		return node, false, nil
	}
}

func shouldPruneObject(node map[string]any, options pruneObjectsOptions, context map[string]any, contextJSON string) (bool, error) {
	if len(options.conditions) == 0 {
		return true, nil
	}
	isAnd := strings.ToUpper(options.logic) == "AND"
	var lazyNodeBytes []byte
	for i := range options.conditions {
		cond := &options.conditions[i]
		var matched bool
		var err error
		if isSimpleMemoryPath(cond.Path) {
			matched, err = checkSingleConditionInMemory(node, context, cond)
		} else {
			if lazyNodeBytes == nil {
				lazyNodeBytes, err = common.Marshal(node)
				if err != nil {
					return false, err
				}
			}
			matched, err = checkSingleCondition(lazyNodeBytes, contextJSON, cond)
		}
		if err != nil {
			return false, err
		}
		if isAnd && !matched {
			return false, nil
		}
		if !isAnd && matched {
			return true, nil
		}
	}
	return isAnd, nil
}

func isSimpleMemoryPath(path string) bool {
	if path == "" {
		return false
	}
	return !strings.ContainsAny(path, "#@*?[]|{}()")
}

func unescapeSegment(segment string) string {
	if !strings.ContainsRune(segment, '\\') {
		return segment
	}
	var sb strings.Builder
	sb.Grow(len(segment))
	escaped := false
	for i := 0; i < len(segment); i++ {
		if escaped {
			sb.WriteByte(segment[i])
			escaped = false
			continue
		}
		if segment[i] == '\\' {
			escaped = true
			continue
		}
		sb.WriteByte(segment[i])
	}
	if escaped {
		sb.WriteByte('\\')
	}
	return sb.String()
}

func lookupMemoryPath(root any, path string) (any, bool) {
	segments := splitUnescapedPathSegments(path)
	if len(segments) == 0 {
		return nil, false
	}
	current := root
	for _, rawSeg := range segments {
		seg := unescapeSegment(rawSeg)
		switch typed := current.(type) {
		case map[string]any:
			next, ok := typed[seg]
			if !ok {
				return nil, false
			}
			current = next
		case []any:
			idx, err := strconv.Atoi(seg)
			if err != nil {
				return nil, false
			}
			if idx < 0 {
				idx = len(typed) + idx
			}
			if idx < 0 || idx >= len(typed) {
				return nil, false
			}
			current = typed[idx]
		default:
			return nil, false
		}
	}
	return current, true
}

func checkSingleConditionInMemory(node map[string]any, context map[string]any, condition *ConditionOperation) (bool, error) {
	val, exists := lookupMemoryPath(node, condition.Path)
	if !exists && len(context) > 0 {
		val, exists = lookupMemoryPath(context, condition.Path)
	}
	if !exists {
		if condition.PassMissingKey {
			return true, nil
		}
		return false, nil
	}
	result, err := compareMemoryValues(val, condition.Value, condition.Mode)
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

func memoryValueToFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func memoryValueType(v any) gjson.Type {
	switch val := v.(type) {
	case nil:
		return gjson.Null
	case bool:
		if val {
			return gjson.True
		}
		return gjson.False
	case string:
		return gjson.String
	case float64, float32, int, int64, int32, uint, uint64:
		return gjson.Number
	default:
		return gjson.JSON
	}
}

func memoryValueString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case bool:
		return strconv.FormatBool(val)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	default:
		b, err := common.Marshal(val)
		if err != nil {
			return fmt.Sprintf("%v", val)
		}
		return string(b)
	}
}

func compareMemoryValues(val, target any, rawMode string) (bool, error) {
	mode := strings.ToLower(rawMode)
	switch mode {
	case "full":
		valType := memoryValueType(val)
		targetType := memoryValueType(target)
		if valType == gjson.Null || targetType == gjson.Null {
			return valType == gjson.Null && targetType == gjson.Null, nil
		}
		if (valType == gjson.True || valType == gjson.False) && (targetType == gjson.True || targetType == gjson.False) {
			return valType == targetType, nil
		}
		if valType != targetType {
			return false, &ParamOverrideRequestValueError{Err: fmt.Errorf("compare for different types, got %v and %v", valType, targetType)}
		}
		switch valType {
		case gjson.Number:
			a, _ := memoryValueToFloat64(val)
			b, _ := memoryValueToFloat64(target)
			return a == b, nil
		case gjson.String:
			return val.(string) == target.(string), nil
		default:
			return memoryValueString(val) == memoryValueString(target), nil
		}
	case "prefix":
		return strings.HasPrefix(memoryValueString(val), memoryValueString(target)), nil
	case "suffix":
		return strings.HasSuffix(memoryValueString(val), memoryValueString(target)), nil
	case "contains":
		return strings.Contains(memoryValueString(val), memoryValueString(target)), nil
	case "regex":
		pattern, ok := target.(string)
		if !ok {
			return false, fmt.Errorf("regex pattern must be a string")
		}
		re, err := getParamOverrideRegex(pattern)
		if err != nil {
			return false, fmt.Errorf("invalid regex pattern: %w", err)
		}
		return re.MatchString(memoryValueString(val)), nil
	case "gt", "gte", "lt", "lte":
		targetNum, ok := memoryValueToFloat64(target)
		if !ok {
			return false, fmt.Errorf("numeric comparison requires both values to be numbers, got %v and %v", memoryValueType(val), memoryValueType(target))
		}
		valNum, ok := memoryValueToFloat64(val)
		if !ok {
			return false, &ParamOverrideRequestValueError{Err: fmt.Errorf("numeric comparison requires both values to be numbers, got %v and %v", memoryValueType(val), memoryValueType(target))}
		}
		switch mode {
		case "gt":
			return valNum > targetNum, nil
		case "gte":
			return valNum >= targetNum, nil
		case "lt":
			return valNum < targetNum, nil
		case "lte":
			return valNum <= targetNum, nil
		}
	}
	return false, fmt.Errorf("unsupported comparison mode: %s", mode)
}
