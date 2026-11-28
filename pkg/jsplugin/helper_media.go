package jsplugin

import (
	"strings"

	"github.com/Calcium-Ion/moejs"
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
