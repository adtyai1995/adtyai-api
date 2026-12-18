package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R13_02_ListPasswordResetUsernamesIncludesEligibleSubsiteOwner(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&AdtySite{}))

	owner := User{Id: 13201, Username: "r13_site_owner", Email: "shared@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}
	staff := User{Id: 13202, Username: "r13_site_staff", Email: "shared@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 13210, StaffSiteId: 13210}
	cust := User{Id: 13203, Username: "r13_site_cust", Email: "shared@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 13210}
	site := AdtySite{Id: 13210, OwnerUserId: owner.Id, Subdomain: "r13-reset", Status: AdtySiteStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&staff).Error)
	require.NoError(t, db.Create(&site).Error)

	// Subsite with owner + staff sharing email: owner is eligible, staff is not.
	names, err := ListPasswordResetUsernames("shared@example.com", site.Id)
	require.NoError(t, err)
	assert.Equal(t, []string{"r13_site_owner"}, names, "eligible subsite owner must be listed even when paired only with staff")

	// Main site (siteID=0) must still exclude active subsite owner.
	mainNames, err := ListPasswordResetUsernames("shared@example.com", 0)
	require.NoError(t, err)
	assert.Empty(t, mainNames)

	// Adding an enabled customer lists both customer and eligible owner.
	require.NoError(t, db.Create(&cust).Error)
	namesWithCust, err := ListPasswordResetUsernames("shared@example.com", site.Id)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"r13_site_cust", "r13_site_owner"}, namesWithCust)
}

func TestModeF_R13_10_OrphanReviewAndDebitWorkForSoftDeletedUser(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&PaymentOrphanEvent{}))

	cust := User{Id: 13301, Username: "r13_softdel_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(&cust).Error)

	order := PaymentOrder{
		TradeNo:     "TOPUP-R13-SOFTDEL",
		UserId:      cust.Id,
		Provider:    PaymentProviderAdtyEpay,
		Status:      common.TopUpStatusSuccess,
		FaceUSD:     decimal.NewFromInt(1),
		CreditQuota: 500000,
		CreatedAt:   time.Now().Unix(),
	}
	require.NoError(t, db.Create(&order).Error)

	orphan := PaymentOrphanEvent{
		Provider:    PaymentProviderAdtyEpay,
		EventID:     "evt-r13-softdel",
		EventType:   "duplicate_callback",
		ReferenceID: order.TradeNo,
		Status:      PaymentOrphanStatusPendingReview,
	}
	require.NoError(t, db.Create(&orphan).Error)

	// Soft-delete the customer.
	require.NoError(t, db.Delete(&cust).Error)

	// 1. ResolvePaymentOrphanReviewForActor must not fail with gorm.ErrRecordNotFound.
	review, err := ResolvePaymentOrphanReviewForActor(orphan.ID, 1, common.RoleRootUser, false, PaymentOrphanReviewRequest{
		Status:          PaymentOrphanStatusDismissed,
		TradeNo:         order.TradeNo,
		Proof:           "gateway-receipt-r13",
		DismissalReason: "reversal_canceled",
		Note:            "dismiss after customer soft-delete",
	})
	require.NoError(t, err)
	require.NotNil(t, review)
	assert.Equal(t, PaymentOrphanStatusDismissed, review.Status)

	// 2. AdtyDebitUserQuotaTx must work on a soft-deleted user when reclaiming residual quota.
	var before, debited int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var derr error
		before, debited, derr = AdtyDebitUserQuotaTx(tx, cust.Id, 200000)
		return derr
	}))
	assert.Equal(t, int64(500000), before)
	assert.Equal(t, int64(200000), debited)
}

func TestModeF_R13_11_UserDeletePrecheckBlocksReviewingFundAnomalies(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&AdtyAnomalyDisposition{}, &ReferralCommission{}))

	u1 := User{Id: 13401, Username: "r13_rev_acc", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	u2 := User{Id: 13402, Username: "r13_rev_comm", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&u1).Error)
	require.NoError(t, db.Create(&u2).Error)

	// 1. Account-scoped reviewing anomaly blocks deletion even when balance == 0.
	require.NoError(t, db.Create(&AdtyAnomalyDisposition{
		Kind:      "balance_drift",
		Ref:       "acct:13401",
		Status:    "reviewing",
		AccountId: u1.Id,
	}).Error)
	err := CheckUserDeletePreconditions(u1.Id)
	assert.ErrorIs(t, err, ErrAdtyFundWriteRestricted)

	// 2. Commission order-scoped reviewing anomaly blocks deletion even when balance == 0.
	require.NoError(t, db.Create(&ReferralCommission{
		ProgramKind:      ReferralProgramMain,
		AffiliateUserId:  u2.Id,
		InviteeUserId:    13499,
		SourceTradeNo:    "consume:r13-under-review",
		Status:           ReferralCommissionStatusAvailable,
		CommissionAmount: decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&AdtyAnomalyDisposition{
		Kind:     "commission_drift",
		Ref:      "order:r13",
		Status:   "reviewing",
		OrderRef: "consume:r13-under-review",
	}).Error)
	err = CheckUserDeletePreconditions(u2.Id)
	assert.ErrorIs(t, err, ErrAdtyFundWriteRestricted)
}
