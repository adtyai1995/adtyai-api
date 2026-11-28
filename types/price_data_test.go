package types

import (
	"math"
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
)

func TestPriceDataBilledMethodsDoNotPanicOnNonFiniteFloats(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		pd := PriceData{
			ModelPrice:           bad,
			ModelRatio:           bad,
			CompletionRatio:      bad,
			AudioRatio:           bad,
			AudioCompletionRatio: bad,
			GroupRatioInfo: GroupRatioInfo{
				GroupRatio: bad,
			},
		}
		assert.NotPanics(t, func() {
			assert.True(t, pd.GroupRatioInfo.BilledGroupRatio().Equal(decimal.Zero))
			assert.True(t, pd.BilledModelPrice().Equal(decimal.Zero))
			assert.True(t, pd.BilledModelRatio().Equal(decimal.Zero))
			assert.True(t, pd.BilledCompletionRatio().Equal(decimal.Zero))
			assert.True(t, pd.BilledAudioRatio().Equal(decimal.Zero))
			assert.True(t, pd.BilledAudioCompletionRatio().Equal(decimal.Zero))
			pd.AddOtherRatio("k", bad)
			assert.False(t, pd.HasOtherRatio("k"))
			assert.True(t, pd.ApplyOtherRatiosToDecimal(decimal.NewFromInt(10)).Equal(decimal.NewFromInt(10)))
		})
	}
}
