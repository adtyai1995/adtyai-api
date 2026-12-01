package jsplugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Calcium-Ion/moejs"
	jsengine "github.com/Calcium-Ion/moejs/engine"
	"github.com/QuantumNous/new-api/common"
)

// measureHostValueBudget walks a Go host value (already bounded by MeasureDecodeGo)
// and computes its serialized byte and node footprint against the remaining walker
// budget so repeatedly embedding large HostValues cannot bypass the 64 MiB cap.
func measureHostValueBudget(val any, maxBytes, maxNodes int64) (int64, int64, error) {
	var bytesUsed, nodesUsed int64
	seen := make(map[uintptr]struct{})
	var walk func(v reflect.Value, depth int) error
	spend := func(b, n int64) error {
		bytesUsed += b
		nodesUsed += n
		if bytesUsed > maxBytes {
			return fmt.Errorf("%w: host value exceeds remaining byte budget", moejs.ErrTooLarge)
		}
		if nodesUsed > maxNodes {
			return fmt.Errorf("%w: host value exceeds remaining node budget", moejs.ErrTooLarge)
		}
		return nil
	}
	walk = func(v reflect.Value, depth int) error {
		if depth > maxExportDepth {
			return fmt.Errorf("%w: host value nested deeper than %d containers", moejs.ErrTooLarge, maxExportDepth)
		}
		if !v.IsValid() {
			return spend(4, 1)
		}
		switch v.Kind() {
		case reflect.Interface:
			if v.IsNil() {
				return spend(4, 1)
			}
			return walk(v.Elem(), depth)
		case reflect.Pointer:
			if v.IsNil() {
				return spend(4, 1)
			}
			ptr := v.Pointer()
			if _, ok := seen[ptr]; ok {
				return spend(4, 1)
			}
			seen[ptr] = struct{}{}
			defer delete(seen, ptr)
			return walk(v.Elem(), depth+1)
		case reflect.Bool:
			return spend(5, 1)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			return spend(20, 1)
		case reflect.Float32, reflect.Float64:
			return spend(24, 1)
		case reflect.String:
			return spend(int64(v.Len())+2, 1)
		case reflect.Slice:
			if v.IsNil() {
				return spend(4, 1)
			}
			if v.Type().Elem().Kind() == reflect.Uint8 {
				n := int64(v.Len())
				if v.Type() == reflect.TypeFor[json.RawMessage]() {
					return spend(n+2, 1)
				}
				return spend(n*4/3+4, 1)
			}
			if err := spend(2, 1); err != nil {
				return err
			}
			ptr := v.Pointer()
			if ptr != 0 {
				if _, ok := seen[ptr]; ok {
					return nil
				}
				seen[ptr] = struct{}{}
				defer delete(seen, ptr)
			}
			for i := range v.Len() {
				if i > 0 {
					if err := spend(1, 0); err != nil {
						return err
					}
				}
				if err := walk(v.Index(i), depth+1); err != nil {
					return err
				}
			}
			return nil
		case reflect.Array:
			if err := spend(2, 1); err != nil {
				return err
			}
			for i := range v.Len() {
				if i > 0 {
					if err := spend(1, 0); err != nil {
						return err
					}
				}
				if err := walk(v.Index(i), depth+1); err != nil {
					return err
				}
			}
			return nil
		case reflect.Map:
			if v.IsNil() {
				return spend(4, 1)
			}
			if err := spend(2, 1); err != nil {
				return err
			}
			ptr := v.Pointer()
			if ptr != 0 {
				if _, ok := seen[ptr]; ok {
					return nil
				}
				seen[ptr] = struct{}{}
				defer delete(seen, ptr)
			}
			iter := v.MapRange()
			i := 0
			for iter.Next() {
				if i > 0 {
					if err := spend(1, 0); err != nil {
						return err
					}
				}
				i++
				if err := walk(iter.Key(), depth+1); err != nil {
					return err
				}
				if err := spend(1, 0); err != nil {
					return err
				}
				if err := walk(iter.Value(), depth+1); err != nil {
					return err
				}
			}
			return nil
		case reflect.Struct:
			if err := spend(2, 1); err != nil {
				return err
			}
			t := v.Type()
			for i := range v.NumField() {
				f := t.Field(i)
				if !f.IsExported() {
					continue
				}
				if err := spend(int64(len(f.Name))+4, 0); err != nil {
					return err
				}
				if err := walk(v.Field(i), depth+1); err != nil {
					return err
				}
			}
			return nil
		default:
			return spend(8, 1)
		}
	}
	if err := walk(reflect.ValueOf(val), 0); err != nil {
		return 0, 0, err
	}
	if bytesUsed < 2 {
		bytesUsed = 2
	}
	if nodesUsed < 1 {
		nodesUsed = 1
	}
	return bytesUsed, nodesUsed, nil
}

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
		usedBytes, usedNodes, err := measureHostValueBudget(src, w.bytesLeft, w.nodesLeft)
		if err != nil {
			return nil, err
		}
		if err := w.spend(usedBytes, usedNodes); err != nil {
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
	encoded, err := common.Marshal(s)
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
	return common.Unmarshal(buf.Bytes(), target)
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
