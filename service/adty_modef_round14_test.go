package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R14_03_PartnerVoidedCrossHourNettedRowRetainsReversibleAllowance(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.BillingOperation{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
		&model.AdtySiteEarningDaily{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	setTestPartnerFreezeDays(t, 0)

	root := model.User{Id: 14301, Username: "r14_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerP := model.User{Id: 14302, Username: "r14_owner_p", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 14303, Username: "r14_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 14304, Username: "r14_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 14312}
	for _, u := range []model.User{root, ownerP, ownerC, cust} {
		require.NoError(t, db.Create(&u).Error)
	}

	base := time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC)
	rate5 := decimal.NewFromInt(5)
	parent := model.AdtySite{Id: 14311, Subdomain: "r14-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{
		Id: 14312, Subdomain: "r14-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerRate: &rate5,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	const quotaPerDollar = int(common.FixedQuotaPerUnit)
	slot0 := base.Format("2006-01-02T15")
	slot1 := base.Add(time.Hour).Format("2006-01-02T15")
	slot2 := base.Add(2 * time.Hour).Format("2006-01-02T15")

	// H0 (freeze=0): S0 ($80 supply -> +$4 partner commission immediately credited to A's earnings wallet).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r14-s0", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 80 * quotaPerDollar, Markup: 1, CostFactor: 1, Day: base.Format(time.DateOnly),
		HourSlot: slot0, Projected: true, CreatedAt: base.Add(time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot0, []string{"r14-s0"}, base.Add(time.Hour).Unix())
		return err
	}))

	// Switch to 7d freeze for H1: S1 ($200 supply -> +$10 gross) + R0 (-$80 refund of S0 -> -$4).
	// Net H1 = +$6 pending, while C1 carries RefundableCommissionUSD=$10 ($4 transferred from C0).
	setTestPartnerFreezeDays(t, 7)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r14-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: 200 * quotaPerDollar, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r14-r0", RootOperationKey: "r14-s0", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: -80 * quotaPerDollar, Markup: 1, CostFactor: 1, Day: base.Add(time.Hour).Format(time.DateOnly),
		HourSlot: slot1, Projected: true, CreatedAt: base.Add(time.Hour + 2*time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot1, []string{"r14-s1", "r14-r0"}, base.Add(2*time.Hour).Unix())
		return err
	}))

	// Root voids pending C1 -> cancels unreleased $6, leaving RefundableCommissionUSD=$4.
	c1, err := adtyPartnerHourCommissionTx(db, parent.Id, child.Id, slot1)
	require.NoError(t, err)
	require.Equal(t, "6", c1.CommissionAmount.String())
	require.Equal(t, "10", c1.RefundableCommissionUSD.String())
	_, err = VoidAdtySitePartnerCommissionWithAudit(int64(c1.Id), root.Id, "void unreleased net")
	require.NoError(t, err)
	require.NoError(t, db.First(&c1, c1.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusVoid, c1.Status)
	assert.Equal(t, "4", c1.RefundableCommissionUSD.String())

	// H2: R1 refunds S1 in full (-$200 supply). MUST claw back the $4 cash A retained from H0!
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "r14-r1", RootOperationKey: "r14-s1", SiteId: child.Id, SiteOwnerUserId: child.OwnerUserId, UserId: cust.Id,
		Quota: -200 * quotaPerDollar, Markup: 1, CostFactor: 1, Day: base.Add(2 * time.Hour).Format(time.DateOnly),
		HourSlot: slot2, Projected: true, CreatedAt: base.Add(2*time.Hour + time.Minute).Unix(),
	}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := settleAdtyPartnerEventsTx(tx, &parent, &child, slot2, []string{"r14-r1"}, base.Add(3*time.Hour).Unix())
		return err
	}))

	var parentWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&parentWallet).Error)
	assert.True(t, parentWallet.Balance.IsZero(), "referrer A must NOT retain $4 cash after both S0 and S1 are 100%% reversed; got %s", parentWallet.Balance)
	require.NoError(t, db.First(&c1, c1.Id).Error)
	assert.True(t, c1.RefundableCommissionUSD.IsZero())
}

func TestModeF_R14_04_05_TeamTopupConfirmingGuardAndChannelNameRedaction(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtyTeam{},
		&model.PaymentOrder{},
	)

	now := time.Now().Unix()
	leader := model.User{Id: 14401, Username: "r14_leader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	team := model.AdtyTeam{Id: 14410, Name: "r14-team", LeaderUserId: leader.Id, Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&leader).Error)
	require.NoError(t, db.Create(&team).Error)

	// 1. Confirming BEpusdt team order MUST reject ResumeAdtyTeamTopupPayment with ErrAdtyPaymentDetected
	//    and MUST NOT be considered reusable by AdtyPendingOrderMatchesReuse.
	confirmingOrder := model.PaymentOrder{
		TradeNo:        "TEAM-R14-CONFIRMING",
		Business:       model.AdtyBusinessTeamTopup,
		UserId:         leader.Id,
		TeamId:         team.Id,
		Provider:       model.PaymentProviderAdtyBEpusdt,
		Method:         "usdt.trc20",
		Status:         common.TopUpStatusPending,
		CheckoutStage:  "ready",
		GatewayTradeId: "bep-gw-144",
		PayAddress:     "TConfirmingSecretAddr12345",
		PayURL:         "https://pay.example.com/confirming",
		FaceUSD:        decimal.NewFromInt(10),
		CreditQuota:    int64(10 * common.FixedQuotaPerUnit),
		PayAmount:      decimal.NewFromInt(10),
		PayCurrency:    "USDT",
		CreatedAt:      now,
		ExpireAt:       now + 600,
		PaymentEvents: model.AdtyJSONSlice[model.AdtyOrderPaymentEvent]{
			{Source: "callback", Outcome: "confirming", CreatedAt: now},
		},
	}
	require.NoError(t, db.Create(&confirmingOrder).Error)

	resumed, err := ResumeAdtyTeamTopupPayment(leader.Id, team.Id, confirmingOrder.TradeNo, "127.0.0.1")
	assert.ErrorIs(t, err, ErrAdtyPaymentDetected, "confirming BEpusdt team order must return ErrAdtyPaymentDetected instead of re-exposing pay_address")
	assert.Nil(t, resumed)

	quote := &AdtyQuote{
		FaceUSD:     decimal.NewFromInt(10),
		BonusUSD:    decimal.Zero,
		CreditQuota: confirmingOrder.CreditQuota,
		PayAmount:   decimal.NewFromInt(10),
		PayCurrency: "USDT",
	}
	assert.False(t, AdtyPendingOrderMatchesReuse(&confirmingOrder, AdtyPendingReuseSpec{
		UserID: leader.Id, TeamID: team.Id, Business: model.AdtyBusinessTeamTopup,
		Provider: model.PaymentProviderAdtyBEpusdt, Method: "usdt.trc20", Quote: quote, Now: now,
	}, nil), "confirming order must not be matched for reuse")

	// 2. Ready Epay team order returned by ResumeAdtyTeamTopupPayment MUST redact internal Root channel_name.
	epayOrder := model.PaymentOrder{
		TradeNo:        "TEAM-R14-EPAY-READY",
		Business:       model.AdtyBusinessTeamTopup,
		UserId:         leader.Id,
		TeamId:         team.Id,
		Provider:       model.PaymentProviderAdtyEpay,
		Method:         "alipay",
		ChannelId:      77,
		ChannelName:    "root-internal-epay-secret-name",
		Status:         common.TopUpStatusPending,
		CheckoutStage:  "ready",
		PayURL:         "https://epay.example.com/pay/123",
		FaceUSD:        decimal.NewFromInt(10),
		CreditQuota:    int64(10 * common.FixedQuotaPerUnit),
		PayAmount:      decimal.NewFromInt(72),
		PayCurrency:    "CNY",
		CreatedAt:      now,
		ExpireAt:       now + 600,
	}
	require.NoError(t, db.Create(&epayOrder).Error)

	// Confirm View().Ext clears ChannelName on team order.
	viewOrder := epayOrder.View().Ext
	assert.Equal(t, "", viewOrder.ChannelName)
}
