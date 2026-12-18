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

func TestModeF_R13_09_ClosedSiteSecondPositiveBatchSameHourSucceeds(t *testing.T) {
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
		&model.AdtyGiftFulfillment{},
	)
	setTestPartnerFreezeDays(t, 0)

	ownerP := model.User{Id: 13901, Username: "r13_p_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	ownerC := model.User{Id: 13902, Username: "r13_c_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&ownerP).Error)
	require.NoError(t, db.Create(&ownerC).Error)

	base := time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)
	rate5 := decimal.NewFromInt(5)
	parent := model.AdtySite{Id: 13911, Subdomain: "r13-closed-p", OwnerUserId: ownerP.Id, Status: model.AdtySiteStatusClosed, ClosedAt: base.Add(3 * time.Hour).Unix()}
	child := model.AdtySite{
		Id: 13912, Subdomain: "r13-active-c", OwnerUserId: ownerC.Id, Status: model.AdtySiteStatusActive,
		ReferrerSiteId: parent.Id, ReferrerBoundAt: base.Add(-time.Hour).Unix(), ReferrerRate: &rate5,
	}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, child.Id))

	// Closed parent has $20 pending negative offset and $10 margin ($5 frozen initially -> $5 free margin).
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": decimal.NewFromInt(10), "frozen_usd": decimal.NewFromInt(5)}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey:           "site:13911",
		PendingNegativeUSD: decimal.NewFromInt(20),
	}).Error)

	slot := base.Format("2006-01-02T15")
	// Batch 1 in slot: $40 supply -> $2 partner commission offsets part of negative, reconciles $5 free margin.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ok, err := settleSitePartnerHourTxWithCutoff(tx, &parent, &child, slot, decimal.NewFromInt(40), "batch-r13-1", base.Add(time.Hour).Unix(), true)
		require.NoError(t, err)
		require.True(t, ok)
		return nil
	}))

	// Now frozen margin releases ($5 more becomes free) and Batch 2 settles in the SAME hourSlot.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletMargin).
		Update("frozen_usd", decimal.Zero).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ok, err := settleSitePartnerHourTxWithCutoff(tx, &parent, &child, slot, decimal.NewFromInt(40), "batch-r13-2", base.Add(2*time.Hour).Unix(), true)
		require.NoError(t, err)
		require.True(t, ok)
		return nil
	}))

	var offset model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, "site:13911").First(&offset).Error)
	// $20 - $2 (batch1 partner) - $5 (batch1 margin) - $2 (batch2 partner) - $5 (batch2 margin) = $6
	assert.Equal(t, "6", offset.PendingNegativeUSD.String(), "second positive batch in same hour must reconcile residual margin without idempotency conflict")
}

func TestModeF_R13_10_ExternalReversalSucceedsForSoftDeletedCustomer(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyManualRefund{},
		&model.AdtyGiftFulfillment{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralCommission{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	root := model.User{Id: 13801, Username: "r13_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 13802, Username: "r13_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&cust).Error)

	order := model.PaymentOrder{
		TradeNo:        "TOPUP-R13-EXT-SOFTDEL",
		UserId:         cust.Id,
		Provider:       model.PaymentProviderAdtyEpay,
		Status:         common.TopUpStatusSuccess,
		FaceUSD:        decimal.NewFromInt(10),
		CreditQuota:    int64(10 * common.FixedQuotaPerUnit),
		PayAmount:      decimal.NewFromInt(10),
		PayCurrency:    "USD",
		PaidAmount:     decimal.NewFromInt(10),
		PaidCurrency:   "USD",
		GatewayTradeId: "gw-r13-softdel",
		CreatedAt:      time.Now().Unix(),
	}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   int64(cust.Id),
		UserId:    cust.Id,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Source:    order.TradeNo,
		Original:  order.CreditQuota,
		Remaining: 0,
		Status:    model.AdtyFundBatchStatusExhausted,
	}).Error)

	// Soft-delete the customer after they spent their balance.
	require.NoError(t, db.Delete(&cust).Error)

	res, err := ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo:                  order.TradeNo,
		ExternalEventID:          "cb-r13-softdel-1",
		CumulativeExternalAmount: "10",
		ExternalCurrency:         "USD",
		Proof:                    "proof-r13-softdel",
		Reason:                   "verified chargeback after soft-delete",
		IdempotencyKey:           "ext-rev-r13-softdel-1",
		Actor:                    model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
	})
	require.NoError(t, err, "external reversal must succeed even after customer soft-delete")
	require.NotNil(t, res)
	assert.Greater(t, res.Id, int64(0))

	// Soft-deleted Root actor MUST still be rejected!
	require.NoError(t, db.Delete(&root).Error)
	_, err = ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo:                  order.TradeNo,
		ExternalEventID:          "cb-r13-softdel-2",
		CumulativeExternalAmount: "10",
		ExternalCurrency:         "USD",
		Proof:                    "proof-r13-softdel-2",
		Reason:                   "soft-deleted root must be rejected",
		IdempotencyKey:           "ext-rev-r13-softdel-2",
		Actor:                    model.AdtyRefundActor{OperatorID: root.Id, Role: root.Role},
	})
	assert.ErrorIs(t, err, model.ErrUserQuotaPermission)
}

func TestModeF_R13_11_ForfeitUserAssetsBlocksReviewingAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtyFundBatch{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyAnomalyDisposition{},
	)

	user := model.User{Id: 13701, Username: "r13_forfeit_rev", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind:      model.ReferralProgramMain,
		AffiliateUserId:  user.Id,
		InviteeUserId:    13799,
		SourceTradeNo:    "consume:r13-forfeit-order",
		Status:           model.ReferralCommissionStatusAvailable,
		CommissionAmount: decimal.NewFromInt(5),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:     "commission_drift",
		Ref:      "order:r13-forfeit",
		Status:   "reviewing",
		OrderRef: "consume:r13-forfeit-order",
	}).Error)

	err := db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, user.Id)
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}
