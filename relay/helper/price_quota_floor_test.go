package helper

import (
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
