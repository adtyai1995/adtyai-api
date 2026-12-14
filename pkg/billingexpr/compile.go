package billingexpr

import (
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
	"github.com/tidwall/gjson"
)

const (
	maxCacheSize       = 1024
	maxExprSourceBytes = 16 * 1024
	maxExprASTNodes    = 2048
	maxExprASTDepth    = 64
)

// DefaultExprVersion is used when an expression string has no version prefix.
const DefaultExprVersion = 1

const (
	requestRuleTraceFunction    = "_trace"
	requestRuleTraceIntFunction = "_trace_int"
)

// ParseExprVersion extracts the version tag and body from an expression string.
// Format: "v1:tier(...)" → version=1, body="tier(...)".
// No prefix defaults to DefaultExprVersion.
func ParseExprVersion(exprStr string) (version int, body string) {
	if strings.HasPrefix(exprStr, "v1:") {
		return 1, exprStr[3:]
	}
	return DefaultExprVersion, exprStr
}

// requestRulePatcher adds trace side effects to existing request multipliers
// without changing the stored expression or its numeric result.
type requestRulePatcher struct {
	requestRules         []RequestRuleTrace
	restrictedIdentifier string
}

func (p *requestRulePatcher) Visit(node *ast.Node) {
	if identifier, ok := (*node).(*ast.IdentifierNode); ok {
		switch identifier.Value {
		case requestRuleTraceFunction, requestRuleTraceIntFunction:
			p.restrictedIdentifier = identifier.Value
		}
		return
	}

	conditional, ok := (*node).(*ast.ConditionalNode)
	if !ok || !conditional.Ternary || !usesRequestProbe(conditional.Cond) {
		return
	}
	multiplier, ok := requestRuleNumber(conditional.Exp1)
	fallback, fallbackOK := requestRuleNumber(conditional.Exp2)
	if !ok || !fallbackOK || fallback != 1 {
		return
	}

	ruleIndex := len(p.requestRules)
	p.requestRules = append(p.requestRules, RequestRuleTrace{
		Cond:       conditional.Cond.String(),
		Multiplier: multiplier,
	})

	traceFunction := requestRuleTraceFunction
	// Keep the original literal node so decimal evaluation can recover the
	// source text of multipliers that are not exactly representable in float64.
	multiplierNode := conditional.Exp1
	if _, multiplierIsInt := conditional.Exp1.(*ast.IntegerNode); multiplierIsInt {
		if _, fallbackIsInt := conditional.Exp2.(*ast.IntegerNode); fallbackIsInt {
			traceFunction = requestRuleTraceIntFunction
		}
	}

	ast.Patch(node, &ast.CallNode{
		Callee: &ast.IdentifierNode{Value: traceFunction},
		Arguments: []ast.Node{
			&ast.IntegerNode{Value: ruleIndex},
			conditional.Cond,
			multiplierNode,
		},
	})
}

func requestRuleNumber(node ast.Node) (float64, bool) {
	switch value := node.(type) {
	case *ast.IntegerNode:
		return float64(value.Value), true
	case *ast.FloatNode:
		return value.Value, true
	default:
		return 0, false
	}
}

func usesRequestProbe(node ast.Node) bool {
	return ast.Find(node, func(node ast.Node) bool {
		identifier, ok := node.(*ast.IdentifierNode)
		if !ok {
			return false
		}
		switch identifier.Value {
		case "param", "header", "hour", "minute", "weekday", "month", "day":
			return true
		default:
			return false
		}
	}) != nil
}

type cachedEntry struct {
	rawExpr        string
	tree           ast.Node
	body           string
	bodyRunes      []rune
	usedVars       map[string]bool
	usedUsageKeys  map[string]bool
	usedHeaderKeys map[string]bool
	usedParamPaths map[string]bool
	requestRules   []RequestRuleTrace
	version        int
	fixedPricing   bool
}

type boundedFIFOCache[V any] struct {
	mu       sync.RWMutex
	capacity int
	entries  map[string]V
	ring     []string
	cursor   int
	full     bool
}

func newBoundedFIFOCache[V any](capacity int) *boundedFIFOCache[V] {
	return &boundedFIFOCache[V]{
		capacity: capacity,
		entries:  make(map[string]V, min(capacity, 64)),
		ring:     make([]string, capacity),
	}
}

func (c *boundedFIFOCache[V]) Get(key string) (V, bool) {
	c.mu.RLock()
	val, ok := c.entries[key]
	c.mu.RUnlock()
	return val, ok
}

func (c *boundedFIFOCache[V]) Set(key string, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		c.entries[key] = val
		return
	}
	if c.capacity <= 0 {
		return
	}
	if c.full {
		delete(c.entries, c.ring[c.cursor])
	}
	c.ring[c.cursor] = key
	c.cursor++
	if c.cursor >= c.capacity {
		c.cursor = 0
		c.full = true
	}
	c.entries[key] = val
}

func (c *boundedFIFOCache[V]) Clear() {
	c.mu.Lock()
	c.entries = make(map[string]V, min(c.capacity, 64))
	clear(c.ring)
	c.cursor = 0
	c.full = false
	c.mu.Unlock()
}

func (c *boundedFIFOCache[V]) Len() int {
	c.mu.RLock()
	n := len(c.entries)
	c.mu.RUnlock()
	return n
}

// CacheLen returns the current number of entries in the global compiled
// expression cache.
func CacheLen() int {
	return cache.Len()
}

var cache = newBoundedFIFOCache[*cachedEntry](maxCacheSize)

func validateExprASTBounds(node ast.Node, depth int, count *int) error {
	if node == nil {
		return nil
	}
	if depth > maxExprASTDepth {
		return fmt.Errorf("expression exceeds maximum AST depth %d", maxExprASTDepth)
	}
	*count++
	if *count > maxExprASTNodes {
		return fmt.Errorf("expression exceeds maximum AST node count %d", maxExprASTNodes)
	}
	switch n := node.(type) {
	case *ast.NilNode, *ast.IdentifierNode, *ast.IntegerNode, *ast.FloatNode,
		*ast.BoolNode, *ast.StringNode, *ast.BytesNode, *ast.ConstantNode, *ast.PointerNode:
		return nil
	case *ast.UnaryNode:
		return validateExprASTBounds(n.Node, depth+1, count)
	case *ast.BinaryNode:
		if err := validateExprASTBounds(n.Left, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.Right, depth+1, count)
	case *ast.ChainNode:
		return validateExprASTBounds(n.Node, depth+1, count)
	case *ast.MemberNode:
		if err := validateExprASTBounds(n.Node, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.Property, depth+1, count)
	case *ast.SliceNode:
		if err := validateExprASTBounds(n.Node, depth+1, count); err != nil {
			return err
		}
		if err := validateExprASTBounds(n.From, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.To, depth+1, count)
	case *ast.CallNode:
		if err := validateExprASTBounds(n.Callee, depth+1, count); err != nil {
			return err
		}
		for _, arg := range n.Arguments {
			if err := validateExprASTBounds(arg, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case *ast.BuiltinNode:
		for _, arg := range n.Arguments {
			if err := validateExprASTBounds(arg, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case *ast.PredicateNode:
		return validateExprASTBounds(n.Node, depth+1, count)
	case *ast.VariableDeclaratorNode:
		if err := validateExprASTBounds(n.Value, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.Expr, depth+1, count)
	case *ast.SequenceNode:
		for _, item := range n.Nodes {
			if err := validateExprASTBounds(item, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case *ast.ConditionalNode:
		if err := validateExprASTBounds(n.Cond, depth+1, count); err != nil {
			return err
		}
		if err := validateExprASTBounds(n.Exp1, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.Exp2, depth+1, count)
	case *ast.ArrayNode:
		for _, item := range n.Nodes {
			if err := validateExprASTBounds(item, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case *ast.MapNode:
		for _, pair := range n.Pairs {
			if err := validateExprASTBounds(pair, depth+1, count); err != nil {
				return err
			}
		}
		return nil
	case *ast.PairNode:
		if err := validateExprASTBounds(n.Key, depth+1, count); err != nil {
			return err
		}
		return validateExprASTBounds(n.Value, depth+1, count)
	default:
		return fmt.Errorf("unsupported expression syntax %T", node)
	}
}

// compileEnvPrototypeV1 is the v1 type-checking prototype used at compile time.
var compileEnvPrototypeV1 = map[string]any{
	"image_count": float64(1),
	"p":           float64(0),
	"c":           float64(0),
	"len":         float64(0),
	"cr":          float64(0),
	"cc":          float64(0),
	"cc1h":        float64(0),
	"cc12h":       float64(0),
	"img":         float64(0),
	"img_cr":      float64(0),
	"img_o":       float64(0),
	"ai":          float64(0),
	"ao":          float64(0),
	"tier":        func(string, float64) float64 { return 0 },
	"fixed":       func(float64) float64 { return 0 },
	"_trace":      func(int, bool, float64) float64 { return 1 },
	"_trace_int":  func(int, bool, int) int { return 1 },
	"header":      func(string) string { return "" },
	"param":       func(string) any { return nil },
	"u":           func(string) any { return nil },
	"has":         func(any, string) bool { return false },
	"abs":         math.Abs,
	"ceil":        math.Ceil,
	"floor":       math.Floor,
}

// lenBuiltinPatcher restores builtin len(...) calls that parser.ParseWithConfig
// parses as CallNode{Callee: IdentifierNode{"len"}} because compileEnvPrototypeV1
// also exposes bare "len" as the float64 context-length variable.
type lenBuiltinPatcher struct{}

func (lenBuiltinPatcher) Visit(node *ast.Node) {
	call, ok := (*node).(*ast.CallNode)
	if !ok {
		return
	}
	callee, ok := call.Callee.(*ast.IdentifierNode)
	if !ok || callee.Value != "len" {
		return
	}
	ast.Patch(node, &ast.BuiltinNode{
		Name:      "len",
		Arguments: call.Arguments,
	})
}

var roundCompileOption = expr.Function(
	"round",
	func(params ...any) (any, error) { return float64(0), nil },
	new(func(float64) float64),
	new(func(int) float64),
	new(func(float64, int) float64),
	new(func(int, int) float64),
	new(func(float64, float64) float64),
	new(func(int, float64) float64),
)

func newTimezoneCompileOption(name string) expr.Option {
	return expr.Function(
		name,
		func(params ...any) (any, error) { return 0, nil },
		new(func() int),
		new(func(string) int),
	)
}

var supportedCompileBuiltins = []string{
	"len", "min", "max", "int", "float", "string", "lower", "upper", "trim",
}

var supportedExprCallNames = map[string]bool{
	"tier": true, "fixed": true, "header": true, "param": true, "u": true, "has": true,
	"hour": true, "minute": true, "weekday": true, "month": true, "day": true,
	"max": true, "min": true, "abs": true, "ceil": true, "floor": true, "round": true,
	"len": true, "int": true, "float": true, "string": true, "lower": true, "upper": true, "trim": true,
}

var supportedExprBuiltinNames = map[string]bool{
	"len": true, "min": true, "max": true, "int": true, "float": true, "string": true,
	"lower": true, "upper": true, "trim": true, "round": true, "abs": true, "ceil": true, "floor": true,
}

var nonValueExprIdentifiers = map[string]bool{
	"tier": true, "fixed": true, "header": true, "param": true, "u": true, "has": true,
	"hour": true, "minute": true, "weekday": true, "month": true, "day": true,
	"max": true, "min": true, "abs": true, "ceil": true, "floor": true, "round": true,
	"int": true, "float": true, "string": true, "lower": true, "upper": true, "trim": true,
}

type exprTreeValidator struct {
	err         error
	callCallees map[ast.Node]bool
}

func (v *exprTreeValidator) Visit(node *ast.Node) {
	if v.err != nil || node == nil || *node == nil {
		return
	}
	switch n := (*node).(type) {
	case *ast.NilNode, *ast.BoolNode, *ast.StringNode, *ast.ConstantNode,
		*ast.IntegerNode, *ast.FloatNode, *ast.ConditionalNode, *ast.ChainNode,
		*ast.MemberNode, *ast.ArrayNode, *ast.MapNode, *ast.PairNode, *ast.SliceNode:
		return
	case *ast.IdentifierNode:
		if n.Value == "$env" {
			v.err = fmt.Errorf("identifier %q is not supported", n.Value)
			return
		}
		if nonValueExprIdentifiers[n.Value] && !v.callCallees[n] {
			v.err = fmt.Errorf("identifier %q cannot be used as a value", n.Value)
		}
	case *ast.UnaryNode:
		switch n.Operator {
		case "!", "not", "+", "-":
		default:
			v.err = fmt.Errorf("unsupported unary operator %q", n.Operator)
		}
	case *ast.BinaryNode:
		switch n.Operator {
		case "&&", "and", "||", "or", "??",
			"==", "!=", "<", "<=", ">", ">=",
			"+", "-", "*", "/", "%", "**", "^",
			"in", "not in", "contains", "startsWith", "endsWith", "matches":
		default:
			v.err = fmt.Errorf("unsupported operator %q", n.Operator)
		}
	case *ast.BuiltinNode:
		if !supportedExprBuiltinNames[n.Name] {
			v.err = fmt.Errorf("unsupported builtin %q", n.Name)
		}
	case *ast.CallNode:
		ident, ok := n.Callee.(*ast.IdentifierNode)
		if !ok {
			v.err = fmt.Errorf("unsupported call target %T", n.Callee)
			return
		}
		if !supportedExprCallNames[ident.Value] {
			v.err = fmt.Errorf("unsupported function %q", ident.Value)
			return
		}
		if ident.Value == "param" || ident.Value == "header" {
			if len(n.Arguments) != 1 {
				v.err = fmt.Errorf("%s() requires one string literal argument", ident.Value)
				return
			}
			if _, ok := n.Arguments[0].(*ast.StringNode); !ok {
				v.err = fmt.Errorf("%s() requires one string literal argument", ident.Value)
			}
		}
	default:
		v.err = fmt.Errorf("unsupported expression syntax %T", *node)
	}
}

func validateSupportedExprTree(root ast.Node) error {
	callees := make(map[ast.Node]bool)
	ast.Find(root, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallNode); ok && call.Callee != nil {
			callees[call.Callee] = true
		}
		return false
	})
	v := &exprTreeValidator{callCallees: callees}
	ast.Walk(&root, v)
	return v.err
}

func isNumericReflectKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	default:
		return false
	}
}

const maxMinMaxValidationDepth = 16

func validateMinMaxConstantValue(name string, val any, depth int) error {
	if depth > maxMinMaxValidationDepth {
		return fmt.Errorf("invalid argument for %s (nesting depth exceeded)", name)
	}
	if val == nil {
		return fmt.Errorf("invalid argument for %s (type nil)", name)
	}
	rv := reflect.ValueOf(val)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return fmt.Errorf("invalid argument for %s (type nil)", name)
		}
		rv = rv.Elem()
	}
	if isNumericReflectKind(rv.Kind()) {
		return nil
	}
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		if rv.Len() == 0 {
			return fmt.Errorf("invalid argument for %s (empty array)", name)
		}
		for i := 0; i < rv.Len(); i++ {
			if err := validateMinMaxConstantValue(name, rv.Index(i).Interface(), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("invalid argument for %s (type %T)", name, val)
}

func unwrapChainNode(n ast.Node) ast.Node {
	for {
		ch, ok := n.(*ast.ChainNode)
		if !ok || ch == nil {
			return n
		}
		n = ch.Node
	}
}

func constIntNode(n ast.Node) (int, bool) {
	n = unwrapChainNode(n)
	switch v := n.(type) {
	case *ast.IntegerNode:
		return v.Value, true
	case *ast.ConstantNode:
		switch c := v.Value.(type) {
		case int:
			return c, true
		case int64:
			return int(c), true
		}
	case *ast.UnaryNode:
		inner, ok := constIntNode(v.Node)
		if !ok {
			return 0, false
		}
		if v.Operator == "-" {
			return -inner, true
		}
		if v.Operator == "+" {
			return inner, true
		}
	}
	return 0, false
}

func constStringNode(n ast.Node) (string, bool) {
	n = unwrapChainNode(n)
	switch v := n.(type) {
	case *ast.StringNode:
		return v.Value, true
	case *ast.ConstantNode:
		if s, ok := v.Value.(string); ok {
			return s, true
		}
	}
	return "", false
}

type literalResolveStatus uint8

const (
	literalResolveUnknown literalResolveStatus = iota
	literalResolveValue
	literalResolveNil
	literalResolveOptionalNil
	literalResolveError
)

func isLiteralNilStatus(status literalResolveStatus) bool {
	return status == literalResolveNil || status == literalResolveOptionalNil
}

func isDefiniteStringNode(n ast.Node, depth int) bool {
	if n == nil || depth > maxMinMaxValidationDepth {
		return false
	}
	n = unwrapChainNode(n)
	switch v := n.(type) {
	case *ast.StringNode:
		return true
	case *ast.ConstantNode:
		_, ok := v.Value.(string)
		return ok
	case *ast.MemberNode:
		resolved, status := resolveLiteralMemberNode(v, depth+1)
		if status == literalResolveValue {
			return isDefiniteStringNode(resolved, depth+1)
		}
	case *ast.BinaryNode:
		if v.Operator == "+" {
			return isDefiniteStringNode(v.Left, depth+1) || isDefiniteStringNode(v.Right, depth+1)
		}
		if v.Operator == "??" {
			leftUnwrapped := unwrapChainNode(v.Left)
			if _, isNil := leftUnwrapped.(*ast.NilNode); isNil || leftUnwrapped.Nature().Nil {
				return isDefiniteStringNode(v.Right, depth+1)
			}
			if _, status := resolveLiteralMemberNode(v.Left, depth+1); isLiteralNilStatus(status) {
				return isDefiniteStringNode(v.Right, depth+1)
			}
			return isDefiniteStringNode(v.Left, depth+1) && isDefiniteStringNode(v.Right, depth+1)
		}
	case *ast.ConditionalNode:
		return isDefiniteStringNode(v.Exp1, depth+1) && isDefiniteStringNode(v.Exp2, depth+1)
	}
	t := n.Type()
	return t != nil && t.Kind() == reflect.String
}

func resolveLiteralArrayElems(node ast.Node, depth int) ([]ast.Node, literalResolveStatus) {
	if node == nil || depth > maxMinMaxValidationDepth {
		return nil, literalResolveUnknown
	}
	if ch, ok := node.(*ast.ChainNode); ok {
		elems, status := resolveLiteralArrayElems(ch.Node, depth+1)
		if status == literalResolveOptionalNil {
			return nil, literalResolveNil
		}
		return elems, status
	}
	switch v := node.(type) {
	case *ast.ArrayNode:
		return v.Nodes, literalResolveValue
	case *ast.NilNode:
		return nil, literalResolveNil
	case *ast.MemberNode:
		resolved, status := resolveLiteralMemberNode(v, depth+1)
		if status != literalResolveValue {
			return nil, status
		}
		return resolveLiteralArrayElems(resolved, depth+1)
	case *ast.SliceNode:
		elems, status := resolveLiteralArrayElems(v.Node, depth+1)
		if status == literalResolveError {
			return nil, literalResolveError
		}
		if status == literalResolveOptionalNil {
			// Short-circuited optional chain inside the same ChainNode yields nil.
			return nil, literalResolveOptionalNil
		}
		if status == literalResolveNil {
			// Slicing nil is always a runtime error (cannot slice nil).
			return nil, literalResolveError
		}
		if status != literalResolveValue {
			return nil, literalResolveUnknown
		}
		length := len(elems)
		from, fromKnown := 0, v.From == nil
		if v.From != nil {
			from, fromKnown = constIntNode(v.From)
		}
		to, toKnown := length, v.To == nil
		if v.To != nil {
			to, toKnown = constIntNode(v.To)
		}
		if !fromKnown || !toKnown {
			return nil, literalResolveUnknown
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
		return elems[from:to], literalResolveValue
	}
	return nil, literalResolveUnknown
}

func resolveLiteralMemberNode(node ast.Node, depth int) (ast.Node, literalResolveStatus) {
	if node == nil || depth > maxMinMaxValidationDepth {
		return nil, literalResolveUnknown
	}
	if ch, ok := node.(*ast.ChainNode); ok {
		resolved, status := resolveLiteralMemberNode(ch.Node, depth+1)
		if status == literalResolveOptionalNil {
			// Exiting a ChainNode boundary terminates optional short-circuiting so
			// outer non-optional member accesses (e.g. (x?.b).c) still fail on nil.
			return nil, literalResolveNil
		}
		return resolved, status
	}
	mem, isMem := node.(*ast.MemberNode)
	if !isMem {
		return nil, literalResolveUnknown
	}
	base := mem.Node
	if inner, innerStatus := resolveLiteralMemberNode(base, depth+1); innerStatus != literalResolveUnknown {
		switch innerStatus {
		case literalResolveError:
			return nil, literalResolveError
		case literalResolveOptionalNil:
			// An earlier ?. inside the same ChainNode already short-circuited to nil.
			return nil, literalResolveOptionalNil
		case literalResolveNil:
			if mem.Optional {
				return nil, literalResolveOptionalNil
			}
			return nil, literalResolveError
		case literalResolveValue:
			base = inner
		}
	}
	unwrappedBase := unwrapChainNode(base)
	if _, isNil := unwrappedBase.(*ast.NilNode); isNil || unwrappedBase.Nature().Nil {
		if mem.Optional {
			return nil, literalResolveOptionalNil
		}
		return nil, literalResolveError
	}
	if elems, arrStatus := resolveLiteralArrayElems(base, depth+1); arrStatus != literalResolveUnknown {
		switch arrStatus {
		case literalResolveError:
			return nil, literalResolveError
		case literalResolveOptionalNil:
			return nil, literalResolveOptionalNil
		case literalResolveNil:
			if mem.Optional {
				return nil, literalResolveOptionalNil
			}
			return nil, literalResolveError
		case literalResolveValue:
			idx, idxOK := constIntNode(mem.Property)
			if !idxOK {
				if len(elems) == 0 {
					return nil, literalResolveError
				}
				return nil, literalResolveUnknown
			}
			if idx < 0 {
				idx += len(elems)
			}
			if idx < 0 || idx >= len(elems) {
				// Out-of-bounds indexing on a non-nil slice is always a runtime error,
				// never coalesceable by ??.
				return nil, literalResolveError
			}
			return elems[idx], literalResolveValue
		}
	}
	if container, isMap := unwrappedBase.(*ast.MapNode); isMap {
		key, keyOK := constStringNode(mem.Property)
		if !keyOK {
			return nil, literalResolveUnknown
		}
		allConstKeys := true
		var matched ast.Node
		found := false
		overwrittenByDynamic := false
		for _, rawPair := range container.Pairs {
			pair, isPair := rawPair.(*ast.PairNode)
			if !isPair {
				allConstKeys = false
				if found {
					overwrittenByDynamic = true
				}
				continue
			}
			pk, pkOK := constStringNode(pair.Key)
			if !pkOK {
				allConstKeys = false
				if found {
					overwrittenByDynamic = true
				}
				continue
			}
			if pk == key {
				matched = pair.Value
				found = true
				overwrittenByDynamic = false
			}
		}
		if found {
			if overwrittenByDynamic {
				return nil, literalResolveUnknown
			}
			return matched, literalResolveValue
		}
		if allConstKeys {
			return nil, literalResolveNil
		}
	}
	return nil, literalResolveUnknown
}

func validateMinMaxArgType(name string, arg ast.Node) error {
	return validateMinMaxArgTypeDepth(name, arg, 0, false)
}

func validateMinMaxArgTypeDepth(name string, arg ast.Node, depth int, allowNil bool) error {
	if depth > maxMinMaxValidationDepth {
		return fmt.Errorf("invalid argument for %s (nesting depth exceeded)", name)
	}
	if arg == nil {
		return fmt.Errorf("invalid argument for %s (type nil)", name)
	}
	if _, isNil := arg.(*ast.NilNode); isNil || arg.Nature().Nil {
		if allowNil {
			return nil
		}
		return fmt.Errorf("invalid argument for %s (type nil)", name)
	}
	if arr, ok := arg.(*ast.ArrayNode); ok {
		if len(arr.Nodes) == 0 {
			return fmt.Errorf("invalid argument for %s (empty array)", name)
		}
		for _, elem := range arr.Nodes {
			if err := validateMinMaxArgTypeDepth(name, elem, depth+1, false); err != nil {
				return err
			}
		}
		return nil
	}
	if cn, ok := arg.(*ast.ConstantNode); ok {
		if cn.Value == nil && allowNil {
			return nil
		}
		return validateMinMaxConstantValue(name, cn.Value, depth)
	}
	if ch, ok := arg.(*ast.ChainNode); ok {
		return validateMinMaxArgTypeDepth(name, ch.Node, depth+1, allowNil)
	}
	if cond, ok := arg.(*ast.ConditionalNode); ok {
		if err := validateMinMaxArgTypeDepth(name, cond.Exp1, depth+1, allowNil); err != nil {
			return err
		}
		return validateMinMaxArgTypeDepth(name, cond.Exp2, depth+1, allowNil)
	}
	if bin, ok := arg.(*ast.BinaryNode); ok {
		if bin.Operator == "??" {
			if err := validateMinMaxArgTypeDepth(name, bin.Left, depth+1, true); err != nil {
				return err
			}
			return validateMinMaxArgTypeDepth(name, bin.Right, depth+1, allowNil)
		}
		if bin.Operator == "+" && (isDefiniteStringNode(bin.Left, depth+1) || isDefiniteStringNode(bin.Right, depth+1)) {
			return fmt.Errorf("invalid argument for %s (type string)", name)
		}
	}
	if mem, ok := arg.(*ast.MemberNode); ok {
		resolved, status := resolveLiteralMemberNode(mem, depth+1)
		switch status {
		case literalResolveError:
			return fmt.Errorf("invalid argument for %s (invalid member access)", name)
		case literalResolveNil, literalResolveOptionalNil:
			if allowNil {
				return nil
			}
			return fmt.Errorf("invalid argument for %s (type nil)", name)
		case literalResolveValue:
			return validateMinMaxArgTypeDepth(name, resolved, depth+1, allowNil)
		}
		if elems, arrStatus := resolveLiteralArrayElems(mem.Node, depth+1); arrStatus == literalResolveValue {
			if len(elems) == 0 {
				return fmt.Errorf("invalid argument for %s (empty array)", name)
			}
			var firstErr error
			validAny := false
			for _, elem := range elems {
				if err := validateMinMaxArgTypeDepth(name, elem, depth+1, allowNil); err == nil {
					validAny = true
				} else if firstErr == nil {
					firstErr = err
				}
			}
			if !validAny && firstErr != nil {
				return firstErr
			}
			return nil
		}
		if container, isMap := unwrapChainNode(mem.Node).(*ast.MapNode); isMap {
			if _, keyOK := constStringNode(mem.Property); !keyOK && allowNil {
				// Dynamic key lookup on a map literal can miss and evaluate to nil,
				// which an enclosing ?? can coalesce to a valid numeric fallback.
				return nil
			}
			if len(container.Pairs) == 0 {
				if allowNil {
					return nil
				}
				return fmt.Errorf("invalid argument for %s (type nil)", name)
			}
			var firstErr error
			validAny := false
			for _, rawPair := range container.Pairs {
				pair, isPair := rawPair.(*ast.PairNode)
				if !isPair {
					validAny = true
					continue
				}
				if err := validateMinMaxArgTypeDepth(name, pair.Value, depth+1, allowNil); err == nil {
					validAny = true
				} else if firstErr == nil {
					firstErr = err
				}
			}
			if !validAny && firstErr != nil {
				return firstErr
			}
			return nil
		}
	}
	if sl, ok := arg.(*ast.SliceNode); ok {
		return validateMinMaxSliceNode(name, sl, depth, allowNil, false)
	}
	t := arg.Type()
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if isNumericReflectKind(t.Kind()) || t.Kind() == reflect.Interface {
		return nil
	}
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		elem := t.Elem()
		for elem.Kind() == reflect.Pointer || elem.Kind() == reflect.Slice || elem.Kind() == reflect.Array {
			elem = elem.Elem()
		}
		if isNumericReflectKind(elem.Kind()) || elem.Kind() == reflect.Interface {
			return nil
		}
	}
	return fmt.Errorf("invalid argument for %s (type %s)", name, t)
}

func validateMinMaxSliceNode(name string, sl *ast.SliceNode, depth int, allowNil bool, allowCoalescedNilTarget bool) error {
	if depth > maxMinMaxValidationDepth {
		return fmt.Errorf("invalid argument for %s (nesting depth exceeded)", name)
	}
	elems, arrStatus := resolveLiteralArrayElems(sl.Node, depth+1)
	switch arrStatus {
	case literalResolveError:
		return fmt.Errorf("invalid argument for %s (cannot slice value)", name)
	case literalResolveOptionalNil:
		if allowNil || allowCoalescedNilTarget {
			return nil
		}
		return fmt.Errorf("invalid argument for %s (type nil)", name)
	case literalResolveNil:
		if allowCoalescedNilTarget {
			// When distributing a slice across the left operand of (a ?? b)[from:to],
			// a nil left operand coalesces to b before the slice runs.
			return nil
		}
		return fmt.Errorf("invalid argument for %s (cannot slice value)", name)
	case literalResolveValue:
		length := len(elems)
		if length == 0 {
			return fmt.Errorf("invalid argument for %s (empty array)", name)
		}
		from, fromKnown := 0, sl.From == nil
		if sl.From != nil {
			from, fromKnown = constIntNode(sl.From)
		}
		to, toKnown := length, sl.To == nil
		if sl.To != nil {
			to, toKnown = constIntNode(sl.To)
		}
		if fromKnown {
			if from < 0 {
				from = length + from
			}
			if from < 0 {
				from = 0
			}
			if from >= length {
				return fmt.Errorf("invalid argument for %s (empty array)", name)
			}
		}
		if toKnown {
			if to < 0 {
				to = length + to
			}
			if to <= 0 {
				return fmt.Errorf("invalid argument for %s (empty array)", name)
			}
			if to > length {
				to = length
			}
		}
		if fromKnown && toKnown {
			if from >= to {
				return fmt.Errorf("invalid argument for %s (empty array)", name)
			}
			for _, elem := range elems[from:to] {
				if err := validateMinMaxArgTypeDepth(name, elem, depth+1, false); err != nil {
					return err
				}
			}
			return nil
		}
		if fromKnown {
			// Any non-empty slice starting at from must include elems[from].
			return validateMinMaxArgTypeDepth(name, elems[from], depth+1, false)
		}
		if toKnown {
			// Any non-empty slice ending at to must include elems[to-1].
			return validateMinMaxArgTypeDepth(name, elems[to-1], depth+1, false)
		}
		var firstErr error
		validAny := false
		for _, elem := range elems {
			if err := validateMinMaxArgTypeDepth(name, elem, depth+1, false); err == nil {
				validAny = true
			} else if firstErr == nil {
				firstErr = err
			}
		}
		if !validAny && firstErr != nil {
			return firstErr
		}
		return nil
	}
	if sl.To != nil {
		if to, toOK := constIntNode(sl.To); toOK && to == 0 {
			return fmt.Errorf("invalid argument for %s (empty array)", name)
		}
	}
	if sl.From != nil && sl.To != nil {
		if from, fromOK := constIntNode(sl.From); fromOK {
			if to, toOK := constIntNode(sl.To); toOK {
				if (from >= 0 && to >= 0 && from >= to) || (from < 0 && to < 0 && from >= to) {
					return fmt.Errorf("invalid argument for %s (empty array)", name)
				}
			}
		}
	}
	target := unwrapChainNode(sl.Node)
	if cond, ok := target.(*ast.ConditionalNode); ok {
		if err := validateMinMaxSliceNode(name, &ast.SliceNode{Node: cond.Exp1, From: sl.From, To: sl.To}, depth+1, allowNil, allowCoalescedNilTarget); err != nil {
			return err
		}
		return validateMinMaxSliceNode(name, &ast.SliceNode{Node: cond.Exp2, From: sl.From, To: sl.To}, depth+1, allowNil, allowCoalescedNilTarget)
	}
	if bin, ok := target.(*ast.BinaryNode); ok && bin.Operator == "??" {
		if err := validateMinMaxSliceNode(name, &ast.SliceNode{Node: bin.Left, From: sl.From, To: sl.To}, depth+1, allowNil, true); err != nil {
			return err
		}
		return validateMinMaxSliceNode(name, &ast.SliceNode{Node: bin.Right, From: sl.From, To: sl.To}, depth+1, allowNil, allowCoalescedNilTarget)
	}
	return validateMinMaxArgTypeDepth(name, sl.Node, depth+1, allowCoalescedNilTarget)
}

func validateCompiledMinMaxArgs(root ast.Node) error {
	var err error
	ast.Find(root, func(node ast.Node) bool {
		if err != nil {
			return true
		}
		bn, ok := node.(*ast.BuiltinNode)
		if !ok || (bn.Name != "min" && bn.Name != "max") {
			return false
		}
		if len(bn.Arguments) == 0 {
			err = fmt.Errorf("not enough arguments to call %s", bn.Name)
			return true
		}
		for _, arg := range bn.Arguments {
			if argErr := validateMinMaxArgType(bn.Name, arg); argErr != nil {
				err = argErr
				return true
			}
		}
		return false
	})
	return err
}

func getCompileEnv(version int) map[string]any {
	switch version {
	default:
		return compileEnvPrototypeV1
	}
}

// ValidateExpr compiles and validates an expression without writing to the
// global compiled-expression FIFO cache.
func ValidateExpr(exprStr string) error {
	_, err := compileEntryNoWrite(exprStr)
	return err
}

// CompiledExpr wraps a compiled billing expression returned by CompileUncached
// so callers (e.g. validation and smoke testing) can inspect and evaluate it
// without polluting the production compiled-expression cache.
type CompiledExpr struct {
	entry *cachedEntry
}

// CompileUncached compiles and validates an expression without inserting it
// into the global compiled-expression cache.
func CompileUncached(exprStr string) (*CompiledExpr, error) {
	entry, err := compileEntryNoWrite(exprStr)
	if err != nil {
		return nil, err
	}
	return &CompiledExpr{entry: entry}, nil
}

// UsedVars returns a copy of identifier names referenced by the expression.
func (c *CompiledExpr) UsedVars() map[string]bool {
	if c == nil || c.entry == nil {
		return nil
	}
	return maps.Clone(c.entry.usedVars)
}

// UsedUsageKeys returns a copy of literal keys referenced by u("...") calls.
func (c *CompiledExpr) UsedUsageKeys() map[string]bool {
	if c == nil || c.entry == nil {
		return nil
	}
	return maps.Clone(c.entry.usedUsageKeys)
}

// UsesFixedPricing reports whether any branch of the expression uses fixed().
func (c *CompiledExpr) UsesFixedPricing() bool {
	return c != nil && c.entry != nil && c.entry.fixedPricing
}

// UsesChatQuantities reports whether the expression references chat token or
// image_count variables.
func (c *CompiledExpr) UsesChatQuantities() bool {
	if c == nil || c.entry == nil {
		return false
	}
	return slices.ContainsFunc(chatQuantityVars, func(name string) bool { return c.entry.usedVars[name] })
}

// RunWithRequest evaluates the compiled expression without touching the global cache.
func (c *CompiledExpr) RunWithRequest(params TokenParams, request RequestInput) (float64, TraceResult, error) {
	if c == nil || c.entry == nil {
		return 0, TraceResult{}, fmt.Errorf("compiled expression is nil")
	}
	return runProgram(c.entry, params, request)
}

// CompileFromCache validates and caches an expression's parsed AST, keyed by
// the SHA-256 hex digest of the expression.
func CompileFromCache(exprStr string) error {
	_, err := compileEntryFromCacheByHash(exprStr, ExprHashString(exprStr))
	return err
}

// CompileFromCacheByHash is like CompileFromCache but accepts a pre-computed
// hash, useful when the caller already has the BillingSnapshot.ExprHash.
func CompileFromCacheByHash(exprStr, hash string) error {
	_, err := compileEntryFromCacheByHash(exprStr, hash)
	return err
}

func compileEntryNoWrite(exprStr string) (*cachedEntry, error) {
	if len(exprStr) > maxExprSourceBytes {
		return nil, fmt.Errorf("expr compile error: expression exceeds maximum length %d bytes", maxExprSourceBytes)
	}
	if entry, ok := cache.Get(ExprHashString(exprStr)); ok && entry.rawExpr == exprStr {
		return entry, nil
	}
	return compileEntryUncached(exprStr)
}

func compileEntryFromCacheByHash(exprStr, hash string) (*cachedEntry, error) {
	if len(exprStr) > maxExprSourceBytes {
		return nil, fmt.Errorf("expr compile error: expression exceeds maximum length %d bytes", maxExprSourceBytes)
	}
	if hash == "" {
		hash = ExprHashString(exprStr)
	}
	if entry, ok := cache.Get(hash); ok && entry.rawExpr == exprStr {
		return entry, nil
	}
	canonicalHash := ExprHashString(exprStr)
	if canonicalHash != hash {
		if entry, ok := cache.Get(canonicalHash); ok && entry.rawExpr == exprStr {
			return entry, nil
		}
		hash = canonicalHash
	}

	entry, err := compileEntryUncached(exprStr)
	if err != nil {
		return nil, err
	}
	cache.Set(hash, entry)

	return entry, nil
}

func compileEntryUncached(exprStr string) (*cachedEntry, error) {
	version, body := ParseExprVersion(exprStr)
	// Validate before optimization so unreachable fixed-price branches cannot
	// bypass validation or a host's unsupported-protocol checks.
	tree, err := parser.Parse(body)
	if err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}
	nodeCount := 0
	if err := validateExprASTBounds(tree.Node, 1, &nodeCount); err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}
	if err := validateExponentNodes(tree.Node); err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}
	if err := validateSupportedExprTree(tree.Node); err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}
	fixedPricing := ast.Find(tree.Node, func(node ast.Node) bool {
		identifier, ok := node.(*ast.IdentifierNode)
		return ok && identifier.Value == "fixed"
	}) != nil
	if fixedPricing {
		if err := validateFixedPricingTree(tree.Node); err != nil {
			return nil, fmt.Errorf("expr compile error: %w", err)
		}
	}
	patcher := &requestRulePatcher{}
	ast.Walk(&tree.Node, patcher)
	if patcher.restrictedIdentifier != "" {
		return nil, fmt.Errorf("expr compile error: identifier %q is reserved for internal use", patcher.restrictedIdentifier)
	}
	// Compile still type-checks and accepts the same programs; financial
	// evaluation uses the patched parse tree with exact decimals instead of
	// the float64 VM program.
	compileOpts := make([]expr.Option, 0, len(supportedCompileBuiltins)+11)
	compileOpts = append(compileOpts,
		expr.Env(getCompileEnv(version)),
		expr.DisableAllBuiltins(),
	)
	for _, builtinName := range supportedCompileBuiltins {
		compileOpts = append(compileOpts, expr.EnableBuiltin(builtinName))
	}
	compileOpts = append(compileOpts,
		expr.Optimize(false),
		expr.Patch(lenBuiltinPatcher{}),
		expr.Patch(&requestRulePatcher{}),
		roundCompileOption,
		newTimezoneCompileOption("hour"),
		newTimezoneCompileOption("minute"),
		newTimezoneCompileOption("weekday"),
		newTimezoneCompileOption("month"),
		newTimezoneCompileOption("day"),
		expr.AsFloat64(),
	)
	prog, err := expr.Compile(body, compileOpts...)
	if err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}
	compiledNode := prog.Node()
	if err := validateCompiledMinMaxArgs(compiledNode); err != nil {
		return nil, fmt.Errorf("expr compile error: %w", err)
	}

	// Do not retain *vm.Program in the cache: all billing evaluation runs on the
	// exact decimal AST (tree.Node), so releasing prog avoids keeping VM bytecode
	// and constant pools resident across up to maxCacheSize cached expressions.
	return &cachedEntry{
		rawExpr:        exprStr,
		tree:           tree.Node,
		body:           body,
		bodyRunes:      []rune(body),
		usedVars:       extractUsedVars(compiledNode),
		usedUsageKeys:  extractUsedUsageKeys(compiledNode),
		usedHeaderKeys: extractUsedCallStringArgs(tree.Node, "header", true),
		usedParamPaths: extractUsedCallStringArgs(tree.Node, "param", false),
		requestRules:   patcher.requestRules,
		version:        version,
		fixedPricing:   fixedPricing,
	}, nil
}

// ExprVersion returns the version of a cached expression. Returns DefaultExprVersion
// if the expression hasn't been compiled yet or is empty.
func ExprVersion(exprStr string) int {
	if exprStr == "" {
		return DefaultExprVersion
	}
	hash := ExprHashString(exprStr)
	if entry, ok := cache.Get(hash); ok && entry.rawExpr == exprStr {
		return entry.version
	}
	v, _ := ParseExprVersion(exprStr)
	return v
}

func extractUsedVars(node ast.Node) map[string]bool {
	vars := make(map[string]bool)
	ast.Find(node, func(n ast.Node) bool {
		if id, ok := n.(*ast.IdentifierNode); ok {
			switch id.Value {
			case requestRuleTraceFunction, requestRuleTraceIntFunction:
				return false
			}
			vars[id.Value] = true
		}
		return false
	})
	return vars
}

func extractUsedUsageKeys(node ast.Node) map[string]bool {
	return extractUsedCallStringArgs(node, "u", false)
}

func extractUsedCallStringArgs(root ast.Node, fnName string, lower bool) map[string]bool {
	keys := make(map[string]bool)
	ast.Find(root, func(node ast.Node) bool {
		call, ok := node.(*ast.CallNode)
		if !ok || len(call.Arguments) != 1 {
			return false
		}
		callee, ok := call.Callee.(*ast.IdentifierNode)
		if !ok || callee.Value != fnName {
			return false
		}
		literal, ok := call.Arguments[0].(*ast.StringNode)
		if !ok {
			return false
		}
		val := strings.TrimSpace(literal.Value)
		if lower {
			val = strings.ToLower(val)
		}
		if val != "" {
			keys[val] = true
		}
		return false
	})
	return keys
}

const maxFrozenRequestValueBytes = 4096

// FreezeRequestInputs extracts only the headers and body param paths referenced
// by exprStr so asynchronous task completion can re-evaluate request rules
// deterministically without persisting full request payloads.
func FreezeRequestInputs(exprStr, hash string, request RequestInput) (map[string]string, map[string]any, error) {
	if exprStr == "" {
		return nil, nil, nil
	}
	if hash == "" {
		hash = ExprHashString(exprStr)
	}
	entry, err := compileEntryFromCacheByHash(exprStr, hash)
	if err != nil {
		return nil, nil, err
	}
	if entry == nil {
		return nil, nil, nil
	}
	var frozenHeaders map[string]string
	if len(entry.usedHeaderKeys) > 0 {
		normHeaders := normalizeHeaders(request.Headers)
		for key := range entry.usedHeaderKeys {
			if val, ok := normHeaders[key]; ok && val != "" {
				if len(val) > maxFrozenRequestValueBytes {
					return nil, nil, fmt.Errorf("billing expr header %q exceeds maximum frozen size %d bytes", key, maxFrozenRequestValueBytes)
				}
				if frozenHeaders == nil {
					frozenHeaders = make(map[string]string, len(entry.usedHeaderKeys))
				}
				frozenHeaders[key] = val
			}
		}
	}
	var frozenParams map[string]any
	if len(entry.usedParamPaths) > 0 {
		for path := range entry.usedParamPaths {
			if len(request.Body) > 0 {
				res := gjson.GetBytes(request.Body, path)
				if res.Exists() {
					val := res.Value()
					size := len(res.Raw)
					if encoded, marshalErr := common.Marshal(val); marshalErr == nil {
						size = len(encoded)
					}
					if size > maxFrozenRequestValueBytes {
						return nil, nil, fmt.Errorf("billing expr param %q exceeds maximum frozen size %d bytes", path, maxFrozenRequestValueBytes)
					}
					if frozenParams == nil {
						frozenParams = make(map[string]any, len(entry.usedParamPaths))
					}
					frozenParams[path] = val
				}
			} else if request.FrozenParams != nil {
				if val, ok := request.FrozenParams[path]; ok {
					encoded, marshalErr := common.Marshal(val)
					if marshalErr != nil {
						return nil, nil, fmt.Errorf("billing expr param %q failed to serialize: %w", path, marshalErr)
					}
					if len(encoded) > maxFrozenRequestValueBytes {
						return nil, nil, fmt.Errorf("billing expr param %q exceeds maximum frozen size %d bytes", path, maxFrozenRequestValueBytes)
					}
					if frozenParams == nil {
						frozenParams = make(map[string]any, len(entry.usedParamPaths))
					}
					frozenParams[path] = val
				}
			}
		}
	}
	return frozenHeaders, frozenParams, nil
}

// UsedVars returns the set of identifier names referenced by an expression.
// The result is cached alongside the compiled program. Returns nil for empty input.
func UsedVars(exprStr string) map[string]bool {
	return UsedVarsByHash(exprStr, ExprHashString(exprStr))
}

// UsedVarsByHash reuses the digest captured by the host's billing snapshot.
func UsedVarsByHash(exprStr, hash string) map[string]bool {
	if exprStr == "" {
		return nil
	}
	entry, err := compileEntryFromCacheByHash(exprStr, hash)
	if err != nil || entry == nil {
		return nil
	}
	return maps.Clone(entry.usedVars)
}

// chatQuantityVars are the quantities a chat request fills: the token counts of
// its response and the image count it asks for. Task usage billing has none of
// them, so there the token counts would read 0 and image_count 1.
var chatQuantityVars = []string{"p", "c", "len", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "img_o", "ai", "ao", "image_count"}

// UsesChatQuantities reports whether an expression reads a chat request
// quantity, including in branches the current request would not evaluate.
func UsesChatQuantities(exprStr string) bool {
	usedVars := UsedVars(exprStr)
	return slices.ContainsFunc(chatQuantityVars, func(name string) bool { return usedVars[name] })
}

// UsesAudioInput reports whether an expression explicitly prices audio input tokens (ai).
func UsesAudioInput(exprStr string) bool {
	if exprStr == "" {
		return false
	}
	return UsesAudioInputByHash(exprStr, ExprHashString(exprStr))
}

// UsesAudioInputByHash reuses a pre-computed expression hash to check ai usage.
func UsesAudioInputByHash(exprStr, hash string) bool {
	return UsedVarsByHash(exprStr, hash)["ai"]
}

// UsesAudioOutput reports whether an expression explicitly prices audio output tokens (ao).
func UsesAudioOutput(exprStr string) bool {
	if exprStr == "" {
		return false
	}
	return UsesAudioOutputByHash(exprStr, ExprHashString(exprStr))
}

// UsesAudioOutputByHash reuses a pre-computed expression hash to check ao usage.
func UsesAudioOutputByHash(exprStr, hash string) bool {
	return UsedVarsByHash(exprStr, hash)["ao"]
}

// UsedUsageKeys returns literal keys referenced by u("...") calls. Calls with
// dynamic arguments are intentionally omitted because they cannot be
// validated statically.
func UsedUsageKeys(exprStr string) map[string]bool {
	if exprStr == "" {
		return nil
	}
	entry, err := compileEntryFromCacheByHash(exprStr, ExprHashString(exprStr))
	if err != nil || entry == nil {
		return nil
	}
	return maps.Clone(entry.usedUsageKeys)
}

// InvalidateCache clears the compiled-expression cache.
// Called when billing rules are updated.
func InvalidateCache() {
	cache.Clear()
}
