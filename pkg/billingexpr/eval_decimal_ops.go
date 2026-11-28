package billingexpr

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/shopspring/decimal"
)

func evalUnary(n *ast.UnaryNode, env *decimalEvalEnv) (any, error) {
	v, err := evalNode(n.Node, env)
	if err != nil {
		return nil, err
	}
	switch n.Operator {
	case "!", "not":
		ok, err := truthy(v)
		if err != nil {
			return nil, err
		}
		return !ok, nil
	case "+", "-":
		d, ok := valueAsDecimal(v)
		if !ok {
			return nil, fmt.Errorf("expr run error: unary %s requires a number, got %T", n.Operator, v)
		}
		if n.Operator == "-" {
			return d.Neg(), nil
		}
		return d, nil
	default:
		return nil, fmt.Errorf("expr run error: unsupported unary operator %q", n.Operator)
	}
}

func evalBinary(n *ast.BinaryNode, env *decimalEvalEnv) (any, error) {
	switch n.Operator {
	case "&&", "and":
		left, err := evalNode(n.Left, env)
		if err != nil {
			return nil, err
		}
		ok, err := truthy(left)
		if err != nil {
			return nil, err
		}
		if !ok {
			return false, nil
		}
		right, err := evalNode(n.Right, env)
		if err != nil {
			return nil, err
		}
		return truthy(right)
	case "||", "or":
		left, err := evalNode(n.Left, env)
		if err != nil {
			return nil, err
		}
		ok, err := truthy(left)
		if err != nil {
			return nil, err
		}
		if ok {
			return true, nil
		}
		right, err := evalNode(n.Right, env)
		if err != nil {
			return nil, err
		}
		return truthy(right)
	case "??":
		left, err := evalNode(n.Left, env)
		if err != nil {
			return nil, err
		}
		if !isNilValue(left) {
			return left, nil
		}
		return evalNode(n.Right, env)
	}

	left, err := evalNode(n.Left, env)
	if err != nil {
		return nil, err
	}
	right, err := evalNode(n.Right, env)
	if err != nil {
		return nil, err
	}

	switch n.Operator {
	case "==", "!=", "<", "<=", ">", ">=":
		return compareValues(env, n.Operator, left, right)
	case "+", "-", "*", "/", "%", "**", "^":
		return evalArithmetic(n.Operator, left, right)
	case "in":
		return evalIn(env, left, right)
	case "not in":
		found, err := evalIn(env, left, right)
		if err != nil {
			return nil, err
		}
		return !found, nil
	case "contains", "startsWith", "endsWith":
		return evalStringBinary(n.Operator, left, right)
	case "matches":
		return evalMatches(left, right)
	default:
		return nil, fmt.Errorf("expr run error: unsupported operator %q", n.Operator)
	}
}

func evalIn(env *decimalEvalEnv, needle, haystack any) (bool, error) {
	if isNilValue(haystack) {
		return false, nil
	}
	if em, ok := haystack.(*exprMap); ok {
		_, found, err := em.get(env, needle)
		if err != nil {
			return false, err
		}
		return found, nil
	}
	rv := reflect.ValueOf(haystack)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return false, nil
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			if err := consumeEvalStep(env); err != nil {
				return false, err
			}
			elem := normalizeMemberValue(rv.Index(i).Interface())
			eq, err := compareValues(env, "==", needle, elem)
			if err != nil {
				return false, err
			}
			if eq {
				return true, nil
			}
		}
		return false, nil
	case reflect.Map:
		if rv.IsNil() {
			return false, nil
		}
		kv, ok := convertMapKey(needle, rv.Type().Key())
		if !ok {
			return false, nil
		}
		return rv.MapIndex(kv).IsValid(), nil
	case reflect.Struct:
		name, ok := needle.(string)
		if !ok {
			return false, fmt.Errorf("expr run error: struct key for 'in' must be a string, got %T", needle)
		}
		_, found := lookupExportedStructField(rv, name)
		return found, nil
	default:
		return false, fmt.Errorf("expr run error: operator 'in' not defined on %T", haystack)
	}
}

func evalStringBinary(op string, left, right any) (bool, error) {
	rs, rOK := right.(string)
	if !rOK {
		return false, fmt.Errorf("expr run error: operator %s requires string right operand, got %T", op, right)
	}
	if isNilValue(left) {
		return false, nil
	}
	ls, lOK := left.(string)
	if !lOK {
		return false, fmt.Errorf("expr run error: operator %s requires string left operand, got %T", op, left)
	}
	switch op {
	case "contains":
		return strings.Contains(ls, rs), nil
	case "startsWith":
		return strings.HasPrefix(ls, rs), nil
	case "endsWith":
		return strings.HasSuffix(ls, rs), nil
	default:
		return false, fmt.Errorf("expr run error: unsupported string operator %q", op)
	}
}

func evalMatches(left, right any) (bool, error) {
	pattern, ok := right.(string)
	if !ok {
		return false, fmt.Errorf("expr run error: operator matches requires string pattern, got %T", right)
	}
	re, err := compileExprRegex(pattern)
	if err != nil {
		return false, err
	}
	if isNilValue(left) {
		return false, nil
	}
	ls, ok := left.(string)
	if !ok {
		return false, fmt.Errorf("expr run error: operator matches requires string left operand, got %T", left)
	}
	return re.MatchString(ls), nil
}

func compileExprRegex(pattern string) (*regexp.Regexp, error) {
	if len(pattern) > maxExprRegexLen {
		return nil, fmt.Errorf("expr run error: regex pattern exceeds maximum length %d", maxExprRegexLen)
	}
	if re, ok := exprRegexCache.Get(pattern); ok {
		return re, nil
	}
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("expr run error: invalid regex %q: %w", pattern, err)
	}
	exprRegexCache.Set(pattern, compiled)
	return compiled, nil
}

func evalArithmetic(op string, left, right any) (any, error) {
	if op == "+" {
		if ls, lOK := left.(string); lOK {
			if rs, rOK := right.(string); rOK {
				if len(ls)+len(rs) > maxExprStringConcatBytes {
					return nil, fmt.Errorf("expr run error: string length exceeds maximum %d bytes", maxExprStringConcatBytes)
				}
				return ls + rs, nil
			}
		}
	}
	ld, lOK := valueAsDecimal(left)
	rd, rOK := valueAsDecimal(right)
	if !lOK || !rOK {
		return nil, fmt.Errorf("expr run error: operator %s requires numbers, got %T and %T", op, left, right)
	}
	switch op {
	case "+":
		return checkExprDecimalBounds(ld.Add(rd))
	case "-":
		return checkExprDecimalBounds(ld.Sub(rd))
	case "*":
		return checkExprDecimalBounds(ld.Mul(rd))
	case "/":
		if rd.IsZero() {
			return nil, errNonFiniteExpr
		}
		return checkExprDecimalBounds(ld.Div(rd))
	case "%":
		if rd.IsZero() {
			return nil, errNonFiniteExpr
		}
		return checkExprDecimalBounds(ld.Mod(rd))
	case "**", "^":
		if !rd.Equal(rd.Truncate(0)) || rd.Abs().GreaterThan(decimal.NewFromInt(maxExprExponent)) {
			return nil, fmt.Errorf("expr run error: exponent must be an integer within [-%d, %d]", maxExprExponent, maxExprExponent)
		}
		if ld.IsZero() && rd.IsNegative() {
			return nil, errNonFiniteExpr
		}
		checkedLD, err := checkExprDecimalBounds(ld)
		if err != nil {
			return nil, err
		}
		ld = checkedLD
		// Pre-check estimated magnitude and fractional-digit expansion before calling
		// Pow to avoid huge big.Int allocation on chained powers or fractional bases
		// like 1.0000001**32.
		expInt := rd.IntPart()
		if ld.Equal(decimal.NewFromInt(1)) {
			return decimal.NewFromInt(1), nil
		}
		if ld.Equal(decimal.NewFromInt(-1)) {
			if expInt%2 == 0 {
				return decimal.NewFromInt(1), nil
			}
			return decimal.NewFromInt(-1), nil
		}
		if !ld.IsZero() && expInt != 0 {
			absExp := expInt
			if absExp < 0 {
				absExp = -absExp
			}
			if ld.Exponent() < 0 && int64(-ld.Exponent())*absExp > maxExprAbsExp {
				return nil, errNonFiniteExpr
			}
			f, _ := ld.Abs().Float64()
			if math.IsInf(f, 0) || math.IsNaN(f) || f <= 0 {
				return nil, errNonFiniteExpr
			}
			estLog10 := math.Abs(float64(expInt) * math.Log10(f))
			if math.IsInf(estLog10, 0) || math.IsNaN(estLog10) || estLog10 > float64(maxExprAbsExp) {
				return nil, errNonFiniteExpr
			}
		}
		return checkExprDecimalBounds(ld.Pow(rd))
	default:
		return nil, fmt.Errorf("expr run error: unsupported operator %q", op)
	}
}


func decimalFromFloatNode(env *decimalEvalEnv, node *ast.FloatNode) (decimal.Decimal, error) {
	if math.IsNaN(node.Value) || math.IsInf(node.Value, 0) {
		return decimal.Zero, errNonFiniteExpr
	}
	var srcRunes []rune
	if env != nil {
		srcRunes = env.srcRunes
		if srcRunes == nil && env.src != "" {
			srcRunes = []rune(env.src)
			env.srcRunes = srcRunes
		}
	}
	if d, ok := decimalFromLocation(srcRunes, node.Location(), node.Value); ok {
		return checkExprDecimalBounds(d)
	}
	return checkExprDecimalBounds(decimal.NewFromFloat(node.Value))
}

func decimalFromLocation(srcRunes []rune, loc file.Location, expected float64) (decimal.Decimal, bool) {
	if loc.From < 0 || loc.To <= loc.From || loc.To > len(srcRunes) {
		return decimal.Zero, false
	}
	lit := strings.ReplaceAll(string(srcRunes[loc.From:loc.To]), "_", "")
	if lit == "" || len(lit) > maxExprStringParseLen {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(lit)
	if err != nil {
		return decimal.Zero, false
	}
	d, err = checkExprDecimalBounds(d)
	if err != nil {
		return decimal.Zero, false
	}
	if d.InexactFloat64() != expected {
		return decimal.Zero, false
	}
	return d, true
}

func finiteTokenParamDecimal(name string, v float64) (decimal.Decimal, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return decimal.Zero, fmt.Errorf("expr param %s must be finite", name)
	}
	return decimal.NewFromFloat(v), nil
}

func tokenParamsAsDecimals(params TokenParams, imageCount int) (map[string]decimal.Decimal, error) {
	vars := map[string]decimal.Decimal{
		"image_count": decimal.NewFromInt(int64(imageCount)),
	}
	for _, pair := range []struct {
		name string
		val  float64
	}{
		{"p", params.P},
		{"c", params.C},
		{"len", params.Len},
		{"cr", params.CR},
		{"cc", params.CC},
		{"cc1h", params.CC1h},
		{"cc12h", params.CC12h},
		{"img", params.Img},
		{"img_cr", params.ImgCR},
		{"img_o", params.ImgO},
		{"ai", params.AI},
		{"ao", params.AO},
	} {
		d, err := finiteTokenParamDecimal(pair.name, pair.val)
		if err != nil {
			return nil, err
		}
		vars[pair.name] = d
	}
	return vars, nil
}

func valueAsDecimal(v any) (decimal.Decimal, bool) {
	switch x := v.(type) {
	case decimal.Decimal:
		return x, true
	case int:
		return decimal.NewFromInt(int64(x)), true
	case int8:
		return decimal.NewFromInt(int64(x)), true
	case int16:
		return decimal.NewFromInt(int64(x)), true
	case int32:
		return decimal.NewFromInt(int64(x)), true
	case int64:
		return decimal.NewFromInt(x), true
	case uint:
		if uint64(x) > uint64(math.MaxInt64) {
			return decimal.Zero, false
		}
		return decimal.NewFromInt(int64(x)), true
	case uint8:
		return decimal.NewFromInt(int64(x)), true
	case uint16:
		return decimal.NewFromInt(int64(x)), true
	case uint32:
		return decimal.NewFromInt(int64(x)), true
	case uint64:
		if x > uint64(math.MaxInt64) {
			return decimal.Zero, false
		}
		return decimal.NewFromInt(int64(x)), true
	case float32:
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(float64(x)), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(x), true
	default:
		return decimal.Zero, false
	}
}

func decimalAsInt(v any) (int, bool) {
	i64, ok := decimalAsInt64(v)
	if !ok {
		return 0, false
	}
	if i64 > math.MaxInt || i64 < math.MinInt {
		return 0, false
	}
	return int(i64), true
}

func decimalAsInt64(v any) (int64, bool) {
	d, ok := valueAsDecimal(v)
	if !ok {
		return 0, false
	}
	d, err := checkExprDecimalBounds(d)
	if err != nil {
		return 0, false
	}
	if !d.Equal(d.Truncate(0)) {
		return 0, false
	}
	bi := d.BigInt()
	if !bi.IsInt64() {
		return 0, false
	}
	return bi.Int64(), true
}

func decimalAsUint64(v any) (uint64, bool) {
	d, ok := valueAsDecimal(v)
	if !ok || d.IsNegative() {
		return 0, false
	}
	d, err := checkExprDecimalBounds(d)
	if err != nil {
		return 0, false
	}
	if !d.Equal(d.Truncate(0)) {
		return 0, false
	}
	bi := d.BigInt()
	if !bi.IsUint64() {
		return 0, false
	}
	return bi.Uint64(), true
}

func decimalFiniteNonNegative(d decimal.Decimal) bool {
	return !d.IsNegative()
}

func truthy(v any) (bool, error) {
	if isNilValue(v) {
		return false, nil
	}
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		return x != "", nil
	default:
		if d, ok := valueAsDecimal(v); ok {
			return !d.IsZero(), nil
		}
		return false, fmt.Errorf("expr run error: cannot use %T as a condition", v)
	}
}

func compareValues(env *decimalEvalEnv, op string, left, right any) (bool, error) {
	if op == "==" || op == "!=" {
		eq, ok, err := exactEquality(env, left, right)
		if err != nil {
			return false, err
		}
		if ok {
			if op == "!=" {
				return !eq, nil
			}
			return eq, nil
		}
	}
	if ls, lOK := left.(string); lOK {
		if rs, rOK := right.(string); rOK {
			switch op {
			case "<":
				return ls < rs, nil
			case "<=":
				return ls <= rs, nil
			case ">":
				return ls > rs, nil
			case ">=":
				return ls >= rs, nil
			}
		}
	}
	ld, lOK := valueAsDecimal(left)
	rd, rOK := valueAsDecimal(right)
	if !lOK || !rOK {
		if op == "==" {
			return false, nil
		}
		if op == "!=" {
			return true, nil
		}
		return false, fmt.Errorf("expr run error: cannot compare %T and %T", left, right)
	}
	cmp := ld.Cmp(rd)
	switch op {
	case "==":
		return cmp == 0, nil
	case "!=":
		return cmp != 0, nil
	case "<":
		return cmp < 0, nil
	case "<=":
		return cmp <= 0, nil
	case ">":
		return cmp > 0, nil
	case ">=":
		return cmp >= 0, nil
	default:
		return false, fmt.Errorf("expr run error: unsupported operator %q", op)
	}
}

const maxExactEqualityDepth = 16

func exactEquality(env *decimalEvalEnv, left, right any) (eq bool, handled bool, err error) {
	return exactEqualityDepth(env, left, right, 0)
}

func asExprMapEntries(v any) ([]exprMapEntry, bool) {
	if em, ok := v.(*exprMap); ok {
		if em == nil {
			return nil, true
		}
		return em.entries, true
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil, false
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Map {
		return nil, false
	}
	entries := make([]exprMapEntry, 0, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		entries = append(entries, exprMapEntry{
			key:   normalizeMemberValue(iter.Key().Interface()),
			value: normalizeMemberValue(iter.Value().Interface()),
		})
	}
	return entries, true
}

func exactEqualityDepth(env *decimalEvalEnv, left, right any, depth int) (eq bool, handled bool, err error) {
	if err := consumeEvalStep(env); err != nil {
		return false, false, err
	}
	if depth > maxExactEqualityDepth {
		return false, true, nil
	}
	lNil := isNilValue(left)
	rNil := isNilValue(right)
	if lNil || rNil {
		return lNil && rNil, true, nil
	}
	if ls, lok := left.(string); lok {
		rs, rok := right.(string)
		return rok && ls == rs, true, nil
	}
	if _, rok := right.(string); rok {
		return false, true, nil
	}
	if lb, lok := left.(bool); lok {
		rb, rok := right.(bool)
		return rok && lb == rb, true, nil
	}
	if _, rok := right.(bool); rok {
		return false, true, nil
	}
	if ld, lok := valueAsDecimal(left); lok {
		if rd, rok := valueAsDecimal(right); rok {
			return ld.Cmp(rd) == 0, true, nil
		}
		return false, true, nil
	}
	if _, rok := valueAsDecimal(right); rok {
		return false, true, nil
	}
	if lm, lok := asExprMapEntries(left); lok {
		rm, rok := asExprMapEntries(right)
		if !rok || len(lm) != len(rm) {
			return false, true, nil
		}
		for _, le := range lm {
			matched := false
			for _, re := range rm {
				keyEq, keyHandled, err := exactEqualityDepth(env, le.key, re.key, depth+1)
				if err != nil {
					return false, false, err
				}
				if keyHandled && keyEq {
					valEq, valHandled, err := exactEqualityDepth(env, normalizeMemberValue(le.value), normalizeMemberValue(re.value), depth+1)
					if err != nil {
						return false, false, err
					}
					if !valHandled || !valEq {
						return false, true, nil
					}
					matched = true
					break
				}
			}
			if !matched {
				return false, true, nil
			}
		}
		return true, true, nil
	}
	if _, rok := asExprMapEntries(right); rok {
		return false, true, nil
	}
	lv := reflect.ValueOf(left)
	for lv.Kind() == reflect.Pointer || lv.Kind() == reflect.Interface {
		if lv.IsNil() {
			break
		}
		lv = lv.Elem()
	}
	rv := reflect.ValueOf(right)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			break
		}
		rv = rv.Elem()
	}
	lSeq := lv.IsValid() && (lv.Kind() == reflect.Slice || lv.Kind() == reflect.Array)
	rSeq := rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array)
	if lSeq || rSeq {
		if !lSeq || !rSeq || lv.Len() != rv.Len() {
			return false, true, nil
		}
		for i := 0; i < lv.Len(); i++ {
			elemEq, elemHandled, err := exactEqualityDepth(
				env,
				normalizeMemberValue(lv.Index(i).Interface()),
				normalizeMemberValue(rv.Index(i).Interface()),
				depth+1,
			)
			if err != nil {
				return false, false, err
			}
			if !elemHandled || !elemEq {
				return false, true, nil
			}
		}
		return true, true, nil
	}
	return false, false, nil
}
