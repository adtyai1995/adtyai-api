package billingexpr

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// RunExpr compiles (with cache) and executes an expression string.
// The environment exposes:
//   - p, c             — prompt / completion tokens (auto-excluding separately-priced sub-categories)
//   - len              — total input context length for tier conditions (never reduced by sub-category exclusion)
//   - cr, cc, cc1h, cc12h — cache read / creation / creation-1h / creation-12h tokens
//   - tier(name, value) — trace callback that records which tier matched
//   - max, min, abs, ceil, floor — standard math helpers
//
// Returns the resulting cost (before group ratio) and a TraceResult with
// side-channel info captured by tier() during execution. The float64 return
// is the inexact view of TraceResult.CostDec, which is the exact value
// handed to settlement.
func RunExpr(exprStr string, params TokenParams) (float64, TraceResult, error) {
	return RunExprWithRequest(exprStr, params, RequestInput{})
}

func RunExprWithRequest(exprStr string, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	entry, err := compileEntryFromCacheByHash(exprStr, ExprHashString(exprStr))
	if err != nil {
		return 0, TraceResult{}, err
	}
	return runProgram(entry, params, request)
}

// RunExprByHash is like RunExpr but accepts a pre-computed hash for the cache
// lookup, avoiding a redundant SHA-256 computation when the caller already
// holds BillingSnapshot.ExprHash.
func RunExprByHash(exprStr, hash string, params TokenParams) (float64, TraceResult, error) {
	return RunExprByHashWithRequest(exprStr, hash, params, RequestInput{})
}

func RunExprByHashWithRequest(exprStr, hash string, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	entry, err := compileEntryFromCacheByHash(exprStr, hash)
	if err != nil {
		return 0, TraceResult{}, err
	}
	return runProgram(entry, params, request)
}

func runProgram(entry *cachedEntry, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	trace := TraceResult{
		BillingUnit:  BillingUnitToken,
		RequestRules: append([]RequestRuleTrace(nil), entry.requestRules...),
	}
	imageCount := 1
	if entry.usedVars["image_count"] {
		if request.ImageCount != nil {
			imageCount = *request.ImageCount
		}
		if imageCount < 1 || imageCount > dto.MaxImageN {
			return 0, trace, fmt.Errorf("image_count must be between 1 and %d", dto.MaxImageN)
		}
		trace.ImageCount = &imageCount
	}

	vars, err := tokenParamsAsDecimals(params, imageCount)
	if err != nil {
		return 0, trace, err
	}
	cost, err := evalBillingExpr(entry.tree, entry.body, &decimalEvalEnv{
		src:             entry.body,
		srcRunes:        entry.bodyRunes,
		vars:            vars,
		trace:           &trace,
		headers:         normalizeHeaders(request.Headers),
		body:            request.Body,
		frozenParams:    request.FrozenParams,
		usage:           request.Usage,
		now:             resolveEvalInstant(request),
		defaultTimezone: strings.TrimSpace(request.BusinessTimezone),
	})
	if err != nil {
		return 0, trace, err
	}
	f := cost.InexactFloat64()
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, trace, errNonFiniteExpr
	}
	trace.CostDec = cost
	trace.Cost = f
	return trace.Cost, trace, nil
}

func resolveEvalInstant(request RequestInput) time.Time {
	if !request.AcceptedAt.IsZero() {
		return request.AcceptedAt.UTC()
	}
	if request.AcceptedUnix > 0 {
		return time.Unix(request.AcceptedUnix, 0).UTC()
	}
	return time.Now().UTC()
}

func (env *decimalEvalEnv) timeInZone(tz string) time.Time {
	_ = tz
	instant := time.Now().UTC()
	if env != nil && !env.now.IsZero() {
		instant = env.now
	}
	// Peak and off-peak windows are locked to Asia/Shanghai. A stored or
	// hand-written zone name must not move the clock.
	return instantInZone(instant, defaultBillingTimezone, defaultBillingTimezone)
}

type cachedTimeLocation struct {
	loc *time.Location
	ok  bool
}

var tzLocationCache = newBoundedFIFOCache[cachedTimeLocation](256)

const defaultBillingTimezone = "Asia/Shanghai"

var defaultBillingLoc = func() *time.Location {
	if loc, err := time.LoadLocation(defaultBillingTimezone); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone(defaultBillingTimezone, 8*3600)
}()

func instantInZone(instant time.Time, tz string, defaultTZ string) time.Time {
	if instant.IsZero() {
		instant = time.Now().UTC()
	}
	tz = strings.TrimSpace(tz)
	if tz == "" {
		tz = strings.TrimSpace(defaultTZ)
	}
	if tz == "" {
		return instant.In(defaultBillingLoc)
	}
	if cached, hit := tzLocationCache.Get(tz); hit {
		if !cached.ok || cached.loc == nil {
			return instant.In(defaultBillingLoc)
		}
		return instant.In(cached.loc)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		tzLocationCache.Set(tz, cachedTimeLocation{ok: false})
		return instant.In(defaultBillingLoc)
	}
	tzLocationCache.Set(tz, cachedTimeLocation{loc: loc, ok: true})
	return instant.In(loc)
}

func normalizeHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return map[string]string{}
	}
	normalized := make(map[string]string, len(headers))
	for key, value := range headers {
		k := strings.ToLower(strings.TrimSpace(key))
		v := strings.TrimSpace(value)
		if k == "" || v == "" {
			continue
		}
		normalized[k] = v
	}
	return normalized
}
