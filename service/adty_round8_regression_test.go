package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound8P1_01_SiteOwnerWithdrawalCollateralCheckVsMarginRefund(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyCommissionOffset{},
		&model.AdtyWithdrawal{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.ReferralCommission{},
		&model.AdtyGiftFulfillment{},
	)
	site := &model.AdtySite{Id: 8901, Subdomain: "r8wd", OwnerUserId: 89010, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(site).Error)
	// Earnings balance $100, frozen $40 -> $60 free collateral.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Currency: "USD",
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(40),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Currency: "USD",
		Balance: decimal.NewFromInt(100), RequiredBalance: decimal.NewFromInt(100),
	}).Error)
	// $50 cross-bucket negative offset <= $60 free earnings.
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope: model.AdtyCommissionOffsetScopeSitePartner, OwnerKey: "partner:8901:8902",
		PendingNegativeUSD: decimal.NewFromInt(50),
	}).Error)

	// Regular earnings withdrawal payout succeeds because freeEarn ($60) >= negTotal ($50).
	require.NoError(t, verifyAdtySiteOwnerWithdrawalPayoutTx(db, site))

	// Margin refund MUST still reject any positive PendingNegativeUSD even when freeEarn covers it.
	err := verifyAdtySiteMarginRefundPayoutTx(db, site)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")

	// Increase PendingNegativeUSD to $65 (> $60 freeEarn) -> earnings withdrawal payout MUST reject!
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("owner_key = ?", "partner:8901:8902").Update("pending_negative_usd", decimal.NewFromInt(65)).Error)
	err = verifyAdtySiteOwnerWithdrawalPayoutTx(db, site)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Outstanding negative balance")
}

func TestRound8P1_04_EpayFrozenAndPreauthHoldCancelExpiryUnpaidStreakAndTeamCheckout(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	now := time.Now().Unix()

	ch := &model.AdtyEpayChannel{
		Name: "HoldStatusCh", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI,
		Status:  model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(ch).Error)

	origQuery := adtyEpayQuery
	t.Cleanup(func() { adtyEpayQuery = origQuery })

	cases := []struct {
		name      string
		tradeNo   string
		rawStatus string
		wantErr   error
	}{
		{name: "status=3 frozen", tradeNo: "EPY_R8_FROZEN", rawStatus: "3", wantErr: ErrAdtyEpayOrderFrozen},
		{name: "status=4 preauth", tradeNo: "EPY_R8_PREAUTH", rawStatus: "4", wantErr: ErrAdtyEpayOrderPreauth},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ord := &model.PaymentOrder{
				TradeNo: tc.tradeNo, UserId: 1, Provider: model.PaymentProviderAdtyEpay,
				Method: "alipay", ChannelId: ch.Id, ProviderMerchantId: ch.MerchantId, CheckoutGateway: ch.GatewayURL,
				Status: common.TopUpStatusPending, FaceUSD: decimal.NewFromInt(10),
				CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
				PayAmount:   decimal.NewFromInt(70), PayCurrency: "CNY",
				CreatedAt: now - 3600, ExpireAt: now - 600,
			}
			require.NoError(t, db.Create(ord).Error)

			adtyEpayQuery = func(ctx context.Context, c *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
				return &AdtyEpayQueryResult{
					Paid:           false,
					RawStatus:      tc.rawStatus,
					TypeCode:       "alipay",
					GatewayTradeNo: "GW_" + tc.rawStatus,
					OutTradeNo:     outTradeNo,
					MerchantId:     c.MerchantId,
					MoneyCNY:       decimal.NewFromInt(70),
				}, nil
			}

			// 1. Direct provider Query rejects with frozen/preauth error (never nil, nil).
			facts, err := (adtyEpayProvider{}).Query(context.Background(), ord)
			require.ErrorIs(t, err, tc.wantErr)
			assert.Nil(t, facts)

			// 2. Cancel is blocked and records epay-status:<tradeNo> orphan.
			err = (adtyEpayProvider{}).Cancel(ord)
			require.ErrorIs(t, err, tc.wantErr)

			var orphan model.PaymentOrphanEvent
			require.NoError(t, db.Where("event_id = ?", "epay-status:"+tc.tradeNo).First(&orphan).Error)
			assert.Equal(t, "payment_query", orphan.EventType)
			assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)
			assert.Equal(t, "GW_"+tc.rawStatus, orphan.SessionID)

			// 3. Hosted recovery records rejected (NOT unpaid) and returns tc.wantErr.
			err = RecoverAdtyHostedPayment(context.Background(), ord)
			require.ErrorIs(t, err, tc.wantErr)
			var refreshed model.PaymentOrder
			require.NoError(t, db.Where("trade_no = ?", tc.tradeNo).First(&refreshed).Error)
			latest := model.LatestAdtyOrderPaymentEvent(&refreshed, model.AdtyPaymentSourceQuery)
			require.NotNil(t, latest)
			assert.Equal(t, "rejected", latest.Outcome)

			// 4. Pre-expire confirmation holds expiry while epay-status:<tradeNo> is pending_review.
			canExpire, err := confirmTopUpUnpaidBeforeExpireTx(db, ord, now)
			require.NoError(t, err)
			assert.False(t, canExpire, "status=%s hold orphan must block auto-expiry", tc.rawStatus)

			// 5. countAdtyEpayUnpaid must not increment channel unpaid_streak.
			expired := *ord
			expired.Status = common.TopUpStatusExpired
			_, err = recordAdtyEpayUnpaidTx(db, &expired, ch)
			require.NoError(t, err)
			var afterCh model.AdtyEpayChannel
			require.NoError(t, db.First(&afterCh, ch.Id).Error)
			assert.Zero(t, afterCh.UnpaidStreak)

			// 6. recoverTeamCheckout must reject and never regenerate submit links.
			_, err = recoverTeamCheckout(context.Background(), ord, ch, "127.0.0.1", "pc", true)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}
}
