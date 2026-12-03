package helper

import (
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrechargeKeepsExactMillionthConversion(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UsingGroup: "default"}
	group := types.GroupRatioInfo{GroupRatio: 1}
	group.SetBilledGroupRatio(decimal.NewFromInt(1))
	got, err := modelPriceHelperTiered(c, info, "decimal-test", "p * 2.99999999999", 1, group)
	require.NoError(t, err)
	require.Equal(t, 1, got.QuotaToPreConsume)
	require.Equal(t, "1.499999999995", info.TieredBillingSnapshot.EstimatedQuotaBeforeGroupDecimal)
}

func TestRefreshPriceDataClampsPositiveSubHalfQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{}
	info.PriceData.UsePrice = true
	info.PriceData.SetBilledModelPrice(decimal.RequireFromString("0.0000008"))
	info.PriceData.GroupRatioInfo.SetBilledGroupRatio(decimal.NewFromInt(1))

	require.NoError(t, RefreshPriceDataForSelectedGroup(c, info))
	assert.Equal(t, 1, info.PriceData.Quota)
	assert.Equal(t, 1, info.PriceData.QuotaToPreConsume)

	info.PriceData.SetBilledModelPrice(decimal.Zero)
	require.NoError(t, RefreshPriceDataForSelectedGroup(c, info))
	assert.Equal(t, 0, info.PriceData.Quota)
	assert.Equal(t, 0, info.PriceData.QuotaToPreConsume)
}
