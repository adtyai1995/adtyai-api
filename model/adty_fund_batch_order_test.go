package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPrincipalFundBatchesBreakTiesByID(t *testing.T) {
	rows := []AdtyFundBatch{
		{Id: 3, Kind: AdtyFundBatchKindPrincipal, Source: "a", CreatedAt: 100},
		{Id: 1, Kind: AdtyFundBatchKindPrincipal, Source: "z", CreatedAt: 100},
		{Id: 2, Kind: AdtyFundBatchKindPrincipal, Source: "m", CreatedAt: 100},
		{Id: 4, Kind: AdtyFundBatchKindPrincipal, Source: "a", CreatedAt: 50},
	}
	sortAdtyFundBatches(rows)
	got := []int64{rows[0].Id, rows[1].Id, rows[2].Id, rows[3].Id}
	assert.Equal(t, []int64{4, 1, 2, 3}, got)
}
