package jsplugin

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
)

const (
	maxProtocolCloneDepth = 64
	maxProtocolNodes      = 16384
)

func protocolHelpers(runtime *moejs.Runtime) map[string]any {
	return map[string]any{
		"trimmed": runtime.Function("trimmed", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := jsTrimmed(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(text), nil
		}),
		"plainObject": runtime.Function("plainObject", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			arg := moejs.Arg(args, 0)
			if isJSPlainObject(arg) {
				return arg, nil
			}
			return moejs.Null(), nil
		}),
		"isUnsafeObjectKey": runtime.Function("isUnsafeObjectKey", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			arg := moejs.Arg(args, 0)
			if arg.IsNullish() {
				return moejs.Bool(false), nil
			}
			key, err := stringValue(r, arg)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.Bool(isUnsafeJSKey(key)), nil
		}),
		"stripUnsafeKeys": runtime.Function("stripUnsafeKeys", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			budget := maxProtocolNodes
			return stripUnsafeJSValue(r, moejs.Arg(args, 0), 0, &budget)
		}),
		"cleanMultipartSeconds": runtime.Function("cleanMultipartSeconds", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			arg := moejs.Arg(args, 0)
			if !isJSPlainObject(arg) {
				return arg, nil
			}
			budget := maxProtocolNodes
			cleaned, err := stripUnsafeJSValue(r, arg, 0, &budget)
			if err != nil {
				return moejs.Undefined(), err
			}
			if !isJSPlainObject(cleaned) {
				return cleaned, nil
			}
			obj := cleaned.AsObject()
			for _, field := range []string{"seconds", "duration"} {
				key := r.KeyFromGoString(field)
				val, ok := obj.GetOwnDataValue(key)
				if ok && val.IsString() && strings.TrimSpace(val.AsString().GoString()) == "" {
					obj.Delete(r, key)
				}
			}
			return cleaned, nil
		}),
		"parseMultipartBody": runtime.Function("parseMultipartBody", 2, protocolParseMultipartBody),
		"parseResponsesInput": runtime.Function("parseResponsesInput", 2, protocolParseResponsesInput),
		"responsesVideoText": runtime.Function("responsesVideoText", 1, func(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := computeResponsesVideoText(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(text), nil
		}),
		"renderProgressEvents": runtime.Function("renderProgressEvents", 4, protocolRenderProgressEvents),
		"renderResponsesFinal": runtime.Function("renderResponsesFinal", 2, protocolRenderResponsesFinal),
		"renderVideoFinal": runtime.Function("renderVideoFinal", 2, protocolRenderVideoFinal),
		"extractArtifactData": runtime.Function("extractArtifactData", 1, protocolExtractArtifactData),
		"filePlaceholder": runtime.Function("filePlaceholder", 1, protocolFilePlaceholder),
		"headerGet": runtime.Function("headerGet", 2, protocolHeaderGet),
	}
}

func isUnsafeJSKey(key string) bool {
	return key == "__proto__" || key == "constructor" || key == "prototype"
}

func isJSPlainObject(v moejs.Value) bool {
	if !v.IsObject() {
		return false
	}
	obj := v.AsObject()
	return obj.ClassName() == "Object" && !obj.IsCallable()
}

func isJSArray(v moejs.Value) bool {
	return v.IsObject() && v.AsObject().ClassName() == "Array"
}

func jsTrimmed(r *moejs.Realm, v moejs.Value) (string, error) {
	if v.IsNullish() {
		return "", nil
	}
	if v.IsString() {
		return strings.TrimSpace(v.AsString().GoString()), nil
	}
	if v.IsBool() {
		if !v.AsBool() {
			return "", nil
		}
		return "true", nil
	}
	if v.IsNumber() {
		n := v.AsNumber()
		if n == 0 || math.IsNaN(n) {
			return "", nil
		}
	}
	if v.IsSymbol() {
		return "", nil
	}
	s, err := r.ToString(v)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(s.GoString()), nil
}

func stripUnsafeJSValue(r *moejs.Realm, v moejs.Value, depth int, budget *int) (moejs.Value, error) {
	if depth > maxProtocolCloneDepth {
		return moejs.Undefined(), fmt.Errorf("object exceeds maximum nesting depth")
	}
	if !v.IsObject() {
		return v, nil
	}
	obj := v.AsObject()
	if obj.ClassName() == "Array" {
		length, err := r.LengthOfArrayLike(obj)
		if err != nil {
			return moejs.Undefined(), err
		}
		if length > int64(*budget) {
			return moejs.Undefined(), fmt.Errorf("array exceeds maximum size")
		}
		*budget -= int(length)
		items := make([]moejs.Value, int(length))
		for i := 0; i < int(length); i++ {
			elem, err := obj.GetProp(r, jsengine.IndexKey(uint32(i)))
			if err != nil {
				return moejs.Undefined(), err
			}
			cleaned, err := stripUnsafeJSValue(r, elem, depth+1, budget)
			if err != nil {
				return moejs.Undefined(), err
			}
			items[i] = cleaned
		}
		return r.FromGo(r.NewArrayFromSlice(items))
	}
	if obj.ClassName() != "Object" || obj.IsCallable() {
		return v, nil
	}
	keys, err := r.EnumerableOwnKeys(obj)
	if err != nil {
		return moejs.Undefined(), err
	}
	if len(keys) > *budget {
		return moejs.Undefined(), fmt.Errorf("object exceeds maximum size")
	}
	*budget -= len(keys)
	out := r.NewObject()
	for _, key := range keys {
		name := key.GoString()
		if isUnsafeJSKey(name) {
			continue
		}
		val, err := obj.GetProp(r, key)
		if err != nil {
			return moejs.Undefined(), err
		}
		cleaned, err := stripUnsafeJSValue(r, val, depth+1, budget)
		if err != nil {
			return moejs.Undefined(), err
		}
		if err := out.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), cleaned); err != nil {
			return moejs.Undefined(), err
		}
	}
	return r.FromGo(out)
}

func getPropOrUndefined(r *moejs.Realm, obj *jsengine.Object, name string) (moejs.Value, error) {
	if obj == nil {
		return moejs.Undefined(), nil
	}
	return obj.GetProp(r, r.KeyFromGoString(name))
}

func goStringSetFromOpt(r *moejs.Realm, opts *jsengine.Object, name string) (map[string]struct{}, bool, error) {
	if opts == nil {
		return nil, false, nil
	}
	val, err := getPropOrUndefined(r, opts, name)
	if err != nil || val.IsNullish() {
		return nil, false, err
	}
	if !isJSArray(val) {
		return nil, false, nil
	}
	arr := val.AsObject()
	length, err := r.LengthOfArrayLike(arr)
	if err != nil {
		return nil, false, err
	}
	set := make(map[string]struct{}, length)
	for i := 0; i < int(length); i++ {
		elem, err := arr.GetProp(r, jsengine.IndexKey(uint32(i)))
		if err != nil {
			return nil, false, err
		}
		s, err := stringValue(r, elem)
		if err != nil {
			return nil, false, err
		}
		set[s] = struct{}{}
	}
	return set, true, nil
}

func goStringSliceFromOpt(r *moejs.Realm, opts *jsengine.Object, name string) ([]string, bool, error) {
	if opts == nil {
		return nil, false, nil
	}
	val, err := getPropOrUndefined(r, opts, name)
	if err != nil || val.IsNullish() {
		return nil, false, err
	}
	if !isJSArray(val) {
		return nil, false, nil
	}
	arr := val.AsObject()
	length, err := r.LengthOfArrayLike(arr)
	if err != nil {
		return nil, false, err
	}
	out := make([]string, 0, length)
	for i := 0; i < int(length); i++ {
		elem, err := arr.GetProp(r, jsengine.IndexKey(uint32(i)))
		if err != nil {
			return nil, false, err
		}
		s, err := stringValue(r, elem)
		if err != nil {
			return nil, false, err
		}
		out = append(out, s)
	}
	return out, true, nil
}

func jsTruthy(v moejs.Value) bool {
	if v.IsNullish() {
		return false
	}
	if v.IsBool() {
		return v.AsBool()
	}
	if v.IsNumber() {
		n := v.AsNumber()
		return n != 0 && !math.IsNaN(n)
	}
	if v.IsString() {
		return v.AsString().GoString() != ""
	}
	return true
}

func jsFloat(r *moejs.Realm, n float64) moejs.Value {
	v, _ := r.FromGo(n)
	return v
}

func goBoolOpt(r *moejs.Realm, opts *jsengine.Object, name string, fallback bool) (bool, error) {
	if opts == nil {
		return fallback, nil
	}
	val, err := getPropOrUndefined(r, opts, name)
	if err != nil || val.IsNullish() {
		return fallback, err
	}
	return jsTruthy(val), nil
}

func goStringOpt(r *moejs.Realm, opts *jsengine.Object, name, fallback string) (string, error) {
	if opts == nil {
		return fallback, nil
	}
	val, err := getPropOrUndefined(r, opts, name)
	if err != nil || val.IsNullish() {
		return fallback, err
	}
	return stringValue(r, val)
}

func goIntOpt(r *moejs.Realm, opts *jsengine.Object, name string, fallback int) (int, error) {
	if opts == nil {
		return fallback, nil
	}
	val, err := getPropOrUndefined(r, opts, name)
	if err != nil || val.IsNullish() {
		return fallback, err
	}
	n, err := r.ToNumber(val)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return fallback, err
	}
	return int(n), nil
}

func stripUnsafeGoValue(v any, depth int) (any, error) {
	if depth > maxProtocolCloneDepth {
		return nil, fmt.Errorf("JSON value exceeds maximum nesting depth")
	}
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			if isUnsafeJSKey(k) {
				continue
			}
			clean, err := stripUnsafeGoValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = clean
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			clean, err := stripUnsafeGoValue(item, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = clean
		}
		return out, nil
	default:
		return v, nil
	}
}

func protocolParseMultipartBody(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	bodyVal := moejs.Arg(args, 0)
	optsVal := moejs.Arg(args, 1)
	var opts *jsengine.Object
	if isJSPlainObject(optsVal) {
		opts = optsVal.AsObject()
	}

	if !isJSPlainObject(bodyVal) {
		return moejs.Undefined(), fmt.Errorf("JSON or multipart body required")
	}
	bodyObj := bodyVal.AsObject()
	kindVal, err := getPropOrUndefined(r, bodyObj, "kind")
	if err != nil {
		return moejs.Undefined(), err
	}
	kind, err := stringValue(r, kindVal)
	if err != nil {
		return moejs.Undefined(), err
	}
	if kind != "json" && kind != "multipart" {
		return moejs.Undefined(), fmt.Errorf("JSON or multipart body required")
	}

	cleanEmptySeconds, err := goBoolOpt(r, opts, "cleanEmptySeconds", true)
	if err != nil {
		return moejs.Undefined(), err
	}
	validateMetadataObj, err := goBoolOpt(r, opts, "validateMetadataObject", true)
	if err != nil {
		return moejs.Undefined(), err
	}
	jsonObjErrMsg, err := goStringOpt(r, opts, "jsonObjectError", "JSON object required")
	if err != nil {
		return moejs.Undefined(), err
	}

	var reqObj *jsengine.Object
	filesOut := make([]moejs.Value, 0)

	if kind == "json" {
		rawVal, err := getPropOrUndefined(r, bodyObj, "value")
		if err != nil {
			return moejs.Undefined(), err
		}
		if !isJSPlainObject(rawVal) {
			return moejs.Undefined(), fmt.Errorf("%s", jsonObjErrMsg)
		}
		budget := maxProtocolNodes
		cleaned, err := stripUnsafeJSValue(r, rawVal, 0, &budget)
		if err != nil {
			return moejs.Undefined(), err
		}
		reqObj = cleaned.AsObject()
		if validateMetadataObj {
			if metaVal, ok := reqObj.GetOwnDataValue(r.KeyFromGoString("metadata")); ok && !metaVal.IsUndefined() {
				if !isJSPlainObject(metaVal) {
					return moejs.Undefined(), fmt.Errorf("metadata must be an object")
				}
			}
		}
		if cleanEmptySeconds {
			for _, field := range []string{"seconds", "duration"} {
				key := r.KeyFromGoString(field)
				if val, ok := reqObj.GetOwnDataValue(key); ok && val.IsString() && strings.TrimSpace(val.AsString().GoString()) == "" {
					reqObj.Delete(r, key)
				}
			}
		}
	} else {
		arrayFields, _, err := goStringSetFromOpt(r, opts, "arrayFields")
		if err != nil {
			return moejs.Undefined(), err
		}
		jsonFields, hasJSONFields, err := goStringSetFromOpt(r, opts, "jsonFields")
		if err != nil {
			return moejs.Undefined(), err
		}
		if !hasJSONFields {
			jsonFields = map[string]struct{}{"metadata": {}}
		}
		jsonAnyFields, _, err := goStringSetFromOpt(r, opts, "jsonAnyFields")
		if err != nil {
			return moejs.Undefined(), err
		}
		numberFields, _, err := goStringSetFromOpt(r, opts, "numberFields")
		if err != nil {
			return moejs.Undefined(), err
		}
		booleanFields, _, err := goStringSetFromOpt(r, opts, "booleanFields")
		if err != nil {
			return moejs.Undefined(), err
		}

		reqObj = r.NewObject()
		fieldsVal, err := getPropOrUndefined(r, bodyObj, "fields")
		if err != nil {
			return moejs.Undefined(), err
		}
		if isJSPlainObject(fieldsVal) {
			fieldsObj := fieldsVal.AsObject()
			keys, err := r.EnumerableOwnKeys(fieldsObj)
			if err != nil {
				return moejs.Undefined(), err
			}
			for _, key := range keys {
				name := key.GoString()
				if isUnsafeJSKey(name) {
					continue
				}
				vals, err := fieldsObj.GetProp(r, key)
				if err != nil {
					return moejs.Undefined(), err
				}
				if !isJSArray(vals) {
					continue
				}
				arr := vals.AsObject()
				length, err := r.LengthOfArrayLike(arr)
				if err != nil {
					return moejs.Undefined(), err
				}
				if _, isArr := arrayFields[name]; isArr {
					items := make([]moejs.Value, int(length))
					for i := 0; i < int(length); i++ {
						elem, err := arr.GetProp(r, jsengine.IndexKey(uint32(i)))
						if err != nil {
							return moejs.Undefined(), err
						}
						items[i] = elem
					}
					arrVal, err := r.FromGo(r.NewArrayFromSlice(items))
					if err != nil {
						return moejs.Undefined(), err
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), arrVal); err != nil {
						return moejs.Undefined(), err
					}
					continue
				}
				if length > 1 {
					return moejs.Undefined(), fmt.Errorf("%s must be provided once", name)
				}
				if length == 0 {
					continue
				}
				firstVal, err := arr.GetProp(r, jsengine.IndexKey(0))
				if err != nil {
					return moejs.Undefined(), err
				}
				firstStr, err := stringValue(r, firstVal)
				if err != nil {
					return moejs.Undefined(), err
				}
				if cleanEmptySeconds && (name == "seconds" || name == "duration") && strings.TrimSpace(firstStr) == "" {
					continue
				}
				if _, isJSON := jsonFields[name]; isJSON {
					var parsed any
					if err := json.Unmarshal([]byte(firstStr), &parsed); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON object string", name)
					}
					if _, isMap := parsed.(map[string]any); !isMap {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON object string", name)
					}
					cleaned, err := stripUnsafeGoValue(parsed, 0)
					if err != nil {
						return moejs.Undefined(), err
					}
					jsVal, err := r.FromGo(cleaned)
					if err != nil {
						return moejs.Undefined(), err
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), jsVal); err != nil {
						return moejs.Undefined(), err
					}
					continue
				}
				if _, isJSONAny := jsonAnyFields[name]; isJSONAny {
					var parsed any
					if err := json.Unmarshal([]byte(firstStr), &parsed); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON string", name)
					}
					cleaned, err := stripUnsafeGoValue(parsed, 0)
					if err != nil {
						return moejs.Undefined(), err
					}
					jsVal, err := r.FromGo(cleaned)
					if err != nil {
						return moejs.Undefined(), err
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), jsVal); err != nil {
						return moejs.Undefined(), err
					}
					continue
				}
				if _, isNum := numberFields[name]; isNum {
					if strings.TrimSpace(firstStr) == "" {
						continue
					}
					num, err := r.ToNumber(firstVal)
					if err != nil {
						return moejs.Undefined(), err
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), jsFloat(r, num)); err != nil {
						return moejs.Undefined(), err
					}
					continue
				}
				if _, isBool := booleanFields[name]; isBool {
					if firstStr != "true" && firstStr != "false" {
						return moejs.Undefined(), fmt.Errorf("%s must be true or false", name)
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), moejs.Bool(firstStr == "true")); err != nil {
						return moejs.Undefined(), err
					}
					continue
				}
				if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), firstVal); err != nil {
					return moejs.Undefined(), err
				}
			}
		}

		// Optional file validation when configured via options.
		filesVal, err := getPropOrUndefined(r, bodyObj, "files")
		if err != nil {
			return moejs.Undefined(), err
		}
		if isJSArray(filesVal) {
			filesArr := filesVal.AsObject()
			length, err := r.LengthOfArrayLike(filesArr)
			if err != nil {
				return moejs.Undefined(), err
			}
			allowFilesVal, err := getPropOrUndefined(r, opts, "allowFiles")
			if err != nil {
				return moejs.Undefined(), err
			}
			filesNotAllowedMsg, err := goStringOpt(r, opts, "filesNotAllowedMessage", "file uploads are not supported")
			if err != nil {
				return moejs.Undefined(), err
			}
			if allowFilesVal.IsBool() && !allowFilesVal.AsBool() && length > 0 {
				return moejs.Undefined(), fmt.Errorf("%s", filesNotAllowedMsg)
			}
			allowedFileFields, hasAllowedFields, err := goStringSetFromOpt(r, opts, "allowedFileFields")
			if err != nil {
				return moejs.Undefined(), err
			}
			maxFiles, err := goIntOpt(r, opts, "maxFiles", 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			allowedMimes, hasAllowedMimes, err := goStringSliceFromOpt(r, opts, "allowedFileMimeTypes")
			if err != nil {
				return moejs.Undefined(), err
			}
			fieldCounts := make(map[string]int)
			for i := 0; i < int(length); i++ {
				fileVal, err := filesArr.GetProp(r, jsengine.IndexKey(uint32(i)))
				if err != nil {
					return moejs.Undefined(), err
				}
				if !isJSPlainObject(fileVal) {
					continue
				}
				fileObj := fileVal.AsObject()
				fieldVal, err := getPropOrUndefined(r, fileObj, "field")
				if err != nil {
					return moejs.Undefined(), err
				}
				fieldName, err := stringValue(r, fieldVal)
				if err != nil {
					return moejs.Undefined(), err
				}
				if hasAllowedFields {
					if _, ok := allowedFileFields[fieldName]; !ok {
						return moejs.Undefined(), fmt.Errorf("unexpected file field: %s", fieldName)
					}
				}
				fieldCounts[fieldName]++
				if maxFiles > 0 && fieldCounts[fieldName] > maxFiles {
					if maxFiles == 1 {
						return moejs.Undefined(), fmt.Errorf("%s must be provided once", fieldName)
					}
					return moejs.Undefined(), fmt.Errorf("%s accepts at most %d files", fieldName, maxFiles)
				}
				if hasAllowedMimes {
					mimeVal, err := getPropOrUndefined(r, fileObj, "mimeType")
					if err != nil {
						return moejs.Undefined(), err
					}
					mimeStr, err := stringValue(r, mimeVal)
					if err != nil {
						return moejs.Undefined(), err
					}
					mimeLower := strings.ToLower(strings.TrimSpace(mimeStr))
					matched := false
					for _, allowed := range allowedMimes {
						if mimeLower == strings.ToLower(allowed) {
							matched = true
							break
						}
					}
					if !matched {
						return moejs.Undefined(), fmt.Errorf("%s must be %s", fieldName, strings.Join(allowedMimes, " or "))
					}
				}
				filesOut = append(filesOut, fileVal)
			}
		}
	}

	result := r.NewObject()
	reqVal, err := r.FromGo(reqObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	filesArrVal, err := r.FromGo(r.NewArrayFromSlice(filesOut))
	if err != nil {
		return moejs.Undefined(), err
	}
	if err := result.CreateDataPropertyOrThrow(r, r.KeyFromGoString("req"), reqVal); err != nil {
		return moejs.Undefined(), err
	}
	if err := result.CreateDataPropertyOrThrow(r, r.KeyFromGoString("files"), filesArrVal); err != nil {
		return moejs.Undefined(), err
	}
	if err := result.CreateDataPropertyOrThrow(r, r.KeyFromGoString("kind"), moejs.String(kind)); err != nil {
		return moejs.Undefined(), err
	}
	return r.FromGo(result)
}

func protocolParseResponsesInput(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	reqArg := moejs.Arg(args, 0)
	optsArg := moejs.Arg(args, 1)
	var opts *jsengine.Object
	if isJSPlainObject(optsArg) {
		opts = optsArg.AsObject()
	}
	allowImages, err := goBoolOpt(r, opts, "allowImages", true)
	if err != nil {
		return moejs.Undefined(), err
	}
	imageUnsupportedMsg, err := goStringOpt(r, opts, "imageUnsupportedMessage", "image input is not supported")
	if err != nil {
		return moejs.Undefined(), err
	}

	input := reqArg
	if isJSPlainObject(reqArg) {
		input, err = getPropOrUndefined(r, reqArg.AsObject(), "input")
		if err != nil {
			return moejs.Undefined(), err
		}
	}
	if !input.IsUndefined() && !input.IsString() && !isJSArray(input) {
		return moejs.Undefined(), fmt.Errorf("input must be a string or array")
	}

	texts := make([]string, 0)
	images := make([]moejs.Value, 0)

	if input.IsString() {
		raw := input.AsString().GoString()
		if strings.TrimSpace(raw) != "" {
			texts = append(texts, raw)
		}
	} else if isJSArray(input) {
		inputArr := input.AsObject()
		length, err := r.LengthOfArrayLike(inputArr)
		if err != nil {
			return moejs.Undefined(), err
		}
		for i := 0; i < int(length); i++ {
			item, err := inputArr.GetProp(r, jsengine.IndexKey(uint32(i)))
			if err != nil {
				return moejs.Undefined(), err
			}
			if item.IsString() {
				raw := item.AsString().GoString()
				if strings.TrimSpace(raw) != "" {
					texts = append(texts, raw)
				}
				continue
			}
			if !isJSPlainObject(item) {
				continue
			}
			itemObj := item.AsObject()
			contentVal, err := getPropOrUndefined(r, itemObj, "content")
			if err != nil {
				return moejs.Undefined(), err
			}
			var parts []moejs.Value
			if contentVal.IsUndefined() {
				parts = []moejs.Value{item}
			} else if isJSArray(contentVal) {
				cArr := contentVal.AsObject()
				cLen, err := r.LengthOfArrayLike(cArr)
				if err != nil {
					return moejs.Undefined(), err
				}
				parts = make([]moejs.Value, int(cLen))
				for j := 0; j < int(cLen); j++ {
					part, err := cArr.GetProp(r, jsengine.IndexKey(uint32(j)))
					if err != nil {
						return moejs.Undefined(), err
					}
					parts[j] = part
				}
			} else {
				parts = []moejs.Value{contentVal}
			}
			for _, part := range parts {
				if part.IsString() {
					raw := part.AsString().GoString()
					if strings.TrimSpace(raw) != "" {
						texts = append(texts, raw)
					}
					continue
				}
				if !isJSPlainObject(part) {
					continue
				}
				partObj := part.AsObject()
				typeVal, err := getPropOrUndefined(r, partObj, "type")
				if err != nil {
					return moejs.Undefined(), err
				}
				partType, err := stringValue(r, typeVal)
				if err != nil {
					return moejs.Undefined(), err
				}
				if partType == "input_text" || partType == "text" {
					textVal, err := getPropOrUndefined(r, partObj, "text")
					if err != nil {
						return moejs.Undefined(), err
					}
					if textVal.IsString() {
						raw := textVal.AsString().GoString()
						if strings.TrimSpace(raw) != "" {
							texts = append(texts, raw)
						}
					}
				}
				if partType == "input_image" || partType == "image_url" {
					if !allowImages {
						return moejs.Undefined(), fmt.Errorf("%s", imageUnsupportedMsg)
					}
					imgVal, err := getPropOrUndefined(r, partObj, "image_url")
					if err != nil {
						return moejs.Undefined(), err
					}
					if imgVal.IsObject() {
						imgVal, err = getPropOrUndefined(r, imgVal.AsObject(), "url")
						if err != nil {
							return moejs.Undefined(), err
						}
					}
					imgStr, err := jsTrimmed(r, imgVal)
					if err != nil {
						return moejs.Undefined(), err
					}
					if imgStr != "" {
						images = append(images, moejs.String(imgStr))
					}
				}
			}
		}
	}

	out := r.NewObject()
	imagesArrVal, err := r.FromGo(r.NewArrayFromSlice(images))
	if err != nil {
		return moejs.Undefined(), err
	}
	if err := out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("prompt"), moejs.String(strings.Join(texts, "\n"))); err != nil {
		return moejs.Undefined(), err
	}
	if err := out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("images"), imagesArrVal); err != nil {
		return moejs.Undefined(), err
	}
	return r.FromGo(out)
}

func computeResponsesVideoText(r *moejs.Realm, ctxVal moejs.Value) (string, error) {
	var urlStr string
	if ctxVal.IsObject() {
		artifactsVal, err := getPropOrUndefined(r, ctxVal.AsObject(), "artifacts")
		if err != nil {
			return "", err
		}
		if artifactsVal.IsObject() {
			videoVal, err := getPropOrUndefined(r, artifactsVal.AsObject(), "video")
			if err != nil {
				return "", err
			}
			if videoVal.IsObject() {
				uVal, err := getPropOrUndefined(r, videoVal.AsObject(), "url")
				if err != nil {
					return "", err
				}
				urlStr, err = jsTrimmed(r, uVal)
				if err != nil {
					return "", err
				}
			}
		}
	}
	if urlStr == "" {
		return "", fmt.Errorf("video artifact is unavailable")
	}
	replacer := strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
	return `<video controls src="` + replacer.Replace(urlStr) + `"></video>`, nil
}

func parseProgressPercent(r *moejs.Realm, val moejs.Value) (float64, bool, error) {
	if val.IsNullish() {
		return 0, false, nil
	}
	text, err := stringValue(r, val)
	if err != nil {
		return 0, false, err
	}
	cleaned := strings.TrimSpace(strings.ReplaceAll(text, "%", ""))
	if cleaned == "" {
		return 0, false, nil
	}
	n, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 100 {
		return 0, false, nil
	}
	return n, true, nil
}

func protocolRenderProgressEvents(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	ctxVal := moejs.Arg(args, 0)
	taskVal := moejs.Arg(args, 1)
	prevVal := moejs.Arg(args, 2)
	optsVal := moejs.Arg(args, 3)

	var opts *jsengine.Object
	if isJSPlainObject(optsVal) {
		opts = optsVal.AsObject()
	}

	statusStr := "UNKNOWN"
	var progressVal moejs.Value = moejs.Undefined()
	var failReasonStr string
	if taskVal.IsObject() {
		taskObj := taskVal.AsObject()
		if sv, err := getPropOrUndefined(r, taskObj, "status"); err != nil {
			return moejs.Undefined(), err
		} else if !sv.IsNullish() {
			s, err := stringValue(r, sv)
			if err != nil {
				return moejs.Undefined(), err
			}
			if s != "" {
				statusStr = strings.ToUpper(s)
			}
		}
		var err error
		if progressVal, err = getPropOrUndefined(r, taskObj, "progress"); err != nil {
			return moejs.Undefined(), err
		}
		if fv, err := getPropOrUndefined(r, taskObj, "fail_reason"); err != nil {
			return moejs.Undefined(), err
		} else if !fv.IsNullish() {
			failReasonStr, err = stringValue(r, fv)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
	}

	progressNum, hasProgress, err := parseProgressPercent(r, progressVal)
	if err != nil {
		return moejs.Undefined(), err
	}
	stateObj := r.NewObject()
	if err := stateObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("status"), moejs.String(statusStr)); err != nil {
		return moejs.Undefined(), err
	}
	if hasProgress {
		if err := stateObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("progress"), jsFloat(r, progressNum)); err != nil {
			return moejs.Undefined(), err
		}
	} else {
		if err := stateObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("progress"), moejs.Null()); err != nil {
			return moejs.Undefined(), err
		}
	}
	stateJS, err := r.FromGo(stateObj)
	if err != nil {
		return moejs.Undefined(), err
	}

	var prevStatus string
	var prevHasProgress bool
	var prevProgressNum float64
	hasPrev := prevVal.IsObject()
	if hasPrev {
		prevObj := prevVal.AsObject()
		if pv, err := getPropOrUndefined(r, prevObj, "status"); err == nil && !pv.IsNullish() {
			prevStatus, _ = stringValue(r, pv)
		}
		if pp, err := getPropOrUndefined(r, prevObj, "progress"); err == nil && pp.IsNumber() {
			prevHasProgress = true
			prevProgressNum = pp.AsNumber()
		}
	}

	makeResult := func(events []moejs.Value, done bool) (moejs.Value, error) {
		res := r.NewObject()
		evArr, err := r.FromGo(r.NewArrayFromSlice(events))
		if err != nil {
			return moejs.Undefined(), err
		}
		if err := res.CreateDataPropertyOrThrow(r, r.KeyFromGoString("events"), evArr); err != nil {
			return moejs.Undefined(), err
		}
		if err := res.CreateDataPropertyOrThrow(r, r.KeyFromGoString("state"), stateJS); err != nil {
			return moejs.Undefined(), err
		}
		if err := res.CreateDataPropertyOrThrow(r, r.KeyFromGoString("done"), moejs.Bool(done)); err != nil {
			return moejs.Undefined(), err
		}
		return r.FromGo(res)
	}

	if statusStr == "SUCCESS" {
		outputTextVal, err := getPropOrUndefined(r, opts, "outputText")
		if err != nil {
			return moejs.Undefined(), err
		}
		var text string
		switch {
		case outputTextVal.IsObject() && outputTextVal.AsObject().IsCallable():
			called, callErr := r.Call(outputTextVal, moejs.Undefined(), []moejs.Value{ctxVal, taskVal})
			if callErr != nil {
				return moejs.Undefined(), callErr
			}
			text, err = stringValue(r, called)
			if err != nil {
				return moejs.Undefined(), err
			}
		case !outputTextVal.IsNullish():
			text, err = stringValue(r, outputTextVal)
			if err != nil {
				return moejs.Undefined(), err
			}
		default:
			text, err = computeResponsesVideoText(r, ctxVal)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
		omitEmpty, err := goBoolOpt(r, opts, "omitEmptyOutput", false)
		if err != nil {
			return moejs.Undefined(), err
		}
		if (hasPrev && prevStatus == statusStr) || (omitEmpty && text == "") {
			return makeResult([]moejs.Value{}, true)
		}
		ev := r.NewObject()
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("type"), moejs.String("output"))
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("data"), moejs.String(text))
		evVal, err := r.FromGo(ev)
		if err != nil {
			return moejs.Undefined(), err
		}
		return makeResult([]moejs.Value{evVal}, true)
	}

	if statusStr == "FAILURE" {
		useFailReason, err := goBoolOpt(r, opts, "useTaskFailReason", true)
		if err != nil {
			return moejs.Undefined(), err
		}
		defaultErrMsg, err := goStringOpt(r, opts, "defaultErrorMessage", "task failed")
		if err != nil {
			return moejs.Undefined(), err
		}
		msg := defaultErrMsg
		if useFailReason && failReasonStr != "" {
			msg = failReasonStr
		}
		ev := r.NewObject()
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("type"), moejs.String("error"))
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("code"), moejs.String("task_failed"))
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("message"), moejs.String(msg))
		evVal, err := r.FromGo(ev)
		if err != nil {
			return moejs.Undefined(), err
		}
		return makeResult([]moejs.Value{evVal}, true)
	}

	sameProgress := hasProgress == prevHasProgress && (!hasProgress || progressNum == prevProgressNum)
	if hasPrev && prevStatus == statusStr && sameProgress {
		return makeResult([]moejs.Value{}, false)
	}
	ev := r.NewObject()
	_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("type"), moejs.String("progress"))
	_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("message"), moejs.String(strings.ToLower(statusStr)))
	if hasProgress {
		_ = ev.CreateDataPropertyOrThrow(r, r.KeyFromGoString("progress"), jsFloat(r, progressNum))
	}
	evVal, err := r.FromGo(ev)
	if err != nil {
		return moejs.Undefined(), err
	}
	return makeResult([]moejs.Value{evVal}, false)
}

func protocolRenderResponsesFinal(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	text, err := stringValue(r, moejs.Arg(args, 0))
	if err != nil {
		return moejs.Undefined(), err
	}
	metaArg := moejs.Arg(args, 1)
	var metadataVal moejs.Value
	if metaArg.IsString() {
		metaObj := r.NewObject()
		if err := metaObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("vendor"), metaArg); err != nil {
			return moejs.Undefined(), err
		}
		metadataVal, err = r.FromGo(metaObj)
		if err != nil {
			return moejs.Undefined(), err
		}
	} else if isJSPlainObject(metaArg) {
		budget := maxProtocolNodes
		metadataVal, err = stripUnsafeJSValue(r, metaArg, 0, &budget)
		if err != nil {
			return moejs.Undefined(), err
		}
	} else {
		metadataVal, err = r.FromGo(r.NewObject())
		if err != nil {
			return moejs.Undefined(), err
		}
	}

	emptyAnn, err := r.FromGo(r.NewArray())
	if err != nil {
		return moejs.Undefined(), err
	}
	emptyLogprobs, err := r.FromGo(r.NewArray())
	if err != nil {
		return moejs.Undefined(), err
	}
	partObj := r.NewObject()
	_ = partObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("type"), moejs.String("output_text"))
	_ = partObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("text"), moejs.String(text))
	_ = partObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("annotations"), emptyAnn)
	_ = partObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("logprobs"), emptyLogprobs)
	partVal, err := r.FromGo(partObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	contentArr, err := r.FromGo(r.NewArray(partVal))
	if err != nil {
		return moejs.Undefined(), err
	}
	msgObj := r.NewObject()
	_ = msgObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("type"), moejs.String("message"))
	_ = msgObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("status"), moejs.String("completed"))
	_ = msgObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("role"), moejs.String("assistant"))
	_ = msgObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString("content"), contentArr)
	msgVal, err := r.FromGo(msgObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	outputArr, err := r.FromGo(r.NewArray(msgVal))
	if err != nil {
		return moejs.Undefined(), err
	}
	res := r.NewObject()
	_ = res.CreateDataPropertyOrThrow(r, r.KeyFromGoString("output"), outputArr)
	_ = res.CreateDataPropertyOrThrow(r, r.KeyFromGoString("metadata"), metadataVal)
	return r.FromGo(res)
}

var standardVideoStatusMap = map[string]string{
	"NOT_START":   "queued",
	"SUBMITTED":   "queued",
	"QUEUED":      "queued",
	"IN_PROGRESS": "in_progress",
	"SUCCESS":     "completed",
	"FAILURE":     "failed",
}

func protocolRenderVideoFinal(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	taskVal := moejs.Arg(args, 0)
	optsVal := moejs.Arg(args, 1)
	var taskObj, optsObj *jsengine.Object
	if taskVal.IsObject() {
		taskObj = taskVal.AsObject()
	}
	if isJSPlainObject(optsVal) {
		optsObj = optsVal.AsObject()
	}

	taskIDVal, err := getPropOrUndefined(r, taskObj, "task_id")
	if err != nil {
		return moejs.Undefined(), err
	}
	rawStatusVal, err := getPropOrUndefined(r, taskObj, "status")
	if err != nil {
		return moejs.Undefined(), err
	}
	rawStatus, err := stringValue(r, rawStatusVal)
	if err != nil {
		return moejs.Undefined(), err
	}
	status := standardVideoStatusMap[rawStatus]
	if status == "" {
		status = "unknown"
	}
	if overrideStatus, err := goStringOpt(r, optsObj, "status", ""); err != nil {
		return moejs.Undefined(), err
	} else if overrideStatus != "" {
		status = overrideStatus
	}

	model := ""
	if explicitModel, err := getPropOrUndefined(r, optsObj, "model"); err != nil {
		return moejs.Undefined(), err
	} else if !explicitModel.IsUndefined() {
		model, err = stringValue(r, explicitModel)
		if err != nil {
			return moejs.Undefined(), err
		}
	} else if useOrigin, err := goBoolOpt(r, optsObj, "useOriginModel", false); err != nil {
		return moejs.Undefined(), err
	} else if useOrigin {
		defaultModel, err := goStringOpt(r, optsObj, "defaultModel", "")
		if err != nil {
			return moejs.Undefined(), err
		}
		if propsVal, err := getPropOrUndefined(r, taskObj, "properties"); err == nil && propsVal.IsObject() {
			if nameVal, err := getPropOrUndefined(r, propsVal.AsObject(), "origin_model_name"); err == nil && !nameVal.IsNullish() {
				model, _ = stringValue(r, nameVal)
			}
		}
		if model == "" {
			model = defaultModel
		}
	}

	progressRawVal, err := getPropOrUndefined(r, taskObj, "progress")
	if err != nil {
		return moejs.Undefined(), err
	}
	progressStr := "0"
	if !progressRawVal.IsNullish() {
		if s, err := stringValue(r, progressRawVal); err == nil && s != "" {
			progressStr = s
		}
	}
	progressNum, err := r.ToNumber(moejs.String(strings.ReplaceAll(progressStr, "%", "")))
	if err != nil {
		return moejs.Undefined(), err
	}

	createdAtVal, err := getPropOrUndefined(r, optsObj, "createdAt")
	if err != nil {
		return moejs.Undefined(), err
	}
	if createdAtVal.IsUndefined() {
		createdAtVal, err = getPropOrUndefined(r, taskObj, "created_at")
		if err != nil {
			return moejs.Undefined(), err
		}
	}

	out := r.NewObject()
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("id"), taskIDVal)
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("object"), moejs.String("video"))
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("model"), moejs.String(model))
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("status"), moejs.String(status))
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("progress"), jsFloat(r, progressNum))
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("created_at"), createdAtVal)

	alwaysCompletedAt, err := goBoolOpt(r, optsObj, "alwaysIncludeCompletedAt", false)
	if err != nil {
		return moejs.Undefined(), err
	}
	completedAtVal, err := getPropOrUndefined(r, optsObj, "completedAt")
	if err != nil {
		return moejs.Undefined(), err
	}
	if completedAtVal.IsUndefined() {
		updatedVal, err := getPropOrUndefined(r, taskObj, "updated_at")
		if err != nil {
			return moejs.Undefined(), err
		}
		if alwaysCompletedAt || jsTruthy(updatedVal) {
			_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("completed_at"), updatedVal)
		}
	} else if jsTruthy(completedAtVal) || alwaysCompletedAt {
		_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("completed_at"), completedAtVal)
	}

	if secondsVal, err := getPropOrUndefined(r, optsObj, "seconds"); err != nil {
		return moejs.Undefined(), err
	} else if !secondsVal.IsNullish() {
		_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("seconds"), secondsVal)
	}

	if errVal, err := getPropOrUndefined(r, optsObj, "error"); err != nil {
		return moejs.Undefined(), err
	} else if isJSPlainObject(errVal) {
		_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("error"), errVal)
	}
	return r.FromGo(out)
}

func protocolExtractArtifactData(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	ctxVal := moejs.Arg(args, 0)
	if !ctxVal.IsObject() {
		return r.FromGo(r.NewObject())
	}
	dataVal, err := getPropOrUndefined(r, ctxVal.AsObject(), "data")
	if err != nil {
		return moejs.Undefined(), err
	}
	if !dataVal.IsObject() {
		return r.FromGo(r.NewObject())
	}
	dataObj := dataVal.AsObject()
	innerVal, err := getPropOrUndefined(r, dataObj, "data")
	if err != nil {
		return moejs.Undefined(), err
	}
	if innerVal.IsObject() {
		innerObj := innerVal.AsObject()
		taskIDVal, err := getPropOrUndefined(r, innerObj, "task_id")
		if err != nil {
			return moejs.Undefined(), err
		}
		hasNestedData, err := r.HasOwn(innerObj, r.KeyFromGoString("data"))
		if err != nil {
			return moejs.Undefined(), err
		}
		if jsTruthy(taskIDVal) && hasNestedData {
			nested, err := getPropOrUndefined(r, innerObj, "data")
			if err != nil {
				return moejs.Undefined(), err
			}
			if nested.IsObject() {
				return nested, nil
			}
			return r.FromGo(r.NewObject())
		}
	}
	return dataVal, nil
}

func protocolFilePlaceholder(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	image := moejs.Arg(args, 0)
	if !isJSPlainObject(image) {
		return image, nil
	}
	obj := image.AsObject()
	refVal, err := getPropOrUndefined(r, obj, "__fileRef")
	if err != nil {
		return moejs.Undefined(), err
	}
	if !jsTruthy(refVal) {
		return image, nil
	}
	encVal, err := getPropOrUndefined(r, obj, "encoding")
	if err != nil {
		return moejs.Undefined(), err
	}
	out := r.NewObject()
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("__fileRef"), refVal)
	_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("encoding"), encVal)
	if mimeVal, err := getPropOrUndefined(r, obj, "mimeType"); err != nil {
		return moejs.Undefined(), err
	} else if jsTruthy(mimeVal) {
		_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("mimeType"), mimeVal)
	}
	if maxVal, err := getPropOrUndefined(r, obj, "maxBytes"); err != nil {
		return moejs.Undefined(), err
	} else if !maxVal.IsNullish() {
		_ = out.CreateDataPropertyOrThrow(r, r.KeyFromGoString("maxBytes"), maxVal)
	}
	return r.FromGo(out)
}

func protocolHeaderGet(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	headersVal := moejs.Arg(args, 0)
	nameVal := moejs.Arg(args, 1)
	if !headersVal.IsObject() || nameVal.IsNullish() {
		return moejs.String(""), nil
	}
	target, err := stringValue(r, nameVal)
	if err != nil {
		return moejs.Undefined(), err
	}
	if target == "" {
		return moejs.String(""), nil
	}
	headersObj := headersVal.AsObject()
	keys, err := r.EnumerableOwnKeys(headersObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	for _, key := range keys {
		if strings.EqualFold(key.GoString(), target) {
			val, err := headersObj.GetProp(r, key)
			if err != nil {
				return moejs.Undefined(), err
			}
			text, err := stringValue(r, val)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(text), nil
		}
	}
	return moejs.String(""), nil
}
