package jsplugin

import (
	"fmt"
	"math"
	"strings"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
)

const (
	maxProtocolCloneDepth = 64
	maxProtocolNodes      = 16384
	maxProtocolArrayLen   = 4096
)

func boundedArrayLength(r *moejs.Realm, obj *jsengine.Object, maxLen int) (int, error) {
	if err := r.CheckInterrupt(); err != nil {
		return 0, err
	}
	if maxLen < 0 {
		maxLen = 0
	}
	length, err := r.LengthOfArrayLike(obj)
	if err != nil {
		return 0, err
	}
	if length < 0 || length > int64(maxLen) {
		return 0, fmt.Errorf("array length %d exceeds maximum allowed length %d", length, maxLen)
	}
	return int(length), nil
}

type jsPropPair struct {
	key string
	val moejs.Value
}

func setJSProps(r *moejs.Realm, obj *jsengine.Object, pairs ...jsPropPair) error {
	for _, p := range pairs {
		if err := obj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(p.key), p.val); err != nil {
			return err
		}
	}
	return nil
}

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
		"parseMultipartBody":  runtime.Function("parseMultipartBody", 2, protocolParseMultipartBody),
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
		"renderVideoFinal":     runtime.Function("renderVideoFinal", 2, protocolRenderVideoFinal),
		"extractArtifactData":  runtime.Function("extractArtifactData", 1, protocolExtractArtifactData),
		"filePlaceholder":      runtime.Function("filePlaceholder", 1, protocolFilePlaceholder),
		"headerGet":            runtime.Function("headerGet", 2, protocolHeaderGet),
		"viaGateway":           runtime.Function("viaGateway", 2, protocolViaGateway),
		"apiRoot":              runtime.Function("apiRoot", 3, protocolAPIRoot),
		"parseSize":            runtime.Function("parseSize", 2, protocolParseSize),
		"nearestAspectRatio":   runtime.Function("nearestAspectRatio", 3, protocolNearestAspectRatio),
		"pickDefined":          runtime.Function("pickDefined", 2, protocolPickDefined),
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
		length, err := boundedArrayLength(r, obj, *budget)
		if err != nil {
			return moejs.Undefined(), err
		}
		*budget -= length
		items := make([]moejs.Value, length)
		for i := range length {
			if i&63 == 63 {
				if err := r.CheckInterrupt(); err != nil {
					return moejs.Undefined(), err
				}
			}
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
	for i, key := range keys {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return moejs.Undefined(), err
			}
		}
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
	length, err := boundedArrayLength(r, arr, maxProtocolArrayLen)
	if err != nil {
		return nil, false, err
	}
	set := make(map[string]struct{}, length)
	for i := range length {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return nil, false, err
			}
		}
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
	length, err := boundedArrayLength(r, arr, maxProtocolArrayLen)
	if err != nil {
		return nil, false, err
	}
	out := make([]string, 0, length)
	for i := range length {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return nil, false, err
			}
		}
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

func jsFloat(r *moejs.Realm, n float64) (moejs.Value, error) {
	return r.FromGo(n)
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

func stripUnsafeGoValue(r *moejs.Realm, v any, depth int, budget *int) (any, error) {
	if depth > maxProtocolCloneDepth {
		return nil, fmt.Errorf("JSON value exceeds maximum nesting depth")
	}
	if *budget <= 0 {
		return nil, fmt.Errorf("JSON value exceeds maximum node limit")
	}
	*budget--
	switch typed := v.(type) {
	case map[string]any:
		if len(typed) > *budget {
			return nil, fmt.Errorf("JSON value exceeds maximum node limit")
		}
		out := make(map[string]any, len(typed))
		i := 0
		for k, item := range typed {
			if r != nil && i&63 == 63 {
				if err := r.CheckInterrupt(); err != nil {
					return nil, err
				}
			}
			i++
			if isUnsafeJSKey(k) {
				continue
			}
			clean, err := stripUnsafeGoValue(r, item, depth+1, budget)
			if err != nil {
				return nil, err
			}
			out[k] = clean
		}
		return out, nil
	case []any:
		if len(typed) > *budget {
			return nil, fmt.Errorf("JSON value exceeds maximum node limit")
		}
		out := make([]any, len(typed))
		for i, item := range typed {
			if r != nil && i&63 == 63 {
				if err := r.CheckInterrupt(); err != nil {
					return nil, err
				}
			}
			clean, err := stripUnsafeGoValue(r, item, depth+1, budget)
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
