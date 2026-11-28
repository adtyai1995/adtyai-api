package billingexpr

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/expr-lang/expr/ast"
	"github.com/shopspring/decimal"
)

const (
	maxExprExponent           = 32
	maxExprIntermediateDigits = 64
	maxExprAbsExp             = 64
	maxExprRegexLen           = 1024
	maxExprRegexCacheSize     = 1024
	maxExprStringParseLen     = 64
	maxExprStringConcatBytes  = 64 * 1024
	maxExprEvalDepth          = 64
	maxExprEvalSteps          = 10000
)

var (
	errNonFiniteExpr    = errors.New("expr result must be finite and non-negative")
	errOptionalChainNil = errors.New("optional chain nil")

	exprRegexCache = newBoundedFIFOCache[*regexp.Regexp](maxExprRegexCacheSize)
)

func checkExprDecimalBounds(d decimal.Decimal) (decimal.Decimal, error) {
	exp := int(d.Exponent())
	if exp > maxExprAbsExp || exp < -maxExprAbsExp {
		return decimal.Zero, errNonFiniteExpr
	}
	if d.IsZero() {
		return decimal.Zero, nil
	}
	coeffDigits := len(d.Coefficient().String())
	if d.IsNegative() && coeffDigits > 0 {
		coeffDigits--
	}
	// Magnitude = coeffDigits + exp (approx log10(|d|) + 1); cap both magnitude and precision.
	if coeffDigits > maxExprIntermediateDigits*2 || coeffDigits+exp > maxExprAbsExp {
		return decimal.Zero, errNonFiniteExpr
	}
	return d, nil
}

func validateExponentNodes(root ast.Node) error {
	var foundErr error
	ast.Walk(&root, &exponentValidator{err: &foundErr})
	return foundErr
}

type exponentValidator struct {
	err *error
}

func (v *exponentValidator) Visit(node *ast.Node) {
	if *v.err != nil || node == nil || *node == nil {
		return
	}
	bin, ok := (*node).(*ast.BinaryNode)
	if !ok || (bin.Operator != "**" && bin.Operator != "^") {
		return
	}
	if val, ok := literalNumericValue(bin.Right); ok {
		if math.IsNaN(val) || math.IsInf(val, 0) || math.Trunc(val) != val || math.Abs(val) > maxExprExponent {
			*v.err = fmt.Errorf("exponent must be an integer within [-%d, %d]", maxExprExponent, maxExprExponent)
		}
	}
}

func literalNumericValue(node ast.Node) (float64, bool) {
	switch n := node.(type) {
	case *ast.IntegerNode:
		return float64(n.Value), true
	case *ast.FloatNode:
		return n.Value, true
	case *ast.UnaryNode:
		if n.Operator == "-" {
			if v, ok := literalNumericValue(n.Node); ok {
				return -v, true
			}
		} else if n.Operator == "+" {
			return literalNumericValue(n.Node)
		}
	}
	return 0, false
}

type decimalEvalEnv struct {
	src             string
	srcRunes        []rune
	vars            map[string]decimal.Decimal
	extras          map[string]any
	trace           *TraceResult
	headers         map[string]string
	body            []byte
	frozenParams    map[string]any
	usage           map[string]any
	now             time.Time
	defaultTimezone string
	chainDepth      int
	evalDepth       int
	evalSteps       int
}

func evalBillingExpr(node ast.Node, src string, env *decimalEvalEnv) (decimal.Decimal, error) {
	if env == nil {
		env = &decimalEvalEnv{src: src}
	}
	if env.src == "" {
		env.src = src
	}
	if env.srcRunes == nil && env.src != "" {
		env.srcRunes = []rune(env.src)
	}
	out, err := evalNode(node, env)
	if err != nil {
		return decimal.Zero, err
	}
	cost, ok := valueAsDecimal(out)
	if !ok {
		return decimal.Zero, fmt.Errorf("expr result is %T, want a finite non-negative number", out)
	}
	if !decimalFiniteNonNegative(cost) {
		return decimal.Zero, errNonFiniteExpr
	}
	cost, err = checkExprDecimalBounds(cost)
	if err != nil {
		return decimal.Zero, err
	}
	return cost, nil
}

func consumeEvalStep(env *decimalEvalEnv) error {
	if env == nil {
		return nil
	}
	env.evalSteps++
	if env.evalSteps > maxExprEvalSteps {
		return fmt.Errorf("expr run error: evaluation exceeded maximum %d steps", maxExprEvalSteps)
	}
	return nil
}

func evalNode(node ast.Node, env *decimalEvalEnv) (any, error) {
	if node == nil {
		return nil, fmt.Errorf("expr run error: missing node")
	}
	if err := consumeEvalStep(env); err != nil {
		return nil, err
	}
	if env != nil {
		env.evalDepth++
		if env.evalDepth > maxExprEvalDepth {
			env.evalDepth--
			return nil, fmt.Errorf("expr run error: evaluation exceeded maximum recursion depth %d", maxExprEvalDepth)
		}
		defer func() { env.evalDepth-- }()
	}
	switch n := node.(type) {
	case *ast.NilNode:
		return nil, nil
	case *ast.BoolNode:
		return n.Value, nil
	case *ast.StringNode:
		return n.Value, nil
	case *ast.BytesNode:
		return n.Value, nil
	case *ast.ConstantNode:
		return normalizeMemberValue(n.Value), nil
	case *ast.IntegerNode:
		return decimal.NewFromInt(int64(n.Value)), nil
	case *ast.FloatNode:
		return decimalFromFloatNode(env, n)
	case *ast.IdentifierNode:
		return evalIdentifier(n.Value, env)
	case *ast.UnaryNode:
		return evalUnary(n, env)
	case *ast.BinaryNode:
		return evalBinary(n, env)
	case *ast.ConditionalNode:
		cond, err := evalNode(n.Cond, env)
		if err != nil {
			return nil, err
		}
		ok, err := truthy(cond)
		if err != nil {
			return nil, err
		}
		if ok {
			return evalNode(n.Exp1, env)
		}
		return evalNode(n.Exp2, env)
	case *ast.ChainNode:
		return evalChain(n, env)
	case *ast.MemberNode:
		return evalMember(n, env)
	case *ast.ArrayNode:
		return evalArray(n, env)
	case *ast.MapNode:
		return evalMap(n, env)
	case *ast.PairNode:
		return evalNode(n.Value, env)
	case *ast.SliceNode:
		return evalSlice(n, env)
	case *ast.CallNode:
		return evalCall(n, env)
	case *ast.BuiltinNode:
		return evalBuiltin(n, env)
	default:
		return nil, fmt.Errorf("expr run error: unsupported expression node %T", node)
	}
}

func evalIdentifier(name string, env *decimalEvalEnv) (any, error) {
	if env != nil {
		if d, ok := env.vars[name]; ok {
			return d, nil
		}
		if env.extras != nil {
			if v, ok := env.extras[name]; ok {
				return normalizeMemberValue(v), nil
			}
		}
	}
	switch name {
	case requestRuleTraceFunction, requestRuleTraceIntFunction, "tier", "fixed", "header", "param", "u", "has", "hour", "minute", "weekday", "month", "day", "max", "min", "abs", "ceil", "floor", "round", "int", "float", "string", "lower", "upper", "trim":
		return nil, fmt.Errorf("expr run error: identifier %q cannot be used as a value", name)
	default:
		return nil, fmt.Errorf("expr run error: unknown identifier %q", name)
	}
}

func evalChain(n *ast.ChainNode, env *decimalEvalEnv) (any, error) {
	env.chainDepth++
	val, err := evalNode(n.Node, env)
	env.chainDepth--
	if errors.Is(err, errOptionalChainNil) {
		return nil, nil
	}
	return val, err
}

func evalMember(n *ast.MemberNode, env *decimalEvalEnv) (any, error) {
	if n.Method {
		return nil, fmt.Errorf("expr run error: method calls are not supported")
	}
	recv, err := evalNode(n.Node, env)
	if err != nil {
		return nil, err
	}
	if recv == nil {
		if n.Optional {
			if env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		return nil, fmt.Errorf("expr run error: cannot access member on nil")
	}
	prop, err := evalNode(n.Property, env)
	if err != nil {
		return nil, err
	}

	// Fast paths for common Go map types.
	switch m := recv.(type) {
	case map[string]any:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		key, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: map key must be a string, got %T", prop)
		}
		val, exists := m[key]
		if !exists {
			return nil, nil
		}
		return normalizeMemberValue(val), nil
	case map[string]decimal.Decimal:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		key, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: map key must be a string, got %T", prop)
		}
		val, exists := m[key]
		if !exists {
			return nil, nil
		}
		return val, nil
	case map[string]float64:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		key, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: map key must be a string, got %T", prop)
		}
		val, exists := m[key]
		if !exists {
			return nil, nil
		}
		return normalizeMemberValue(val), nil
	case map[string]int:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		key, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: map key must be a string, got %T", prop)
		}
		val, exists := m[key]
		if !exists {
			return nil, nil
		}
		return decimal.NewFromInt(int64(val)), nil
	case map[string]string:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		key, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: map key must be a string, got %T", prop)
		}
		val, exists := m[key]
		if !exists {
			return nil, nil
		}
		return val, nil
	case *exprMap:
		if m == nil {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		val, exists, err := m.get(env, prop)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, nil
		}
		return normalizeMemberValue(val), nil
	}

	rv := reflect.ValueOf(recv)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			if n.Optional {
				if env.chainDepth > 0 {
					return nil, errOptionalChainNil
				}
				return nil, nil
			}
			return nil, fmt.Errorf("expr run error: cannot access member %v on nil", prop)
		}
		rv = rv.Elem()
	}

	switch rv.Kind() {
	case reflect.Map:
		if rv.IsNil() {
			if n.Optional && env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		kv, ok := convertMapKey(prop, rv.Type().Key())
		if !ok {
			return nil, fmt.Errorf("expr run error: cannot use %T as key for %s", prop, rv.Type())
		}
		mv := rv.MapIndex(kv)
		if !mv.IsValid() {
			return nil, nil
		}
		return normalizeMemberValue(mv.Interface()), nil
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() && n.Optional {
			if env.chainDepth > 0 {
				return nil, errOptionalChainNil
			}
			return nil, nil
		}
		idx, ok := decimalAsInt(prop)
		if !ok {
			return nil, fmt.Errorf("expr run error: slice index must be an integer, got %T", prop)
		}
		length := rv.Len()
		if idx < 0 {
			idx = length + idx
		}
		if idx < 0 || idx >= length {
			return nil, fmt.Errorf("expr run error: index %d out of range [0:%d]", idx, length)
		}
		return normalizeMemberValue(rv.Index(idx).Interface()), nil
	case reflect.String:
		idx, ok := decimalAsInt(prop)
		if !ok {
			return nil, fmt.Errorf("expr run error: string index must be an integer, got %T", prop)
		}
		s := rv.String()
		length := len(s)
		if idx < 0 {
			idx = length + idx
		}
		if idx < 0 || idx >= length {
			return nil, fmt.Errorf("expr run error: index %d out of range [0:%d]", idx, length)
		}
		return string(s[idx]), nil
	case reflect.Struct:
		propName, ok := prop.(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: struct property must be a string, got %T", prop)
		}
		fv, found := lookupExportedStructField(rv, propName)
		if !found {
			return nil, fmt.Errorf("expr run error: unknown struct field %q on %s", propName, rv.Type())
		}
		return normalizeMemberValue(fv.Interface()), nil
	default:
		return nil, fmt.Errorf("expr run error: cannot access member %v on %T", prop, recv)
	}
}

func evalArray(n *ast.ArrayNode, env *decimalEvalEnv) (any, error) {
	out := make([]any, len(n.Nodes))
	for i, item := range n.Nodes {
		v, err := evalNode(item, env)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

type exprMapEntry struct {
	key   any
	value any
}

type exprMap struct {
	entries []exprMapEntry
}

func (m *exprMap) get(env *decimalEvalEnv, key any) (any, bool, error) {
	if m == nil {
		return nil, false, nil
	}
	for _, entry := range m.entries {
		eq, ok, err := exactEquality(env, entry.key, key)
		if err != nil {
			return nil, false, err
		}
		if ok && eq {
			return entry.value, true, nil
		}
	}
	return nil, false, nil
}

func (m *exprMap) set(env *decimalEvalEnv, key, value any) error {
	for i := range m.entries {
		eq, ok, err := exactEquality(env, m.entries[i].key, key)
		if err != nil {
			return err
		}
		if ok && eq {
			m.entries[i].value = value
			return nil
		}
	}
	m.entries = append(m.entries, exprMapEntry{key: key, value: value})
	return nil
}

func evalMap(n *ast.MapNode, env *decimalEvalEnv) (any, error) {
	entries := make([]exprMapEntry, 0, len(n.Pairs))
	allStrings := true
	for _, raw := range n.Pairs {
		pair, ok := raw.(*ast.PairNode)
		if !ok {
			return nil, fmt.Errorf("expr run error: expected map pair node, got %T", raw)
		}
		k, err := evalNode(pair.Key, env)
		if err != nil {
			return nil, err
		}
		if _, isStr := k.(string); !isStr {
			allStrings = false
		}
		v, err := evalNode(pair.Value, env)
		if err != nil {
			return nil, err
		}
		entries = append(entries, exprMapEntry{key: k, value: v})
	}
	if allStrings {
		out := make(map[string]any, len(entries))
		for _, entry := range entries {
			out[entry.key.(string)] = entry.value
		}
		return out, nil
	}
	out := &exprMap{entries: make([]exprMapEntry, 0, len(entries))}
	for _, entry := range entries {
		if err := out.set(env, entry.key, entry.value); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func evalSlice(n *ast.SliceNode, env *decimalEvalEnv) (any, error) {
	target, err := evalNode(n.Node, env)
	if err != nil {
		return nil, err
	}
	if isNilValue(target) {
		return nil, fmt.Errorf("expr run error: cannot slice nil")
	}
	rv := reflect.ValueOf(target)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil, fmt.Errorf("expr run error: cannot slice nil")
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.String, reflect.Slice, reflect.Array:
		length := rv.Len()
		from := 0
		if n.From != nil {
			fv, err := evalNode(n.From, env)
			if err != nil {
				return nil, err
			}
			idx, ok := decimalAsInt(fv)
			if !ok {
				return nil, fmt.Errorf("expr run error: slice start must be an integer, got %T", fv)
			}
			from = idx
		}
		to := length
		if n.To != nil {
			tv, err := evalNode(n.To, env)
			if err != nil {
				return nil, err
			}
			idx, ok := decimalAsInt(tv)
			if !ok {
				return nil, fmt.Errorf("expr run error: slice end must be an integer, got %T", tv)
			}
			to = idx
		}
		if from < 0 {
			from = length + from
		}
		if from < 0 {
			from = 0
		}
		if to < 0 {
			to = length + to
		}
		if to < 0 {
			to = 0
		}
		if to > length {
			to = length
		}
		if from > to {
			from = to
		}
		if rv.Kind() == reflect.Array && !rv.CanAddr() {
			copyVal := reflect.New(rv.Type()).Elem()
			copyVal.Set(rv)
			rv = copyVal
		}
		return rv.Slice(from, to).Interface(), nil
	default:
		return nil, fmt.Errorf("expr run error: cannot slice %T", target)
	}
}

// lookupExportedStructField searches exported struct fields only (never methods),
// matching expr tag, json tag, or Go field name across direct and promoted embedded structs.
func lookupExportedStructField(rv reflect.Value, name string) (reflect.Value, bool) {
	queue := []reflect.Value{rv}
	for len(queue) > 0 {
		levelSize := len(queue)
		var next []reflect.Value
		for i := 0; i < levelSize; i++ {
			cur := queue[i]
			rt := cur.Type()
			// Pass 1: expr tag
			for j := 0; j < rt.NumField(); j++ {
				f := rt.Field(j)
				if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("expr")
				if tag == "-" || tag == "" {
					continue
				}
				if strings.Split(tag, ",")[0] == name {
					fv := cur.Field(j)
					if fv.CanInterface() && fv.Kind() != reflect.Func {
						return fv, true
					}
				}
			}
			// Pass 2: json tag
			for j := 0; j < rt.NumField(); j++ {
				f := rt.Field(j)
				if !f.IsExported() || f.Tag.Get("expr") == "-" {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "" {
					continue
				}
				tagName := strings.Split(tag, ",")[0]
				if tagName != "" && tagName != "-" && tagName == name {
					fv := cur.Field(j)
					if fv.CanInterface() && fv.Kind() != reflect.Func {
						return fv, true
					}
				}
			}
			// Pass 3: Go field name
			for j := 0; j < rt.NumField(); j++ {
				f := rt.Field(j)
				if !f.IsExported() || f.Tag.Get("expr") == "-" {
					continue
				}
				if f.Name == name {
					fv := cur.Field(j)
					if fv.CanInterface() && fv.Kind() != reflect.Func {
						return fv, true
					}
				}
			}
			// Queue embedded structs for the next BFS level.
			for j := 0; j < rt.NumField(); j++ {
				f := rt.Field(j)
				if !f.Anonymous {
					continue
				}
				fv := cur.Field(j)
				for fv.Kind() == reflect.Pointer {
					if fv.IsNil() {
						fv = reflect.Value{}
						break
					}
					fv = fv.Elem()
				}
				if fv.IsValid() && fv.Kind() == reflect.Struct {
					next = append(next, fv)
				}
			}
		}
		queue = next
	}
	return reflect.Value{}, false
}

func convertMapKey(prop any, keyType reflect.Type) (reflect.Value, bool) {
	if prop == nil {
		return reflect.Value{}, false
	}
	switch keyType.Kind() {
	case reflect.String:
		s, ok := prop.(string)
		if !ok {
			return reflect.Value{}, false
		}
		return reflect.ValueOf(s).Convert(keyType), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, ok := decimalAsInt64(prop)
		if !ok {
			return reflect.Value{}, false
		}
		v := reflect.New(keyType).Elem()
		if v.OverflowInt(i) {
			return reflect.Value{}, false
		}
		v.SetInt(i)
		return v, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u, ok := decimalAsUint64(prop)
		if !ok {
			return reflect.Value{}, false
		}
		v := reflect.New(keyType).Elem()
		if v.OverflowUint(u) {
			return reflect.Value{}, false
		}
		v.SetUint(u)
		return v, true
	case reflect.Bool:
		b, ok := prop.(bool)
		if !ok {
			return reflect.Value{}, false
		}
		return reflect.ValueOf(b).Convert(keyType), true
	default:
		pv := reflect.ValueOf(prop)
		if pv.IsValid() && pv.Type().AssignableTo(keyType) {
			return pv, true
		}
		return reflect.Value{}, false
	}
}

func normalizeMemberValue(v any) any {
	if v == nil {
		return nil
	}
	if d, ok := valueAsDecimal(v); ok {
		return d
	}
	switch x := v.(type) {
	case *decimal.Decimal:
		if x == nil {
			return nil
		}
		return *x
	case *float64:
		if x == nil {
			return nil
		}
		if d, ok := valueAsDecimal(*x); ok {
			return d
		}
		return *x
	case *float32:
		if x == nil {
			return nil
		}
		if d, ok := valueAsDecimal(*x); ok {
			return d
		}
		return *x
	case *int:
		if x == nil {
			return nil
		}
		return decimal.NewFromInt(int64(*x))
	case *int64:
		if x == nil {
			return nil
		}
		return decimal.NewFromInt(*x)
	case *string:
		if x == nil {
			return nil
		}
		return *x
	case *bool:
		if x == nil {
			return nil
		}
		return *x
	default:
		return v
	}
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

