package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteEarningReviewRejectsOrdinaryFinanceBeforeReadingOrWriting(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySiteEarningEvent{}))
	for _, handler := range []gin.HandlerFunc{GetAdtySiteEarningReviews, ReviewAdtySiteEarning} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", 15)
		c.Set("role", common.RoleAdminUser)
		c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"operation_key":"held","original_charge":"released","reason":"verified"}`))
		handler(c)
		assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	}
	_, _, err := service.ReviewAdtySiteEarningRootWithAuditForActor("held", 15, common.RoleAdminUser, false, model.AdtyEarningOriginalReleased, "verified")
	assert.ErrorIs(t, err, model.ErrUserQuotaPermission)
}

func TestAdminFinanceUnifiedOrdersRemovesStaffAdjustmentAndSurfacesLegacyStaffBalance(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.BillingOperation{},
		&model.AdtyWithdrawal{},
	))

	assert.NotContains(t, unifiedOrderTypeOptions, "staff_adjustment")
	_, ok := normalizeUnifiedOrderType("staff_adjustment")
	assert.False(t, ok)

	require.NoError(t, db.Create(&model.User{
		Id:       81,
		Username: "legacy_staff_user",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}).Error)
	now := time.Now().Unix()
	key1 := "legacy-staff-bal-1"
	key2 := "legacy-staff-req-2"
	require.NoError(t, db.Create(&model.AdtyBalanceLedger{
		UserId:         81,
		OwnerType:      model.AdtyBalanceOwnerUser,
		OwnerId:        81,
		DeltaQuota:     500_000,
		Type:           "manual_adjust",
		RefType:        "staff_balance",
		RefId:          "SB-1",
		IdempotencyKey: &key1,
		CreatedAt:      now - 10,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyBalanceLedger{
		UserId:         81,
		OwnerType:      model.AdtyBalanceOwnerUser,
		OwnerId:        81,
		DeltaQuota:     -250_000,
		Type:           "manual_adjust",
		RefType:        "staff_balance_request",
		RefId:          "SBR-2",
		IdempotencyKey: &key2,
		CreatedAt:      now - 5,
	}).Error)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/finance/orders?order_type=other&user_id=81&page=1&page_size=20", nil)
	c.Set("role", common.RoleRootUser)
	GetRechargeAudit(c)

	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int `json:"total"`
			Items []struct {
				OrderType  string `json:"order_type"`
				SourceType string `json:"source_type"`
				DeltaQuota int64  `json:"credit_quota"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Success, w.Body.String())
	assert.Equal(t, 2, resp.Data.Total)
	require.Len(t, resp.Data.Items, 2)
	for _, it := range resp.Data.Items {
		assert.Equal(t, "other", it.OrderType)
		assert.Equal(t, "balance_ledger", it.SourceType)
	}
}

func TestRechargeAuditRetiresManualRefundsAndKeepsTheOriginalOrder(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.BillingOperation{}, &model.AdtyWithdrawal{}))
	// A retained legacy table must not be needed to project current order data.
	require.NoError(t, db.Exec("CREATE TABLE adty_manual_refunds (refund_id TEXT PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("INSERT INTO adty_manual_refunds (refund_id) VALUES (?)", "RF-HISTORY").Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		UserId: 81, TradeNo: "ORD-ORIGINAL", Status: "refunded", CreatedAt: 100,
	}).Error)

	request := func(handler gin.HandlerFunc, query, tradeNo string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("role", common.RoleRootUser)
		c.Request = httptest.NewRequest(http.MethodGet, "/?"+query, nil)
		c.Params = gin.Params{{Key: "trade_no", Value: tradeNo}}
		handler(c)
		return w
	}

	t.Run("list totals count the original order only", func(t *testing.T) {
		w := request(GetRechargeAudit, "page_size=1", "")
		var response struct {
			Success bool
			Data    struct {
				Total int
				Items []rechargeAuditOrder
			}
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		require.True(t, response.Success, w.Body.String())
		require.Equal(t, 1, response.Data.Total)
		require.Len(t, response.Data.Items, 1)
		assert.Equal(t, "ORD-ORIGINAL", response.Data.Items[0].TradeNo)
		assert.Equal(t, "closed", response.Data.Items[0].Status)
		assert.NotContains(t, w.Body.String(), "refund")
	})
	t.Run("summary retains historical orders without advertising retired operations", func(t *testing.T) {
		w := request(GetRechargeAuditSummary, "", "")
		assert.Contains(t, w.Body.String(), `"orders":1`)
		assert.Contains(t, w.Body.String(), `"credited_usd":"0"`)
		assert.NotContains(t, w.Body.String(), "refund")
	})
	t.Run("order traces offer payment events and reviews", func(t *testing.T) {
		w := request(GetRechargeAuditOrder, "", "ORD-ORIGINAL")
		assert.Contains(t, w.Body.String(), `"success":true`)
		assert.Contains(t, w.Body.String(), `"reviews"`)
		assert.NotContains(t, w.Body.String(), "refund")
		w = request(GetRechargeAuditOrder, "section=refunds", "ORD-ORIGINAL")
		assert.Contains(t, w.Body.String(), `"success":false`)
	})
	t.Run("manual refund numbers cannot open an order", func(t *testing.T) {
		w := request(GetRechargeAuditOrder, "", "RF-HISTORY")
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}

// rules/03 §1.1: site owners and customers see an Epay order in USD only, while
// USDT orders keep their real payable amount.
func TestRechargeAuditOrderHidesEpayCNYFromOwnersAndCustomers(t *testing.T) {
	epay := rechargeAuditOrder{FaceUSD: decimal.NewFromInt(10), Money: 72, HasExt: true,
		PayAmount: decimal.NewFromInt(72), PayCurrency: "CNY", PaidAmount: decimal.NewFromInt(72), PaidCurrency: "CNY"}
	epay.hideEpayCNY()
	raw, err := common.Marshal(epay)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "CNY")
	assert.NotContains(t, string(raw), "72")
	assert.Equal(t, "10", epay.PayAmount.String())
	assert.Equal(t, "10", epay.PaidAmount.String())
	assert.Equal(t, 10.0, epay.Money)

	usdt := rechargeAuditOrder{FaceUSD: decimal.NewFromInt(10), PayAmount: decimal.RequireFromString("10.0123"), PayCurrency: "USDT"}
	usdt.hideEpayCNY()
	assert.Equal(t, "10.0123", usdt.PayAmount.String())
	assert.Equal(t, "USDT", usdt.PayCurrency)
}
