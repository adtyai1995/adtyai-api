package common

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// Quota conversions are centralized here so every billing path shares one
// saturation + logging policy. Single-request charges stay bounded to int32;
// top-ups and wallet-priced purchases use a JavaScript-safe 64-bit domain.
const (
	MaxQuota       = math.MaxInt32
	MinQuota       = math.MinInt32
	MaxWalletQuota = 1<<53 - 1
	// FixedQuotaPerUnit is the only legal USD scale: 1 USD = 500000 quota.
	// Financial conversion must use QuotaPerUnitDecimal, not the float variable.
	FixedQuotaPerUnit int64 = 500000
)

// QuotaPerUnitDecimal is the financial authority for USD/quota conversion.
// A mutated QuotaPerUnit float does not change it.
func QuotaPerUnitDecimal() decimal.Decimal {
	return decimal.NewFromInt(FixedQuotaPerUnit)
}

// SafeDecimalFromFloat converts a finite float64 to decimal.Decimal,
// rejecting NaN and +/-Inf instead of panicking inside shopspring/decimal.
func SafeDecimalFromFloat(v float64) (decimal.Decimal, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return decimal.Zero, fmt.Errorf("non-finite float64 cannot be converted to decimal: %v", v)
	}
	return decimal.NewFromFloat(v), nil
}

// ValidateWalletQuota enforces the upper bound shared by wallet mutations.
// Negative balances remain valid because billing can temporarily overdraw a
// wallet; callers that accept credits must apply their own positive check.
func ValidateWalletQuota(quota int) error {
	if quota > MaxWalletQuota {
		return fmt.Errorf("wallet quota exceeds %d", MaxWalletQuota)
	}
	return nil
}

// QuotaClampKind identifies why a quota conversion had to be saturated.
type QuotaClampKind string

// Clamp kinds reported by QuotaClamp.Kind.
const (
	QuotaClampOverflow  QuotaClampKind = "overflow"
	QuotaClampUnderflow QuotaClampKind = "underflow"
	QuotaClampNaN       QuotaClampKind = "nan"
)

// QuotaClamp describes a single saturation event: a quota conversion whose
// input fell outside its supported range (or was NaN) and was
// therefore clamped. It is surfaced to billing callers so the event can be
// recorded on the related consume/task log for admin auditing.
type QuotaClamp struct {
	Op       string         `json:"op"`       // "QuotaFromFloat" | "QuotaRound" | "QuotaFromDecimal" | "WalletQuotaFromDecimal"
	Kind     QuotaClampKind `json:"kind"`     // "overflow" | "underflow" | "nan"
	Original float64        `json:"original"` // best-effort pre-clamp value (decimal -> float64 approx)
	Clamped  int            `json:"clamped"`  // the saturated result actually used
}

// Error lets the same typed value serve both as the settlement audit marker
// and as the fail-fast error returned by strict pre-consume conversions.
func (c *QuotaClamp) Error() string {
	if c == nil {
		return ""
	}
	return fmt.Sprintf("quota conversion (%s) %s: original=%g, clamped=%d", c.Op, c.Kind, c.Original, c.Clamped)
}

func sanitizeQuotaClampFloat(v float64) any {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	default:
		return v
	}
}

// MarshalJSON encodes QuotaClamp safely even when Original is NaN or +/-Inf,
// which standard JSON encoders otherwise reject.
func (c QuotaClamp) MarshalJSON() ([]byte, error) {
	return Marshal(struct {
		Op       string         `json:"op"`
		Kind     QuotaClampKind `json:"kind"`
		Original any            `json:"original"`
		Clamped  int            `json:"clamped"`
	}{
		Op:       c.Op,
		Kind:     c.Kind,
		Original: sanitizeQuotaClampFloat(c.Original),
		Clamped:  c.Clamped,
	})
}

// AuditMap renders the clamp as the marker stored under a log's
// admin_info.quota_saturation. Centralized here so every billing path (consume
// logs, task billing logs, task compensation logs) records the same shape.
func (c *QuotaClamp) AuditMap() map[string]any {
	if c == nil {
		return nil
	}
	return map[string]any{
		"op":       c.Op,
		"kind":     c.Kind,
		"original": sanitizeQuotaClampFloat(c.Original),
		"clamped":  c.Clamped,
	}
}

// saturateQuota converts an already-rounded single-request quota to int.
// Whenever clamping (what would otherwise be an integer wraparound) or a NaN
// fallback is triggered it logs a warning, because in
// normal operation a single request never approaches these bounds — hitting
// them signals a bug or an abusive request. `op` names the caller. When a
// clamp occurs it returns a non-nil *QuotaClamp so callers can additionally
// record the event (e.g. on the consume log); the returned pointer is nil for
// in-range values.
func saturateQuota(value float64, op string) (int, *QuotaClamp) {
	return saturateQuotaBounded(value, op, MaxQuota, MinQuota)
}

func saturateQuotaBounded(value float64, op string, maxQuota int, minQuota int) (int, *QuotaClamp) {
	var clamp *QuotaClamp
	switch {
	case math.IsNaN(value):
		clamp = &QuotaClamp{Op: op, Kind: QuotaClampNaN, Original: value, Clamped: 0}
	case value > float64(maxQuota):
		clamp = &QuotaClamp{Op: op, Kind: QuotaClampOverflow, Original: value, Clamped: maxQuota}
	case value < float64(minQuota):
		clamp = &QuotaClamp{Op: op, Kind: QuotaClampUnderflow, Original: value, Clamped: minQuota}
	default:
		return int(value), nil
	}
	SysError(clamp.Error())
	return clamp.Clamped, clamp
}

func strictQuota(quota int, clamp *QuotaClamp) (int, error) {
	if clamp != nil {
		return 0, clamp
	}
	return quota, nil
}

// QuotaFromFloat converts a computed quota value to int, truncating toward
// zero, with saturation. Use for float products of prices, ratios, and
// user-controlled multipliers (image n, video seconds, resolution ratios).
func QuotaFromFloat(value float64) int {
	quota, _ := QuotaFromFloatChecked(value)
	return quota
}

// QuotaFromFloatChecked is QuotaFromFloat but also returns a non-nil
// *QuotaClamp when the value was clamped, so billing callers can audit it.
func QuotaFromFloatChecked(value float64) (int, *QuotaClamp) {
	return saturateQuota(value, "QuotaFromFloat")
}

// QuotaFromFloatStrict converts an in-range value and returns a typed
// *QuotaClamp error instead of allowing a saturated result to reach billing.
func QuotaFromFloatStrict(value float64) (int, error) {
	return strictQuota(QuotaFromFloatChecked(value))
}

// QuotaRound converts a float64 quota value to int using half-away-from-zero
// rounding, with saturation. Every tiered billing path (pre-consume,
// settlement, breakdown validation, log fields) MUST use this to avoid +-1
// discrepancies.
func QuotaRound(value float64) int {
	quota, _ := QuotaRoundChecked(value)
	return quota
}

// QuotaRoundChecked is QuotaRound but also returns a non-nil *QuotaClamp when
// the value was clamped, so billing callers can audit it.
func QuotaRoundChecked(value float64) (int, *QuotaClamp) {
	return saturateQuota(math.Round(value), "QuotaRound")
}

// QuotaRoundStrict rounds an in-range value and returns a typed *QuotaClamp
// error instead of allowing a saturated result to reach billing.
func QuotaRoundStrict(value float64) (int, error) {
	return strictQuota(QuotaRoundChecked(value))
}

// QuotaFromDecimal converts a computed quota decimal to int with saturation.
// The decimal is rounded (half away from zero) before conversion.
func QuotaFromDecimal(d decimal.Decimal) int {
	quota, _ := QuotaFromDecimalChecked(d)
	return quota
}

// QuotaFromDecimalChecked is QuotaFromDecimal but also returns a non-nil
// *QuotaClamp when the value was clamped, so billing callers can audit it.
func QuotaFromDecimalChecked(d decimal.Decimal) (int, *QuotaClamp) {
	f, _ := d.Round(0).Float64()
	return saturateQuota(f, "QuotaFromDecimal")
}

// QuotaFromDecimalStrict converts an in-range single-request quota and rejects
// a value that would otherwise be saturated at the int32 boundary.
func QuotaFromDecimalStrict(d decimal.Decimal) (int, error) {
	return strictQuota(QuotaFromDecimalChecked(d))
}

// QuotaFromPositiveDecimalChecked enforces DEC-001 minimum-1-Quota clamping:
// when a strictly positive decimal charge rounds to 0, it clamps up to 1 Quota
// ($0.000002); exact zero stays 0.
func QuotaFromPositiveDecimalChecked(d decimal.Decimal) (int, *QuotaClamp) {
	quota, clamp := QuotaFromDecimalChecked(d)
	if d.IsPositive() && quota == 0 {
		return 1, clamp
	}
	return quota, clamp
}

// QuotaFromPositiveDecimalStrict is QuotaFromPositiveDecimalChecked with strict
// overflow rejection.
func QuotaFromPositiveDecimalStrict(d decimal.Decimal) (int, error) {
	return strictQuota(QuotaFromPositiveDecimalChecked(d))
}

// WalletQuotaFromDecimalStrict converts wallet and top-up values within the
// JavaScript-safe integer range, which is also exactly representable by float64.
func WalletQuotaFromDecimalStrict(d decimal.Decimal) (int, error) {
	f, _ := d.Round(0).Float64()
	return strictQuota(saturateQuotaBounded(f, "WalletQuotaFromDecimal", MaxWalletQuota, -MaxWalletQuota))
}

// WalletQuotaRoundChecked rounds a float64 wallet-scale quota into [-MaxWalletQuota, MaxWalletQuota].
func WalletQuotaRoundChecked(value float64) (int, *QuotaClamp) {
	return saturateQuotaBounded(math.Round(value), "WalletQuotaRound", MaxWalletQuota, -MaxWalletQuota)
}

// ParseBoundedDecimalString parses a plain decimal literal without scientific
// notation (rejecting e/E exponents that can trigger giant big.Int.Exp CPU/OOM
// allocations in shopspring/decimal) and bounds integer/fractional digit counts (R5-05).
func ParseBoundedDecimalString(raw string, maxIntDigits, maxFracDigits int) (decimal.Decimal, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return decimal.Zero, errors.New("empty decimal string")
	}
	check := s
	if check[0] == '+' || check[0] == '-' {
		check = check[1:]
	}
	if check == "" {
		return decimal.Zero, errors.New("invalid decimal string")
	}
	intPart, fracPart, hasDot := strings.Cut(check, ".")
	if hasDot && strings.ContainsRune(fracPart, '.') {
		return decimal.Zero, errors.New("invalid decimal string")
	}
	if len(intPart) == 0 && len(fracPart) == 0 {
		return decimal.Zero, errors.New("invalid decimal string")
	}
	if maxIntDigits >= 0 && len(intPart) > maxIntDigits {
		return decimal.Zero, errors.New("decimal integer part exceeds limit")
	}
	if maxFracDigits == 0 && hasDot && len(fracPart) > 0 {
		for i := range len(fracPart) {
			if fracPart[i] != '0' {
				return decimal.Zero, errors.New("decimal fractional part not allowed")
			}
		}
		if len(fracPart) > 8 {
			return decimal.Zero, errors.New("decimal fractional part exceeds limit")
		}
	} else if maxFracDigits > 0 && len(fracPart) > maxFracDigits {
		return decimal.Zero, errors.New("decimal fractional part exceeds limit")
	}
	for i := range len(intPart) {
		if intPart[i] < '0' || intPart[i] > '9' {
			return decimal.Zero, errors.New("invalid decimal digit")
		}
	}
	for i := range len(fracPart) {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return decimal.Zero, errors.New("invalid decimal digit")
		}
	}
	return decimal.NewFromString(s)
}

// BoundedDecimal wraps decimal.Decimal for HTTP JSON request DTOs so scientific
// notation or giant-exponent literals are rejected at unmarshal time before any
// arithmetic, rounding, or String() call can allocate huge big.Ints (R6-03).
type BoundedDecimal struct {
	decimal.Decimal
}

func (b *BoundedDecimal) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		b.Decimal = decimal.Zero
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			b.Decimal = decimal.Zero
			return nil
		}
	}
	parsed, err := ParseBoundedDecimalString(s, 18, 12)
	if err != nil {
		return err
	}
	b.Decimal = parsed
	return nil
}

// DecimalNumber wraps decimal.Decimal for financial configuration, rate, and
// referral API DTO fields so values stay exact in Go (zero float64) while
// serializing as unquoted JSON numbers for frontend compatibility.
type DecimalNumber struct {
	decimal.Decimal
}

// NewDecimalNumber wraps a decimal.Decimal as a JSON-number-compatible value.
func NewDecimalNumber(v decimal.Decimal) DecimalNumber {
	return DecimalNumber{Decimal: v}
}

// NewDecimalNumberPtr returns a pointer to a DecimalNumber copy.
func NewDecimalNumberPtr(v decimal.Decimal) *DecimalNumber {
	n := DecimalNumber{Decimal: v}
	return &n
}

// NewDecimalNumberFromInt returns a pointer to an integer DecimalNumber.
func NewDecimalNumberFromInt(v int64) *DecimalNumber {
	return NewDecimalNumberPtr(decimal.NewFromInt(v))
}

// CloneDecimalNumberPtr returns a shallow value copy of ptr, or nil if ptr is nil.
func CloneDecimalNumberPtr(ptr *DecimalNumber) *DecimalNumber {
	if ptr == nil {
		return nil
	}
	cp := *ptr
	return &cp
}

// MarshalJSON emits a plain JSON number (without quotes) matching legacy float64 JSON shape.
func (d DecimalNumber) MarshalJSON() ([]byte, error) {
	return []byte(d.Decimal.String()), nil
}

// UnmarshalJSON parses a JSON number or numeric string using bounded decimal parsing.
func (d *DecimalNumber) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		d.Decimal = decimal.Zero
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			d.Decimal = decimal.Zero
			return nil
		}
	}
	parsed, err := ParseBoundedDecimalString(s, 18, 8)
	if err != nil {
		return err
	}
	d.Decimal = parsed
	return nil
}

// Value implements driver.Valuer for GORM/database/sql persistence.
func (d DecimalNumber) Value() (driver.Value, error) {
	return d.Decimal.Value()
}

// Scan implements sql.Scanner for GORM/database/sql reads.
func (d *DecimalNumber) Scan(value any) error {
	if value == nil {
		d.Decimal = decimal.Zero
		return nil
	}
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("non-finite decimal value")
		}
		parsed, err := ParseBoundedDecimalString(strconv.FormatFloat(v, 'f', -1, 64), 18, 8)
		if err != nil {
			return err
		}
		d.Decimal = parsed
		return nil
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return fmt.Errorf("non-finite decimal value")
		}
		parsed, err := ParseBoundedDecimalString(strconv.FormatFloat(float64(v), 'f', -1, 32), 18, 8)
		if err != nil {
			return err
		}
		d.Decimal = parsed
		return nil
	default:
		return d.Decimal.Scan(value)
	}
}
