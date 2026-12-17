package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_B01_ExternalReversalBlockedByReviewingAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtyManualRefund{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyBalanceLedger{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	root := model.User{Id: 9501, Username: "b01_root", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	customer := model.User{Id: 9502, Username: "b01_cust", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&customer).Error)

	order := model.PaymentOrder{
		TradeNo:      "B01_TRADE_1",
		UserId:       customer.Id,
		SiteId:       0,
		Status:       common.TopUpStatusSuccess,
		FaceUSD:      decimal.NewFromInt(1),
		PayAmount:    decimal.NewFromInt(1),
		PayCurrency:  "USD",
		PaidAmount:   decimal.NewFromInt(1),
		PaidCurrency: "USD",
		CreditQuota:  500000,
		Provider:     model.PaymentProviderAdtyBEpusdt,
	}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:      AdtyAnomalyBalanceLedgerGap,
		Ref:       "B01_TRADE_1",
		OrderRef:  "B01_TRADE_1",
		SiteId:    0,
		AccountId: customer.Id,
		Status:    "reviewing",
	}).Error)

	_, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo:                  order.TradeNo,
		ExternalEventID:          "ext-rev-b01",
		CumulativeExternalAmount: "1",
		ExternalCurrency:         "USD",
		Proof:                    "proof-b01",
		Reason:                   "chargeback",
		IdempotencyKey:           "b01-idem-1",
		Actor: model.AdtyRefundActor{
			OperatorID: root.Id,
			Role:       common.RoleRootUser,
		},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_B02_GiftGuaranteeCheckRequiresLedgerNotSnapshot(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.PaymentOrder{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
	)

	// Active/credited subsite bonus order with reserve snapshot columns populated
	// but ZERO site wallet ledger rows MUST report gift_guarantee_short.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo:            "B02_GIFT_NO_LEDGER",
		UserId:             9510,
		SiteId:             951,
		Status:             common.TopUpStatusSuccess,
		BonusUSD:           decimal.NewFromInt(5),
		GiftReserveEarning: decimal.NewFromInt(5),
	}).Error)
	siteID := 951
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   9510,
		UserId:    9510,
		SiteId:    &siteID,
		Source:    "B02_GIFT_NO_LEDGER",
		Kind:      model.AdtyFundBatchKindBonus,
		Original:  2500000,
		Remaining: 2500000,
	}).Error)

	items, err := detectInsufficientGiftGuarantees(db, siteID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, AdtyAnomalyGiftGuaranteeShort, items[0].Kind)
	assert.Equal(t, "B02_GIFT_NO_LEDGER", items[0].OrderRef)
	assert.Equal(t, "5", items[0].Difference)
}

func TestModeF_B03_MidjourneyProvesQuotaCeilingForCutoverSiteInviteFunding(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Token{},
		&model.BillingOperation{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyCommissionOffset{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.AdtyAnomalyDisposition{},
	)
	oldHook := model.AdtyReserveSiteInviteFundingTx
	model.AdtyReserveSiteInviteFundingTx = reserveAdtySiteInviteFundingTx
	t.Cleanup(func() { model.AdtyReserveSiteInviteFundingTx = oldHook })

	nowUS := time.Now().UnixMicro()
	owner := model.User{Id: 9520, Username: "b03_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9521, Username: "b03_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 952}
	customer := model.User{Id: 9522, Username: "b03_cust", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 952, Quota: 5000000}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&customer).Error)

	site := model.AdtySite{
		Id:                       952,
		Subdomain:                "b03-site",
		OwnerUserId:              owner.Id,
		Status:                   model.AdtySiteStatusActive,
		InviteFundingStartedAtUS: nowUS - 1000,
		ReferralRateConfig: model.AdtyJSONObject[model.AdtySiteReferralRateStored]{
			Data: &model.AdtySiteReferralRateStored{
				Enabled: true,
				Rate:    decimal.RequireFromString("0.1"),
			},
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		OwnerId: int64(site.Id),
		Kind:    model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId:        site.Id,
		InviterUserId: inviter.Id,
		InviteeUserId: customer.Id,
	}).Error)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", nil)
	task := &model.Midjourney{
		UserId:              customer.Id,
		BillingOperationKey: "mj:b03-test-op",
		BillingSiteId:       site.Id,
		BillingSiteMarkup:   1.0,
	}
	err := reserveMidjourneyTaskBilling(&relaycommon.RelayInfo{TokenUnlimited: true}, task, 500000, c)
	require.NoError(t, err)

	var op model.BillingOperation
	require.NoError(t, db.Where("operation_key = ?", task.BillingOperationKey).First(&op).Error)
	require.NotNil(t, op.SiteInviteFunding.Data)
	assert.Empty(t, op.SiteInviteFunding.Data.Reason, "Midjourney fixed quota must prove ceiling and reserve site invite funding")
	assert.Equal(t, int64(500000), op.SiteInviteFunding.Data.QuotaCeiling)
	assert.True(t, op.SiteInviteFunding.Data.EarningsUSD.IsPositive())
}
