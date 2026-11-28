package billingexpr

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/expr-lang/expr/ast"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

var errBoundedStringExceeded = errors.New("bounded string length exceeded")

type boundedStringWriter struct {
	buf   strings.Builder
	limit int
}

func (w *boundedStringWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		return 0, errBoundedStringExceeded
	}
	return w.buf.Write(p)
}

func boundedSprint(v any, limit int) (string, error) {
	if s, ok := v.(string); ok {
		if len(s) > limit {
			return "", fmt.Errorf("expr run error: string length exceeds maximum %d bytes", limit)
		}
		return s, nil
	}
	if d, ok := v.(decimal.Decimal); ok {
		s := d.String()
		if len(s) > limit {
			return "", fmt.Errorf("expr run error: string length exceeds maximum %d bytes", limit)
		}
		return s, nil
	}
	w := &boundedStringWriter{limit: limit}
	if _, err := fmt.Fprint(w, v); err != nil {
		return "", fmt.Errorf("expr run error: string length exceeds maximum %d bytes", limit)
	}
	return w.buf.String(), nil
}

func evalCall(n *ast.CallNode, env *decimalEvalEnv) (any, error) {
	ident, ok := n.Callee.(*ast.IdentifierNode)
	if !ok {
		return nil, fmt.Errorf("expr run error: unsupported callee %T", n.Callee)
	}
	args, err := evalArgs(n.Arguments, env)
	if err != nil {
		return nil, err
	}
	return evalFunction(ident.Value, args, env)
}

func evalBuiltin(n *ast.BuiltinNode, env *decimalEvalEnv) (any, error) {
	args, err := evalArgs(n.Arguments, env)
	if err != nil {
		return nil, err
	}
	return evalFunction(n.Name, args, env)
}

func evalArgs(nodes []ast.Node, env *decimalEvalEnv) ([]any, error) {
	out := make([]any, len(nodes))
	for i, node := range nodes {
		v, err := evalNode(node, env)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func evalFunction(name string, args []any, env *decimalEvalEnv) (any, error) {
	switch name {
	case "tier":
		if len(args) != 2 {
			return nil, fmt.Errorf("expr run error: tier expects 2 arguments")
		}
		label, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: tier name must be a string, got %T", args[0])
		}
		cost, ok := valueAsDecimal(args[1])
		if !ok {
			return nil, fmt.Errorf("expr run error: tier value must be a number, got %T", args[1])
		}
		if env != nil && env.trace != nil {
			env.trace.MatchedTier = label
		}
		return cost, nil
	case "fixed":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: fixed expects 1 argument")
		}
		amount, ok := valueAsDecimal(args[0])
		if !ok {
			return nil, fmt.Errorf("expr run error: fixed amount must be a number, got %T", args[0])
		}
		if !decimalFiniteNonNegative(amount) {
			return nil, errNonFiniteExpr
		}
		scaled, err := checkExprDecimalBounds(amount.Mul(decimal.NewFromInt(1_000_000)))
		if err != nil {
			return nil, err
		}
		view := amount.InexactFloat64()
		if math.IsNaN(view) || math.IsInf(view, 0) {
			return nil, errNonFiniteExpr
		}
		if env != nil && env.trace != nil {
			env.trace.BillingUnit = BillingUnitRequest
			env.trace.FixedPrice = &view
		}
		return scaled, nil
	case requestRuleTraceFunction, requestRuleTraceIntFunction:
		if len(args) != 3 {
			return nil, fmt.Errorf("expr run error: internal trace expects 3 arguments")
		}
		index, ok := decimalAsInt(args[0])
		if !ok {
			return nil, fmt.Errorf("expr run error: internal trace index must be an integer, got %T", args[0])
		}
		matched, err := truthy(args[1])
		if err != nil {
			return nil, err
		}
		if matched && env != nil && env.trace != nil && index >= 0 && index < len(env.trace.RequestRules) {
			env.trace.RequestRules[index].Matched = true
		}
		if !matched {
			return decimal.NewFromInt(1), nil
		}
		multiplier, ok := valueAsDecimal(args[2])
		if !ok {
			return nil, fmt.Errorf("expr run error: request multiplier must be a number, got %T", args[2])
		}
		return multiplier, nil
	case "header":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: header expects 1 argument")
		}
		key, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: header key must be a string, got %T", args[0])
		}
		if env == nil || env.headers == nil {
			return "", nil
		}
		return env.headers[strings.ToLower(strings.TrimSpace(key))], nil
	case "param":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: param expects 1 argument")
		}
		path, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: param path must be a string, got %T", args[0])
		}
		path = strings.TrimSpace(path)
		if path == "" || env == nil {
			return nil, nil
		}
		if len(env.body) > 0 {
			result := gjson.GetBytes(env.body, path)
			if !result.Exists() {
				return nil, nil
			}
			return normalizeMemberValue(result.Value()), nil
		}
		if env.frozenParams != nil {
			if val, exists := env.frozenParams[path]; exists {
				return normalizeMemberValue(val), nil
			}
		}
		return nil, nil
	case "u":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: u expects 1 argument")
		}
		key, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: usage key must be a string, got %T", args[0])
		}
		if env == nil || env.usage == nil {
			return nil, nil
		}
		return normalizeMemberValue(env.usage[strings.TrimSpace(key)]), nil
	case "has":
		if len(args) != 2 {
			return nil, fmt.Errorf("expr run error: has expects 2 arguments")
		}
		substr, ok := args[1].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: has substring must be a string, got %T", args[1])
		}
		if isNilValue(args[0]) || substr == "" {
			return false, nil
		}
		haystack, err := boundedSprint(args[0], maxExprStringConcatBytes)
		if err != nil {
			return nil, err
		}
		return strings.Contains(haystack, substr), nil
	case "hour":
		tz, err := timezoneArg(args)
		if err != nil {
			return nil, err
		}
		return decimal.NewFromInt(int64(env.timeInZone(tz).Hour())), nil
	case "minute":
		tz, err := timezoneArg(args)
		if err != nil {
			return nil, err
		}
		return decimal.NewFromInt(int64(env.timeInZone(tz).Minute())), nil
	case "weekday":
		tz, err := timezoneArg(args)
		if err != nil {
			return nil, err
		}
		return decimal.NewFromInt(int64(env.timeInZone(tz).Weekday())), nil
	case "month":
		tz, err := timezoneArg(args)
		if err != nil {
			return nil, err
		}
		return decimal.NewFromInt(int64(env.timeInZone(tz).Month())), nil
	case "day":
		tz, err := timezoneArg(args)
		if err != nil {
			return nil, err
		}
		return decimal.NewFromInt(int64(env.timeInZone(tz).Day())), nil
	case "len":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: len expects 1 argument")
		}
		if isNilValue(args[0]) {
			return decimal.Zero, nil
		}
		if em, ok := args[0].(*exprMap); ok {
			return decimal.NewFromInt(int64(len(em.entries))), nil
		}
		rv := reflect.ValueOf(args[0])
		for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
			if rv.IsNil() {
				return decimal.Zero, nil
			}
			rv = rv.Elem()
		}
		switch rv.Kind() {
		case reflect.String:
			return decimal.NewFromInt(int64(utf8.RuneCountInString(rv.String()))), nil
		case reflect.Slice, reflect.Array, reflect.Map:
			return decimal.NewFromInt(int64(rv.Len())), nil
		default:
			return nil, fmt.Errorf("expr run error: len not supported on %T", args[0])
		}
	case "int":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: int expects 1 argument")
		}
		if d, ok := valueAsDecimal(args[0]); ok {
			d, err := checkExprDecimalBounds(d)
			if err != nil {
				return nil, err
			}
			return d.Truncate(0), nil
		}
		if s, ok := args[0].(string); ok {
			trimmed := strings.TrimSpace(s)
			if len(trimmed) > maxExprStringParseLen {
				return nil, fmt.Errorf("expr run error: int input exceeds maximum length %d", maxExprStringParseLen)
			}
			d, err := decimal.NewFromString(trimmed)
			if err != nil {
				return nil, fmt.Errorf("expr run error: int cannot parse %q", s)
			}
			d, err = checkExprDecimalBounds(d)
			if err != nil {
				return nil, err
			}
			return d.Truncate(0), nil
		}
		if b, ok := args[0].(bool); ok {
			if b {
				return decimal.NewFromInt(1), nil
			}
			return decimal.Zero, nil
		}
		return nil, fmt.Errorf("expr run error: int cannot convert %T", args[0])
	case "float":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: float expects 1 argument")
		}
		if d, ok := valueAsDecimal(args[0]); ok {
			return checkExprDecimalBounds(d)
		}
		if s, ok := args[0].(string); ok {
			trimmed := strings.TrimSpace(s)
			if len(trimmed) > maxExprStringParseLen {
				return nil, fmt.Errorf("expr run error: float input exceeds maximum length %d", maxExprStringParseLen)
			}
			d, err := decimal.NewFromString(trimmed)
			if err != nil {
				return nil, fmt.Errorf("expr run error: float cannot parse %q", s)
			}
			return checkExprDecimalBounds(d)
		}
		if b, ok := args[0].(bool); ok {
			if b {
				return decimal.NewFromInt(1), nil
			}
			return decimal.Zero, nil
		}
		return nil, fmt.Errorf("expr run error: float cannot convert %T", args[0])
	case "string":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: string expects 1 argument")
		}
		if isNilValue(args[0]) {
			return "", nil
		}
		return boundedSprint(args[0], maxExprStringConcatBytes)
	case "lower", "upper":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: %s expects 1 argument", name)
		}
		if isNilValue(args[0]) {
			return "", nil
		}
		s, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: %s requires a string, got %T", name, args[0])
		}
		if name == "lower" {
			return strings.ToLower(s), nil
		}
		return strings.ToUpper(s), nil
	case "trim":
		if len(args) != 1 && len(args) != 2 {
			return nil, fmt.Errorf("expr run error: trim expects 1 or 2 arguments")
		}
		if isNilValue(args[0]) {
			return "", nil
		}
		s, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: trim requires a string, got %T", args[0])
		}
		if len(args) == 1 {
			return strings.TrimSpace(s), nil
		}
		cutset, ok := args[1].(string)
		if !ok {
			return nil, fmt.Errorf("expr run error: trim cutset must be a string, got %T", args[1])
		}
		return strings.Trim(s, cutset), nil
	case "max", "min":
		if len(args) == 0 {
			return nil, fmt.Errorf("expr run error: %s expects at least 1 argument", name)
		}
		var best decimal.Decimal
		hasBest := false
		updateBest := func(cur decimal.Decimal) {
			if !hasBest {
				best = cur
				hasBest = true
				return
			}
			if name == "max" {
				best = decimal.Max(best, cur)
			} else {
				best = decimal.Min(best, cur)
			}
		}
		var collect func(arg any, depth int) error
		collect = func(arg any, depth int) error {
			if depth > maxMinMaxValidationDepth {
				return fmt.Errorf("expr run error: %s nesting depth exceeded", name)
			}
			if isNilValue(arg) {
				return fmt.Errorf("expr run error: %s requires numbers, got %T", name, arg)
			}
			rv := reflect.ValueOf(arg)
			for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
				if rv.IsNil() {
					return fmt.Errorf("expr run error: %s requires numbers, got %T", name, arg)
				}
				rv = rv.Elem()
			}
			if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
				if rv.Len() == 0 {
					return fmt.Errorf("expr run error: %s cannot operate on empty array", name)
				}
				for i := 0; i < rv.Len(); i++ {
					if err := collect(normalizeMemberValue(rv.Index(i).Interface()), depth+1); err != nil {
						return err
					}
				}
				return nil
			}
			cur, ok := valueAsDecimal(arg)
			if !ok {
				return fmt.Errorf("expr run error: %s requires numbers, got %T", name, arg)
			}
			updateBest(cur)
			return nil
		}
		for _, arg := range args {
			if err := collect(arg, 0); err != nil {
				return nil, err
			}
		}
		if !hasBest {
			return nil, fmt.Errorf("expr run error: %s cannot operate on empty array", name)
		}
		return best, nil
	case "abs", "ceil", "floor":
		if len(args) != 1 {
			return nil, fmt.Errorf("expr run error: %s expects 1 argument", name)
		}
		d, ok := valueAsDecimal(args[0])
		if !ok {
			return nil, fmt.Errorf("expr run error: %s requires a number, got %T", name, args[0])
		}
		d, err := checkExprDecimalBounds(d)
		if err != nil {
			return nil, err
		}
		switch name {
		case "abs":
			return checkExprDecimalBounds(d.Abs())
		case "ceil":
			return checkExprDecimalBounds(d.Ceil())
		default:
			return checkExprDecimalBounds(d.Floor())
		}
	case "round":
		if len(args) != 1 && len(args) != 2 {
			return nil, fmt.Errorf("expr run error: round expects 1 or 2 arguments")
		}
		d, ok := valueAsDecimal(args[0])
		if !ok {
			return nil, fmt.Errorf("expr run error: round requires a number, got %T", args[0])
		}
		d, err := checkExprDecimalBounds(d)
		if err != nil {
			return nil, err
		}
		if len(args) == 1 {
			return checkExprDecimalBounds(d.Round(0))
		}
		places, ok := decimalAsInt(args[1])
		if !ok || places < -16 || places > 16 {
			return nil, fmt.Errorf("expr run error: round precision must be an integer within [-16, 16]")
		}
		return checkExprDecimalBounds(d.Round(int32(places)))
	default:
		return nil, fmt.Errorf("expr run error: unknown function %q", name)
	}
}

func timezoneArg(args []any) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	if len(args) != 1 {
		return "", fmt.Errorf("expr run error: timezone helper expects 1 argument")
	}
	tz, ok := args[0].(string)
	if !ok {
		return "", fmt.Errorf("expr run error: timezone must be a string, got %T", args[0])
	}
	return tz, nil
}

