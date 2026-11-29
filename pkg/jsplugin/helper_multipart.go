package jsplugin

import (
	"fmt"
	"strings"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
	"github.com/QuantumNous/new-api/common"
)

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
			if len(keys) > maxProtocolArrayLen {
				return moejs.Undefined(), fmt.Errorf("multipart fields count %d exceeds maximum allowed %d", len(keys), maxProtocolArrayLen)
			}
			goValueBudget := maxProtocolNodes
			for keyIdx, key := range keys {
				if keyIdx&63 == 63 {
					if err := r.CheckInterrupt(); err != nil {
						return moejs.Undefined(), err
					}
				}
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
				length, err := boundedArrayLength(r, arr, maxProtocolArrayLen)
				if err != nil {
					return moejs.Undefined(), err
				}
				if _, isArr := arrayFields[name]; isArr {
					items := make([]moejs.Value, length)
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
					rawBytes := []byte(firstStr)
					if len(rawBytes) > maxUtilInputBytes {
						return moejs.Undefined(), fmt.Errorf("%s exceeds maximum JSON field size of %d bytes", name, maxUtilInputBytes)
					}
					if err := validateJSONNestingDepth(rawBytes, maxProtocolCloneDepth); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s %w", name, err)
					}
					var parsed any
					if err := common.Unmarshal(rawBytes, &parsed); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON object string", name)
					}
					if _, isMap := parsed.(map[string]any); !isMap {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON object string", name)
					}
					cleaned, err := stripUnsafeGoValue(r, parsed, 0, &goValueBudget)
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
					rawBytes := []byte(firstStr)
					if len(rawBytes) > maxUtilInputBytes {
						return moejs.Undefined(), fmt.Errorf("%s exceeds maximum JSON field size of %d bytes", name, maxUtilInputBytes)
					}
					if err := validateJSONNestingDepth(rawBytes, maxProtocolCloneDepth); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s %w", name, err)
					}
					var parsed any
					if err := common.Unmarshal(rawBytes, &parsed); err != nil {
						return moejs.Undefined(), fmt.Errorf("%s must be a JSON string", name)
					}
					cleaned, err := stripUnsafeGoValue(r, parsed, 0, &goValueBudget)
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
					numVal, err := jsFloat(r, num)
					if err != nil {
						return moejs.Undefined(), err
					}
					if err := reqObj.CreateDataPropertyOrThrow(r, r.KeyFromGoString(name), numVal); err != nil {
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
			length, err := boundedArrayLength(r, filesArr, maxProtocolArrayLen)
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
			for i := range length {
				if i&63 == 63 {
					if err := r.CheckInterrupt(); err != nil {
						return moejs.Undefined(), err
					}
				}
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
	if err := setJSProps(r, result,
		jsPropPair{"req", reqVal},
		jsPropPair{"files", filesArrVal},
		jsPropPair{"kind", moejs.String(kind)},
	); err != nil {
		return moejs.Undefined(), err
	}
	return r.FromGo(result)
}
