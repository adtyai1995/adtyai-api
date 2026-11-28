package common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/shopspring/decimal"
)

var (
	jsonRawMessageType = reflect.TypeOf(json.RawMessage{})
	timeType           = reflect.TypeOf(time.Time{})
	decimalType        = reflect.TypeOf(decimal.Decimal{})
)

type deepCopyVisitKey struct {
	ptr uintptr
	typ reflect.Type
}

// DeepCopy creates an independent deep copy of *src using pure standard reflection,
// preserving nil vs empty slices/maps, cloning json.RawMessage/[]byte in bulk,
// copying immutable value structs (time.Time, decimal.Decimal) intact, and
// safely handling cyclic pointer graphs.
func DeepCopy[T any](src *T) (*T, error) {
	if src == nil {
		return nil, fmt.Errorf("copy source cannot be nil")
	}
	seen := make(map[deepCopyVisitKey]reflect.Value)
	copied := deepCopyValue(reflect.ValueOf(src), seen)
	dst, ok := copied.Interface().(*T)
	if !ok {
		return nil, fmt.Errorf("deep copy produced unexpected type %T", copied.Interface())
	}
	return dst, nil
}

func isScalarKind(k reflect.Kind) bool {
	switch k {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.String:
		return true
	default:
		return false
	}
}

func deepCopyValue(v reflect.Value, seen map[deepCopyVisitKey]reflect.Value) reflect.Value {
	if !v.IsValid() {
		return v
	}
	t := v.Type()
	if t == jsonRawMessageType {
		raw := v.Bytes()
		if raw == nil {
			return reflect.Zero(t)
		}
		return reflect.ValueOf(json.RawMessage(bytes.Clone(raw)))
	}
	if t == timeType || t == decimalType {
		return v
	}

	switch v.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64,
		reflect.Complex64, reflect.Complex128,
		reflect.String,
		reflect.Func,
		reflect.Chan,
		reflect.UnsafePointer:
		return v

	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(t)
		}
		key := deepCopyVisitKey{ptr: v.Pointer(), typ: t}
		if prev, ok := seen[key]; ok {
			return prev
		}
		dst := reflect.New(t.Elem())
		seen[key] = dst
		dst.Elem().Set(deepCopyValue(v.Elem(), seen))
		return dst

	case reflect.Interface:
		if v.IsNil() {
			return reflect.Zero(t)
		}
		elemCopy := deepCopyValue(v.Elem(), seen)
		dst := reflect.New(t).Elem()
		dst.Set(elemCopy)
		return dst

	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(t)
		}
		if t.Elem().Kind() == reflect.Uint8 && t.Elem().PkgPath() == "" {
			cloned := bytes.Clone(v.Bytes())
			return reflect.ValueOf(cloned).Convert(t)
		}
		n := v.Len()
		dst := reflect.MakeSlice(t, n, n)
		if isScalarKind(t.Elem().Kind()) {
			reflect.Copy(dst, v)
			return dst
		}
		for i := range n {
			dst.Index(i).Set(deepCopyValue(v.Index(i), seen))
		}
		return dst

	case reflect.Array:
		dst := reflect.New(t).Elem()
		if isScalarKind(t.Elem().Kind()) {
			dst.Set(v)
			return dst
		}
		for i := range v.Len() {
			dst.Index(i).Set(deepCopyValue(v.Index(i), seen))
		}
		return dst

	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(t)
		}
		dst := reflect.MakeMapWithSize(t, v.Len())
		iter := v.MapRange()
		for iter.Next() {
			kCopy := deepCopyValue(iter.Key(), seen)
			vCopy := deepCopyValue(iter.Value(), seen)
			dst.SetMapIndex(kCopy, vCopy)
		}
		return dst

	case reflect.Struct:
		dst := reflect.New(t).Elem()
		for i := range v.NumField() {
			sf := t.Field(i)
			if !sf.IsExported() {
				continue
			}
			fieldDst := dst.Field(i)
			if !fieldDst.CanSet() {
				continue
			}
			fieldDst.Set(deepCopyValue(v.Field(i), seen))
		}
		return dst

	default:
		return v
	}
}
