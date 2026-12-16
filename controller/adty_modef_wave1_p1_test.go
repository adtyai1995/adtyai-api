package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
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

func TestModeF_P1_06_MigratedSubsiteLedgersHiddenFromNonRootAdmin(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.BillingOperation{},
		&model.AdtyWithdrawal{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtyFundBatch{},
		&model.ReferralCommission{},
	))

	migrated := model.User{Id: 301, Username: "migrated_u", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}
	require.NoError(t, db.Create(&migrated).Error)

	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "VCH-MAIN-1", SiteId: 0, UserId: migrated.Id, Provider: model.AdtyVoucherProvider}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{TradeNo: "VCH-SITE-9", SiteId: 9, UserId: migrated.Id, Provider: model.AdtyVoucherProvider}).Error)

	mainAdj := model.AdtyFinancialAdjustment{UserId: migrated.Id, SiteId: 0, Mode: "quota", Direction: "credit", IdempotencyKey: "adj-m-301"}
	siteAdj := model.AdtyFinancialAdjustment{UserId: migrated.Id, SiteId: 9, Mode: "quota", Direction: "credit", IdempotencyKey: "adj-s-301"}
	require.NoError(t, db.Create(&mainAdj).Error)
	require.NoError(t, db.Create(&siteAdj).Error)

	siteComm := model.ReferralCommission{SiteId: 9, ProgramKind: model.ReferralProgramSiteInvite, AffiliateUserId: migrated.Id}
	mainComm := model.ReferralCommission{SiteId: 0, ProgramKind: model.ReferralProgramMain, AffiliateUserId: migrated.Id}
	require.NoError(t, db.Create(&siteComm).Error)
	require.NoError(t, db.Create(&mainComm).Error)

	now := time.Now().Unix()
	ledgers := []model.AdtyBalanceLedger{
		{UserId: migrated.Id, DeltaQuota: 1000, Type: model.AdtyLedgerTypeVoucher, RefType: "voucher", RefId: "VCH-MAIN-1", Reason: "main voucher", CreatedAt: now - 10},
		{UserId: migrated.Id, DeltaQuota: 2000, Type: model.AdtyLedgerTypeVoucher, RefType: "voucher", RefId: "VCH-SITE-9", Reason: "site voucher", CreatedAt: now - 9},
		{UserId: migrated.Id, DeltaQuota: 3000, Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "site_invite", RefId: "SI-1", Reason: "site invite credit", CreatedAt: now - 8},
		{UserId: migrated.Id, DeltaQuota: 4000, Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "site_invite_withdrawal", RefId: "99", Reason: "site invite withdraw", CreatedAt: now - 7},
		{UserId: migrated.Id, DeltaQuota: 5000, Type: model.AdtyLedgerTypeManualAdjust, RefType: "financial_adjustment", RefId: strconv.FormatInt(mainAdj.Id, 10), Reason: "main adjust", CreatedAt: now - 6},
		{UserId: migrated.Id, DeltaQuota: 6000, Type: model.AdtyLedgerTypeManualAdjust, RefType: "financial_adjustment", RefId: strconv.FormatInt(siteAdj.Id, 10), Reason: "site adjust", CreatedAt: now - 5},
		{UserId: migrated.Id, DeltaQuota: -700, Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "referral_commission_clawback", RefId: strconv.Itoa(siteComm.Id), Reason: "site clawback", CreatedAt: now - 4},
		{UserId: migrated.Id, DeltaQuota: -800, Type: model.AdtyLedgerTypeCommissionTransfer, RefType: "referral_commission_clawback", RefId: strconv.Itoa(mainComm.Id), Reason: "main clawback", CreatedAt: now - 3},
	}
	for i := range ledgers {
		require.NoError(t, db.Create(&ledgers[i]).Error)
	}

	// 1. ListAdtyLedgers(mainSiteOnly=true) hides site voucher, site_invite, site_invite_withdrawal, site adjustment, and site clawback.
	rows, total, err := model.ListAdtyLedgers(migrated.Id, &common.PageInfo{Page: 1, PageSize: 50}, true)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	reasons := make([]string, 0, len(rows))
	for _, r := range rows {
		reasons = append(reasons, r.Reason)
	}
	assert.ElementsMatch(t, []string{"main voucher", "main adjust", "main clawback"}, reasons)

	// 2. GetRechargeAudit (order_type=other, balance_ledger) for non-root finance admin hides subsite-origin rows.
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/finance/orders?order_type=other&user_id=301&page=1&page_size=50", nil)
	c.Set("role", common.RoleAdminUser)
	GetRechargeAudit(c)
	require.Equal(t, http.StatusOK, w.Code)
	var adminResp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int `json:"total"`
			Items []struct {
				CreditQuota int64 `json:"credit_quota"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &adminResp))
	assert.True(t, adminResp.Success)
	// balance_ledger excludes type IN ('topup','refund','voucher') and ref_type IN ('site_invite_withdrawal','referral_withdrawal'),
	// so main adjust (+5000) and main clawback (-800) remain, while site_invite (+3000), site adjust (+6000), and site clawback (-700) are hidden.
	assert.Equal(t, 2, adminResp.Data.Total)
	quotas := make([]int64, 0, len(adminResp.Data.Items))
	for _, it := range adminResp.Data.Items {
		quotas = append(quotas, it.CreditQuota)
	}
	assert.ElementsMatch(t, []int64{5000, -800}, quotas)
}

func TestModeF_P1_07_BEpusdtWritebackUncertainOrphanBlocksAutoExpiry(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PaymentOrphanEvent{}))
	oldBefore := model.AdtyBeforeExpireReleaseTx
	t.Cleanup(func() { model.AdtyBeforeExpireReleaseTx = oldBefore })
	service.InitAdtyHooks()

	now := time.Now().Unix()
	order := model.PaymentOrder{
		TradeNo:   "EPU-WB-FAIL-1",
		UserId:    401,
		Provider:  model.PaymentProviderAdtyBEpusdt,
		Method:    "usdt.trc20",
		Status:    common.TopUpStatusPending,
		FaceUSD:   decimal.NewFromInt(10),
		PayAmount: decimal.NewFromInt(10),
		ExpireAt:  now - 300,
		CreatedAt: now - 900,
	}
	require.NoError(t, db.Create(&order).Error)

	out := &service.AdtyBEpusdtCheckoutOutput{
		Order: &service.BEpusdtOrder{
			TradeId:      "BEP-GW-99",
			Address:      "TTestAddr123456",
			ActualAmount: decimal.NewFromInt(10),
			GatewayBase:  "https://bepusdt.example",
		},
		Fields: map[string]any{
			"gateway_trade_id": "BEP-GW-99",
			"pay_address":      "TTestAddr123456",
			"pay_url":          "https://bepusdt.example/pay/BEP-GW-99",
			"checkout_gateway": "https://bepusdt.example",
			"pay_amount":       decimal.NewFromInt(10),
			"expire_at":        now + 600,
		},
	}

	// Overlay helper preserves in-memory gateway identity for immediate recovery.
	overlaid := applyBEpusdtCheckoutFields(&order, out.Fields)
	require.NotNil(t, overlaid)
	assert.Equal(t, "BEP-GW-99", overlaid.GatewayTradeId)
	assert.Equal(t, "TTestAddr123456", overlaid.PayAddress)
	assert.Equal(t, "https://bepusdt.example", overlaid.CheckoutGateway)
	assert.Equal(t, "", order.GatewayTradeId, "must not mutate original order struct")

	// Recording the writeback-uncertain orphan must stop ExpireAdtyTopUps from silently
	// expiring the order even though gateway_trade_id was never written to payment_orders.
	recordBEpusdtWritebackUncertainOrphan(&order, out, errors.New("db timeout"), errors.New("gateway timeout"))

	expired, err := model.ExpireAdtyTopUps(now, 20)
	require.NoError(t, err)
	assert.Empty(t, expired, "order with open bepusdt-writeback-uncertain orphan must not auto-expire")

	var reloaded model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", order.TradeNo).First(&reloaded).Error)
	assert.Equal(t, common.TopUpStatusPending, reloaded.Status)

	var orphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "bepusdt-writeback-uncertain:"+order.TradeNo).First(&orphan).Error)
	assert.Equal(t, "channel_deleted_unknown", orphan.EventType)
	assert.Equal(t, "BEP-GW-99", orphan.SessionID)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)
}
