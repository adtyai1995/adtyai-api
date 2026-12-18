package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R17_01_DeletePrecheckBlocksOrderScopedAndOriginSiteReviewingAnomalies(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&AdtySite{}, &AdtyAnomalyDisposition{}, &AdtyFundBatch{}, &ReferralCommission{}))

	t.Run("direct account_id + non-empty order_ref reviewing anomaly blocks deletion", func(t *testing.T) {
		u := User{Id: 17101, Username: "r17_acc_ord", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
		require.NoError(t, db.Create(&u).Error)
		anom := AdtyAnomalyDisposition{
			Kind:      "order_drift",
			Ref:       "order:r17-direct",
			Status:    "reviewing",
			AccountId: u.Id,
			OrderRef:  "ORD-R17-DIRECT",
		}
		require.NoError(t, db.Create(&anom).Error)
		assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrAdtyFundWriteRestricted)

		require.NoError(t, db.Model(&anom).Update("status", "closed").Error)
		assert.NoError(t, CheckUserDeletePreconditions(u.Id))
	})

	t.Run("payment_order trade_no reviewing anomaly with account_id=0 blocks deletion", func(t *testing.T) {
		u := User{Id: 17102, Username: "r17_pay_ord", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
		require.NoError(t, db.Create(&u).Error)
		order := PaymentOrder{
			TradeNo:     "ORD-R17-PAY-1",
			UserId:      u.Id,
			Provider:    PaymentProviderAdtyEpay,
			Status:      common.TopUpStatusSuccess,
			FaceUSD:     decimal.NewFromInt(10),
			CreditQuota: 5000000,
			CreatedAt:   time.Now().Unix(),
		}
		require.NoError(t, db.Create(&order).Error)
		anom := AdtyAnomalyDisposition{
			Kind:     "external_reversal_shortfall",
			Ref:      "order:r17-pay-1",
			Status:   "reviewing",
			OrderRef: order.TradeNo,
		}
		require.NoError(t, db.Create(&anom).Error)
		assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrAdtyFundWriteRestricted)

		require.NoError(t, db.Model(&anom).Update("status", "closed").Error)
		assert.NoError(t, CheckUserDeletePreconditions(u.Id))
	})

	t.Run("remaining fund batch source reviewing anomaly with account_id=0 blocks deletion", func(t *testing.T) {
		u := User{Id: 17103, Username: "r17_batch_src", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 100000}
		require.NoError(t, db.Create(&u).Error)
		batch := AdtyFundBatch{
			UserId:    u.Id,
			Kind:      AdtyFundBatchKindPrincipal,
			Source:    "VOUCHER-R17-SRC-1",
			Original:  100000,
			Remaining: 100000,
			Status:    AdtyFundBatchStatusActive,
		}
		require.NoError(t, db.Create(&batch).Error)
		anom := AdtyAnomalyDisposition{
			Kind:     "batch_register_gap",
			Ref:      "batch:r17-1",
			Status:   "reviewing",
			OrderRef: batch.Source,
		}
		require.NoError(t, db.Create(&anom).Error)
		assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrAdtyFundWriteRestricted)

		require.NoError(t, db.Model(&anom).Update("status", "closed").Error)
		assert.NoError(t, CheckUserDeletePreconditions(u.Id))
	})

	t.Run("migrated user bonus batch originating subsite reviewing anomaly blocks deletion", func(t *testing.T) {
		site := AdtySite{Id: 17150, OwnerUserId: 17199, Subdomain: "r17-mig-site", Status: AdtySiteStatusClosed}
		require.NoError(t, db.Create(&site).Error)
		u := User{Id: 17104, Username: "r17_mig_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0, Quota: 50000}
		require.NoError(t, db.Create(&u).Error)
		order := PaymentOrder{
			TradeNo:     "ORD-R17-MIG-BONUS",
			UserId:      u.Id,
			SiteId:      site.Id,
			Provider:    PaymentProviderAdtyEpay,
			Status:      common.TopUpStatusSuccess,
			FaceUSD:     decimal.NewFromInt(10),
			CreditQuota: 5000000,
			CreatedAt:   time.Now().Unix(),
		}
		require.NoError(t, db.Create(&order).Error)
		zeroSite := 0
		batch := AdtyFundBatch{
			UserId:    u.Id,
			SiteId:    &zeroSite,
			Kind:      AdtyFundBatchKindBonus,
			Source:    order.TradeNo,
			Original:  50000,
			Remaining: 50000,
			Status:    AdtyFundBatchStatusActive,
		}
		require.NoError(t, db.Create(&batch).Error)
		anom := AdtyAnomalyDisposition{
			Kind:   "wallet_drift",
			Ref:    "site:17150",
			Status: "reviewing",
			SiteId: site.Id,
		}
		require.NoError(t, db.Create(&anom).Error)
		assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrAdtyFundWriteRestricted)

		require.NoError(t, db.Model(&anom).Update("status", "closed").Error)
		assert.NoError(t, CheckUserDeletePreconditions(u.Id))
	})
}

func TestModeF_R17_02_DeletePrecheckBlocksPendingReviewOrphansAcrossAllOrderStatuses(t *testing.T) {
	db := setupTopupOrderLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&PaymentOrphanEvent{}))

	statuses := []struct {
		name   string
		userID int
		status string
	}{
		{"success_order", 17201, common.TopUpStatusSuccess},
		{"replaced_order", 17202, TopUpStatusReplaced},
		{"refunded_order", 17203, TopUpStatusRefunded},
	}

	for _, tc := range statuses {
		t.Run(tc.name+"_by_reference_and_session", func(t *testing.T) {
			u := User{Id: tc.userID, Username: "r17_orph_" + tc.name, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&u).Error)
			tradeNo := "ORD-R17-" + tc.name
			gwID := "GW-R17-" + tc.name
			order := PaymentOrder{
				TradeNo:        tradeNo,
				UserId:         u.Id,
				Provider:       PaymentProviderAdtyEpay,
				Status:         tc.status,
				GatewayTradeId: gwID,
				FaceUSD:        decimal.NewFromInt(5),
				CreditQuota:    2500000,
				CreatedAt:      time.Now().Unix(),
			}
			require.NoError(t, db.Create(&order).Error)

			// 1. ReferenceID == trade_no
			oRef := PaymentOrphanEvent{
				Provider:    PaymentProviderAdtyEpay,
				EventID:     "evt-ref-" + tc.name,
				EventType:   "external_reversal",
				ReferenceID: tradeNo,
				Status:      PaymentOrphanStatusPendingReview,
			}
			require.NoError(t, db.Create(&oRef).Error)
			assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrUserDeleteUnfinishedPayment)
			require.NoError(t, db.Model(&oRef).Update("status", PaymentOrphanStatusDismissed).Error)
			assert.NoError(t, CheckUserDeletePreconditions(u.Id))

			// 2. Empty ReferenceID, SessionID == gateway_trade_id
			oSess := PaymentOrphanEvent{
				Provider:    PaymentProviderAdtyEpay,
				EventID:     "evt-sess-" + tc.name,
				EventType:   "duplicate_payment",
				ReferenceID: "",
				SessionID:   gwID,
				Status:      PaymentOrphanStatusPendingReview,
			}
			require.NoError(t, db.Create(&oSess).Error)
			assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrUserDeleteUnfinishedPayment)
			require.NoError(t, db.Model(&oSess).Update("status", PaymentOrphanStatusDismissed).Error)
			assert.NoError(t, CheckUserDeletePreconditions(u.Id))

			// 3. Empty ReferenceID, SessionID == trade_no
			oTradeSess := PaymentOrphanEvent{
				Provider:    PaymentProviderAdtyEpay,
				EventID:     "evt-tradesess-" + tc.name,
				EventType:   "late_credit",
				ReferenceID: "",
				SessionID:   tradeNo,
				Status:      PaymentOrphanStatusPendingReview,
			}
			require.NoError(t, db.Create(&oTradeSess).Error)
			assert.ErrorIs(t, CheckUserDeletePreconditions(u.Id), ErrUserDeleteUnfinishedPayment)
			require.NoError(t, db.Model(&oTradeSess).Update("status", PaymentOrphanStatusDismissed).Error)
			assert.NoError(t, CheckUserDeletePreconditions(u.Id))
		})
	}
}
