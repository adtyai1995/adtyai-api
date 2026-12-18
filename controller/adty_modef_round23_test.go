package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R23_01_02_OwnerUnifiedOrdersVisibilityAndFundsTrace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.PaymentOrder{},
		&model.BillingOperation{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyWithdrawal{},
		&model.ReferralCommission{},
		&model.AdtyAccountLedger{},
	))

	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	now := time.Now().Unix()
	owner := model.User{Username: "r23_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&owner).Error)

	site := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "r23-vis",
		Status:      model.AdtySiteStatusActive,
		Visibility:  `{"customer_topups":"off","customer_usage":"off","customer_balance":"off"}`,
	}
	require.NoError(t, db.Create(&site).Error)

	cust := model.User{Username: "r23_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id}
	require.NoError(t, db.Create(&cust).Error)

	custTopup := model.PaymentOrder{
		TradeNo:     "R23-CUST-TOPUP",
		UserId:      cust.Id,
		SiteId:      site.Id,
		Business:    model.AdtyBusinessWalletTopup,
		Provider:    model.PaymentProviderAdtyBEpusdt,
		Method:      "usdt.trc20",
		Status:      common.TopUpStatusSuccess,
		FaceUSD:     decimal.NewFromInt(20),
		CreditQuota: 10_000_000,
		PayAmount:   decimal.NewFromInt(20),
		PayCurrency: "USD",
		CreatedAt:   now - 60,
	}
	require.NoError(t, db.Create(&custTopup).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		UserId:    cust.Id,
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   int64(cust.Id),
		SiteId:    &site.Id,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Source:    custTopup.TradeNo,
		Original:  10_000_000,
		Remaining: 4_321_000,
		Status:    model.AdtyFundBatchStatusActive,
		CreatedAt: now - 60,
	}).Error)

	ownerMarginTopup := model.PaymentOrder{
		TradeNo:     "R23-OWNER-MARGIN",
		UserId:      owner.Id,
		SiteId:      site.Id,
		Business:    model.AdtyBusinessOwnerMarginTopup,
		Provider:    model.PaymentProviderAdtyBEpusdt,
		Method:      "usdt.trc20",
		Status:      common.TopUpStatusSuccess,
		FaceUSD:     decimal.NewFromInt(100),
		CreditQuota: 0,
		PayAmount:   decimal.NewFromInt(100),
		PayCurrency: "USD",
		CreatedAt:   now - 50,
	}
	require.NoError(t, db.Create(&ownerMarginTopup).Error)

	custConsume := model.BillingOperation{
		OperationKey: "request:r23-cust-consume",
		UserId:       cust.Id,
		SiteId:       site.Id,
		PayerKind:    model.BillingPayerPersonal,
		State:        model.BillingSettled,
		AppliedQuota: 500_000,
		CreatedAt:    now - 40,
		UpdatedAt:    now - 40,
	}
	require.NoError(t, db.Create(&custConsume).Error)

	ownerConsume := model.BillingOperation{
		OperationKey: "request:r23-owner-consume",
		UserId:       owner.Id,
		SiteId:       site.Id,
		PayerKind:    model.BillingPayerOwner,
		State:        model.BillingSettled,
		AppliedQuota: 250_000,
		CreatedAt:    now - 30,
		UpdatedAt:    now - 30,
	}
	require.NoError(t, db.Create(&ownerConsume).Error)

	callOwner := func(path string, handler gin.HandlerFunc, paramTradeNo string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, path, nil)
		c.Set("id", owner.Id)
		c.Set("role", common.RoleCommonUser)
		c.Set("adty_owner_site", &site)
		if paramTradeNo != "" {
			c.Params = gin.Params{{Key: "trade_no", Value: paramTradeNo}}
		}
		handler(c)
		return w
	}

	// R23-01: visibility off hides customer topups & consumption from list and detail,
	// while retaining owner's own private margin topup & self-use consumption.
	listW := callOwner("/api/adty/site/orders", GetAdtyOwnerOrders, "")
	require.Equal(t, http.StatusOK, listW.Code, listW.Body.String())
	assert.NotContains(t, listW.Body.String(), custTopup.TradeNo)
	assert.NotContains(t, listW.Body.String(), custConsume.OperationKey)
	assert.Contains(t, listW.Body.String(), ownerMarginTopup.TradeNo)
	assert.Contains(t, listW.Body.String(), ownerConsume.OperationKey)

	detailHiddenTopup := callOwner("/api/adty/site/orders/"+custTopup.TradeNo, GetAdtyOwnerOrder, custTopup.TradeNo)
	assert.Equal(t, http.StatusNotFound, detailHiddenTopup.Code, detailHiddenTopup.Body.String())

	detailHiddenConsume := callOwner("/api/adty/site/orders/"+custConsume.OperationKey, GetAdtyOwnerOrder, custConsume.OperationKey)
	assert.Equal(t, http.StatusNotFound, detailHiddenConsume.Code, detailHiddenConsume.Body.String())

	// Enable customer_topups & customer_usage: customer orders appear,
	// but R23-02 ensures section=funds is NEVER exposed to site owners (active or archived).
	require.NoError(t, db.Model(&site).Update("visibility", `{"customer_topups":"on","customer_usage":"on","customer_balance":"off"}`).Error)
	site.Visibility = `{"customer_topups":"on","customer_usage":"on","customer_balance":"off"}`

	listOnW := callOwner("/api/adty/site/orders", GetAdtyOwnerOrders, "")
	require.Equal(t, http.StatusOK, listOnW.Code, listOnW.Body.String())
	assert.Contains(t, listOnW.Body.String(), custTopup.TradeNo)
	assert.Contains(t, listOnW.Body.String(), custConsume.OperationKey)

	ownerPaymentsW := callOwner("/api/adty/site/orders/"+custTopup.TradeNo+"?section=payments", GetAdtyOwnerOrder, custTopup.TradeNo)
	require.Equal(t, http.StatusOK, ownerPaymentsW.Code, ownerPaymentsW.Body.String())
	var ownerResp struct {
		Data struct {
			Sections []string `json:"sections"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(ownerPaymentsW.Body.Bytes(), &ownerResp))
	assert.NotContains(t, ownerResp.Data.Sections, "funds")

	ownerFundsW := callOwner("/api/adty/site/orders/"+custTopup.TradeNo+"?section=funds", GetAdtyOwnerOrder, custTopup.TradeNo)
	assert.NotContains(t, ownerFundsW.Body.String(), "4321000")
	assert.Contains(t, ownerFundsW.Body.String(), `"success":false`)

	// Self customer order trace STILL exposes own funds section.
	selfW := httptest.NewRecorder()
	selfCtx, _ := gin.CreateTestContext(selfW)
	selfCtx.Request = httptest.NewRequest(http.MethodGet, "/api/adty/self/orders/"+custTopup.TradeNo+"?section=funds", nil)
	selfCtx.Set("id", cust.Id)
	selfCtx.Set("role", common.RoleCommonUser)
	selfCtx.Params = gin.Params{{Key: "trade_no", Value: custTopup.TradeNo}}
	GetAdtySelfOrder(selfCtx)
	require.Equal(t, http.StatusOK, selfW.Code, selfW.Body.String())
	assert.Contains(t, selfW.Body.String(), "4321000")

	// Root audit trace STILL exposes funds section.
	rootW := httptest.NewRecorder()
	rootCtx, _ := gin.CreateTestContext(rootW)
	rootCtx.Request = httptest.NewRequest(http.MethodGet, "/api/user/admin/finance/recharge-audit/"+custTopup.TradeNo+"?section=funds", nil)
	rootCtx.Set("id", 999)
	rootCtx.Set("role", common.RoleRootUser)
	rootCtx.Params = gin.Params{{Key: "trade_no", Value: custTopup.TradeNo}}
	GetRechargeAuditOrder(rootCtx)
	require.Equal(t, http.StatusOK, rootW.Code, rootW.Body.String())
	assert.Contains(t, rootW.Body.String(), "4321000")
}

func TestModeF_R23_03_NonRootAdminLogEndpointsHardIsolateTopupLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Log{}))

	origDB, origLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = origDB, origLogDB })

	origRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = origRedis })

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.Log{
		UserId:    101,
		Username:  "subsite_customer",
		CreatedAt: now - 10,
		Type:      model.LogTypeTopup,
		Content:   "Top-up credited: $50.00",
		Quota:     25_000_000,
		Other:     `{"topup_order":{"trade_no":"SUB-TOPUP-001"},"admin_info":{"site_id":7,"business":"wallet_topup"}}`,
	}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    102,
		Username:  "subsite_owner",
		CreatedAt: now - 8,
		Type:      model.LogTypeTopup,
		Content:   "Margin top-up: $500.00",
		Quota:     250_000_000,
		Other:     `{"admin_info":{"site_id":7,"business":"owner_margin_topup"}}`,
	}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    101,
		Username:  "subsite_customer",
		CreatedAt: now - 5,
		Type:      model.LogTypeConsume,
		ModelName: "gpt-4o",
		Content:   "consume",
		Quota:     1000,
	}).Error)

	// 1. Non-Root Admin GetAllLogs (all types & type=1) excludes LogTypeTopup completely.
	for _, query := range []string{"/api/log/?p=1&page_size=20", "/api/log/?type=1&p=1&page_size=20"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, query, nil)
		c.Set("id", 50)
		c.Set("role", common.RoleAdminUser)
		GetAllLogs(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.NotContains(t, w.Body.String(), "SUB-TOPUP-001")
		assert.NotContains(t, w.Body.String(), "Margin top-up")
		if !strings.Contains(query, "type=1") {
			assert.Contains(t, w.Body.String(), "gpt-4o")
		}
	}

	// 2. Non-Root Admin ExportAllLogs excludes LogTypeTopup completely.
	expW := httptest.NewRecorder()
	expCtx, _ := gin.CreateTestContext(expW)
	expCtx.Request = httptest.NewRequest(http.MethodGet, "/api/log/export?type=1", nil)
	expCtx.Set("id", 50)
	expCtx.Set("role", common.RoleAdminUser)
	ExportAllLogs(expCtx)
	require.Equal(t, http.StatusOK, expW.Code, expW.Body.String())
	assert.NotContains(t, expW.Body.String(), "SUB-TOPUP-001")
	assert.NotContains(t, expW.Body.String(), "Margin top-up")

	// 3. Non-Root Admin GetLogsStat with type=1 returns zero without leaking top-up quota.
	statW := httptest.NewRecorder()
	statCtx, _ := gin.CreateTestContext(statW)
	statCtx.Request = httptest.NewRequest(http.MethodGet, "/api/log/stat?type=1", nil)
	statCtx.Set("id", 50)
	statCtx.Set("role", common.RoleAdminUser)
	GetLogsStat(statCtx)
	require.Equal(t, http.StatusOK, statW.Code, statW.Body.String())
	assert.Contains(t, statW.Body.String(), `"quota":0`)

	// 4. Root retains full visibility over LogTypeTopup rows.
	rootW := httptest.NewRecorder()
	rootCtx, _ := gin.CreateTestContext(rootW)
	rootCtx.Request = httptest.NewRequest(http.MethodGet, "/api/log/?type=1&p=1&page_size=20", nil)
	rootCtx.Set("id", 1)
	rootCtx.Set("role", common.RoleRootUser)
	GetAllLogs(rootCtx)
	require.Equal(t, http.StatusOK, rootW.Code, rootW.Body.String())
	assert.Contains(t, rootW.Body.String(), "SUB-TOPUP-001")
	assert.Contains(t, rootW.Body.String(), "Margin top-up")
}
