package types

import (
	"fmt"
	"math"

	"github.com/shopspring/decimal"
)

// Long-lived cache writes cost a fixed multiple of the short write price.
const (
	// https://docs.claude.com/en/docs/build-with-claude/prompt-caching#1-hour-cache-duration
	ClaudeCacheCreation1hMultiplier = 6 / 3.75
	// https://developers.openai.com/api/docs/guides/prompt-caching
	OpenAICacheCreation12hMultiplier = 2
)

type GroupRatioInfo struct {
	GroupRatio        float64
	GroupSpecialRatio float64
	HasSpecialRatio   bool
	SiteMarkup        float64 // 二开：已经乘进 GroupRatio 的分站倍率 k；0 或 1 表示没乘（任务 11.4）
	// GroupRatioDecimal is the financial authority for the billed group ratio
	// (including site supply/sell/team factors). The float64 GroupRatio field
	// stays for logs, snapshots, and legacy callers.
	GroupRatioDecimal    decimal.Decimal `json:"-"`
	hasGroupRatioDecimal bool
}

// SetBilledGroupRatio records the exact decimal group ratio used for billing.
func (g *GroupRatioInfo) SetBilledGroupRatio(value decimal.Decimal) {
	g.GroupRatioDecimal = value
	g.hasGroupRatioDecimal = true
}

// HasBilledGroupRatio reports whether SetBilledGroupRatio recorded an exact value.
func (g GroupRatioInfo) HasBilledGroupRatio() bool {
	return g.hasGroupRatioDecimal
}

func safeDecimalFromFloat(v float64) decimal.Decimal {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return decimal.Zero
	}
	return decimal.NewFromFloat(v)
}

// BilledGroupRatio returns the financial-authority group ratio. A missing
// decimal is converted from the float field once at this boundary.
func (g GroupRatioInfo) BilledGroupRatio() decimal.Decimal {
	if g.hasGroupRatioDecimal {
		return g.GroupRatioDecimal
	}
	return safeDecimalFromFloat(g.GroupRatio)
}

type PriceData struct {
	FreeModel             bool
	ModelPrice            float64
	ModelRatio            float64
	CompletionRatio       float64
	CacheRatio            float64
	CacheCreationRatio    float64
	CacheCreation5mRatio  float64
	CacheCreation1hRatio  float64
	CacheCreation12hRatio float64
	ImageRatio            float64
	AudioRatio            float64
	AudioCompletionRatio  float64
	otherRatios           map[string]float64
	UsePrice              bool
	Quota                 int // 按次计费的最终额度（MJ / Task）
	QuotaToPreConsume     int // 按量计费的预消耗额度
	GroupRatioInfo        GroupRatioInfo
	// Decimal authorities for official billing. The float64 fields above stay
	// for logs, display, and outbound JSON.
	ModelPriceDecimal              decimal.Decimal `json:"-"`
	hasModelPriceDecimal           bool
	ModelRatioDecimal              decimal.Decimal `json:"-"`
	hasModelRatioDecimal           bool
	CompletionRatioDecimal         decimal.Decimal `json:"-"`
	hasCompletionRatioDecimal      bool
	AudioRatioDecimal              decimal.Decimal `json:"-"`
	hasAudioRatioDecimal           bool
	AudioCompletionRatioDecimal    decimal.Decimal `json:"-"`
	hasAudioCompletionRatioDecimal bool
}

func (p *PriceData) SetBilledModelPrice(value decimal.Decimal) {
	p.ModelPriceDecimal = value
	p.hasModelPriceDecimal = true
}

func (p PriceData) HasBilledModelPrice() bool {
	return p.hasModelPriceDecimal
}

func (p PriceData) BilledModelPrice() decimal.Decimal {
	if p.hasModelPriceDecimal {
		return p.ModelPriceDecimal
	}
	return safeDecimalFromFloat(p.ModelPrice)
}

func (p *PriceData) SetBilledModelRatio(value decimal.Decimal) {
	p.ModelRatioDecimal = value
	p.hasModelRatioDecimal = true
}

func (p PriceData) HasBilledModelRatio() bool {
	return p.hasModelRatioDecimal
}

func (p PriceData) BilledModelRatio() decimal.Decimal {
	if p.hasModelRatioDecimal {
		return p.ModelRatioDecimal
	}
	return safeDecimalFromFloat(p.ModelRatio)
}

func (p *PriceData) SetBilledCompletionRatio(value decimal.Decimal) {
	p.CompletionRatioDecimal = value
	p.hasCompletionRatioDecimal = true
}

func (p PriceData) HasBilledCompletionRatio() bool {
	return p.hasCompletionRatioDecimal
}

func (p PriceData) BilledCompletionRatio() decimal.Decimal {
	if p.hasCompletionRatioDecimal {
		return p.CompletionRatioDecimal
	}
	return safeDecimalFromFloat(p.CompletionRatio)
}

func (p *PriceData) SetBilledAudioRatio(value decimal.Decimal) {
	p.AudioRatioDecimal = value
	p.hasAudioRatioDecimal = true
}

func (p PriceData) HasBilledAudioRatio() bool {
	return p.hasAudioRatioDecimal
}

func (p PriceData) BilledAudioRatio() decimal.Decimal {
	if p.hasAudioRatioDecimal {
		return p.AudioRatioDecimal
	}
	return safeDecimalFromFloat(p.AudioRatio)
}

func (p *PriceData) SetBilledAudioCompletionRatio(value decimal.Decimal) {
	p.AudioCompletionRatioDecimal = value
	p.hasAudioCompletionRatioDecimal = true
}

func (p PriceData) HasBilledAudioCompletionRatio() bool {
	return p.hasAudioCompletionRatioDecimal
}

func (p PriceData) BilledAudioCompletionRatio() decimal.Decimal {
	if p.hasAudioCompletionRatioDecimal {
		return p.AudioCompletionRatioDecimal
	}
	return safeDecimalFromFloat(p.AudioCompletionRatio)
}

func (p *PriceData) AddOtherRatio(key string, ratio float64) {
	if !isValidOtherRatio(ratio) {
		return
	}
	if p.otherRatios == nil {
		p.otherRatios = make(map[string]float64)
	}
	p.otherRatios[key] = ratio
}

func (p *PriceData) ReplaceOtherRatios(ratios map[string]float64) bool {
	p.otherRatios = nil
	for key, ratio := range ratios {
		p.AddOtherRatio(key, ratio)
	}
	return len(p.otherRatios) > 0
}

func (p *PriceData) HasOtherRatio(key string) bool {
	ratio, ok := p.otherRatios[key]
	return ok && isValidOtherRatio(ratio)
}

func (p *PriceData) OtherRatios() map[string]float64 {
	if len(p.otherRatios) == 0 {
		return nil
	}
	ratios := make(map[string]float64, len(p.otherRatios))
	for key, ratio := range p.otherRatios {
		if isValidOtherRatio(ratio) {
			ratios[key] = ratio
		}
	}
	if len(ratios) == 0 {
		return nil
	}
	return ratios
}

func (p *PriceData) OtherRatioMultiplier() float64 {
	multiplier := 1.0
	for _, ratio := range p.otherRatios {
		if isValidOtherRatio(ratio) && ratio != 1.0 {
			multiplier *= ratio
		}
	}
	return multiplier
}

func (p *PriceData) ApplyOtherRatiosToFloat(value float64) float64 {
	return value * p.OtherRatioMultiplier()
}

func (p *PriceData) ApplyOtherRatiosToDecimal(value decimal.Decimal) decimal.Decimal {
	for _, ratio := range p.otherRatios {
		if isValidOtherRatio(ratio) && ratio != 1.0 {
			value = value.Mul(safeDecimalFromFloat(ratio))
		}
	}
	return value
}

func (p *PriceData) RemoveOtherRatiosFromFloat(value float64) float64 {
	for _, ratio := range p.otherRatios {
		if isValidOtherRatio(ratio) && ratio != 1.0 {
			value /= ratio
		}
	}
	return value
}

func isValidOtherRatio(ratio float64) bool {
	return !math.IsNaN(ratio) && !math.IsInf(ratio, 0) && ratio > 0
}

func (p *PriceData) ToSetting() string {
	return fmt.Sprintf("ModelPrice: %f, ModelRatio: %f, CompletionRatio: %f, CacheRatio: %f, GroupRatio: %f, UsePrice: %t, CacheCreationRatio: %f, CacheCreation5mRatio: %f, CacheCreation1hRatio: %f, CacheCreation12hRatio: %f, QuotaToPreConsume: %d, ImageRatio: %f, AudioRatio: %f, AudioCompletionRatio: %f", p.ModelPrice, p.ModelRatio, p.CompletionRatio, p.CacheRatio, p.GroupRatioInfo.GroupRatio, p.UsePrice, p.CacheCreationRatio, p.CacheCreation5mRatio, p.CacheCreation1hRatio, p.CacheCreation12hRatio, p.QuotaToPreConsume, p.ImageRatio, p.AudioRatio, p.AudioCompletionRatio)
}
