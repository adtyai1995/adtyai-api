package adty_setting

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateResellerPatchTrialGrantNonFiniteRejected(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	nan := math.NaN()
	neg := -1.0
	zero := 0.0
	pos := 5.0

	for _, bad := range []*float64{&posInf, &negInf, &nan, &neg} {
		s := DefaultResellerSetting()
		s.TrialGrantMaxUSD = bad
		assert.Error(t, ValidateResellerPatch(&s, false, map[string]string{"trial_grant_max_usd": "x"}))

		s2 := DefaultResellerSetting()
		s2.TrialGrantDailyUSD = bad
		assert.Error(t, ValidateResellerPatch(&s2, false, map[string]string{"trial_grant_daily_usd": "x"}))
	}

	for _, good := range []*float64{&zero, &pos} {
		s := DefaultResellerSetting()
		s.TrialGrantMaxUSD = good
		s.TrialGrantDailyUSD = good
		assert.NoError(t, ValidateResellerPatch(&s, false, map[string]string{
			"trial_grant_max_usd":   "5",
			"trial_grant_daily_usd": "5",
		}))
	}
}
