package jsplugin

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
)

const maxProtocolResponsesBytes = 16 << 20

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
	totalBytes := 0
	appendText := func(raw string) error {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		add := len(raw)
		if len(texts) > 0 {
			add++
		}
		if totalBytes+add > maxProtocolResponsesBytes {
			return fmt.Errorf("responses input exceeds maximum size of %d bytes", maxProtocolResponsesBytes)
		}
		totalBytes += add
		texts = append(texts, raw)
		return nil
	}
	appendImage := func(imgStr string) error {
		if imgStr == "" {
			return nil
		}
		if totalBytes+len(imgStr) > maxProtocolResponsesBytes {
			return fmt.Errorf("responses input exceeds maximum size of %d bytes", maxProtocolResponsesBytes)
		}
		totalBytes += len(imgStr)
		images = append(images, moejs.String(imgStr))
		return nil
	}

	if input.IsString() {
		if err := appendText(input.AsString().GoString()); err != nil {
			return moejs.Undefined(), err
		}
	} else if isJSArray(input) {
		inputArr := input.AsObject()
		length, err := boundedArrayLength(r, inputArr, maxProtocolArrayLen)
		if err != nil {
			return moejs.Undefined(), err
		}
		remainingParts := maxProtocolNodes
		for i := range length {
			if i&63 == 63 {
				if err := r.CheckInterrupt(); err != nil {
					return moejs.Undefined(), err
				}
			}
			item, err := inputArr.GetProp(r, jsengine.IndexKey(uint32(i)))
			if err != nil {
				return moejs.Undefined(), err
			}
			if item.IsString() {
				if err := appendText(item.AsString().GoString()); err != nil {
					return moejs.Undefined(), err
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
				cLen, err := boundedArrayLength(r, cArr, min(maxProtocolArrayLen, remainingParts))
				if err != nil {
					return moejs.Undefined(), err
				}
				remainingParts -= cLen
				parts = make([]moejs.Value, cLen)
				for j := range cLen {
					if j&63 == 63 {
						if err := r.CheckInterrupt(); err != nil {
							return moejs.Undefined(), err
						}
					}
					part, err := cArr.GetProp(r, jsengine.IndexKey(uint32(j)))
					if err != nil {
						return moejs.Undefined(), err
					}
					parts[j] = part
				}
			} else {
				parts = []moejs.Value{contentVal}
			}
			for partIdx, part := range parts {
				if partIdx&63 == 63 {
					if err := r.CheckInterrupt(); err != nil {
						return moejs.Undefined(), err
					}
				}
				if part.IsString() {
					if err := appendText(part.AsString().GoString()); err != nil {
						return moejs.Undefined(), err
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
						if err := appendText(textVal.AsString().GoString()); err != nil {
							return moejs.Undefined(), err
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
					if err := appendImage(imgStr); err != nil {
						return moejs.Undefined(), err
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
	if err := setJSProps(r, out,
		jsPropPair{"prompt", moejs.String(strings.Join(texts, "\n"))},
		jsPropPair{"images", imagesArrVal},
	); err != nil {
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
	progressPropVal := moejs.Null()
	if hasProgress {
		progressPropVal, err = jsFloat(r, progressNum)
		if err != nil {
			return moejs.Undefined(), err
		}
	}
	if err := setJSProps(r, stateObj,
		jsPropPair{"status", moejs.String(statusStr)},
		jsPropPair{"progress", progressPropVal},
	); err != nil {
		return moejs.Undefined(), err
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
		if pv, err := getPropOrUndefined(r, prevObj, "status"); err != nil {
			return moejs.Undefined(), err
		} else if !pv.IsNullish() {
			prevStatus, err = stringValue(r, pv)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
		if pp, err := getPropOrUndefined(r, prevObj, "progress"); err != nil {
			return moejs.Undefined(), err
		} else if pp.IsNumber() {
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
		if err := setJSProps(r, res,
			jsPropPair{"events", evArr},
			jsPropPair{"state", stateJS},
			jsPropPair{"done", moejs.Bool(done)},
		); err != nil {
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
		if err := setJSProps(r, ev,
			jsPropPair{"type", moejs.String("output")},
			jsPropPair{"data", moejs.String(text)},
		); err != nil {
			return moejs.Undefined(), err
		}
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
		if err := setJSProps(r, ev,
			jsPropPair{"type", moejs.String("error")},
			jsPropPair{"code", moejs.String("task_failed")},
			jsPropPair{"message", moejs.String(msg)},
		); err != nil {
			return moejs.Undefined(), err
		}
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
	pairs := []jsPropPair{
		{"type", moejs.String("progress")},
		{"message", moejs.String(strings.ToLower(statusStr))},
	}
	if hasProgress {
		pVal, err := jsFloat(r, progressNum)
		if err != nil {
			return moejs.Undefined(), err
		}
		pairs = append(pairs, jsPropPair{"progress", pVal})
	}
	if err := setJSProps(r, ev, pairs...); err != nil {
		return moejs.Undefined(), err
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
		if err := setJSProps(r, metaObj, jsPropPair{"vendor", metaArg}); err != nil {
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
	if err := setJSProps(r, partObj,
		jsPropPair{"type", moejs.String("output_text")},
		jsPropPair{"text", moejs.String(text)},
		jsPropPair{"annotations", emptyAnn},
		jsPropPair{"logprobs", emptyLogprobs},
	); err != nil {
		return moejs.Undefined(), err
	}
	partVal, err := r.FromGo(partObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	contentArr, err := r.FromGo(r.NewArray(partVal))
	if err != nil {
		return moejs.Undefined(), err
	}
	msgObj := r.NewObject()
	if err := setJSProps(r, msgObj,
		jsPropPair{"type", moejs.String("message")},
		jsPropPair{"status", moejs.String("completed")},
		jsPropPair{"role", moejs.String("assistant")},
		jsPropPair{"content", contentArr},
	); err != nil {
		return moejs.Undefined(), err
	}
	msgVal, err := r.FromGo(msgObj)
	if err != nil {
		return moejs.Undefined(), err
	}
	outputArr, err := r.FromGo(r.NewArray(msgVal))
	if err != nil {
		return moejs.Undefined(), err
	}
	res := r.NewObject()
	if err := setJSProps(r, res,
		jsPropPair{"output", outputArr},
		jsPropPair{"metadata", metadataVal},
	); err != nil {
		return moejs.Undefined(), err
	}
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
		if propsVal, err := getPropOrUndefined(r, taskObj, "properties"); err != nil {
			return moejs.Undefined(), err
		} else if propsVal.IsObject() {
			if nameVal, err := getPropOrUndefined(r, propsVal.AsObject(), "origin_model_name"); err != nil {
				return moejs.Undefined(), err
			} else if !nameVal.IsNullish() {
				model, err = stringValue(r, nameVal)
				if err != nil {
					return moejs.Undefined(), err
				}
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
		s, err := stringValue(r, progressRawVal)
		if err != nil {
			return moejs.Undefined(), err
		}
		if s != "" {
			progressStr = s
		}
	}
	// Match the host video's integer progress contract before encoding the
	// renderer result. JavaScript ToNumber would produce NaN or infinity for
	// malformed stored values, failing retrieval before the host can project it.
	progress, parseErr := strconv.Atoi(strings.TrimSuffix(progressStr, "%"))
	if parseErr != nil {
		progress = 0
	}
	progressJSVal := moejs.Int(int64(progress))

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
	pairs := []jsPropPair{
		{"id", taskIDVal},
		{"object", moejs.String("video")},
		{"model", moejs.String(model)},
		{"status", moejs.String(status)},
		{"progress", progressJSVal},
		{"created_at", createdAtVal},
	}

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
			pairs = append(pairs, jsPropPair{"completed_at", updatedVal})
		}
	} else if jsTruthy(completedAtVal) || alwaysCompletedAt {
		pairs = append(pairs, jsPropPair{"completed_at", completedAtVal})
	}

	if secondsVal, err := getPropOrUndefined(r, optsObj, "seconds"); err != nil {
		return moejs.Undefined(), err
	} else if !secondsVal.IsNullish() {
		pairs = append(pairs, jsPropPair{"seconds", secondsVal})
	}

	if errVal, err := getPropOrUndefined(r, optsObj, "error"); err != nil {
		return moejs.Undefined(), err
	} else if isJSPlainObject(errVal) {
		pairs = append(pairs, jsPropPair{"error", errVal})
	}
	if err := setJSProps(r, out, pairs...); err != nil {
		return moejs.Undefined(), err
	}
	return r.FromGo(out)
}
