package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_07_CNYTopUpLogNeverLeaksPaidAmountOrFXRate(t *testing.T) {
	epayOrder := &PaymentOrder{
		Provider:     PaymentProviderAdtyEpay,
		FaceUSD:      decimal.NewFromInt(10),
		BonusUSD:     decimal.NewFromInt(1),
		CreditQuota:  5500000,
		PayAmount:    decimal.RequireFromString("72.50"),
		PayCurrency:  "CNY",
		PaidAmount:   decimal.RequireFromString("72.50"),
		PaidCurrency: "CNY",
	}
	msg := adtyTopUpCreditedMessage(epayOrder, 5500000)
	require.NotNil(t, msg)
	assert.Equal(t, adtyTopUpCreditedKeyNoPaid, msg.Key)
	assert.NotContains(t, msg.Params, "paid")
	assert.NotContains(t, msg.Params, "currency")

	// Historical CNY log must also be scrubbed by AdtyProjectUserLog.
	other := NewLogOther()
	legacyMsg := common.NewMessage(adtyTopUpCreditedKeyWithPaid, map[string]any{
		"face":     "$10.00",
		"bonus":    "$1.00",
		"quota":    "$11.00",
		"paid":     "72.50",
		"currency": "CNY",
	})
	logEntry := &Log{
		Type:    LogTypeTopup,
		Content: other.setContent([]*common.Message{legacyMsg}),
		Other:   other.JSONString(),
	}
	AdtyProjectUserLog(logEntry)
	assert.NotContains(t, logEntry.Content, "72.50")
	assert.NotContains(t, logEntry.Content, "CNY")
	assert.NotContains(t, logEntry.Other, "72.50")
	assert.NotContains(t, logEntry.Other, "CNY")
	assert.Contains(t, logEntry.Other, adtyTopUpCreditedKeyNoPaid)

	// Non-CNY (USDT) top-up log keeps its paid amount intact.
	usdtOrder := &PaymentOrder{
		Provider:     PaymentProviderAdtyBEpusdt,
		FaceUSD:      decimal.NewFromInt(10),
		BonusUSD:     decimal.Zero,
		CreditQuota:  5000000,
		PayAmount:    decimal.NewFromInt(10),
		PayCurrency:  "USDT",
		PaidAmount:   decimal.NewFromInt(10),
		PaidCurrency: "USDT",
	}
	usdtMsg := adtyTopUpCreditedMessage(usdtOrder, 5000000)
	assert.Equal(t, adtyTopUpCreditedKeyWithPaid, usdtMsg.Key)
	assert.Equal(t, "USDT", usdtMsg.Params["currency"])
}

func TestModeF_P2_05_ForfeitOffsetsZeroesMainAndSiteInviteInCanonicalOrder(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&ReferralAffiliate{}, &AdtyCommissionOffset{}, &ReferralCommission{}))

	user := User{Id: 95001, Username: "p205_del", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&ReferralAffiliate{Id: 9501, SiteId: 0, UserId: user.Id, InviteCode: "P205AFF", Status: ReferralAffiliateStatusApproved}).Error)
	require.NoError(t, db.Create(&AdtyCommissionOffset{Scope: AdtyCommissionOffsetScopeMainReferral, OwnerKey: "mref:9501:95002", PendingNegativeUSD: decimal.NewFromInt(12)}).Error)
	require.NoError(t, db.Create(&AdtyCommissionOffset{Scope: AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:10:95001:95003", PendingNegativeUSD: decimal.NewFromInt(8)}).Error)
	require.NoError(t, db.Create(&AdtyCommissionOffset{Scope: AdtyCommissionOffsetScopeSiteInvite, OwnerKey: "sinv:10:99999:95003", PendingNegativeUSD: decimal.NewFromInt(5)}).Error)

	require.NoError(t, forfeitUserAssetsOnDeleteTx(db, user.Id, true))

	var mOff, sOff, otherOff AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", AdtyCommissionOffsetScopeMainReferral, "mref:9501:95002").First(&mOff).Error)
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", AdtyCommissionOffsetScopeSiteInvite, "sinv:10:95001:95003").First(&sOff).Error)
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", AdtyCommissionOffsetScopeSiteInvite, "sinv:10:99999:95003").First(&otherOff).Error)
	assert.True(t, mOff.PendingNegativeUSD.IsZero())
	assert.True(t, sOff.PendingNegativeUSD.IsZero())
	assert.True(t, otherOff.PendingNegativeUSD.Equal(decimal.NewFromInt(5)), "unrelated user's offset must remain untouched")
}
