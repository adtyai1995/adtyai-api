package service

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRefreshTieredBillingGroupClampsPositiveSubHalfQuota(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
		BillingMode:                      "tiered_expr",
		EstimatedQuotaBeforeGroupDecimal: "0.4",
		GroupRatio:                       2,
		GroupRatioDecimal:                "2",
	}
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.PriceData.GroupRatioInfo.SetBilledGroupRatio(decimal.NewFromInt(1))

	snap, err := refreshTieredBillingGroup(info)
	require.NoError(t, err)
	require.NotNil(t, snap)
	assert.Equal(t, 1, snap.EstimatedQuotaAfterGroup)

	info.TieredBillingSnapshot.EstimatedQuotaBeforeGroupDecimal = "0"
	info.TieredBillingSnapshot.GroupRatioDecimal = "9"
	snap, err = refreshTieredBillingGroup(info)
	require.NoError(t, err)
	require.NotNil(t, snap)
	assert.Equal(t, 0, snap.EstimatedQuotaAfterGroup)
}
