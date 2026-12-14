package common

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// applyOperationsLegacy 原参数覆盖方法。
//
// 旧实现把整个 jsonData unmarshal 成 map[string]interface{} 再 marshal 回来，
// 对包含大 base64 字段（如 Gemini inlineData.data）的请求会放大数倍内存
// （interface 装箱、map bucket、再次 marshal）。
// 这里改成在 []byte 上直接调用 sjson.SetBytes，按顶层 key 逐个写入，
// 不再把 payload 解码到 map[string]interface{}。
//
// 语义保持：每个 paramOverride 顶层 key 视为字面 key（不解析点号路径），
// 与旧的 reqMap[key] = value 一致。包含 `.` `*` `?` `\` 的 key 会被转义，
// 防止被 sjson 当作嵌套路径或通配符。
func applyOperationsLegacy(jsonData []byte, paramOverride map[string]any, auditRecorder *paramOverrideAuditRecorder) ([]byte, error) {
	if len(paramOverride) == 0 {
		return jsonData, nil
	}

	result := jsonData
	for key, value := range paramOverride {
		escaped := escapeSjsonLiteralKey(key)
		next, err := sjson.SetBytes(result, escaped, value)
		if err != nil {
			return nil, err
		}
		result = next
		if err := checkOutboundJSONBodySize(len(result)); err != nil {
			return nil, err
		}
		auditRecorder.recordOperation("set", key, "", "", value)
	}

	return result, nil
}

// escapeSjsonLiteralKey 把可能被 sjson 误判为路径或通配符的字符转义，
// 用于把字面 key 安全地传给 sjson.SetBytes / sjson.DeleteBytes。
func escapeSjsonLiteralKey(key string) string {
	if !strings.ContainsAny(key, ".*?\\") {
		return key
	}
	var sb strings.Builder
	sb.Grow(len(key) + 4)
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch c {
		case '.', '*', '?', '\\':
			sb.WriteByte('\\')
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

// applyOperations 在 []byte 上原地应用所有 param override 操作。
func applyOperations(jsonData []byte, operations []ParamOperation, conditionContext map[string]any) ([]byte, error) {
	context := ensureContextMap(conditionContext)
	auditRecorder := getParamOverrideAuditRecorder(context)
	contextJSON, err := marshalContextJSON(context)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal condition context: %v", err)
	}

	result := jsonData
	for _, op := range operations {
		// 检查条件是否满足
		ok, err := checkConditions(result, contextJSON, op.Conditions, op.Logic)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // 条件不满足，跳过当前操作
		}
		// 处理路径中的负数索引
		opPath := processNegativeIndex(result, op.Path)
		if isPathBasedOperation(op.Mode) && slices.Contains(splitUnescapedPathSegments(opPath), "*") {
			result, err = applyWildcardOperation(result, op, context, contextJSON, auditRecorder)
			if err != nil {
				return nil, fmt.Errorf("operation %s failed: %w", op.Mode, err)
			}
			continue
		}
		var opPaths []string
		if isPathBasedOperation(op.Mode) {
			opPaths = []string{opPath}
		}

		switch op.Mode {
		case "delete":
			for _, path := range opPaths {
				result, err = deleteValue(result, path)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("delete", path, "", "", nil)
			}
		case "set":
			for _, path := range opPaths {
				if op.KeepOrigin && gjson.GetBytes(result, path).Exists() {
					continue
				}
				result, err = sjson.SetBytes(result, path, op.Value)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("set", path, "", "", op.Value)
			}
		case "move":
			opFrom := processNegativeIndex(result, op.From)
			opTo := processNegativeIndex(result, op.To)
			result, err = moveValue(result, opFrom, opTo)
			if err == nil {
				auditRecorder.recordOperation("move", "", opFrom, opTo, nil)
			}
		case "copy":
			if op.From == "" || op.To == "" {
				return nil, fmt.Errorf("copy from/to is required")
			}
			opFrom := processNegativeIndex(result, op.From)
			opTo := processNegativeIndex(result, op.To)
			result, err = copyValue(result, opFrom, opTo)
			if err == nil {
				auditRecorder.recordOperation("copy", "", opFrom, opTo, nil)
			}
		case "prepend":
			for _, path := range opPaths {
				result, err = modifyValue(result, path, op.Value, op.KeepOrigin, true)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("prepend", path, "", "", op.Value)
			}
		case "append":
			for _, path := range opPaths {
				result, err = modifyValue(result, path, op.Value, op.KeepOrigin, false)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("append", path, "", "", op.Value)
			}
		case "trim_prefix":
			for _, path := range opPaths {
				result, err = trimStringValue(result, path, op.Value, true)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("trim_prefix", path, "", "", op.Value)
			}
		case "trim_suffix":
			for _, path := range opPaths {
				result, err = trimStringValue(result, path, op.Value, false)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("trim_suffix", path, "", "", op.Value)
			}
		case "ensure_prefix":
			for _, path := range opPaths {
				result, err = ensureStringAffix(result, path, op.Value, true)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("ensure_prefix", path, "", "", op.Value)
			}
		case "ensure_suffix":
			for _, path := range opPaths {
				result, err = ensureStringAffix(result, path, op.Value, false)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("ensure_suffix", path, "", "", op.Value)
			}
		case "trim_space":
			for _, path := range opPaths {
				result, err = transformStringValue(result, path, strings.TrimSpace)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("trim_space", path, "", "", nil)
			}
		case "to_lower":
			for _, path := range opPaths {
				result, err = transformStringValue(result, path, strings.ToLower)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("to_lower", path, "", "", nil)
			}
		case "to_upper":
			for _, path := range opPaths {
				result, err = transformStringValue(result, path, strings.ToUpper)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("to_upper", path, "", "", nil)
			}
		case "replace":
			for _, path := range opPaths {
				result, err = replaceStringValue(result, path, op.From, op.To)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("replace", path, op.From, op.To, nil)
			}
		case "regex_replace":
			for _, path := range opPaths {
				result, err = regexReplaceStringValue(result, path, op.From, op.To)
				if err != nil {
					break
				}
				auditRecorder.recordOperation("regex_replace", path, op.From, op.To, nil)
			}
		case "return_error":
			auditRecorder.recordOperation("return_error", op.Path, "", "", op.Value)
			returnErr, parseErr := parseParamOverrideReturnError(op.Value)
			if parseErr != nil {
				return nil, parseErr
			}
			return nil, returnErr
		case "prune_objects":
			for _, path := range opPaths {
				result, err = pruneObjects(result, path, context, contextJSON, op.Value)
				if err != nil {
					break
				}
			}
		case "set_header":
			err = setHeaderOverrideInContext(context, op.Path, op.Value, op.KeepOrigin)
			if err == nil {
				auditRecorder.recordOperation("set_header", op.Path, "", "", op.Value)
				contextJSON, err = marshalContextJSON(context)
			}
		case "delete_header":
			err = deleteHeaderOverrideInContext(context, op.Path)
			if err == nil {
				auditRecorder.recordOperation("delete_header", op.Path, "", "", nil)
				contextJSON, err = marshalContextJSON(context)
			}
		case "copy_header":
			sourceHeader := strings.TrimSpace(op.From)
			targetHeader := strings.TrimSpace(op.To)
			if sourceHeader == "" {
				sourceHeader = strings.TrimSpace(op.Path)
			}
			if targetHeader == "" {
				targetHeader = strings.TrimSpace(op.Path)
			}
			err = copyHeaderInContext(context, sourceHeader, targetHeader, op.KeepOrigin)
			if errors.Is(err, errSourceHeaderNotFound) {
				err = nil
			}
			if err == nil {
				auditRecorder.recordOperation("copy_header", "", sourceHeader, targetHeader, nil)
				contextJSON, err = marshalContextJSON(context)
			}
		case "move_header":
			sourceHeader := strings.TrimSpace(op.From)
			targetHeader := strings.TrimSpace(op.To)
			if sourceHeader == "" {
				sourceHeader = strings.TrimSpace(op.Path)
			}
			if targetHeader == "" {
				targetHeader = strings.TrimSpace(op.Path)
			}
			err = moveHeaderInContext(context, sourceHeader, targetHeader, op.KeepOrigin)
			if errors.Is(err, errSourceHeaderNotFound) {
				err = nil
			}
			if err == nil {
				auditRecorder.recordOperation("move_header", "", sourceHeader, targetHeader, nil)
				contextJSON, err = marshalContextJSON(context)
			}
		case "pass_headers":
			headerNames, parseErr := parseHeaderPassThroughNames(op.Value)
			if parseErr != nil {
				return nil, parseErr
			}
			for _, headerName := range headerNames {
				if IsBlockedOverrideHeader(headerName) {
					continue
				}
				if err = copyHeaderInContext(context, headerName, headerName, op.KeepOrigin); err != nil {
					if errors.Is(err, errSourceHeaderNotFound) {
						err = nil
						continue
					}
					break
				}
			}
			if err == nil {
				auditRecorder.recordOperation("pass_headers", "", "", "", headerNames)
				contextJSON, err = marshalContextJSON(context)
			}
		case "sync_fields":
			result, err = syncFieldsBetweenTargets(result, context, op.From, op.To)
			if err == nil {
				auditRecorder.recordOperation("sync_fields", "", op.From, op.To, nil)
				contextJSON, err = marshalContextJSON(context)
			}
		default:
			return nil, fmt.Errorf("unknown operation: %s", op.Mode)
		}
		if err != nil {
			return nil, fmt.Errorf("operation %s failed: %w", op.Mode, err)
		}
		if err := checkOutboundJSONBodySize(len(result)); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func ensureContextMap(conditionContext map[string]any) map[string]any {
	if conditionContext != nil {
		return conditionContext
	}
	return make(map[string]any)
}

func marshalContextJSON(context map[string]any) (string, error) {
	if len(context) == 0 {
		return "", nil
	}
	ctxBytes, err := common.Marshal(context)
	if err != nil {
		return "", err
	}
	return string(ctxBytes), nil
}

// moveValue and copyValue write the source's raw bytes: a decoded value
// would be re-encoded with sorted object keys.
func moveValue(data []byte, fromPath, toPath string) ([]byte, error) {
	sourceValue := gjson.GetBytes(data, fromPath)
	if !sourceValue.Exists() {
		return data, &ParamOverrideRequestValueError{Path: fromPath, Err: fmt.Errorf("source path does not exist: %s", fromPath)}
	}
	result, err := sjson.SetRawBytes(data, toPath, []byte(sourceValue.Raw))
	if err != nil {
		return nil, err
	}
	return sjson.DeleteBytes(result, fromPath)
}

func copyValue(data []byte, fromPath, toPath string) ([]byte, error) {
	sourceValue := gjson.GetBytes(data, fromPath)
	if !sourceValue.Exists() {
		return data, &ParamOverrideRequestValueError{Path: fromPath, Err: fmt.Errorf("source path does not exist: %s", fromPath)}
	}
	return sjson.SetRawBytes(data, toPath, []byte(sourceValue.Raw))
}

func isPathBasedOperation(mode string) bool {
	switch mode {
	case "delete", "set", "prepend", "append", "trim_prefix", "trim_suffix", "ensure_prefix", "ensure_suffix", "trim_space", "to_lower", "to_upper", "replace", "regex_replace", "prune_objects":
		return true
	default:
		return false
	}
}

// wildcardJSONNode keeps scalar bytes and object order intact. One operation
// visits a decoded tree and encodes the resulting body once, rather than
// scanning/copying the complete body for each wildcard match.
type wildcardJSONNode struct {
	raw    string
	object map[string]*wildcardJSONNode
	keys   []string
	array  []*wildcardJSONNode
	dirty  bool
}

type wildcardValueOperation struct {
	op          ParamOperation
	context     map[string]any
	contextJSON string
	audit       *paramOverrideAuditRecorder
	outputBytes int64
}

func decodeWildcardJSONNode(value gjson.Result) *wildcardJSONNode {
	node := &wildcardJSONNode{raw: value.Raw}
	if value.IsObject() {
		node.object = make(map[string]*wildcardJSONNode)
		value.ForEach(func(key, value gjson.Result) bool {
			node.keys = append(node.keys, key.String())
			node.object[key.String()] = decodeWildcardJSONNode(value)
			return true
		})
	} else if value.IsArray() {
		node.array = make([]*wildcardJSONNode, 0)
		value.ForEach(func(_, value gjson.Result) bool {
			node.array = append(node.array, decodeWildcardJSONNode(value))
			return true
		})
	}
	return node
}

type wildcardJSONWriter struct {
	bytes.Buffer
	err error
}

func (w *wildcardJSONWriter) append(raw string) {
	if w.err != nil {
		return
	}
	if int64(w.Len())+int64(len(raw)) > maxOutboundJSONBodyBytes() {
		w.err = fmt.Errorf("parameter override output: %w", common.ErrRequestBodyTooLarge)
		return
	}
	w.WriteString(raw)
}

func (node *wildcardJSONNode) writeJSON(w *wildcardJSONWriter) {
	if !node.dirty {
		w.append(node.raw)
		return
	}
	if node.object != nil {
		w.append("{")
		first := true
		for _, key := range node.keys {
			child, exists := node.object[key]
			if !exists {
				continue
			}
			if !first {
				w.append(",")
			}
			first = false
			keyBytes, err := common.Marshal(key)
			if err != nil {
				w.err = err
				return
			}
			w.append(string(keyBytes))
			w.append(":")
			child.writeJSON(w)
			if w.err != nil {
				return
			}
		}
		w.append("}")
	} else {
		w.append("[")
		for i, child := range node.array {
			if i > 0 {
				w.append(",")
			}
			child.writeJSON(w)
			if w.err != nil {
				return
			}
		}
		w.append("]")
	}
}

func (node *wildcardJSONNode) MarshalJSON() ([]byte, error) {
	w := &wildcardJSONWriter{}
	node.writeJSON(w)
	return w.Bytes(), w.err
}

func applyWildcardOperation(data []byte, op ParamOperation, context map[string]any, contextJSON string, audit *paramOverrideAuditRecorder) ([]byte, error) {
	if !common.Valid(data) {
		return nil, fmt.Errorf("invalid JSON request body")
	}
	root := decodeWildcardJSONNode(gjson.ParseBytes(data))
	operation := &wildcardValueOperation{op: op, context: context, contextJSON: contextJSON, audit: audit}
	root, err := root.applyWildcard(splitUnescapedPathSegments(op.Path), nil, operation)
	if err != nil {
		return nil, err
	}
	if !root.dirty {
		return data, nil
	}
	result, err := common.Marshal(root)
	if err != nil {
		return nil, err
	}
	if err := checkOutboundJSONBodySize(len(result)); err != nil {
		return nil, err
	}
	return result, nil
}

func (operation *wildcardValueOperation) applyValue(raw, path string) (string, error) {
	op := operation.op
	data := []byte(`{"value":` + raw + `}`)
	var result []byte
	var err error
	switch op.Mode {
	case "set":
		result, err = sjson.SetBytes(data, "value", op.Value)
	case "prepend", "append":
		result, err = modifyValue(data, "value", op.Value, op.KeepOrigin, op.Mode == "prepend")
	case "trim_prefix", "trim_suffix":
		result, err = trimStringValue(data, "value", op.Value, op.Mode == "trim_prefix")
	case "ensure_prefix", "ensure_suffix":
		result, err = ensureStringAffix(data, "value", op.Value, op.Mode == "ensure_prefix")
	case "trim_space":
		result, err = transformStringValue(data, "value", strings.TrimSpace)
	case "to_lower":
		result, err = transformStringValue(data, "value", strings.ToLower)
	case "to_upper":
		result, err = transformStringValue(data, "value", strings.ToUpper)
	case "replace":
		result, err = replaceStringValue(data, "value", op.From, op.To)
	case "regex_replace":
		result, err = regexReplaceStringValue(data, "value", op.From, op.To)
	case "prune_objects":
		result, err = pruneObjects(data, "value", operation.context, operation.contextJSON, op.Value)
	}
	if err != nil {
		var valueErr *ParamOverrideRequestValueError
		if errors.As(err, &valueErr) {
			valueErr.Path = path
		}
		return "", err
	}
	operation.audit.recordOperation(op.Mode, path, op.From, op.To, op.Value)
	value := gjson.GetBytes(result, "value").Raw
	// Matches are disjoint. Their compact values alone cannot exceed the
	// complete body's cap; stop before retaining an unbounded expanded tree.
	operation.outputBytes += int64(len(value))
	if operation.outputBytes > maxOutboundJSONBodyBytes() {
		return "", fmt.Errorf("parameter override output: %w", common.ErrRequestBodyTooLarge)
	}
	return value, nil
}

func (node *wildcardJSONNode) applyWildcard(segments, prefix []string, operation *wildcardValueOperation) (*wildcardJSONNode, error) {
	op := operation.op
	if len(segments) == 0 {
		path := strings.Join(prefix, ".")
		if op.Mode == "prune_objects" && node == nil {
			return nil, nil
		}
		if op.Mode == "set" && op.KeepOrigin && node != nil {
			return node, nil
		}
		if op.Mode == "delete" {
			operation.audit.recordOperation(op.Mode, path, "", "", nil)
			return nil, nil
		}
		raw := "null"
		if node != nil {
			raw = node.raw
		}
		value, err := operation.applyValue(raw, path)
		if err != nil {
			return nil, err
		}
		return &wildcardJSONNode{raw: value}, nil
	}
	if node == nil {
		return nil, nil
	}
	segment := strings.TrimSpace(segments[0])
	if node.object != nil {
		keys := []string{unescapeSegment(segment)}
		if segment == "*" {
			keys = append([]string(nil), node.keys...)
			sort.Strings(keys)
		}
		for _, key := range keys {
			child, exists := node.object[key]
			if !exists && len(segments) > 1 {
				continue
			}
			next, err := child.applyWildcard(segments[1:], append(prefix, escapeSjsonLiteralKey(key)), operation)
			if err != nil {
				return nil, err
			}
			if next == nil {
				if exists {
					delete(node.object, key)
					node.dirty = true
				}
				continue
			}
			if next != child || next.dirty {
				if !exists {
					node.keys = append(node.keys, key)
				}
				node.object[key] = next
				node.dirty = true
			}
		}
	} else if node.array != nil {
		index := -1
		if segment != "*" {
			var err error
			index, err = strconv.Atoi(segment)
			if err != nil {
				return node, nil
			}
			if index < 0 {
				index += len(node.array)
			}
			if index < 0 || index >= len(node.array) {
				return node, nil
			}
		}
		kept := node.array[:0]
		for i, child := range node.array {
			next := child
			if segment == "*" || i == index {
				var err error
				next, err = child.applyWildcard(segments[1:], append(prefix, strconv.Itoa(i)), operation)
				if err != nil {
					return nil, err
				}
			}
			if next != child || (next != nil && next.dirty) {
				node.dirty = true
			}
			if next != nil {
				kept = append(kept, next)
			}
		}
		node.array = kept
	}
	return node, nil
}

func deleteValue(data []byte, path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return data, nil
	}
	return sjson.DeleteBytes(data, path)
}

func modifyValue(data []byte, path string, value any, keepOrigin, isPrepend bool) ([]byte, error) {
	current := gjson.GetBytes(data, path)
	switch {
	case current.IsArray():
		return modifyArray(data, path, value, isPrepend)
	case current.Type == gjson.String:
		return modifyString(data, path, value, isPrepend)
	case current.Type == gjson.JSON:
		return mergeObjects(data, path, value, keepOrigin)
	}
	return data, &ParamOverrideRequestValueError{Path: path, Err: fmt.Errorf("operation not supported for type: %v", current.Type)}
}

func mergeObjects(data []byte, path string, value any, keepOrigin bool) ([]byte, error) {
	current := gjson.GetBytes(data, path)
	var currentMap, newMap map[string]any

	// 解析当前值（current.Raw 是 data 的子串，避免再分配一份）
	if err := common.UnmarshalJsonStr(current.Raw, &currentMap); err != nil {
		return nil, err
	}
	// 解析新值
	switch v := value.(type) {
	case map[string]any:
		newMap = v
	default:
		jsonBytes, _ := common.Marshal(v)
		if err := common.Unmarshal(jsonBytes, &newMap); err != nil {
			return nil, err
		}
	}
	// 合并
	result := make(map[string]any)
	maps.Copy(result, currentMap)
	for k, v := range newMap {
		if !keepOrigin || result[k] == nil {
			result[k] = v
		}
	}
	return sjson.SetBytes(data, path, result)
}
