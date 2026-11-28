package common

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuotaClampAuditMapAndMarshalJSONHandleNonFiniteFloats(t *testing.T) {
	cases := []struct {
		name         string
		clamp        QuotaClamp
		wantOriginal any
	}{
		{
			name:         "nan",
			clamp:        QuotaClamp{Op: "QuotaFromFloat", Kind: QuotaClampNaN, Original: math.NaN(), Clamped: 0},
			wantOriginal: "NaN",
		},
		{
			name:         "pos_inf",
			clamp:        QuotaClamp{Op: "QuotaRound", Kind: QuotaClampOverflow, Original: math.Inf(1), Clamped: MaxQuota},
			wantOriginal: "+Inf",
		},
		{
			name:         "neg_inf",
			clamp:        QuotaClamp{Op: "QuotaRound", Kind: QuotaClampUnderflow, Original: math.Inf(-1), Clamped: MinQuota},
			wantOriginal: "-Inf",
		},
		{
			name:         "finite",
			clamp:        QuotaClamp{Op: "QuotaFromDecimal", Kind: QuotaClampOverflow, Original: 3e9, Clamped: MaxQuota},
			wantOriginal: float64(3e9),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			audit := tc.clamp.AuditMap()
			require.NotNil(t, audit)
			assert.Equal(t, tc.clamp.Op, audit["op"])
			assert.Equal(t, tc.clamp.Kind, audit["kind"])
			assert.Equal(t, tc.wantOriginal, audit["original"])
			assert.Equal(t, tc.clamp.Clamped, audit["clamped"])

			auditJSON, err := json.Marshal(audit)
			require.NoError(t, err)
			assert.NotEmpty(t, auditJSON)

			valJSON, err := json.Marshal(tc.clamp)
			require.NoError(t, err)
			ptrJSON, err := json.Marshal(&tc.clamp)
			require.NoError(t, err)
			assert.Equal(t, string(valJSON), string(ptrJSON))

			var decoded map[string]any
			require.NoError(t, json.Unmarshal(ptrJSON, &decoded))
			assert.Equal(t, tc.clamp.Op, decoded["op"])
			assert.Equal(t, string(tc.clamp.Kind), decoded["kind"])
			assert.Equal(t, tc.wantOriginal, decoded["original"])
			assert.Equal(t, float64(tc.clamp.Clamped), decoded["clamped"])
		})
	}

	var nilClamp *QuotaClamp
	assert.Nil(t, nilClamp.AuditMap())
}
