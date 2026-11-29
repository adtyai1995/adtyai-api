package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminFinanceUnifiedOrdersRemovesStaffAdjustmentAndSurfacesLegacyStaffBalance(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.BillingOperation{},
		&model.AdtyManualRefund{},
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
