package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound9P1_01_02_ViolationShortfallDoesNotStarveBackfillOrStaleHold(t *testing.T) {
	db := setupRound7BatchBModelDB(t, &BillingOperation{}, &User{}, &AdtySite{})

	// 1. Create a resolved violation family (request:<id> resolved + violation:<id>:0 settled with shortfall>0 and hold_status='')
	// plus 105 such resolved violation rows to prove LIMIT 100 is NOT starved!
	for i := 0; i < 105; i++ {
		reqID := fmt.Sprintf("r9-viol-%03d", i)
		require.NoError(t, db.Create(&BillingOperation{
			OperationKey: "request:" + reqID, UserId: 9101, Kind: "request", State: BillingRefunded,
			HoldStatus: AdtyBillingHoldResolved, HoldShortfall: 0,
		}).Error)
		require.NoError(t, db.Create(&BillingOperation{
			OperationKey: "violation:" + reqID + ":0", EarningRootKey: "request:" + reqID,
			UserId: 9101, Kind: "direct", State: BillingSettled, Shortfall: 500, HoldStatus: "",
		}).Error)
	}
	// Plus one genuinely missing hold row (must be picked up despite 105 resolved violation rows!).
	require.NoError(t, db.Create(&BillingOperation{
		OperationKey: "request:r9-missing-hold", UserId: 9102, Kind: "request", State: BillingSettled,
		Shortfall: 1200, HoldStatus: "",
	}).Error)

	// Resolved violation family must NOT report open billing hold for user 9101.
	hasHold, err := HasOpenAdtyBillingHoldTx(db, 9101)
	require.NoError(t, err)
	assert.False(t, hasHold, "resolved canonical root must suppress violation:* false positive")

	// BackfillMissingAdtyBillingHolds(limit=100) must skip all 105 resolved violation rows and backfill request:r9-missing-hold!
	require.NoError(t, BackfillMissingAdtyBillingHolds(context.Background(), 100))

	var backfilled BillingOperation
	require.NoError(t, db.Where("operation_key = ?", "request:r9-missing-hold").First(&backfilled).Error)
	assert.Equal(t, AdtyBillingHoldOpen, backfilled.HoldStatus)
	assert.Equal(t, 1200, backfilled.HoldShortfall)
}

func TestRound9P1_07_08_UserDeletePrecheckBlocksUnsettledPrincipalAndSessionCrossChannelOrphan(t *testing.T) {
	db := setupRound7BatchBModelDB(t,
		&User{},
		&AdtySite{},
		&AdtyOperatingPrincipalEvent{},
		&PaymentOrder{},
		&PaymentOrphanEvent{},
		&ReferralCommission{},
	)
	require.NoError(t, db.Create(&User{Id: 9110, Username: "r9_u1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&User{Id: 9111, Username: "r9_owner1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&AdtySite{Id: 9120, Subdomain: "r9arch", OwnerUserId: 9111, Status: AdtySiteStatusClosed}).Error)

	// 1. Ordinary user blocked while unsettled operating principal event exists (R9-P1-07).
	opEv := &AdtyOperatingPrincipalEvent{
		EventType: AdtyPrincipalEventTypeOperating, OperationKey: "r9-op-u1", Direction: "refund",
		SiteId: 9120, UserId: 9110, Quota: 50000, Settled: false,
	}
	require.NoError(t, db.Create(opEv).Error)
	require.ErrorIs(t, CheckUserDeletePreconditions(9110), ErrUserDeleteInFlightBilling)
	require.NoError(t, db.Model(opEv).Update("settled", true).Error)
	require.NoError(t, CheckUserDeletePreconditions(9110))

	// 2. Ordinary user & archived site owner blocked by cross-channel reference_id="channel:2:<tradeNo>" AND session_id=gateway_trade_id (R9-P1-08).
	ord := &PaymentOrder{
		TradeNo: "R9_ORD_CC", UserId: 9110, SiteId: 9120, Provider: PaymentProviderAdtyEpay,
		GatewayTradeId: "GW_R9_999", Status: common.TopUpStatusPending,
	}
	require.NoError(t, db.Create(ord).Error)
	// First test pure gateway_trade_id session match (empty reference_id).
	orphSess := &PaymentOrphanEvent{
		EventID: "r9-orph-sess", Provider: PaymentProviderAdtyEpay, ReferenceID: "", SessionID: "GW_R9_999",
		Status: PaymentOrphanStatusPendingReview,
	}
	require.NoError(t, db.Create(orphSess).Error)
	require.ErrorIs(t, CheckUserDeletePreconditions(9111), ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(orphSess).Update("status", PaymentOrphanStatusDismissed).Error)

	// Next test cross-channel reference_id="channel:2:R9_ORD_CC".
	orphCC := &PaymentOrphanEvent{
		EventID: "r9-orph-cc", Provider: PaymentProviderAdtyEpay, ReferenceID: "channel:2:R9_ORD_CC", SessionID: "GW_OTHER",
		Status: PaymentOrphanStatusPendingReview,
	}
	require.NoError(t, db.Create(orphCC).Error)
	require.ErrorIs(t, CheckUserDeletePreconditions(9110), ErrUserDeleteUnfinishedPayment)
	require.ErrorIs(t, CheckUserDeletePreconditions(9111), ErrUserDeleteArchivedSiteNotCleared)
	require.NoError(t, db.Model(orphCC).Update("status", PaymentOrphanStatusDismissed).Error)

	// 3. Archived owner blocked by closed-site covered commission (R9-P1-06).
	cov := FromAdtySiteInviteCommission(AdtySiteInviteCommission{
		SiteId: 9120, InviterId: 9110, InviteeId: 9199, TradeNo: "r9-cov-1",
		Status: AdtySiteCommissionCovered,
	})
	require.NoError(t, db.Create(&cov).Error)
	require.ErrorIs(t, CheckUserDeletePreconditions(9111), ErrUserDeleteArchivedSiteNotCleared)
}
