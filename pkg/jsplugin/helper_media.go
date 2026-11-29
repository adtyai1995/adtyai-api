package jsplugin

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
)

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
	pairs := []jsPropPair{
		{"__fileRef", refVal},
		{"encoding", encVal},
	}
	if mimeVal, err := getPropOrUndefined(r, obj, "mimeType"); err != nil {
		return moejs.Undefined(), err
	} else if jsTruthy(mimeVal) {
		pairs = append(pairs, jsPropPair{"mimeType", mimeVal})
	}
	if maxVal, err := getPropOrUndefined(r, obj, "maxBytes"); err != nil {
		return moejs.Undefined(), err
	} else if !maxVal.IsNullish() {
		pairs = append(pairs, jsPropPair{"maxBytes", maxVal})
	}
	if err := setJSProps(r, out, pairs...); err != nil {
		return moejs.Undefined(), err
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
	for i, key := range keys {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return moejs.Undefined(), err
			}
		}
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

const maxSafeJSInteger = int64(1<<53 - 1)

func checkViaGateway(r *moejs.Realm, ctxVal moejs.Value, optsObj *jsengine.Object) (bool, error) {
	if !ctxVal.IsObject() {
		return false, nil
	}
	ctxObj := ctxVal.AsObject()
	upstreamVal, err := getPropOrUndefined(r, ctxObj, "upstream")
	if err != nil {
		return false, err
	}
	if upstreamVal.IsObject() {
		kindVal, err := getPropOrUndefined(r, upstreamVal.AsObject(), "kind")
		if err != nil {
			return false, err
		}
		if kindVal.IsString() && kindVal.AsString().GoString() == "new_api" {
			return true, nil
		}
	}
	skPrefix, err := goBoolOpt(r, optsObj, "skPrefix", false)
	if err != nil {
		return false, err
	}
	if skPrefix {
		keyVal, err := getPropOrUndefined(r, ctxObj, "apiKey")
		if err != nil {
			return false, err
		}
		if keyVal.IsString() && strings.HasPrefix(strings.TrimSpace(keyVal.AsString().GoString()), "sk-") {
			return true, nil
		}
	}
	return false, nil
}

func protocolViaGateway(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	var optsObj *jsengine.Object
	if optsVal := moejs.Arg(args, 1); isJSPlainObject(optsVal) {
		optsObj = optsVal.AsObject()
	}
	via, err := checkViaGateway(r, moejs.Arg(args, 0), optsObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	return moejs.Bool(via), nil
}

func protocolAPIRoot(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	ctxVal := moejs.Arg(args, 0)
	prefix, err := jsTrimmed(r, moejs.Arg(args, 1))
	if err != nil {
		return moejs.Undefined(), err
	}
	var optsObj *jsengine.Object
	if optsVal := moejs.Arg(args, 2); isJSPlainObject(optsVal) {
		optsObj = optsVal.AsObject()
	}
	baseURL := ""
	if ctxVal.IsObject() {
		baseVal, err := getPropOrUndefined(r, ctxVal.AsObject(), "baseUrl")
		if err != nil {
			return moejs.Undefined(), err
		}
		if !baseVal.IsNullish() {
			baseURL, err = stringValue(r, baseVal)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
	}
	via, err := checkViaGateway(r, ctxVal, optsObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	suffix, err := goStringOpt(r, optsObj, "suffix", "")
	if err != nil {
		return moejs.Undefined(), err
	}
	var out strings.Builder
	out.WriteString(baseURL)
	if via && prefix != "" {
		if !strings.HasPrefix(prefix, "/") {
			out.WriteByte('/')
		}
		out.WriteString(prefix)
	}
	if suffix != "" {
		out.WriteString(suffix)
	}
	return moejs.String(out.String()), nil
}

func parseSizeString(raw string, allowStar bool) (int64, int64, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false
	}
	sepIdx := strings.IndexAny(raw, "xX")
	if sepIdx < 0 && allowStar {
		sepIdx = strings.IndexByte(raw, '*')
	}
	if sepIdx <= 0 || sepIdx >= len(raw)-1 {
		return 0, 0, false
	}
	left := raw[:sepIdx]
	right := raw[sepIdx+1:]
	if allowStar {
		left = strings.TrimSpace(left)
		right = strings.TrimSpace(right)
	}
	if !isAllASCIIDigits(left) || !isAllASCIIDigits(right) {
		return 0, 0, false
	}
	w, err := strconv.ParseInt(left, 10, 64)
	if err != nil || w <= 0 || w > maxSafeJSInteger {
		return 0, 0, false
	}
	h, err := strconv.ParseInt(right, 10, 64)
	if err != nil || h <= 0 || h > maxSafeJSInteger {
		return 0, 0, false
	}
	return w, h, true
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func protocolParseSize(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	raw, err := jsTrimmed(r, moejs.Arg(args, 0))
	if err != nil {
		return moejs.Undefined(), err
	}
	var optsObj *jsengine.Object
	if optsVal := moejs.Arg(args, 1); isJSPlainObject(optsVal) {
		optsObj = optsVal.AsObject()
	}
	allowStar, err := goBoolOpt(r, optsObj, "allowStar", false)
	if err != nil {
		return moejs.Undefined(), err
	}
	errMsg, err := goStringOpt(r, optsObj, "errorMessage", "")
	if err != nil {
		return moejs.Undefined(), err
	}
	w, h, ok := parseSizeString(raw, allowStar)
	if !ok {
		if errMsg != "" {
			return moejs.Undefined(), fmt.Errorf("%s", errMsg)
		}
		return moejs.Null(), nil
	}
	shorter := min(w, h)
	longer := max(w, h)
	out := r.NewObject()
	wv, err := jsFloat(r, float64(w))
	if err != nil {
		return moejs.Undefined(), err
	}
	hv, err := jsFloat(r, float64(h))
	if err != nil {
		return moejs.Undefined(), err
	}
	sv, err := jsFloat(r, float64(shorter))
	if err != nil {
		return moejs.Undefined(), err
	}
	lv, err := jsFloat(r, float64(longer))
	if err != nil {
		return moejs.Undefined(), err
	}
	if err := setJSProps(r, out,
		jsPropPair{"width", wv},
		jsPropPair{"height", hv},
		jsPropPair{"shorter", sv},
		jsPropPair{"longer", lv},
	); err != nil {
		return moejs.Undefined(), err
	}
	return r.FromGo(out)
}

func protocolNearestAspectRatio(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	inputVal := moejs.Arg(args, 0)
	ratiosVal := moejs.Arg(args, 1)
	if !isJSArray(ratiosVal) {
		return moejs.String(""), nil
	}
	arr := ratiosVal.AsObject()
	length, err := boundedArrayLength(r, arr, maxProtocolArrayLen)
	if err != nil {
		return moejs.Undefined(), err
	}
	if length <= 0 {
		return moejs.String(""), nil
	}
	ratios := make([]string, 0, length)
	for i := range length {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return moejs.Undefined(), err
			}
		}
		elem, err := arr.GetProp(r, jsengine.IndexKey(uint32(i)))
		if err != nil {
			return moejs.Undefined(), err
		}
		s, err := stringValue(r, elem)
		if err != nil {
			return moejs.Undefined(), err
		}
		ratios = append(ratios, s)
	}

	var optsObj *jsengine.Object
	if optsVal := moejs.Arg(args, 2); isJSPlainObject(optsVal) {
		optsObj = optsVal.AsObject()
	}
	metric, err := goStringOpt(r, optsObj, "metric", "log")
	if err != nil {
		return moejs.Undefined(), err
	}
	allowStar, err := goBoolOpt(r, optsObj, "allowStar", false)
	if err != nil {
		return moejs.Undefined(), err
	}

	var width, height float64
	if isJSPlainObject(inputVal) {
		obj := inputVal.AsObject()
		wv, err := getPropOrUndefined(r, obj, "width")
		if err != nil {
			return moejs.Undefined(), err
		}
		hv, err := getPropOrUndefined(r, obj, "height")
		if err != nil {
			return moejs.Undefined(), err
		}
		width, err = r.ToNumber(wv)
		if err != nil {
			return moejs.Undefined(), err
		}
		height, err = r.ToNumber(hv)
		if err != nil {
			return moejs.Undefined(), err
		}
	} else {
		raw, err := jsTrimmed(r, inputVal)
		if err != nil {
			return moejs.Undefined(), err
		}
		for i, ratio := range ratios {
			if i&63 == 63 {
				if err := r.CheckInterrupt(); err != nil {
					return moejs.Undefined(), err
				}
			}
			if raw == ratio {
				return moejs.String(ratio), nil
			}
		}
		w, h, ok := parseSizeString(raw, allowStar)
		if !ok {
			return moejs.String(""), nil
		}
		width = float64(w)
		height = float64(h)
	}
	if !(width > 0) || !(height > 0) || math.IsNaN(width) || math.IsNaN(height) || math.IsInf(width, 0) || math.IsInf(height, 0) {
		return moejs.String(""), nil
	}

	target := width / height
	logTarget := math.Log(target)
	nearest := ""
	bestDist := math.Inf(1)
	for i, ratio := range ratios {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return moejs.Undefined(), err
			}
		}
		parts := strings.Split(ratio, ":")
		if len(parts) != 2 {
			continue
		}
		rw, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		rh, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err1 != nil || err2 != nil || !(rw > 0) || !(rh > 0) {
			continue
		}
		var dist float64
		if metric == "linear" {
			dist = math.Abs(target - rw/rh)
		} else {
			dist = math.Abs(logTarget - math.Log(rw/rh))
		}
		if dist < bestDist {
			bestDist = dist
			nearest = ratio
		}
	}
	return moejs.String(nearest), nil
}

func protocolPickDefined(r *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	sourceVal := moejs.Arg(args, 0)
	keysVal := moejs.Arg(args, 1)
	out := r.NewObject()
	if !isJSPlainObject(sourceVal) || !isJSArray(keysVal) {
		return r.FromGo(out)
	}
	sourceObj := sourceVal.AsObject()
	keysArr := keysVal.AsObject()
	length, err := boundedArrayLength(r, keysArr, maxProtocolArrayLen)
	if err != nil {
		return moejs.Undefined(), err
	}
	for i := range length {
		if i&63 == 63 {
			if err := r.CheckInterrupt(); err != nil {
				return moejs.Undefined(), err
			}
		}
		elem, err := keysArr.GetProp(r, jsengine.IndexKey(uint32(i)))
		if err != nil {
			return moejs.Undefined(), err
		}
		name, err := stringValue(r, elem)
		if err != nil {
			return moejs.Undefined(), err
		}
		if name == "" || isUnsafeJSKey(name) {
			continue
		}
		key := r.KeyFromGoString(name)
		hasOwn, err := r.HasOwn(sourceObj, key)
		if err != nil {
			return moejs.Undefined(), err
		}
		if !hasOwn {
			continue
		}
		val, err := sourceObj.GetProp(r, key)
		if err != nil {
			return moejs.Undefined(), err
		}
		if val.IsNullish() {
			continue
		}
		if err := out.CreateDataPropertyOrThrow(r, key, val); err != nil {
			return moejs.Undefined(), err
		}
	}
	return r.FromGo(out)
}
