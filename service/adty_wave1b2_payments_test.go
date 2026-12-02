package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWave1B2EpayMD5HTTPSAndChannelCancelAndRefundedTradeNo(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PaymentOrder{}, &model.PaymentOrphanEvent{}, &model.AuditIntent{}, &model.Option{}))

	// NEW-P1-02: MD5 requires https:// on validation, order, probe, query; RSA allows http://.
	_, err := ValidateEpayGatewayURLForSignType("http://pay.example.com", model.AdtyEpaySignTypeMD5)
	require.Error(t, err)
	got, err := ValidateEpayGatewayURLForSignType("https://pay.example.com", model.AdtyEpaySignTypeMD5)
	require.NoError(t, err)
	assert.Equal(t, "https://pay.example.com", got)
	gotRSA, err := ValidateEpayGatewayURLForSignType("http://pay.example.com", model.AdtyEpaySignTypeRSA)
	require.NoError(t, err)
	assert.Equal(t, "http://pay.example.com", gotRSA)

	plainMD5 := &model.AdtyEpayChannel{
		Id: 901, GatewayURL: "http://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
	}
	method := &model.AdtyEpayChannelMethod{Method: "alipay", TypeCode: "alipay", Enabled: true}
	_, err = CreateAdtyEpayOrder(context.Background(), plainMD5, method, AdtyEpayCreateRequest{
		TradeNo: "MD5_HTTP_ORD", Name: "Test", MoneyCNY: decimal.NewFromInt(10),
	})
	require.ErrorIs(t, err, ErrAdtyEpayQueryRequiresHTTPS)
	require.ErrorIs(t, ProbeAdtyEpayChannel(context.Background(), plainMD5), ErrAdtyEpayQueryRequiresHTTPS)
	_, err = QueryAdtyEpayOrder(context.Background(), plainMD5, "MD5_HTTP_ORD")
	require.ErrorIs(t, err, ErrAdtyEpayQueryRequiresHTTPS)

	// GAP-P0-05: Revoked channel & merchant-changed channel must block Cancel AND record channel_deleted_unknown orphan.
	revokedCh := &model.AdtyEpayChannel{
		Name: "Revoked", GatewayURL: "https://pay.example.com", MerchantId: "2001",
		SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusRevoked,
	}
	require.NoError(t, db.Create(revokedCh).Error)
	revokedOrder := &model.PaymentOrder{
		TradeNo: "EPY_REVOKED_CANCEL", Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		ChannelId: revokedCh.Id, ProviderMerchantId: "2001", CheckoutGateway: "https://pay.example.com",
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(revokedOrder).Error)
	require.ErrorIs(t, (adtyEpayProvider{}).Cancel(revokedOrder), model.ErrAdtyEpayChannelRevoked)
	var revOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "epay-channel-unavailable:EPY_REVOKED_CANCEL").First(&revOrphan).Error)
	assert.Equal(t, "channel_deleted_unknown", revOrphan.EventType)

	changedCh := &model.AdtyEpayChannel{
		Name: "Changed", GatewayURL: "https://pay-new.example.com", MerchantId: "3002", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusEnabled,
	}
	require.NoError(t, db.Create(changedCh).Error)
	changedOrder := &model.PaymentOrder{
		TradeNo: "EPY_MERCH_CHG_CANCEL", Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		ChannelId: changedCh.Id, ProviderMerchantId: "3001", CheckoutGateway: "https://pay-old.example.com",
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(changedOrder).Error)
	require.ErrorIs(t, (adtyEpayProvider{}).Cancel(changedOrder), model.ErrPaymentMethodMismatch)
	var chgOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "epay-channel-unavailable:EPY_MERCH_CHG_CANCEL").First(&chgOrphan).Error)
	assert.Equal(t, "channel_deleted_unknown", chgOrphan.EventType)

	// Deleting a channel with an in-flight pending order queues channel_deleted_unknown orphan inside the same tx.
	delCh := &model.AdtyEpayChannel{
		Name: "ToDelete", GatewayURL: "https://del.example.com", MerchantId: "4001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusEnabled,
	}
	require.NoError(t, db.Create(delCh).Error)
	delOrder := &model.PaymentOrder{
		TradeNo: "EPY_INFLIGHT_DEL", Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		ChannelId: delCh.Id, ProviderMerchantId: "4001", CheckoutGateway: "https://del.example.com",
		GatewayTradeId: "GW_DEL_4001", Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(delOrder).Error)
	_, err = model.DeleteAdtyEpayChannelWithActor(delCh.Id, 1)
	require.NoError(t, err)
	var delOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "epay-channel-unavailable:EPY_INFLIGHT_DEL").First(&delOrphan).Error)
	assert.Equal(t, "channel_deleted_unknown", delOrphan.EventType)
	assert.Equal(t, "GW_DEL_4001", delOrphan.SessionID)

	// GAP-P0-05: Query status=2 (refunded) preserves result.GatewayTradeNo in orphan event SessionID & Payload.
	refCh := &model.AdtyEpayChannel{
		Name: "RefCh", GatewayURL: "https://ref.example.com", MerchantId: "5001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(refCh).Error)
	refOrder := &model.PaymentOrder{
		TradeNo: "EPY_STATUS2_GWNO", Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		ChannelId: refCh.Id, ProviderMerchantId: "5001", CheckoutGateway: "https://ref.example.com",
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(refOrder).Error)
	origQuery := adtyEpayQuery
	t.Cleanup(func() { adtyEpayQuery = origQuery })
	adtyEpayQuery = func(ctx context.Context, ch *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
		return &AdtyEpayQueryResult{
			Paid:           false,
			Refunded:       true,
			RawStatus:      "2",
			TypeCode:       "alipay",
			GatewayTradeNo: "GW_REFUND_TRADE_98765",
			OutTradeNo:     outTradeNo,
			MerchantId:     ch.MerchantId,
		}, nil
	}
	err = RecoverAdtyHostedPayment(context.Background(), refOrder)
	require.ErrorIs(t, err, ErrAdtyEpayOrderRefunded)
	var refOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "reversal:epay-query:EPY_STATUS2_GWNO").First(&refOrphan).Error)
	assert.Equal(t, "payment_reversal", refOrphan.EventType)
	assert.Equal(t, "GW_REFUND_TRADE_98765", refOrphan.SessionID)
	assert.Contains(t, refOrphan.Payload, "GW_REFUND_TRADE_98765")
}

func TestWave1B2BEpusdtPendingStatusAndTradeTypeAndNonRootSiteOrderGuard(t *testing.T) {
	db := setupGiftFulfillmentFixTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.PaymentOrphanEvent{}))

	// NEW-P1-03: BEpusdt status=1 (waiting) returns ErrAdtyPaymentPending and records outcome="pending" (NOT "unpaid").
	var statusCode int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status_code":200,"data":{"trade_id":"BEP_W1","order_id":"ORD_BEP_W1","trade_type":"usdt.trc20","token":"TValidAddr123","fiat":"USD","amount":"10","actual_amount":"10.001","status":` + string(rune('0'+statusCode)) + `}}`))
	}))
	defer srv.Close()
	origBepClient := bepusdtHTTPClient
	bepusdtHTTPClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() { bepusdtHTTPClient = origBepClient })
	setTestBEpusdtConfig(t, false, srv.URL, "secret", []string{AdtyMethodUSDTTRC20})

	now := time.Now().Unix()
	ext := &model.PaymentOrder{
		UserId:          101,
		SiteId:          0,
		TradeNo:         "ORD_BEP_W1",
		Provider:        model.PaymentProviderAdtyBEpusdt,
		Method:          "usdt.trc20",
		Status:          common.TopUpStatusPending,
		FaceUSD:         decimal.NewFromInt(10),
		PayAmount:       decimal.RequireFromString("10.001"),
		PayCurrency:     "USDT",
		CreditQuota:     5_000_000,
		TopupGroupRatio: decimal.NewFromInt(1),
		GatewayTradeId:  "BEP_W1",
		PayAddress:      "TValidAddr123",
		CheckoutGateway: srv.URL,
		ExpireAt:        now + 600,
		CreatedAt:       now - 10,
	}
	require.NoError(t, db.Create(ext).Error)

	ctx := withAdtyVerifiedPaymentClient(context.Background(), srv.Client())
	statusCode = 1 // waiting for payment
	_, err := (adtyBEpusdtProvider{}).Query(ctx, ext)
	require.ErrorIs(t, err, ErrAdtyPaymentPending)
	require.NoError(t, RecoverAdtyHostedPayment(ctx, ext))
	var reloaded model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", ext.TradeNo).First(&reloaded).Error)
	latest := model.LatestAdtyOrderPaymentEvent(&reloaded, model.AdtyPaymentSourceQuery)
	require.NotNil(t, latest)
	assert.Equal(t, "pending", latest.Outcome, "status=1 must NOT be recorded as unpaid")

	statusCode = 3 // expired terminal unpaid
	facts, err := (adtyBEpusdtProvider{}).Query(ctx, ext)
	require.NoError(t, err)
	assert.Nil(t, facts)

	// GAP-P1-11 #1: checkAdtyPaymentFacts rejects mismatched BEpusdt trade_type (facts.Method).
	user := &model.User{Id: 101, Username: "bep_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	_, err = model.CompleteAdtyTopUp(ext.TradeNo, model.AdtyPaymentFacts{
		Provider:       model.PaymentProviderAdtyBEpusdt,
		Method:         "usdt.erc20", // wrong chain!
		PaidAmount:     decimal.RequireFromString("10.001"),
		FiatAmount:     decimal.NewFromInt(10),
		PaidCurrency:   "USDT",
		PayAddress:     "TValidAddr123",
		GatewayTradeId: "BEP_W1",
		TxHash:         "0xhash1",
		Source:         model.AdtyPaymentSourceCallback,
	}, "127.0.0.1")
	require.ErrorIs(t, err, model.ErrPaymentMethodMismatch)

	// GAP-P0-08: Non-root admin is unconditionally blocked from completing site_id != 0 orders.
	subUser := &model.User{Id: 102, Username: "sub_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 5}
	require.NoError(t, db.Create(subUser).Error)
	subSite := &model.AdtySite{Id: 5, OwnerUserId: 999, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(subSite).Error)
	subOrder := &model.PaymentOrder{
		UserId:          102,
		SiteId:          5,
		TradeNo:         "ORD_SUB_SITE_5",
		Provider:        model.PaymentProviderAdtyBEpusdt,
		Method:          "usdt.trc20",
		Status:          common.TopUpStatusPending,
		FaceUSD:         decimal.NewFromInt(10),
		PayAmount:       decimal.NewFromInt(10),
		PayCurrency:     "USDT",
		CreditQuota:     5_000_000,
		TopupGroupRatio: decimal.NewFromInt(1),
		ExpireAt:        now + 600,
		CreatedAt:       now - 10,
	}
	require.NoError(t, db.Create(subOrder).Error)
	_, err = model.CompleteAdtyTopUp(subOrder.TradeNo, model.AdtyPaymentFacts{
		Provider:   model.PaymentProviderAdtyBEpusdt,
		Method:     "usdt.trc20",
		TxHash:     "manual-proof",
		Source:     model.AdtyPaymentSourceManual,
		OperatorId: 2,
		ActorRole:  common.RoleAdminUser,
	}, "127.0.0.1")
	require.ErrorIs(t, err, model.ErrUserQuotaPermission)
}
