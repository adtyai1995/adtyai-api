package billingexpr

import (
	"maps"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/expr-lang/expr/ast"
	"github.com/shopspring/decimal"
)

// QuotaCeilingBeforeGroup proves an upper bound on the frozen expression for
// every successful settlement. Only host-enforced numeric usage limits belong
// in usageLimits. Request token limits and submission facts are not bounds on
// reported usage. Tool charges and the evaluation-failure path belong to the caller.
func QuotaCeilingBeforeGroup(snap *BillingSnapshot, request RequestInput, usageLimits map[string]int) (decimal.Decimal, bool) {
	entry, err := compileEntryFromCacheByHash(snap.ExprString, snap.ExprHash)
	if err != nil || snap.TaskUsageBilling && entry.fixedPricing {
		return decimal.Zero, false
	}
	if len(request.Headers) == 0 {
		request.Headers = snap.FrozenHeaders
	}
	if len(request.Body) == 0 && len(request.FrozenParams) == 0 {
		request.FrozenParams = snap.FrozenParams
	}
	if snap.AcceptedAt > 0 {
		request.AcceptedAt = time.Unix(snap.AcceptedAt, 0).UTC()
	}
	proof := ceilingProof{
		env: &decimalEvalEnv{
			src: entry.body, srcRunes: entry.bodyRunes, headers: normalizeHeaders(request.Headers),
			body: request.Body, frozenParams: request.FrozenParams, now: resolveEvalInstant(request),
		},
		frozenTime:  !request.AcceptedAt.IsZero() || request.AcceptedUnix > 0,
		usageLimits: usageLimits,
	}
	proof.quantities, _ = tokenParamsAsDecimals(TokenParams{}, dto.MaxImageN)
	cost, ok := proof.upper(entry.tree)
	if !ok || cost == nil {
		return decimal.Zero, false
	}
	return quotaConversionDecimal(*cost, snap), true
}

type ceilingProof struct {
	env         *decimalEvalEnv
	frozenTime  bool
	quantities  map[string]decimal.Decimal
	tokenCaps   map[string]decimal.Decimal
	usageLimits map[string]int
}

// Never specialize a condition on a measured fact, even if its submission
// value is present. Request-only conditions can use the exact decimal evaluator.
func (p *ceilingProof) frozen(node ast.Node) bool {
	return ast.Find(node, func(node ast.Node) bool {
		id, ok := node.(*ast.IdentifierNode)
		if !ok {
			return false
		}
		if _, quantity := p.quantities[id.Value]; quantity || id.Value == "u" {
			return true
		}
		switch id.Value {
		case "hour", "minute", "weekday", "month", "day":
			return !p.frozenTime
		}
		return false
	}) == nil
}

// A nil upper with ok=true denotes a nonnegative but unbounded quantity.
// min can cap it. Unsupported or potentially negative operands invalidate the
// proof, since multiplication of two negative values need not be monotone.
func (p *ceilingProof) upper(node ast.Node) (*decimal.Decimal, bool) {
	if p.frozen(node) {
		value, err := evalBillingExpr(node, p.env.src, p.env)
		return &value, err == nil
	}
	switch n := node.(type) {
	case *ast.IdentifierNode:
		if n.Value == "image_count" {
			count := p.quantities[n.Value]
			return &count, true
		}
		if cap, known := p.tokenCaps[n.Value]; known {
			return &cap, true
		}
		_, token := p.quantities[n.Value]
		return nil, token
	case *ast.ConditionalNode:
		if p.frozen(n.Cond) {
			cond, err := evalNode(n.Cond, p.env)
			yes, boolErr := truthy(cond)
			if err != nil || boolErr != nil {
				return nil, false
			}
			if yes {
				return p.upper(n.Exp1)
			}
			return p.upper(n.Exp2)
		}
		yes, no := *p, *p
		yes.tokenCaps, no.tokenCaps = maps.Clone(p.tokenCaps), maps.Clone(p.tokenCaps)
		yes.applyGuard(n.Cond, true)
		no.applyGuard(n.Cond, false)
		a, aOK := yes.upper(n.Exp1)
		b, bOK := no.upper(n.Exp2)
		if a == nil || b == nil {
			return nil, aOK && bOK
		}
		highest := decimal.Max(*a, *b)
		return &highest, aOK && bOK
	case *ast.BinaryNode:
		if n.Operator != "+" && n.Operator != "*" && !(n.Operator == "/" && p.frozen(n.Right)) {
			return nil, false
		}
		left, lok := p.upper(n.Left)
		right, rok := p.upper(n.Right)
		if !lok || !rok || n.Operator == "/" && !right.IsPositive() {
			return nil, false
		}
		if n.Operator == "*" && (left != nil && left.IsZero() || right != nil && right.IsZero()) {
			zero := decimal.Zero
			return &zero, true
		}
		if left == nil || right == nil {
			return nil, true
		}
		value, err := evalArithmetic(n.Operator, *left, *right)
		result, ok := valueAsDecimal(value)
		return &result, err == nil && ok
	case *ast.BuiltinNode:
		return p.extreme(n.Name, n.Arguments)
	case *ast.CallNode:
		id, ok := n.Callee.(*ast.IdentifierNode)
		if !ok {
			return nil, false
		}
		args := n.Arguments
		switch id.Value {
		case "tier":
			if len(args) == 2 {
				return p.upper(args[1])
			}
		case "u":
			if len(args) != 1 {
				return nil, false
			}
			key, literal := args[0].(*ast.StringNode)
			if !literal {
				return nil, false
			}
			limit, known := p.usageLimits[strings.TrimSpace(key.Value)]
			value := decimal.NewFromInt(int64(limit))
			return &value, known && limit >= 0
		case requestRuleTraceFunction, requestRuleTraceIntFunction:
			return p.extreme("max", []ast.Node{args[2], &ast.IntegerNode{Value: 1}})
		case "min", "max":
			return p.extreme(id.Value, args)
		}
	}
	return nil, false
}

func (p *ceilingProof) extreme(name string, args []ast.Node) (*decimal.Decimal, bool) {
	if name != "min" && name != "max" || len(args) == 0 {
		return nil, false
	}
	var best *decimal.Decimal
	unbounded := false
	for _, arg := range args {
		candidate, ok := p.upper(arg)
		if !ok {
			return nil, false
		}
		if candidate == nil {
			unbounded = true
		} else if best == nil || name == "min" && candidate.LessThan(*best) || name == "max" && candidate.GreaterThan(*best) {
			best = candidate
		}
	}
	if unbounded && name == "max" {
		return nil, true
	}
	return best, true
}

// Only constrain the measured variable actually compared. For example len
// does not bound p once cache write pricing has adjusted it.
func (p *ceilingProof) applyGuard(cond ast.Node, matched bool) {
	comparison, ok := cond.(*ast.BinaryNode)
	if !ok {
		return
	}
	op := comparison.Operator
	if matched && op == "&&" || !matched && op == "||" {
		p.applyGuard(comparison.Left, matched)
		p.applyGuard(comparison.Right, matched)
		return
	}
	if matched && op != "<" && op != "<=" || !matched && op != ">" && op != ">=" {
		return
	}
	id, ok := comparison.Left.(*ast.IdentifierNode)
	if !ok || !p.frozen(comparison.Right) {
		return
	}
	if _, token := p.quantities[id.Value]; !token {
		return
	}
	cap, err := evalBillingExpr(comparison.Right, p.env.src, p.env)
	if err != nil {
		return
	}
	if p.tokenCaps == nil {
		p.tokenCaps = make(map[string]decimal.Decimal)
	}
	if prior, exists := p.tokenCaps[id.Value]; !exists || prior.GreaterThan(cap) {
		p.tokenCaps[id.Value] = cap
	}
}
