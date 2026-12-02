package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound8P1_02_ForfeitUserAssetsZeroesQuotaPendingAndRecordsLiveQuota(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &User{}, &AdtyBalanceLedger{})

	// Case 1: Positive quota + positive quota_pending -> both zeroed and ledger records total live quota (-1500).
	u1 := &User{
		Id: 8801, Username: "r8_del_1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Quota: 1000, QuotaPending: 500,
	}
	require.NoError(t, db.Create(u1).Error)
	require.NoError(t, forfeitUserAssetsOnDeleteTx(db, u1.Id, true))

	var after1 User
	require.NoError(t, db.First(&after1, u1.Id).Error)
	assert.Zero(t, after1.Quota)
	assert.Zero(t, after1.QuotaPending)

	var led1 AdtyBalanceLedger
	require.NoError(t, db.Where("user_id = ?", u1.Id).First(&led1).Error)
	assert.Equal(t, int64(-1500), led1.DeltaQuota)
	assert.Equal(t, int64(1500), led1.BalanceBefore)
	assert.Equal(t, int64(0), led1.BalanceAfter)

	// Case 2: Equal and opposite quota (+500) and quota_pending (-500) -> net liveQuota is 0,
	// both columns MUST still be zeroed without writing a misleading non-zero forfeit ledger row.
	u2 := &User{
		Id: 8802, Username: "r8_del_2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Quota: 500, QuotaPending: -500,
	}
	require.NoError(t, db.Create(u2).Error)
	require.NoError(t, forfeitUserAssetsOnDeleteTx(db, u2.Id, false))

	var after2 User
	require.NoError(t, db.First(&after2, u2.Id).Error)
	assert.Zero(t, after2.Quota)
	assert.Zero(t, after2.QuotaPending)

	var led2Count int64
	require.NoError(t, db.Model(&AdtyBalanceLedger{}).Where("user_id = ?", u2.Id).Count(&led2Count).Error)
	assert.Zero(t, led2Count)
}

func TestRound8P1_03_CompleteAdtyTopUpReplayConflictAndTxHashBackfill(t *testing.T) {
	db := setupRound7BatchBModelDB(t,
		&User{},
		&PaymentOrder{},
		&PaymentOrphanEvent{},
		&AdtyBalanceLedger{},
		&AdtyFundBatch{},
		&AdtyEpayChannel{},
		&Option{},
	)
	require.NoError(t, db.Create(&User{Id: 8803, Username: "r8_pay_u", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	ch := &AdtyEpayChannel{
		Id: 8810, Name: "r8-epay", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: AdtyEpaySignTypeMD5, OrderMode: AdtyEpayOrderModeAPI, Status: AdtyEpayStatusEnabled,
	}
	require.NoError(t, db.Create(ch).Error)
	q10 := int64(10 * common.QuotaPerUnit)

	// 1. Epay order credited on first callback; replaying with altered GatewayTradeId or PaidAmount MUST fail with ErrAdtyDuplicatePayment.
	epayOrd := &PaymentOrder{
		TradeNo: "R8_EPY_REPLAY", UserId: 8803, Provider: PaymentProviderAdtyEpay, Method: "alipay", ChannelId: ch.Id,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: q10,
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(epayOrd).Error)
	baseFacts := AdtyPaymentFacts{
		Provider: PaymentProviderAdtyEpay, Method: "alipay",
		PaidAmount: decimal.NewFromInt(70), PaidCurrency: "CNY",
		GatewayTradeId: "GW_EPY_1", TxHash: "GW_EPY_1", Source: AdtyPaymentSourceCallback,
	}
	alreadyDone, credited, _, err := CompleteAdtyTopUpTx(db, epayOrd.TradeNo, baseFacts)
	require.NoError(t, err)
	assert.False(t, alreadyDone)
	assert.Equal(t, int(q10), credited)

	// Identical replay is idempotent.
	alreadyDone, credited, _, err = CompleteAdtyTopUpTx(db, epayOrd.TradeNo, baseFacts)
	require.NoError(t, err)
	assert.True(t, alreadyDone)
	assert.Zero(t, credited)

	// Altered GatewayTradeId (with empty TxHash) -> ErrAdtyDuplicatePayment + orphan uses GatewayTradeId as SessionID.
	altGw := baseFacts
	altGw.GatewayTradeId = "GW_EPY_2"
	altGw.TxHash = ""
	_, err = CompleteAdtyTopUp(epayOrd.TradeNo, altGw, "")
	require.ErrorIs(t, err, ErrAdtyDuplicatePayment)

	var dupOrphan PaymentOrphanEvent
	require.NoError(t, db.Where("reference_id = ? AND event_type = ?", epayOrd.TradeNo, "duplicate_payment").First(&dupOrphan).Error)
	assert.Equal(t, "GW_EPY_2", dupOrphan.SessionID)

	// Altered PaidAmount -> ErrAdtyDuplicatePayment.
	altAmt := baseFacts
	altAmt.PaidAmount = decimal.NewFromInt(75)
	_, _, _, err = CompleteAdtyTopUpTx(db, epayOrd.TradeNo, altAmt)
	require.ErrorIs(t, err, ErrAdtyDuplicatePayment)

	// 2. BEpusdt order credited via query (empty TxHash), then verified callback backfills PaidTxHash,
	// and a subsequent conflicting TxHash is rejected with ErrAdtyDuplicatePayment.
	usdtOrd := &PaymentOrder{
		TradeNo: "R8_USDT_BACKFILL", UserId: 8803, Provider: PaymentProviderAdtyBEpusdt, Method: "usdt_trc20",
		FaceUSD: decimal.NewFromInt(10), CreditQuota: q10,
		PayAmount: decimal.NewFromInt(10), PayCurrency: "USDT",
		PayAddress: "TTestAddr1", GatewayTradeId: "BEP_1",
		Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(usdtOrd).Error)
	queryFacts := AdtyPaymentFacts{
		Provider: PaymentProviderAdtyBEpusdt, Method: "usdt_trc20",
		FiatAmount: decimal.NewFromInt(10), PaidAmount: decimal.NewFromInt(10), PaidCurrency: "USDT",
		PayAddress: "TTestAddr1", GatewayTradeId: "BEP_1", TxHash: "",
		Source: AdtyPaymentSourceQuery,
	}
	alreadyDone, _, _, err = CompleteAdtyTopUpTx(db, usdtOrd.TradeNo, queryFacts)
	require.NoError(t, err)
	assert.False(t, alreadyDone)

	cbBackfill := queryFacts
	cbBackfill.Source = AdtyPaymentSourceCallback
	cbBackfill.TxHash = "0xfirsthash"
	alreadyDone, _, updated, err := CompleteAdtyTopUpTx(db, usdtOrd.TradeNo, cbBackfill)
	require.NoError(t, err)
	assert.True(t, alreadyDone)
	assert.Equal(t, "0xfirsthash", updated.PaidTxHash)

	cbConflict := cbBackfill
	cbConflict.TxHash = "0xsecondhash"
	_, _, _, err = CompleteAdtyTopUpTx(db, usdtOrd.TradeNo, cbConflict)
	require.ErrorIs(t, err, ErrAdtyDuplicatePayment)
}
