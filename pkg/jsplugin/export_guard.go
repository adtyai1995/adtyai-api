package jsplugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
	"github.com/QuantumNous/new-api/common"
)

const (
	maxExportBytes      = 64 << 20 // 64 MiB expanded JSON / Go value budget per hook result
	maxExportNodes      = 1 << 18  // 262,144 nodes per hook result
	maxExportDepth      = 128      // max container nesting depth for fallback walkers
	maxExportArrayLen   = 65536    // hard cap on single JS array length (stops sparse length=2e9)
	maxExportMetaBytes  = 4 << 20  // 4 MiB for declarative exports such as meta
	maxExportMetaNodes  = 65536
	maxJWTClaimsNodes   = 8192
	maxJWTClaimsBytes   = maxUtilInputBytes
	maxFetchHeaders     = 128
	maxFetchHeaderBytes = 16 << 10
)

var (
	hookExportDecodeOptions = moejs.DecodeOptions{
		MaxBytes: maxExportBytes,
		MaxNodes: maxExportNodes,
	}
	metaExportDecodeOptions = moejs.DecodeOptions{
		MaxBytes: maxExportMetaBytes,
		MaxNodes: maxExportMetaNodes,
	}
	jwtClaimsDecodeOptions = moejs.DecodeOptions{
		MaxBytes: maxJWTClaimsBytes,
		MaxNodes: maxJWTClaimsNodes,
	}
)

type exportWalker struct {
	r           *moejs.Realm
	bytesLeft   int64
	nodesLeft   int64
	maxBytes    int64
	maxNodes    int64
	maxDepth    int
	maxArrayLen int64
	active      map[*jsengine.Object]struct{}
	work        int
}

func newExportWalker(r *moejs.Realm, opts moejs.DecodeOptions) *exportWalker {
	maxB := int64(opts.MaxBytes)
	if maxB <= 0 {
		maxB = maxExportBytes
	}
	maxN := int64(opts.MaxNodes)
	if maxN <= 0 {
		maxN = maxExportNodes
	}
	maxArr := int64(maxExportArrayLen)
	if maxN < maxArr {
		maxArr = maxN
	}
	return &exportWalker{
		r:           r,
		bytesLeft:   maxB,
		nodesLeft:   maxN,
		maxBytes:    maxB,
		maxNodes:    maxN,
		maxDepth:    maxExportDepth,
		maxArrayLen: maxArr,
		active:      make(map[*jsengine.Object]struct{}, 8),
	}
}

func (w *exportWalker) tick() error {
	w.work++
	if w.work&63 == 0 {
		return w.r.CheckInterrupt()
	}
	return nil
}

func (w *exportWalker) spend(bytesCost, nodesCost int64) error {
	if bytesCost > w.bytesLeft {
		return fmt.Errorf("%w: more than %d bytes of JSON", moejs.ErrTooLarge, w.maxBytes)
	}
	if nodesCost > w.nodesLeft {
		return fmt.Errorf("%w: more than %d JSON values", moejs.ErrTooLarge, w.maxNodes)
	}
	w.bytesLeft -= bytesCost
	w.nodesLeft -= nodesCost
	return nil
}

func (w *exportWalker) toGo(v moejs.Value, depth int) (any, error) {
	if err := w.tick(); err != nil {
		return nil, err
	}
	switch {
	case v.IsUndefined(), v.IsNull():
		if err := w.spend(4, 1); err != nil {
			return nil, err
		}
		return nil, nil
	case v.IsBool():
		cost := int64(5)
		if v.AsBool() {
			cost = 4
		}
		if err := w.spend(cost, 1); err != nil {
			return nil, err
		}
		return v.AsBool(), nil
	case v.IsNumber():
		if err := w.spend(16, 1); err != nil {
			return nil, err
		}
		f := v.AsNumber()
		if f == math.Trunc(f) && f >= -9223372036854775808 && f < 9223372036854775808 && (f != 0 || !math.Signbit(f)) {
			return int64(f), nil
		}
		return f, nil
	case v.IsString():
		s := v.AsString().GoString()
		if err := w.spend(int64(len(s))+2, 1); err != nil {
			return nil, err
		}
		return s, nil
	case v.IsBigInt():
		b := v.AsBigInt().Big()
		if err := w.spend(int64(len(b.Bytes()))*3+4, 1); err != nil {
			return nil, err
		}
		return b, nil
	case v.IsSymbol():
		if err := w.spend(8, 1); err != nil {
			return nil, err
		}
		return v.AsSymbol(), nil
	case !v.IsObject():
		if err := w.spend(4, 1); err != nil {
			return nil, err
		}
		return nil, nil
	}

	o := v.AsObject()
	if src, ok := o.HostValue(); ok {
		remOpts := moejs.DecodeOptions{
			MaxBytes: int(min(w.bytesLeft, math.MaxInt)),
			MaxNodes: int(min(w.nodesLeft, math.MaxInt)),
		}
		if err := jsengine.MeasureDecodeGo(src, remOpts); err != nil {
			return nil, err
		}
		// Account conservatively for the embedded host value against remaining budget.
		if err := w.spend(2, 1); err != nil {
			return nil, err
		}
		return src, nil
	}
	if pv, ok := o.PrimitiveValue(); ok {
		return w.toGo(pv, depth)
	}
	if o.IsCallable() {
		if err := w.spend(8, 1); err != nil {
			return nil, err
		}
		return o, nil
	}
	if tv, ok := o.DateValue(); ok {
		if err := w.spend(32, 1); err != nil {
			return nil, err
		}
		if math.IsNaN(tv) {
			return time.Time{}, nil
		}
		return w.r.DateTime(tv), nil
	}
	if data, ok := o.BufferData(); ok {
		// Base64 expansion for []byte in encoding/json is ~4/3.
		cost := int64(len(data))*4/3 + 4
		if err := w.spend(cost, 1); err != nil {
			return nil, err
		}
		copied := make([]byte, len(data))
		copy(copied, data)
		return copied, nil
	}
	if _, seen := w.active[o]; seen {
		return nil, fmt.Errorf("circular reference in plugin value")
	}
	if depth >= w.maxDepth {
		return nil, fmt.Errorf("%w: nested deeper than %d containers", moejs.ErrTooLarge, w.maxDepth)
	}
	w.active[o] = struct{}{}
	defer delete(w.active, o)

	isArr, err := w.r.IsArray(v)
	if err != nil {
		return nil, err
	}
	if isArr {
		length, err := w.r.LengthOfArrayLike(o)
		if err != nil {
			return nil, err
		}
		if length < 0 || length > w.maxArrayLen || length > w.nodesLeft {
			return nil, fmt.Errorf("%w: array length %d exceeds limit", moejs.ErrTooLarge, length)
		}
		if err := w.spend(2+max(length-1, 0), 1); err != nil {
			return nil, err
		}
		items := make([]any, int(length))
		for i := range items {
			if err := w.tick(); err != nil {
				return nil, err
			}
			ev, err := o.GetProp(w.r, jsengine.IndexKey(uint32(i)))
			if err != nil {
				return nil, err
			}
			items[i], err = w.toGo(ev, depth+1)
			if err != nil {
				return nil, err
			}
		}
		return items, nil
	}

	keys, err := w.r.EnumerableOwnKeys(o)
	if err != nil {
		return nil, err
	}
	if int64(len(keys)) > w.nodesLeft {
		return nil, fmt.Errorf("%w: more than %d object properties", moejs.ErrTooLarge, w.maxNodes)
	}
	if err := w.spend(2, 1); err != nil {
		return nil, err
	}
	out := make(map[string]any, len(keys))
	for i, key := range keys {
		if err := w.tick(); err != nil {
			return nil, err
		}
		name := key.GoString()
		comma := int64(0)
		if i > 0 {
			comma = 1
		}
		if err := w.spend(int64(len(name))+3+comma, 0); err != nil {
			return nil, err
		}
		ev, err := o.GetProp(w.r, key)
		if err != nil {
			return nil, err
		}
		out[name], err = w.toGo(ev, depth+1)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (w *exportWalker) appendJSON(buf *bytes.Buffer, v moejs.Value, depth int) error {
	if err := w.tick(); err != nil {
		return err
	}
	if v.IsObject() {
		o := v.AsObject()
		toJSONKey := w.r.KeyFromGoString("toJSON")
		toJSONFn, err := o.GetProp(w.r, toJSONKey)
		if err != nil {
			return err
		}
		if toJSONFn.IsObject() && toJSONFn.AsObject().IsCallable() {
			if depth >= w.maxDepth {
				return fmt.Errorf("%w: nested deeper than %d containers", moejs.ErrTooLarge, w.maxDepth)
			}
			v, err = w.r.Call(toJSONFn, v, []moejs.Value{moejs.String("")})
			if err != nil {
				return err
			}
		}
	}
	if v.IsObject() {
		if pv, ok := v.AsObject().PrimitiveValue(); ok {
			v = pv
		}
	}
	switch {
	case v.IsUndefined(), v.IsNull(), v.IsSymbol():
		return w.writeJSONBytes(buf, "null", 1)
	case v.IsBool():
		if v.AsBool() {
			return w.writeJSONBytes(buf, "true", 1)
		}
		return w.writeJSONBytes(buf, "false", 1)
	case v.IsNumber():
		f := v.AsNumber()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return w.writeJSONBytes(buf, "null", 1)
		}
		if f == 0 {
			return w.writeJSONBytes(buf, "0", 1)
		}
		return w.writeJSONBytes(buf, strconv.FormatFloat(f, 'g', -1, 64), 1)
	case v.IsString():
		return w.writeJSONString(buf, v.AsString().GoString(), 1)
	case v.IsBigInt():
		return w.r.TypeError("Do not know how to serialize a BigInt")
	case !v.IsObject():
		return w.writeJSONBytes(buf, "null", 1)
	}

	o := v.AsObject()
	if o.IsCallable() {
		return w.writeJSONBytes(buf, "null", 1)
	}
	return w.appendJSONObject(buf, v, o, depth)
}

func (w *exportWalker) appendJSONObject(buf *bytes.Buffer, v moejs.Value, o *jsengine.Object, depth int) error {
	if _, seen := w.active[o]; seen {
		return w.r.TypeError("Converting circular structure to JSON")
	}
	if depth >= w.maxDepth {
		return fmt.Errorf("%w: nested deeper than %d containers", moejs.ErrTooLarge, w.maxDepth)
	}
	w.active[o] = struct{}{}
	defer delete(w.active, o)

	isArr, err := w.r.IsArray(v)
	if err != nil {
		return err
	}
	if isArr {
		length, err := w.r.LengthOfArrayLike(o)
		if err != nil {
			return err
		}
		if length < 0 || length > w.maxArrayLen || length > w.nodesLeft {
			return fmt.Errorf("%w: array length %d exceeds limit", moejs.ErrTooLarge, length)
		}
		if err := w.writeJSONBytes(buf, "[", 1); err != nil {
			return err
		}
		for i := range int(length) {
			if err := w.tick(); err != nil {
				return err
			}
			if i > 0 {
				if err := w.writeJSONBytes(buf, ",", 0); err != nil {
					return err
				}
			}
			ev, err := o.GetProp(w.r, jsengine.IndexKey(uint32(i)))
			if err != nil {
				return err
			}
			if err := w.appendJSON(buf, ev, depth+1); err != nil {
				return err
			}
		}
		return w.writeJSONBytes(buf, "]", 0)
	}

	keys, err := w.r.EnumerableOwnKeys(o)
	if err != nil {
		return err
	}
	if int64(len(keys)) > w.nodesLeft {
		return fmt.Errorf("%w: more than %d object properties", moejs.ErrTooLarge, w.maxNodes)
	}
	if err := w.writeJSONBytes(buf, "{", 1); err != nil {
		return err
	}
	written := 0
	for _, key := range keys {
		if err := w.tick(); err != nil {
			return err
		}
		ev, err := o.GetProp(w.r, key)
		if err != nil {
			return err
		}
		if ev.IsObject() {
			toJSONFn, err := ev.AsObject().GetProp(w.r, w.r.KeyFromGoString("toJSON"))
			if err != nil {
				return err
			}
			if toJSONFn.IsObject() && toJSONFn.AsObject().IsCallable() {
				ev, err = w.r.Call(toJSONFn, ev, []moejs.Value{moejs.String(key.GoString())})
				if err != nil {
					return err
				}
			}
		}
		if ev.IsUndefined() || ev.IsSymbol() || (ev.IsObject() && ev.AsObject().IsCallable()) {
			continue
		}
		if written > 0 {
			if err := w.writeJSONBytes(buf, ",", 0); err != nil {
				return err
			}
		}
		if err := w.writeJSONString(buf, key.GoString(), 0); err != nil {
			return err
		}
		if err := w.writeJSONBytes(buf, ":", 0); err != nil {
			return err
		}
		// toJSON for this property already ran above; serialize resolved value directly.
		if err := w.appendResolvedJSON(buf, ev, depth+1); err != nil {
			return err
		}
		written++
	}
	return w.writeJSONBytes(buf, "}", 0)
}

func (w *exportWalker) appendResolvedJSON(buf *bytes.Buffer, v moejs.Value, depth int) error {
	if v.IsObject() {
		if pv, ok := v.AsObject().PrimitiveValue(); ok {
			v = pv
		}
	}
	switch {
	case v.IsUndefined(), v.IsNull(), v.IsSymbol():
		return w.writeJSONBytes(buf, "null", 1)
	case v.IsBool():
		if v.AsBool() {
			return w.writeJSONBytes(buf, "true", 1)
		}
		return w.writeJSONBytes(buf, "false", 1)
	case v.IsNumber():
		f := v.AsNumber()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return w.writeJSONBytes(buf, "null", 1)
		}
		if f == 0 {
			return w.writeJSONBytes(buf, "0", 1)
		}
		return w.writeJSONBytes(buf, strconv.FormatFloat(f, 'g', -1, 64), 1)
	case v.IsString():
		return w.writeJSONString(buf, v.AsString().GoString(), 1)
	case v.IsBigInt():
		return w.r.TypeError("Do not know how to serialize a BigInt")
	case !v.IsObject():
		return w.writeJSONBytes(buf, "null", 1)
	default:
		o := v.AsObject()
		if o.IsCallable() {
			return w.writeJSONBytes(buf, "null", 1)
		}
		return w.appendJSONObject(buf, v, o, depth)
	}
}

func (w *exportWalker) writeJSONBytes(buf *bytes.Buffer, s string, nodes int64) error {
	if err := w.spend(int64(len(s)), nodes); err != nil {
		return err
	}
	buf.WriteString(s)
	return nil
}

func (w *exportWalker) writeJSONString(buf *bytes.Buffer, s string, nodes int64) error {
	if int64(len(s))+2 > w.bytesLeft {
		return fmt.Errorf("%w: more than %d bytes of JSON", moejs.ErrTooLarge, w.maxBytes)
	}
	if !utf8.ValidString(s) {
		s = string([]rune(s))
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := w.spend(int64(len(encoded)), nodes); err != nil {
		return err
	}
	buf.Write(encoded)
	return nil
}

func boundedExportToGo(rt *moejs.Runtime, v moejs.Value, opts moejs.DecodeOptions) (any, error) {
	r := rt.Realm()
	measured, err := r.MeasureToGo(v, opts)
	if err != nil {
		return nil, err
	}
	if measured {
		return rt.ToGo(v)
	}
	return newExportWalker(r, opts).toGo(v, 0)
}

func boundedExportToGoInto(rt *moejs.Runtime, v moejs.Value, target any, opts moejs.DecodeOptions) error {
	r := rt.Realm()
	measured, err := r.MeasureToGo(v, opts)
	if err != nil {
		return err
	}
	if measured {
		return rt.ToGoInto(v, target)
	}
	g, err := newExportWalker(r, opts).toGo(v, 0)
	if err != nil {
		return err
	}
	data, err := common.Marshal(g)
	if err != nil {
		return err
	}
	if opts.MaxBytes > 0 && len(data) > opts.MaxBytes {
		return fmt.Errorf("%w: more than %d bytes of JSON", moejs.ErrTooLarge, opts.MaxBytes)
	}
	return common.Unmarshal(data, target)
}

func boundedExportUnmarshal(rt *moejs.Runtime, v moejs.Value, target any, opts moejs.DecodeOptions) error {
	r := rt.Realm()
	measured, err := r.MeasureUnmarshal(v, opts)
	if err != nil {
		return err
	}
	if measured {
		return rt.Unmarshal(v, target)
	}
	var buf bytes.Buffer
	if err := newExportWalker(r, opts).appendJSON(&buf, v, 0); err != nil {
		return err
	}
	return json.Unmarshal(buf.Bytes(), target)
}

func boundedExportAppendJSON(rt *moejs.Runtime, v moejs.Value, opts moejs.DecodeOptions) (json.RawMessage, error) {
	r := rt.Realm()
	measured, err := r.MeasureUnmarshal(v, opts)
	if err != nil {
		return nil, err
	}
	if measured {
		return rt.AppendJSON(nil, v)
	}
	var buf bytes.Buffer
	if err := newExportWalker(r, opts).appendJSON(&buf, v, 0); err != nil {
		return nil, err
	}
	return json.RawMessage(buf.Bytes()), nil
}

func boundedRealmToGo(r *moejs.Realm, v moejs.Value, opts moejs.DecodeOptions) (any, error) {
	measured, err := r.MeasureToGo(v, opts)
	if err != nil {
		return nil, err
	}
	if measured {
		return r.ToGoStrict(v)
	}
	return newExportWalker(r, opts).toGo(v, 0)
}

func validateJSONNestingDepth(data []byte, maxDepth int) error {
	depth := 0
	inString := false
	escaped := false
	for _, b := range data {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
			} else if b == '"' {
				inString = false
			}
			continue
		}
		switch b {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				return fmt.Errorf("JSON exceeds maximum nesting depth of %d", maxDepth)
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return nil
}
